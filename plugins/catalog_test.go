package plugins

import "testing"

func TestVersions(t *testing.T) {
	if !newer("1.10.0", "1.9.9") || newer("1.0.0", "2.0.0") || newer("1.0.0", "1.0.0") {
		t.Fatal("invalid version comparison")
	}
	items, err := Catalog(t.Context(), false)
	if err != nil || len(items) < 1 || items[0].Installed == "" || items[0].Update {
		t.Fatal(items, err)
	}
	for _, raw := range []string{`{}`, `{"schema":1,"plugins":[{"id":"bad","name":"x","version":"invalid"}]}`, `{"schema":1,"plugins":[{"id":"a","name":"A","version":"1.0.0"},{"id":"a","name":"A","version":"1.0.0"}]}`} {
		if _, err := parse([]byte(raw)); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}
