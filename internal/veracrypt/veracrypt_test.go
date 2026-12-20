package veracrypt

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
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
