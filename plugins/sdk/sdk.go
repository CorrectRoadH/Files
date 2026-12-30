// Package sdk is the host side of the Files JavaScript API.
// See files.d.ts for the author-facing contract.
package sdk

import "encoding/json"

const Protocol = 1
const MaxRead = 32 << 20

type Field struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Default  string   `json:"default,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []Choice `json:"options,omitempty"`

	explicitDefault bool
}

func (f *Field) UnmarshalJSON(data []byte) error {
	type field Field
	var input struct {
		field
		Default *string `json:"default"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	*f = Field(input.field)
	if input.Default != nil {
		f.Default = *input.Default
		f.explicitDefault = true
	}
	return nil
}

func (f Field) MarshalJSON() ([]byte, error) {
	type field Field
	if f.Default != "" || !f.explicitDefault {
		return json.Marshal(field(f))
	}
	// Preserve a declared empty default so the UI can distinguish it from omission.
	return json.Marshal(struct {
		field
		Default string `json:"default"`
	}{field(f), ""})
}

type Action struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Submenu    []string `json:"submenu,omitempty"`
	Hotkey     string   `json:"hotkey,omitempty"`
	Slots      []string `json:"slots"`
	Kind       string   `json:"kind"`
	Localities []string `json:"localities,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	Multiple   bool     `json:"multiple,omitempty"`
	Background bool     `json:"background,omitempty"`
	Threshold  int64    `json:"threshold,omitempty"`
}
type FieldLocale struct {
	Label string `json:"label,omitempty"`
	Hint  string `json:"hint,omitempty"`
}
type LocalePack struct {
	Name        string                 `json:"name,omitempty"`
	Description string                 `json:"description,omitempty"`
	Page        string                 `json:"page,omitempty"`
	Fields      map[string]FieldLocale `json:"fields,omitempty"`
	Actions     map[string]string      `json:"actions,omitempty"`
	Submenus    map[string][]string    `json:"submenus,omitempty"`
}
type FileTypeBadge struct {
	Extensions []string `json:"extensions"`
	Label      string   `json:"label"`
	Tone       string   `json:"tone"`
}
type Schedule struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	DefaultCron string `json:"defaultCron"`
}

type Manifest struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Version     string                `json:"version"`
	Description string                `json:"description"`
	Icon        string                `json:"icon,omitempty"`
	MountIcon   string                `json:"mountIcon,omitempty"`
	MountedIcon string                `json:"mountedIcon,omitempty"`
	Tags        []string              `json:"tags,omitempty"`
	I18n        map[string]LocalePack `json:"i18n,omitempty"`
	Permissions []string              `json:"permissions"`
	Provider    bool                  `json:"provider,omitempty"`
	LabelKey    string                `json:"labelKey,omitempty"`
	Fields      []Field               `json:"fields,omitempty"`
	Actions     []Action              `json:"actions,omitempty"`
	Events      []string              `json:"events,omitempty"`
	Preview     []string              `json:"preview,omitempty"`
	Thumbnails  []string              `json:"thumbnails,omitempty"`
	FileTypes   []FileTypeBadge       `json:"fileTypes,omitempty"`
	Page        string                `json:"page,omitempty"`
	Schedules   []Schedule            `json:"schedules,omitempty"`
	Search      bool                  `json:"search,omitempty"`
}
type Entry struct {
	Name      string   `json:"name"`
	Directory bool     `json:"directory"`
	Size      int64    `json:"size"`
	Modified  int64    `json:"modified,omitempty"`
	Version   string   `json:"version,omitempty"`
	Versions  int      `json:"versions,omitempty"`
	Rights    []string `json:"rights,omitempty"`
}
type Item struct {
	Entry
	Path []string `json:"path"`
	Ext  string   `json:"ext"`
}
type LocationContext struct {
	ID           string   `json:"id"`
	Provider     string   `json:"provider"`
	Label        string   `json:"label"`
	Locality     string   `json:"locality"`
	Speed        string   `json:"speed"`
	Medium       string   `json:"medium"`
	Capabilities []string `json:"capabilities"`
}
type Input struct {
	Name        string            `json:"name,omitempty"`
	ID          string            `json:"id,omitempty"`
	Path        []string          `json:"path,omitempty"`
	Destination []string          `json:"destination,omitempty"`
	Size        int64             `json:"size,omitempty"`
	PIM         int               `json:"pim,omitempty"`
	Cipher      string            `json:"cipher,omitempty"`
	Hash        string            `json:"hash,omitempty"`
	KeyfileData []string          `json:"keyfileData,omitempty"`
	Profile     map[string]string `json:"profile,omitempty"`
	Secrets     map[string]string `json:"secrets,omitempty"`
	Remember    bool              `json:"remember,omitempty"`
	Label       string            `json:"label,omitempty"`
	Revision    string            `json:"revision,omitempty"`
	Text        string            `json:"text,omitempty"`
	Overwrite   bool              `json:"overwrite,omitempty"`
}
type Request struct {
	PickedPaths [][]string        `json:"pickedPaths,omitempty"`
	ScheduleID  string            `json:"scheduleId,omitempty"`
	Hook        string            `json:"hook"`
	User        string            `json:"user"`
	Locale      string            `json:"locale"`
	Location    LocationContext   `json:"location"`
	Directory   []string          `json:"directory"`
	Items       []Item            `json:"items"`
	Action      string            `json:"action"`
	Input       string            `json:"input"`
	Browse      []string          `json:"browse"`
	Profile     map[string]string `json:"profile"`
	Event       json.RawMessage   `json:"event,omitempty"`
}
type Choice struct {
	Label string `json:"label"`
	Value string `json:"value"`
}
type Tag struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}
type SettingsStatus struct {
	Label  string `json:"label"`
	Tone   string `json:"tone,omitempty"`
	Detail string `json:"detail,omitempty"`
}
type Toast struct {
	Title string `json:"title"`
	Tone  string `json:"tone,omitempty"`
}
type ActionItem struct {
	Back     bool     `json:"back,omitempty"`
	Label    string   `json:"label"`
	Value    string   `json:"value,omitempty"`
	Copy     string   `json:"copy,omitempty"`
	Browse   string   `json:"browse,omitempty"`
	Navigate []string `json:"navigate"`
	Primary  bool     `json:"primary,omitempty"`
	Danger   bool     `json:"danger,omitempty"`
	Confirm  string   `json:"confirm,omitempty"`
}
type SearchHit struct {
	Title     string   `json:"title"`
	Subtitle  string   `json:"subtitle,omitempty"`
	Snippet   string   `json:"snippet,omitempty"`
	Icon      string   `json:"icon,omitempty"`
	Path      []string `json:"path,omitempty"`
	Directory bool     `json:"directory,omitempty"`
	Value     string   `json:"value,omitempty"`
}
type MetaField struct {
	Label    string   `json:"label"`
	Value    string   `json:"value,omitempty"`
	Copy     bool     `json:"copy,omitempty"`
	Tags     []Tag    `json:"tags,omitempty"`
	Progress *float64 `json:"progress,omitempty"`
}
type DetailView struct {
	Title    string       `json:"title,omitempty"`
	Subtitle string       `json:"subtitle,omitempty"`
	Body     string       `json:"body,omitempty"`
	Code     bool         `json:"code,omitempty"`
	Metadata []MetaField  `json:"metadata,omitempty"`
	Actions  []ActionItem `json:"actions,omitempty"`
	Toast    *Toast       `json:"toast,omitempty"`
}
type ListEmpty struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}
type ListItem struct {
	ID       string       `json:"id,omitempty"`
	Title    string       `json:"title"`
	Subtitle string       `json:"subtitle,omitempty"`
	Icon     string       `json:"icon,omitempty"`
	Tags     []Tag        `json:"tags,omitempty"`
	Detail   *DetailView  `json:"detail,omitempty"`
	Action   *ActionItem  `json:"action,omitempty"`
	Actions  []ActionItem `json:"actions,omitempty"`
}
type ListSection struct {
	Title    string     `json:"title,omitempty"`
	Subtitle string     `json:"subtitle,omitempty"`
	Items    []ListItem `json:"items"`
}
type ListView struct {
	Title             string        `json:"title,omitempty"`
	SearchPlaceholder string        `json:"searchPlaceholder,omitempty"`
	Empty             *ListEmpty    `json:"empty,omitempty"`
	Items             []ListItem    `json:"items,omitempty"`
	Sections          []ListSection `json:"sections,omitempty"`
	Actions           []ActionItem  `json:"actions,omitempty"`
	Toast             *Toast        `json:"toast,omitempty"`
}
type FormField struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Type         string   `json:"type"`
	DefaultValue string   `json:"defaultValue,omitempty"`
	Placeholder  string   `json:"placeholder,omitempty"`
	Hint         string   `json:"hint,omitempty"`
	Required     bool     `json:"required,omitempty"`
	Options      []Choice `json:"options,omitempty"`
}
type FormView struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Fields      []FormField  `json:"fields"`
	SubmitLabel string       `json:"submitLabel,omitempty"`
	Actions     []ActionItem `json:"actions,omitempty"`
	Toast       *Toast       `json:"toast,omitempty"`
}
type GridItem struct {
	Title    string      `json:"title"`
	Value    string      `json:"value,omitempty"`
	Subtitle string      `json:"subtitle,omitempty"`
	Icon     string      `json:"icon,omitempty"`
	Tags     []Tag       `json:"tags,omitempty"`
	Progress *float64    `json:"progress,omitempty"`
	Action   *ActionItem `json:"action,omitempty"`
}
type GridView struct {
	Title             string       `json:"title,omitempty"`
	Columns           int          `json:"columns,omitempty"`
	SearchPlaceholder string       `json:"searchPlaceholder,omitempty"`
	Items             []GridItem   `json:"items"`
	Actions           []ActionItem `json:"actions,omitempty"`
	Toast             *Toast       `json:"toast,omitempty"`
}
type MediaSlide struct {
	Title    string `json:"title,omitempty"`
	Subtitle string `json:"subtitle,omitempty"`
	DataURL  string `json:"dataUrl,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}
type ComicPreferences struct {
	Mode      string `json:"mode"`
	Direction string `json:"direction"`
	Fit       string `json:"fit"`
}
type MediaView struct {
	ComicPreferences *ComicPreferences `json:"comicPreferences,omitempty"`
	Title            string            `json:"title,omitempty"`
	Subtitle         string            `json:"subtitle,omitempty"`
	Kind             string            `json:"kind,omitempty"` // "image" | "comic" | "video" | "audio"
	Mode             string            `json:"mode,omitempty"` // "single" | "scroll"
	Current          int               `json:"current,omitempty"`
	Total            int               `json:"total,omitempty"`
	Src              string            `json:"src,omitempty"`
	Slides           []MediaSlide      `json:"slides,omitempty"`
	Caption          string            `json:"caption,omitempty"`
	Metadata         []MetaField       `json:"metadata,omitempty"`
	Actions          []ActionItem      `json:"actions,omitempty"`
	Toast            *Toast            `json:"toast,omitempty"`
}
type EbookPosition struct {
	Chapter  int     `json:"chapter"`
	CFI      string  `json:"cfi,omitempty"`
	Fraction float64 `json:"fraction"`
}
type EbookPreferences struct {
	Flow       string  `json:"flow"`
	Theme      string  `json:"theme"`
	Font       string  `json:"font"`
	FontSize   int     `json:"fontSize"`
	LineHeight float64 `json:"lineHeight"`
	LineWidth  int     `json:"lineWidth"`
}
type EbookView struct {
	Position    *EbookPosition    `json:"position,omitempty"`
	Preferences *EbookPreferences `json:"preferences,omitempty"`
}
type PickPathSpec struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Mode        string   `json:"mode"`
	Multiple    bool     `json:"multiple,omitempty"`
	InitialPath []string `json:"initialPath,omitempty"`
	SubmitLabel string   `json:"submitLabel,omitempty"`
	CancelLabel string   `json:"cancelLabel,omitempty"`
}

type CustomViewSpec struct {
	Title    string          `json:"title,omitempty"`
	Subtitle string          `json:"subtitle,omitempty"`
	HTML     string          `json:"html"`
	Data     json.RawMessage `json:"data,omitempty"`
	Height   *int            `json:"height,omitempty"`
	Actions  []ActionItem    `json:"actions,omitempty"`
}

type View struct {
	PickPath *PickPathSpec   `json:"pickPath,omitempty"`
	Custom   *CustomViewSpec `json:"custom,omitempty"`
	Kind     string          `json:"kind"`
	List     *ListView       `json:"list,omitempty"`
	Detail   *DetailView     `json:"detail,omitempty"`
	Form     *FormView       `json:"form,omitempty"`
	Grid     *GridView       `json:"grid,omitempty"`
	Media    *MediaView      `json:"media,omitempty"`
	Ebook    *EbookView      `json:"ebook,omitempty"`
}
type EnqueueSpec struct {
	Input string `json:"input"`
	Label string `json:"label,omitempty"`
}
type Result struct {
	Status       *SettingsStatus `json:"status,omitempty"`
	Text         string          `json:"text,omitempty"`
	Matched      bool            `json:"matched,omitempty"`
	Background   bool            `json:"background,omitempty"`
	PreventClose bool            `json:"preventClose,omitempty"`
	Refresh      bool            `json:"refresh,omitempty"`
	Navigate     []string        `json:"navigate,omitempty"`
	Hits         []SearchHit     `json:"hits,omitempty"`
	Password     bool            `json:"password,omitempty"`
	Prompt       string          `json:"prompt,omitempty"`
	Choices      []Choice        `json:"choices,omitempty"`
	Columns      []string        `json:"columns,omitempty"`
	Rows         [][]string      `json:"rows,omitempty"`
	Entries      []Entry         `json:"entries,omitempty"`
	Title        string          `json:"title,omitempty"`
	Copy         string          `json:"copy,omitempty"`
	View         *View           `json:"view,omitempty"`
	Toast        *Toast          `json:"toast,omitempty"`
	Thumbnail    string          `json:"thumbnail,omitempty"`
	Enqueue      *EnqueueSpec    `json:"enqueue,omitempty"`
}
type Document struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}
