// Package veracrypt implements pure-userspace VeraCrypt standard container
// creation, header inspection, and sector-level XTS decryption/encryption
// without requiring root privileges, dm-crypt, or kernel mounts.
package veracrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/blake2s"
	"golang.org/x/crypto/ripemd160"
	"golang.org/x/crypto/twofish"
	"golang.org/x/crypto/xts"
)

const (
	HeaderSize    = 512
	SaltSize      = 64
	HeaderAreaLen = 65536
	DataStart     = 2 * HeaderAreaLen // 131072 bytes (primary + hidden header slots)
	BackupReserve = 2 * HeaderAreaLen // 131072 bytes at EOF (backup + hidden backup)
	SectorSize    = 512
	MinVolumeSize = 4 << 20   // 4 MiB total file size
	MaxVolumeSize = 16 << 30  // 16 GiB total file size
	MaxPIM        = 10000
	maxChainLen   = 3
	maxMasterKey  = 64 * maxChainLen // 192 bytes (3 x 512-bit XTS keys)
)

var (
	ErrInvalidPassword = errors.New("口令错误或不是受支持的 VeraCrypt 标准卷")
	ErrInvalidVolume   = errors.New("无效的 VeraCrypt 卷文件或参数")
	ErrReadOnly        = errors.New("该加密卷当前为只读挂载")
	ErrClosed          = errors.New("加密卷已锁定并卸载")
)

type HeaderInfo struct {
	Version    uint16 `json:"version"`
	MinVersion uint16 `json:"minVersion"`
	SectorSize uint32 `json:"sectorSize"`
	MKBits     int    `json:"mkBits"`
	Cipher     string `json:"cipher"`
	Hash       string `json:"hash"`
	PIM        int    `json:"pim"`
	Hidden     bool   `json:"hidden"`
	DataOffset uint64 `json:"dataOffset"`
	DataSize   uint64 `json:"dataSize"`
	Flags      uint32 `json:"flags"`
}

func (h HeaderInfo) FormatText() string {
	volType := "standard"
	if h.Hidden {
		volType = "hidden"
	}
	pimStr := "default"
	if h.PIM > 0 {
		pimStr = fmt.Sprintf("%d", h.PIM)
	}
	return fmt.Sprintf(
		"Version: %d\nDriver req.: %x.%x\nVolume type: %s\nSector size: %d [bytes]\nMK bits: %d\nCipher chain: %s\nCipher mode: xts-plain64\nPBKDF2 hash: %s\nPIM: %s\nVolume size: %d [bytes]",
		h.Version, h.MinVersion>>8, h.MinVersion&0xff, volType, h.SectorSize, h.MKBits, h.Cipher, h.Hash, pimStr, h.DataSize,
	)
}

type OpenOptions struct {
	Password string
	PIM      int      // 0 = default; >0 = 15000 + PIM*1000 (max 10000)
	Keyfiles [][]byte // optional VeraCrypt keyfiles
	Hash     string   // "" = auto, or "sha512", "sha256", "blake2s", "ripemd160"
	Hidden   bool     // if true, try hidden header (offset 65536 / EOF-65536)
	ReadOnly bool
}

type CreateOptions struct {
	TotalSize int64
	Password  string
	PIM       int
	Keyfiles  [][]byte
	Cipher    string // "" or "aes", "twofish", "serpent", "aes-twofish", "serpent-aes", "twofish-serpent", "aes-twofish-serpent", "serpent-twofish-aes"
	Hash      string // "" or "sha512", "sha256", "blake2s", "ripemd160"
	Label     string
}

type kdfSpec struct {
	name  string
	hash  func() hash.Hash
	iters int
}

func (k kdfSpec) iterations(pim int) int {
	if pim > 0 {
		return 15000 + pim*1000
	}
	return k.iters
}

func newBLAKE2s256() hash.Hash {
	h, err := blake2s.New256(nil)
	if err != nil {
		panic(err)
	}
	return h
}

var kdfs = []kdfSpec{
	{name: "sha512", hash: sha512.New, iters: 500000},
	{name: "sha256", hash: sha256.New, iters: 500000},
	{name: "blake2s", hash: newBLAKE2s256, iters: 500000},
	{name: "ripemd160", hash: ripemd160.New, iters: 655331},
}

type blockCipherFunc func([]byte) (cipher.Block, error)

func newTwofishCipher(key []byte) (cipher.Block, error) {
	return twofish.NewCipher(key)
}

type cipherChainSpec struct {
	name   string
	layers []blockCipherFunc // encryption order: layers[0], layers[1], ..., layers[N-1]
}

func (cs cipherChainSpec) keyLen() int {
	return 64 * len(cs.layers)
}

var cipherChains = []cipherChainSpec{
	{name: "aes", layers: []blockCipherFunc{aes.NewCipher}},
	{name: "twofish", layers: []blockCipherFunc{newTwofishCipher}},
	{name: "serpent", layers: []blockCipherFunc{NewSerpentCipher}},
	{name: "aes-twofish", layers: []blockCipherFunc{newTwofishCipher, aes.NewCipher}},
	{name: "serpent-aes", layers: []blockCipherFunc{aes.NewCipher, NewSerpentCipher}},
	{name: "twofish-serpent", layers: []blockCipherFunc{NewSerpentCipher, newTwofishCipher}},
	{name: "aes-twofish-serpent", layers: []blockCipherFunc{NewSerpentCipher, newTwofishCipher, aes.NewCipher}},
	{name: "serpent-twofish-aes", layers: []blockCipherFunc{aes.NewCipher, newTwofishCipher, NewSerpentCipher}},
}

// SupportedCiphers returns the list of supported VeraCrypt cipher chains.
func SupportedCiphers() []string {
	out := make([]string, len(cipherChains))
	for i, c := range cipherChains {
		out[i] = c.name
	}
	return out
}

// SupportedHashes returns the list of supported VeraCrypt PBKDF2 hash algorithms.
func SupportedHashes() []string {
	out := make([]string, len(kdfs))
	for i, k := range kdfs {
		out[i] = k.name
	}
	return out
}

func normalizeHashName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	switch s {
	case "sha-512":
		return "sha512"
	case "sha-256":
		return "sha256"
	case "blake2s-256", "blake2s256":
		return "blake2s"
	case "ripemd-160":
		return "ripemd160"
	default:
		return s
	}
}

func findKDF(name string) (kdfSpec, bool) {
	norm := normalizeHashName(name)
	for _, k := range kdfs {
		if k.name == norm {
			return k, true
		}
	}
	return kdfSpec{}, false
}

func findCipherChain(name string) (cipherChainSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(name))
	for _, c := range cipherChains {
		if c.name == norm {
			return c, true
		}
	}
	return cipherChainSpec{}, false
}

// xtsChain implements cascaded XTS encryption/decryption matching VeraCrypt's
// exact key layout: primary keys in mk[0 : 32*N], secondary (tweak) keys in
// mk[32*N : 64*N]. Layer i uses primary[32*i:32*(i+1)] || secondary[32*i:32*(i+1)].
// Encrypt applies layers 0..N-1 in order; Decrypt applies layers N-1..0 in reverse.
type xtsChain struct {
	layers []*xts.Cipher
}

func newXTSChain(cs cipherChainSpec, mk []byte) (*xtsChain, error) {
	n := len(cs.layers)
	if len(mk) < 64*n {
		return nil, ErrInvalidVolume
	}
	layers := make([]*xts.Cipher, n)
	var layerKey [64]byte
	defer wipe(layerKey[:])
	for i := 0; i < n; i++ {
		copy(layerKey[0:32], mk[32*i:32*(i+1)])
		copy(layerKey[32:64], mk[32*n+32*i:32*n+32*(i+1)])
		c, err := xts.NewCipher(cs.layers[i], layerKey[:])
		if err != nil {
			return nil, err
		}
		layers[i] = c
	}
	return &xtsChain{layers: layers}, nil
}

func (c *xtsChain) Encrypt(dst, src []byte, sectorNum uint64) {
	c.layers[0].Encrypt(dst, src, sectorNum)
	for i := 1; i < len(c.layers); i++ {
		c.layers[i].Encrypt(dst, dst, sectorNum)
	}
}

func (c *xtsChain) Decrypt(dst, src []byte, sectorNum uint64) {
	last := len(c.layers) - 1
	c.layers[last].Decrypt(dst, src, sectorNum)
	for i := last - 1; i >= 0; i-- {
		c.layers[i].Decrypt(dst, dst, sectorNum)
	}
}

// Volume is an unlocked VeraCrypt container exposing a thread-safe decrypted
// block device over the underlying encrypted file.
type Volume struct {
	mu       sync.RWMutex
	file     *os.File
	readOnly bool
	closed   bool
	info     HeaderInfo
	cipher   *xtsChain
	keyBuf   []byte
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func validateAuth(password string, keyfiles [][]byte, pim int) error {
	if (password == "" && len(keyfiles) == 0) || len(password) > 1024 || len(keyfiles) > MaxKeyfiles {
		return ErrInvalidVolume
	}
	if pim < 0 || pim > MaxPIM {
		return ErrInvalidVolume
	}
	return nil
}

func buildHeaderPlain(dataOffset, dataSize, hiddenVolumeSize uint64, masterKey []byte) []byte {
	plain := make([]byte, HeaderSize-SaltSize) // 448 bytes
	copy(plain[0:4], "VERA")
	binary.BigEndian.PutUint16(plain[4:6], 5)      // Header version 5
	binary.BigEndian.PutUint16(plain[6:8], 0x010b) // Min program version 1.0b
	// Master key area: plain[192:448] (256 bytes); first 64*N bytes hold XTS keys.
	_, _ = rand.Read(plain[192:448])
	copy(plain[192:192+len(masterKey)], masterKey)
	binary.BigEndian.PutUint32(plain[8:12], crc32.ChecksumIEEE(plain[192:448]))
	binary.BigEndian.PutUint64(plain[28:36], hiddenVolumeSize)
	binary.BigEndian.PutUint64(plain[36:44], dataSize)   // volume size
	binary.BigEndian.PutUint64(plain[44:52], dataOffset) // encrypted area start
	binary.BigEndian.PutUint64(plain[52:60], dataSize)   // encrypted area length
	binary.BigEndian.PutUint32(plain[60:64], 0)          // flags
	binary.BigEndian.PutUint32(plain[64:68], SectorSize) // sector size
	binary.BigEndian.PutUint32(plain[188:192], crc32.ChecksumIEEE(plain[0:188]))
	return plain
}

func encryptHeader(effPass []byte, kdf kdfSpec, pim int, cs cipherChainSpec, plain []byte) ([]byte, error) {
	header := make([]byte, HeaderSize)
	if _, err := rand.Read(header[:SaltSize]); err != nil {
		return nil, err
	}
	hk, err := pbkdf2.Key(kdf.hash, string(effPass), header[:SaltSize], kdf.iterations(pim), cs.keyLen())
	if err != nil {
		return nil, err
	}
	defer wipe(hk)
	c, err := newXTSChain(cs, hk)
	if err != nil {
		return nil, err
	}
	c.Encrypt(header[SaltSize:], plain, 0)
	return header, nil
}

func parseHeader(raw []byte, effPass []byte, candidates []kdfSpec, pim int, fromHiddenSlot bool) (HeaderInfo, []byte, cipherChainSpec, error) {
	if len(raw) != HeaderSize {
		return HeaderInfo{}, nil, cipherChainSpec{}, ErrInvalidVolume
	}
	salt := raw[:SaltSize]
	ct := raw[SaltSize:]
	plain := make([]byte, len(ct))
	defer wipe(plain)

	for _, kdf := range candidates {
		hk, err := pbkdf2.Key(kdf.hash, string(effPass), salt, kdf.iterations(pim), maxMasterKey)
		if err != nil {
			continue
		}
		for _, cs := range cipherChains {
			c, err := newXTSChain(cs, hk[:cs.keyLen()])
			if err != nil {
				continue
			}
			c.Decrypt(plain, ct, 0)
			if !bytes.Equal(plain[0:4], []byte("VERA")) {
				continue
			}
			hdrCRC := binary.BigEndian.Uint32(plain[188:192])
			if crc32.ChecksumIEEE(plain[0:188]) != hdrCRC {
				continue
			}
			mkCRC := binary.BigEndian.Uint32(plain[8:12])
			if crc32.ChecksumIEEE(plain[192:448]) != mkCRC {
				continue
			}
			ver := binary.BigEndian.Uint16(plain[4:6])
			minVer := binary.BigEndian.Uint16(plain[6:8])
			hiddenVolSize := binary.BigEndian.Uint64(plain[28:36])
			volSize := binary.BigEndian.Uint64(plain[36:44])
			dataOff := binary.BigEndian.Uint64(plain[44:52])
			dataLen := binary.BigEndian.Uint64(plain[52:60])
			flags := binary.BigEndian.Uint32(plain[60:64])
			secSize := binary.BigEndian.Uint32(plain[64:68])
			if hiddenVolSize > 0 && (dataLen == 0 || hiddenVolSize < dataLen) {
				dataLen = hiddenVolSize
			}
			if volSize > 0 && volSize < dataLen {
				dataLen = volSize
			}
			if secSize != SectorSize || dataOff%SectorSize != 0 || dataLen == 0 || dataLen%SectorSize != 0 {
				wipe(hk)
				return HeaderInfo{}, nil, cipherChainSpec{}, ErrInvalidVolume
			}
			mkLen := cs.keyLen()
			mk := make([]byte, mkLen)
			copy(mk, plain[192:192+mkLen])
			wipe(hk)
			return HeaderInfo{
				Version:    ver,
				MinVersion: minVer,
				SectorSize: secSize,
				MKBits:     len(mk) * 8,
				Cipher:     cs.name,
				Hash:       kdf.name,
				PIM:        pim,
				Hidden:     fromHiddenSlot || hiddenVolSize > 0,
				DataOffset: dataOff,
				DataSize:   dataLen,
				Flags:      flags,
			}, mk, cs, nil
		}
		wipe(hk)
	}
	return HeaderInfo{}, nil, cipherChainSpec{}, ErrInvalidPassword
}

type headerSlot struct {
	offset int64
	hidden bool
}

func headerSlotsFor(fileSize int64, hiddenOnly bool) []headerSlot {
	var raw []headerSlot
	if hiddenOnly {
		raw = []headerSlot{
			{offset: HeaderAreaLen, hidden: true},
			{offset: fileSize - HeaderAreaLen, hidden: true},
		}
	} else {
		raw = []headerSlot{
			{offset: 0, hidden: false},
			{offset: HeaderAreaLen, hidden: true},
			{offset: fileSize - BackupReserve, hidden: false},
			{offset: fileSize - HeaderAreaLen, hidden: true},
		}
	}
	slots := make([]headerSlot, 0, len(raw))
	seen := make(map[int64]bool, len(raw))
	for _, s := range raw {
		if s.offset < 0 || s.offset+HeaderSize > fileSize || seen[s.offset] {
			continue
		}
		seen[s.offset] = true
		slots = append(slots, s)
	}
	return slots
}

func resolveKDFCandidates(hashOpt string) ([]kdfSpec, error) {
	if strings.TrimSpace(hashOpt) == "" {
		return kdfs, nil
	}
	k, ok := findKDF(hashOpt)
	if !ok {
		return nil, ErrInvalidVolume
	}
	return []kdfSpec{k}, nil
}

func unlockHeader(file *os.File, fileSize int64, opts OpenOptions) (HeaderInfo, []byte, cipherChainSpec, error) {
	if err := validateAuth(opts.Password, opts.Keyfiles, opts.PIM); err != nil {
		return HeaderInfo{}, nil, cipherChainSpec{}, err
	}
	candidates, err := resolveKDFCandidates(opts.Hash)
	if err != nil {
		return HeaderInfo{}, nil, cipherChainSpec{}, err
	}
	slots := headerSlotsFor(fileSize, opts.Hidden)
	if len(slots) == 0 {
		return HeaderInfo{}, nil, cipherChainSpec{}, ErrInvalidVolume
	}

	effPass := ApplyKeyfiles(opts.Password, opts.Keyfiles)
	defer wipe(effPass)

	raw := make([]byte, HeaderSize)
	lastErr := ErrInvalidPassword
	for _, slot := range slots {
		if _, rerr := io.ReadFull(io.NewSectionReader(file, slot.offset, HeaderSize), raw); rerr != nil {
			continue
		}
		info, mk, cs, perr := parseHeader(raw, effPass, candidates, opts.PIM, slot.hidden)
		if perr == nil {
			return info, mk, cs, nil
		}
		lastErr = perr
	}
	return HeaderInfo{}, nil, cipherChainSpec{}, lastErr
}

// CreateWithOptions formats a new standard VeraCrypt container inside file using
// opts (cipher chain, PBKDF2 hash, optional PIM and keyfiles) and initializes a
// FAT filesystem inside the encrypted data region.
func CreateWithOptions(file *os.File, opts CreateOptions) (*Volume, error) {
	if file == nil {
		return nil, ErrInvalidVolume
	}
	if err := validateAuth(opts.Password, opts.Keyfiles, opts.PIM); err != nil {
		return nil, err
	}
	if opts.TotalSize < MinVolumeSize || opts.TotalSize > MaxVolumeSize || opts.TotalSize%SectorSize != 0 {
		return nil, ErrInvalidVolume
	}
	dataSize := opts.TotalSize - DataStart - BackupReserve
	if dataSize < (2<<20) || dataSize%SectorSize != 0 {
		return nil, ErrInvalidVolume
	}

	cipherName := strings.TrimSpace(opts.Cipher)
	if cipherName == "" {
		cipherName = "aes"
	}
	cs, ok := findCipherChain(cipherName)
	if !ok {
		return nil, ErrInvalidVolume
	}

	hashName := strings.TrimSpace(opts.Hash)
	if hashName == "" {
		hashName = "sha512"
	}
	kdf, ok := findKDF(hashName)
	if !ok {
		return nil, ErrInvalidVolume
	}

	if err := file.Truncate(opts.TotalSize); err != nil {
		return nil, err
	}
	masterKey := make([]byte, cs.keyLen())
	if _, err := rand.Read(masterKey); err != nil {
		return nil, err
	}
	plain := buildHeaderPlain(DataStart, uint64(dataSize), 0, masterKey)
	defer wipe(plain)

	effPass := ApplyKeyfiles(opts.Password, opts.Keyfiles)
	defer wipe(effPass)

	primary, err := encryptHeader(effPass, kdf, opts.PIM, cs, plain)
	if err != nil {
		wipe(masterKey)
		return nil, err
	}
	backup, err := encryptHeader(effPass, kdf, opts.PIM, cs, plain)
	if err != nil {
		wipe(masterKey)
		return nil, err
	}

	// Fill header areas (0..DataStart and EOF-BackupReserve..EOF) with random bytes
	// then place primary header at 0 and backup header at EOF-BackupReserve.
	randPad := make([]byte, HeaderAreaLen)
	for _, off := range []int64{0, HeaderAreaLen, opts.TotalSize - BackupReserve, opts.TotalSize - HeaderAreaLen} {
		if _, err := rand.Read(randPad); err != nil {
			wipe(masterKey)
			return nil, err
		}
		if _, err := file.WriteAt(randPad, off); err != nil {
			wipe(masterKey)
			return nil, err
		}
	}
	if _, err := file.WriteAt(primary, 0); err != nil {
		wipe(masterKey)
		return nil, err
	}
	if _, err := file.WriteAt(backup, opts.TotalSize-BackupReserve); err != nil {
		wipe(masterKey)
		return nil, err
	}

	c, err := newXTSChain(cs, masterKey)
	if err != nil {
		wipe(masterKey)
		return nil, err
	}
	vol := &Volume{
		file:   file,
		cipher: c,
		keyBuf: masterKey,
		info: HeaderInfo{
			Version:    5,
			MinVersion: 0x010b,
			SectorSize: SectorSize,
			MKBits:     len(masterKey) * 8,
			Cipher:     cs.name,
			Hash:       kdf.name,
			PIM:        opts.PIM,
			Hidden:     false,
			DataOffset: DataStart,
			DataSize:   uint64(dataSize),
		},
	}
	if err := FormatFAT32(vol, opts.Label); err != nil {
		vol.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		vol.Close()
		return nil, err
	}
	return vol, nil
}

// Create formats a new standard VeraCrypt container (AES-256-XTS, PBKDF2-SHA512)
// inside file with totalSize bytes and initializes a standard FAT filesystem
// inside the encrypted data region.
func Create(file *os.File, totalSize int64, password, label string) (*Volume, error) {
	return CreateWithOptions(file, CreateOptions{
		TotalSize: totalSize,
		Password:  password,
		Label:     label,
	})
}

// OpenWithOptions unlocks an existing VeraCrypt container using opts.
// The caller transfers ownership of file to Volume on success.
func OpenWithOptions(file *os.File, opts OpenOptions) (*Volume, error) {
	if file == nil {
		return nil, ErrInvalidVolume
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < DataStart+BackupReserve+SectorSize {
		return nil, ErrInvalidVolume
	}
	info, mk, cs, err := unlockHeader(file, st.Size(), opts)
	if err != nil {
		return nil, err
	}
	if info.DataOffset+info.DataSize > uint64(st.Size()) {
		wipe(mk)
		return nil, ErrInvalidVolume
	}
	c, err := newXTSChain(cs, mk)
	if err != nil {
		wipe(mk)
		return nil, err
	}
	return &Volume{
		file:     file,
		readOnly: opts.ReadOnly,
		info:     info,
		cipher:   c,
		keyBuf:   mk,
	}, nil
}

// Open unlocks an existing VeraCrypt container using password.
// The caller transfers ownership of file to Volume on success.
func Open(file *os.File, password string, readOnly bool) (*Volume, error) {
	return OpenWithOptions(file, OpenOptions{
		Password: password,
		ReadOnly: readOnly,
	})
}

// InspectWithOptions decrypts only the header without keeping the volume open.
func InspectWithOptions(file *os.File, opts OpenOptions) (HeaderInfo, error) {
	if file == nil {
		return HeaderInfo{}, ErrInvalidVolume
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < HeaderSize {
		return HeaderInfo{}, ErrInvalidVolume
	}
	info, mk, _, err := unlockHeader(file, st.Size(), opts)
	wipe(mk)
	return info, err
}

// Inspect decrypts only the header without keeping the volume open.
func Inspect(file *os.File, password string) (HeaderInfo, error) {
	return InspectWithOptions(file, OpenOptions{
		Password: password,
	})
}

func (v *Volume) Info() HeaderInfo {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.info
}

func (v *Volume) Size() int64 {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return int64(v.info.DataSize)
}

func (v *Volume) ReadOnly() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.readOnly
}

func (v *Volume) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil
	}
	v.closed = true
	wipe(v.keyBuf)
	v.cipher = nil
	if v.file != nil {
		if !v.readOnly {
			_ = v.file.Sync()
		}
		return v.file.Close()
	}
	return nil
}

func (v *Volume) Sync() error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed || v.file == nil {
		return ErrClosed
	}
	if v.readOnly {
		return nil
	}
	return v.file.Sync()
}

// ReadAt reads len(p) decrypted bytes starting at logical offset off inside the
// volume data area. Supports arbitrary unaligned offsets and lengths.
func (v *Volume) ReadAt(p []byte, off int64) (int, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return 0, ErrClosed
	}
	if off < 0 || off >= int64(v.info.DataSize) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	avail := int64(v.info.DataSize) - off
	want := len(p)
	eof := false
	if int64(want) > avail {
		want = int(avail)
		eof = true
	}

	firstSec := off / SectorSize
	lastSec := (off + int64(want) - 1) / SectorSize
	numSec := lastSec - firstSec + 1

	buf := make([]byte, numSec*SectorSize)
	fileOff := int64(v.info.DataOffset) + firstSec*SectorSize
	if _, err := v.file.ReadAt(buf, fileOff); err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	baseUnit := uint64(fileOff / SectorSize)
	for i := int64(0); i < numSec; i++ {
		sec := buf[i*SectorSize : (i+1)*SectorSize]
		v.cipher.Decrypt(sec, sec, baseUnit+uint64(i))
	}
	lead := off % SectorSize
	copy(p[:want], buf[lead:lead+int64(want)])
	wipe(buf)
	if eof {
		return want, io.EOF
	}
	return want, nil
}

// WriteAt encrypts and writes len(p) bytes at logical offset off inside the
// volume data area. Partial edge sectors are read-modify-written safely.
func (v *Volume) WriteAt(p []byte, off int64) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return 0, ErrClosed
	}
	if v.readOnly {
		return 0, ErrReadOnly
	}
	if off < 0 || off+int64(len(p)) > int64(v.info.DataSize) {
		return 0, io.ErrShortWrite
	}
	if len(p) == 0 {
		return 0, nil
	}

	firstSec := off / SectorSize
	lastSec := (off + int64(len(p)) - 1) / SectorSize
	numSec := lastSec - firstSec + 1
	fileOff := int64(v.info.DataOffset) + firstSec*SectorSize
	baseUnit := uint64(fileOff / SectorSize)

	buf := make([]byte, numSec*SectorSize)
	defer wipe(buf)

	lead := off % SectorSize
	tail := (off + int64(len(p))) % SectorSize
	// Read-modify-write first and/or last sector when unaligned.
	if lead != 0 {
		if _, err := v.file.ReadAt(buf[:SectorSize], fileOff); err != nil {
			return 0, err
		}
		v.cipher.Decrypt(buf[:SectorSize], buf[:SectorSize], baseUnit)
	}
	if tail != 0 && (numSec > 1 || lead == 0) {
		lastOff := (numSec - 1) * SectorSize
		if _, err := v.file.ReadAt(buf[lastOff:lastOff+SectorSize], fileOff+lastOff); err != nil {
			return 0, err
		}
		v.cipher.Decrypt(buf[lastOff:lastOff+SectorSize], buf[lastOff:lastOff+SectorSize], baseUnit+uint64(numSec-1))
	}
	copy(buf[lead:lead+int64(len(p))], p)
	for i := int64(0); i < numSec; i++ {
		sec := buf[i*SectorSize : (i+1)*SectorSize]
		v.cipher.Encrypt(sec, sec, baseUnit+uint64(i))
	}
	if _, err := v.file.WriteAt(buf, fileOff); err != nil {
		return 0, err
	}
	return len(p), nil
}
