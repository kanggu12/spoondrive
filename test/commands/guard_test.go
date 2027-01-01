//go:build !windows

package commands

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLogoutWhileItIsDown signs out after the drive has stopped. The names of the files that programs had open go too: they are no business of whoever
// signs in next.
func TestLogoutWhileItIsDown(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "write", "on", "Finance/Documents/Quarter 3")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.file("Finance/Documents/Quarter 3/Secret plan.txt"), []byte("the merger"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(0, "", "send")
	p.want(0, "", "down")
	p.want(0, "Signed out", "logout")
	if all, _ := filepath.Glob(p.home + "/.cache/spoondrive/copies/*/*"); len(all) != 0 {
		data, _ := os.ReadFile(all[0])
		t.Errorf("%q, and the first has %q", all, data)
	}
}
