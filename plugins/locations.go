package plugins

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TransportKind(p sdk.Manifest) string {
	for _, g := range p.Permissions {
		if kind, ok := strings.CutPrefix(g, "storage."); ok {
			return kind
		}
	}
	return ""
}

func (d Data) Locations(ctx context.Context) ([]Location, error) {
	docs, e := d.list(ctx, "locations", page{Limit: 64})
	if e != nil {
		return nil, e
	}
	list := []Location{}
	for _, doc := range docs {
		var l Location
		if json.Unmarshal(doc.Value, &l) != nil || l.ID != doc.Key {
			return nil, ErrInvalid
		}
		list = append(list, l)
	}
	slices.SortFunc(list, func(a, b Location) int { return strings.Compare(a.Label, b.Label) })
	return list, nil
}

func cleanProfile(p sdk.Manifest, fields, secrets Profile, requireSecret bool) (Profile, error) {
	profile := Profile{}
	for _, f := range p.Fields {
		s, ok := fields[f.Key]
		if !ok {
			s = f.Default
		}
		if f.Type == "password" {
			if s != "" {
				return nil, ErrInvalid
			}
			s = secrets[f.Key]
			if !requireSecret {
				continue
			}
		} else {
			s = strings.TrimSpace(s)
			if p.Provider && TransportKind(p) == "smb" && f.Key == "host" {
				s = strings.TrimPrefix(strings.TrimPrefix(s, "smb://"), "SMB://")
				s = strings.TrimRight(s, "/")
			}
			if p.Provider && TransportKind(p) == "vault" && f.Key == "path" {
				s = strings.Trim(s, "/")
			}
			profile[f.Key] = s
		}
		if s == "" && f.Required || len(s) > 1024 || strings.ContainsAny(s, "\x00\r\n") {
			return nil, ErrInvalid
		}
		if s == "" {
			continue
		}
		switch f.Type {
		case "url":
			if !endpoint(s) {
				return nil, ErrInvalid
			}
		case "number":
			if _, e := strconv.ParseInt(s, 10, 64); e != nil {
				return nil, ErrInvalid
			}
		case "checkbox":
			if s != "true" && s != "false" {
				return nil, ErrInvalid
			}
		case "select":
			if !slices.ContainsFunc(f.Options, func(o sdk.Choice) bool { return o.Value == s }) {
				return nil, ErrInvalid
			}
		}
	}
	for key := range fields {
		if _, ok := profile[key]; !ok {
			return nil, ErrInvalid
		}
	}
	for key := range secrets {
		if !slices.ContainsFunc(p.Fields, func(f sdk.Field) bool { return f.Key == key && f.Type == "password" }) {
			return nil, ErrInvalid
		}
	}
	if p.Provider && !validateTransport(TransportKind(p), profile) {
		return nil, ErrInvalid
	}
	return profile, nil
}

func (d Data) Resolve(ctx context.Context, p sdk.Manifest, in Input, connect bool) (Input, error) {
	if in.ID != "" {
		raw, e := d.read(ctx, d.db, "locations", in.ID)
		var stored Location
		if e != nil || json.Unmarshal(raw, &stored) != nil || stored.ID != in.ID {
			return in, ErrInvalid
		}
		if in.Profile == nil {
			in.Profile = stored.Profile
		}
		if (connect || in.Remember) && stored.SavedSecret && maps.Equal(stored.Profile, in.Profile) && len(in.Secrets) == 0 {
			data, e := d.read(ctx, d.db, "credentials", in.ID)
			if e != nil || json.Unmarshal(data, &in.Secrets) != nil {
				return in, ErrSecret
			}
		}
	}
	var e error
	in.Profile, e = cleanProfile(p, in.Profile, in.Secrets, connect || in.Remember)
	return in, e
}

func (d Data) Save(ctx context.Context, p sdk.Manifest, in Input) (Location, error) {
	if !p.Provider {
		in.ID = "settings"
	}
	if in.ID == "" {
		in.ID = rand.Text()
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = in.Profile[p.LabelKey]
	}
	if label == "" {
		label = p.Name
	}
	if !validText(label, 128) || !Segment(in.ID) {
		return Location{}, ErrInvalid
	}
	loc := Location{ID: in.ID, Label: label, Profile: in.Profile, SavedSecret: in.Remember && len(in.Secrets) > 0}
	raw, _ := json.Marshal(loc)
	var secret json.RawMessage
	if loc.SavedSecret {
		secret, _ = json.Marshal(in.Secrets)
	}
	return loc, d.write(ctx, func(tx *sql.Tx) error {
		if e := d.put(ctx, tx, "locations", in.ID, raw, 0); e != nil {
			return e
		}
		return d.put(ctx, tx, "credentials", in.ID, secret, 0)
	})
}
func (d Data) Forget(ctx context.Context, id string) error {
	return d.write(ctx, func(tx *sql.Tx) error {
		if e := d.put(ctx, tx, "locations", id, nil, 0); e != nil {
			return e
		}
		return d.put(ctx, tx, "credentials", id, nil, 0)
	})
}
