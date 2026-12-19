// Package plugins owns the public catalog and its embedded offline copy.
package plugins

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const source = "https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json"

//go:embed catalog.json
var embedded []byte

type Plugin struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
}
type Listing struct {
	Plugin
	Installed string `json:"installed"`
	Update    bool   `json:"update"`
}

var idPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,7})\.(0|[1-9][0-9]{0,7})\.(0|[1-9][0-9]{0,7})$`)
var invalid = errors.New("invalid catalog")

func parse(data []byte) ([]Plugin, error) {
	var doc struct {
		Schema  int      `json:"schema"`
		Plugins []Plugin `json:"plugins"`
	}
	if json.Unmarshal(data, &doc) != nil || doc.Schema != 1 || len(doc.Plugins) == 0 || len(doc.Plugins) > 128 {
		return nil, invalid
	}
	seen := map[string]bool{}
	for _, p := range doc.Plugins {
		if seen[p.ID] || !idPattern.MatchString(p.ID) || !versionPattern.MatchString(p.Version) || len(p.Name) == 0 || len(p.Name) > 128 || len(p.Description) > 1024 {
			return nil, invalid
		}
		seen[p.ID] = true
	}
	return doc.Plugins, nil
}
func newer(version, current string) bool {
	a, b := strings.Split(version, "."), strings.Split(current, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}
func Catalog(ctx context.Context, refresh bool) ([]Listing, error) {
	installed, err := parse(embedded)
	if err != nil {
		return nil, err
	}
	available := installed
	if refresh {
		req, err := http.NewRequestWithContext(ctx, "GET", source, nil)
		if err != nil {
			return nil, err
		}
		client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, invalid
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err != nil || len(data) > 65536 {
			return nil, invalid
		}
		available, err = parse(data)
		if err != nil {
			return nil, err
		}
	}
	results := []Listing{}
	for _, p := range available {
		entry := Listing{Plugin: p}
		for _, local := range installed {
			if local.ID == p.ID {
				entry.Installed = local.Version
				entry.Update = newer(p.Version, local.Version)
			}
		}
		results = append(results, entry)
	}
	return results, nil
}
