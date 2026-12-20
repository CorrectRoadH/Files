package plugins

import (
	"slices"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

var (
	uiTones      = []string{"", "neutral", "accent", "success", "warning", "danger"}
	uiToastTones = []string{"", "info", "success", "warning", "danger"}
	uiIcons      = []string{"", "file", "folder", "book", "archive", "clock", "tag", "key", "link", "check", "alert", "code", "server", "search", "info"}
	uiFormTypes  = []string{"text", "password", "textarea", "number", "checkbox", "select"}
)

func validateToast(t *sdk.Toast) error {
	if t == nil {
		return nil
	}
	if !validText(t.Title, 256) || !slices.Contains(uiToastTones, t.Tone) {
		return ErrInvalid
	}
	return nil
}

func validateTags(tags []sdk.Tag) error {
	if len(tags) > 6 {
		return ErrInvalid
	}
	for _, tag := range tags {
		if !validText(tag.Text, 64) || !slices.Contains(uiTones, tag.Tone) {
			return ErrInvalid
		}
	}
	return nil
}

func validateActionItem(a sdk.ActionItem) error {
	if !validText(a.Label, 128) || len(a.Value) > 4096 || len(a.Copy) > 65536 || len(a.Confirm) > 256 {
		return ErrInvalid
	}
	if a.Browse != "" && !Segment(a.Browse) {
		return ErrInvalid
	}
	if a.Value == "" && a.Copy == "" && a.Browse == "" {
		return ErrInvalid
	}
	return nil
}

func validateActions(list []sdk.ActionItem, maxCount int) error {
	if len(list) > maxCount {
		return ErrInvalid
	}
	for _, a := range list {
		if err := validateActionItem(a); err != nil {
			return err
		}
	}
	return nil
}

func validateDetail(d *sdk.DetailView) error {
	if d == nil {
		return ErrInvalid
	}
	if len(d.Title) > 256 || len(d.Subtitle) > 256 || len(d.Body) > 256<<10 || len(d.Metadata) > 48 {
		return ErrInvalid
	}
	for _, m := range d.Metadata {
		if !validText(m.Label, 128) || len(m.Value) > 4096 {
			return ErrInvalid
		}
		if err := validateTags(m.Tags); err != nil {
			return err
		}
		if m.Progress != nil && (*m.Progress < 0 || *m.Progress > 100) {
			return ErrInvalid
		}
	}
	if err := validateActions(d.Actions, 12); err != nil {
		return err
	}
	return validateToast(d.Toast)
}

func validateListItem(it sdk.ListItem) error {
	if len(it.ID) > 128 || !validText(it.Title, 256) || len(it.Subtitle) > 256 || !slices.Contains(uiIcons, it.Icon) {
		return ErrInvalid
	}
	if err := validateTags(it.Tags); err != nil {
		return err
	}
	if it.Detail != nil {
		if err := validateDetail(it.Detail); err != nil {
			return err
		}
	}
	if it.Action != nil {
		if err := validateActionItem(*it.Action); err != nil {
			return err
		}
	}
	return validateActions(it.Actions, 8)
}

func validateList(l *sdk.ListView) error {
	if l == nil {
		return ErrInvalid
	}
	if len(l.Title) > 256 || len(l.SearchPlaceholder) > 128 || len(l.Sections) > 64 {
		return ErrInvalid
	}
	if l.Empty != nil && (!validText(l.Empty.Title, 128) || len(l.Empty.Description) > 512) {
		return ErrInvalid
	}
	total := len(l.Items)
	if total > 2000 {
		return ErrInvalid
	}
	for _, it := range l.Items {
		if err := validateListItem(it); err != nil {
			return err
		}
	}
	for _, sec := range l.Sections {
		if len(sec.Title) > 128 || len(sec.Subtitle) > 256 {
			return ErrInvalid
		}
		total += len(sec.Items)
		if total > 2000 {
			return ErrInvalid
		}
		for _, it := range sec.Items {
			if err := validateListItem(it); err != nil {
				return err
			}
		}
	}
	if err := validateActions(l.Actions, 12); err != nil {
		return err
	}
	return validateToast(l.Toast)
}

func validateForm(f *sdk.FormView) error {
	if f == nil || len(f.Fields) == 0 || len(f.Fields) > 32 {
		return ErrInvalid
	}
	if len(f.Title) > 256 || len(f.Description) > 1024 || len(f.SubmitLabel) > 64 {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(f.Fields))
	for _, field := range f.Fields {
		if seen[field.ID] || !fieldPattern.MatchString(field.ID) || !validText(field.Label, 128) || !slices.Contains(uiFormTypes, field.Type) {
			return ErrInvalid
		}
		if len(field.DefaultValue) > 16384 || len(field.Placeholder) > 256 || len(field.Hint) > 512 || len(field.Options) > 128 {
			return ErrInvalid
		}
		if field.Type == "password" && field.DefaultValue != "" {
			return ErrInvalid
		}
		for _, opt := range field.Options {
			if !validText(opt.Label, 128) || len(opt.Value) > 512 {
				return ErrInvalid
			}
		}
		seen[field.ID] = true
	}
	if err := validateActions(f.Actions, 8); err != nil {
		return err
	}
	return validateToast(f.Toast)
}

func validateGrid(g *sdk.GridView) error {
	if g == nil || len(g.Items) > 500 {
		return ErrInvalid
	}
	if len(g.Title) > 256 || len(g.SearchPlaceholder) > 128 || (g.Columns != 0 && (g.Columns < 2 || g.Columns > 4)) {
		return ErrInvalid
	}
	for _, it := range g.Items {
		if !validText(it.Title, 128) || len(it.Value) > 128 || len(it.Subtitle) > 256 || !slices.Contains(uiIcons, it.Icon) {
			return ErrInvalid
		}
		if err := validateTags(it.Tags); err != nil {
			return err
		}
		if it.Progress != nil && (*it.Progress < 0 || *it.Progress > 100) {
			return ErrInvalid
		}
		if it.Action != nil {
			if err := validateActionItem(*it.Action); err != nil {
				return err
			}
		}
	}
	if err := validateActions(g.Actions, 12); err != nil {
		return err
	}
	return validateToast(g.Toast)
}

func validateView(v *sdk.View) error {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case "list":
		return validateList(v.List)
	case "detail":
		return validateDetail(v.Detail)
	case "form":
		return validateForm(v.Form)
	case "grid":
		return validateGrid(v.Grid)
	default:
		return ErrInvalid
	}
}
