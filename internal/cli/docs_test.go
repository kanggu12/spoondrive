package cli

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestTheGuideHasEveryCommand looks for each command and each option in docs/commands.md, and for
// options there that no command has.
func TestTheGuideHasEveryCommand(t *testing.T) {
	data, err := os.ReadFile("../../docs/commands.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	known := map[string]bool{}
	for _, c := range commands {
		for _, f := range c.shown() {
			known[dashed(f)] = true
		}
		if c.group == "" {
			continue
		}
		// Those that belong together share a line: `spoondrive up`, `down`.
		if !strings.Contains(guide, "`spoondrive "+c.name) && !strings.Contains(guide, "`, `"+c.name+"`") {
			t.Errorf("there is no word about spoondrive %s", c.name)
		}
		for _, f := range c.shown() {
			if !strings.Contains(guide, "`"+dashed(f)) {
				t.Errorf("there is no word about spoondrive %s %s", c.name, dashed(f))
			}
		}
	}
	// The guide is for both systems, and Windows does not have this one.
	known["--others"] = true
	for _, m := range regexp.MustCompile("`(--?[a-z-]+)").FindAllStringSubmatch(guide, -1) {
		if !known[m[1]] {
			ok := false
			for name := range known {
				ok = ok || strings.HasPrefix(name, m[1]+" ")
			}
			if !ok {
				t.Errorf("no command has the option %s", m[1])
			}
		}
	}
}

// TestEveryCommandIsForProgramsToo looks for commands that only a person at a terminal could use.
func TestEveryCommandIsForProgramsToo(t *testing.T) {
	// The first two print something else than an answer, and the third is what programs start. The last is for somebody at a browser, who has to press there.
	alone := []string{"run", "completion", "mcp", "extension"}
	// These tell a program about spoondrive itself. A tool list and a status have that already.
	about := []string{"help", "version"}
	for _, c := range commands {
		if c.group == "" || slices.Contains(alone, c.name) {
			continue
		}
		if !slices.ContainsFunc(c.flags, func(f flag) bool { return f.name == "json" }) {
			t.Errorf("%s has no --json", c.name)
		}
		if !slices.Contains(about, c.name) && !slices.ContainsFunc(operations, func(o operation) bool { return o.runs == c.name || strings.HasPrefix(o.runs, c.name+" ") }) {
			t.Errorf("no tool does what %s does", c.name)
		}
	}
}

// TestTheGuidesHaveEveryOperation compares the tables of the guides with what there is, row by row.
func TestTheGuidesHaveEveryOperation(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile("../../docs/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	tools, api := read("mcp.md"), read("api.md")
	rows := func(text, pattern string) (all []string) {
		for _, m := range regexp.MustCompile("(?m)"+pattern).FindAllStringSubmatch(text, -1) {
			all = append(all, m[0])
		}
		return all
	}
	inTools, inAPI := 0, 0
	for _, o := range operations {
		if o.Name != "" {
			inTools++
			row := rows(tools, "^\\| `"+o.Name+"` \\|.*$")
			if len(row) != 1 {
				t.Errorf("docs/mcp.md has %d rows for %s", len(row), o.Name)
				continue
			}
			for _, p := range o.Takes {
				if !strings.Contains(row[0], "`"+p.Name+"`") {
					t.Errorf("docs/mcp.md has no word about %s of %s", p.Name, o.Name)
				}
			}
			if o.Reads != strings.Contains(row[0], "| reads |") {
				t.Errorf("docs/mcp.md is wrong about whether %s only reads", o.Name)
			}
		}
		if o.at != "" {
			inAPI++
			row := rows(api, "^\\| `"+regexp.QuoteMeta(o.at)+"` \\|.*$")
			if len(row) != 1 {
				t.Errorf("docs/api.md has %d rows for %s", len(row), o.at)
				continue
			}
			for _, p := range slices.Concat(o.Takes, o.also) {
				if !strings.Contains(row[0], "`"+p.Name+"`") {
					t.Errorf("docs/api.md has no word about %s of %s", p.Name, o.at)
				}
			}
		}
	}
	if n := len(rows(tools, "^\\| `[a-z_]+` \\| (reads|changes) \\|")); n != inTools {
		t.Errorf("docs/mcp.md has %d tools, and there are %d", n, inTools)
	}
	if n := len(rows(api, "^\\| `(GET|POST|PUT|DELETE) /api/.*$")); n != inAPI {
		t.Errorf("docs/api.md has %d requests, and there are %d", n, inAPI)
	}
}
