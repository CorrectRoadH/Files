package veracrypt

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
			if _, err := Open(fWrong, "wrong-password", true); err == nil {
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

	// 2. Verify our Go Open() + OpenFS() unlocks and writes into a real veracrypt CLI container!
	if vc, err := exec.LookPath("veracrypt"); err == nil {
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
	}
}
