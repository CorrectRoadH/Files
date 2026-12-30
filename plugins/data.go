package plugins

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
	"github.com/jackc/pgx/v5/stdlib"
)

// Data implements the stable JSON API. Neither the SQL connection nor query
// strings are part of the object passed to a module.
type Data struct {
	db       *sql.DB
	user, id string
	revision string
}

func (m *Manager) Data(user, id, revision string) Data { return Data{m.db, user, id, revision} }

var ErrSecret = errors.New("无法使用密钥，请检查 FILES_MASTER_KEY")
var ErrQuota = errors.New("插件存储空间不足")

func master() (cipher.AEAD, error) {
	raw := os.Getenv("FILES_MASTER_KEY")
	key, e := base64.StdEncoding.DecodeString(raw)
	if e != nil {
		key, e = base64.RawStdEncoding.DecodeString(raw)
	}
	if e != nil || len(key) != 32 {
		return nil, ErrSecret
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, ErrSecret
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func CanRemember() bool { _, e := master(); return e == nil }
func (d Data) encrypt(bucket, key, clear string) (string, error) {
	a, e := master()
	if e != nil {
		return "", e
	}
	aad, _ := json.Marshal([]string{"files/extensions/1", d.user, d.id, bucket, key})
	return base64.StdEncoding.EncodeToString(a.Seal(nil, nil, []byte(clear), aad)), nil
}
func (d Data) decrypt(bucket, key, text string) (string, error) {
	a, e := master()
	if e != nil {
		return "", e
	}
	b, e := base64.StdEncoding.DecodeString(text)
	if e != nil || len(b) < a.Overhead() {
		return "", ErrSecret
	}
	aad, _ := json.Marshal([]string{"files/extensions/1", d.user, d.id, bucket, key})
	clear, e := a.Open(nil, nil, b, aad)
	if e != nil {
		return "", ErrSecret
	}
	return string(clear), nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (d Data) read(ctx context.Context, q queryer, bucket, key string) (json.RawMessage, error) {
	var v string
	err := q.QueryRowContext(ctx, `SELECT value FROM files_documents WHERE username=$1 AND plugin=$2 AND bucket=$3 AND name=$4 AND (expires=0 OR expires>$5)`, d.user, d.id, bucket, key, time.Now().Unix()).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if bucket == "secrets" || bucket == "credentials" {
		v, err = d.decrypt(bucket, key, v)
		if err != nil {
			return nil, err
		}
	}
	if !json.Valid([]byte(v)) {
		return nil, ErrInvalid
	}
	return json.RawMessage(v), nil
}

// Serialize each app's writes with the installation row. A revoked revision
// cannot recreate its data after uninstall, even from an outstanding call.
func (d Data) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, e := d.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	res, e := tx.ExecContext(ctx, `UPDATE files_extensions SET enabled=enabled WHERE username=$1 AND id=$2 AND revision=$3 AND enabled=1`, d.user, d.id, d.revision)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStale
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM files_documents WHERE username=$1 AND plugin=$2 AND expires>0 AND expires<=$3", d.user, d.id, time.Now().Unix()); e != nil {
		return e
	}
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}
func (d Data) put(ctx context.Context, tx *sql.Tx, bucket, key string, v json.RawMessage, expires int64) error {
	if !Segment(key) || len(key) > 128 {
		return ErrInvalid
	}
	if v == nil {
		_, e := tx.ExecContext(ctx, `DELETE FROM files_documents WHERE username=$1 AND plugin=$2 AND bucket=$3 AND name=$4`, d.user, d.id, bucket, key)
		return e
	}
	if !json.Valid(v) || len(v) > 16384 {
		return ErrInvalid
	}
	text := string(v)
	if bucket == "secrets" || bucket == "credentials" {
		var err error
		text, err = d.encrypt(bucket, key, text)
		if err != nil {
			return err
		}
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO files_documents VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(username,plugin,bucket,name) DO UPDATE SET value=excluded.value,expires=excluded.expires`, d.user, d.id, bucket, key, text, expires)
	if e != nil {
		return e
	}
	var n int
	cap := 64
	if strings.HasPrefix(bucket, "collection/") {
		cap = 1024
		e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM files_documents WHERE username=$1 AND plugin=$2 AND bucket LIKE 'collection/%'", d.user, d.id).Scan(&n)
	} else {
		e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM files_documents WHERE username=$1 AND plugin=$2 AND bucket=$3", d.user, d.id, bucket).Scan(&n)
	}
	if e != nil {
		return e
	}
	if n > cap {
		return ErrQuota
	}
	return nil
}

type page struct {
	Prefix string `json:"prefix"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (d Data) list(ctx context.Context, bucket string, p page) ([]sdk.Document, error) {
	if p.Limit == 0 {
		p.Limit = 50
	}
	if p.Limit < 1 || p.Limit > 100 || p.Offset < 0 || p.Offset > 1024 || len(p.Prefix) > 128 {
		return nil, ErrInvalid
	}
	// Keep pages in identical UTF-8 byte order across host locales. substr()
	// applies a literal prefix, including % and _, without LIKE wildcards.
	order := "name"
	if _, pg := d.db.Driver().(*stdlib.Driver); pg {
		order = `name COLLATE "C"`
	}
	selectValue := "value"
	if bucket == "store" {
		selectValue = "'null'"
	} // keys() never needs the payload.
	if bucket != "store" && bucket != "locations" && !strings.HasPrefix(bucket, "collection/") {
		return nil, ErrDenied
	}
	rows, e := d.db.QueryContext(ctx, "SELECT name,"+selectValue+` FROM files_documents
		WHERE username=$1 AND plugin=$2 AND bucket=$3 AND (expires=0 OR expires>$4)
		AND substr(name,1,$5)=$6 ORDER BY `+order+" LIMIT $7 OFFSET $8",
		d.user, d.id, bucket, time.Now().Unix(), utf8.RuneCountInString(p.Prefix), p.Prefix, p.Limit, p.Offset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	docs := []sdk.Document{}
	for rows.Next() {
		var k, raw string
		if e = rows.Scan(&k, &raw); e != nil {
			return nil, e
		}
		if !json.Valid([]byte(raw)) {
			return nil, ErrInvalid
		}
		docs = append(docs, sdk.Document{Key: k, Value: json.RawMessage(raw)})
	}
	return docs, rows.Err()
}
func decodeArg(args []json.RawMessage, i int, dst any) bool {
	return i < len(args) && json.Unmarshal(args[i], dst) == nil
}
func (d Data) Call(ctx context.Context, method string, args []json.RawMessage) (any, error) {
	group, op, _ := strings.Cut(method, ".")
	bucket := group
	switch group {
	case "store", "cache", "secrets":
	case "collections":
		var coll string
		if !decodeArg(args, 0, &coll) || !idPattern.MatchString(coll) {
			return nil, ErrInvalid
		}
		bucket = "collection/" + coll
		args = args[1:]
	default:
		return nil, ErrDenied
	}
	if op == "keys" || op == "list" {
		var p page
		if len(args) > 1 || len(args) == 1 && !decodeArg(args, 0, &p) {
			return nil, ErrInvalid
		}
		docs, e := d.list(ctx, bucket, p)
		if op == "keys" {
			keys := []string{}
			for _, doc := range docs {
				keys = append(keys, doc.Key)
			}
			return keys, e
		}
		return docs, e
	}
	if op == "batch" && bucket == "store" {
		var changes []struct {
			Key    string          `json:"key"`
			Value  json.RawMessage `json:"value"`
			Delete bool            `json:"delete"`
		}
		if !decodeArg(args, 0, &changes) || len(changes) == 0 || len(changes) > 64 {
			return nil, ErrInvalid
		}
		return true, d.write(ctx, func(tx *sql.Tx) error {
			for _, c := range changes {
				if (c.Value == nil) != c.Delete {
					return ErrInvalid
				}
				if e := d.put(ctx, tx, bucket, c.Key, c.Value, 0); e != nil {
					return e
				}
			}
			return nil
		})
	}
	var key string
	if !decodeArg(args, 0, &key) || !Segment(key) || len(key) > 128 {
		return nil, diagnosticError{ErrInvalid, "存储键名必须是单个有效路径段，且不得超过 128 字节"}
	}
	if op == "get" {
		return d.read(ctx, d.db, bucket, key)
	}
	changed := true
	e := d.write(ctx, func(tx *sql.Tx) error {
		var value json.RawMessage
		expires := int64(0)
		switch op {
		case "delete":
		case "set":
			if len(args) < 2 {
				return ErrInvalid
			}
			value = args[1]
			if bucket == "cache" {
				var ttl int64
				if !decodeArg(args, 2, &ttl) || ttl < 1 || ttl > 86400 {
					return ErrInvalid
				}
				expires = time.Now().Unix() + ttl
			}
		case "compareAndSet":
			if bucket != "store" || len(args) != 3 {
				return ErrInvalid
			}
			previous, e := d.read(ctx, tx, bucket, key)
			if e != nil {
				return e
			}
			var a, b any
			if previous != nil && json.Unmarshal(previous, &a) != nil || !decodeArg(args, 1, &b) {
				return ErrInvalid
			}
			x, _ := json.Marshal(a)
			y, _ := json.Marshal(b)
			if string(x) != string(y) {
				changed = false
				return nil
			}
			value = args[2]
		default:
			return ErrInvalid
		}
		return d.put(ctx, tx, bucket, key, value, expires)
	})
	return changed, e
}
