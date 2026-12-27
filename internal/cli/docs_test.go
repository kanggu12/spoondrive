package cli

import (
	"os"
	"regexp"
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
		for _, f := range c.flags {
			known[dashed(f)] = true
		}
		if c.group == "" {
			continue
		}
		// Those that belong together share a line: `spoondrive up`, `down`.
		if !strings.Contains(guide, "`spoondrive "+c.name) && !strings.Contains(guide, "`, `"+c.name+"`") {
			t.Errorf("there is no word about spoondrive %s", c.name)
		}
		for _, f := range c.flags {
			if !strings.Contains(guide, "`"+dashed(f)) {
				t.Errorf("there is no word about spoondrive %s %s", c.name, dashed(f))
			}
		}
	}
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
