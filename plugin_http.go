package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
)

func (s *server) fetchPluginHTTP(ctx context.Context, args []json.RawMessage) (any, error) {
	if len(args) == 0 || len(args) > 2 {
		return nil, plugins.ErrInvalid
	}
	var rawURL string
	if json.Unmarshal(args[0], &rawURL) != nil || len(rawURL) > 4096 {
		return nil, plugins.ErrInvalid
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return nil, plugins.ErrInvalid
	}
	loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, plugins.ErrInvalid
	}
	var opts struct {
		Method     string            `json:"method"`
		Headers    map[string]string `json:"headers"`
		Body       string            `json:"body"`
		TimeoutSec int               `json:"timeoutSec"`
	}
	if len(args) >= 2 && string(args[1]) != "null" {
		if json.Unmarshal(args[1], &opts) != nil || len(opts.Body) > 1<<20 || len(opts.Headers) > 32 {
			return nil, plugins.ErrInvalid
		}
	}
	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = "GET"
	}
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD":
	default:
		return nil, plugins.ErrInvalid
	}
	timeout := 15 * time.Second
	if opts.TimeoutSec > 0 {
		timeout = time.Duration(min(opts.TimeoutSec, 60)) * time.Second
	}
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var bodyReader io.Reader
	if opts.Body != "" {
		bodyReader = strings.NewReader(opts.Body)
	}
	req, err := http.NewRequestWithContext(subCtx, method, rawURL, bodyReader)
	if err != nil {
		return nil, plugins.ErrInvalid
	}
	for k, v := range opts.Headers {
		if strings.ContainsAny(k+v, "\r\n\x00") || len(k) == 0 || len(k) > 128 || len(v) > 8192 {
			return nil, plugins.ErrInvalid
		}
		req.Header.Set(k, v)
	}
	client := http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, plugins.ErrUnavailable
	}
	defer resp.Body.Close()
	const maxResp = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResp+1))
	if err != nil || len(data) > maxResp {
		return nil, plugins.ErrInvalid
	}
	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = vals[0]
		}
	}
	return map[string]any{
		"status":  resp.StatusCode,
		"ok":      resp.StatusCode >= 200 && resp.StatusCode < 300,
		"headers": headers,
		"text":    string(data),
	}, nil
}
