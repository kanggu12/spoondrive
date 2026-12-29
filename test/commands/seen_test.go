//go:build !windows

package commands

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"strings"
	"testing"
	"time"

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
		// Without a word it is the folder itself, and not all libraries.
		{"Finance/Documents/Plans", "Plans/May.txt", []string{"find", "--here"}},
		{"Finance/Documents/Quarter 3", "Plans/May.txt", []string{"find", "--here", "--in", "../Plans"}},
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
	const says = "CHANGED BY SOMEBODY ELSE TOO"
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
	if out := p.want(0, says, "status"); !strings.Contains(out, "Finance/Documents/Plans/Budget.txt  ") || !strings.Contains(out, "with (conflict ...) in its name") {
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
	// No program looks into it any more, and it is on again all the same.
	if out, _ := p.run("doctor"); strings.Contains(out, "you cannot open") {
		t.Error(out)
	}
	p.soon("it is on again", func() bool { return state() == service.On })
	if _, err := os.ReadDir(p.file("Finance/Documents")); err != nil {
		t.Error(err)
	}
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
	if out := p.want(1, "asked for a pause, which ends in ", "doctor"); strings.Contains(out, "Try:") {
		t.Error("there is nothing to try:", out)
	}
	p.want(1, says, "find", "--here", "--in", "finance/documents/Quarter 3")
	x.types("\x03")
	x.sees("stopped")
}

// TestALibraryIsGone deletes a library on SharePoint. It must not look like an empty one.
func TestALibraryIsGone(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "Design/Assets is on", "on", "finance/doc", "design/assets")
	gone := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/sites/design/") {
			return false
		}
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	p.way.Store(&gone)
	if out, err := exec.Command("ls", p.file("Design/Assets")).CombinedOutput(); err == nil || !strings.Contains(string(out), "No such device") {
		t.Errorf("%v %s", err, out)
	}
	p.want(0, "no access", "status")
	p.want(1, "you cannot open Design/Assets", "doctor")
	p.want(1, "Try: spoondrive off Design/Assets\n", "find", "--here", "--in", "Design/Assets")
	p.want(0, "Design/Assets", "log")
	p.want(1, "you cannot open Design/Assets", "read", "Design/Assets/Logo.svg")
	p.want(1, "you cannot open Design/Assets", "write", "on", "Design/Assets/Logos")
	if out := p.want(0, "no access", "ls", "design"); strings.Contains(out, "on\n") {
		t.Error(out)
	}
	if _, err := os.ReadDir(p.file("Finance/Documents")); err != nil {
		t.Error(err)
	}
}

// TestClosedBeforeAnybodyLooked has no program open a library since it was closed. Whoever asks hears it all the same.
func TestClosedBeforeAnybodyLooked(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "Finance/Documents", "ls")
	// The list is from before that.
	p.fake.Close("/sites/finance", true)
	p.want(0, "is on", "on", "finance/doc")
	p.want(1, "you cannot open Finance/Documents", "doctor")
	if out := p.want(1, "you cannot open Finance/Documents", "find", "budget"); !strings.Contains(out, "Try: spoondrive off Finance/Documents\n") {
		t.Error(out)
	}
	p.want(0, "no access", "status")
	// With another library there is an answer, and it says what is missing in it.
	p.want(0, "Design/Assets is on", "on", "design/assets")
	p.want(0, "Finance/Documents: no access", "find", "logo")
}

// TestWhatToTry types what each of these commands says next, or finds that there is nothing to type.
func TestWhatToTry(t *testing.T) {
	p := newPerson(t)
	for _, words := range [][]string{{"find", "x"}, {"write", "on", "Finance/Documents"}} {
		p.want(3, "Try: spoondrive login\n", words...)
	}
	p.want(0, "", "up")
	for _, words := range [][]string{{"find", "x"}, {"search", "x"}, {"read", "x.txt"}, {"write", "on", "Finance/Documents"}} {
		if out := p.want(3, "nobody is signed in", words...); !strings.Contains(out, "Try: spoondrive login\n") {
			t.Error(out)
		}
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/documents", "finance/reports")
	p.want(1, "Try: spoondrive write on Finance/Documents\n", "write", "on", "finance")
	p.want(1, "Try: spoondrive on Design/Documents\n", "write", "on", "design/doc")
	if out := p.want(1, `no library is called "nothing"`, "open", "nothing"); strings.Contains(out, "address") {
		t.Error(out)
	}
	p.want(0, "Write      nowhere. spoondrive write on FOLDER opens a folder\n", "status")
	if out := p.want(0, "", "find", "--count-by", "folder"); strings.Contains(out, " in ") {
		t.Error(out)
	}
	// What a folder in a library is, also the other way round.
	p.want(0, "Finance/Quarter 3 is also in Finance/Documents, which is on.", "on", p.host+"/sites/finance/Shared%20Documents/Quarter%203")
	p.want(0, "", "off", "Finance/Documents")
	p.want(0, "Finance/Quarter 3, which is on, is also in Finance/Documents.", "on", "Finance/Documents")
}

// TestOpeningWhatSomebodyHasJustSaved opens a file right after somebody has saved it, while the listing is still the one before.
func TestOpeningWhatSomebodyHasJustSaved(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	texts := []string{"longer than it has been before, and by somebody else\n", "short\n", ""}
	at := func(i int) string { return fmt.Sprintf("Finance/Documents/News %d.txt", i) }
	put := func(i int, text string, ago time.Duration) {
		p.fake.Put(strings.Replace(at(i), "Finance/", "/sites/finance/Shared ", 1), fakepoint.File{Data: []byte(text), Modified: time.Now().Add(-ago)})
	}
	for i := range texts {
		put(i, "as it was at first\n", time.Hour)
	}
	for i, text := range texts {
		if _, err := os.ReadDir(p.file("Finance/Documents")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p.file(at(i))); err != nil {
			t.Fatal(err)
		}
		// Longer than a listing is beyond doubt.
		time.Sleep(3 * time.Second)
		put(i, text, 0)
		if got, err := os.ReadFile(p.file(at(i))); err != nil || string(got) != text {
			t.Errorf("%d: %q %v", i, got, err)
		}
	}
}

// TestRenewOff has a person who wants no help. A program hears at once that the sign-in has ended.
func TestRenewOff(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "renew", "off")
	if _, err := os.ReadDir(p.file("Finance/Documents")); err != nil {
		t.Fatal(err)
	}
	p.fake.SignOut()
	began := time.Now()
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err == nil || time.Since(began) > 20*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	p.want(0, "signed out", "status")
}

// TestSearchWithASCIIAlone searches in a terminal that knows no other characters.
func TestSearchWithASCIIAlone(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.fake.Put("/sites/finance/Shared Documents/Hint.txt", fakepoint.File{Data: []byte("the harbour opens\n"), Size: 18, Modified: time.Now()})
	p.want(0, "", "on", "finance/documents")
	for locale, sign := range map[string]string{"C": "...", "C.UTF-8": "…"} {
		c := p.command("search", "harbour")
		// The last one of a name counts.
		c.Env = append(c.Env, "LC_ALL="+locale)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		if other := map[string]string{"...": "…", "…": "..."}[sign]; !strings.Contains(string(out), sign) || strings.Contains(string(out), other) {
			t.Errorf("with %s, want %q and no %q:\n%s", locale, sign, other, out)
		}
	}
}
