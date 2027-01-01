//go:build !windows

package cli

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
)

// TestACommaInAFolder has Explorer get a folder with a comma through PowerShell, in quotes. Without them it goes somewhere else.
func TestACommaInAFolder(t *testing.T) {
	const at = `\\wsl.localhost\Ubuntu\home\minji\SharePoint\Finance\2026,Q1`
	c := unfolds(at)
	if slices.Contains(c.Args, at) {
		t.Fatalf("Explorer gets the path as it is: %q", c.Args)
	}
	wide, err := base64.StdEncoding.DecodeString(c.Args[len(c.Args)-1])
	script := strings.ReplaceAll(string(wide), "\x00", "")
	if err != nil || !strings.Contains(script, base64.StdEncoding.EncodeToString([]byte(at))) || !strings.Contains(script, `('"' + $at + '"')`) {
		t.Errorf("%v %s", err, script)
	}
	if c := unfolds(`S:\`); len(c.Args) != 2 || c.Args[1] != `S:\` {
		t.Errorf("%q", c.Args)
	}
}
