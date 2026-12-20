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
	"sync"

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
	DataOffset uint64 `json:"dataOffset"`
	DataSize   uint64 `json:"dataSize"`
	Flags      uint32 `json:"flags"`
}

func (h HeaderInfo) FormatText() string {
	return fmt.Sprintf(
		"Version: %d\nDriver req.: %x.%x\nSector size: %d [bytes]\nMK bits: %d\nCipher chain: %s\nCipher mode: xts-plain64\nPBKDF2 hash: %s\nVolume size: %d [bytes]",
		h.Version, h.MinVersion>>8, h.MinVersion&0xff, h.SectorSize, h.MKBits, h.Cipher, h.Hash, h.DataSize,
	)
}

type kdfSpec struct {
	name  string
	hash  func() hash.Hash
	iters int
}

var kdfs = []kdfSpec{
	{name: "sha512", hash: sha512.New, iters: 500000},
	{name: "sha256", hash: sha256.New, iters: 500000},
	{name: "ripemd160", hash: ripemd160.New, iters: 655331},
}

type cipherSpec struct {
	name      string
	newCipher func([]byte) (cipher.Block, error)
}

var ciphers = []cipherSpec{
	{name: "aes", newCipher: aes.NewCipher},
	{name: "twofish", newCipher: func(key []byte) (cipher.Block, error) { return twofish.NewCipher(key) }},
}

// Volume is an unlocked VeraCrypt container exposing a thread-safe decrypted
// block device over the underlying encrypted file.
type Volume struct {
	mu       sync.RWMutex
	file     *os.File
	readOnly bool
	closed   bool
	info     HeaderInfo
	cipher   *xts.Cipher
	keyBuf   []byte
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func buildHeaderPlain(dataOffset, dataSize uint64, masterKey []byte) []byte {
	plain := make([]byte, HeaderSize-SaltSize) // 448 bytes
	copy(plain[0:4], "VERA")
	binary.BigEndian.PutUint16(plain[4:6], 5)      // Header version 5
	binary.BigEndian.PutUint16(plain[6:8], 0x010b) // Min program version 1.0b
	// Master key area: plain[192:448] (256 bytes); first 64 bytes hold AES-256-XTS keys.
	_, _ = rand.Read(plain[192:448])
	copy(plain[192:192+len(masterKey)], masterKey)
	binary.BigEndian.PutUint32(plain[8:12], crc32.ChecksumIEEE(plain[192:448]))
	binary.BigEndian.PutUint64(plain[28:36], 0)          // hidden volume size = 0
	binary.BigEndian.PutUint64(plain[36:44], dataSize)   // volume size
	binary.BigEndian.PutUint64(plain[44:52], dataOffset) // encrypted area start
	binary.BigEndian.PutUint64(plain[52:60], dataSize)   // encrypted area length
	binary.BigEndian.PutUint32(plain[60:64], 0)          // flags
	binary.BigEndian.PutUint32(plain[64:68], SectorSize) // sector size
	binary.BigEndian.PutUint32(plain[188:192], crc32.ChecksumIEEE(plain[0:188]))
	return plain
}

func encryptHeader(password string, plain []byte) ([]byte, error) {
	header := make([]byte, HeaderSize)
	if _, err := rand.Read(header[:SaltSize]); err != nil {
		return nil, err
	}
	hk, err := pbkdf2.Key(sha512.New, password, header[:SaltSize], 500000, 64)
	if err != nil {
		return nil, err
	}
	defer wipe(hk)
	c, err := xts.NewCipher(aes.NewCipher, hk)
	if err != nil {
		return nil, err
	}
	c.Encrypt(header[SaltSize:], plain, 0)
	return header, nil
}

func parseHeader(raw []byte, password string) (HeaderInfo, []byte, cipherSpec, error) {
	if len(raw) != HeaderSize {
		return HeaderInfo{}, nil, cipherSpec{}, ErrInvalidVolume
	}
	salt := raw[:SaltSize]
	ct := raw[SaltSize:]
	plain := make([]byte, len(ct))
	defer wipe(plain)

	for _, kdf := range kdfs {
		hk, err := pbkdf2.Key(kdf.hash, password, salt, kdf.iters, 64)
		if err != nil {
			continue
		}
		for _, cs := range ciphers {
			c, err := xts.NewCipher(cs.newCipher, hk)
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
			volSize := binary.BigEndian.Uint64(plain[36:44])
			dataOff := binary.BigEndian.Uint64(plain[44:52])
			dataLen := binary.BigEndian.Uint64(plain[52:60])
			flags := binary.BigEndian.Uint32(plain[60:64])
			secSize := binary.BigEndian.Uint32(plain[64:68])
			if secSize != SectorSize || dataOff%SectorSize != 0 || dataLen == 0 || dataLen%SectorSize != 0 {
				wipe(hk)
				return HeaderInfo{}, nil, cipherSpec{}, ErrInvalidVolume
			}
			if volSize > 0 && volSize < dataLen {
				dataLen = volSize
			}
			mk := make([]byte, 64)
			copy(mk, plain[192:256])
			wipe(hk)
			return HeaderInfo{
				Version:    ver,
				MinVersion: minVer,
				SectorSize: secSize,
				MKBits:     len(mk) * 8,
				Cipher:     cs.name,
				Hash:       kdf.name,
				DataOffset: dataOff,
				DataSize:   dataLen,
				Flags:      flags,
			}, mk, cs, nil
		}
		wipe(hk)
	}
	return HeaderInfo{}, nil, cipherSpec{}, ErrInvalidPassword
}

// Create formats a new standard VeraCrypt container (AES-256-XTS, PBKDF2-SHA512)
// inside file with totalSize bytes and initializes a standard FAT32 filesystem
// inside the encrypted data region.
func Create(file *os.File, totalSize int64, password, label string) (*Volume, error) {
	if file == nil || password == "" || len(password) > 1024 {
		return nil, ErrInvalidVolume
	}
	if totalSize < MinVolumeSize || totalSize > MaxVolumeSize || totalSize%SectorSize != 0 {
		return nil, ErrInvalidVolume
	}
	dataSize := totalSize - DataStart - BackupReserve
	if dataSize < (2<<20) || dataSize%SectorSize != 0 {
		return nil, ErrInvalidVolume
	}
	if err := file.Truncate(totalSize); err != nil {
		return nil, err
	}
	masterKey := make([]byte, 64)
	if _, err := rand.Read(masterKey); err != nil {
		return nil, err
	}
	plain := buildHeaderPlain(DataStart, uint64(dataSize), masterKey)
	defer wipe(plain)

	primary, err := encryptHeader(password, plain)
	if err != nil {
		wipe(masterKey)
		return nil, err
	}
	backup, err := encryptHeader(password, plain)
	if err != nil {
		wipe(masterKey)
		return nil, err
	}

	// Fill header areas (0..DataStart and EOF-BackupReserve..EOF) with random bytes
	// then place primary header at 0 and backup header at EOF-BackupReserve.
	randPad := make([]byte, HeaderAreaLen)
	for _, off := range []int64{0, HeaderAreaLen, totalSize - BackupReserve, totalSize - HeaderAreaLen} {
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
	if _, err := file.WriteAt(backup, totalSize-BackupReserve); err != nil {
		wipe(masterKey)
		return nil, err
	}

	c, err := xts.NewCipher(aes.NewCipher, masterKey)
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
			MKBits:     512,
			Cipher:     "aes",
			Hash:       "sha512",
			DataOffset: DataStart,
			DataSize:   uint64(dataSize),
		},
	}
	if err := FormatFAT32(vol, label); err != nil {
		vol.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		vol.Close()
		return nil, err
	}
	return vol, nil
}

// Open unlocks an existing VeraCrypt container using password.
// The caller transfers ownership of file to Volume on success.
func Open(file *os.File, password string, readOnly bool) (*Volume, error) {
	if file == nil || password == "" || len(password) > 1024 {
		return nil, ErrInvalidVolume
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < DataStart+BackupReserve+SectorSize {
		return nil, ErrInvalidVolume
	}
	raw := make([]byte, HeaderSize)
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, HeaderSize), raw); err != nil {
		return nil, ErrInvalidVolume
	}
	info, mk, cs, err := parseHeader(raw, password)
	if err != nil && st.Size() >= BackupReserve+HeaderSize {
		// Fall back to backup header if primary header is damaged.
		if _, rerr := io.ReadFull(io.NewSectionReader(file, st.Size()-BackupReserve, HeaderSize), raw); rerr == nil {
			info, mk, cs, err = parseHeader(raw, password)
		}
	}
	if err != nil {
		return nil, err
	}
	if info.DataOffset+info.DataSize > uint64(st.Size()) {
		wipe(mk)
		return nil, ErrInvalidVolume
	}
	c, err := xts.NewCipher(cs.newCipher, mk)
	if err != nil {
		wipe(mk)
		return nil, err
	}
	return &Volume{
		file:     file,
		readOnly: readOnly,
		info:     info,
		cipher:   c,
		keyBuf:   mk,
	}, nil
}

// Inspect decrypts only the header without keeping the volume open.
func Inspect(file *os.File, password string) (HeaderInfo, error) {
	if file == nil || password == "" || len(password) > 1024 {
		return HeaderInfo{}, ErrInvalidVolume
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < HeaderSize {
		return HeaderInfo{}, ErrInvalidVolume
	}
	raw := make([]byte, HeaderSize)
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, HeaderSize), raw); err != nil {
		return HeaderInfo{}, ErrInvalidVolume
	}
	info, mk, _, err := parseHeader(raw, password)
	if err != nil && st.Size() >= BackupReserve+HeaderSize {
		if _, rerr := io.ReadFull(io.NewSectionReader(file, st.Size()-BackupReserve, HeaderSize), raw); rerr == nil {
			info, mk, _, err = parseHeader(raw, password)
		}
	}
	wipe(mk)
	return info, err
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
