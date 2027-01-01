package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// TestNamesOfInnerSites is about sites in other sites, whose names are often the same. None of them takes the name of one that is not in
// another, and no two have the same.
func TestNamesOfInnerSites(t *testing.T) {
	var names []string
	for _, k := range Named("https://contoso.sharepoint.com", []sharepoint.Found{
		{Site: "Plans", Title: "Documents", Web: "/sites/plans", Root: "/sites/plans/Shared Documents"},
		{Site: "Plans", Title: "Documents", Web: "/sites/hr/plans", Root: "/sites/hr/plans/Shared Documents"},
		{Site: "Plans", Title: "Documents", Web: "/sites/hr/old/plans", Root: "/sites/hr/old/plans/Shared Documents"},
		{Site: "Home", Title: "Documents", Web: "", Root: "/Shared Documents"},
		{Site: "Home", Title: "Documents", Web: "/home", Root: "/home/Shared Documents"},
		{Site: "Alone", Title: "Documents", Web: "/sites/hr/alone", Root: "/sites/hr/alone/Shared Documents"},
		{Site: "x-y", Title: "A", Web: "/sites/x/y", Root: "/sites/x/y/A"},
		{Site: "x-y", Title: "A", Web: "/sites/x/y", Root: "/sites/x/y/a/A"},
	}) {
		names = append(names, k.Name)
	}
	want := []string{"Alone/Documents", "Home/Documents (Shared Documents)", "Home/Documents (Shared Documents) (2)",
		"Plans (hr-old-plans)/Documents", "Plans (hr-plans)/Documents", "Plans/Documents", "x-y/A (A)", "x-y/A (A) (2)"}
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

// finance is a library for the tests about folders, and design another one.
var (
	finance = Library{Name: "Finance/Documents", Host: "https://contoso.sharepoint.com", Root: "/sites/finance/Shared Documents"}
	design  = Library{Name: "Design/Assets", Host: "https://contoso.sharepoint.com", Root: "/sites/design/Assets"}
)

// stands is what counts of the settings for one library: the folders for saving, and those for deleting too.
func stands(c Config, l Library) string {
	return strings.Join(c.Open(l), "|") + " / " + strings.Join(c.Deletes(l), "|")
}

func TestFoldersOpenForDeleting(t *testing.T) {
	saving := func(folders ...string) func(*Config) {
		return func(c *Config) {
			for _, f := range folders {
				c.Allow(finance, f)
			}
		}
	}
	deleting := func(folder string, before ...string) func(*Config) {
		return func(c *Config) { saving(before...)(c); c.AllowDeleting(finance, folder) }
	}
	for _, c := range []struct {
		what    string
		before  func(*Config)
		do      func(*Config) ([]string, error)
		want    string
		lowered string
		above   string
	}{
		{"saving only, inside a folder for deleting", deleting("A"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A/B") }, "A / A", "", "A"},
		{"the same deeper", deleting("A/B", "A"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A/B/C") }, "A / A/B", "", "A/B"},
		{"inside all of the library", deleting(""), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A") }, " / ", "", "all"},
		{"saving only, above a folder for deleting", deleting("A/B", "A"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A") }, "A / ", "A/B", ""},
		{"above one that was open by itself", deleting("A/B"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A") }, "A / ", "A/B", ""},
		{"saving only for that very folder", deleting("A"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A") }, "A / ", "A", ""},
		{"and for one of two", func(c *Config) { deleting("A")(c); deleting("B")(c) }, func(c *Config) ([]string, error) { return c.OnlySave(finance, "A") }, "A|B / B", "A", ""},
		{"a name that begins the same", deleting("A"), func(c *Config) ([]string, error) { return c.OnlySave(finance, "A B") }, "A|A B / A", "", ""},
		{"deleting in a part", saving("A"), func(c *Config) ([]string, error) { c.AllowDeleting(finance, "A/B"); return nil, nil }, "A / A/B", "", ""},
		{"deleting in all of it after that", deleting("A/B", "A"), func(c *Config) ([]string, error) { c.AllowDeleting(finance, "A"); return nil, nil }, "A / A", "", ""},
		{"deleting where it is on already", deleting("A"), func(c *Config) ([]string, error) { c.AllowDeleting(finance, "A/B"); return nil, nil }, "A / A", "", ""},
		{"nobody spoke of deleting", deleting("A/B"), func(c *Config) ([]string, error) { c.Allow(finance, "A"); return nil, nil }, "A / A/B", "", ""},
		{"closing the part alone", deleting("A/B", "A"), func(c *Config) ([]string, error) { c.Refuse(finance, "A/B"); return nil, nil }, "A / A/B", "", ""},
		{"closing the one above", deleting("A/B", "A"), func(c *Config) ([]string, error) { c.Refuse(finance, "A"); return nil, nil }, " / ", "", ""},
		{"closing everything", deleting("A/B", "A"), func(c *Config) ([]string, error) { c.CloseAll(); return nil, nil }, " / ", "", ""},
	} {
		now := Config{On: []Library{finance, design}, Link: "https://contoso.sharepoint.com/:f:/s/finance/x"}
		c.before(&now)
		now.AllowDeleting(design, "Icons")
		now.Link = "a link"
		was := now
		stood := stands(was, finance)
		lowered, err := c.do(&now)
		var above *AboveError
		switch {
		case c.above == "" && err != nil:
			t.Errorf("%s: %v", c.what, err)
		case c.above != "" && (!errors.As(err, &above) || above.Folder != strings.TrimPrefix(c.above, "all")):
			t.Errorf("%s: %v, want that it is in %s", c.what, err, c.above)
		case c.above != "" && now.Link == "":
			t.Errorf("%s: a refusal changed something", c.what)
		}
		if is := stands(now, finance); is != c.want || strings.Join(lowered, "|") != c.lowered {
			t.Errorf("%s: %q and lowered %q, want %q and %q", c.what, is, lowered, c.want, c.lowered)
		}
		if is := stands(now, design); is != "Icons / Icons" && c.what != "closing everything" {
			t.Errorf("%s: another library has %q", c.what, is)
		}
		// Whoever looked before still has what was there then.
		if stands(was, finance) != stood || stands(was, design) != "Icons / Icons" {
			t.Errorf("%s: a copy from before has %q and %q", c.what, stands(was, finance), stands(was, design))
		}
	}
}

func TestDeletingIsPartOfSaving(t *testing.T) {
	p := places(t)
	change := func(f func(*Config)) Config {
		t.Helper()
		if _, err := Change(p, func(c *Config) error { f(c); return nil }); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// Somebody has written it by hand.
	by := `{"on": [{"name": "Finance/Documents", "host": "https://contoso.sharepoint.com", "root": "/sites/finance/Shared Documents"}],
		"write": {"https://contoso.sharepoint.com/sites/finance/Shared Documents": ["Plans", "Reports/2026"]},
		"delete": {"https://contoso.sharepoint.com/sites/finance/Shared Documents": ["", "Plans B", "Plans/2026", "Reports", "Reports/2026"],
			"https://contoso.sharepoint.com/sites/design/Assets": ["Icons"]}}`
	if err := place.Write(p.Config, []byte(by)); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if want := "Plans|Reports/2026 / Plans/2026|Reports/2026"; err != nil || stands(c, finance) != want || len(c.Deletes(design)) != 0 {
		t.Errorf("by hand: %q, want %q; %v", stands(c, finance), want, err)
	}
	if c.Allow(finance, "Plans B"); stands(c, finance) != "Plans|Plans B|Reports/2026 / Plans/2026|Reports/2026" {
		t.Errorf("saving opened a folder for deleting: %q", stands(c, finance))
	}
	if c = change(func(*Config) {}); len(c.Delete) != 1 || strings.Join(c.Delete[finance.ID()], "|") != "Plans/2026|Reports/2026" {
		t.Errorf("after a change: %q", c.Delete)
	}

	c = change(func(c *Config) { c.Refuse(finance, "Plans") })
	if stands(c, finance) != "Reports/2026 / Reports/2026" {
		t.Errorf("one is closed: %q", stands(c, finance))
	}
	// It is not there for the day on which saving is on again.
	if c = change(func(c *Config) { c.Allow(finance, "Plans") }); stands(c, finance) != "Plans|Reports/2026 / Reports/2026" {
		t.Errorf("and open again: %q", stands(c, finance))
	}
	change(func(c *Config) { c.On = append(c.On, design); c.AllowDeleting(design, "Icons") })
	change(func(c *Config) { c.On = c.On[1:] })
	if c = change(func(c *Config) { c.On = append(c.On, finance) }); stands(c, finance) != " / " || stands(c, design) != "Icons / Icons" || len(c.Delete) != 1 {
		t.Errorf("a library was off: %q and %q", stands(c, finance), stands(c, design))
	}
	if c = change(func(c *Config) { c.CloseAll() }); c.Write != nil || c.Delete != nil {
		t.Errorf("all is closed: %q %q", c.Write, c.Delete)
	}
}

func TestTheBrakeHolds(t *testing.T) {
	p := places(t)
	at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	if _, err := Change(p, func(c *Config) error {
		c.On = []Library{finance, design}
		c.AllowDeleting(finance, "Plans")
		c.AllowDeleting(design, "Icons")
		c.Braked = at
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for what, do := range map[string]func(c *Config) error{
		"a restart":                   func(*Config) error { return nil },
		"saving in another folder":    func(c *Config) error { c.Allow(finance, "Reports"); return nil },
		"saving in that folder":       func(c *Config) error { _, err := c.OnlySave(design, "Icons"); return err },
		"saving in a part of another": func(c *Config) error { _, err := c.OnlySave(finance, "Plans/2027"); return err },
		"closing one":                 func(c *Config) error { c.Refuse(design, "Icons"); return nil },
		"closing all":                 func(c *Config) error { c.CloseAll(); return nil },
	} {
		// Each begins with the settings as they are on the disk, and none of them writes.
		c, err := Load(p)
		if err != nil || !c.Braked.Equal(at) {
			t.Fatalf("%v, %v", c.Braked, err)
		}
		if err := do(&c); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if n := len(c.Deletes(finance)) + len(c.Deletes(design)); n != 0 || c.Braked.IsZero() {
			t.Errorf("%s: %d folders are open for deleting again", what, n)
		}
	}
	// A person says where, and it is there only.
	c, err := Change(p, func(c *Config) error { c.AllowDeleting(finance, "Plans/2027"); return nil })
	if err != nil || !c.Braked.IsZero() || stands(c, finance) != "Plans / Plans/2027" || stands(c, design) != "Icons / " {
		t.Errorf("%q and %q, %v, %v", stands(c, finance), stands(c, design), c.Braked, err)
	}
}

// TestWhoTookDeletingAway tells a person who takes it away from a folder apart from all else that opens and closes folders.
func TestWhoTookDeletingAway(t *testing.T) {
	c := Config{On: []Library{finance, design}}
	c.AllowDeleting(finance, "Plans")
	step := func(what string, want bool) {
		t.Helper()
		if c.SaveOnly != want {
			t.Errorf("%s: %v", what, c.SaveOnly)
		}
	}
	c.Allow(finance, "Reports")
	if _, err := c.OnlySave(finance, "Icons"); err != nil {
		t.Fatal(err)
	}
	step("other folders for saving", false)
	if _, err := c.OnlySave(finance, "Plans/2027"); err == nil {
		t.Error("a folder in it is for saving only")
	}
	step("a refusal", false)
	if _, err := c.OnlySave(finance, "Plans"); err != nil {
		t.Fatal(err)
	}
	step("that very folder", true)
	c.CloseAll()
	c.Allow(finance, "Plans")
	step("a sign-out, and the folder of the drive again", true)
	c.SaveOnly, c.Braked = false, time.Now()
	c.AllowDeleting(design, "Icons")
	step("a person turns it on after the brake, and the drive was started without a folder", false)
	c.SaveOnly = true
	c.AllowDeleting(design, "Icons")
	step("a person turns it on, and nobody knows yet with which folder the drive was started", true)
	c.Own = &Place{Library: finance.ID(), Path: "Plans/2027"}
	c.AllowDeleting(design, "Icons")
	step("a person turns it on somewhere else", true)
	c.AllowDeleting(finance, "Plans/2026")
	step("a person turns it on beside it", true)
	c.AllowDeleting(finance, "Plans/2027")
	step("a person turns it on there", false)
	c.SaveOnly = true
	c.AllowDeleting(finance, "Plans")
	step("a person turns it on above it", false)
	c.Braked = time.Now()
	c.AllowDeleting(design, "Icons")
	step("a person turns it on somewhere else after the brake", true)
	c.Braked = time.Now()
	c.AllowDeleting(finance, "Plans")
	step("a person turns it on above it after the brake", false)
	c.Refuse(finance, "Plans")
	c.Allow(finance, "Plans")
	c.AllowDeleting(design, "Icons")
	c.Close(finance, "Plans")
	step("a person closes a folder for saving only", false)
	c.Refuse(design, "Icons")
	c.AllowDeleting(design, "Icons")
	step("the library is chosen anew", false)
	c.Close(design, "Icons")
	step("a person closes that one", true)
}

func TestSettingsOfOlderVersions(t *testing.T) {
	p := places(t)
	// The settings as version 0.7.0 knows them.
	type before struct {
		Folder   string              `json:"folder"`
		Copies   int64               `json:"copies"`
		Accounts []Account           `json:"accounts"`
		On       []Library           `json:"on"`
		Write    map[string][]string `json:"write,omitempty"`
		ByHand   bool                `json:"by_hand,omitempty"`
		Own      *Place              `json:"own,omitempty"`
		Link     string              `json:"link,omitempty"`
		Renew    string              `json:"renew,omitempty"`
	}
	write := func(v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err == nil {
			err = place.Write(p.Config, data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write(before{On: []Library{finance}, Write: map[string][]string{finance.ID(): {"Plans"}}})
	c, err := Load(p)
	if err != nil || stands(c, finance) != "Plans / " {
		t.Errorf("from 0.7.0: %q, %v", stands(c, finance), err)
	}
	// Back to 0.7.0, which writes its own, and here again.
	if _, err := Change(p, func(c *Config) error { c.AllowDeleting(finance, "Plans"); return nil }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p.Config)
	var old before
	if err != nil || !strings.Contains(string(data), `"delete"`) || json.Unmarshal(data, &old) != nil {
		t.Fatalf("%s, %v", data, err)
	}
	write(old)
	if c, err = Load(p); err != nil || stands(c, finance) != "Plans / " {
		t.Errorf("after 0.7.0 had it: %q, %v", stands(c, finance), err)
	}
}

// TestNobodyHasAllowedDeleting has the name of a folder in which programs can delete go to one that is open only for saving, and the other way round. Under a name
// that nobody has given, deleting never begins because of that, and it ends.
func TestNobodyHasAllowedDeleting(t *testing.T) {
	begin := func() (c Config) {
		c.On = []Library{finance}
		c.AllowDeleting(finance, "Plans")
		c.Allow(finance, "Work")
		return c
	}
	for what, change := range map[string]func(*Config){
		// Work is called Next for a while, and then Plans is.
		"it gets the name of one for saving": func(c *Config) { c.Follow(finance, "Work", "Next"); c.Hand(finance, "Next", []string{"Plans"}) },
		// Plans is called Next for a while, and then Work is.
		"the one for saving gets its name":           func(c *Config) { c.Follow(finance, "Plans", "Next"); c.Hand(finance, "Next", []string{"Work"}) },
		"the one for saving is found under its name": func(c *Config) { c.Follow(finance, "Plans", "Next"); c.Meet(finance, "Work", "Next") },
		"the same, and it had another name in between": func(c *Config) {
			c.Follow(finance, "Plans", "Next")
			c.Follow(finance, "Work", "Other")
			c.Meet(finance, "Other", "Next")
		},
	} {
		c := begin()
		change(&c)
		if got := c.Deletes(finance); !slices.Equal(got, []string{"Plans"}) {
			t.Errorf("%s: deleting is on in %q", what, got)
		}
		if !slices.Contains(c.Open(finance), "Next") {
			t.Errorf("%s: open are %q", what, c.Open(finance))
		}
	}
	// A person has allowed it in the new place of the same folder. That stays, however often somebody finds it there.
	c := begin()
	c.AllowDeleting(finance, "Archive/Work")
	for range 2 {
		c.Meet(finance, "Work", "Archive/Work")
	}
	if got := c.Deletes(finance); !slices.Equal(got, []string{"Archive/Work", "Plans"}) {
		t.Errorf("deleting is on in %q", got)
	}
}

// TestTheOneBefore opens the new place of a folder whose name another one has by now. Both are open then, and each is closed by itself. What programs can do
// under a name that a person gave goes along. Under one that nobody gave that is about the folder that has it now.
func TestTheOneBefore(t *testing.T) {
	for _, given := range []bool{true, false} {
		var c Config
		c.On = []Library{finance}
		c.AllowDeleting(finance, "Plans")
		if !given {
			// The two trade their names, and the first one that had this one was for saving only.
			c.Allow(finance, "Work")
			c.Follow(finance, "Work", "Next")
			c.Trade(finance, "Next", "Plans")
		}
		name := map[bool]string{true: "Plans", false: "Next"}[given]
		if !slices.Contains(c.Deletes(finance), name) {
			t.Fatalf("%s is not open for deleting: %q", name, c.Deletes(finance))
		}
		if !c.Beside(finance, name, "Archive/"+name) {
			t.Error("nothing was open there")
		}
		if !slices.Contains(c.Open(finance), "Archive/"+name) || slices.Contains(c.Deletes(finance), "Archive/"+name) != given {
			t.Errorf("given %v: open are %q, and for deleting %q", given, c.Open(finance), c.Deletes(finance))
		}
		c.Close(finance, "Archive/"+name)
		if !slices.Contains(c.Open(finance), name) {
			t.Errorf("given %v: %s was closed with the other one: %q", given, name, c.Open(finance))
		}
	}
}

// TestAFolderUnderItsNextName has somebody else give a folder another name that a person has opened.
func TestAFolderUnderItsNextName(t *testing.T) {
	p := places(t)
	var c Config
	change := func(f func(*Config)) {
		t.Helper()
		if _, err := Change(p, func(c *Config) error { f(c); return nil }); err != nil {
			t.Fatal(err)
		}
		var err error
		if c, err = Load(p); err != nil {
			t.Fatal(err)
		}
	}
	// seen is what a person sees of it, with the names that are hidden in brackets.
	is := func(what, want string) {
		t.Helper()
		var all []string
		for _, f := range c.Open(finance) {
			if slices.Contains(c.Deletes(finance), f) {
				f += " delete"
			}
			if c.Hidden(finance, strings.TrimSuffix(f, " delete")) {
				f = "(" + f + ")"
			}
			all = append(all, f)
		}
		if got := strings.Join(all, ", "); got != want {
			t.Errorf("%s: %s\nwant %s", what, got, want)
		}
	}
	change(func(c *Config) {
		c.On = []Library{finance}
		c.AllowDeleting(finance, "Plans/Work")
		c.Allow(finance, "Reports")
		c.Link = "https://contoso.sharepoint.com/:f:/s/finance/abc"
	})
	change(func(c *Config) {
		if c.Follow(finance, "Work", "Works") || c.Follow(finance, "", "Works") || c.Follow(design, "Plans/Work", "Works") {
			t.Error("that is not open")
		}
	})
	change(func(c *Config) { c.Follow(finance, "Plans/Work", "Plans/2027") })
	is("another name", "Plans/2027 delete, (Plans/Work delete), Reports")
	if c.Link == "" || c.ByHand {
		t.Error("it looks as if a person had done that")
	}
	change(func(c *Config) { c.Outgrow(finance, "Plans/Work"); c.Outgrow(finance, "Reports") })
	is("neither of them", "Plans/2027 delete, (Plans/Work delete), Reports")
	// The one above.
	change(func(c *Config) { c.Follow(finance, "Plans", "All plans") })
	is("the one above", "All plans/2027 delete, (Plans/2027 delete), (Plans/Work delete), Reports")
	change(func(c *Config) { c.Outgrow(finance, "Plans/2027") })
	is("one is past", "All plans/2027 delete, (Plans/Work delete), Reports")
	// Whoever takes deleting away takes it away for both.
	change(func(c *Config) { _, _ = c.OnlySave(finance, "All plans/2027") })
	is("only saving", "All plans/2027, (Plans/Work), Reports")
	// Back to the first name.
	change(func(c *Config) {
		c.Follow(finance, "All plans/2027", "Plans/Work")
		c.Outgrow(finance, "All plans/2027")
	})
	is("back", "Plans/Work, Reports")
	if len(c.Called)+len(c.Past) > 0 {
		t.Errorf("%q %q", c.Called, c.Past)
	}
	for _, by := range []string{"Plans/Work", "Plans/2028", "Plans/2029"} {
		change(func(c *Config) {
			c.Allow(finance, "Plans/Work")
			c.Follow(finance, "Plans/Work", "Plans/2028")
			c.Follow(finance, "Plans/2028", "Plans/2029")
		})
		is("twice", "(Plans/2028), Plans/2029, (Plans/Work), Reports")
		change(func(c *Config) { c.Close(finance, by) })
		is("closed by "+by, "Reports")
		if len(c.Called)+len(c.Past) > 0 {
			t.Errorf("%q %q", c.Called, c.Past)
		}
	}
	// It goes into one that is open already.
	change(func(c *Config) { c.Allow(finance, "Work"); c.Follow(finance, "Work", "Reports/Work") })
	is("inside", "Reports, Work")
	change(func(c *Config) { c.Follow(finance, "Work", "Works"); c.CloseAll() })
	if len(c.Called)+len(c.Past)+len(c.Write) > 0 {
		t.Errorf("%q %q %q", c.Write, c.Called, c.Past)
	}

	// Another folder gets the name that a person gave. Each of the two is closed by itself then.
	begin := func() {
		change(func(c *Config) {
			c.CloseAll()
			c.AllowDeleting(finance, "Plans")
			c.Follow(finance, "Plans", "Plans 2026")
			c.Part(finance, "Plans")
		})
		is("two folders", "Plans delete, Plans 2026 delete")
	}
	begin()
	change(func(c *Config) { c.Close(finance, "Plans 2026") })
	is("the renamed one is closed", "Plans delete")
	begin()
	change(func(c *Config) { c.Close(finance, "Plans") })
	is("the new one is closed", "Plans 2026 delete")
	begin()
	change(func(c *Config) { _, _ = c.OnlySave(finance, "Plans") })
	is("only saving in the new one", "Plans, Plans 2026 delete")
	begin()
	// Both get another name, and each stays what it is.
	change(func(c *Config) { c.Follow(finance, "Plans 2026", "Old"); c.Follow(finance, "Plans", "New") })
	is("both renamed", "New delete, Old delete, (Plans delete), (Plans 2026 delete)")
	if got := c.Given(finance, "Old") + " " + c.Given(finance, "New") + " " + c.Given(finance, "Reports"); got != "Plans Plans Reports" {
		t.Errorf("they were opened as %s", got)
	}
	change(func(c *Config) { c.Outgrow(finance, "Plans 2026"); c.Outgrow(finance, "Plans") })
	is("one was never named so", "New delete, Old delete, (Plans delete)")
	change(func(c *Config) { c.Close(finance, "Old") })
	is("the old one is closed", "New delete, (Plans delete)")
	change(func(c *Config) { c.Close(finance, "New") })
	is("the new one too", "")

	// A person opens it where it is now, and says less than before.
	change(func(c *Config) { c.AllowDeleting(finance, "Plans"); _, _ = c.OnlySave(finance, "Reports/Plans") })
	change(func(c *Config) {
		if !c.Meet(finance, "Plans", "Reports/Plans") || c.Meet(finance, "Plans", "Reports/Plans") || c.Meet(finance, "Work", "Reports/Plans") {
			t.Error("that is news once")
		}
	})
	is("opened there", "(Plans delete), Reports/Plans")
	change(func(c *Config) { c.Close(finance, "Reports/Plans") })
	is("closed there", "")

	// It goes on from the name that a person gave, although that is past already.
	change(func(c *Config) {
		c.Allow(finance, "Plans")
		c.Follow(finance, "Plans", "A")
		c.Follow(finance, "Plans", "B")
	})
	change(func(c *Config) { c.Close(finance, "B") })
	is("all of its names", "")

	// Two that are open get the names of each other. With names that a person gave, each is from then on what it is called.
	change(func(c *Config) {
		c.Allow(finance, "Plans")
		c.AllowDeleting(finance, "Work")
		c.Trade(finance, "Plans", "Work")
	})
	is("exchanged", "Plans, Work delete")
	change(func(c *Config) { c.Close(finance, "Plans") })
	is("one of them is closed", "Work delete")
	change(func(c *Config) { c.Close(finance, "Work") })
	// With other names, each takes the one along that it was opened with.
	change(func(c *Config) {
		c.Allow(finance, "Plans")
		c.Allow(finance, "Work")
		c.Follow(finance, "Plans", "A")
		c.Follow(finance, "Work", "B")
		c.Trade(finance, "A", "B")
	})
	is("exchanged under other names", "A, B, (Plans), (Work)")
	change(func(c *Config) { c.Close(finance, "B") })
	is("closed with the name that it was opened with", "A, (Work)")
	change(func(c *Config) { c.Close(finance, "A") })
	is("the other one too", "")
	// What programs can do goes with the folder, unless a person has given the name that it gets.
	for _, one := range []struct{ first, second, want string }{
		{"Plans", "Work", "A, B delete, (Plans delete), (Work)"},
		{"Work", "Plans", "A delete, B, (Plans), (Work delete)"},
	} {
		change(func(c *Config) {
			c.CloseAll()
			c.AllowDeleting(finance, one.first)
			c.Allow(finance, one.second)
			c.Follow(finance, "Plans", "A")
			c.Follow(finance, "Work", "B")
			c.Trade(finance, "A", "B")
		})
		is("exchanged, with deleting in "+one.first, one.want)
	}
	change(func(c *Config) {
		c.CloseAll()
		c.AllowDeleting(finance, "Plans")
		c.Allow(finance, "Work")
		c.Follow(finance, "Plans", "A")
		c.Trade(finance, "A", "Work")
	})
	is("one of the names is from a person", "A, Plans delete, Work")

	// A name in between goes to another folder that is open. It was only a name of the first one, and is closed with the other one from then on.
	for _, one := range []struct {
		deletes bool
		want    string
	}{{false, "A, B delete, (Plans delete), (Work)"}, {true, "A delete, B delete, (Plans delete), (Work delete)"}} {
		change(func(c *Config) {
			c.CloseAll()
			c.AllowDeleting(finance, "Plans")
			if c.Allow(finance, "Work"); one.deletes {
				c.AllowDeleting(finance, "Work")
			}
			c.Follow(finance, "Plans", "A")
			c.Follow(finance, "A", "B")
			c.Meet(finance, "Work", "A")
			if !c.Hand(finance, "A", []string{"Work"}) || c.Hand(finance, "A", []string{"Work"}) {
				t.Error("that is news once")
			}
		})
		is(fmt.Sprintf("a name in between, deleting %v", one.deletes), one.want)
	}
	change(func(c *Config) { c.Close(finance, "B") })
	is("the first one is closed", "A delete, (Work delete)")
	change(func(c *Config) { c.Close(finance, "A") })
	is("and the other one", "")

	// Only a part of an open folder is open for deleting too.
	change(func(c *Config) {
		c.Allow(finance, "Plans")
		c.AllowDeleting(finance, "Plans/Drafts")
		c.BrakedIn = "Finance/Documents/Plans/Drafts/may"
	})
	change(func(c *Config) {
		if !c.Follow(finance, "Plans/Drafts", "Plans/Drafts 2") {
			t.Error("that one is open for deleting")
		}
	})
	if got := fmt.Sprint(c.Open(finance), c.Deletes(finance), c.Past[finance.ID()], " "+c.BrakedIn); got != "[Plans] [Plans/Drafts Plans/Drafts 2] [Plans/Drafts] Finance/Documents/Plans/Drafts 2/may" {
		t.Errorf("the part: %s", got)
	}
	change(func(c *Config) { c.Follow(finance, "Plans", "All") })
	if got := fmt.Sprint(c.Open(finance), c.Deletes(finance), c.Past[finance.ID()]); got != "[All Plans] [All/Drafts 2 Plans/Drafts Plans/Drafts 2] [Plans/Drafts Plans Plans/Drafts 2]" {
		t.Errorf("the one above: %s", got)
	}
	change(func(c *Config) { c.Outgrow(finance, "Plans/Drafts 2") })
	if got := fmt.Sprint(c.Open(finance), c.Deletes(finance)); got != "[All Plans] [All/Drafts 2 Plans/Drafts]" {
		t.Errorf("the name in between: %s", got)
	}
	change(func(c *Config) { _, _ = c.OnlySave(finance, "All/Drafts 2") })
	if got := c.Deletes(finance); len(got) > 0 {
		t.Errorf("something can be deleted in %q", got)
	}
}
