package veracrypt

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSerpentSBoxes(t *testing.T) {
	tables := [8][16]uint8{
		{3, 8, 15, 1, 10, 6, 5, 11, 14, 13, 4, 2, 7, 0, 9, 12},
		{15, 12, 2, 7, 9, 0, 5, 10, 1, 11, 14, 8, 6, 13, 3, 4},
		{8, 6, 7, 9, 3, 12, 10, 15, 13, 1, 14, 4, 0, 11, 5, 2},
		{0, 15, 11, 8, 12, 9, 6, 3, 13, 1, 2, 4, 10, 7, 5, 14},
		{1, 15, 8, 3, 12, 0, 11, 6, 2, 5, 4, 10, 9, 14, 7, 13},
		{15, 5, 2, 11, 4, 10, 9, 12, 0, 3, 14, 8, 13, 6, 7, 1},
		{7, 2, 12, 5, 8, 4, 6, 11, 14, 9, 1, 15, 13, 3, 10, 0},
		{1, 13, 15, 0, 14, 8, 2, 11, 7, 4, 12, 10, 9, 3, 5, 6},
	}
	fwd := [8]func(uint32, uint32, uint32, uint32) (uint32, uint32, uint32, uint32){
		serpentS0, serpentS1, serpentS2, serpentS3,
		serpentS4, serpentS5, serpentS6, serpentS7,
	}
	inv := [8]func(uint32, uint32, uint32, uint32) (uint32, uint32, uint32, uint32){
		serpentInvS0, serpentInvS1, serpentInvS2, serpentInvS3,
		serpentInvS4, serpentInvS5, serpentInvS6, serpentInvS7,
	}

	for s := 0; s < 8; s++ {
		for x := uint8(0); x < 16; x++ {
			var r0, r1, r2, r3 uint32
			if x&1 != 0 {
				r0 = 0xffffffff
			}
			if x&2 != 0 {
				r1 = 0xffffffff
			}
			if x&4 != 0 {
				r2 = 0xffffffff
			}
			if x&8 != 0 {
				r3 = 0xffffffff
			}
			y0, y1, y2, y3 := fwd[s](r0, r1, r2, r3)
			got := uint8((y0 & 1) | ((y1 & 1) << 1) | ((y2 & 1) << 2) | ((y3 & 1) << 3))
			if got != tables[s][x] {
				t.Errorf("S%d(%d) = %d, want %d", s, x, got, tables[s][x])
				break
			}
			z0, z1, z2, z3 := inv[s](y0, y1, y2, y3)
			back := uint8((z0 & 1) | ((z1 & 1) << 1) | ((z2 & 1) << 2) | ((z3 & 1) << 3))
			if back != x {
				t.Errorf("InvS%d(S%d(%d)) = %d, want %d", s, s, x, back, x)
				break
			}
		}
	}
}

func reverseHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return b
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSerpentNESSIEVectors(t *testing.T) {
	// Official NESSIE & AES/Nettle Serpent test vectors in little-endian memory
	// order (matching VeraCrypt and Linux kernel crypto/serpent_generic.c).
	vectors := []struct {
		name string
		key  []byte
		pt   []byte
		ct   []byte
	}{
		{
			// Official NESSIE Serpent-256-128 Set 1, vector #0
			name: "NESSIE-256-Set1-Vec0",
			key:  mustHex(t, "8000000000000000000000000000000000000000000000000000000000000000"),
			pt:   mustHex(t, "00000000000000000000000000000000"),
			ct:   mustHex(t, "A223AA1288463C0E2BE38EBD825616C0"),
		},
		{
			// Official AES ecb_vk.txt / Nettle Serpent-256 vector #1 (MSB bit set)
			name: "AES-ECB-VK-256-Vec1",
			key:  reverseHex(t, "8000000000000000000000000000000000000000000000000000000000000000"),
			pt:   mustHex(t, "00000000000000000000000000000000"),
			ct:   reverseHex(t, "ABED96E766BF28CBC0EBD21A82EF0819"),
		},
		{
			// Official Nettle Serpent-128 sequential vector
			name: "Nettle-128-Seq",
			key:  mustHex(t, "000102030405060708090a0b0c0d0e0f"),
			pt:   mustHex(t, "00112233445566778899aabbccddeeff"),
			ct:   mustHex(t, "563e2cf8740a27c164804560391e9b27"),
		},
	}

	for _, tc := range vectors {
		t.Run(tc.name, func(t *testing.T) {
			blk, err := NewSerpentCipher(tc.key)
			if err != nil {
				t.Fatalf("NewSerpentCipher failed: %v", err)
			}
			if blk.BlockSize() != 16 {
				t.Fatalf("BlockSize = %d, want 16", blk.BlockSize())
			}
			gotCT := make([]byte, 16)
			blk.Encrypt(gotCT, tc.pt)
			if !bytes.Equal(gotCT, tc.ct) {
				t.Fatalf("Encrypt mismatch:\ngot:  %x\nwant: %x", gotCT, tc.ct)
			}
			gotPT := make([]byte, 16)
			blk.Decrypt(gotPT, gotCT)
			if !bytes.Equal(gotPT, tc.pt) {
				t.Fatalf("Decrypt mismatch:\ngot:  %x\nwant: %x", gotPT, tc.pt)
			}
		})
	}

	// Verify 128-, 192-, and 256-bit keys roundtrip and invalid key sizes fail.
	for _, keyLen := range []int{16, 24, 32} {
		key := make([]byte, keyLen)
		pt := make([]byte, 16)
		_, _ = rand.Read(key)
		_, _ = rand.Read(pt)
		blk, err := NewSerpentCipher(key)
		if err != nil {
			t.Fatalf("keyLen=%d failed: %v", keyLen, err)
		}
		ct := make([]byte, 16)
		rt := make([]byte, 16)
		blk.Encrypt(ct, pt)
		blk.Decrypt(rt, ct)
		if !bytes.Equal(rt, pt) {
			t.Fatalf("keyLen=%d roundtrip mismatch", keyLen)
		}
	}
	if _, err := NewSerpentCipher(make([]byte, 15)); err == nil {
		t.Fatal("expected error for invalid Serpent key length 15")
	}
}

func TestKeyfilePoolMixing(t *testing.T) {
	// Empty keyfiles leaves password unmodified.
	if got := ApplyKeyfiles("hello", nil); string(got) != "hello" {
		t.Fatalf("ApplyKeyfiles(nil) = %q, want %q", got, "hello")
	}

	kf1 := []byte("alpha-keyfile-contents-0123456789")
	kf2 := []byte("beta-keyfile-contents-abcdefghijklmnopqrstuvwxyz")
	kf3 := bytes.Repeat([]byte{0x5a, 0xa5, 0x13, 0x37}, 100)

	// Order independence across multiple keyfiles.
	eff123 := ApplyKeyfiles("pass", [][]byte{kf1, kf2, kf3})
	eff312 := ApplyKeyfiles("pass", [][]byte{kf3, kf1, kf2})
	eff231 := ApplyKeyfiles("pass", [][]byte{kf2, kf3, kf1})
	if len(eff123) != KeyfilePoolSize {
		t.Fatalf("expected effective password len %d, got %d", KeyfilePoolSize, len(eff123))
	}
	if !bytes.Equal(eff123, eff312) || !bytes.Equal(eff123, eff231) {
		t.Fatal("keyfile mixing is not order-independent")
	}

	// Long password (> 64 bytes) preserves full length.
	longPass := strings.Repeat("P", 80)
	effLong := ApplyKeyfiles(longPass, [][]byte{kf1})
	if len(effLong) != 80 {
		t.Fatalf("expected len 80, got %d", len(effLong))
	}
	if string(effLong[64:]) != longPass[64:] {
		t.Fatal("bytes beyond 64 should match original password")
	}

	// > 1 MiB keyfile truncation: bytes past 1 MiB must not affect pool.
	big1 := make([]byte, MaxKeyfileReadLen+4096)
	_, _ = rand.Read(big1)
	big2 := make([]byte, len(big1))
	copy(big2, big1)
	for i := MaxKeyfileReadLen; i < len(big2); i++ {
		big2[i] ^= 0xff
	}
	if !bytes.Equal(ApplyKeyfiles("", [][]byte{big1}), ApplyKeyfiles("", [][]byte{big2})) {
		t.Fatal("bytes beyond 1 MiB affected keyfile pool")
	}

	// Verify ReadKeyfiles reads at most 1 MiB and enforces MaxKeyfiles.
	dir := t.TempDir()
	kfPath := filepath.Join(dir, "big.key")
	if err := os.WriteFile(kfPath, big1, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(kfPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	kfs, err := ReadKeyfiles([]*os.File{f})
	if err != nil {
		t.Fatalf("ReadKeyfiles failed: %v", err)
	}
	if len(kfs) != 1 || len(kfs[0]) != MaxKeyfileReadLen || !bytes.Equal(kfs[0], big1[:MaxKeyfileReadLen]) {
		t.Fatalf("ReadKeyfiles returned unexpected slice len=%d", len(kfs[0]))
	}

	// Empty password + keyfile-only volume create/open/read/write.
	volPath := filepath.Join(dir, "keyfile-only.hc")
	vf, err := os.OpenFile(volPath, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := CreateWithOptions(vf, CreateOptions{
		TotalSize: 4 << 20,
		Password:  "",
		PIM:       1,
		Keyfiles:  [][]byte{kf1, kf2},
		Cipher:    "aes",
		Hash:      "sha512",
		Label:     "KEYONLY",
	})
	if err != nil {
		t.Fatalf("CreateWithOptions keyfile-only failed: %v", err)
	}
	fsys, err := OpenFS(vol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "secret.txt", strings.NewReader("keyfile-protected"), false); err != nil {
		t.Fatal(err)
	}
	if err := vol.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen with reversed keyfile order must succeed.
	vf2, err := os.OpenFile(volPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	vol2, err := OpenWithOptions(vf2, OpenOptions{
		Password: "",
		PIM:      1,
		Keyfiles: [][]byte{kf2, kf1},
		Hash:     "sha512",
	})
	if err != nil {
		t.Fatalf("OpenWithOptions keyfile-only failed: %v", err)
	}
	defer vol2.Close()
	fsys2, err := OpenFS(vol2)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := fsys2.Read([]string{"secret.txt"}, 0)
	if err != nil || string(got) != "keyfile-protected" {
		t.Fatalf("read mismatch: err=%v got=%q", err, got)
	}

	// Opening with wrong keyfile must fail.
	vf3, err := os.Open(volPath)
	if err != nil {
		t.Fatal(err)
	}
	defer vf3.Close()
	if _, err := OpenWithOptions(vf3, OpenOptions{
		Password: "",
		PIM:      1,
		Keyfiles: [][]byte{kf1},
		Hash:     "sha512",
		ReadOnly: true,
	}); err == nil {
		t.Fatal("expected wrong keyfile set to fail")
	}
}

func TestCustomPIM(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pim.hc")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	vol, err := CreateWithOptions(f, CreateOptions{
		TotalSize: 4 << 20,
		Password:  "pim-secret",
		PIM:       7,
		Cipher:    "aes",
		Hash:      "sha256",
		Label:     "PIMVOL",
	})
	if err != nil {
		t.Fatalf("CreateWithOptions PIM failed: %v", err)
	}
	if vol.Info().PIM != 7 {
		t.Fatalf("expected PIM=7, got %d", vol.Info().PIM)
	}
	if err := vol.Close(); err != nil {
		t.Fatal(err)
	}

	// Wrong PIM fails.
	fWrong, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWithOptions(fWrong, OpenOptions{
		Password: "pim-secret",
		PIM:      8,
		Hash:     "sha256",
		ReadOnly: true,
	}); err == nil {
		t.Fatal("expected wrong PIM to fail")
	}
	fWrong.Close()

	// Invalid PIM rejected.
	fBad, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWithOptions(fBad, OpenOptions{Password: "pim-secret", PIM: -1}); err == nil {
		t.Fatal("expected negative PIM to fail")
	}
	if _, err := OpenWithOptions(fBad, OpenOptions{Password: "pim-secret", PIM: MaxPIM + 1}); err == nil {
		t.Fatal("expected PIM > MaxPIM to fail")
	}
	fBad.Close()

	// Right PIM succeeds (and inspect reflects PIM in FormatText).
	fOK, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectWithOptions(fOK, OpenOptions{Password: "pim-secret", PIM: 7, Hash: "sha256"})
	fOK.Close()
	if err != nil {
		t.Fatalf("InspectWithOptions PIM=7 failed: %v", err)
	}
	if info.PIM != 7 || info.Hash != "sha256" || !strings.Contains(info.FormatText(), "PIM: 7") {
		t.Fatalf("unexpected info: %+v text=%s", info, info.FormatText())
	}
}

func TestCiphersAndHashesRoundtrip(t *testing.T) {
	if got := SupportedCiphers(); len(got) != 8 {
		t.Fatalf("expected 8 ciphers, got %v", got)
	}
	if got := SupportedHashes(); len(got) != 4 {
		t.Fatalf("expected 4 hashes, got %v", got)
	}

	combos := []struct {
		cipher   string
		hash     string
		wantBits int
	}{
		{"serpent", "blake2s", 512},
		{"twofish", "ripemd160", 512},
		{"aes-twofish", "sha256", 1024},
		{"serpent-aes", "blake2s", 1024},
		{"twofish-serpent", "sha512", 1024},
		{"aes-twofish-serpent", "blake2s", 1536},
		{"serpent-twofish-aes", "sha512", 1536},
	}

	for _, tc := range combos {
		t.Run(tc.cipher+"_"+tc.hash, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "combo.hc")
			f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			vol, err := CreateWithOptions(f, CreateOptions{
				TotalSize: 4 << 20,
				Password:  "combo-pass",
				PIM:       1,
				Cipher:    tc.cipher,
				Hash:      tc.hash,
				Label:     "COMBO",
			})
			if err != nil {
				t.Fatalf("CreateWithOptions failed: %v", err)
			}
			fsys, err := OpenFS(vol)
			if err != nil {
				t.Fatalf("OpenFS failed: %v", err)
			}
			payload := make([]byte, 32768+123)
			_, _ = rand.Read(payload)
			if _, err := fsys.WriteFile(nil, "data.bin", bytes.NewReader(payload), false); err != nil {
				t.Fatalf("WriteFile failed: %v", err)
			}
			if err := vol.Close(); err != nil {
				t.Fatal(err)
			}

			// Reopen with Hash="" (auto-detect hash & cipher chain).
			f2, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			vol2, err := OpenWithOptions(f2, OpenOptions{
				Password: "combo-pass",
				PIM:      1,
			})
			if err != nil {
				t.Fatalf("OpenWithOptions failed: %v", err)
			}
			defer vol2.Close()
			info := vol2.Info()
			if info.Cipher != tc.cipher || info.Hash != tc.hash || info.MKBits != tc.wantBits {
				t.Fatalf("unexpected header info: %+v", info)
			}
			fsys2, err := OpenFS(vol2)
			if err != nil {
				t.Fatalf("reopen OpenFS failed: %v", err)
			}
			got, _, err := fsys2.Read([]string{"data.bin"}, 0)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("read mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
			}
		})
	}
}

func TestHiddenVolumeHeaderDetection(t *testing.T) {
	const totalSize = int64(8 << 20)
	const hiddenOffset = uint64(4 << 20)
	const hiddenSize = uint64(3 << 20)

	p := filepath.Join(t.TempDir(), "outer-and-hidden.hc")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	outerVol, err := CreateWithOptions(f, CreateOptions{
		TotalSize: totalSize,
		Password:  "outer-pass",
		PIM:       1,
		Cipher:    "aes",
		Hash:      "sha512",
		Label:     "OUTER",
	})
	if err != nil {
		t.Fatalf("Create outer failed: %v", err)
	}
	if err := outerVol.Close(); err != nil {
		t.Fatal(err)
	}

	// Embed a valid hidden volume header at offset 65536 (and backup at EOF-65536)
	// with a separate cipher/hash/key and format FAT inside the hidden region.
	hiddenCS, _ := findCipherChain("serpent")
	hiddenKDF, _ := findKDF("blake2s")
	hiddenMK := make([]byte, hiddenCS.keyLen())
	_, _ = rand.Read(hiddenMK)
	hiddenPlain := buildHeaderPlain(hiddenOffset, hiddenSize, hiddenSize, hiddenMK)
	effHidden := ApplyKeyfiles("hidden-pass", nil)
	hPrimary, err := encryptHeader(effHidden, hiddenKDF, 2, hiddenCS, hiddenPlain)
	if err != nil {
		t.Fatal(err)
	}
	hBackup, err := encryptHeader(effHidden, hiddenKDF, 2, hiddenCS, hiddenPlain)
	if err != nil {
		t.Fatal(err)
	}

	hf, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hf.WriteAt(hPrimary, HeaderAreaLen); err != nil {
		t.Fatal(err)
	}
	if _, err := hf.WriteAt(hBackup, totalSize-HeaderAreaLen); err != nil {
		t.Fatal(err)
	}
	hf.Close()

	// Unlock hidden volume directly with Hidden: true and write a file inside it.
	f1, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	hVol, err := OpenWithOptions(f1, OpenOptions{
		Password: "hidden-pass",
		PIM:      2,
		Hash:     "blake2s",
		Hidden:   true,
	})
	if err != nil {
		t.Fatalf("Open hidden volume failed: %v", err)
	}
	if !hVol.Info().Hidden || hVol.Info().DataOffset != hiddenOffset || hVol.Info().DataSize != hiddenSize || hVol.Info().Cipher != "serpent" {
		t.Fatalf("unexpected hidden HeaderInfo: %+v", hVol.Info())
	}
	if err := FormatFAT32(hVol, "HIDDEN"); err != nil {
		t.Fatalf("FormatFAT32 hidden failed: %v", err)
	}
	hFS, err := OpenFS(hVol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hFS.WriteFile(nil, "secret-hidden.txt", strings.NewReader("top-secret-hidden-data"), false); err != nil {
		t.Fatal(err)
	}
	hVol.Close()

	// Auto-detect hidden volume even when Hidden: false (falls through primary slot 0 to hidden slot 65536).
	f2, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	hVol2, err := OpenWithOptions(f2, OpenOptions{
		Password: "hidden-pass",
		PIM:      2,
		Hash:     "blake2s",
		ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("auto-detect hidden volume failed: %v", err)
	}
	defer hVol2.Close()
	if !hVol2.Info().Hidden || !strings.Contains(hVol2.Info().FormatText(), "Volume type: hidden") {
		t.Fatalf("expected Hidden=true, got %+v", hVol2.Info())
	}
	hFS2, err := OpenFS(hVol2)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := hFS2.Read([]string{"secret-hidden.txt"}, 0)
	if err != nil || string(got) != "top-secret-hidden-data" {
		t.Fatalf("hidden read mismatch: err=%v got=%q", err, got)
	}

	// Corrupt primary hidden header (65536) and verify hidden backup header (EOF-65536) works.
	fCorrupt, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fCorrupt.WriteAt(make([]byte, HeaderSize), HeaderAreaLen); err != nil {
		t.Fatal(err)
	}
	fCorrupt.Close()

	f3, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f3.Close()
	info, err := InspectWithOptions(f3, OpenOptions{
		Password: "hidden-pass",
		PIM:      2,
		Hash:     "blake2s",
		Hidden:   true,
	})
	if err != nil || !info.Hidden {
		t.Fatalf("hidden backup header fallback failed: info=%+v err=%v", info, err)
	}
}

func TestCreateOpenAndFATOperations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int64
		wantType string
	}{
		{"FAT16_4MiB", 4 << 20, "FAT16"},
		{"FAT32_40MiB", 40 << 20, "FAT32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "vault.hc")
			f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			vol, err := Create(f, tc.size, "secret-pass-42", "MYVAULT")
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			fsys, err := OpenFS(vol)
			if err != nil {
				t.Fatalf("OpenFS failed: %v", err)
			}
			if fsys.Type() != tc.wantType {
				t.Fatalf("expected %s, got %s", tc.wantType, fsys.Type())
			}

			// Create nested directories and unicode long filenames
			if err := fsys.Mkdir([]string{"文档资料"}); err != nil {
				t.Fatalf("Mkdir failed: %v", err)
			}
			if err := fsys.Mkdir([]string{"文档资料", "2026年度归档"}); err != nil {
				t.Fatalf("nested Mkdir failed: %v", err)
			}
			payload := make([]byte, 131072+777)
			if _, err := rand.Read(payload); err != nil {
				t.Fatal(err)
			}
			if _, err := fsys.WriteFile([]string{"文档资料", "2026年度归档"}, "机密备忘录-v1.txt", bytes.NewReader(payload), false); err != nil {
				t.Fatalf("WriteFile failed: %v", err)
			}
			// Overwrite test
			if _, err := fsys.WriteFile([]string{"文档资料", "2026年度归档"}, "机密备忘录-v1.txt", strings.NewReader("updated"), false); err == nil {
				t.Fatal("expected ErrExist when overwrite=false")
			}
			if _, err := fsys.WriteFile([]string{"文档资料"}, "readme.md", strings.NewReader("# Hello Vault\n"), false); err != nil {
				t.Fatalf("WriteFile readme failed: %v", err)
			}
			// Move / rename across directories
			if err := fsys.Move([]string{"文档资料", "readme.md"}, []string{"文档资料", "2026年度归档", "说明文档.md"}); err != nil {
				t.Fatalf("Move failed: %v", err)
			}
			// Close and reopen from disk to verify persistence and encryption
			if err := vol.Close(); err != nil {
				t.Fatal(err)
			}

			// Wrong password must fail
			fWrong, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := OpenWithOptions(fWrong, OpenOptions{Password: "wrong-password", Hash: "sha512", ReadOnly: true}); err == nil {
				t.Fatal("expected wrong password to fail")
			}
			fWrong.Close()

			// Inspect header without mounting
			fInspect, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			info, err := Inspect(fInspect, "secret-pass-42")
			fInspect.Close()
			if err != nil || info.Cipher != "aes" || info.Hash != "sha512" || info.Version != 5 {
				t.Fatalf("unexpected inspect info: %+v err=%v", info, err)
			}

			// Reopen read-write and verify exact bytes & seeking
			f2, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			vol2, err := Open(f2, "secret-pass-42", false)
			if err != nil {
				t.Fatalf("reopen failed: %v", err)
			}
			defer vol2.Close()
			fsys2, err := OpenFS(vol2)
			if err != nil {
				t.Fatalf("reopen OpenFS failed: %v", err)
			}
			got, _, err := fsys2.Read([]string{"文档资料", "2026年度归档", "机密备忘录-v1.txt"}, 0)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("read mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
			}
			// Test Seek/Read (HTTP Range streaming)
			fr, err := fsys2.OpenFile([]string{"文档资料", "2026年度归档", "机密备忘录-v1.txt"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fr.Seek(4096, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			slice := make([]byte, 5000)
			if _, err := io.ReadFull(fr, slice); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(slice, payload[4096:9096]) {
				t.Fatal("seek/read slice mismatch")
			}

			// Recursive remove
			freeBefore, total := fsys2.FreeSpace()
			if total == 0 || freeBefore >= total {
				t.Fatalf("unexpected space stats: free=%d total=%d", freeBefore, total)
			}
			if err := fsys2.Remove([]string{"文档资料"}); err != nil {
				t.Fatalf("Remove failed: %v", err)
			}
			freeAfter, _ := fsys2.FreeSpace()
			if freeAfter <= freeBefore {
				t.Fatalf("expected free space to grow after remove: before=%d after=%d", freeBefore, freeAfter)
			}
			entries, err := fsys2.List(nil)
			if err != nil || len(entries) != 0 {
				t.Fatalf("expected empty root after remove, got %+v err=%v", entries, err)
			}
		})
	}
}

func TestInteropWithCryptsetupAndVeraCryptCLI(t *testing.T) {
	// 1. Verify cryptsetup accepts a container created by our Go Create()
	if tool, err := exec.LookPath("cryptsetup"); err == nil {
		p := filepath.Join(t.TempDir(), "go-created.hc")
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		vol, err := Create(f, 4<<20, "interop-pass-99", "GOINTEROP")
		if err != nil {
			t.Fatal(err)
		}
		fsys, err := OpenFS(vol)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fsys.WriteFile(nil, "hello-world.txt", strings.NewReader("from go"), false); err != nil {
			t.Fatal(err)
		}
		// Optional: verify mdir reads our decrypted FAT image cleanly
		if mdir, err := exec.LookPath("mdir"); err == nil {
			rawImg := filepath.Join(t.TempDir(), "plain.img")
			plain := make([]byte, vol.Size())
			if _, err := vol.ReadAt(plain, 0); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rawImg, plain, 0600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(mdir, "-i", rawImg, "::/").CombinedOutput()
			if err != nil || !strings.Contains(string(out), "hello-world.txt") {
				t.Fatalf("mdir failed on Go FAT image: err=%v out=%s", err, out)
			}
		}
		vol.Close()

		cmd := exec.Command(tool, "tcryptDump", "--veracrypt", "--tries=1", p)
		cmd.Stdin = strings.NewReader("interop-pass-99\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "VERACRYPT header information") || !strings.Contains(string(out), "sha512") {
			t.Fatalf("cryptsetup rejected Go VeraCrypt header: err=%v out=%s", err, out)
		}
	}

	// 2. Verify our Go OpenWithOptions() + OpenFS() unlocks real veracrypt CLI containers
	// across Serpent, BLAKE2s, cascaded XTS, custom PIM, and keyfiles!
	if vc, err := exec.LookPath("veracrypt"); err == nil {
		t.Run("CLI_AES_SHA512", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "cli-created.hc")
			cmd := exec.Command(vc, "--text", "--create", p,
				"--volume-type=normal", "--size=4M",
				"--encryption=AES", "--hash=sha-512",
				"--filesystem=FAT", "--password=vc-cli-pass",
				"--pim=0", "--keyfiles=", "--random-source=/dev/urandom",
				"--quick", "--non-interactive")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("veracrypt CLI create failed: err=%v out=%s", err, out)
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			vol, err := Open(f, "vc-cli-pass", false)
			if err != nil {
				t.Fatalf("Go Open failed on real veracrypt CLI volume: %v", err)
			}
			defer vol.Close()
			fsys, err := OpenFS(vol)
			if err != nil {
				sec0 := make([]byte, 512)
				_, _ = vol.ReadAt(sec0, 0)
				t.Fatalf("Go OpenFS failed on real veracrypt CLI volume: %v (sec0[0:64]=%x sec0[510:512]=%x)", err, sec0[:64], sec0[510:512])
			}
			if _, err := fsys.WriteFile(nil, "你好VeraCrypt.txt", strings.NewReader("interop ok"), false); err != nil {
				t.Fatalf("WriteFile into real veracrypt CLI volume failed: %v", err)
			}
			got, _, err := fsys.Read([]string{"你好VeraCrypt.txt"}, 0)
			if err != nil || string(got) != "interop ok" {
				t.Fatalf("read back failed: err=%v got=%q", err, got)
			}
		})

		t.Run("CLI_Serpent_BLAKE2s_PIM_Keyfile", func(t *testing.T) {
			dir := t.TempDir()
			kfPath := filepath.Join(dir, "vc.key")
			kfBytes := []byte("real-veracrypt-cli-keyfile-0123456789abcdef")
			if err := os.WriteFile(kfPath, kfBytes, 0600); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "cli-serpent.hc")
			cmd := exec.Command(vc, "--text", "--create", p,
				"--volume-type=normal", "--size=4M",
				"--encryption=Serpent", "--hash=blake2s",
				"--filesystem=FAT", "--password=serpent-cli-pass-12345678",
				"--pim=1", "--keyfiles="+kfPath, "--random-source=/dev/urandom",
				"--quick", "--non-interactive")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("veracrypt CLI create Serpent/BLAKE2s failed: err=%v out=%s", err, out)
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			vol, err := OpenWithOptions(f, OpenOptions{
				Password: "serpent-cli-pass-12345678",
				PIM:      1,
				Keyfiles: [][]byte{kfBytes},
				Hash:     "blake2s",
			})
			if err != nil {
				t.Fatalf("Go OpenWithOptions failed on real Serpent/BLAKE2s/PIM/Keyfile CLI volume: %v", err)
			}
			defer vol.Close()
			if vol.Info().Cipher != "serpent" || vol.Info().Hash != "blake2s" || vol.Info().PIM != 1 {
				t.Fatalf("unexpected info: %+v", vol.Info())
			}
			if _, err := OpenFS(vol); err != nil {
				t.Fatalf("Go OpenFS failed on real Serpent/BLAKE2s CLI volume: %v", err)
			}
		})

		t.Run("CLI_Cascade_AES_Twofish_Serpent", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "cli-cascade.hc")
			cmd := exec.Command(vc, "--text", "--create", p,
				"--volume-type=normal", "--size=4M",
				"--encryption=AES-Twofish-Serpent", "--hash=sha-256",
				"--filesystem=FAT", "--password=cascade-cli-pass-12345678",
				"--pim=1", "--keyfiles=", "--random-source=/dev/urandom",
				"--quick", "--non-interactive")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("veracrypt CLI create cascade failed: err=%v out=%s", err, out)
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			vol, err := OpenWithOptions(f, OpenOptions{
				Password: "cascade-cli-pass-12345678",
				PIM:      1,
				Hash:     "sha256",
			})
			if err != nil {
				t.Fatalf("Go OpenWithOptions failed on real AES-Twofish-Serpent CLI volume: %v", err)
			}
			defer vol.Close()
			if vol.Info().Cipher != "aes-twofish-serpent" || vol.Info().MKBits != 1536 {
				t.Fatalf("unexpected info: %+v", vol.Info())
			}
			if _, err := OpenFS(vol); err != nil {
				t.Fatalf("Go OpenFS failed on real AES-Twofish-Serpent CLI volume: %v", err)
			}
		})
	}
}

type countingMemDev struct {
	data       []byte
	reads      int
	writes     int
	readBytes  int64
	writeBytes int64
}

func (d *countingMemDev) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(d.data)) {
		return 0, io.EOF
	}
	d.reads++
	n := copy(p, d.data[off:])
	d.readBytes += int64(n)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (d *countingMemDev) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > int64(len(d.data)) {
		return 0, io.ErrShortWrite
	}
	d.writes++
	n := copy(d.data[off:], p)
	d.writeBytes += int64(n)
	return n, nil
}

func (d *countingMemDev) Size() int64    { return int64(len(d.data)) }
func (d *countingMemDev) ReadOnly() bool { return false }
func (d *countingMemDev) Sync() error    { return nil }

func TestFATWindowCacheAndContiguousReadCoalescing(t *testing.T) {
	// 8 MiB FAT16 volume (clusterSize = 512..2048 -> hundreds of clusters for a 256 KiB file).
	dev := &countingMemDev{data: make([]byte, 8<<20)}
	if err := FormatFAT32(dev, "FASTTEST"); err != nil {
		t.Fatal(err)
	}
	fsys, err := OpenFS(dev)
	if err != nil {
		t.Fatal(err)
	}

	// Write a contiguous 256 KiB file.
	payload := make([]byte, 256<<10)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "big.bin", bytes.NewReader(payload), true); err != nil {
		t.Fatal(err)
	}

	// Measure FAT ReadAt count during OpenFile (readClusterChain).
	dev.reads = 0
	fr, err := fsys.OpenFile([]string{"big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	openReads := dev.reads
	if len(fr.chain) < 32 {
		t.Fatalf("expected multi-cluster chain, got %d clusters", len(fr.chain))
	}
	// With 64 KiB FAT window cache, opening a multi-cluster file should use <= 4 reads
	// (directory + 1 FAT window), nowhere near len(fr.chain).
	if openReads > 6 {
		t.Fatalf("FAT window cache did not coalesce reads: openReads=%d clusters=%d", openReads, len(fr.chain))
	}

	// Measure coalesced FileReader.Read calls.
	dev.reads = 0
	buf := make([]byte, len(payload))
	n, err := io.ReadFull(fr, buf)
	if err != nil || n != len(payload) || !bytes.Equal(buf, payload) {
		t.Fatalf("coalesced read mismatch: n=%d err=%v", n, err)
	}
	if dev.reads > 2 {
		t.Fatalf("expected contiguous cluster runs coalesced into <=2 ReadAt calls, got %d (clusters=%d)", dev.reads, len(fr.chain))
	}

	// Verify fragmented chain + FAT cache invalidation after delete & rewrite.
	if _, err := fsys.WriteFile(nil, "a.bin", bytes.NewReader(bytes.Repeat([]byte("A"), 16<<10)), true); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "b.bin", bytes.NewReader(bytes.Repeat([]byte("B"), 16<<10)), true); err != nil {
		t.Fatal(err)
	}
	if err := fsys.Remove([]string{"a.bin"}); err != nil {
		t.Fatal(err)
	}
	fragData := make([]byte, 48<<10)
	if _, err := rand.Read(fragData); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "frag.bin", bytes.NewReader(fragData), true); err != nil {
		t.Fatal(err)
	}
	fr2, err := fsys.OpenFile([]string{"frag.bin"})
	if err != nil {
		t.Fatal(err)
	}
	gotFrag, err := io.ReadAll(fr2)
	if err != nil || !bytes.Equal(gotFrag, fragData) {
		t.Fatalf("fragmented read mismatch: len=%d err=%v", len(gotFrag), err)
	}
}

type failingReader struct {
	rem int64
	err error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.rem <= 0 {
		return 0, r.err
	}
	n := len(p)
	if int64(n) > r.rem {
		n = int(r.rem)
	}
	for i := 0; i < n; i++ {
		p[i] = byte(i)
	}
	r.rem -= int64(n)
	return n, nil
}

type repeatingZeroReader struct{}

func (repeatingZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func assertFATParity(t *testing.T, dev *countingMemDev, fsys *FS) {
	t.Helper()
	if fsys.numFATs < 2 {
		return
	}
	fat1 := dev.data[fsys.fatOffset : fsys.fatOffset+fsys.fatBytes]
	for i := uint32(1); i < fsys.numFATs; i++ {
		off := fsys.fatOffset + int64(i)*fsys.fatBytes
		fati := dev.data[off : off+fsys.fatBytes]
		if !bytes.Equal(fat1, fati) {
			t.Fatalf("FAT1 and FAT%d diverged", i+1)
		}
	}
}

func TestBatchedFATWriteFilePerformanceAndRollback(t *testing.T) {
	// 40 MiB FAT32 volume (clusterSize=512 -> 4 MiB file = 8,192 clusters).
	dev := &countingMemDev{data: make([]byte, 40<<20)}
	if err := FormatFAT32(dev, "BATCH32"); err != nil {
		t.Fatal(err)
	}
	fsys, err := OpenFS(dev)
	if err != nil {
		t.Fatal(err)
	}
	if fsys.Type() != "FAT32" {
		t.Fatalf("expected FAT32, got %s", fsys.Type())
	}

	// 1. Measure ReadAt/WriteAt reduction on a 4 MiB + 333 byte write (~8,193 clusters).
	payload := make([]byte, (4<<20)+333)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	dev.reads, dev.writes, dev.readBytes, dev.writeBytes = 0, 0, 0, 0
	ent, err := fsys.WriteFile(nil, "large-video.bin", bytes.NewReader(payload), false)
	if err != nil {
		t.Fatalf("WriteFile 4MiB failed: %v", err)
	}
	if ent.Size != int64(len(payload)) {
		t.Fatalf("entry size = %d, want %d", ent.Size, len(payload))
	}
	// Previously: ~24,579 ReadAt (~512 MiB) + ~40,965 WriteAt for 8,193 clusters.
	// With batched FAT window scan + coalesced writes + single dirty sector flush:
	// < 20 ReadAt (< 256 KiB) and < 40 WriteAt!
	if dev.reads >= 20 {
		t.Fatalf("expected batched FAT ReadAt < 20, got %d (readBytes=%d)", dev.reads, dev.readBytes)
	}
	if dev.writes >= 40 {
		t.Fatalf("expected batched WriteAt < 40, got %d (writeBytes=%d)", dev.writes, dev.writeBytes)
	}
	if dev.readBytes >= 256<<10 {
		t.Fatalf("expected FAT readBytes < 256 KiB, got %d", dev.readBytes)
	}

	// Verify byte-for-byte integrity and FAT1/FAT2 parity.
	got, _, err := fsys.Read([]string{"large-video.bin"}, 0)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("4MiB readback mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
	}
	assertFATParity(t, dev, fsys)

	// 2. Fragmented + wrap-around allocation integrity.
	chunkA := make([]byte, 128<<10)
	chunkB := make([]byte, 128<<10)
	chunkC := make([]byte, 128<<10)
	_, _ = rand.Read(chunkA)
	_, _ = rand.Read(chunkB)
	_, _ = rand.Read(chunkC)
	if _, err := fsys.WriteFile(nil, "a.dat", bytes.NewReader(chunkA), false); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "b.dat", bytes.NewReader(chunkB), false); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.WriteFile(nil, "c.dat", bytes.NewReader(chunkC), false); err != nil {
		t.Fatal(err)
	}
	if err := fsys.Remove([]string{"a.dat"}); err != nil {
		t.Fatal(err)
	}
	if err := fsys.Remove([]string{"c.dat"}); err != nil {
		t.Fatal(err)
	}
	// Force nextFreeHint near the end of the FAT so allocation must wrap around
	// and bridge across fragmented holes cleanly.
	fsys.mu.Lock()
	fsys.nextFreeHint = fsys.totalClusters - 10
	fsys.mu.Unlock()

	wrapPayload := make([]byte, 320<<10+19)
	_, _ = rand.Read(wrapPayload)
	if _, err := fsys.WriteFile(nil, "wrapped.bin", bytes.NewReader(wrapPayload), false); err != nil {
		t.Fatalf("wrap-around WriteFile failed: %v", err)
	}
	gotWrap, _, err := fsys.Read([]string{"wrapped.bin"}, 0)
	if err != nil || !bytes.Equal(gotWrap, wrapPayload) {
		t.Fatalf("wrap-around readback mismatch: err=%v len=%d", err, len(gotWrap))
	}
	// Verify empty (0-byte) file write works cleanly too.
	if _, err := fsys.WriteFile(nil, "empty.txt", bytes.NewReader(nil), false); err != nil {
		t.Fatalf("empty WriteFile failed: %v", err)
	}
	gotEmpty, _, err := fsys.Read([]string{"empty.txt"}, 0)
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("empty readback mismatch: err=%v len=%d", err, len(gotEmpty))
	}
	assertFATParity(t, dev, fsys)

	// 3. ErrNoSpace rollback: FAT1/FAT2 and free space must remain untouched.
	freeBefore, _ := fsys.FreeSpace()
	fatSnap := append([]byte(nil), dev.data[fsys.fatOffset:fsys.fatOffset+fsys.fatBytes*int64(fsys.numFATs)]...)
	oversize := io.LimitReader(repeatingZeroReader{}, freeBefore+(1<<20))
	if _, err := fsys.WriteFile(nil, "too-big.bin", oversize, false); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("expected ErrNoSpace, got %v", err)
	}
	freeAfter, _ := fsys.FreeSpace()
	if freeAfter != freeBefore {
		t.Fatalf("free space leaked on ErrNoSpace: before=%d after=%d", freeBefore, freeAfter)
	}
	if !bytes.Equal(dev.data[fsys.fatOffset:fsys.fatOffset+fsys.fatBytes*int64(fsys.numFATs)], fatSnap) {
		t.Fatal("FAT tables modified after ErrNoSpace rollback")
	}
	if _, err := fsys.Stat([]string{"too-big.bin"}); err == nil {
		t.Fatal("failed file entry exists after ErrNoSpace")
	}

	// 4. Reader error rollback with overwrite=true preserves existing file & FAT.
	errBoom := errors.New("simulated stream error")
	if _, err := fsys.WriteFile(nil, "b.dat", &failingReader{rem: 300 << 10, err: errBoom}, true); !errors.Is(err, errBoom) {
		t.Fatalf("expected errBoom, got %v", err)
	}
	freeAfterErr, _ := fsys.FreeSpace()
	if freeAfterErr != freeBefore {
		t.Fatalf("free space leaked on reader error: before=%d after=%d", freeBefore, freeAfterErr)
	}
	if !bytes.Equal(dev.data[fsys.fatOffset:fsys.fatOffset+fsys.fatBytes*int64(fsys.numFATs)], fatSnap) {
		t.Fatal("FAT tables modified after reader error rollback")
	}
	gotB, _, err := fsys.Read([]string{"b.dat"}, 0)
	if err != nil || !bytes.Equal(gotB, chunkB) {
		t.Fatalf("existing file clobbered after failed overwrite: err=%v", err)
	}

	// 5. Post-flush rollback on FAT16 when fixed root directory runs out of slots.
	dev16 := &countingMemDev{data: make([]byte, 4<<20)}
	if err := FormatFAT32(dev16, "ROOT16"); err != nil {
		t.Fatal(err)
	}
	fs16, err := OpenFS(dev16)
	if err != nil {
		t.Fatal(err)
	}
	if fs16.Type() != "FAT16" {
		t.Fatalf("expected FAT16, got %s", fs16.Type())
	}
	// Fill fixed 512-slot root directory with 0-byte files (each uses 2 slots: 1 LFN + 1 8.3).
	for i := 0; i < 300; i++ {
		_, err := fs16.WriteFile(nil, fmt.Sprintf("f%03d.txt", i), bytes.NewReader(nil), false)
		if errors.Is(err, ErrNoSpace) {
			break
		}
		if err != nil {
			t.Fatalf("fill root dir %d: %v", i, err)
		}
	}
	free16Before, _ := fs16.FreeSpace()
	if _, err := fs16.WriteFile(nil, "overflow-root-dir.bin", bytes.NewReader(make([]byte, 16<<10)), false); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("expected ErrNoSpace when FAT16 root dir full, got %v", err)
	}
	free16After, _ := fs16.FreeSpace()
	if free16After != free16Before {
		t.Fatalf("FAT16 post-flush rollback leaked clusters: before=%d after=%d", free16Before, free16After)
	}
	assertFATParity(t, dev16, fs16)
}
