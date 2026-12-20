package veracrypt

import (
	"fmt"
	"hash/crc32"
	"io"
	"os"
)

const (
	KeyfilePoolSize   = 64
	MaxKeyfileReadLen = 1 << 20 // 1 MiB per VeraCrypt specification
	MaxKeyfiles       = 32
)

// ApplyKeyfiles mixes VeraCrypt keyfiles into password using the official
// VeraCrypt CRC-32 pool algorithm and returns the effective password bytes.
// When keyfiles is empty, a copy of password bytes is returned unmodified.
// Callers should wipe the returned slice when done.
func ApplyKeyfiles(password string, keyfiles [][]byte) []byte {
	if len(keyfiles) == 0 {
		out := make([]byte, len(password))
		copy(out, password)
		return out
	}

	var pool [KeyfilePoolSize]byte
	for _, kf := range keyfiles {
		limit := len(kf)
		if limit > MaxKeyfileReadLen {
			limit = MaxKeyfileReadLen
		}
		crc := uint32(0xffffffff)
		pos := 0
		for i := 0; i < limit; i++ {
			crc = crc32.IEEETable[byte(crc)^kf[i]] ^ (crc >> 8)
			pool[pos] += byte(crc >> 24)
			pool[pos+1] += byte(crc >> 16)
			pool[pos+2] += byte(crc >> 8)
			pool[pos+3] += byte(crc)
			pos = (pos + 4) % KeyfilePoolSize
		}
	}

	effLen := len(password)
	if effLen < KeyfilePoolSize {
		effLen = KeyfilePoolSize
	}
	eff := make([]byte, effLen)
	copy(eff, password)
	for i := 0; i < KeyfilePoolSize; i++ {
		eff[i] += pool[i]
	}
	for i := range pool {
		pool[i] = 0
	}
	return eff
}

// ReadKeyfiles reads at most MaxKeyfileReadLen (1 MiB) from each provided file,
// enforcing a maximum of MaxKeyfiles (32) keyfiles.
func ReadKeyfiles(files []*os.File) ([][]byte, error) {
	if len(files) > MaxKeyfiles {
		return nil, fmt.Errorf("%w: too many keyfiles (%d > %d)", ErrInvalidVolume, len(files), MaxKeyfiles)
	}
	if len(files) == 0 {
		return nil, nil
	}
	out := make([][]byte, 0, len(files))
	for _, f := range files {
		if f == nil {
			return nil, fmt.Errorf("%w: nil keyfile", ErrInvalidVolume)
		}
		data, err := io.ReadAll(io.NewSectionReader(f, 0, MaxKeyfileReadLen))
		if err != nil {
			return nil, err
		}
		out = append(out, data)
	}
	return out, nil
}
