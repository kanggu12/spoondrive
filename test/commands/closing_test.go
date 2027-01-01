//go:build !windows

package commands

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// open returns the paths of the folders that are open for changes.
func (p *person) open() string {
	var open []struct{ Path string }
	out, _ := p.run("write", "--json")
	_ = json.Unmarshal([]byte(out), &open)
	var all []string
	for _, o := range open {
		all = append(all, o.Path)
	}
	return strings.Join(all, "|")
}

// stop ends a drive that runs in the foreground.
func (p *person) stop(r *exec.Cmd, said fmt.Stringer, ends func(time.Duration) bool) {
	p.Helper()
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		p.Fatalf("it goes on: %s", said)
	}
}

// waits saves a file that SharePoint has no room for, and returns when that is known.
func (p *person) waits(name, text string) {
	p.Helper()
	p.fake.Break(fakepoint.Faults{Full: true})
	had := len(p.unsent())
	p.save(name, text)
	p.soon(name+" was tried", func() bool { all := p.unsent(); return len(all) == had+1 && all[had].Why != "" })
}

// TestAFileThatIsOpenWhileItsFolderIsClosed has a program that goes on writing after its folder was closed. It hears that this does
// not work, however often the folder is opened again, because what it wrote before is somewhere else.
func TestAFileThatIsOpenWhileItsFolderIsClosed(t *testing.T) {
	for _, command := range [][]string{{"write", "off"}, {"write", "off", "--now"}, {"off", "finance/doc"}, {"logout"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			p := newWriter(t)
			f, err := os.Create(p.file("Finance/Documents/Plans/notes.txt"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString("one\n"); err != nil {
				t.Fatal(err)
			}
			if err := f.Sync(); err != nil {
				t.Fatal(err)
			}
			p.has("notes.txt", "one\n")
			p.want(0, "", command...)
			more := func(when string) {
				t.Helper()
				_, err := f.WriteString("two\n")
				if err == nil {
					err = f.Sync()
				}
				if err == nil {
					t.Errorf("%s: the program hears that this is saved", when)
				}
			}
			more("closed")
			if command[0] == "write" {
				p.want(0, "can now save", "write", "on", "finance/documents/plans")
				more("open again")
			}
			if data, _ := p.fake.Has(plans + "/notes.txt"); string(data) != "one\n" {
				t.Errorf("the server has %q", data)
			}
		})
	}
}

// TestRunGoesOnWithWhatWaits starts a drive twice with the same command line, as a container does, and something waits in between.
func TestRunGoesOnWithWhatWaits(t *testing.T) {
	for _, how := range []string{"a path on this computer", "a sharing link"} {
		t.Run(how, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			file, folder, want := p.secret(), p.file("Finance/Documents/Plans"), "Finance/Documents/Plans"
			if how == "a sharing link" {
				folder = p.host + "/:f:/s/finance/EhT0cAbc?e=abc"
				p.fake.Share(plans)
			}
			for _, waits := range []bool{true, false} {
				r, said, ends := p.begin(file, "--write", folder, "finance/doc")
				p.soon("the folder is open", func() bool { return p.open() == want })
				if waits {
					p.waits("b.txt", "two\n")
				} else {
					p.has("b.txt", "two\n")
					if got := p.rescued("b.txt"); got != "" {
						t.Errorf("there is another one with %q", got)
					}
				}
				_ = r.Process.Signal(syscall.SIGTERM)
				if !ends(20 * time.Second) {
					t.Fatalf("it goes on: %s", said)
				}
				p.fake.Break(fakepoint.Faults{})
			}
		})
	}
}

// TestRunOpensItsFolderAgain takes the sign-in away from a drive that runs, and gives it another one.
func TestRunOpensItsFolderAgain(t *testing.T) {
	for _, how := range []string{"reset", "logout", "somebody else"} {
		t.Run(how, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			file := p.secret()
			r, said, ends := p.begin(file, "--write", "Finance/Documents/Plans", "finance/doc")
			p.soon("the folder is open", func() bool { return p.open() != "" })
			switch how {
			case "reset":
				p.want(0, "", "reset", "--yes")
			case "logout":
				p.want(0, "", "logout")
			case "somebody else":
				p.fake.SignOut()
				p.fake.As("Alex Wilber", "alex@contoso.com")
			}
			if err := os.WriteFile(file, []byte("FedAuth="+p.fake.SignIn()), 0o600); err != nil {
				t.Fatal(err)
			}
			if how == "somebody else" {
				p.soon("the other one is signed in", func() bool { return strings.Contains(p.want(0, "", "status"), "alex@contoso.com") })
			}
			p.soon("the folder is open again", func() bool { return p.open() == "Finance/Documents/Plans" })
			p.soon("ready", p.ready)
			p.save("x.txt", "x\n")
			p.has("x.txt", "x\n")
			if how == "logout" {
				// It can all be over before the drive looks again.
				p.want(0, "", "logout")
				p.signIn()
				p.soon("the folder is open after a moment too", func() bool { return p.open() == "Finance/Documents/Plans" })
			}
			// Somebody who closes it wants it closed, also after the next sign-in.
			p.want(0, "is for reading only again", "write", "off")
			if how == "logout" {
				p.want(0, "", "logout")
				p.signIn()
			}
			time.Sleep(6 * time.Second)
			if open := p.open(); open != "" {
				t.Errorf("%s is open", open)
			}
			p.soon("ready without it", p.ready)
			_ = r.Process.Signal(syscall.SIGTERM)
			if !ends(20 * time.Second) {
				t.Errorf("it goes on: %s", said)
			}
		})
	}
}

// TestRunSaysNothingAboutDeleting starts a drive where somebody had opened its folder for deleting too. It cannot look the folder up yet, so
// what is in the settings counts.
func TestRunSaysNothingAboutDeleting(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	const its = "Finance/Documents/Plans"
	file := p.secret()
	r, said, ends := p.begin(file, "--write", its, "finance/doc")
	p.soon("its folder is open", func() bool { return p.open() == its })
	p.stop(r, said, ends)
	if all := p.settings(func(all map[string]any) { all["delete"] = all["write"] }); all["write"] == nil {
		t.Fatalf("nothing is open: %v", all)
	}
	// Without a sign-in nothing can be looked up that is not on this disk.
	p.want(0, "", "cache", "clear")
	p.fake.SignOut()
	r, said, ends = p.begin(file, "--write", its, "finance/doc")
	// The start takes this away, and it comes back when the folder has been found.
	p.soon("it has started", func() bool { return p.settings(nil)["own"] == nil })
	p.soon("it is up", func() bool { _, code := p.run("status", "--up"); return code == 0 })
	p.is("before it is found", its+" save")
	if all := p.settings(nil); all["own"] != nil || all["delete"] != nil {
		t.Errorf("for deleting %v, and its own is %v: %s", all["delete"], all["own"], said)
	}
	p.secret()
	p.soon("it is found", func() bool { return p.settings(nil)["own"] != nil })
	p.is("after it is found", its+" save")
	p.stop(r, said, ends)
}

// TestALibraryThatIsNotThere names three libraries, one of which nobody has.
func TestALibraryThatIsNotThere(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.want(2, "--none leaves all out", "run", "--none", "--write", "Finance/Documents/Plans")
	r, said, ends := p.begin(p.secret(), "--write", "Finance/Documents/Plans", "finance/doc", "no-such-library")
	p.soon("the folder is open", func() bool { return p.open() == "Finance/Documents/Plans" })
	if p.ready() {
		t.Error("it says that it is ready")
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Errorf("it goes on: %s", said)
	}

	// And a folder that is not there is something that is missing.
	r, _, ends = p.begin(p.secret(), "--write", "Finance/Documents/Nowhere", "finance/doc")
	p.soon("the library is on", func() bool { return p.on() != "" })
	time.Sleep(2 * time.Second)
	if out, code := p.run("status", "--ready"); code == 0 || !strings.Contains(out, "Finance/Documents/Nowhere for changes") {
		t.Errorf("%d %s", code, out)
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	ends(20 * time.Second)
}

// TestALibraryThatIsNotNamedAnyMore starts a drive with other libraries than the last time.
func TestALibraryThatIsNotNamedAnyMore(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	file := p.secret()
	r, said, ends := p.begin(file, "--write", "Finance/Documents/Plans", "finance/doc", "design/assets")
	p.soon("the folder is open", func() bool { return p.open() != "" })
	p.waits("b.txt", "two\n")
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Fatalf("it goes on: %s", said)
	}
	r, said, ends = p.begin(file, "design/assets")
	p.soon("ready", p.ready)
	if got := p.rescued("b.txt"); got != "two\n" {
		t.Errorf("%q is where people look for it: %s", got, said)
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	ends(20 * time.Second)
}

// TestAnotherFolderThanTheLastTime starts a drive with a link that leads to no folder, after it had one open.
func TestAnotherFolderThanTheLastTime(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	file, link := p.secret(), p.host+"/:f:/s/finance/EhT0cAbc?e=abc"
	for _, folder := range []string{"Finance/Documents/Plans", link} {
		p.fake.Share(plans)
		r, said, ends := p.begin(file, "--write", folder, "finance/doc")
		p.soon("the folder is open", func() bool { return p.open() == "Finance/Documents/Plans" })
		p.waits("one.txt", "one\n")
		p.stop(r, said, ends)

		p.fake.Share("")
		r, said, ends = p.begin(file, "--write", link+"2", "finance/doc")
		p.soon("the library is on", func() bool { return p.on() != "" })
		time.Sleep(2 * time.Second)
		if open := p.open(); open != "" || p.ready() {
			t.Errorf("after %s, %q is open, and ready is %v", folder, open, p.ready())
		}
		if got := p.rescued("one.txt"); got != "one\n" {
			t.Errorf("after %s, %q is where people look for it: %s", folder, got, said)
		}
		p.stop(r, said, ends)
		p.fake.Break(fakepoint.Faults{})
		if err := os.RemoveAll(filepath.Join(p.home, "spoondrive-unsent")); err != nil {
			t.Fatal(err)
		}
	}

	// There is room again, and what waited in the old one is not put aside.
	p.fake.Folder("/sites/finance/Shared Documents/Other")
	r, said, ends := p.begin(file, "--write", "Finance/Documents/Plans", "finance/doc")
	p.soon("the folder is open", func() bool { return p.open() == "Finance/Documents/Plans" })
	p.waits("three.txt", "three\n")
	p.stop(r, said, ends)
	p.fake.Break(fakepoint.Faults{})
	r, said, ends = p.begin(file, "--write", "Finance/Documents/Other", "finance/doc")
	p.soon("the other folder is open", func() bool { return p.open() == "Finance/Documents/Other" })
	if got, _ := p.fake.Has(plans + "/three.txt"); string(got) != "three\n" || p.rescued("three.txt") != "" {
		t.Errorf("the server has %q, and %q was put aside: %s", got, p.rescued("three.txt"), said)
	}
	p.stop(r, said, ends)

	// A name that nobody finds is a reason to close the old folder too, once nobody can have moved it there a moment ago.
	r, said, ends = p.begin(file, "--write", "Finance/Documents/Plans", "finance/doc")
	p.soon("the folder is open", func() bool { return p.open() == "Finance/Documents/Plans" })
	p.waits("two.txt", "two\n")
	p.stop(r, said, ends)
	r, said, ends = p.begin(file, "--write", "Finance/Documents/Planz", "finance/doc")
	p.soon("the library is on", func() bool { return p.on() != "" })
	p.within(time.Minute, "nothing is open", func() bool { return p.open() == "" })
	p.soon("what waited is put aside", func() bool { return p.rescued("two.txt") == "two\n" })
	if p.ready() {
		t.Error("it says that it is ready")
	}
	p.stop(r, said, ends)
}

// TestTheFolderOfAContainerIsDeleted starts a drive again after somebody has deleted its folder while a file waited there. It waits on, and goes out when
// the folder is back.
func TestTheFolderOfAContainerIsDeleted(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	p.fake.Folder(plans)
	file := p.secret()
	r, said, ends := p.begin(file, "--write", its, "finance/doc")
	p.soon("the folder is open", func() bool { return p.open() == its })
	p.waits("one.txt", "one\n")
	p.stop(r, said, ends)
	p.fake.Break(fakepoint.Faults{})
	if !p.fake.Recycle(plans) {
		t.Fatal("nobody can delete the folder")
	}
	r, said, ends = p.begin(file, "--write", its, "finance/doc")
	p.soon("the library is on", func() bool { return p.on() != "" })
	// That is longer than it takes until the folder of another command is closed.
	time.Sleep(40 * time.Second)
	if open, got := p.open(), p.rescued("one.txt"); open != its || got != "" {
		t.Errorf("%q is open, and %q was put aside: %s", open, got, said)
	}
	p.fake.Folder(plans)
	// By itself this is tried again within 10 minutes.
	p.want(0, "", "send")
	if got, _ := p.fake.Has(plans + "/one.txt"); string(got) != "one\n" {
		t.Errorf("the server has %q", got)
	}
	p.within(time.Minute, "it is ready", p.ready)
	p.stop(r, said, ends)
}

// TestAFolderThatIsOnByItself has a folder on in the place of its library, and opens it by the same address.
func TestAFolderThatIsOnByItself(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	at := p.host + "/sites/finance/Shared%20Documents/Plans"
	r, said, ends := p.begin(p.secret(), "--write", at, at)
	p.soon("ready", p.ready)
	if open := p.open(); open != "Finance/Plans" {
		t.Errorf("%q is open: %s", open, said)
	}
	p.want(0, "Plans is for reading only again", "write", "off", at)
	p.want(0, "can now save in ~/SharePoint/Finance/Plans\n", "write", "on", p.host+"/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id="+url.QueryEscape(plans))
	p.want(0, "Plans is for reading only again", "write", "off")
	if out, code := p.run("write", "on", p.host+"/sites/finance/Shared%20Documents"); code == 0 || p.open() != "" {
		t.Errorf("%d %s", code, out)
	}
	p.stop(r, said, ends)
}

// TestANameLikeThoseOfPrograms saves a file under a name that Excel could have given it.
func TestANameLikeThoseOfPrograms(t *testing.T) {
	p := newWriter(t)
	p.save("00012345", "a person\n")
	if all := p.unsent(); len(all) != 1 || all[0].Why == "" {
		t.Errorf("%+v", all)
	}
	p.want(0, "waits 10 minutes, because programs use such names", "status")
	p.want(1, "00012345: waits 10 minutes", "send", "--wait", "2")
	p.want(1, "1 file is not on SharePoint yet", "write", "off")
	p.want(0, "SharePoint has everything", "send")
	p.has("00012345", "a person\n")
}

// TestAddressesOfFolders opens folders by addresses, some of which have lost what says which folder it is.
func TestAddressesOfFolders(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder("/sites/finance/Shared Documents/100% done")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	page := p.host + "/sites/finance/Shared%20Documents/Forms/AllItems.aspx"
	id := "id=" + url.QueryEscape(plans)
	p.fake.Share(plans)
	for _, address := range []string{page + "?" + id + "&viewid=abc", page + "?FolderCTID=0x0120&" + id, p.host + "/:f:/s/finance/EhT0cAbc?e=abc"} {
		p.want(0, "can now save in ~/SharePoint/Finance/Documents/Plans\n", "write", "on", address)
		p.want(0, "Plans is for reading only again", "write", "off", address)
	}
	p.want(0, "can now save in ~/SharePoint/Finance/Documents/100% done\n", "write", "on", p.host+"/sites/finance/Shared%20Documents/100%25%20done")
	p.want(0, "is for reading only again", "write", "off")
	for _, address := range []string{page + "?FolderCTID=0x0120", page, page + "?id=" + plans + "/100% done", page + "?id=" + plans + ";%20new", p.host + "/sites/finance/Shared%20Documents"} {
		if out, code := p.run("write", "on", address); code == 0 || strings.Contains(out, "can now save") {
			t.Errorf("%s: %s", address, out)
		}
		if open := p.open(); open != "" {
			t.Fatalf("%s opened %s", address, open)
		}
	}
	p.want(1, "Try: spoondrive write on Finance/Documents\n", "write", "on", p.host+"/sites/finance/Shared%20Documents")
}

// TestOpeningAFolderOfADriveThatHangs asks a drive that is there and does not answer.
func TestOpeningAFolderOfADriveThatHangs(t *testing.T) {
	p := newWriter(t)
	pids := p.services()
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGSTOP)
	}
	began := time.Now()
	out, code := p.run("write", "on", "Finance/Documents/Quarter 4")
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGCONT)
	}
	if took := time.Since(began); code == 0 || took > 25*time.Second || !strings.Contains(out, "does not answer") {
		t.Errorf("%d after %s: %s", code, took, out)
	}
}

// view starts a program with its own view of the system, as each container and many services are. It gets a copy of the folder, and the
// kernel does not let go of the drive before that program ends.
func (p *person) view() {
	p.Helper()
	c := exec.Command("sleep", "120")
	c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
	if os.Geteuid() != 0 {
		c.SysProcAttr.Cloneflags |= syscall.CLONE_NEWUSER
	}
	if err := c.Start(); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		p.Skipf("no program here can have its own view of the system: %v", err)
	} else if err != nil {
		p.Fatal(err)
	}
	p.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	if data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", c.Process.Pid)); !strings.Contains(string(data), p.home+"/SharePoint ") {
		p.Fatal("the other program has no copy of the folder")
	}
}

// TestDownWhileAnotherViewHasTheFolder takes the drive down in each way there is, and up again.
func TestDownWhileAnotherViewHasTheFolder(t *testing.T) {
	for _, way := range []string{"down", "down --now", "the system ends it"} {
		t.Run(way, func(t *testing.T) {
			p := newPerson(t)
			p.signIn()
			p.want(0, "is on", "on", "finance/doc")
			p.view()
			began := time.Now()
			if way == "the system ends it" {
				_ = syscall.Kill(p.services()[0], syscall.SIGTERM)
				p.soon("it is gone", func() bool { return len(p.services()) == 0 })
			} else {
				p.want(0, "The drive is down", strings.Fields(way)...)
			}
			// It waits a second for the kernel, and a busy computer needs a few for the rest.
			if took := time.Since(began); took > 10*time.Second {
				t.Errorf("it took %s", took)
			}
			p.want(0, "The drive is up", "up")
			p.soon("the library is there", func() bool { return p.on() == "Finance/Documents" })
		})
	}
}

// TestNoPlaceForWhatIsNotSent closes a folder while what waits in it cannot be put anywhere.
func TestNoPlaceForWhatIsNotSent(t *testing.T) {
	for _, down := range []bool{false, true} {
		t.Run(map[bool]string{true: "down", false: "up"}[down], func(t *testing.T) {
			p := newWriter(t)
			p.waits("mine.txt", "mine\n")
			at := filepath.Join(p.home, "spoondrive-unsent")
			if err := os.WriteFile(at, []byte("a file with that name"), 0o600); err != nil {
				t.Fatal(err)
			}
			if down {
				p.want(0, "1 change is not on SharePoint yet", "down")
			}
			out := p.want(1, "could not be put into ~/spoondrive-unsent", "off", "--now", "finance/doc")
			if strings.Contains(out, "is on this computer now") || !strings.Contains(out, "still on this computer") {
				t.Errorf("%s", out)
			}
			p.want(0, "mine.txt", "status")
			if all := p.unsent(); len(all) != 1 || all[0].Path != "Finance/Documents/Plans/mine.txt" || all[0].State != drive.Refused {
				t.Errorf("%+v", all)
			}
			p.fake.Break(fakepoint.Faults{})
			if !down {
				began := time.Now()
				if p.want(1, "could not be put into", "send"); time.Since(began) > 10*time.Second {
					t.Errorf("nothing can become of it, and send waits for %v", time.Since(began))
				}
			}
			// Once there is a place for it, that is where it goes.
			if err := os.Remove(at); err != nil {
				t.Fatal(err)
			}
			if down {
				p.want(0, "", "up")
			} else {
				p.want(0, "1 file is on this computer now", "send")
			}
			p.soon("it is where people find it", func() bool { return p.rescued("mine.txt") == "mine\n" })
			if _, there := p.fake.Has(plans + "/mine.txt"); there {
				t.Error("it is on the server")
			}
		})
	}
}

// TestStillNoPlaceAfterAnotherStart ends the drive while a file has no place to go. The next one names it too, and send moves it once
// there is one.
func TestStillNoPlaceAfterAnotherStart(t *testing.T) {
	for _, command := range []string{"off", "logout"} {
		t.Run(command, func(t *testing.T) {
			p := newWriter(t)
			p.waits("mine.txt", "mine\n")
			at := filepath.Join(p.home, "spoondrive-unsent")
			if err := os.WriteFile(at, []byte("a file with that name"), 0o600); err != nil {
				t.Fatal(err)
			}
			if command == "off" {
				p.want(1, "could not be put into", "off", "--now", "finance/doc")
			} else {
				p.want(1, "could not be put into", "logout", "--now")
			}
			p.want(0, "", "down")
			p.want(0, "mine.txt", "status")
			// After a logout it says that nobody is signed in.
			p.run("up")
			p.want(0, "mine.txt", "status")
			if all := p.unsent(); len(all) != 1 || all[0].Path != "Finance/Documents/Plans/mine.txt" || all[0].State != drive.Refused {
				t.Errorf("%+v", all)
			}
			p.fake.Break(fakepoint.Faults{})
			p.want(1, "could not be put into", "send")
			if err := os.Remove(at); err != nil {
				t.Fatal(err)
			}
			p.want(0, "1 file is on this computer now", "send")
			if got, all := p.rescued("mine.txt"), p.unsent(); got != "mine\n" || len(all) != 0 {
				t.Errorf("it has %q, and %+v waits", got, all)
			}
			if _, there := p.fake.Has(plans + "/mine.txt"); there {
				t.Error("it is on the server")
			}
		})
	}
}

// TestWhatSomebodyChoseStays has a drive that was started with a folder, and somebody opens and closes others with the commands. That
// counts until the next start, and nothing opens or closes by itself.
func TestWhatSomebodyChoseStays(t *testing.T) {
	const its, other = "Finance/Documents/Plans", "Finance/Documents/Other"
	for _, one := range []struct {
		commands [][]string
		want     string
	}{
		{[][]string{{"on", other}, {"off", its}}, other},
		{[][]string{{"off"}, {"on", other}}, other},
		{[][]string{{"off"}}, ""},
		{[][]string{{"on", other}}, other + "|" + its},
		{[][]string{{"on", "Finance/Documents"}}, "Finance/Documents"},
	} {
		t.Run(fmt.Sprint(one.commands), func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			p.fake.Folder(strings.TrimSuffix(plans, "Plans") + "Other")
			r, said, ends := p.begin(p.secret(), "--write", its, "finance/doc")
			p.soon("its folder is open", func() bool { return p.open() == its })
			for _, c := range one.commands {
				p.want(0, "", append([]string{"write"}, c...)...)
			}
			// It looks every 5 seconds.
			for end := time.Now().Add(7 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
				if open := p.open(); open != one.want {
					t.Fatalf("%q is open, want %q: %s", open, one.want, said)
				}
			}
			p.stop(r, said, ends)
			// The next one has its folder again.
			r, said, ends = p.begin(p.secret(), "--write", its, "finance/doc")
			p.soon("its folder is open again", func() bool { return strings.Contains(p.open(), its) || p.open() == "Finance/Documents" })
			p.stop(r, said, ends)
		})
	}
}

// TestWhatSomebodyChoseGoesWithTheSignIn has a drive with a folder of its own, and somebody opens another one. When the sign-in goes, both
// are closed. After the next one the drive has its own again, and does not say that it is ready before that.
func TestWhatSomebodyChoseGoesWithTheSignIn(t *testing.T) {
	const its, other = "Finance/Documents/Plans", "Finance/Documents/Other"
	for _, how := range []string{"logout", "somebody else", "logout after closing and opening it"} {
		t.Run(how, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			p.fake.Folder(strings.TrimSuffix(plans, "Plans") + "Other")
			file := p.secret()
			r, said, ends := p.begin(file, "--write", its, "finance/doc")
			p.soon("its folder is open", func() bool { return p.open() == its })
			p.want(0, "can now save", "write", "on", other)
			if how == "logout after closing and opening it" {
				p.want(0, "for reading only", "write", "off", its)
				p.want(0, "can now save", "write", "on", its)
			}
			if how != "somebody else" {
				p.want(0, "", "logout")
				p.signIn()
			} else {
				p.fake.SignOut()
				p.fake.As("Alex Wilber", "alex@contoso.com")
				if err := os.WriteFile(file, []byte("FedAuth="+p.fake.SignIn()), 0o600); err != nil {
					t.Fatal(err)
				}
				p.soon("the other one is signed in", func() bool { return strings.Contains(p.want(0, "", "status"), "alex@contoso.com") })
			}
			p.soon("its folder is open again", func() bool { return p.open() == its })
			p.soon("ready", p.ready)
			p.stop(r, said, ends)
		})
	}
}

// TestAnEditorBeforeWriteOn has a file on the screen before somebody opens its folder for changes. Somebody elsewhere saves it, and then
// the editor does too.
func TestAnEditorBeforeWriteOn(t *testing.T) {
	anEditorSaves(t, func(p *person) {})
}

// TestAnEditorAndAnEmptyCache is the same, and in between somebody stops the drive and deletes the copies on this disk. What the editor has on the screen
// is no copy of a file.
func TestAnEditorAndAnEmptyCache(t *testing.T) {
	anEditorSaves(t, func(p *person) {
		p.want(0, "", "down")
		p.want(0, "of copies from this disk", "cache", "clear")
		p.want(0, "", "up")
	})
}

// anEditorSaves has both versions be there in the end. between comes after the editor has read, and before the other one saves.
func anEditorSaves(t *testing.T, between func(*person)) {
	p := newPerson(t)
	p.fake.Put(plans+"/Plan.txt", fakepoint.File{Data: []byte("the old plan"), Modified: time.Now().Add(-time.Hour)})
	p.signIn()
	p.want(0, "", "on", "finance/doc")
	editor := exec.CommandContext(t.Context(), "perl", "-e", `$| = 1; open(F, "<", $ARGV[0]) or die $!; $text = <F>; close F; print "read\n"; <STDIN>;
		open(F, ">", $ARGV[0]) or die $!; print F "$text, mine"; close F or die $!; print "saved\n"`, p.file("Finance/Documents/Plans/Plan.txt"))
	in, err := editor.StdinPipe()
	out, oerr := editor.StdoutPipe()
	if err := errors.Join(err, oerr, editor.Start()); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = editor.Wait() }()
	answers := bufio.NewScanner(out)
	if answers.Scan(); answers.Text() != "read" {
		t.Fatalf("the editor says %q", answers.Text())
	}
	p.want(0, "can now save", "write", "on", "Finance/Documents/Plans")
	between(p)
	p.fake.Put(plans+"/Plan.txt", fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
	// For half a minute after it was asked, nobody asks the server again.
	p.within(45*time.Second, "the new version is here", func() bool {
		data, _ := os.ReadFile(p.file("Finance/Documents/Plans/Plan.txt"))
		return string(data) == "theirs"
	})
	fmt.Fprintln(in)
	if answers.Scan(); answers.Text() != "saved" {
		t.Fatalf("the editor says %q", answers.Text())
	}
	p.want(0, "", "send")
	var all []string
	for _, at := range p.fake.Names(plans) {
		if f, there := p.fake.Has(at); there {
			all = append(all, string(f))
		}
	}
	slices.Sort(all)
	if !slices.Equal(all, []string{"the old plan, mine", "theirs"}) {
		t.Errorf("SharePoint has %q", all)
	}
}

// TestFilesThatWereMovedAreNamed looks what programs hear, and somebody else who signs in.
func TestFilesThatWereMovedAreNamed(t *testing.T) {
	p := newWriter(t)
	p.waits("mine.txt", "mine\n")
	out := p.want(0, "1 file is on this computer now", "write", "off", "--now", "--json")
	if !strings.Contains(out, "[]") {
		t.Errorf("%s", out)
	}
	p.want(0, "can now save", "write", "on", "finance/documents/plans")
	p.waits("next.txt", "next\n")
	p.fake.SignOut()
	p.fake.As("Alex Wilber", "alex@contoso.com")
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	said, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(said), "1 file is on this computer now") || p.rescued("next.txt") != "next\n" {
		t.Errorf("%v: %s", err, said)
	}
}

// TestAFileThatIsStillOpen asks to send a file that a program has not closed yet.
func TestAFileThatIsStillOpen(t *testing.T) {
	p := newWriter(t)
	// A program of its own: this one starts others, and with each of them all that is open here is closed once. A shell does so after
	// every line.
	other := p.command()
	other.Path, other.Args = "/usr/bin/perl", []string{"perl", "-e", `open(F, ">", $ARGV[0]) or die; syswrite(F, "half"); <STDIN>`, p.file("Finance/Documents/Plans/half.txt")}
	in, err := other.StdinPipe()
	if err == nil {
		err = other.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	p.soon("something is in it", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Size == 4 })
	p.want(1, "Plans/half.txt: a program still has it open", "send", "--wait", "1")
	// This one does not wait for as long as it could: the program may go on for hours.
	began := time.Now()
	p.want(1, "Plans/half.txt: a program still has it open", "send")
	if took := time.Since(began); took < 10*time.Second || took > 25*time.Second {
		t.Errorf("it waited %s for the program", took)
	}
	p.want(1, "Plans/half.txt: a program still has it open", "write", "off")
	p.want(0, "a program has it open", "status")
	// It closes the file while somebody waits for that.
	time.AfterFunc(2*time.Second, func() { in.Close() })
	p.want(0, "SharePoint has everything", "send")
	_ = other.Wait()
	p.want(0, "is for reading only again", "write", "off")
}
