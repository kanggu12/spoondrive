//go:build !windows

package commands

import (
	"os"
	"path"
	"strings"
	"testing"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// TestFromTheFolder types names as they are in the folder that the shell is in.
func TestFromTheFolder(t *testing.T) {
	p := newWriter(t)
	p.save("May.txt", "all about May\n")
	in := func(folder string, args ...string) string {
		t.Helper()
		c := p.command(args...)
		c.Dir = p.file(folder)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Errorf("%s in %s: %v\n%s", strings.Join(args, " "), folder, err, out)
		}
		return string(out)
	}
	for _, one := range []struct {
		folder, says string
		words        []string
	}{
		{"Finance/Documents/Plans", "all about May", []string{"read", "May.txt"}},
		{"Finance/Documents", "all about May", []string{"read", "Plans/May.txt"}},
		{"Finance/Documents/Quarter 3", "all about May", []string{"read", "../Plans/May.txt"}},
		// The whole path is right everywhere.
		{"Finance/Documents/Plans", "all about May", []string{"read", "Finance/Documents/Plans/May.txt"}},
		{"Finance/Documents/Plans", "Plans/May.txt", []string{"find", "may", "--in", "."}},
		{"Finance/Documents", "Plans/May.txt", []string{"find", "--here", "--in", "Plans"}},
		{"Finance/Documents", "can now save in ~/SharePoint/Finance/Documents/Quarter 3", []string{"write", "on", "Quarter 3"}},
		{"Finance/Documents", "Quarter 3 is for reading only again", []string{"write", "off", "Quarter 3"}},
	} {
		if out := in(one.folder, one.words...); !strings.Contains(out, one.says) {
			t.Errorf("%q in %s: %s", one.words, one.folder, out)
		}
	}
	// What is on another folder of this computer has nothing to do with it.
	if err := os.WriteFile(p.home+"/Finance", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := p.command("find", "--in", "Finance/Documents/Plans", "may")
	c.Dir = p.home
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "May.txt") {
		t.Errorf("%v %s", err, out)
	}
	p.want(1, "Try: spoondrive find --type folder Planz", "write", "on", "Planz")
	p.want(1, "Design/Assets is not on\nTry: spoondrive on Design/Assets\n", "write", "on", "Design/Assets/Drafts")
}

// TestTwoVersionsAreInTheStatus has somebody else change a file at the same moment. A notification about that is easy to miss.
func TestTwoVersionsAreInTheStatus(t *testing.T) {
	const says = "SOMEBODY ELSE CHANGED IT TOO"
	p := newWriter(t)
	p.save("Budget.txt", "one\n")
	p.has("Budget.txt", "one\n")
	if out := p.want(0, "", "status"); strings.Contains(out, says) {
		t.Error(out)
	}
	p.save("Budget.txt", "mine\n")
	p.fake.Put(plans+"/Budget.txt", fakepoint.File{Data: []byte("theirs\n")})
	yours := ""
	p.soon("there are two versions", func() bool {
		if all := p.status().Conflicts; len(all) == 1 && all[0].Path == "Finance/Documents/Plans/Budget.txt" {
			yours = all[0].Yours
		}
		return yours != ""
	})
	if out := p.want(0, says, "status"); !strings.Contains(out, "Budget (conflict ") {
		t.Error(out)
	}
	p.has(path.Base(yours), "mine\n")
	// It is still so after a restart, and also while nothing runs.
	p.want(0, "", "down")
	p.want(0, says, "status")
	p.want(0, "", "up")
	p.want(0, says, "status")
	// Somebody has brought the two together on SharePoint.
	p.fake.Remove(plans + "/" + path.Base(yours))
	p.soon("nobody hears of it any more", func() bool {
		_, _ = os.ReadDir(p.file("Finance/Documents/Plans"))
		out, _ := p.run("status")
		return !strings.Contains(out, says)
	})
}

// TestNoAccessIsInTheStatus takes the right to a library away.
func TestNoAccessIsInTheStatus(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	state := func() string { return p.status().Libraries[0].State }
	p.fake.Close("/sites/finance/Shared Documents", true)
	if _, err := os.ReadDir(p.file("Finance/Documents")); err == nil {
		t.Error("it can be opened")
	}
	if got := state(); got != service.NoAccess {
		t.Error(got)
	}
	p.want(0, "no access", "status")
	p.want(1, "you cannot open Finance/Documents", "doctor")
	p.fake.Close("/sites/finance/Shared Documents", false)
	p.soon("it is there again", func() bool {
		_, err := os.ReadDir(p.file("Finance/Documents"))
		return err == nil && state() == service.On
	})
}

// TestSharePointAskedForAPause says what a command waits for, or why it does not wait.
func TestSharePointAskedForAPause(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if _, err := os.ReadDir(p.file("Finance/Documents")); err != nil {
		t.Fatal(err)
	}
	p.fake.Break(fakepoint.Faults{Busy: 1000, RetryAfter: "300"})
	// The folder is known, and only what is in the file has to come from there.
	x := p.terminal(program + " read Finance/Documents/Notes.txt")
	x.sees("asked for a pause. This goes on in 2")
	const says = "SharePoint asked for a pause, which ends in 2"
	if out := p.want(1, says, "search", "budget"); strings.Contains(out, "Try:") {
		t.Error("there is nothing to try:", out)
	}
	p.want(0, "asked for a pause. Reading goes on in 2", "status")
	x.types("\x03")
	x.sees("stopped")
}
