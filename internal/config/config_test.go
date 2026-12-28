package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

func known(names ...string) (all []Known) {
	for _, n := range names {
		all = append(all, Known{Library: Library{Name: n}})
	}
	return all
}

func TestMatch(t *testing.T) {
	all := known("Finance/Documents", "Finance/Reports", "Finance Asia/Documents", "Design/Docs", "서울 사무소/문서", "HR/HR")
	for text, want := range map[string]string{
		"finance/documents": "Finance/Documents",
		"Finance/Reports/":  "Finance/Reports",
		// A site by its whole name, and not the one that starts with it.
		"finance":       "Finance/Documents|Finance/Reports",
		"documents":     "Finance/Documents|Finance Asia/Documents",
		"finance a":     "Finance Asia/Documents",
		"asia doc":      "Finance Asia/Documents",
		"fin/rep":       "Finance/Reports",
		"서울":            "서울 사무소/문서",
		"hr":            "HR/HR",
		"nothing":       "",
		"":              "",
		"  ":            "",
		"/":             "",
		"\t\n":          "",
		"finance/other": "",
	} {
		var got []string
		for _, k := range Match(all, text) {
			got = append(got, k.Name)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestNamesAreFoldersAndUnique(t *testing.T) {
	var names []string
	for _, k := range Named("https://contoso.sharepoint.com", []sharepoint.Found{
		{Site: "Team", Title: "Documents", Web: "/sites/team1", Root: "/sites/team1/Shared Documents"},
		{Site: "team", Title: "Documents", Web: "/sites/team2", Root: "/sites/team2/Shared Documents"},
		{Site: "R/D \n", Title: "In / Out", Web: "/sites/rd", Root: "/sites/rd/io"},
		{Site: "..", Title: "Documents", Web: "/sites/dots", Root: "/sites/dots/d"},
		{Site: "Red\u009b31m", Title: "..", Web: "/sites/red", Root: "/sites/red/two"},
	}) {
		names = append(names, k.Name)
	}
	want := []string{"dots/Documents", "R-D/In - Out", "Red31m/two", "Team (team1)/Documents", "team (team2)/Documents"}
	if !slices.Equal(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}

func places(t *testing.T) place.Places {
	dir := t.TempDir()
	return place.Places{Home: dir, Config: filepath.Join(dir, "c", "config.json"), State: filepath.Join(dir, "s")}
}

func TestTwoCommandsAtOnceLoseNothing(t *testing.T) {
	p := places(t)
	var wait sync.WaitGroup
	for i := range 30 {
		wait.Go(func() {
			if _, err := Change(p, func(c *Config) error {
				c.On = append(c.On, Library{Name: strings.Repeat("x", i+1)})
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if c, err := Load(p); err != nil || len(c.On) != 30 {
		t.Errorf("%d are left, %v", len(c.On), err)
	}
}

func TestBrokenSettingsStay(t *testing.T) {
	p := places(t)
	if err := place.Write(p.Config, []byte(`{"on": [`)); err != nil {
		t.Fatal(err)
	}
	if _, err := Change(p, func(*Config) error { return nil }); err == nil {
		t.Error("settings that nobody could read were written over")
	}
	if data, _ := os.ReadFile(p.Config); string(data) != `{"on": [` {
		t.Errorf("now %q", data)
	}
}

func TestFoldersThatAreOpen(t *testing.T) {
	p := places(t)
	one, two := Library{Name: "Finance/Documents", Host: "https://contoso.sharepoint.com", Root: "/sites/finance/Shared Documents"}, Library{Name: "Design/Assets", Host: "https://contoso.sharepoint.com", Root: "/sites/design/Assets"}
	change := func(f func(*Config)) Config {
		t.Helper()
		if _, err := Change(p, func(c *Config) error { f(c); return nil }); err != nil {
			t.Fatal(err)
		}
		// What counts is what the next command reads.
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	open := func(c Config, l Library) string { return strings.Join(c.Open(l), "|") }
	// There is nothing to close at first.
	change(func(c *Config) { c.On = []Library{one}; c.Refuse(one, "Plans"); c.Refuse(one) })
	c := change(func(c *Config) { c.On = []Library{one, two}; c.Allow(one, "Plans/2027"); c.Allow(one, "Reports") })
	if open(c, one) != "Plans/2027|Reports" || open(c, two) != "" {
		t.Errorf("%q", c.Write)
	}
	// The one above takes the place of it, and one below changes nothing. A name that begins the same is another folder.
	c = change(func(c *Config) { c.Allow(one, "Plans"); c.Allow(one, "Plans/2028"); c.Allow(one, "Plans B") })
	if open(c, one) != "Plans|Plans B|Reports" {
		t.Errorf("%q", c.Write)
	}
	c = change(func(c *Config) { c.Refuse(one, "Plans", "Plans/2027"); c.Refuse(two, "Reports") })
	if open(c, one) != "Plans B|Reports" {
		t.Errorf("%q", c.Write)
	}
	if c = change(func(c *Config) { c.Allow(one, "") }); open(c, one) != "" || len(c.Open(one)) != 1 {
		t.Errorf("all of it: %q", c.Write)
	}
	if c = change(func(c *Config) { c.Refuse(one, "") }); len(c.Write) != 0 {
		t.Errorf("%q", c.Write)
	}
	// A library that is switched off comes back for reading only.
	change(func(c *Config) { c.Allow(one, "Plans"); c.Allow(two, "Icons") })
	change(func(c *Config) { c.On = []Library{two} })
	if c = change(func(c *Config) { c.On = []Library{one, two} }); open(c, one) != "" || open(c, two) != "Icons" {
		t.Errorf("%q", c.Write)
	}
}
