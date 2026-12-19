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
}
type Action struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Slots      []string `json:"slots"`
	Kind       string   `json:"kind"`
	Extensions []string `json:"extensions,omitempty"`
	Multiple   bool     `json:"multiple,omitempty"`
	Background bool     `json:"background,omitempty"`
	Threshold  int64    `json:"threshold,omitempty"`
}
type Manifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Provider    bool     `json:"provider,omitempty"`
	LabelKey    string   `json:"labelKey,omitempty"`
	Fields      []Field  `json:"fields,omitempty"`
	Actions     []Action `json:"actions,omitempty"`
	Events      []string `json:"events,omitempty"`
	Preview     []string `json:"preview,omitempty"`
	Page        string   `json:"page,omitempty"`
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
}
type Input struct {
	Name        string            `json:"name,omitempty"`
	ID          string            `json:"id,omitempty"`
	Path        []string          `json:"path,omitempty"`
	Destination []string          `json:"destination,omitempty"`
	Size        int64             `json:"size,omitempty"`
	Profile     map[string]string `json:"profile,omitempty"`
	Secrets     map[string]string `json:"secrets,omitempty"`
	Remember    bool              `json:"remember,omitempty"`
	Label       string            `json:"label,omitempty"`
	Revision    string            `json:"revision,omitempty"`
}
type Request struct {
	Hook      string            `json:"hook"`
	User      string            `json:"user"`
	Locale    string            `json:"locale"`
	Directory []string          `json:"directory"`
	Items     []Item            `json:"items"`
	Action    string            `json:"action"`
	Input     string            `json:"input"`
	Browse    []string          `json:"browse"`
	Profile   map[string]string `json:"profile"`
	Event     json.RawMessage   `json:"event,omitempty"`
}
type Choice struct {
	Label string `json:"label"`
	Value string `json:"value"`
}
type Result struct {
	Text         string     `json:"text,omitempty"`
	Matched      bool       `json:"matched,omitempty"`
	Background   bool       `json:"background,omitempty"`
	PreventClose bool       `json:"preventClose,omitempty"`
	Password     bool       `json:"password,omitempty"`
	Prompt       string     `json:"prompt,omitempty"`
	Choices      []Choice   `json:"choices,omitempty"`
	Columns      []string   `json:"columns,omitempty"`
	Rows         [][]string `json:"rows,omitempty"`
	Entries      []Entry    `json:"entries,omitempty"`
	Title        string     `json:"title,omitempty"`
	Copy         string     `json:"copy,omitempty"`
}
type Document struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}
