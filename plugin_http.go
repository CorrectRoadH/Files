package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

type pluginHTTPMultipartField struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	ContentType string `json:"contentType"`
}

type pluginHTTPMultipart struct {
	FileField       string                     `json:"fileField"`
	FileName        string                     `json:"fileName"`
	FileContentType string                     `json:"fileContentType"`
	Fields          []pluginHTTPMultipartField `json:"fields"`
	AfterFields     []pluginHTTPMultipartField `json:"afterFields"`
}

func quoteMIMEParam(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func validMIMEHeaderToken(s string, maxLen int) bool {
	return len(s) > 0 && len(s) <= maxLen && !strings.ContainsAny(s, "\r\n\x00")
}

func writeMultipartField(mw *multipart.Writer, f pluginHTTPMultipartField) error {
	if f.ContentType == "" {
		return mw.WriteField(f.Name, f.Value)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"`, quoteMIMEParam(f.Name)))
	h.Set("Content-Type", f.ContentType)
	w, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, f.Value)
	return err
}

func (s *server) fetchPluginHTTP(ctx context.Context, a account, reqCtx sdk.Request, args []json.RawMessage) (any, error) {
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
		Method     string               `json:"method"`
		Headers    map[string]string    `json:"headers"`
		Body       string               `json:"body"`
		FileIndex  *int                 `json:"fileIndex"`
		FileOffset *int64               `json:"fileOffset"`
		FileLength *int64               `json:"fileLength"`
		Multipart  *pluginHTTPMultipart `json:"multipart"`
		TimeoutSec int                  `json:"timeoutSec"`
	}
	if len(args) >= 2 && string(args[1]) != "null" {
		if json.Unmarshal(args[1], &opts) != nil || len(opts.Body) > 2<<20 || len(opts.Headers) > 32 {
			return nil, plugins.ErrInvalid
		}
	}
	if opts.FileIndex != nil && opts.Body != "" {
		return nil, plugins.ErrInvalid
	}
	if opts.Multipart != nil && opts.FileIndex == nil {
		return nil, plugins.ErrInvalid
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
	maxTimeout := 60
	defaultTimeout := 15
	if opts.FileIndex != nil {
		maxTimeout = 300
		defaultTimeout = 120
	}
	timeout := time.Duration(defaultTimeout) * time.Second
	if opts.TimeoutSec > 0 {
		timeout = time.Duration(min(opts.TimeoutSec, maxTimeout)) * time.Second
	}
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		bodyReader         io.Reader
		contentLength      int64 = -1
		forcedContentType  string
		openFile           *os.File
		pipeDone           chan struct{}
	)
	if opts.FileIndex != nil {
		if !slices.Contains(reqCtx.Location.Capabilities, "localFD") {
			return nil, plugins.ErrDenied
		}
		idx := *opts.FileIndex
		if idx < 0 || idx >= len(reqCtx.Items) {
			return nil, plugins.ErrInvalid
		}
		item := reqCtx.Items[idx]
		if item.Directory {
			return nil, plugins.ErrInvalid
		}
		if !a.allow(item.Path, "download") {
			return nil, plugins.ErrDenied
		}
		f, info, err := a.local.open(item.Path)
		if err != nil {
			return nil, err
		}
		if info.Version != item.Version {
			f.Close()
			return nil, plugins.ErrStale
		}
		openFile = f
		defer openFile.Close()

		offset := int64(0)
		if opts.FileOffset != nil {
			offset = *opts.FileOffset
		}
		if offset < 0 || offset > info.Size {
			return nil, plugins.ErrInvalid
		}
		length := info.Size - offset
		if opts.FileLength != nil {
			length = *opts.FileLength
		}
		if length < 0 || offset+length > info.Size {
			return nil, plugins.ErrInvalid
		}
		section := io.NewSectionReader(openFile, offset, length)

		if opts.Multipart == nil {
			bodyReader = guardedReader{subCtx, section}
			contentLength = length
		} else {
			mp := opts.Multipart
			if !validMIMEHeaderToken(mp.FileField, 128) || len(mp.Fields)+len(mp.AfterFields) > 32 {
				return nil, plugins.ErrInvalid
			}
			for _, list := range [][]pluginHTTPMultipartField{mp.Fields, mp.AfterFields} {
				for _, field := range list {
					if !validMIMEHeaderToken(field.Name, 128) || len(field.Value) > 256<<10 {
						return nil, plugins.ErrInvalid
					}
					if field.ContentType != "" && !validMIMEHeaderToken(field.ContentType, 128) {
						return nil, plugins.ErrInvalid
					}
				}
			}
			fileName := item.Name
			if mp.FileName != "" {
				fileName = filepath.Base(strings.ReplaceAll(mp.FileName, `\`, "/"))
				if !validMIMEHeaderToken(fileName, 255) || fileName == "." || fileName == ".." {
					return nil, plugins.ErrInvalid
				}
			}
			fileCT := mp.FileContentType
			if fileCT == "" {
				if detected := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName))); detected != "" {
					fileCT = detected
				} else {
					fileCT = "application/octet-stream"
				}
			} else if !validMIMEHeaderToken(fileCT, 128) {
				return nil, plugins.ErrInvalid
			}

			pr, pw := io.Pipe()
			mw := multipart.NewWriter(pw)
			forcedContentType = mw.FormDataContentType()
			pipeDone = make(chan struct{})
			go func() {
				defer close(pipeDone)
				var werr error
				for _, field := range mp.Fields {
					if werr = writeMultipartField(mw, field); werr != nil {
						_ = pw.CloseWithError(werr)
						return
					}
				}
				h := make(textproto.MIMEHeader)
				h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, quoteMIMEParam(mp.FileField), quoteMIMEParam(fileName)))
				h.Set("Content-Type", fileCT)
				part, perr := mw.CreatePart(h)
				if perr != nil {
					_ = pw.CloseWithError(perr)
					return
				}
				if _, perr = io.Copy(part, guardedReader{subCtx, section}); perr != nil {
					_ = pw.CloseWithError(perr)
					return
				}
				for _, field := range mp.AfterFields {
					if werr = writeMultipartField(mw, field); werr != nil {
						_ = pw.CloseWithError(werr)
						return
					}
				}
				_ = pw.CloseWithError(mw.Close())
			}()
			bodyReader = pr
		}
	} else if opts.Body != "" {
		bodyReader = strings.NewReader(opts.Body)
	}

	req, err := http.NewRequestWithContext(subCtx, method, rawURL, bodyReader)
	if err != nil {
		if pipeDone != nil {
			cancel()
			<-pipeDone
		}
		return nil, plugins.ErrInvalid
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	for k, v := range opts.Headers {
		if strings.ContainsAny(k+v, "\r\n\x00") || len(k) == 0 || len(k) > 128 || len(v) > 8192 {
			if pipeDone != nil {
				cancel()
				<-pipeDone
			}
			return nil, plugins.ErrInvalid
		}
		if forcedContentType != "" && strings.EqualFold(k, "Content-Type") {
			continue
		}
		req.Header.Set(k, v)
	}
	if forcedContentType != "" {
		req.Header.Set("Content-Type", forcedContentType)
	}
	client := http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if pipeDone != nil {
		if err != nil {
			cancel()
		}
		<-pipeDone
	}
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
	setCookies := resp.Header.Values("Set-Cookie")
	if setCookies == nil {
		setCookies = []string{}
	}
	return map[string]any{
		"status":     resp.StatusCode,
		"ok":         resp.StatusCode >= 200 && resp.StatusCode < 300,
		"headers":    headers,
		"setCookies": setCookies,
		"text":       string(data),
	}, nil
}
