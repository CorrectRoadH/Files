package veracrypt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

var (
	ErrUnsupportedFS = errors.New("卷内文件系统不受支持（支持标准 FAT12 / FAT16 / FAT32）")
	ErrNotEmpty      = errors.New("目录非空")
	ErrNoSpace       = errors.New("加密卷可用空间不足")
	ErrNameInvalid   = errors.New("文件名无效")
)

// Entry mirrors a file or directory inside a VeraCrypt FAT filesystem.
type Entry struct {
	Name      string
	Directory bool
	Size      int64
	Modified  time.Time
}

// BlockDevice is the underlying sector-addressable decrypted volume.
type BlockDevice interface {
	io.ReaderAt
	io.WriterAt
	Size() int64
	ReadOnly() bool
	Sync() error
}

const (
	attrReadOnly = 0x01
	attrHidden   = 0x02
	attrSystem   = 0x04
	attrVolumeID = 0x08
	attrDir      = 0x10
	attrArchive  = 0x20
	attrLFN      = 0x0F

	fat12EOC  = 0x0FF8
	fat16EOC  = 0xFFF8
	fat32EOC  = 0x0FFFFFF8
	fat32Mask = 0x0FFFFFFF
)

// FS is a thread-safe userspace FAT12/FAT16/FAT32 filesystem over a decrypted BlockDevice.
type FS struct {
	mu            sync.Mutex
	dev           BlockDevice
	fatBits       int // 12, 16, or 32
	bytesPerSec   uint32
	secPerClus    uint32
	reservedSecs  uint32
	numFATs       uint32
	rootEntCnt    uint32 // non-zero for FAT12/FAT16
	fatSz         uint32
	rootClus      uint32 // FAT32 root cluster
	rootDirSecs   uint32 // FAT12/FAT16 root dir sectors
	firstDataSec  uint32
	totalClusters uint32
	clusterSize   uint32
	fatOffset     int64
	fatBytes      int64
	rootDirOffset int64 // FAT12/FAT16 only
	fsInfoSec     uint32
	nextFreeHint  uint32

	// 64 KiB sector-aligned FAT window cache protected by f.mu.
	fatWin    []byte
	fatWinOff int64
	fatWinLen int
}

// FormatFAT32 formats dev with a standard FAT16 (< 36 MiB) or FAT32 (>= 36 MiB)
// filesystem compatible with VeraCrypt, Linux vfat, macOS, Windows, and mtools.
func FormatFAT32(dev BlockDevice, label string) error {
	if dev.ReadOnly() {
		return ErrReadOnly
	}
	totalBytes := dev.Size()
	totalSectors := uint32(totalBytes / SectorSize)
	if totalSectors < 4200 {
		return ErrInvalidVolume
	}
	cleanLabel := sanitizeVolumeLabel(label)
	// Use FAT32 whenever we can have >= 65525 clusters cleanly (>= 36 MiB).
	if totalBytes >= 36<<20 {
		return formatFAT32(dev, totalSectors, cleanLabel)
	}
	return formatFAT16(dev, totalSectors, cleanLabel)
}

func sanitizeVolumeLabel(label string) [11]byte {
	var out [11]byte
	for i := range out {
		out[i] = ' '
	}
	label = strings.ToUpper(strings.TrimSpace(label))
	if label == "" {
		label = "VERACRYPT"
	}
	j := 0
	for i := 0; i < len(label) && j < 11; i++ {
		c := label[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == ' ' {
			out[j] = c
			j++
		}
	}
	if j == 0 {
		copy(out[:], "VERACRYPT  ")
	}
	return out
}

func formatFAT16(dev BlockDevice, totalSectors uint32, label [11]byte) error {
	var secPerClus uint32 = 1
	switch {
	case totalSectors > 65536*4:
		secPerClus = 8
	case totalSectors > 65536*2:
		secPerClus = 4
	case totalSectors > 65536:
		secPerClus = 2
	default:
		secPerClus = 1
	}
	const (
		reserved   = uint32(1)
		numFATs    = uint32(2)
		rootEntCnt = uint32(512)
		rootSecs   = (rootEntCnt*32 + SectorSize - 1) / SectorSize // 32
	)
	// Calculate FAT size in sectors (2 bytes per cluster entry).
	tmp := totalSectors - reserved - rootSecs
	fatSz := (tmp/secPerClus*2 + SectorSize - 1) / SectorSize
	if fatSz == 0 {
		fatSz = 1
	}
	dataSecs := totalSectors - reserved - numFATs*fatSz - rootSecs
	clusters := dataSecs / secPerClus
	if clusters < 4085 || clusters >= 65525 {
		// Adjust secPerClus to land safely inside FAT16 cluster count range.
		secPerClus = max(1, dataSecs/32000)
		// round to power of two
		p := uint32(1)
		for p < secPerClus && p < 64 {
			p <<= 1
		}
		secPerClus = p
		fatSz = (tmp/secPerClus*2 + SectorSize - 1) / SectorSize
		if fatSz == 0 {
			fatSz = 1
		}
	}

	// Build boot sector.
	boot := make([]byte, SectorSize)
	boot[0], boot[1], boot[2] = 0xEB, 0x3C, 0x90
	copy(boot[3:11], "MSDOS5.0")
	binary.LittleEndian.PutUint16(boot[11:13], SectorSize)
	boot[13] = byte(secPerClus)
	binary.LittleEndian.PutUint16(boot[14:16], uint16(reserved))
	boot[16] = byte(numFATs)
	binary.LittleEndian.PutUint16(boot[17:19], uint16(rootEntCnt))
	if totalSectors < 65536 {
		binary.LittleEndian.PutUint16(boot[19:21], uint16(totalSectors))
	} else {
		binary.LittleEndian.PutUint32(boot[32:36], totalSectors)
	}
	boot[21] = 0xF8
	binary.LittleEndian.PutUint16(boot[22:24], uint16(fatSz))
	binary.LittleEndian.PutUint16(boot[24:26], 63)
	binary.LittleEndian.PutUint16(boot[26:28], 255)
	boot[36] = 0x80
	boot[38] = 0x29
	binary.LittleEndian.PutUint32(boot[39:43], uint32(time.Now().Unix()))
	copy(boot[43:54], label[:])
	copy(boot[54:62], "FAT16   ")
	boot[510], boot[511] = 0x55, 0xAA

	if _, err := dev.WriteAt(boot, 0); err != nil {
		return err
	}
	// Zero both FAT tables and root directory, then initialize FAT[0..1].
	zeroLen := int64(numFATs*fatSz+rootSecs) * SectorSize
	if err := zeroRegion(dev, int64(reserved)*SectorSize, zeroLen); err != nil {
		return err
	}
	fatInit := []byte{0xF8, 0xFF, 0xFF, 0xFF}
	for i := uint32(0); i < numFATs; i++ {
		off := int64(reserved+i*fatSz) * SectorSize
		if _, err := dev.WriteAt(fatInit, off); err != nil {
			return err
		}
	}
	// Write volume label entry in root directory.
	volEntry := make([]byte, 32)
	copy(volEntry[0:11], label[:])
	volEntry[11] = attrVolumeID
	rootOff := int64(reserved+numFATs*fatSz) * SectorSize
	_, err := dev.WriteAt(volEntry, rootOff)
	return err
}

func formatFAT32(dev BlockDevice, totalSectors uint32, label [11]byte) error {
	var secPerClus uint32 = 1
	switch {
	case totalSectors >= 16<<20: // >= 8 GiB
		secPerClus = 16
	case totalSectors >= 4<<20: // >= 2 GiB
		secPerClus = 8
	case totalSectors >= 512<<10: // >= 256 MiB
		secPerClus = 4
	case totalSectors >= 256<<10: // >= 128 MiB
		secPerClus = 2
	default:
		secPerClus = 1
	}
	const (
		reserved = uint32(32)
		numFATs  = uint32(2)
		rootClus = uint32(2)
	)
	tmpVal1 := totalSectors - reserved
	tmpVal2 := (256 * secPerClus) + numFATs
	tmpVal2 /= 2
	fatSz := (tmpVal1 + tmpVal2 - 1) / tmpVal2
	dataSecs := totalSectors - reserved - numFATs*fatSz
	clusters := dataSecs / secPerClus
	if clusters < 65525 {
		secPerClus = 1
		tmpVal2 = (256*secPerClus + numFATs) / 2
		fatSz = (tmpVal1 + tmpVal2 - 1) / tmpVal2
	}

	boot := make([]byte, SectorSize)
	boot[0], boot[1], boot[2] = 0xEB, 0x58, 0x90
	copy(boot[3:11], "MSDOS5.0")
	binary.LittleEndian.PutUint16(boot[11:13], SectorSize)
	boot[13] = byte(secPerClus)
	binary.LittleEndian.PutUint16(boot[14:16], uint16(reserved))
	boot[16] = byte(numFATs)
	boot[21] = 0xF8
	binary.LittleEndian.PutUint16(boot[24:26], 63)
	binary.LittleEndian.PutUint16(boot[26:28], 255)
	binary.LittleEndian.PutUint32(boot[32:36], totalSectors)
	binary.LittleEndian.PutUint32(boot[36:40], fatSz)
	binary.LittleEndian.PutUint32(boot[44:48], rootClus)
	binary.LittleEndian.PutUint16(boot[48:50], 1) // FSInfo sector
	binary.LittleEndian.PutUint16(boot[50:52], 6) // Backup boot sector
	boot[64] = 0x80
	boot[66] = 0x29
	binary.LittleEndian.PutUint32(boot[67:71], uint32(time.Now().Unix()))
	copy(boot[71:82], label[:])
	copy(boot[82:90], "FAT32   ")
	boot[510], boot[511] = 0x55, 0xAA

	fsInfo := make([]byte, SectorSize)
	binary.LittleEndian.PutUint32(fsInfo[0:4], 0x41615252)
	binary.LittleEndian.PutUint32(fsInfo[484:488], 0x61417272)
	freeClus := (totalSectors-reserved-numFATs*fatSz)/secPerClus - 1
	binary.LittleEndian.PutUint32(fsInfo[488:492], freeClus)
	binary.LittleEndian.PutUint32(fsInfo[492:496], 3)
	binary.LittleEndian.PutUint32(fsInfo[508:512], 0xAA550000)

	// Zero reserved sectors, both FATs, and root cluster.
	if err := zeroRegion(dev, 0, int64(reserved+numFATs*fatSz+secPerClus)*SectorSize); err != nil {
		return err
	}
	if _, err := dev.WriteAt(boot, 0); err != nil {
		return err
	}
	if _, err := dev.WriteAt(fsInfo, SectorSize); err != nil {
		return err
	}
	if _, err := dev.WriteAt(boot, 6*SectorSize); err != nil {
		return err
	}
	if _, err := dev.WriteAt(fsInfo, 7*SectorSize); err != nil {
		return err
	}
	// Initialize FAT[0], FAT[1], FAT[2] (root cluster EOC).
	var fatInit [12]byte
	binary.LittleEndian.PutUint32(fatInit[0:4], 0x0FFFFFF8)
	binary.LittleEndian.PutUint32(fatInit[4:8], 0x0FFFFFFF)
	binary.LittleEndian.PutUint32(fatInit[8:12], 0x0FFFFFFF)
	for i := uint32(0); i < numFATs; i++ {
		off := int64(reserved+i*fatSz) * SectorSize
		if _, err := dev.WriteAt(fatInit[:], off); err != nil {
			return err
		}
	}
	volEntry := make([]byte, 32)
	copy(volEntry[0:11], label[:])
	volEntry[11] = attrVolumeID
	rootOff := int64(reserved+numFATs*fatSz) * SectorSize
	_, err := dev.WriteAt(volEntry, rootOff)
	return err
}

func zeroRegion(dev BlockDevice, off, length int64) error {
	zeros := make([]byte, 64<<10)
	for rem := length; rem > 0; {
		n := int64(len(zeros))
		if n > rem {
			n = rem
		}
		if _, err := dev.WriteAt(zeros[:n], off); err != nil {
			return err
		}
		off += n
		rem -= n
	}
	return nil
}

// OpenFS mounts a FAT16/FAT32 filesystem from an unlocked BlockDevice.
func OpenFS(dev BlockDevice) (*FS, error) {
	boot := make([]byte, SectorSize)
	if _, err := dev.ReadAt(boot, 0); err != nil {
		return nil, ErrUnsupportedFS
	}
	if boot[510] != 0x55 || boot[511] != 0xAA {
		return nil, ErrUnsupportedFS
	}
	bps := uint32(binary.LittleEndian.Uint16(boot[11:13]))
	spc := uint32(boot[13])
	rsvd := uint32(binary.LittleEndian.Uint16(boot[14:16]))
	nfats := uint32(boot[16])
	rootEnt := uint32(binary.LittleEndian.Uint16(boot[17:19]))
	tot16 := uint32(binary.LittleEndian.Uint16(boot[19:21]))
	fat16 := uint32(binary.LittleEndian.Uint16(boot[22:24]))
	tot32 := binary.LittleEndian.Uint32(boot[32:36])
	fat32 := binary.LittleEndian.Uint32(boot[36:40])

	if bps != SectorSize || spc == 0 || (spc&(spc-1)) != 0 || rsvd == 0 || nfats == 0 || nfats > 4 {
		return nil, ErrUnsupportedFS
	}
	totalSecs := tot16
	if totalSecs == 0 {
		totalSecs = tot32
	}
	fatSz := fat16
	if fatSz == 0 {
		fatSz = fat32
	}
	if totalSecs == 0 || fatSz == 0 || int64(totalSecs)*int64(bps) > dev.Size() {
		return nil, ErrUnsupportedFS
	}
	rootDirSecs := (rootEnt*32 + bps - 1) / bps
	firstData := rsvd + nfats*fatSz + rootDirSecs
	if firstData >= totalSecs {
		return nil, ErrUnsupportedFS
	}
	dataSecs := totalSecs - firstData
	totalClus := dataSecs / spc
	if totalClus < 2 {
		return nil, ErrUnsupportedFS
	}
	fatBits := 16
	switch {
	case fat16 == 0 && rootEnt == 0:
		fatBits = 32
	case totalClus < 4085:
		fatBits = 12
	case totalClus >= 65525:
		fatBits = 32
	}
	rootClus := uint32(0)
	fsInfoSec := uint32(0)
	if fatBits == 32 {
		rootClus = binary.LittleEndian.Uint32(boot[44:48]) & fat32Mask
		fsInfoSec = uint32(binary.LittleEndian.Uint16(boot[48:50]))
		if rootClus < 2 || rootClus >= totalClus+2 {
			return nil, ErrUnsupportedFS
		}
	}
	return &FS{
		dev:           dev,
		fatBits:       fatBits,
		bytesPerSec:   bps,
		secPerClus:    spc,
		reservedSecs:  rsvd,
		numFATs:       nfats,
		rootEntCnt:    rootEnt,
		fatSz:         fatSz,
		rootClus:      rootClus,
		rootDirSecs:   rootDirSecs,
		firstDataSec:  firstData,
		totalClusters: totalClus,
		clusterSize:   bps * spc,
		fatOffset:     int64(rsvd) * int64(bps),
		fatBytes:      int64(fatSz) * int64(bps),
		rootDirOffset: int64(rsvd+nfats*fatSz) * int64(bps),
		fsInfoSec:     fsInfoSec,
		nextFreeHint:  2,
	}, nil
}

func (f *FS) Type() string {
	switch f.fatBits {
	case 32:
		return "FAT32"
	case 12:
		return "FAT12"
	default:
		return "FAT16"
	}
}

func (f *FS) clusterOffset(c uint32) int64 {
	return int64(f.firstDataSec+(c-2)*f.secPerClus) * int64(f.bytesPerSec)
}

func (f *FS) isEOC(val uint32) bool {
	switch f.fatBits {
	case 32:
		return val >= fat32EOC
	case 12:
		return val >= fat12EOC
	default:
		return val >= fat16EOC
	}
}

func (f *FS) eocVal() uint32 {
	switch f.fatBits {
	case 32:
		return 0x0FFFFFFF
	case 12:
		return 0x0FFF
	default:
		return 0xFFFF
	}
}

const fatWindowSize = 64 << 10

func (f *FS) readFATWindow(off, size int64) ([]byte, error) {
	if off < 0 || off+size > f.fatBytes {
		return nil, ErrUnsupportedFS
	}
	if f.fatWinLen == 0 || off < f.fatWinOff || off+size > f.fatWinOff+int64(f.fatWinLen) {
		winOff := (off / SectorSize) * SectorSize
		winSize := min(int64(fatWindowSize), f.fatBytes-winOff)
		if winSize < size {
			return nil, ErrUnsupportedFS
		}
		if cap(f.fatWin) < int(winSize) {
			f.fatWin = make([]byte, winSize)
		} else {
			f.fatWin = f.fatWin[:winSize]
		}
		if _, err := f.dev.ReadAt(f.fatWin, f.fatOffset+winOff); err != nil {
			f.fatWinLen = 0
			return nil, err
		}
		f.fatWinOff = winOff
		f.fatWinLen = int(winSize)
	}
	rel := off - f.fatWinOff
	return f.fatWin[rel : rel+size], nil
}

func (f *FS) getFATCached(c uint32) (uint32, error) {
	if c < 2 || c >= f.totalClusters+2 {
		return 0, ErrUnsupportedFS
	}
	switch f.fatBits {
	case 32:
		b, err := f.readFATWindow(int64(c)*4, 4)
		if err != nil {
			return 0, err
		}
		return binary.LittleEndian.Uint32(b) & fat32Mask, nil
	case 12:
		b, err := f.readFATWindow(int64(c+c/2), 2)
		if err != nil {
			return 0, err
		}
		v := uint32(binary.LittleEndian.Uint16(b))
		if c&1 == 1 {
			return v >> 4, nil
		}
		return v & 0x0FFF, nil
	default:
		b, err := f.readFATWindow(int64(c)*2, 2)
		if err != nil {
			return 0, err
		}
		return uint32(binary.LittleEndian.Uint16(b)), nil
	}
}

func (f *FS) getFAT(c uint32) (uint32, error) {
	return f.getFATCached(c)
}

func (f *FS) setFAT(c, val uint32) error {
	if c < 2 || c >= f.totalClusters+2 {
		return ErrUnsupportedFS
	}
	f.fatWinLen = 0
	switch f.fatBits {
	case 32:
		var cur [4]byte
		if _, err := f.dev.ReadAt(cur[:], f.fatOffset+int64(c)*4); err != nil {
			return err
		}
		top := binary.LittleEndian.Uint32(cur[:]) & 0xF0000000
		binary.LittleEndian.PutUint32(cur[:], top|(val&fat32Mask))
		for i := uint32(0); i < f.numFATs; i++ {
			off := f.fatOffset + int64(i)*f.fatBytes + int64(c)*4
			if _, err := f.dev.WriteAt(cur[:], off); err != nil {
				return err
			}
		}
		return nil
	case 12:
		pos := int64(c + c/2)
		var cur [2]byte
		if _, err := f.dev.ReadAt(cur[:], f.fatOffset+pos); err != nil {
			return err
		}
		v := binary.LittleEndian.Uint16(cur[:])
		if c&1 == 1 {
			v = (v & 0x000F) | uint16((val&0x0FFF)<<4)
		} else {
			v = (v & 0xF000) | uint16(val&0x0FFF)
		}
		binary.LittleEndian.PutUint16(cur[:], v)
		for i := uint32(0); i < f.numFATs; i++ {
			off := f.fatOffset + int64(i)*f.fatBytes + pos
			if _, err := f.dev.WriteAt(cur[:], off); err != nil {
				return err
			}
		}
		return nil
	default:
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], uint16(val))
		for i := uint32(0); i < f.numFATs; i++ {
			off := f.fatOffset + int64(i)*f.fatBytes + int64(c)*2
			if _, err := f.dev.WriteAt(b[:], off); err != nil {
				return err
			}
		}
		return nil
	}
}

func (f *FS) readClusterChain(start uint32) ([]uint32, error) {
	if start < 2 {
		return nil, nil
	}
	var chain []uint32
	seen := make(map[uint32]bool)
	c := start
	for c >= 2 && c < f.totalClusters+2 {
		if seen[c] {
			return nil, ErrUnsupportedFS
		}
		seen[c] = true
		chain = append(chain, c)
		next, err := f.getFAT(c)
		if err != nil {
			return nil, err
		}
		if f.isEOC(next) {
			return chain, nil
		}
		if next < 2 {
			return chain, nil
		}
		c = next
	}
	return chain, nil
}

func (f *FS) allocCluster() (uint32, error) {
	total := f.totalClusters
	if f.nextFreeHint < 2 || f.nextFreeHint >= total+2 {
		f.nextFreeHint = 2
	}
	if f.fatBits == 12 {
		for pass := 0; pass < 2; pass++ {
			start, end := f.nextFreeHint, total+2
			if pass == 1 {
				start, end = 2, f.nextFreeHint
			}
			for c := start; c < end; c++ {
				v, err := f.getFAT(c)
				if err != nil {
					return 0, err
				}
				if v == 0 {
					if err := f.setFAT(c, f.eocVal()); err != nil {
						return 0, err
					}
					f.nextFreeHint = c + 1
					if f.nextFreeHint >= total+2 {
						f.nextFreeHint = 2
					}
					return c, nil
				}
			}
		}
		return 0, ErrNoSpace
	}
	// Read FAT in 64KiB chunks for fast allocation.
	entrySz := int64(2)
	if f.fatBits == 32 {
		entrySz = 4
	}
	chunkEntries := uint32(65536 / entrySz)
	buf := make([]byte, 65536)

	for pass := 0; pass < 2; pass++ {
		start := f.nextFreeHint
		end := total + 2
		if pass == 1 {
			start = 2
			end = f.nextFreeHint
		}
		for base := start; base < end; base += chunkEntries {
			cnt := min(chunkEntries, end-base)
			nBytes := int64(cnt) * entrySz
			if _, err := f.dev.ReadAt(buf[:nBytes], f.fatOffset+int64(base)*entrySz); err != nil {
				return 0, err
			}
			for i := uint32(0); i < cnt; i++ {
				var v uint32
				if f.fatBits == 32 {
					v = binary.LittleEndian.Uint32(buf[i*4:i*4+4]) & fat32Mask
				} else {
					v = uint32(binary.LittleEndian.Uint16(buf[i*2 : i*2+2]))
				}
				if v == 0 {
					c := base + i
					if err := f.setFAT(c, f.eocVal()); err != nil {
						return 0, err
					}
					f.nextFreeHint = c + 1
					if f.nextFreeHint >= total+2 {
						f.nextFreeHint = 2
					}
					return c, nil
				}
			}
		}
	}
	return 0, ErrNoSpace
}

func (f *FS) freeChain(start uint32) error {
	if start < 2 {
		return nil
	}
	chain, err := f.readClusterChain(start)
	if err != nil {
		return err
	}
	if len(chain) == 0 {
		return nil
	}
	batch := newFATBatch(f)
	for _, c := range chain {
		if err := batch.setEntry(c, 0); err != nil {
			return err
		}
		if c < f.nextFreeHint {
			f.nextFreeHint = c
		}
	}
	return batch.flush(false)
}

// FreeSpace scans the FAT table and returns (freeBytes, totalBytes).
func (f *FS) FreeSpace() (int64, int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fatBits == 12 {
		var freeClus int64
		for c := uint32(2); c < f.totalClusters+2; c++ {
			if v, err := f.getFAT(c); err == nil && v == 0 {
				freeClus++
			}
		}
		return freeClus * int64(f.clusterSize), int64(f.totalClusters) * int64(f.clusterSize)
	}
	entrySz := int64(2)
	if f.fatBits == 32 {
		entrySz = 4
	}
	chunkEntries := uint32(65536 / entrySz)
	buf := make([]byte, 65536)
	var freeClus int64
	end := f.totalClusters + 2
	for base := uint32(2); base < end; base += chunkEntries {
		cnt := min(chunkEntries, end-base)
		nBytes := int64(cnt) * entrySz
		if _, err := f.dev.ReadAt(buf[:nBytes], f.fatOffset+int64(base)*entrySz); err != nil {
			break
		}
		for i := uint32(0); i < cnt; i++ {
			var v uint32
			if f.fatBits == 32 {
				v = binary.LittleEndian.Uint32(buf[i*4:i*4+4]) & fat32Mask
			} else {
				v = uint32(binary.LittleEndian.Uint16(buf[i*2 : i*2+2]))
			}
			if v == 0 {
				freeClus++
			}
		}
	}
	return freeClus * int64(f.clusterSize), int64(f.totalClusters) * int64(f.clusterSize)
}

type dirRef struct {
	isFAT16Root bool
	cluster     uint32
}

func (f *FS) rootRef() dirRef {
	if f.fatBits == 32 {
		return dirRef{cluster: f.rootClus}
	}
	return dirRef{isFAT16Root: true}
}

type rawDirEntry struct {
	name       string
	shortName  [11]byte
	attr       byte
	cluster    uint32
	size       uint32
	modTime    time.Time
	slotStart  int // index of first LFN (or 8.3 if no LFN)
	slotEnd    int // index of 8.3 entry (inclusive)
}

func (f *FS) readDirBytes(d dirRef) ([]byte, []uint32, error) {
	if d.isFAT16Root {
		b := make([]byte, int(f.rootDirSecs)*int(f.bytesPerSec))
		if _, err := f.dev.ReadAt(b, f.rootDirOffset); err != nil {
			return nil, nil, err
		}
		return b, nil, nil
	}
	chain, err := f.readClusterChain(d.cluster)
	if err != nil {
		return nil, nil, err
	}
	b := make([]byte, len(chain)*int(f.clusterSize))
	for i, c := range chain {
		if _, err := f.dev.ReadAt(b[i*int(f.clusterSize):(i+1)*int(f.clusterSize)], f.clusterOffset(c)); err != nil {
			return nil, nil, err
		}
	}
	return b, chain, nil
}

func (f *FS) writeDirSlot(d dirRef, chain []uint32, slotIdx int, data []byte) error {
	if d.isFAT16Root {
		off := f.rootDirOffset + int64(slotIdx)*32
		_, err := f.dev.WriteAt(data, off)
		return err
	}
	slotsPerClus := int(f.clusterSize / 32)
	ci := slotIdx / slotsPerClus
	inClus := (slotIdx % slotsPerClus) * 32
	if ci >= len(chain) {
		return ErrNoSpace
	}
	_, err := f.dev.WriteAt(data, f.clusterOffset(chain[ci])+int64(inClus))
	return err
}

func lfnChecksum(short [11]byte) byte {
	var sum byte
	for _, b := range short {
		sum = ((sum & 1) << 7) + (sum >> 1) + b
	}
	return sum
}

func decodeLFN(lfnSlots [][]byte) string {
	var units []uint16
	// lfnSlots are stored in disk order (highest seq first), reverse them.
	for i := len(lfnSlots) - 1; i >= 0; i-- {
		s := lfnSlots[i]
		offsets := [13]int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30}
		for _, o := range offsets {
			u := binary.LittleEndian.Uint16(s[o : o+2])
			if u == 0x0000 || u == 0xFFFF {
				return string(utf16.Decode(units))
			}
			units = append(units, u)
		}
	}
	return string(utf16.Decode(units))
}

func decodeShortName(raw [11]byte, ntRes byte) string {
	base := strings.TrimRight(string(raw[0:8]), " ")
	ext := strings.TrimRight(string(raw[8:11]), " ")
	if ntRes&0x08 != 0 {
		base = strings.ToLower(base)
	}
	if ntRes&0x10 != 0 {
		ext = strings.ToLower(ext)
	}
	if ext != "" {
		return base + "." + ext
	}
	return base
}

func decodeDOSTime(t, d uint16) time.Time {
	sec := int(t&0x1F) * 2
	min := int((t >> 5) & 0x3F)
	hour := int((t >> 11) & 0x1F)
	day := int(d & 0x1F)
	mon := int((d >> 5) & 0x0F)
	year := int((d>>9)&0x7F) + 1980
	if mon < 1 || mon > 12 || day < 1 || day > 31 {
		return time.Unix(0, 0).UTC()
	}
	return time.Date(year, time.Month(mon), day, hour, min, sec, 0, time.UTC)
}

func encodeDOSTime(tm time.Time) (uint16, uint16) {
	tm = tm.UTC()
	y := tm.Year()
	if y < 1980 {
		y = 1980
	} else if y > 2107 {
		y = 2107
	}
	d := uint16(((y - 1980) << 9) | (int(tm.Month()) << 5) | tm.Day())
	t := uint16((tm.Hour() << 11) | (tm.Minute() << 5) | (tm.Second() / 2))
	return t, d
}

func (f *FS) parseDir(b []byte) []rawDirEntry {
	var out []rawDirEntry
	var lfnBuf [][]byte
	lfnStart := -1
	lfnCksum := byte(0)

	total := len(b) / 32
	for i := 0; i < total; i++ {
		e := b[i*32 : (i+1)*32]
		if e[0] == 0x00 {
			break
		}
		if e[0] == 0xE5 {
			lfnBuf = nil
			lfnStart = -1
			continue
		}
		attr := e[11]
		if attr == attrLFN {
			if e[0]&0x40 != 0 {
				lfnBuf = [][]byte{e}
				lfnStart = i
				lfnCksum = e[13]
			} else if lfnStart >= 0 && e[13] == lfnCksum {
				lfnBuf = append(lfnBuf, e)
			} else {
				lfnBuf = nil
				lfnStart = -1
			}
			continue
		}
		if attr&attrVolumeID != 0 {
			lfnBuf = nil
			lfnStart = -1
			continue
		}
		var sn [11]byte
		copy(sn[:], e[0:11])
		name := ""
		slotStart := i
		if len(lfnBuf) > 0 && lfnChecksum(sn) == lfnCksum {
			name = decodeLFN(lfnBuf)
			slotStart = lfnStart
		}
		if name == "" {
			name = decodeShortName(sn, e[12])
		}
		lfnBuf = nil
		lfnStart = -1
		if name == "." || name == ".." {
			continue
		}
		hi := uint32(binary.LittleEndian.Uint16(e[20:22]))
		lo := uint32(binary.LittleEndian.Uint16(e[26:28]))
		clus := lo
		if f.fatBits == 32 {
			clus |= hi << 16
		}
		mod := decodeDOSTime(binary.LittleEndian.Uint16(e[22:24]), binary.LittleEndian.Uint16(e[24:26]))
		out = append(out, rawDirEntry{
			name:      name,
			shortName: sn,
			attr:      attr,
			cluster:   clus,
			size:      binary.LittleEndian.Uint32(e[28:32]),
			modTime:   mod,
			slotStart: slotStart,
			slotEnd:   i,
		})
	}
	return out
}

func (f *FS) resolveDir(parts []string) (dirRef, error) {
	cur := f.rootRef()
	for _, part := range parts {
		b, _, err := f.readDirBytes(cur)
		if err != nil {
			return dirRef{}, err
		}
		entries := f.parseDir(b)
		found := false
		for _, e := range entries {
			if strings.EqualFold(e.name, part) {
				if e.attr&attrDir == 0 {
					return dirRef{}, fs.ErrInvalid
				}
				if e.cluster == 0 {
					cur = f.rootRef()
				} else {
					cur = dirRef{cluster: e.cluster}
				}
				found = true
				break
			}
		}
		if !found {
			return dirRef{}, fs.ErrNotExist
		}
	}
	return cur, nil
}

func (f *FS) findEntry(parts []string) (dirRef, rawDirEntry, error) {
	if len(parts) == 0 {
		return dirRef{}, rawDirEntry{}, fs.ErrInvalid
	}
	dir, err := f.resolveDir(parts[:len(parts)-1])
	if err != nil {
		return dirRef{}, rawDirEntry{}, err
	}
	b, _, err := f.readDirBytes(dir)
	if err != nil {
		return dirRef{}, rawDirEntry{}, err
	}
	target := parts[len(parts)-1]
	for _, e := range f.parseDir(b) {
		if strings.EqualFold(e.name, target) {
			return dir, e, nil
		}
	}
	return dir, rawDirEntry{}, fs.ErrNotExist
}

// List returns sorted entries inside directory path.
func (f *FS) List(path []string) ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dir, err := f.resolveDir(path)
	if err != nil {
		return nil, err
	}
	b, _, err := f.readDirBytes(dir)
	if err != nil {
		return nil, err
	}
	raw := f.parseDir(b)
	out := make([]Entry, 0, len(raw))
	for _, e := range raw {
		out = append(out, Entry{
			Name:      e.name,
			Directory: e.attr&attrDir != 0,
			Size:      int64(e.size),
			Modified:  e.modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Directory != out[j].Directory {
			return out[i].Directory
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Stat returns metadata for a file or directory.
func (f *FS) Stat(path []string) (Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(path) == 0 {
		return Entry{Name: "/", Directory: true, Modified: time.Now().UTC()}, nil
	}
	_, e, err := f.findEntry(path)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		Name:      e.name,
		Directory: e.attr&attrDir != 0,
		Size:      int64(e.size),
		Modified:  e.modTime,
	}, nil
}

// Read returns the full bytes of a file up to maxBytes (0 = unlimited).
func (f *FS) Read(path []string, maxBytes int64) ([]byte, Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, e, err := f.findEntry(path)
	if err != nil {
		return nil, Entry{}, err
	}
	if e.attr&attrDir != 0 {
		return nil, Entry{}, fs.ErrInvalid
	}
	if maxBytes > 0 && int64(e.size) > maxBytes {
		return nil, Entry{}, ErrInvalidVolume
	}
	var buf bytes.Buffer
	buf.Grow(int(e.size))
	if err := f.copyFileLocked(e, &buf); err != nil {
		return nil, Entry{}, err
	}
	return buf.Bytes(), Entry{Name: e.name, Size: int64(e.size), Modified: e.modTime}, nil
}

// ReadTo streams file contents into w.
func (f *FS) ReadTo(path []string, w io.Writer) (Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, e, err := f.findEntry(path)
	if err != nil {
		return Entry{}, err
	}
	if e.attr&attrDir != 0 {
		return Entry{}, fs.ErrInvalid
	}
	if err := f.copyFileLocked(e, w); err != nil {
		return Entry{}, err
	}
	return Entry{Name: e.name, Size: int64(e.size), Modified: e.modTime}, nil
}

// OpenSection returns a ReadSeeker (backed by cluster map) for HTTP Range streaming.
type FileReader struct {
	fs      *FS
	chain   []uint32
	size    int64
	modTime time.Time
	name    string
	offset  int64
}

func (f *FS) OpenFile(path []string) (*FileReader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, e, err := f.findEntry(path)
	if err != nil {
		return nil, err
	}
	if e.attr&attrDir != 0 {
		return nil, fs.ErrInvalid
	}
	chain, err := f.readClusterChain(e.cluster)
	if err != nil {
		return nil, err
	}
	return &FileReader{
		fs:      f,
		chain:   chain,
		size:    int64(e.size),
		modTime: e.modTime,
		name:    e.name,
	}, nil
}

func (r *FileReader) Name() string       { return r.name }
func (r *FileReader) Size() int64        { return r.size }
func (r *FileReader) ModTime() time.Time { return r.modTime }

func (r *FileReader) Read(p []byte) (int, error) {
	if r.offset >= r.size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if r.offset+want > r.size {
		want = r.size - r.offset
	}
	const maxCoalesceBytes = int64(1 << 20)
	cs := int64(r.fs.clusterSize)
	written := 0
	for want > 0 {
		ci := int(r.offset / cs)
		if ci >= len(r.chain) {
			break
		}
		inClus := r.offset % cs
		runCap := min(want, maxCoalesceBytes)
		runLen := cs - inClus
		endCi := ci
		for runLen < runCap && endCi+1 < len(r.chain) && r.chain[endCi+1] == r.chain[endCi]+1 {
			endCi++
			runLen += cs
		}
		n := min(runCap, runLen)
		got, err := r.fs.dev.ReadAt(p[written:written+int(n)], r.fs.clusterOffset(r.chain[ci])+inClus)
		written += got
		r.offset += int64(got)
		want -= int64(got)
		if err != nil {
			if written > 0 && errors.Is(err, io.EOF) {
				return written, nil
			}
			return written, err
		}
		if got == 0 {
			break
		}
	}
	if written == 0 {
		return 0, io.EOF
	}
	return written, nil
}

func (r *FileReader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.offset + offset
	case io.SeekEnd:
		next = r.size + offset
	default:
		return 0, fs.ErrInvalid
	}
	if next < 0 {
		return 0, fs.ErrInvalid
	}
	r.offset = next
	return next, nil
}

func (f *FS) copyFileLocked(e rawDirEntry, w io.Writer) error {
	if e.size == 0 || e.cluster < 2 {
		return nil
	}
	chain, err := f.readClusterChain(e.cluster)
	if err != nil {
		return err
	}
	buf := make([]byte, f.clusterSize)
	rem := int64(e.size)
	for _, c := range chain {
		if rem <= 0 {
			break
		}
		if _, err := f.dev.ReadAt(buf, f.clusterOffset(c)); err != nil {
			return err
		}
		n := min(rem, int64(f.clusterSize))
		if _, err := w.Write(buf[:n]); err != nil {
			return err
		}
		rem -= n
	}
	return nil
}

func validFATName(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." {
		return false
	}
	if strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\:*?"<>|`+"\x00") {
		return false
	}
	return true
}

func makeShortName(name string, existing map[[11]byte]bool) [11]byte {
	var base, ext string
	if idx := strings.LastIndex(name, "."); idx > 0 {
		base = name[:idx]
		ext = name[idx+1:]
	} else {
		base = name
	}
	clean := func(s string, maxLen int) string {
		var b strings.Builder
		for _, r := range strings.ToUpper(s) {
			if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '$' || r == '~' {
				b.WriteRune(r)
				if b.Len() >= maxLen {
					break
				}
			}
		}
		return b.String()
	}
	bPart := clean(base, 6)
	if bPart == "" {
		bPart = "FILE"
	}
	ePart := clean(ext, 3)

	format := func(b, e string) [11]byte {
		var out [11]byte
		for i := range out {
			out[i] = ' '
		}
		copy(out[0:8], b)
		copy(out[8:11], e)
		return out
	}

	for n := 1; n < 999999; n++ {
		suf := "~" + itoa(n)
		pref := bPart
		if len(pref)+len(suf) > 8 {
			pref = pref[:8-len(suf)]
		}
		cand := format(pref+suf, ePart)
		if !existing[cand] {
			return cand
		}
	}
	return format("FILE~1", ePart)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func buildDirEntries(name string, short [11]byte, attr byte, cluster uint32, size uint32, now time.Time) [][]byte {
	units := utf16.Encode([]rune(name))
	numLFN := (len(units) + 12) / 13
	if numLFN == 0 {
		numLFN = 1
	}
	cksum := lfnChecksum(short)
	slots := make([][]byte, 0, numLFN+1)
	for seq := numLFN; seq >= 1; seq-- {
		s := make([]byte, 32)
		ord := byte(seq)
		if seq == numLFN {
			ord |= 0x40
		}
		s[0] = ord
		s[11] = attrLFN
		s[13] = cksum
		start := (seq - 1) * 13
		offsets := [13]int{1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30}
		for k := 0; k < 13; k++ {
			var u uint16
			idx := start + k
			switch {
			case idx < len(units):
				u = units[idx]
			case idx == len(units):
				u = 0x0000
			default:
				u = 0xFFFF
			}
			binary.LittleEndian.PutUint16(s[offsets[k]:offsets[k]+2], u)
		}
		slots = append(slots, s)
	}
	e := make([]byte, 32)
	copy(e[0:11], short[:])
	e[11] = attr
	t, d := encodeDOSTime(now)
	binary.LittleEndian.PutUint16(e[14:16], t)
	binary.LittleEndian.PutUint16(e[16:18], d)
	binary.LittleEndian.PutUint16(e[18:20], d)
	binary.LittleEndian.PutUint16(e[20:22], uint16(cluster>>16))
	binary.LittleEndian.PutUint16(e[22:24], t)
	binary.LittleEndian.PutUint16(e[24:26], d)
	binary.LittleEndian.PutUint16(e[26:28], uint16(cluster&0xFFFF))
	binary.LittleEndian.PutUint32(e[28:32], size)
	slots = append(slots, e)
	return slots
}

func (f *FS) insertDirEntries(d dirRef, name string, attr byte, cluster, size uint32, now time.Time) error {
	b, chain, err := f.readDirBytes(d)
	if err != nil {
		return err
	}
	existing := make(map[[11]byte]bool)
	for _, e := range f.parseDir(b) {
		existing[e.shortName] = true
	}
	short := makeShortName(name, existing)
	slots := buildDirEntries(name, short, attr, cluster, size, now)
	need := len(slots)

	totalSlots := len(b) / 32
	runStart := -1
	runLen := 0
	for i := 0; i < totalSlots; i++ {
		first := b[i*32]
		if first == 0x00 || first == 0xE5 {
			if runStart < 0 {
				runStart = i
			}
			runLen++
			if runLen >= need {
				break
			}
		} else {
			runStart = -1
			runLen = 0
		}
	}
	if runLen < need {
		if d.isFAT16Root {
			return ErrNoSpace
		}
		// Extend directory cluster chain.
		newClus, err := f.allocCluster()
		if err != nil {
			return err
		}
		if err := zeroRegion(f.dev, f.clusterOffset(newClus), int64(f.clusterSize)); err != nil {
			_ = f.setFAT(newClus, 0)
			return err
		}
		if err := f.setFAT(chain[len(chain)-1], newClus); err != nil {
			_ = f.setFAT(newClus, 0)
			return err
		}
		chain = append(chain, newClus)
		if runStart < 0 {
			runStart = totalSlots
		}
	}
	for i, s := range slots {
		if err := f.writeDirSlot(d, chain, runStart+i, s); err != nil {
			return err
		}
	}
	return nil
}

func (f *FS) markDeleted(d dirRef, e rawDirEntry) error {
	_, chain, err := f.readDirBytes(d)
	if err != nil {
		return err
	}
	del := []byte{0xE5}
	for i := e.slotStart; i <= e.slotEnd; i++ {
		if err := f.writeDirSlot(d, chain, i, del); err != nil {
			return err
		}
	}
	return nil
}

const (
	fatWriteMinBatchBytes = 64 << 10
	fatWriteMaxBatchBytes = 1 << 20
	fatFlushMaxRunBytes   = 256 << 10
)

type fatBatch struct {
	f         *FS
	dirty     map[uint32][]byte // FAT sector index (0..fatSz-1) -> 512B buffer
	scanBuf   []byte            // 64 KiB sector-aligned FAT scan window
	winSec    uint32            // first FAT sector loaded in scanBuf
	winSecs   uint32            // number of FAT sectors loaded in scanBuf
	cursor    uint32            // next cluster candidate to inspect
	startHint uint32            // cluster where scan started
	wrapped   bool              // true after cursor wraps to cluster 2
	origHint  uint32            // saved f.nextFreeHint for rollback
}

func newFATBatch(f *FS) *fatBatch {
	hint := f.nextFreeHint
	if hint < 2 || hint >= f.totalClusters+2 {
		hint = 2
	}
	return &fatBatch{
		f:         f,
		dirty:     make(map[uint32][]byte),
		cursor:    hint,
		startHint: hint,
		origHint:  f.nextFreeHint,
	}
}

func (b *fatBatch) loadScanWindow(secIdx uint32) error {
	if secIdx >= b.f.fatSz {
		return ErrUnsupportedFS
	}
	if b.winSecs > 0 && secIdx >= b.winSec && secIdx < b.winSec+b.winSecs {
		return nil
	}
	const sectorsPerWindow = uint32(fatWindowSize / SectorSize)
	secs := min(sectorsPerWindow, b.f.fatSz-secIdx)
	if b.scanBuf == nil {
		b.scanBuf = make([]byte, fatWindowSize)
	}
	nBytes := int64(secs) * SectorSize
	if _, err := b.f.dev.ReadAt(b.scanBuf[:nBytes], b.f.fatOffset+int64(secIdx)*SectorSize); err != nil {
		b.winSecs = 0
		return err
	}
	b.winSec = secIdx
	b.winSecs = secs
	return nil
}

func (b *fatBatch) getDirtySector(secIdx uint32) ([]byte, error) {
	if secIdx >= b.f.fatSz {
		return nil, ErrUnsupportedFS
	}
	if sec, ok := b.dirty[secIdx]; ok {
		return sec, nil
	}
	sec := make([]byte, SectorSize)
	if b.winSecs > 0 && secIdx >= b.winSec && secIdx < b.winSec+b.winSecs {
		off := int(secIdx-b.winSec) * SectorSize
		copy(sec, b.scanBuf[off:off+SectorSize])
	} else {
		if _, err := b.f.dev.ReadAt(sec, b.f.fatOffset+int64(secIdx)*SectorSize); err != nil {
			return nil, err
		}
	}
	b.dirty[secIdx] = sec
	return sec, nil
}

func (b *fatBatch) setEntry(c, val uint32) error {
	if c < 2 || c >= b.f.totalClusters+2 {
		return ErrUnsupportedFS
	}
	switch b.f.fatBits {
	case 32:
		byteOff := int64(c) * 4
		secIdx := uint32(byteOff / SectorSize)
		inSec := int(byteOff % SectorSize)
		sec, err := b.getDirtySector(secIdx)
		if err != nil {
			return err
		}
		top := binary.LittleEndian.Uint32(sec[inSec:inSec+4]) & 0xF0000000
		binary.LittleEndian.PutUint32(sec[inSec:inSec+4], top|(val&fat32Mask))
		return nil
	case 12:
		pos := int64(c + c/2)
		sec0Idx := uint32(pos / SectorSize)
		in0 := int(pos % SectorSize)
		sec0, err := b.getDirtySector(sec0Idx)
		if err != nil {
			return err
		}
		var lo, hi byte
		lo = sec0[in0]
		var sec1 []byte
		if in0+1 < SectorSize {
			hi = sec0[in0+1]
		} else {
			sec1, err = b.getDirtySector(sec0Idx + 1)
			if err != nil {
				return err
			}
			hi = sec1[0]
		}
		v := uint16(lo) | (uint16(hi) << 8)
		if c&1 == 1 {
			v = (v & 0x000F) | uint16((val&0x0FFF)<<4)
		} else {
			v = (v & 0xF000) | uint16(val&0x0FFF)
		}
		sec0[in0] = byte(v)
		if in0+1 < SectorSize {
			sec0[in0+1] = byte(v >> 8)
		} else {
			sec1[0] = byte(v >> 8)
		}
		return nil
	default:
		byteOff := int64(c) * 2
		secIdx := uint32(byteOff / SectorSize)
		inSec := int(byteOff % SectorSize)
		sec, err := b.getDirtySector(secIdx)
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint16(sec[inSec:inSec+2], uint16(val))
		return nil
	}
}

func (b *fatBatch) allocN(need int) ([]uint32, error) {
	if need <= 0 {
		return nil, nil
	}
	out := make([]uint32, 0, need)
	limit := b.f.totalClusters + 2

	if b.f.fatBits == 12 {
		for len(out) < need {
			passEnd := limit
			if b.wrapped {
				passEnd = b.startHint
			}
			if b.cursor >= passEnd {
				if !b.wrapped {
					b.wrapped = true
					b.cursor = 2
					continue
				}
				return nil, ErrNoSpace
			}
			c := b.cursor
			b.cursor++
			v, err := b.f.getFAT(c)
			if err != nil {
				return nil, err
			}
			if v == 0 {
				out = append(out, c)
			}
		}
		return out, nil
	}

	entrySz := uint32(2)
	if b.f.fatBits == 32 {
		entrySz = 4
	}
	entriesPerSec := uint32(SectorSize) / entrySz

	for len(out) < need {
		passEnd := limit
		if b.wrapped {
			passEnd = b.startHint
		}
		if b.cursor >= passEnd {
			if !b.wrapped {
				b.wrapped = true
				b.cursor = 2
				continue
			}
			return nil, ErrNoSpace
		}
		secIdx := b.cursor / entriesPerSec
		if err := b.loadScanWindow(secIdx); err != nil {
			return nil, err
		}
		winBase := b.winSec * entriesPerSec
		scanEnd := min(passEnd, (b.winSec+b.winSecs)*entriesPerSec)
		c := b.cursor
		for c < scanEnd && len(out) < need {
			bufOff := (c - winBase) * entrySz
			var v uint32
			if b.f.fatBits == 32 {
				v = binary.LittleEndian.Uint32(b.scanBuf[bufOff:bufOff+4]) & fat32Mask
			} else {
				v = uint32(binary.LittleEndian.Uint16(b.scanBuf[bufOff : bufOff+2]))
			}
			if v == 0 {
				out = append(out, c)
			}
			c++
		}
		b.cursor = c
	}
	return out, nil
}

func (b *fatBatch) flush(updateHint bool) error {
	if len(b.dirty) == 0 {
		return nil
	}
	b.f.fatWinLen = 0
	secs := make([]uint32, 0, len(b.dirty))
	for secIdx := range b.dirty {
		secs = append(secs, secIdx)
	}
	slices.Sort(secs)

	const maxRunSecs = fatFlushMaxRunBytes / SectorSize
	var runBuf []byte
	for i := 0; i < len(secs); {
		startSec := secs[i]
		runLen := 1
		for i+runLen < len(secs) && runLen < maxRunSecs && secs[i+runLen] == startSec+uint32(runLen) {
			runLen++
		}
		var runData []byte
		if runLen == 1 {
			runData = b.dirty[startSec]
		} else {
			needBytes := runLen * SectorSize
			if cap(runBuf) < needBytes {
				runBuf = make([]byte, needBytes)
			}
			runData = runBuf[:needBytes]
			for k := 0; k < runLen; k++ {
				copy(runData[k*SectorSize:(k+1)*SectorSize], b.dirty[startSec+uint32(k)])
			}
		}
		for fatIdx := uint32(0); fatIdx < b.f.numFATs; fatIdx++ {
			off := b.f.fatOffset + int64(fatIdx)*b.f.fatBytes + int64(startSec)*SectorSize
			if _, err := b.f.dev.WriteAt(runData, off); err != nil {
				return err
			}
		}
		i += runLen
	}
	if updateHint {
		next := b.cursor
		if next < 2 || next >= b.f.totalClusters+2 {
			next = 2
		}
		b.f.nextFreeHint = next
	}
	return nil
}

func (b *fatBatch) rollbackFlushed(chain []uint32) {
	if len(chain) == 0 {
		return
	}
	rb := newFATBatch(b.f)
	for _, c := range chain {
		_ = rb.setEntry(c, 0)
	}
	_ = rb.flush(false)
	b.f.nextFreeHint = b.origHint
}

func alignedBatchSize(clusterSize uint32, target int) int {
	cs := int(clusterSize)
	if cs <= 0 {
		return target
	}
	if target <= cs {
		return cs
	}
	return (target / cs) * cs
}

// WriteFile creates or overwrites a file inside dir with contents from r.
func (f *FS) WriteFile(dirPath []string, name string, r io.Reader, overwrite bool) (Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dev.ReadOnly() {
		return Entry{}, ErrReadOnly
	}
	if !validFATName(name) {
		return Entry{}, ErrNameInvalid
	}
	dir, err := f.resolveDir(dirPath)
	if err != nil {
		return Entry{}, err
	}
	b, _, err := f.readDirBytes(dir)
	if err != nil {
		return Entry{}, err
	}
	var old *rawDirEntry
	for _, e := range f.parseDir(b) {
		if strings.EqualFold(e.name, name) {
			if e.attr&attrDir != 0 || !overwrite {
				return Entry{}, fs.ErrExist
			}
			ec := e
			old = &ec
			break
		}
	}

	// Stream reader into batched cluster allocations with coalesced contiguous
	// data writes and single-pass dirty FAT sector flush. On any read/space/I/O
	// error before flush, the on-disk FAT remains completely unmodified.
	cs := int(f.clusterSize)
	maxBatch := alignedBatchSize(f.clusterSize, fatWriteMaxBatchBytes)
	bufSize := alignedBatchSize(f.clusterSize, fatWriteMinBatchBytes)
	buf := make([]byte, bufSize)

	batch := newFATBatch(f)
	var allClusters []uint32
	var lastCluster uint32
	var totalWritten int64

	for {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return Entry{}, rerr
		}
		if n > 0 {
			if totalWritten+int64(n) > 0xFFFFFFFF {
				return Entry{}, ErrNoSpace
			}
			needClusters := (n + cs - 1) / cs
			paddedLen := needClusters * cs
			if n < paddedLen {
				clear(buf[n:paddedLen])
			}
			clusters, err := batch.allocN(needClusters)
			if err != nil {
				return Entry{}, err
			}
			// Coalesce contiguous runs of clusters into single WriteAt calls.
			for i := 0; i < len(clusters); {
				runStart := i
				for i+1 < len(clusters) && clusters[i+1] == clusters[i]+1 {
					i++
				}
				runLen := i - runStart + 1
				dataSlice := buf[runStart*cs : (runStart+runLen)*cs]
				if _, err := f.dev.WriteAt(dataSlice, f.clusterOffset(clusters[runStart])); err != nil {
					return Entry{}, err
				}
				i++
			}
			// Record cluster chain links in memory (dirty FAT sector map).
			if lastCluster != 0 {
				if err := batch.setEntry(lastCluster, clusters[0]); err != nil {
					return Entry{}, err
				}
			}
			for i := 0; i < len(clusters)-1; i++ {
				if err := batch.setEntry(clusters[i], clusters[i+1]); err != nil {
					return Entry{}, err
				}
			}
			if err := batch.setEntry(clusters[len(clusters)-1], f.eocVal()); err != nil {
				return Entry{}, err
			}
			lastCluster = clusters[len(clusters)-1]
			allClusters = append(allClusters, clusters...)
			totalWritten += int64(n)
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
		// Ramp batch buffer up to 1 MiB for larger streams.
		if len(buf) < maxBatch {
			nextSize := min(maxBatch, len(buf)*4)
			nextSize = alignedBatchSize(f.clusterSize, nextSize)
			if nextSize > len(buf) {
				buf = make([]byte, nextSize)
			}
		}
	}

	if err := batch.flush(len(allClusters) > 0); err != nil {
		batch.rollbackFlushed(allClusters)
		return Entry{}, err
	}

	firstClus := uint32(0)
	if len(allClusters) > 0 {
		firstClus = allClusters[0]
	}
	now := time.Now().UTC()
	if old != nil {
		if err := f.markDeleted(dir, *old); err != nil {
			batch.rollbackFlushed(allClusters)
			return Entry{}, err
		}
		_ = f.freeChain(old.cluster)
	}
	if err := f.insertDirEntries(dir, name, attrArchive, firstClus, uint32(totalWritten), now); err != nil {
		batch.rollbackFlushed(allClusters)
		return Entry{}, err
	}
	_ = f.dev.Sync()
	return Entry{Name: name, Size: totalWritten, Modified: now}, nil
}

// Mkdir creates a new directory at path.
func (f *FS) Mkdir(path []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dev.ReadOnly() {
		return ErrReadOnly
	}
	if len(path) == 0 {
		return fs.ErrExist
	}
	name := path[len(path)-1]
	if !validFATName(name) {
		return ErrNameInvalid
	}
	parent, err := f.resolveDir(path[:len(path)-1])
	if err != nil {
		return err
	}
	b, _, err := f.readDirBytes(parent)
	if err != nil {
		return err
	}
	for _, e := range f.parseDir(b) {
		if strings.EqualFold(e.name, name) {
			return fs.ErrExist
		}
	}
	clus, err := f.allocCluster()
	if err != nil {
		return err
	}
	if err := zeroRegion(f.dev, f.clusterOffset(clus), int64(f.clusterSize)); err != nil {
		_ = f.setFAT(clus, 0)
		return err
	}
	now := time.Now().UTC()
	t, d := encodeDOSTime(now)
	initBuf := make([]byte, 64)
	// "." entry
	copy(initBuf[0:11], ".          ")
	initBuf[11] = attrDir
	binary.LittleEndian.PutUint16(initBuf[14:16], t)
	binary.LittleEndian.PutUint16(initBuf[16:18], d)
	binary.LittleEndian.PutUint16(initBuf[20:22], uint16(clus>>16))
	binary.LittleEndian.PutUint16(initBuf[22:24], t)
	binary.LittleEndian.PutUint16(initBuf[24:26], d)
	binary.LittleEndian.PutUint16(initBuf[26:28], uint16(clus&0xFFFF))
	// ".." entry (cluster 0 if parent is root)
	parentClus := uint32(0)
	if !parent.isFAT16Root && parent.cluster != f.rootClus {
		parentClus = parent.cluster
	}
	copy(initBuf[32:43], "..         ")
	initBuf[43] = attrDir
	binary.LittleEndian.PutUint16(initBuf[46:48], t)
	binary.LittleEndian.PutUint16(initBuf[48:50], d)
	binary.LittleEndian.PutUint16(initBuf[52:54], uint16(parentClus>>16))
	binary.LittleEndian.PutUint16(initBuf[54:56], t)
	binary.LittleEndian.PutUint16(initBuf[56:58], d)
	binary.LittleEndian.PutUint16(initBuf[58:60], uint16(parentClus&0xFFFF))

	if _, err := f.dev.WriteAt(initBuf, f.clusterOffset(clus)); err != nil {
		_ = f.setFAT(clus, 0)
		return err
	}
	if err := f.insertDirEntries(parent, name, attrDir, clus, 0, now); err != nil {
		_ = f.setFAT(clus, 0)
		return err
	}
	return f.dev.Sync()
}

// Remove deletes a file or directory (recursively) and frees all cluster chains.
func (f *FS) Remove(path []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dev.ReadOnly() {
		return ErrReadOnly
	}
	parent, entry, err := f.findEntry(path)
	if err != nil {
		return err
	}
	if err := f.removeLocked(parent, entry); err != nil {
		return err
	}
	return f.dev.Sync()
}

func (f *FS) removeLocked(parent dirRef, entry rawDirEntry) error {
	if entry.attr&attrDir != 0 && entry.cluster >= 2 {
		childDir := dirRef{cluster: entry.cluster}
		b, _, err := f.readDirBytes(childDir)
		if err != nil {
			return err
		}
		for _, sub := range f.parseDir(b) {
			if err := f.removeLocked(childDir, sub); err != nil {
				return err
			}
		}
	}
	if err := f.markDeleted(parent, entry); err != nil {
		return err
	}
	return f.freeChain(entry.cluster)
}

// Move renames or moves a file or directory within the same volume without
// copying payload clusters.
func (f *FS) Move(from, to []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dev.ReadOnly() {
		return ErrReadOnly
	}
	if len(from) == 0 || len(to) == 0 {
		return fs.ErrInvalid
	}
	newName := to[len(to)-1]
	if !validFATName(newName) {
		return ErrNameInvalid
	}
	// Prevent moving a directory inside itself.
	if len(to) >= len(from) {
		samePrefix := true
		for i := range from {
			if !strings.EqualFold(from[i], to[i]) {
				samePrefix = false
				break
			}
		}
		if samePrefix {
			return fs.ErrInvalid
		}
	}
	srcDir, entry, err := f.findEntry(from)
	if err != nil {
		return err
	}
	dstDir, err := f.resolveDir(to[:len(to)-1])
	if err != nil {
		return err
	}
	b, _, err := f.readDirBytes(dstDir)
	if err != nil {
		return err
	}
	for _, e := range f.parseDir(b) {
		if strings.EqualFold(e.name, newName) {
			return fs.ErrExist
		}
	}
	if err := f.insertDirEntries(dstDir, newName, entry.attr, entry.cluster, entry.size, entry.modTime); err != nil {
		return err
	}
	if err := f.markDeleted(srcDir, entry); err != nil {
		return err
	}
	// If moving a directory to a different parent, update its ".." cluster pointer.
	if entry.attr&attrDir != 0 && entry.cluster >= 2 && srcDir != dstDir {
		parentClus := uint32(0)
		if !dstDir.isFAT16Root && dstDir.cluster != f.rootClus {
			parentClus = dstDir.cluster
		}
		var dotdot [32]byte
		off := f.clusterOffset(entry.cluster) + 32
		if _, err := f.dev.ReadAt(dotdot[:], off); err == nil && bytes.HasPrefix(dotdot[:], []byte("..         ")) {
			binary.LittleEndian.PutUint16(dotdot[20:22], uint16(parentClus>>16))
			binary.LittleEndian.PutUint16(dotdot[26:28], uint16(parentClus&0xFFFF))
			_, _ = f.dev.WriteAt(dotdot[:], off)
		}
	}
	return f.dev.Sync()
}
