package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type security struct {
	Secret   string
	Last     int64
	Recovery []string
}

func random() string         { return rand.Text() }
func digest(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

var missingKey = errors.New("请配置 FILES_MASTER_KEY（32 字节密钥的 Base64 编码）")

// Precomputed cost-12 bcrypt hash used to equalize login timing for unknown users.
var dummyHash = []byte("$2a$12$8C5y0wM1v4b2n7k9p3q6rO5y0wM1v4b2n7k9p3q6rO5y0wM1v4b2n")

func master() (cipher.AEAD, error) {
	raw := os.Getenv("FILES_MASTER_KEY")
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(raw)
	}
	if err != nil || len(key) != 32 {
		return nil, missingKey
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, missingKey
	}
	return cipher.NewGCMWithRandomNonce(b)
}

func loadSecurity(ctx context.Context, tx *sql.Tx, user string) (security, error) {
	var raw string
	var sec security
	if err := tx.QueryRowContext(ctx, "SELECT security FROM files_identity WHERE username=$1", user).Scan(&raw); err != nil {
		return sec, err
	}
	err := json.Unmarshal([]byte(raw), &sec)
	return sec, err
}

func (sec security) save(ctx context.Context, tx *sql.Tx, user string) error {
	_, err := tx.ExecContext(ctx, "UPDATE files_identity SET security=$1 WHERE username=$2", encode(sec), user)
	return err
}

func (sec *security) verify(user, code string) error {
	if sec.Secret == "" {
		return nil
	}
	want := []byte(digest(code))
	matched := -1
	for i, candidate := range sec.Recovery {
		if subtle.ConstantTimeCompare([]byte(candidate), want) == 1 {
			matched = i
		}
	}
	if matched >= 0 {
		sec.Recovery = slices.Delete(sec.Recovery, matched, matched+1)
		return nil
	}
	m, err := master()
	if err != nil {
		return err
	}
	buf, err := base64.StdEncoding.DecodeString(sec.Secret)
	if err != nil {
		return denied
	}
	plain, err := m.Open(nil, nil, buf, []byte("Files/TOTP/"+user))
	if err != nil {
		return denied
	}
	now := time.Now().Unix() / 30
	for _, n := range []int64{now, now - 1, now + 1} {
		if n <= sec.Last {
			continue
		}
		v, err := totp.GenerateCode(string(plain), time.Unix(n*30, 0))
		if err == nil && subtle.ConstantTimeCompare([]byte(v), []byte(code)) == 1 {
			sec.Last = n
			return nil
		}
	}
	return denied
}

func (s *Service) Authenticate(r *http.Request) (Principal, error) { return s.authenticate(r, s.db) }
func (s *Service) authenticate(r *http.Request, q query) (Principal, error) {
	ctx := r.Context()
	var user string
	auth := r.Header.Get("Authorization")
	if auth != "" {
		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || token == "" || q.QueryRowContext(ctx, "SELECT username FROM files_api_tokens WHERE digest=$1 AND expires>$2", digest(token), time.Now().Unix()).Scan(&user) != nil {
			return Principal{}, denied
		}
	} else {
		c, err := r.Cookie("files_session")
		if err != nil || c.Value == "" || q.QueryRowContext(ctx, "SELECT username FROM files_sessions WHERE token=$1 AND expires>$2", digest(c.Value), time.Now().Unix()).Scan(&user) != nil {
			return Principal{}, denied
		}
	}
	p, err := s.lookup(ctx, q, user)
	p.Token = auth != ""
	return p, err
}

func (s *Service) issue(w http.ResponseWriter, r *http.Request, user, method string, verify func(*sql.Tx) error) error {
	token := random()
	ctx := r.Context()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := s.lookup(ctx, tx, user); err != nil {
			return denied
		}
		if err := verify(tx); err != nil {
			return err
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, "DELETE FROM files_sessions WHERE expires<=$1", now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO files_sessions VALUES($1,$2,$3)", digest(token), user, now+28800); err != nil {
			return err
		}
		return audit(ctx, tx, user, method)
	})
	if err == nil {
		http.SetCookie(w, &http.Cookie{Name: "files_session", Value: token, Path: "/", HttpOnly: true, Secure: s.secure || r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 28800})
	}
	return err
}

func decode(w http.ResponseWriter, r *http.Request, data any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	return d.Decode(data) == nil && d.Decode(new(any)) == io.EOF
}

type attempt struct {
	until time.Time
	count int
}

func (s *Service) limit(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	a := s.failures[user]
	if !now.Before(a.until) {
		if len(s.failures) >= 4096 {
			for k, v := range s.failures {
				if !now.Before(v.until) {
					delete(s.failures, k)
				}
			}
			if len(s.failures) >= 4096 {
				var oldestKey string
				var oldest time.Time
				for k, v := range s.failures {
					if oldestKey == "" || v.until.Before(oldest) {
						oldestKey = k
						oldest = v.until
					}
				}
				if oldestKey != "" {
					delete(s.failures, oldestKey)
				}
			}
		}
		a = attempt{until: now.Add(time.Minute)}
	}
	if a.count >= 10 {
		return false
	}
	a.count++
	s.failures[user] = a
	return true
}

func (s *Service) Login(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct{ User, Password, Code string }
	if !decode(w, r, &in) || !validName(in.User) || len(in.Password) > 72 || !s.limit(in.User) {
		fail(w, 401, denied)
		return "", false
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 429, denied)
		return "", false
	}
	ctx := r.Context()
	var hash string
	err := s.db.QueryRowContext(ctx, "SELECT password_hash FROM files_accounts WHERE username=$1", in.User).Scan(&hash)
	userExists := err == nil
	if err != nil {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password))
	} else if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) == nil {
		err = s.issue(w, r, in.User, "密码登录", func(tx *sql.Tx) error {
			var current string
			if tx.QueryRowContext(ctx, "SELECT password_hash FROM files_accounts WHERE username=$1", in.User).Scan(&current) != nil || hash != current {
				return denied
			}
			sec, err := loadSecurity(ctx, tx, in.User)
			if err != nil {
				return err
			}
			if err = sec.verify(in.User, in.Code); err != nil {
				return err
			}
			return sec.save(ctx, tx, in.User)
		})
		if err == nil {
			s.mu.Lock()
			delete(s.failures, in.User)
			s.mu.Unlock()
			return in.User, true
		}
		if errors.Is(err, missingKey) {
			fail(w, 503, err)
			return "", false
		}
	}
	if userExists && len(in.User) <= 128 && !strings.ContainsRune(in.User, 0) {
		s.db.ExecContext(ctx, "INSERT INTO files_activity VALUES($1,$2,$3,$4)", random(), in.User, "密码登录失败", time.Now().Unix())
	}
	fail(w, 401, denied)
	return "", false
}
