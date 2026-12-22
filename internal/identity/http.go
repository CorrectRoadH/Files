package identity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"time"

	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

var forbidden = errors.New("无权执行此操作")

type object map[string]any
type input struct {
	User, Password, Current, Code, Label, ID string
	Account                                  policy
	Group                                    group
	Credential                               json.RawMessage
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.Send(w, status, v)
}

func fail(w http.ResponseWriter, status int, err error) {
	msg := "操作失败，请检查输入后重试"
	switch err {
	case denied:
		msg = "验证失败，请检查账号、密码或验证码"
	case missingKey, invalid, needDomain, forbidden:
		msg = err.Error()
	}
	if status == 401 && err == nil {
		msg = "请登录"
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.Fail(w, status, msg)
}

func (s *Service) Register(m *http.ServeMux) {
	m.HandleFunc("POST /api/account/{op}", s.handle)
	m.HandleFunc("POST /api/admin/{op}", s.handle)
	m.HandleFunc("GET /api/account/oidc/callback", s.callback)
}

func (s *Service) handle(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	origin := r.Header.Get("Origin")
	if media != "application/json" || r.Header.Get("X-Requested-With") != "XMLHttpRequest" || origin != "" && origin != s.origin && origin != s.loopback || http.NewCrossOriginProtection().Check(r) != nil {
		fail(w, 403, denied)
		return
	}
	var in input
	if !decode(w, r, &in) {
		fail(w, 400, invalid)
		return
	}
	op := r.PathValue("op")
	ctx := r.Context()
	admin := r.Pattern == "POST /api/admin/{op}"
	var out any
	var err error
	switch {
	case !admin && op == "options":
		var empty bool
		empty, err = s.empty(ctx)
		out = object{"oidc": oidcEnabled(), "requiresSetup": empty && s.localSetup(r)}
	case !admin && op == "setup":
		if !s.localSetup(r) {
			err = forbidden
			break
		}
		token := random()
		err = s.firstAdmin(ctx, in.User, in.Password, token)
		if err == nil {
			http.SetCookie(w, &http.Cookie{Name: "files_session", Value: token, Path: "/", HttpOnly: true, Secure: s.secure || r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 28800})
			out = object{"user": in.User}
		}
	case !admin && op == "oidc":
		out, err = s.startOIDC(w, r)
	case !admin && op == "login-key":
		var f flow
		f, err = s.consume(r, "login")
		if err == nil {
			err = s.issue(w, r, f.user, "通行密钥登录", func(tx *sql.Tx) error { return s.finishKey(r, tx, f, in.Credential) })
		}
		out = object{}
	case !admin && op == "challenge":
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			fail(w, 500, e)
			return
		}
		defer tx.Rollback()
		if _, err = s.lookup(ctx, tx, in.User); err == nil {
			out, err = s.challenge(w, r, tx, in.User, "login")
		}
	default:
		if _, e := r.Cookie("files_session"); e != nil && r.Header.Get("Authorization") == "" {
			fail(w, 401, nil)
			return
		}
		if op == "list" {
			tx, e := s.db.BeginTx(ctx, nil)
			if e != nil {
				fail(w, 500, e)
				return
			}
			defer tx.Rollback()
			p, e := s.authenticate(r, tx)
			if e != nil {
				err = sql.ErrNoRows
			} else if p.Token || admin && !p.Admin {
				err = forbidden
			} else if admin {
				out, err = s.adminList(ctx, tx)
			} else {
				var sec security
				sec, err = loadSecurity(ctx, tx, p.Username)
				if err == nil {
					out, err = overview(ctx, tx, p.Username, sec)
				}
			}
			break
		}

		// Authenticate and run any cost-12 bcrypt compare/hash OUTSIDE s.write
		// so password/user mutations never hold the sole SQLite write tx across
		// 250-1000ms CPU work.
		pPre, e := s.authenticate(r, s.db)
		if e != nil {
			err = sql.ErrNoRows
			break
		}
		if pPre.Token || admin && !pPre.Admin {
			err = forbidden
			break
		}

		var verifiedHash, newHash string
		if !admin {
			switch op {
			case "password", "totp-start", "totp-disable", "register", "token":
				if !s.limit(pPre.Username) || s.db.QueryRowContext(ctx, "SELECT password_hash FROM files_accounts WHERE username=$1", pPre.Username).Scan(&verifiedHash) != nil || len(in.Current) > 72 || bcrypt.CompareHashAndPassword([]byte(verifiedHash), []byte(in.Current)) != nil {
					err = denied
				}
			}
			if err != nil {
				break
			}
			if op == "password" {
				newHash, err = passwordHash(in.Password)
				if err != nil {
					break
				}
			}
		} else {
			switch op {
			case "reset-password":
				var exists int
				if !validName(in.User) || s.db.QueryRowContext(ctx, "SELECT 1 FROM files_identity WHERE username=$1", in.User).Scan(&exists) != nil {
					err = invalid
					break
				}
				newHash, err = passwordHash(in.Password)
			case "create":
				a := in.Account
				var exists int
				if !validName(a.User) || len(a.Subject) > 255 || s.db.QueryRowContext(ctx, "SELECT 1 FROM files_identity WHERE username=$1", a.User).Scan(&exists) == nil {
					err = invalid
					break
				}
				a.Issuer = ""
				if a.Subject != "" {
					a.Issuer = os.Getenv("FILES_OIDC_ISSUER")
					if a.Issuer == "" || in.Account.Issuer != "" && in.Account.Issuer != a.Issuer {
						err = invalid
						break
					}
				}
				if _, err = s.principal(ctx, s.db, a); err != nil {
					break
				}
				newHash, err = passwordHash(in.Password)
			}
			if err != nil {
				break
			}
		}

		err = s.write(ctx, func(tx *sql.Tx) error {
			p, e := s.authenticate(r, tx)
			if e != nil {
				return sql.ErrNoRows
			}
			if p.Token || admin && !p.Admin {
				return forbidden
			}
			if p.Username != pPre.Username {
				return denied
			}
			if verifiedHash != "" {
				var currentHash string
				if tx.QueryRowContext(ctx, "SELECT password_hash FROM files_accounts WHERE username=$1", p.Username).Scan(&currentHash) != nil || currentHash != verifiedHash {
					return denied
				}
				s.mu.Lock()
				delete(s.failures, p.Username)
				s.mu.Unlock()
			}
			if admin {
				out, e = s.admin(ctx, tx, p.Username, op, in, newHash)
			} else {
				out, e = s.account(w, r, tx, p.Username, op, in, newHash)
			}
			return e
		})
	}
	if errors.Is(err, forbidden) {
		fail(w, 403, err)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 401, nil)
		return
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	send(w, 200, out)
}

type tokenInfo struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Expires int64  `json:"expires"`
}

func overview(ctx context.Context, tx *sql.Tx, user string, sec security) (any, error) {
	keys, err := list(ctx, tx, "SELECT id FROM files_passkeys WHERE username=$1", func(r *sql.Rows, v *string) error { return r.Scan(v) }, user)
	if err != nil {
		return nil, err
	}
	tokens, err := list(ctx, tx, "SELECT id,label,expires FROM files_api_tokens WHERE username=$1 ORDER BY expires DESC", func(r *sql.Rows, v *tokenInfo) error { return r.Scan(&v.ID, &v.Label, &v.Expires) }, user)
	_, keyErr := master()
	return object{"keys": keys, "tokens": tokens, "totp": sec.Secret != "", "configured": keyErr == nil, "remaining": len(sec.Recovery)}, err
}

func (s *Service) account(w http.ResponseWriter, r *http.Request, tx *sql.Tx, user, op string, in input, newHash string) (any, error) {
	ctx := r.Context()
	sec, err := loadSecurity(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	out := object{}
	switch op {
	case "list":
		return overview(ctx, tx, user, sec)
	case "password":
		if err = sec.verify(user, in.Code); err != nil {
			return nil, err
		}
		if err = sec.save(ctx, tx, user); err != nil {
			return nil, err
		}
		if newHash == "" {
			return nil, invalid
		}
		_, err = tx.ExecContext(ctx, "UPDATE files_accounts SET password_hash=$1 WHERE username=$2", newHash, user)
	case "totp-start":
		if _, err = master(); err != nil {
			return nil, err
		}
		if sec.Secret != "" {
			return nil, invalid
		}
		key, e := totp.Generate(totp.GenerateOpts{Issuer: "Files", AccountName: user})
		if e != nil {
			return nil, e
		}
		return object{"secret": key.Secret()}, s.begin(w, r, flow{user: user, kind: "totp", secret: key.Secret()})
	case "totp-confirm":
		f, e := s.consume(r, "totp")
		if e != nil || f.user != user || sec.Secret != "" {
			return nil, denied
		}
		m, e := master()
		if e != nil {
			return nil, e
		}
		sec.Secret = base64.StdEncoding.EncodeToString(m.Seal(nil, nil, []byte(f.secret), []byte("Files/TOTP/"+user)))
		if err = sec.verify(user, in.Code); err != nil {
			return nil, err
		}
		codes := make([]string, 8)
		for i := range codes {
			codes[i] = random()
			sec.Recovery = append(sec.Recovery, digest(codes[i]))
		}
		out["codes"] = codes
		err = sec.save(ctx, tx, user)
	case "totp-disable":
		if sec.Secret == "" || sec.verify(user, in.Code) != nil {
			return nil, denied
		}
		err = security{}.save(ctx, tx, user)
	case "register":
		return s.challenge(w, r, tx, user, "register")
	case "save-key":
		f, e := s.consume(r, "register")
		if e != nil || f.user != user {
			return nil, denied
		}
		err = s.finishKey(r, tx, f, in.Credential)
	case "remove-key":
		_, err = tx.ExecContext(ctx, "DELETE FROM files_passkeys WHERE username=$1 AND id=$2", user, in.ID)
	case "token":
		if !validName(in.Label) {
			return nil, invalid
		}
		token := "files_" + random()
		_, err = tx.ExecContext(ctx, "INSERT INTO files_api_tokens VALUES($1,$2,$3,$4,$5)", random(), user, digest(token), in.Label, time.Now().Add(90*24*time.Hour).Unix())
		out["token"] = token
	case "revoke":
		_, err = tx.ExecContext(ctx, "DELETE FROM files_api_tokens WHERE username=$1 AND id=$2", user, in.ID)
	case "logout-all":
	default:
		return nil, invalid
	}
	if err != nil {
		return nil, err
	}
	if op == "password" || op == "logout-all" || op == "totp-disable" || op == "totp-confirm" {
		if err = revoke(ctx, tx, user); err != nil {
			return nil, err
		}
	}
	return out, audit(ctx, tx, user, activity[op])
}

var activity = map[string]string{
	"password":     "修改密码",
	"totp-confirm": "开启双重验证",
	"totp-disable": "关闭双重验证",
	"save-key":     "添加通行密钥",
	"remove-key":   "移除通行密钥",
	"token":        "创建 API 令牌",
	"revoke":       "撤销 API 令牌",
	"logout-all":   "退出全部设备",
	"create":         "创建用户",
	"update":         "修改用户",
	"reset-password": "重置用户密码",
	"reset-totp":     "重置双重验证",
	"group":          "保存用户组",
	"remove-group":   "删除用户组",
}
