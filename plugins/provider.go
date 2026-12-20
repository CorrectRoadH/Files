package plugins

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const MaxRead = sdk.MaxRead

var ErrInvalid = errors.New("invalid provider input")

type Entry = sdk.Entry
type Input = sdk.Input
type Profile = map[string]string

type Location struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Profile     Profile `json:"profile"`
	SavedSecret bool    `json:"savedSecret"`
	Mounted     bool    `json:"mounted,omitempty"`
}
type Capability struct {
	Locations    []Location    `json:"locations,omitempty"`
	Profile      Profile       `json:"profile,omitempty"`
	ID           string        `json:"id"`
	Label        string        `json:"label"`
	Configurable bool          `json:"configurable"`
	Enabled      bool          `json:"enabled"`
	Importable   bool          `json:"importable"`
	Writable     bool          `json:"writable"`
	Mountable    bool          `json:"mountable,omitempty"`
	SavedSecret  bool          `json:"savedSecret"`
	Manifest     *sdk.Manifest `json:"manifest,omitempty"`
	Revision     string        `json:"revision,omitempty"`
}

type Provider interface {
	Info() Capability
	List(context.Context, Input) ([]Entry, error)
	Read(context.Context, Input) ([]byte, error)
}

func Segment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && utf8.ValidString(s) && s != "." && s != ".." && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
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
