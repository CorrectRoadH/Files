// Package sharing serves capability links independently of host sessions.
package sharing

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/internal/identity"
	"golang.org/x/crypto/bcrypt"
)

func Schema() string {
	return `
CREATE TABLE IF NOT EXISTS files_shares(
 id TEXT NOT NULL PRIMARY KEY, digest TEXT NOT NULL UNIQUE,
 owner_name TEXT NOT NULL, recipient TEXT NOT NULL,
 password_hash TEXT NOT NULL, expires BIGINT NOT NULL, details TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS files_shares_owner ON files_shares(owner_name);
CREATE INDEX IF NOT EXISTS files_shares_recipient ON files_shares(recipient);
`
}

func MigrationTables() map[string][]string {
	return map[string][]string{"files_shares": {"id", "digest", "owner_name", "recipient", "password_hash", "expires", "details"}}
}

type shareAttempt struct {
	until time.Time
	count int
}

type Service struct {
	db       *sql.DB
	auth     *identity.Service
	root     *os.Root
	origin   string
	slots    chan struct{}
	mu       sync.Mutex
	failures map[string]shareAttempt
}

func New(db *sql.DB, auth *identity.Service, root *os.Root) (*Service, error) {
	origin := strings.TrimSuffix(os.Getenv("FILES_PUBLIC_URL"), "/")
	if db == nil || auth == nil || root == nil || origin != "" && !validOrigin(origin) {
		return nil, errors.New("分享服务配置无效")
	}
	return &Service{db: db, auth: auth, root: root, origin: origin, slots: make(chan struct{}, 4), failures: make(map[string]shareAttempt)}, nil
}

func (s *Service) allowPasswordTry(shareID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	a := s.failures[shareID]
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
		a = shareAttempt{until: now.Add(time.Minute)}
	}
	if a.count >= 10 {
		return false
	}
	a.count++
	s.failures[shareID] = a
	return true
}

func (s *Service) clearPasswordTry(shareID string) {
	s.mu.Lock()
	delete(s.failures, shareID)
	s.mu.Unlock()
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") && origin == u.Scheme+"://"+u.Host
}
func (s *Service) Register(m *http.ServeMux) {
	m.HandleFunc("POST /api/shares/{action}", s.manage)
	m.HandleFunc("POST /api/shared/{action}", s.access)
}

type input struct {
	Token, ID, Recipient, Password, Name string
	Path                                 []string
	Expires                              int64
	Download, Upload                     bool
}
type details struct {
	Path, Root                  []string
	Identity                    string
	Directory, Download, Upload bool
}
type share struct {
	ID        string `json:"id"`
	Owner     string `json:"owner"`
	Recipient string `json:"recipient"`
	Expires   int64  `json:"expires"`
	Name      string `json:"name"`
	Protected bool   `json:"protected"`
	Directory bool   `json:"directory"`
	Download  bool   `json:"download"`
	Upload    bool   `json:"upload"`
	hash      string
	data      details
}

type scanner interface{ Scan(...any) error }

const columns = "id,owner_name,recipient,expires,password_hash,details"

func scan(row scanner) (share, error) {
	var h share
	var raw string
	if err := row.Scan(&h.ID, &h.Owner, &h.Recipient, &h.Expires, &h.hash, &raw); err != nil {
		return h, err
	}
	d := &h.data
	if json.Unmarshal([]byte(raw), d) != nil || len(d.Path) == 0 || !valid(d.Path) || d.Identity == "" {
		return h, errors.New("分享记录无效")
	}
	h.Name = d.Path[len(d.Path)-1]
	h.Directory, h.Download, h.Upload, h.Protected = d.Directory, d.Download, d.Upload, h.hash != ""
	return h, nil
}

func random() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func digest(token string) string { v := sha256.Sum256([]byte(token)); return hex.EncodeToString(v[:]) }

type object map[string]any

func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, status int, msg string) { respond(w, status, object{"error": msg}) }
func denied(w http.ResponseWriter)                       { fail(w, 403, "分享不可用或没有访问权限") }

func (s *Service) parse(w http.ResponseWriter, r *http.Request, binary bool) (input, string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var in input
	base := s.origin
	if base == "" {
		base = "http://" + r.Host
		if r.TLS != nil {
			base = "https://" + r.Host
		}
	}
	origin := r.Header.Get("Origin")
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !validOrigin(base) || origin != "" && origin != base || http.NewCrossOriginProtection().Check(r) != nil ||
		r.Header.Get("X-Requested-With") != "XMLHttpRequest" || r.URL.RawQuery != "" {
		denied(w)
		return in, "", false
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, 64<<10)
	if binary {
		encoded := r.Header.Get("X-Files-Share")
		if media != "application/octet-stream" || len(encoded) > 32<<10 {
			denied(w)
			return in, "", false
		}
		raw, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil {
			denied(w)
			return in, "", false
		}
		body = bytes.NewReader(raw)
	} else if media != "application/json" {
		denied(w)
		return in, "", false
	}
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !valid(in.Path) || len(in.Password) > 72 {
		fail(w, 400, "请检查请求内容，密码最多 72 字节")
		return in, "", false
	}
	return in, base, true
}

func (s *Service) manage(w http.ResponseWriter, r *http.Request) {
	in, base, ok := s.parse(w, r, false)
	if !ok {
		return
	}
	p, err := s.auth.Authenticate(r)
	if err != nil || p.Token {
		fail(w, 401, "请先登录")
		return
	}
	ctx := r.Context()
	switch r.PathValue("action") {
	case "list":
		rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM files_shares WHERE owner_name=$1 OR recipient=$1 ORDER BY id", p.Username)
		if err != nil {
			denied(w)
			return
		}
		defer rows.Close()
		sent, received := []share{}, []share{}
		for rows.Next() {
			h, err := scan(rows)
			if err != nil {
				denied(w)
				return
			}
			if h.Owner == p.Username {
				sent = append(sent, h)
			} else if active(h.Expires) {
				received = append(received, h)
			}
		}
		if rows.Err() != nil {
			denied(w)
			return
		}
		// Close rows before identity lookups on single-connection SQLite.
		rows.Close()
		visible := received[:0]
		for _, h := range received {
			owner, err := s.auth.Lookup(ctx, h.Owner)
			if err != nil || !slices.Equal(owner.Root, h.data.Root) {
				continue
			}
			f, _, _, err := s.resolve(owner, h.data, nil)
			if err != nil {
				continue
			}
			f.Close()
			visible = append(visible, h)
		}
		respond(w, 200, object{"sent": sent, "received": visible})
	case "revoke":
		res, err := s.db.ExecContext(ctx, "DELETE FROM files_shares WHERE id=$1 AND owner_name=$2", in.ID, p.Username)
		if err != nil {
			denied(w)
			return
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			denied(w)
			return
		}
		respond(w, 200, object{})
	case "create":
		if len(in.Path) == 0 || !active(in.Expires) || in.Recipient == p.Username {
			fail(w, 400, "请检查分享对象和有效期")
			return
		}
		if in.Recipient != "" {
			if _, err := s.auth.Lookup(ctx, in.Recipient); err != nil {
				fail(w, 400, "接收账号不可用")
				return
			}
		}
		d := details{Path: in.Path, Root: p.Root, Download: in.Download, Upload: in.Upload}
		f, id, dir, err := s.resolve(p, d, nil)
		if err != nil {
			denied(w)
			return
		}
		f.Close()
		d.Identity, d.Directory = id, dir
		var hash []byte
		if in.Password != "" {
			select {
			case s.slots <- struct{}{}:
				defer func() { <-s.slots }()
			default:
				fail(w, 429, "请稍后再试")
				return
			}
			hash, err = bcrypt.GenerateFromPassword([]byte(in.Password), 12)
			if err != nil {
				denied(w)
				return
			}
		}
		raw, _ := json.Marshal(d)
		key, token := random(), random()
		_, err = s.db.ExecContext(ctx, "INSERT INTO files_shares ("+columns+",digest) VALUES($1,$2,$3,$4,$5,$6,$7)", key, p.Username, in.Recipient, in.Expires, string(hash), string(raw), digest(token))
		if err != nil {
			denied(w)
			return
		}
		respond(w, 200, object{"id": key, "url": base + "/#/share/" + token})
	default:
		denied(w)
	}
}
func active(expires int64) bool { return expires == 0 || expires > time.Now().Unix() }

func (s *Service) authorize(r *http.Request, in input) (share, identity.Principal, bool) {
	ctx := r.Context()
	var row *sql.Row
	switch {
	case in.ID != "" && in.Token == "":
		row = s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM files_shares WHERE id=$1", in.ID)
	case in.Token != "" && in.ID == "":
		row = s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM files_shares WHERE digest=$1", digest(in.Token))
	default:
		return share{}, identity.Principal{}, false
	}
	h, err := scan(row)
	if err != nil || !active(h.Expires) || h.Recipient == "" && in.ID != "" {
		return h, identity.Principal{}, false
	}
	if h.Recipient != "" {
		viewer, err := s.auth.Authenticate(r)
		if err != nil || viewer.Token || viewer.Username != h.Recipient {
			return h, identity.Principal{}, false
		}
	}
	owner, err := s.auth.Lookup(ctx, h.Owner)
	return h, owner, err == nil && slices.Equal(owner.Root, h.data.Root)
}
