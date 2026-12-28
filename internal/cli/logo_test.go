package cli

import (
	"strings"
	"testing"
)

// TestTheLogoFits writes the first lines in terminals of all kinds.
func TestTheLogoFits(t *testing.T) {
	for i := 0; i < len(picture); i += 2 {
		for x := range picture[i] {
			if len(picture[i]) != len(picture[0]) || len(picture[i+1]) != len(picture[0]) {
				t.Fatalf("line %d is not as long as the first", i)
			}
			if top, low := picture[i][x], picture[i+1][x]; top != '.' && low != '.' && top != low {
				t.Errorf("two colours in one cell, at %d in line %d", x, i)
			}
		}
	}
	for wide := range 130 {
		var out strings.Builder
		u := &ui{out: &out, live: true, blocks: true, colour: true, many: true, width: wide}
		u.banner()
		if logo := strings.Contains(out.String(), "█"); logo != (wide >= 47) || !strings.Contains(painted.ReplaceAllString(out.String(), ""), "SharePoint as") {
			t.Errorf("%d columns, logo %v:\n%s", wide, logo, out.String())
		}
		for line := range strings.Lines(out.String()) {
			if n := width(strings.TrimSuffix(line, "\n")); n > max(wide, 80) || wide >= 47 && n > wide {
				t.Errorf("%d columns, and %d are written: %q", wide, n, line)
			}
		}
	}
	for name, u := range map[string]*ui{"a file": {width: 0, blocks: true}, "no blocks": {live: true, width: 90}} {
		var out strings.Builder
		u.out = &out
		u.banner()
		if strings.Count(out.String(), "\n") != 1 || strings.ContainsAny(out.String(), "█▀▄\x1b") {
			t.Errorf("%s: %q", name, out.String())
		}
	}
}

// TestCommandsStandOut finds what can be typed in a sentence, and nothing else.
func TestCommandsStandOut(t *testing.T) {
	u := &ui{colour: true, many: true}
	for text, want := range map[string]string{
		"spoondrive up": "<spoondrive up>",
		"spoondrive on adds more, and spoondrive help lists all.":  "<spoondrive on> adds more, and <spoondrive help> lists all.",
		"When that one has spoondrive too, go on":                  "When that one has spoondrive too, go on",
		"  spoondrive login --print | ssh SERVER spoondrive login": "  <spoondrive login --print> | ssh SERVER <spoondrive login>",
		"spoondrive on 'https://...'":                              "<spoondrive on 'https://...'>",
		"paste it where spoondrive login waits":                    "paste it where <spoondrive login> waits",
		"spoondrive":                                               "<spoondrive>",
		"This is spoondrive":                                       "This is spoondrive",
	} {
		got := strings.NewReplacer(u.code(copper), "<", "\x1b[0m", ">").Replace(u.typed(plain, text))
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if u.colour = false; u.typed(plain, "spoondrive up") != "spoondrive up" {
		t.Error("a colour where none is wanted")
	}
}

// TestTheManualHasEveryCommand reads the manual page as it is written.
func TestTheManualHasEveryCommand(t *testing.T) {
	var out strings.Builder
	if err := (&app{ui: &ui{out: &out}}).man(nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range commands {
		if c.group == "" {
			continue
		}
		if !strings.Contains(out.String(), "\n.TP\n"+`\fB`+c.name+`\fR`) {
			t.Errorf("%s is missing", c.name)
		}
		for _, f := range c.shown() {
			if name := strings.ReplaceAll(dashed(flag{name: f.name}), "-", `\-`); !strings.Contains(out.String(), name) {
				t.Errorf("%s of %s is missing", name, c.name)
			}
		}
	}
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "'") || line == "\n" || strings.ContainsAny(line, "\x01\x02") {
			t.Errorf("the reader of these pages would take this for something else: %q", line)
		}
	}
	for _, one := range examples {
		if words := strings.Fields(one[0]); len(words) > 1 && named(words[1]) == nil {
			t.Errorf("there is no %q", one[0])
		}
	}
}

// TestGuide has the way to sign in from another computer. Commands stay whole and are in copper, and all else fits.
func TestGuide(t *testing.T) {
	for _, columns := range []int{40, 60, 80} {
		var out strings.Builder
		u := &ui{out: &out, err: &out, live: true, width: columns, errColour: true, many: true}
		u.guide(steps("https://contoso.sharepoint.com", "0.4.0") + browserOnly("https://contoso.sharepoint.com"))
		commands := 0
		for line := range strings.Lines(out.String()) {
			line = strings.TrimSuffix(line, "\n")
			if strings.HasPrefix(line, "    ") && strings.Contains(line, "\x1b[") {
				commands++
				if !strings.HasPrefix(line, "    "+u.code(copper)) || !strings.HasSuffix(line, "\x1b[0m") {
					t.Errorf("not all of it in copper: %q", line)
				}
			} else if n := width(line); n > columns && !strings.Contains(line, "https://") {
				t.Errorf("%d columns on a terminal of %d: %q", n, columns, line)
			}
		}
		if commands != 3 {
			t.Errorf("%d commands", commands)
		}
	}
}

// TestNarrow has the help on a terminal beside another window. No line runs past its edge.
func TestNarrow(t *testing.T) {
	for _, columns := range []int{40, 47, 52, 60, 80} {
		var out strings.Builder
		a := &app{ui: &ui{out: &out, live: true, width: columns, colour: true}}
		if err := a.help(nil); err != nil {
			t.Fatal(err)
		}
		a.next("spoondrive ls WORD      find libraries by a word in their names")
		for line := range strings.Lines(out.String()) {
			if n := width(strings.TrimSuffix(line, "\n")); n > columns {
				t.Errorf("%d columns on a terminal of %d: %q", n, columns, line)
			}
		}
	}
}
