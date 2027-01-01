//go:build !windows

package commands

import (
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// terminal is a command that somebody types at, and sees the answers of.
type terminal struct {
	*person
	in   io.Writer
	said *lockedText
	run  *exec.Cmd
	ends func(time.Duration) bool
	// seen is how much of the output was looked at.
	seen int
}

func (p *person) terminal(command string, env ...string) *terminal {
	p.Helper()
	c := exec.Command("script", "-qec", command, "/dev/null")
	c.Env = append(append(p.command().Env, "NO_COLOR=1"), env...)
	in, err := c.StdinPipe()
	if err != nil {
		p.Fatal(err)
	}
	x := &terminal{person: p, in: in, said: &lockedText{}, run: c}
	c.Stdout = x.said
	if err := c.Start(); err != nil {
		p.Fatal(err)
	}
	p.Cleanup(func() { _ = c.Process.Kill() })
	x.ends = ending(c)
	return x
}

// sees waits until a text is there that was not there at the last look, and returns all up to it.
func (x *terminal) sees(text string) string {
	x.Helper()
	new := ""
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		new = x.said.String()[x.seen:]
		if at := strings.Index(new, text); at >= 0 {
			x.seen += at + len(text)
			return new[:at]
		}
	}
	x.Fatalf("there is no %q in 20 s: %s", text, new)
	return ""
}

func (x *terminal) types(text string) {
	x.Helper()
	if _, err := io.WriteString(x.in, text); err != nil {
		x.Fatal(err)
	}
}

// TestTheFirstTime goes from nothing to files with one command, and stops and begins again in between.
func TestTheFirstTime(t *testing.T) {
	p := newPerson(t)
	cookie := "curl '" + p.host + "/sites/finance' -b 'FedAuth=" + p.fake.SignIn() + "'\n"
	x := p.terminal(program)
	x.sees("with a browser on another computer")
	x.sees("Press Enter to begin.")
	x.types("\n")
	x.sees("Paste the code here and press Enter")
	x.types(cookie)
	x.sees(fakepoint.Email)
	x.sees("1  Design/Assets")
	x.sees("› ")
	// Ctrl-C, before anything was chosen.
	x.types("\x03")
	if !x.ends(10 * time.Second) {
		t.Fatalf("it goes on: %s", x.said)
	}
	x = p.terminal(program)
	x.sees(fakepoint.Email)
	x.sees("Which ones do you want in ~/SharePoint?")
	x.sees("› ")
	x.types("9\n")
	x.sees("9 is not in the list, which goes from 1 to")
	x.sees("› ")
	x.types("nothing\n")
	x.sees("No library has \"nothing\" in its name")
	x.sees("› ")
	x.types("doc\n")
	if list := x.sees("› "); !strings.Contains(list, "1  Design/Documents") || !strings.Contains(list, "2  Finance/Documents") || strings.Contains(list, "Design/Assets") {
		t.Errorf("%s", list)
	}
	x.types("2\n")
	x.sees("Finance/Documents is on")
	x.sees("1 library is in ~/SharePoint now. Type more, or press Enter when you are done.")
	x.sees("› ")
	x.types("design/assets\n")
	x.sees("Design/Assets is on")
	x.sees("› ")
	x.types("\n")
	if !x.ends(10 * time.Second) {
		t.Fatalf("it goes on: %s", x.said)
	}
	if text, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil || len(text) == 0 {
		t.Errorf("%q %v", text, err)
	}
	// From now on it is the status.
	x = p.terminal(program)
	if out := x.sees("Finance/Documents"); strings.Contains(out, "Press Enter") {
		t.Errorf("%s", out)
	}
	if !x.ends(10 * time.Second) {
		t.Errorf("it waits: %s", x.said)
	}
	// Until somebody has to sign in again.
	p.fake.SignOut()
	_, _ = os.ReadFile(p.file("Design/Assets/logo.png"))
	p.soon("it is signed out", func() bool { return strings.Contains(asText(p.status()), "signed out") })
	x = p.terminal(program)
	x.sees("Press Enter to sign in again.")
	x.types("\n")
	x.sees("Paste the code here and press Enter")
	x.types("curl '" + p.host + "/sites/finance' -b 'FedAuth=" + p.fake.SignIn() + "'\n")
	x.sees("2 libraries are back")
	if !x.ends(10 * time.Second) {
		t.Errorf("it asks for libraries once more: %s", x.said)
	}
}

// TestTheFirstTimeInAFullFolder has files where the libraries should be. That is said before anybody signs in, and the command that is offered goes on.
func TestTheFirstTimeInAFullFolder(t *testing.T) {
	p := newPerson(t)
	if err := errors.Join(os.MkdirAll(p.home+"/SharePoint", 0o755), os.WriteFile(p.home+"/SharePoint/old.txt", []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	x := p.terminal(program)
	x.sees("~/SharePoint has files in it, and the libraries need an empty folder")
	x.sees("Try: spoondrive folder ")
	if !x.ends(10 * time.Second) {
		t.Fatalf("it goes on: %s", x.said)
	}
	p.want(0, "is now ~/SharePoint/Online", "folder", p.home+"/SharePoint/Online")
	x = p.terminal(program)
	x.sees("~/SharePoint/Online")
	x.sees("Press Enter to begin.")
}

// TestManyLibraries offers what changed last, and finds the others.
func TestManyLibraries(t *testing.T) {
	p := newPerson(t)
	for i := range 40 {
		root := fmt.Sprintf("/sites/finance/Archive %02d", i)
		p.fake.Library("/sites/finance", "Finance", root, root[len("/sites/finance/"):])
		p.fake.Put(root+"/a.txt", fakepoint.File{Size: 10, Modified: time.Now().AddDate(-1, 0, i)})
	}
	// The one where this person works comes first, however long ago others have changed something in it.
	p.fake.Put("/sites/finance/Archive 07/mine.txt", fakepoint.File{Size: 10, Modified: time.Now().AddDate(-1, 0, 0), Mine: true})
	p.signIn()
	bin := p.home + "/bin"
	if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\necho \"$1\" > "+p.home+"/opened\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	x := p.terminal(program, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
	x.sees("The 10 that changed last, of ")
	x.sees("Those where you worked come first.")
	x.sees("1  Finance/Archive 07 ")
	if list := x.sees("Which ones do you want in ~/SharePoint?"); !strings.Contains(list, "\n  10  ") || strings.Contains(list, "\n  11  ") || strings.Contains(list, "Reports") {
		t.Errorf("%s", list)
	}
	x.sees("› ")
	x.types("archive\n")
	x.sees("and 20 more. Another word narrows it down.")
	x.sees("› ")
	x.types("1-2, 20\n")
	// The own one, the newest of the others, and so on down to the twentieth.
	x.sees("Finance/Archive 07 is on")
	x.sees("Finance/Archive 39 is on")
	x.sees("Finance/Archive 21 is on")
	x.sees("› ")
	x.types(p.host + "/sites/finance/Archive%2035\n")
	x.sees("Finance/Archive 35 is on")
	x.types("\n")
	x.sees("✓ Sign in ─── ✓ Choose ─── ● Open")
	x.sees("Open ~/SharePoint now? [Y/n] ")
	x.types("\n")
	x.sees("✓ Opened ~/SharePoint")
	x.sees("All set. From now on:")
	x.sees("spoondrive on                add more libraries")
	if !x.ends(10 * time.Second) {
		t.Errorf("it goes on: %s", x.said)
	}
	if at, err := os.ReadFile(p.home + "/opened"); strings.TrimSpace(string(at)) != p.home+"/SharePoint" {
		t.Errorf("%q %v", at, err)
	}
}

// TestAPackageIsMissing is a computer without fuse3, before anybody signs in for nothing.
func TestAPackageIsMissing(t *testing.T) {
	p := newPerson(t)
	if os.Geteuid() == 0 {
		t.Skip("root needs no helper to mount")
	}
	bin := p.home + "/bin"
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sh", "script", "bash", "chmod"} {
		at, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(at, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	// A password that sudo asks for goes to sudo.
	sudo := "#!/bin/sh\nprintf 'Password: '; read -r word\n[ \"$word\" = secret ] || exit 1\necho \"runs $*\"\nprintf '#!/bin/sh\\n' > " + bin + "/fusermount3\nchmod +x " + bin + "/fusermount3\n"
	if err := errors.Join(os.WriteFile(bin+"/sudo", []byte(sudo), 0o755), os.WriteFile(bin+"/apt-get", []byte("#!/bin/sh\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	// It comes before the steps, since nobody gets anywhere without it.
	x := p.terminal(program, "PATH="+bin)
	x.sees("sudo apt-get install fuse3")
	x.sees("Install it now? [Y/n] ")
	time.Sleep(500 * time.Millisecond)
	x.types("n\n")
	x.sees("the drive needs the package fuse3")
	if strings.Contains(x.said.String(), "Press Enter") {
		t.Error("the steps are there without the package")
	}
	x = p.terminal(program+" login", "PATH="+bin)
	x.sees("Install it now? [Y/n] ")
	x.types("\n")
	x.sees("Password: ")
	x.types("secret\n")
	x.sees("runs apt-get install fuse3")
	x.sees("Paste the code here and press Enter")
	x.types("\x03")
}

// TestReset leaves nothing of spoondrive, and all that is not its own.
func TestReset(t *testing.T) {
	p := newPerson(t)
	before := p.files()
	p.want(2, "spoondrive reset --yes", "reset")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	// Nothing happens without a yes.
	x := p.terminal(program + " reset")
	x.sees("signs out of")
	x.sees("takes the libraries out of ~/SharePoint")
	x.sees("Reset? [y/N] ")
	x.types("\n")
	x.sees("nothing was changed")
	if len(p.status().Libraries) != 1 {
		t.Error("something was changed")
	}
	// Nor under the hands of a program.
	busy := exec.Command("tail", "-f", p.file("Finance/Documents/Notes.txt"))
	if err := busy.Start(); err != nil {
		t.Fatal(err)
	}
	p.soon("it is seen", func() bool { _, code := p.run("down"); return code != 0 })
	p.want(1, "Try: spoondrive reset --now", "reset", "--yes")
	if st := p.status(); len(st.Accounts) != 1 || !st.Running {
		t.Errorf("%v", st)
	}
	_ = busy.Process.Kill()
	_ = busy.Wait()
	mine := p.home + "/.cache/spoondrive/copies/mine"
	if err := os.WriteFile(mine, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	x = p.terminal(program + " reset")
	x.sees("Reset? [y/N] ")
	x.types("y\n")
	x.sees("Signed out of")
	x.sees("✓ spoondrive is as it was after the installation")
	if !x.ends(10 * time.Second) {
		t.Errorf("it goes on: %s", x.said)
	}
	if text, err := os.ReadFile(mine); err != nil || string(text) != "x" {
		t.Errorf("a file of somebody else is gone: %v", err)
	}
	if err := errors.Join(os.Remove(mine), os.Remove(p.home+"/.cache/spoondrive/copies"), os.Remove(p.home+"/.cache/spoondrive")); err != nil {
		t.Error(err)
	}
	if after := p.files(); after != before {
		t.Errorf("before: %s\nafter: %s", before, after)
	}
	// Once more does no harm, and all of it works again.
	p.want(0, "as it was after the installation", "reset", "--yes")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	// Settings that nobody can read are no reason to stay.
	p.want(0, "is down", "down")
	if err := os.WriteFile(p.home+"/.config/spoondrive/config.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(0, "as it was after the installation", "reset", "--yes")
}

// files lists what there is of spoondrive in the home folder.
func (p *person) files() string {
	var all []string
	_ = filepath.WalkDir(p.home, func(path string, _ os.DirEntry, _ error) error {
		if strings.Contains(path, "spoondrive") || strings.Contains(path, "SharePoint") {
			all = append(all, strings.TrimPrefix(path, p.home))
		}
		return nil
	})
	return strings.Join(all, "\n")
}

// TestWhileChoosing is what people type there that is no library, and what can happen meanwhile.
func TestWhileChoosing(t *testing.T) {
	library := func(p *person, name string) {
		root := "/sites/finance/" + name
		p.fake.Library("/sites/finance", "Finance", root, name)
		p.fake.Put(root+"/a.txt", fakepoint.File{Size: 10, Modified: time.Now().AddDate(0, -1, 0)})
	}
	t.Run("a number that is not in the list", func(t *testing.T) {
		p := newPerson(t)
		library(p, "Plans 2019")
		p.signIn()
		x := p.terminal(program)
		x.sees("› ")
		for _, typed := range []string{"1 99", "99", "0", "1-9", "2 0", "2 2019"} {
			x.types(typed + "\n")
			x.sees("is not in the list, which goes from 1 to ")
			x.sees("› ")
			if on := p.on(); on != "" {
				t.Fatalf("%q turned %q on", typed, on)
			}
		}
		// A year is no number of the list.
		x.types("2019\n")
		x.sees("Finance/Plans 2019 is on")
	})
	t.Run("the address of a site", func(t *testing.T) {
		p := newPerson(t)
		p.signIn()
		x := p.terminal(program)
		x.sees("› ")
		x.types(p.host + "/sites/finance\n")
		x.sees("That site has 2 libraries. Choose by these numbers now:")
		x.sees("1  Finance/Documents")
		x.sees("› ")
		x.types("2\n")
		x.sees("Finance/Reports is on")
		x.sees("› ")
		x.types("https://example.com/x\n")
		x.sees("× example.com is not a SharePoint address")
	})
	t.Run("no example ends it", func(t *testing.T) {
		p := newPerson(t)
		p.fake.Library("/sites/cs", "CS", "/sites/cs/Exit Interviews", "Exit Interviews")
		p.fake.Put("/sites/cs/Exit Interviews/a.txt", fakepoint.File{Size: 10, Modified: time.Now()})
		p.signIn()
		x := p.terminal(program)
		if all := x.sees("› "); strings.Contains(all, "    exit ") || !strings.Contains(all, "    interviews ") {
			t.Errorf("%s", all)
		}
	})
	t.Run("a narrow window", func(t *testing.T) {
		p := newPerson(t)
		library(p, "A library with quite a long name for a narrow window")
		p.signIn()
		x := p.terminal("sh -c 'stty cols 40; " + program + "'")
		x.sees("› ")
		x.types("1-3\n")
		x.sees("› ")
		x.types("\n")
		x.sees("spoondrive write on FOLDER")
		x.sees("all commands")
		x.ends(5 * time.Second)
		for line := range strings.SplitSeq(x.said.String(), "\n") {
			if line = strings.TrimRight(line, "\r"); utf8.RuneCountInString(line) > 40 && !strings.Contains(line, "\r") {
				t.Errorf("%q is wider than the window", line)
			}
		}
	})
	t.Run("the sign-in expires when something is on", func(t *testing.T) {
		p := newPerson(t)
		p.signIn()
		x := p.terminal(program)
		x.sees("› ")
		x.types("1\n")
		x.sees("› ")
		p.fake.SignOut()
		x.types(p.host + "/sites/finance/Never%20Seen\n")
		x.sees("Press Enter to sign in again.")
		x.types("\n")
		all := x.sees("Paste the code here and press Enter")
		x.types("curl '" + p.host + "/sites/finance' -b 'FedAuth=" + p.fake.SignIn() + "'\n")
		if all += x.sees("1 library is back"); strings.Contains(all, "○ Open") {
			t.Errorf("it announces what does not come: %s", all)
		}
	})
	t.Run("words for being done", func(t *testing.T) {
		p := newPerson(t)
		p.fake.Library("/sites/finance", "Finance", "/sites/finance/Notes", "Notes")
		p.signIn()
		x := p.terminal(program)
		// This Enter comes before the question.
		x.types("\n")
		x.sees("Which ones do you want in ~/SharePoint?")
		x.sees("› ")
		x.types("design/assets\n")
		x.sees("Type more")
		x.sees("› ")
		x.types("no\n")
		if !x.ends(10*time.Second) || p.on() != "Design/Assets" {
			t.Errorf("%s is on: %s", p.on(), x.said)
		}
		// There is a way back to the list.
		x = p.terminal(program)
		x.sees("spoondrive on adds more")
		x = p.terminal(program + " on")
		x.sees("1  Design/Assets")
		x.sees("› ")
		x.types("finance/notes\n")
		x.sees("Finance/Notes is on")
		x.sees("› ")
		x.types("\x04")
		if !x.ends(10 * time.Second) {
			t.Errorf("it goes on: %s", x.said)
		}
		p.want(2, "on needs the name of a library", "on")
	})
	t.Run("the sign-in expires", func(t *testing.T) {
		p := newPerson(t)
		p.signIn()
		x := p.terminal(program)
		x.sees("› ")
		p.fake.SignOut()
		x.types(p.host + "/sites/finance/Never%20Seen\n")
		x.sees("signed out of")
		x.sees("Press Enter to sign in again.")
		x.types("\n")
		x.sees("Paste the code here and press Enter")
		x.types("curl '" + p.host + "/sites/finance' -b 'FedAuth=" + p.fake.SignIn() + "'\n")
		x.sees("Which ones do you want in ~/SharePoint?")
		x.sees("› ")
		x.types("finance/doc\n")
		x.sees("Finance/Documents is on")
	})
	t.Run("the search finds none", func(t *testing.T) {
		p := newPerson(t)
		fake := fakepoint.New()
		web := httptest.NewServer(fake)
		defer web.Close()
		x := p.terminal(program + " login " + web.URL)
		x.sees("Paste the code here and press Enter")
		x.types("curl '" + web.URL + "/sites/finance' -b 'FedAuth=" + fake.SignIn() + "'\n")
		x.sees("Paste its address from the browser, and press Enter.")
		x.sees("› ")
		x.types("finance\n")
		x.sees("is not an address of SharePoint")
		x.sees("› ")
		x.types("\n")
		x.sees("Next: spoondrive")
		x = p.terminal(program)
		x.sees("Paste its address from the browser, and press Enter.")
	})
}

// TestResetAfterTrouble starts over from states that something went wrong in.
func TestResetAfterTrouble(t *testing.T) {
	t.Run("a profile that goes only in part", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root deletes everything")
		}
		p := newPerson(t)
		before := p.files()
		p.signIn()
		b := p.home + "/.local/state/spoondrive/browser"
		if err := errors.Join(os.MkdirAll(b+"/chromium/held", 0o755), os.WriteFile(b+"/.spoondrive", nil, 0o600),
			os.WriteFile(b+"/chromium/held/file", nil, 0o600), os.Chmod(b+"/chromium/held", 0o500)); err != nil {
			t.Fatal(err)
		}
		p.want(1, "Try: spoondrive reset", "reset", "--yes")
		if _, err := os.Stat(p.home + "/.config/spoondrive/config.json"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("one thing kept the others: %v", err)
		}
		if err := os.Chmod(b+"/chromium/held", 0o700); err != nil {
			t.Fatal(err)
		}
		p.want(0, "as it was after the installation", "reset", "--yes")
		if after := p.files(); after != before {
			t.Errorf("left: %s", after)
		}
	})
	for _, way := range []string{"killed", "killed, with damaged settings", "it hangs"} {
		t.Run(way, func(t *testing.T) {
			p := newPerson(t)
			before := p.files()
			p.signIn()
			p.want(0, "is on", "on", "finance/doc")
			one := p.services()[0]
			if way == "it hangs" {
				_ = syscall.Kill(one, syscall.SIGSTOP)
				p.want(1, "Try: spoondrive reset --now", "reset", "--yes")
			} else {
				_ = syscall.Kill(one, syscall.SIGKILL)
				p.soon("it is gone", func() bool { return len(p.services()) == 0 })
			}
			if way == "killed, with damaged settings" {
				if err := os.WriteFile(p.home+"/.config/spoondrive/config.json", []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p.want(0, "as it was after the installation", "reset", "--yes", "--now")
			if after := p.files(); after != before {
				t.Errorf("left: %s", after)
			}
		})
	}
	t.Run("typed in the folder", func(t *testing.T) {
		p := newPerson(t)
		p.signIn()
		p.want(0, "is on", "on", "finance/doc")
		x := p.terminal("bash -c 'cd " + p.home + "/SharePoint && " + program + " reset --yes; true'")
		x.sees("Try: cd && spoondrive reset")
	})
}

// TestResetInTheForeground is a drive that a container or somebody else keeps up. It stays, and has
// what it was started with once more.
func TestResetInTheForeground(t *testing.T) {
	t.Run("with a sign-in and libraries", func(t *testing.T) {
		p := newPerson(t)
		r, said, ends := p.begin(p.secret(), "--cache", "20G", "finance/doc")
		p.soon("on", func() bool { _, code := p.run("status", "--ready"); return code == 0 })
		p.want(0, "is on", "on", "design/assets")
		busy := exec.Command("tail", "-f", p.file("Finance/Documents/Notes.txt"))
		if err := busy.Start(); err != nil {
			t.Fatal(err)
		}
		p.soon("it is seen", func() bool { out, code := p.run("reset", "--yes"); return code == 1 && strings.Contains(out, "tail") })
		_ = busy.Process.Kill()
		_ = busy.Wait()
		p.want(0, "as it was after the installation", "reset", "--yes")
		p.soon("as at the start", func() bool { return p.on() == "Finance/Documents" })
		if st := p.status(); st.Copies.Limit != 20<<30 || !st.Foreground {
			t.Errorf("%+v", st)
		}
		_ = r.Process.Signal(syscall.SIGTERM)
		if !ends(10 * time.Second) {
			t.Errorf("it goes on: %s", said)
		}
	})
	t.Run("with damaged settings", func(t *testing.T) {
		p := newPerson(t)
		r := p.command("run")
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		ends := ending(r)
		p.soon("up", func() bool { _, code := p.run("status", "--up"); return code == 0 })
		p.signIn()
		p.want(0, "is on", "on", "finance/doc")
		if err := os.WriteFile(p.home+"/.config/spoondrive/config.json", []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.want(0, "as it was after the installation", "reset", "--yes")
		if st := p.status(); len(st.Accounts) != 0 || len(st.Libraries) != 0 || !st.Running {
			t.Errorf("%+v", st)
		}
		p.signIn()
		p.want(0, "is on", "on", "design/assets")
		_ = r.Process.Signal(syscall.SIGTERM)
		if !ends(10 * time.Second) {
			t.Error("it goes on")
		}
	})
}
