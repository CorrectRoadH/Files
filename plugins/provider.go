package plugins

import (
	"context"
	"errors"
	"strings"
	"unicode"
)

const MaxRead = 32 << 20

var ErrInvalid = errors.New("invalid provider input")

type Entry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
}

type Profile struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Share  string `json:"share"`
	User   string `json:"user"`
	Domain string `json:"domain"`
}

type Input struct {
	ID          string   `json:"id"`
	Path        []string `json:"path"`
	Destination []string `json:"destination"`
	Size        int64    `json:"size"`
	Profile     Profile  `json:"profile"`
	Password    string   `json:"password"`
	Enabled     bool     `json:"enabled"`
}

type Capability struct {
	Profile      *Profile `json:"profile,omitempty"`
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Configurable bool     `json:"configurable"`
	Enabled      bool     `json:"enabled"`
	Importable   bool     `json:"importable"`
}

type Provider interface {
	Info() Capability
	List(context.Context, Input) ([]Entry, error)
	Read(context.Context, Input) ([]byte, error)
}

type Configurable interface {
	Configure(context.Context, Store, Profile) error
}

func Segment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && s != "." && s != ".." && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func ValidPath(parts []string) bool {
	if len(parts) > 64 {
		return false
	}
	for _, part := range parts {
		if !Segment(part) {
			return false
		}
	}
	return true
}

// Store is bound by the host. An adapter cannot select a different user or plugin.
type Store interface {
	Get(context.Context, string, any) (bool, error)
	Set(context.Context, string, any) error
	Delete(context.Context, string) error
}
