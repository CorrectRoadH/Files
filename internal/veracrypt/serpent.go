package veracrypt

import (
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"math/bits"
)

const serpentBlockSize = 16

type serpentKeySizeError int

func (k serpentKeySizeError) Error() string {
	return fmt.Sprintf("veracrypt/serpent: invalid key size %d", int(k))
}

type serpentCipher struct {
	subkeys [33][4]uint32
}

// NewSerpentCipher returns a cipher.Block implementing the Serpent block cipher
// (128-, 192-, or 256-bit keys, 16-byte blocks) using little-endian word order
// matching the NESSIE / VeraCrypt / Linux kernel specification.
func NewSerpentCipher(key []byte) (cipher.Block, error) {
	switch len(key) {
	case 16, 24, 32:
	default:
		return nil, serpentKeySizeError(len(key))
	}

	var kbuf [32]byte
	copy(kbuf[:], key)
	if len(key) < 32 {
		kbuf[len(key)] = 1
	}

	var w [140]uint32
	for i := 0; i < 8; i++ {
		w[i] = binary.LittleEndian.Uint32(kbuf[4*i : 4*i+4])
	}

	const phi = 0x9e3779b9
	for i := 0; i < 132; i++ {
		t := w[i] ^ w[i+3] ^ w[i+5] ^ w[i+7] ^ phi ^ uint32(i)
		w[i+8] = bits.RotateLeft32(t, 11)
	}

	c := &serpentCipher{}
	for r := 0; r < 33; r++ {
		k0, k1, k2, k3 := w[8+4*r], w[8+4*r+1], w[8+4*r+2], w[8+4*r+3]
		switch (35 - r) & 7 {
		case 0:
			k0, k1, k2, k3 = serpentS0(k0, k1, k2, k3)
		case 1:
			k0, k1, k2, k3 = serpentS1(k0, k1, k2, k3)
		case 2:
			k0, k1, k2, k3 = serpentS2(k0, k1, k2, k3)
		case 3:
			k0, k1, k2, k3 = serpentS3(k0, k1, k2, k3)
		case 4:
			k0, k1, k2, k3 = serpentS4(k0, k1, k2, k3)
		case 5:
			k0, k1, k2, k3 = serpentS5(k0, k1, k2, k3)
		case 6:
			k0, k1, k2, k3 = serpentS6(k0, k1, k2, k3)
		case 7:
			k0, k1, k2, k3 = serpentS7(k0, k1, k2, k3)
		}
		c.subkeys[r] = [4]uint32{k0, k1, k2, k3}
	}

	for i := range kbuf {
		kbuf[i] = 0
	}
	for i := range w {
		w[i] = 0
	}
	return c, nil
}

func (c *serpentCipher) BlockSize() int {
	return serpentBlockSize
}

func (c *serpentCipher) Encrypt(dst, src []byte) {
	if len(src) < serpentBlockSize {
		panic("veracrypt/serpent: input not full block")
	}
	if len(dst) < serpentBlockSize {
		panic("veracrypt/serpent: output not full block")
	}

	x0 := binary.LittleEndian.Uint32(src[0:4])
	x1 := binary.LittleEndian.Uint32(src[4:8])
	x2 := binary.LittleEndian.Uint32(src[8:12])
	x3 := binary.LittleEndian.Uint32(src[12:16])

	for r := 0; r < 32; r++ {
		k := &c.subkeys[r]
		x0 ^= k[0]
		x1 ^= k[1]
		x2 ^= k[2]
		x3 ^= k[3]

		switch r & 7 {
		case 0:
			x0, x1, x2, x3 = serpentS0(x0, x1, x2, x3)
		case 1:
			x0, x1, x2, x3 = serpentS1(x0, x1, x2, x3)
		case 2:
			x0, x1, x2, x3 = serpentS2(x0, x1, x2, x3)
		case 3:
			x0, x1, x2, x3 = serpentS3(x0, x1, x2, x3)
		case 4:
			x0, x1, x2, x3 = serpentS4(x0, x1, x2, x3)
		case 5:
			x0, x1, x2, x3 = serpentS5(x0, x1, x2, x3)
		case 6:
			x0, x1, x2, x3 = serpentS6(x0, x1, x2, x3)
		case 7:
			x0, x1, x2, x3 = serpentS7(x0, x1, x2, x3)
		}

		if r < 31 {
			x0 = bits.RotateLeft32(x0, 13)
			x2 = bits.RotateLeft32(x2, 3)
			x1 ^= x0 ^ x2
			x3 ^= x2 ^ (x0 << 3)
			x1 = bits.RotateLeft32(x1, 1)
			x3 = bits.RotateLeft32(x3, 7)
			x0 ^= x1 ^ x3
			x2 ^= x3 ^ (x1 << 7)
			x0 = bits.RotateLeft32(x0, 5)
			x2 = bits.RotateLeft32(x2, 22)
		} else {
			k32 := &c.subkeys[32]
			x0 ^= k32[0]
			x1 ^= k32[1]
			x2 ^= k32[2]
			x3 ^= k32[3]
		}
	}

	binary.LittleEndian.PutUint32(dst[0:4], x0)
	binary.LittleEndian.PutUint32(dst[4:8], x1)
	binary.LittleEndian.PutUint32(dst[8:12], x2)
	binary.LittleEndian.PutUint32(dst[12:16], x3)
}

func (c *serpentCipher) Decrypt(dst, src []byte) {
	if len(src) < serpentBlockSize {
		panic("veracrypt/serpent: input not full block")
	}
	if len(dst) < serpentBlockSize {
		panic("veracrypt/serpent: output not full block")
	}

	x0 := binary.LittleEndian.Uint32(src[0:4])
	x1 := binary.LittleEndian.Uint32(src[4:8])
	x2 := binary.LittleEndian.Uint32(src[8:12])
	x3 := binary.LittleEndian.Uint32(src[12:16])

	k32 := &c.subkeys[32]
	x0 ^= k32[0]
	x1 ^= k32[1]
	x2 ^= k32[2]
	x3 ^= k32[3]

	for r := 31; r >= 0; r-- {
		if r < 31 {
			x2 = bits.RotateLeft32(x2, 10)
			x0 = bits.RotateLeft32(x0, 27)
			x2 ^= x3 ^ (x1 << 7)
			x0 ^= x1 ^ x3
			x3 = bits.RotateLeft32(x3, 25)
			x1 = bits.RotateLeft32(x1, 31)
			x3 ^= x2 ^ (x0 << 3)
			x1 ^= x0 ^ x2
			x2 = bits.RotateLeft32(x2, 29)
			x0 = bits.RotateLeft32(x0, 19)
		}

		switch r & 7 {
		case 0:
			x0, x1, x2, x3 = serpentInvS0(x0, x1, x2, x3)
		case 1:
			x0, x1, x2, x3 = serpentInvS1(x0, x1, x2, x3)
		case 2:
			x0, x1, x2, x3 = serpentInvS2(x0, x1, x2, x3)
		case 3:
			x0, x1, x2, x3 = serpentInvS3(x0, x1, x2, x3)
		case 4:
			x0, x1, x2, x3 = serpentInvS4(x0, x1, x2, x3)
		case 5:
			x0, x1, x2, x3 = serpentInvS5(x0, x1, x2, x3)
		case 6:
			x0, x1, x2, x3 = serpentInvS6(x0, x1, x2, x3)
		case 7:
			x0, x1, x2, x3 = serpentInvS7(x0, x1, x2, x3)
		}

		k := &c.subkeys[r]
		x0 ^= k[0]
		x1 ^= k[1]
		x2 ^= k[2]
		x3 ^= k[3]
	}

	binary.LittleEndian.PutUint32(dst[0:4], x0)
	binary.LittleEndian.PutUint32(dst[4:8], x1)
	binary.LittleEndian.PutUint32(dst[8:12], x2)
	binary.LittleEndian.PutUint32(dst[12:16], x3)
}

// Bitsliced Serpent S-boxes and inverse S-boxes (Dag Arne Osvik).

func serpentS0(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r3 ^= r0
	r4 := r1
	r1 &= r3
	r4 ^= r2
	r1 ^= r0
	r0 |= r3
	r0 ^= r4
	r4 ^= r3
	r3 ^= r2
	r2 |= r1
	r2 ^= r4
	r4 = ^r4
	r4 |= r1
	r1 ^= r3
	r1 ^= r4
	r3 |= r0
	r1 ^= r3
	r4 ^= r3
	return r1, r4, r2, r0
}

func serpentInvS0(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r2 = ^r2
	r4 := r1
	r1 |= r0
	r4 = ^r4
	r1 ^= r2
	r2 |= r4
	r1 ^= r3
	r0 ^= r4
	r2 ^= r0
	r0 &= r3
	r4 ^= r0
	r0 |= r1
	r0 ^= r2
	r3 ^= r4
	r2 ^= r1
	r3 ^= r0
	r3 ^= r1
	r2 &= r3
	r4 ^= r2
	return r0, r4, r1, r3
}

func serpentS1(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r0 = ^r0
	r2 = ^r2
	r4 := r0
	r0 &= r1
	r2 ^= r0
	r0 |= r3
	r3 ^= r2
	r1 ^= r0
	r0 ^= r4
	r4 |= r1
	r1 ^= r3
	r2 |= r0
	r2 &= r4
	r0 ^= r1
	r1 &= r2
	r1 ^= r0
	r0 &= r2
	r0 ^= r4
	return r2, r0, r3, r1
}

func serpentInvS1(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r1
	r1 ^= r3
	r3 &= r1
	r4 ^= r2
	r3 ^= r0
	r0 |= r1
	r2 ^= r3
	r0 ^= r4
	r0 |= r2
	r1 ^= r3
	r0 ^= r1
	r1 |= r3
	r1 ^= r0
	r4 = ^r4
	r4 ^= r1
	r1 |= r0
	r1 ^= r0
	r1 |= r4
	r3 ^= r1
	return r4, r0, r3, r2
}

func serpentS2(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r0
	r0 &= r2
	r0 ^= r3
	r2 ^= r1
	r2 ^= r0
	r3 |= r4
	r3 ^= r1
	r4 ^= r2
	r1 = r3
	r3 |= r4
	r3 ^= r0
	r0 &= r1
	r4 ^= r0
	r1 ^= r3
	r1 ^= r4
	r4 = ^r4
	return r2, r3, r1, r4
}

func serpentInvS2(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r2 ^= r3
	r3 ^= r0
	r4 := r3
	r3 &= r2
	r3 ^= r1
	r1 |= r2
	r1 ^= r4
	r4 &= r3
	r2 ^= r3
	r4 &= r0
	r4 ^= r2
	r2 &= r1
	r2 |= r0
	r3 = ^r3
	r2 ^= r3
	r0 ^= r3
	r0 &= r1
	r3 ^= r4
	r3 ^= r0
	return r1, r4, r2, r3
}

func serpentS3(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r0
	r0 |= r3
	r3 ^= r1
	r1 &= r4
	r4 ^= r2
	r2 ^= r3
	r3 &= r0
	r4 |= r1
	r3 ^= r4
	r0 ^= r1
	r4 &= r0
	r1 ^= r3
	r4 ^= r2
	r1 |= r0
	r1 ^= r2
	r0 ^= r3
	r2 = r1
	r1 |= r3
	r1 ^= r0
	return r1, r2, r3, r4
}

func serpentInvS3(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r2
	r2 ^= r1
	r0 ^= r2
	r4 &= r2
	r4 ^= r0
	r0 &= r1
	r1 ^= r3
	r3 |= r4
	r2 ^= r3
	r0 ^= r3
	r1 ^= r4
	r3 &= r2
	r3 ^= r1
	r1 ^= r0
	r1 |= r2
	r0 ^= r3
	r1 ^= r4
	r0 ^= r1
	return r2, r1, r3, r0
}

func serpentS4(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r1 ^= r3
	r3 = ^r3
	r2 ^= r3
	r3 ^= r0
	r4 := r1
	r1 &= r3
	r1 ^= r2
	r4 ^= r3
	r0 ^= r4
	r2 &= r4
	r2 ^= r0
	r0 &= r1
	r3 ^= r0
	r4 |= r1
	r4 ^= r0
	r0 |= r3
	r0 ^= r2
	r2 &= r3
	r0 = ^r0
	r4 ^= r2
	return r1, r4, r0, r3
}

func serpentInvS4(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r2
	r2 &= r3
	r2 ^= r1
	r1 |= r3
	r1 &= r0
	r4 ^= r2
	r4 ^= r1
	r1 &= r2
	r0 = ^r0
	r3 ^= r4
	r1 ^= r3
	r3 &= r0
	r3 ^= r2
	r0 ^= r1
	r2 &= r0
	r3 ^= r0
	r2 ^= r4
	r2 |= r3
	r3 ^= r0
	r2 ^= r1
	return r0, r3, r2, r4
}

func serpentS5(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r0 ^= r1
	r1 ^= r3
	r3 = ^r3
	r4 := r1
	r1 &= r0
	r2 ^= r3
	r1 ^= r2
	r2 |= r4
	r4 ^= r3
	r3 &= r1
	r3 ^= r0
	r4 ^= r1
	r4 ^= r2
	r2 ^= r0
	r0 &= r3
	r2 = ^r2
	r0 ^= r4
	r4 |= r3
	r2 ^= r4
	return r1, r3, r0, r2
}

func serpentInvS5(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r01 := r0 & r1
	r12 := r1 & r2
	r013 := r01 & r3
	r012 := r01 & r2
	y0 := r0 ^ r12 ^ r3 ^ r013
	y1 := y0 ^ r1 ^ (r0 & r2) ^ r012 ^ (r0 & r3)
	y2 := r0 ^ r01 ^ r2 ^ (r1 & r3) ^ r013 ^ (r0 & r2 & r3)
	y3 := ^r1 ^ r01 ^ r2 ^ r012 ^ (r0 & r3)
	return y0, y1, y2, y3
}

func serpentS6(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r2 = ^r2
	r4 := r3
	r3 &= r0
	r0 ^= r4
	r3 ^= r2
	r2 |= r4
	r1 ^= r3
	r2 ^= r0
	r0 |= r1
	r2 ^= r1
	r4 ^= r0
	r0 |= r3
	r0 ^= r2
	r4 ^= r3
	r4 ^= r0
	r3 = ^r3
	r2 &= r4
	r2 ^= r3
	return r0, r1, r4, r2
}

func serpentInvS6(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r0 ^= r2
	r4 := r2
	r2 &= r0
	r4 ^= r3
	r2 = ^r2
	r3 ^= r1
	r2 ^= r3
	r4 |= r0
	r0 ^= r2
	r3 ^= r4
	r4 ^= r1
	r1 &= r3
	r1 ^= r0
	r0 ^= r3
	r0 |= r2
	r3 ^= r1
	r4 ^= r0
	return r1, r2, r4, r3
}

func serpentS7(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r1
	r1 |= r2
	r1 ^= r3
	r4 ^= r2
	r2 ^= r1
	r3 |= r4
	r3 &= r0
	r4 ^= r2
	r3 ^= r1
	r1 |= r4
	r1 ^= r0
	r0 |= r4
	r0 ^= r2
	r1 ^= r4
	r2 ^= r1
	r1 &= r0
	r1 ^= r4
	r2 = ^r2
	r2 |= r0
	r4 ^= r2
	return r4, r3, r1, r0
}

func serpentInvS7(r0, r1, r2, r3 uint32) (uint32, uint32, uint32, uint32) {
	r4 := r2
	r2 ^= r0
	r0 &= r3
	r4 |= r3
	r2 = ^r2
	r3 ^= r1
	r1 |= r0
	r0 ^= r2
	r2 &= r4
	r3 &= r4
	r1 ^= r2
	r2 ^= r0
	r0 |= r2
	r4 ^= r1
	r0 ^= r3
	r3 ^= r4
	r4 |= r0
	r3 ^= r2
	r4 ^= r2
	return r3, r0, r1, r4
}
