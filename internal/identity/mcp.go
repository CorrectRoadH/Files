package identity

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
)

var ErrInvalidMCPToken = errors.New("无效的 MCP 令牌名称或有效期")

type MCPToken struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Expires int64  `json:"expires"`
}

func (s *Service) AuthenticateMCP(r *http.Request) (Principal, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return Principal{}, denied
	}
	scheme, raw, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(raw, "files_mcp_") {
		return Principal{}, denied
	}
	var user string
	ctx := r.Context()
	if s.db.QueryRowContext(ctx, `SELECT username FROM files_mcp_tokens
		WHERE digest=$1 AND (expires=0 OR expires>$2)`, digest(raw), time.Now().Unix()).Scan(&user) != nil {
		return Principal{}, denied
	}
	p, err := s.Lookup(ctx, user)
	p.Token = true
	return p, err
}

func (s *Service) ListMCPTokens(ctx context.Context, user string) ([]MCPToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,label,expires FROM files_mcp_tokens WHERE username=$1 ORDER BY label,id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tokens := []MCPToken{}
	for rows.Next() {
		var token MCPToken
		if err := rows.Scan(&token.ID, &token.Label, &token.Expires); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (s *Service) CreateMCPToken(ctx context.Context, user, label string, days int) (MCPToken, string, error) {
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 120 || strings.IndexFunc(label, unicode.IsControl) >= 0 || days < 0 || days > 3650 {
		return MCPToken{}, "", ErrInvalidMCPToken
	}
	token := MCPToken{ID: random(), Label: label}
	if days > 0 {
		token.Expires = time.Now().AddDate(0, 0, days).Unix()
	}
	raw := "files_mcp_" + random()
	err := s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO files_mcp_tokens(id,username,digest,label,expires) VALUES($1,$2,$3,$4,$5)`,
			token.ID, user, digest(raw), token.Label, token.Expires)
		if err != nil {
			return err
		}
		return audit(ctx, tx, user, "创建 MCP 令牌")
	})
	if err != nil {
		return MCPToken{}, "", err
	}
	return token, raw, nil
}

func (s *Service) RevokeMCPToken(ctx context.Context, user, id string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM files_mcp_tokens WHERE username=$1 AND id=$2`, user, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		return audit(ctx, tx, user, "撤销 MCP 令牌")
	})
}

func (s *Service) RecordMCPActivity(ctx context.Context, user, action string) error {
	return recordActivity(ctx, s.db, user, action)
}
