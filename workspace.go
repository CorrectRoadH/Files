package main

import (
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/CorrectRoadH/Files/plugins"
)

var iconNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

type preferences struct {
	View          string            `json:"view"`
	Sort          string            `json:"sort"`
	Descending    bool              `json:"descending"`
	NewTab        bool              `json:"newTab"`
	Hidden        bool              `json:"hidden"`
	Separate      bool              `json:"separate"`
	HideVersions  bool              `json:"hideVersions"`
	Favorites     [][]string        `json:"favorites"`
	LocationIcons map[string]string `json:"locationIcons,omitempty"`
}

func validLocationIcons(m map[string]string) bool {
	if len(m) > 64 {
		return false
	}
	for k, v := range m {
		if len(k) == 0 || len(k) > 256 || strings.IndexFunc(k, unicode.IsControl) >= 0 {
			return false
		}
		if !iconNamePattern.MatchString(v) {
			return false
		}
	}
	return true
}

func (s *server) workspace(w http.ResponseWriter, r *http.Request, a account) {
	if a.Token {
		deny(w)
		return
	}
	ctx := r.Context()
	store := scopedStore{s.db, a.Username, "@workspace"}
	p := preferences{View: "list", Sort: "name", Favorites: [][]string{}}
	var e error
	switch r.PathValue("action") {
	case "preferences":
		_, e = store.Get(ctx, "preferences", &p)
	case "save":
		if !decode(r, &p) || len(p.Favorites) > 40 || !slices.Contains([]string{"list", "grid", "columns"}, p.View) || !slices.Contains([]string{"name", "size", "modified"}, p.Sort) || !validLocationIcons(p.LocationIcons) {
			badInput(w)
			return
		}
		for _, path := range p.Favorites {
			if len(path) == 0 || !a.allow(path, "read") {
				deny(w)
				return
			}
		}
		e = store.Set(ctx, "preferences", p)
	case "folders":
		// Dragged directory trees are created one level at a time. Existing
		// directories are accepted only after reopening them without following links.
		var in struct {
			Path []string
			Base []string
		}
		if !decode(r, &in) || !localPath(in.Path) || !localPath(in.Base) || len(in.Path) == 0 {
			badInput(w)
			return
		}
		dir := slices.Clone(in.Base)
		for _, part := range in.Path {
			dir = append(dir, part)
			if !a.allow(dir, "write") || strings.HasPrefix(part, ".files-") {
				deny(w)
				return
			}
			e = a.local.Mkdir(dir)
			if e == nil {
				s.fileEvent(a, "created", dir, nil)
				continue
			}
			if !errors.Is(e, fs.ErrExist) {
				break
			}
			folder, err := a.local.directory(dir)
			e = err
			if e != nil {
				break
			}
			folder.Close()
		}
		result(w, true, e)
		return
	default:
		fail(w, 404, "接口不存在")
		return
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	p.Favorites = slices.DeleteFunc(p.Favorites, func(path []string) bool { return !a.allow(path, "read") || !plugins.ValidPath(path) })
	send(w, 200, p)
}
