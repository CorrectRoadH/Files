package plugins

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRcloneReveal(t *testing.T, obscured string) (string, []byte) {
	t.Helper()
	if strings.Contains(obscured, "=") {
		t.Fatalf("expected unpadded RawURLEncoding, got %q", obscured)
	}
	raw, err := base64.RawURLEncoding.DecodeString(obscured)
	if err != nil {
		t.Fatalf("RawURLEncoding decode failed for %q: %v", obscured, err)
	}
	if len(raw) < aes.BlockSize {
		t.Fatalf("decoded obscured password too short: %d bytes", len(raw))
	}
	iv := append([]byte(nil), raw[:aes.BlockSize]...)
	plain := make([]byte, len(raw)-aes.BlockSize)
	block, err := aes.NewCipher(rcloneCryptKey)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	cipher.NewCTR(block, iv).XORKeyStream(plain, raw[aes.BlockSize:])
	return string(plain), iv
}

func envValue(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, kv := range env {
		if after, ok := strings.CutPrefix(kv, prefix); ok {
			return after, true
		}
	}
	return "", false
}

func TestRcloneObscureRoundtrip(t *testing.T) {
	cases := []struct {
		name  string
		plain string
	}{
		{"empty", ""},
		{"single-byte", "a"},
		{"short-ascii", "hunter2"},
		{"block-minus-1", strings.Repeat("A", 15)},
		{"block-exact", strings.Repeat("B", 16)},
		{"block-plus-1", strings.Repeat("C", 17)},
		{"two-blocks-minus-1", strings.Repeat("D", 31)},
		{"two-blocks-exact", strings.Repeat("E", 32)},
		{"two-blocks-plus-1", strings.Repeat("F", 33)},
		{"symbols", `p@ss!w0rd#$%^&*()_+-=[]{}|;:',.<>?/~`},
		{"utf8-multibyte", "密码🔐日本語テスト—éàü"},
		{"max-setup-len", strings.Repeat("x", 1024)},
		{"long-4k", strings.Repeat("0123456789abcdef", 256)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs, err := rcloneObscure(tc.plain)
			if err != nil {
				t.Fatalf("rcloneObscure failed: %v", err)
			}
			got, iv := testRcloneReveal(t, obs)
			if len(iv) != aes.BlockSize {
				t.Fatalf("unexpected IV length: %d", len(iv))
			}
			if got != tc.plain {
				t.Fatalf("roundtrip mismatch: got %q, want %q", got, tc.plain)
			}
			raw, _ := base64.RawURLEncoding.DecodeString(obs)
			if len(raw) != aes.BlockSize+len(tc.plain) {
				t.Fatalf("decoded length mismatch: got %d, want %d", len(raw), aes.BlockSize+len(tc.plain))
			}
		})
	}
}

func TestRcloneObscureRandomIVUniqueness(t *testing.T) {
	const password = "same-secret-password"
	seenOutputs := make(map[string]struct{}, 32)
	seenIVs := make(map[string]struct{}, 32)
	for i := range 32 {
		obs, err := rcloneObscure(password)
		if err != nil {
			t.Fatalf("iteration %d failed: %v", i, err)
		}
		if _, dup := seenOutputs[obs]; dup {
			t.Fatalf("duplicate obscured output on iteration %d: %q", i, obs)
		}
		seenOutputs[obs] = struct{}{}

		plain, iv := testRcloneReveal(t, obs)
		if plain != password {
			t.Fatalf("reveal mismatch on iteration %d: got %q", i, plain)
		}
		ivKey := string(iv)
		if _, dup := seenIVs[ivKey]; dup {
			t.Fatalf("duplicate IV generated on iteration %d", i)
		}
		seenIVs[ivKey] = struct{}{}
	}
}

func TestTransportSetupPureGoAvoidsSubprocess(t *testing.T) {
	// Clear PATH so any attempt to exec `rclone` would fail immediately.
	t.Setenv("PATH", "")

	smbProfile := Profile{
		"host":   "127.0.0.1",
		"port":   "445",
		"share":  "Books",
		"user":   "alice",
		"domain": "WORKGROUP",
	}
	webdavProfile := Profile{
		"url":  "https://dav.example.com/files",
		"user": "bob",
	}
	secrets := Profile{"password": "p@ss-密码-42"}

	for _, bin := range []string{"", "rclone", "/nonexistent/path/to/rclone"} {
		tr := Transport{Binary: bin}
		for _, tc := range []struct {
			kind    string
			profile Profile
		}{
			{"smb", smbProfile},
			{"webdav", webdavProfile},
		} {
			env, err := tr.setup(t.Context(), tc.kind, tc.profile, secrets)
			if err != nil {
				t.Fatalf("Binary=%q kind=%s setup failed with empty PATH: %v", bin, tc.kind, err)
			}
			pass, ok := envValue(env, "RCLONE_CONFIG_FILES_PASS")
			if !ok || pass == "" {
				t.Fatalf("Binary=%q kind=%s missing RCLONE_CONFIG_FILES_PASS in %v", bin, tc.kind, env)
			}
			revealed, _ := testRcloneReveal(t, pass)
			if revealed != secrets["password"] {
				t.Fatalf("Binary=%q kind=%s revealed %q, want %q", bin, tc.kind, revealed, secrets["password"])
			}
		}
	}

	// Invalid passwords must still be rejected.
	for _, bad := range []string{"", "line1\nline2", "car\rret", "nul\x00byte", strings.Repeat("a", 1025)} {
		if _, err := (Transport{}).setup(t.Context(), "smb", smbProfile, Profile{"password": bad}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for bad password len=%d, got %v", len(bad), err)
		}
	}
}

func TestTransportSetupDelegatesToCustomBinary(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "invocations.log")
	mockBin := filepath.Join(dir, "rclone-mock")
	script := `#!/bin/sh
set -eu
printf '%s\n' "$*" >> ` + logFile + `
if [ "$1" = "obscure" ] && [ "$2" = "-" ]; then
  val="$(cat)"
  printf 'mock-obscured:%s\n' "$val"
  exit 0
fi
exit 2
`
	if err := os.WriteFile(mockBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	tr := Transport{Binary: mockBin}
	env, err := tr.setup(t.Context(), "smb", Profile{
		"host":   "127.0.0.1",
		"port":   "445",
		"share":  "Books",
		"user":   "alice",
		"domain": "WORKGROUP",
	}, Profile{"password": "stub-secret"})
	if err != nil {
		t.Fatalf("custom binary setup failed: %v", err)
	}
	pass, ok := envValue(env, "RCLONE_CONFIG_FILES_PASS")
	if !ok || pass != "mock-obscured:stub-secret" {
		t.Fatalf("expected delegated obscure output, got %q (ok=%v)", pass, ok)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil || strings.TrimSpace(string(logged)) != "obscure -" {
		t.Fatalf("expected mock invocation 'obscure -', got %q (err=%v)", string(logged), err)
	}

	// Failing custom binary must propagate an error.
	failBin := filepath.Join(dir, "transport-fail")
	if err := os.WriteFile(failBin, []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := (Transport{Binary: failBin}).setup(t.Context(), "webdav", Profile{
		"url":  "https://dav.example.com",
		"user": "bob",
	}, Profile{"password": "secret"}); err == nil {
		t.Fatal("expected error from failing custom mock binary")
	}
}
