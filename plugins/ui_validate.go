package plugins

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

var (
	uiTones      = []string{"", "neutral", "accent", "success", "warning", "danger"}
	uiToastTones = []string{"", "info", "success", "warning", "danger"}
	uiIcons      = []string{"", "file", "folder", "book", "archive", "clock", "tag", "key", "link", "check", "alert", "code", "server", "search", "info", "image", "film", "layers", "palette", "book-open"}
	uiFormTypes  = []string{"text", "password", "textarea", "number", "checkbox", "select"}
	uiMediaKinds = []string{"", "image", "comic", "video", "audio"}
	uiMediaModes = []string{"", "single", "scroll"}

	mediaDataURLPrefixes = []string{
		"data:image/png;base64,",
		"data:image/jpeg;base64,",
		"data:image/webp;base64,",
		"data:image/gif;base64,",
	}
	thumbDataURLPrefixes = []string{
		"data:image/png;base64,",
		"data:image/jpeg;base64,",
		"data:image/webp;base64,",
	}
)

func isSafeImageDataURL(s string, prefixes []string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen || strings.ContainsAny(s, "\x00\r\n \t") {
		return false
	}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return len(s) > len(p)
		}
	}
	return false
}

func validMediaURL(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	if strings.HasPrefix(s, "/api/media/") {
		if len(s) > 2048 || strings.Contains(s, "..") {
			return false
		}
		return strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) < 0
	}
	return isSafeImageDataURL(s, mediaDataURLPrefixes, maxLen)
}

// ValidateThumbnailDataURL checks that s is a safe PNG, JPEG, or WebP base64
// data URL within the 3 MiB thumbnail cap.
func ValidateThumbnailDataURL(s string) bool {
	return isSafeImageDataURL(s, thumbDataURLPrefixes, 3<<20)
}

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
	if len(a.Navigate) > 0 && !LocalPath(a.Navigate) {
		return ErrInvalid
	}
	if a.Back {
		if a.Value != "" || a.Copy != "" || a.Browse != "" || a.Navigate != nil {
			return ErrInvalid
		}
		return nil
	}
	if a.Value == "" && a.Copy == "" && a.Browse == "" && a.Navigate == nil {
		return ErrInvalid
	}
	return nil
}

func validateSearchHits(hits []sdk.SearchHit) error {
	if len(hits) > 50 {
		return ErrInvalid
	}
	for _, h := range hits {
		if !validText(h.Title, 256) || len(h.Subtitle) > 256 || len(h.Snippet) > 512 || !slices.Contains(uiIcons, h.Icon) || len(h.Value) > 1024 {
			return ErrInvalid
		}
		if len(h.Path) > 0 && !LocalPath(h.Path) {
			return ErrInvalid
		}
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

func validateMetadata(list []sdk.MetaField) error {
	if len(list) > 48 {
		return ErrInvalid
	}
	for _, m := range list {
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
	return nil
}

func validateDetail(d *sdk.DetailView) error {
	if d == nil {
		return ErrInvalid
	}
	if len(d.Title) > 256 || len(d.Subtitle) > 256 || len(d.Body) > 256<<10 {
		return ErrInvalid
	}
	if err := validateMetadata(d.Metadata); err != nil {
		return err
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

func validateMedia(m *sdk.MediaView) error {
	if m == nil {
		return ErrInvalid
	}
	if !slices.Contains(uiMediaKinds, m.Kind) || !slices.Contains(uiMediaModes, m.Mode) {
		return ErrInvalid
	}
	if len(m.Title) > 256 || len(m.Subtitle) > 256 || len(m.Caption) > 1024 || m.Current < 0 || m.Total < 0 {
		return ErrInvalid
	}
	if m.Src != "" && !validMediaURL(m.Src, 10<<20) {
		return ErrInvalid
	}
	if p := m.ComicPreferences; p != nil && (m.Kind != "comic" ||
		!slices.Contains([]string{"scroll", "single", "spread"}, p.Mode) ||
		!slices.Contains([]string{"ltr", "rtl"}, p.Direction) ||
		!slices.Contains([]string{"page", "width", "height"}, p.Fit)) {
		return ErrInvalid
	}
	if len(m.Slides) > 64 {
		return ErrInvalid
	}
	for _, s := range m.Slides {
		if len(s.Title) > 256 || len(s.Subtitle) > 256 || s.Width < 0 || s.Height < 0 || !validMediaURL(s.DataURL, 10<<20) {
			return ErrInvalid
		}
	}
	if m.Src == "" && len(m.Slides) == 0 {
		return ErrInvalid
	}
	if err := validateMetadata(m.Metadata); err != nil {
		return err
	}
	if err := validateActions(m.Actions, 16); err != nil {
		return err
	}
	return validateToast(m.Toast)
}

func validateEbook(e *sdk.EbookView) error {
	if e == nil {
		return ErrInvalid
	}
	if p := e.Position; p != nil && (p.Chapter < 0 || p.Fraction < 0 || p.Fraction > 1 ||
		len(p.CFI) > 2048 || (p.CFI != "" && !strings.HasPrefix(p.CFI, "epubcfi("))) {
		return ErrInvalid
	}
	if p := e.Preferences; p != nil && (!slices.Contains([]string{"paginated", "scrolled"}, p.Flow) ||
		!slices.Contains([]string{"system", "light", "sepia", "dark"}, p.Theme) ||
		!slices.Contains([]string{"serif", "sans-serif", "monospace"}, p.Font) ||
		p.FontSize < 12 || p.FontSize > 36 || p.LineHeight < 1.2 || p.LineHeight > 2.4 ||
		p.LineWidth < 320 || p.LineWidth > 900) {
		return ErrInvalid
	}
	return nil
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
	case "media":
		return validateMedia(v.Media)
	case "ebook":
		return validateEbook(v.Ebook)
	case "pickPath":
		p := v.PickPath
		if p == nil || !validText(p.Title, 128) || len(p.Description) > 1024 ||
			!slices.Contains([]string{"directory", "file", "any"}, p.Mode) || !LocalPath(p.InitialPath) ||
			(p.SubmitLabel != "" && !validText(p.SubmitLabel, 128)) ||
			(p.CancelLabel != "" && !validText(p.CancelLabel, 128)) {
			return ErrInvalid
		}
		return nil
	case "custom":
		c := v.Custom
		if c == nil || len(c.HTML) == 0 || len(c.HTML) > 256<<10 || !utf8.ValidString(c.HTML) ||
			len(c.Title) > 128 || len(c.Subtitle) > 256 ||
			(c.Height != nil && (*c.Height < 160 || *c.Height > 1200)) {
			return ErrInvalid
		}
		return validateActions(c.Actions, 16)
	default:
		return ErrInvalid
	}
}
