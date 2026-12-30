//go:build !windows

package commands

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// plans is the folder that these tests open for changes, on the server.
const plans = "/sites/finance/Shared Documents/Plans"

// newWriter is somebody with a folder that is open for changes.
func newWriter(t *testing.T, there ...string) *person {
	t.Helper()
	p := newPerson(t)
	p.fake.Folder(plans)
	for _, name := range there {
		if folder, is := strings.CutSuffix(name, "/"); is {
			p.fake.Folder(plans + "/" + folder)
			continue
		}
		p.fake.Put(plans+"/"+name, fakepoint.File{Data: []byte("theirs\n")})
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "Programs can now save in ~/SharePoint/Finance/Documents/Plans", "write", "on", "finance/documents/plans")
	return p
}

// save writes a file in the folder that is open, as a program does.
func (p *person) save(name, text string) {
	p.Helper()
	if err := os.WriteFile(p.file("Finance/Documents/Plans/"+name), []byte(text), 0o600); err != nil {
		p.Fatal(err)
	}
}

// has waits until a file in the folder that is open is on the server.
func (p *person) has(name, text string) {
	p.Helper()
	p.soon(name+" is on the server", func() bool {
		data, _ := p.fake.Has(plans + "/" + name)
		return string(data) == text
	})
}

// only makes sure that nothing on the server was changed outside of the folder that is open.
func (p *person) only() {
	p.Helper()
	for _, at := range p.fake.Changed() {
		if !strings.HasPrefix(at, plans+"/") {
			p.Errorf("%s was changed", at)
		}
	}
}

// unsent returns what the status says is not on the server yet.
func (p *person) unsent() []drive.Change {
	p.Helper()
	return p.status().Unsent()
}

// rescued returns a file that did not get to the server, from where people find it.
func (p *person) rescued(name string) string {
	data, _ := os.ReadFile(filepath.Join(p.home, "spoondrive-unsent/Finance/Documents/Plans", name))
	return string(data)
}

func TestWriting(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.want(0, "for reading only", "write")
	p.want(3, "nobody is signed in", "write", "on", "Finance/Documents/Plans")
	p.want(2, "needs a folder", "write", "on")
	for _, empty := range []string{"", " ", "/"} {
		p.want(2, "is empty", "write", "on", empty)
		p.want(2, "is empty", "write", "off", empty)
	}
	p.want(2, "only on and off", "write", "Finance/Documents/Plans")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	refused := func(name string) {
		t.Helper()
		if err := os.WriteFile(p.file(name), []byte("x"), 0o600); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused("Finance/Documents/Plans/a.txt")
	if out, code := p.run("write", "on", "Finance/Documents/Nowhere"); code == 0 {
		t.Errorf("a folder that is not there: %s", out)
	}
	if out, code := p.run("write", "on", "Finance/Documents/Notes.txt"); code == 0 {
		t.Errorf("a file: %s", out)
	}
	// A part of a name is enough everywhere else. Here it would open more than somebody meant.
	for _, part := range []string{"Finance", "finance/doc", "documents", "finance/doc/plans", p.file("Finance")} {
		if out, code := p.run("write", "on", part); code == 0 || strings.Contains(out, "can now save") {
			t.Errorf("%s: %s", part, out)
		}
	}
	p.want(1, "Try: spoondrive write on Finance/Documents\n", "write", "on", "finance/doc")
	p.want(0, "for reading only", "write")

	// The name is written as SharePoint has it, however somebody types it, and needs no quotes.
	p.want(0, "Finance/Documents/Plans", "write", "on", "finance/documents/PLANS/")
	p.want(0, "Finance/Documents/Plans", "write", "on", p.file("Finance/Documents/Plans"))
	here := p.command("write", "on", ".")
	here.Dir = p.file("Finance/Documents/Plans")
	if out, err := here.CombinedOutput(); err != nil || !strings.Contains(string(out), "can now save in ~/SharePoint/Finance/Documents/Plans") {
		t.Errorf("from inside: %v %s", err, out)
	}
	if st := p.status(); len(st.Libraries) != 1 || strings.Join(st.Libraries[0].Write, "|") != "Finance/Documents/Plans" {
		t.Errorf("%+v", st.Libraries)
	}
	p.want(0, "Finance/Documents/Plans", "write")
	p.want(0, "Write", "status")

	p.save("a.txt", "one\n")
	p.has("a.txt", "one\n")
	p.save("a.txt", "two\n")
	p.want(0, "SharePoint has everything", "send")
	if data, _ := p.fake.Has(plans + "/a.txt"); string(data) != "two\n" {
		t.Errorf("after send: %q", data)
	}
	p.want(0, "nothing to send", "send")
	if err := os.MkdirAll(p.file("Finance/Documents/Plans/2027/May"), 0o700); err != nil {
		t.Error(err)
	}
	p.save("2027/May/회의록 #1 100%.txt", "안녕하세요\n")
	p.has("2027/May/회의록 #1 100%.txt", "안녕하세요\n")

	// Next to it, above it and in it, all that is on the server stays what it is.
	refused("Finance/Documents/b.txt")
	refused("Finance/Documents/Notes.txt")
	refused("Finance/b.txt")
	if err := os.Remove(p.file("Finance/Documents/Plans/a.txt")); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("deleting: %v", err)
	}

	// Another folder beside it, by its address and without quotes.
	p.want(0, "Quarter 4", "write", "on", p.host+"/sites/finance/Shared%20Documents/Quarter%204")
	p.want(0, "Quarter 3", "write", "on", "finance/documents/quarter", "3")
	p.want(1, "is called", "write", "off", "Finance/Documents/Nowhere")
	p.want(1, "2 folders match", "write", "off", "quarter")
	p.want(0, "Quarter 3 is for reading only again", "write", "off", "~/SharePoint/Finance/Documents/Quarter 3")
	p.want(0, "Quarter 4 is for reading only again", "write", "off", p.host+"/sites/finance/Shared%20Documents/Quarter%204")
	p.want(0, "Plans is for reading only again", "write", "off", p.file("Finance/Documents/Plans"))
	refused("Finance/Documents/Plans/c.txt")
	p.want(0, "Nothing is open", "write", "off")
	p.only()
	if _, err := os.Stat(p.home + "/spoondrive-unsent"); err == nil {
		t.Error("something was kept that is on the server")
	}
}

// TestTheWholeLibrary opens a library and not a folder in it.
// TestAnotherFileWithTheSameName: while a program works with a file, somebody deletes that or gives it another name, and puts a new one there. Both stay.
func TestAnotherFileWithTheSameName(t *testing.T) {
	p := newWriter(t, "Deleted.txt", "Renamed.txt")
	for _, name := range []string{"Deleted.txt", "Renamed.txt"} {
		if _, err := os.ReadFile(p.file("Finance/Documents/Plans/" + name)); err != nil {
			t.Fatal(err)
		}
	}
	if !p.fake.Recycle(plans+"/Deleted.txt") || !p.fake.Move(plans+"/Renamed.txt", plans+"/Old.txt") {
		t.Fatal("they are not there")
	}
	for _, name := range []string{"Deleted.txt", "Renamed.txt"} {
		p.fake.Put(plans+"/"+name, fakepoint.File{Data: []byte("a new one\n")})
		p.save(name, "mine\n")
	}
	p.soon("all is on the server", func() bool { return len(p.unsent()) == 0 })
	var mine, theirs int
	for _, name := range p.fake.Names(plans) {
		switch data, _ := p.fake.Has(name); string(data) {
		case "mine\n":
			mine++
		case "a new one\n":
			theirs++
		}
	}
	if mine != 2 || theirs != 2 {
		t.Errorf("%d from here and %d of the others: %q", mine, theirs, p.fake.Names(plans))
	}
	p.only()
}

func TestTheWholeLibrary(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "Programs can now save in ~/SharePoint/Finance/Documents\n", "write", "on", "finance/documents")
	if err := os.WriteFile(p.file("Finance/Documents/new.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(0, "SharePoint has everything", "send")
	if data, _ := p.fake.Has("/sites/finance/Shared Documents/new.txt"); string(data) != "new\n" {
		t.Errorf("%q", data)
	}
	p.want(0, "is for reading only again", "write", "off")
}

// TestNothingIsLostOnTheWay has files that SharePoint does not take yet, and goes through every command that would take
// their folder away.
func TestNothingIsLostOnTheWay(t *testing.T) {
	p := newWriter(t, "open.txt")
	p.fake.Lock(plans+"/open.txt", true)
	p.save("open.txt", "mine\n")
	p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why != "" })
	p.want(0, "NOT ON SHAREPOINT YET", "status")
	p.want(1, "Plans/open.txt: ", "send")
	for _, command := range [][]string{{"write", "off"}, {"write", "off", "Finance/Documents/Plans"}, {"off", "finance/doc"}, {"logout"}, {"logout", p.host}, {"reset", "--yes"}} {
		began := time.Now()
		out := p.want(1, "1 file is not on SharePoint yet", command...)
		if !strings.Contains(out, "open.txt") || strings.Contains(out, "Try:") || !strings.Contains(out, "~/spoondrive-unsent") {
			t.Errorf("%v: %s", command, out)
		}
		if took := time.Since(began); took > 15*time.Second {
			t.Errorf("%v took %s", command, took)
		}
	}
	st := p.status()
	if len(st.Accounts) != 1 || len(st.Libraries) != 1 || len(st.Libraries[0].Write) != 1 || len(st.Unsent()) != 1 {
		t.Fatalf("something was changed: %+v", st)
	}
	// One that does not have it is free to go.
	p.want(0, "is on", "on", "design/assets")
	p.want(0, "is off", "off", "design/assets")

	// A drive that is down says it as well, and goes on when it is up.
	p.want(0, "1 change is not on SharePoint yet", "down")
	if all := p.unsent(); len(all) != 1 || all[0].Path != "Finance/Documents/Plans/open.txt" {
		t.Errorf("while it is down: %+v", all)
	}
	p.want(1, "1 file is not on SharePoint yet", "write", "off")
	p.fake.Lock(plans+"/open.txt", false)
	p.want(0, "", "up")
	p.has("open.txt", "mine\n")
	p.want(0, "is for reading only again", "write", "off")
	p.only()
}

// TestUnsentIsKept closes folders with --now while something is not on the server, in every way there is.
func TestUnsentIsKept(t *testing.T) {
	for _, one := range []struct {
		name, says string
		command    []string
		down       bool
	}{
		{"write off", "is for reading only again", []string{"write", "off", "--now"}, false},
		{"write off while down", "is for reading only again", []string{"write", "off", "--now"}, true},
		{"off", "is off", []string{"off", "--now", "finance/doc"}, false},
		{"off while down", "is off", []string{"off", "--now", "finance/doc"}, true},
		{"logout", "Signed out", []string{"logout", "--now"}, false},
		{"logout while down", "Signed out", []string{"logout", "--now"}, true},
		{"reset", "as it was after the installation", []string{"reset", "--yes", "--now"}, false},
		{"reset while down", "as it was after the installation", []string{"reset", "--yes", "--now"}, true},
	} {
		t.Run(one.name, func(t *testing.T) {
			p := newWriter(t)
			p.fake.Break(fakepoint.Faults{Full: true})
			p.save("mine.txt", "mine\n")
			p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why != "" })
			if one.down {
				p.want(0, "1 change is not on SharePoint yet", "down")
			}
			out := p.want(0, one.says, one.command...)
			if !strings.Contains(out, "1 file is on this computer now") || !strings.Contains(out, "~/spoondrive-unsent") {
				t.Errorf("it does not say where the file is: %s", out)
			}
			if got := p.rescued("mine.txt"); got != "mine\n" {
				t.Errorf("%q is left of it", got)
			}
			if _, there := p.fake.Has(plans + "/mine.txt"); there {
				t.Error("it is on the server")
			}
			// The one that waits is there once only, and nothing sends it later.
			p.fake.Break(fakepoint.Faults{})
			if one.command[0] != "reset" {
				p.signIn()
			}
			if all := p.unsent(); len(all) != 0 {
				t.Errorf("%+v", all)
			}
			if left, _ := filepath.Glob(p.home + "/.local/state/spoondrive/outbox/*/*"); len(left) != 0 {
				t.Errorf("left behind: %q", left)
			}
			if n := len(p.status().Libraries); n > 0 && len(p.status().Libraries[0].Write) > 0 {
				t.Error("the folder is still open")
			}
		})
	}
}

// TestSomebodyElseDoesNotSendIt has another person sign in while something of the first one waits.
func TestSomebodyElseDoesNotSendIt(t *testing.T) {
	p := newWriter(t)
	p.fake.Break(fakepoint.Faults{Full: true})
	p.save("mine.txt", "mine\n")
	p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why != "" })
	p.fake.SignOut()
	p.fake.Break(fakepoint.Faults{})
	p.fake.As("Alex Wilber", "alex@contoso.com")
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "alex@contoso.com") {
		t.Fatalf("%v: %s", err, out)
	}
	if got := p.rescued("mine.txt"); got != "mine\n" {
		t.Errorf("%q is left of it", got)
	}
	p.want(0, "for reading only", "write")
	p.want(0, "nothing to send", "send")
	if all := p.fake.Changed(); len(all) != 0 {
		t.Errorf("sent in the name of somebody else: %q", all)
	}
}

// TestSignedOutWhileWriting saves after the sign-in ended, and everything goes with the next one.
func TestSignedOutWhileWriting(t *testing.T) {
	p := newWriter(t)
	p.want(0, "", "renew", "off")
	p.save("before.txt", "before\n")
	p.has("before.txt", "before\n")
	p.fake.SignOut()
	p.save("after.txt", "after\n")
	p.soon("it waits", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why == drive.ErrSignedOut.Error() })
	p.want(3, "spoondrive login", "send")
	p.want(1, "Plans/after.txt: signed out", "write", "off")
	p.signIn()
	p.has("after.txt", "after\n")
	p.want(0, "nothing to send", "send")
}

// TestKilledWhileWriting ends the service in the middle of it all, as a crash does.
func TestKilledWhileWriting(t *testing.T) {
	p := newWriter(t)
	p.fake.Break(fakepoint.Faults{Slow: 3 * time.Second})
	want := map[string]string{}
	for _, name := range []string{"one.txt", "two.txt", "three.txt", "four.txt", "five.txt"} {
		want[name] = strings.Repeat(name, 1000)
		p.save(name, want[name])
	}
	time.Sleep(2500 * time.Millisecond)
	for _, pid := range p.services() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	p.fake.Break(fakepoint.Faults{})
	p.want(0, "", "up")
	for name, text := range want {
		p.has(name, text)
	}
	p.want(0, "SharePoint", "status")
	if all := p.fake.Names(plans); len(all) != len(want) {
		t.Errorf("there is more than was saved: %q", all)
	}
	p.only()
}

// TestKilledWhileWritingOver has a program write over a file that SharePoint does not have yet, and the drive is killed in the middle.
func TestKilledWhileWritingOver(t *testing.T) {
	const first, second = "the first version, which is longer\n", "the second"
	// It is a process of its own, since the other tests start programs out of this one.
	t.Run("a program", func(t *testing.T) {
		killedWhileWritingOver(t, first, second, shell(t, `{ printf "the second"; exec sleep 60; } | tee "$1"`))
	})
	// The system closes the file in the other program, and that looks like the end of it.
	t.Run("a program that starts another one", func(t *testing.T) {
		killedWhileWritingOver(t, second, first, func(at string) (ends func()) {
			f, err := os.OpenFile(at, os.O_WRONLY|os.O_TRUNC, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString("the second"); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("true").Run(); err != nil {
				t.Fatal(err)
			}
			return func() { _ = f.Close() }
		})
	})
	// The shell closes the file before the command has written anything.
	t.Run("a shell", func(t *testing.T) {
		killedWhileWritingOver(t, first, second, shell(t, `{ printf "the second"; exec sleep 60; } > "$1"`))
	})
	// The first command closes it before the next one begins, and nobody knows whether there is more to come.
	t.Run("a shell with two commands", func(t *testing.T) {
		killedWhileWritingOver(t, second, first, shell(t, `{ /bin/echo -n "the second"; echo >&2; sleep 60; } > "$1"`))
	})
	t.Run("a program that is done", func(t *testing.T) {
		killedWhileWritingOver(t, second, "", shell(t, `/bin/echo -n "the second" > "$1"; echo >&2; sleep 60`))
	})
}

// shell has a shell write over a file, and returns once that is there. A line that has a command after the one that writes says on its standard
// error when the first one has ended.
func shell(t *testing.T, line string) func(at string) (ends func()) {
	return func(at string) (ends func()) {
		c := exec.Command("sh", "-c", line, "sh", at)
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		says, err := c.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if i, err := os.Stat(at); err == nil && i.Size() == int64(len("the second")) {
				break
			}
			if time.Now().After(until) {
				t.Fatal("the first command has written nothing")
			}
		}
		if strings.Contains(line, ">&2") {
			// On a busy computer the first command can take a while from its last byte to its end.
			if _, err := says.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
		}
		// The drive hears a moment later that a file was closed.
		time.Sleep(400 * time.Millisecond)
		return func() { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL); _ = c.Wait() }
	}
}

// killedWhileWritingOver has writes begin to write over a file. After that, name is in the file, and beside in one next to it.
func killedWhileWritingOver(t *testing.T, name, beside string, writes func(at string) (ends func())) {
	p := newWriter(t)
	p.fake.Break(fakepoint.Faults{Slow: 20 * time.Second})
	p.save("report.txt", "the first version, which is longer\n")
	ends := writes(p.file("Finance/Documents/Plans/report.txt"))
	for _, pid := range p.services() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	ends()
	p.fake.Break(fakepoint.Faults{})
	p.want(0, "", "up")
	p.has("report.txt", name)
	want := 1
	if beside != "" {
		want = 2
		p.soon("the other one is next to it", func() bool {
			return slices.ContainsFunc(p.fake.Names(plans), func(at string) bool {
				data, _ := p.fake.Has(at)
				return strings.HasPrefix(at, plans+"/report (recovered ") && string(data) == beside
			})
		})
	}
	if all := p.fake.Names(plans); len(all) != want {
		t.Errorf("there is something else: %q", all)
	}
	p.only()
}

// TestDownSendsFirst saves and stops the drive at once.
func TestDownSendsFirst(t *testing.T) {
	p := newWriter(t)
	p.save("last.txt", "last\n")
	p.want(0, "is down", "down")
	if data, _ := p.fake.Has(plans + "/last.txt"); string(data) != "last\n" {
		t.Errorf("%q", data)
	}
}

// TestWritingForPrograms does the same through JSON, the socket and MCP.
func TestWritingForPrograms(t *testing.T) {
	p := newWriter(t)
	p.want(0, "", "write", "off")
	c := p.connect()
	c.ask("initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "test", "version": "1"}})
	fault := object{}
	for _, empty := range []string{"", "  "} {
		for _, tool := range []string{"open_for_changes", "close_for_changes"} {
			if fault = (object{}); !c.call(&fault, tool, object{"folder": empty}) || fault["kind"] != "usage" {
				t.Errorf("%s with %q: %v", tool, empty, fault)
			}
		}
	}
	if fault = (object{}); !c.call(&fault, "open_for_changes", object{}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	var open []object
	if c.call(&open, "open_for_changes", object{"folder": "finance/documents/plans"}) || len(open) != 1 || open[0]["path"] != "Finance/Documents/Plans" || open[0]["folder"] != p.file("Finance/Documents/Plans") {
		t.Fatalf("%v", open)
	}
	p.save("a.txt", "one\n")
	var sent struct{ Unsent []object }
	if c.call(&sent, "send_changes", nil) || sent.Unsent == nil || len(sent.Unsent) != 0 {
		t.Errorf("%+v", sent)
	}
	p.has("a.txt", "one\n")

	// What does not get through is named, and nothing is closed over it.
	p.fake.Break(fakepoint.Faults{Full: true})
	p.save("b.txt", "two\n")
	if c.call(&sent, "send_changes", object{"wait_seconds": 10}) || len(sent.Unsent) != 1 || sent.Unsent[0]["path"] != "Finance/Documents/Plans/b.txt" || sent.Unsent[0]["why"] == "" {
		t.Errorf("%+v", sent)
	}
	if fault = (object{}); !c.call(&fault, "close_for_changes", nil) || fault["tool"] != nil || !strings.Contains(asText(fault), "Plans/b.txt") {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "turn_off", object{"names": []string{"finance/doc"}}) || fault["tool"] != nil {
		t.Errorf("%v", fault)
	}
	socket := p.status().Socket
	curl := func(into any, args ...string) {
		t.Helper()
		out, err := exec.Command("curl", append([]string{"-s", "--unix-socket", socket}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out, into); err != nil {
			t.Errorf("%v: %v: %s", args, err, out)
		}
	}
	var answer service.Sent
	if curl(&answer, "-X", "POST", "http://localhost/api/send?wait_seconds=5"); len(answer.Unsent) != 1 || answer.Unsent[0].Why == "" {
		t.Errorf("%+v", answer)
	}
	if fault = (object{}); true {
		if curl(&fault, "-X", "DELETE", "http://localhost/api/write?folder="); fault["kind"] != "usage" {
			t.Errorf("%v", fault)
		}
	}
	if c.call(&open, "close_for_changes", object{"now": true}) || len(open) != 0 || p.rescued("b.txt") != "two\n" || len(p.unsent()) != 0 {
		t.Errorf("%v, and %q is left", open, p.rescued("b.txt"))
	}
	if c.call(&open, "open_for_changes", object{"folder": p.file("Finance/Documents/Plans")}) || len(open) != 1 {
		t.Errorf("%v", open)
	}
	p.fake.Break(fakepoint.Faults{})
	p.save("c.txt", "three\n")
	if curl(&answer, "-X", "POST", "http://localhost/api/send"); len(answer.Unsent) != 0 {
		t.Errorf("%+v", answer)
	}
	if curl(&open, "-X", "DELETE", "http://localhost/api/write"); len(open) != 0 {
		t.Errorf("%v", open)
	}
	if curl(&open, "-d", "folder=finance/documents/plans", "http://localhost/api/write"); len(open) != 1 {
		t.Errorf("%v", open)
	}
	if out := p.want(0, `"path": "Finance/Documents/Plans"`, "write", "--json"); !strings.Contains(out, `"unsent": 0`) {
		t.Errorf("%s", out)
	}
	p.only()
}

// TestWritingInTheForeground starts the drive as a container does, with a folder that is open.
func TestWritingInTheForeground(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	file := p.secret()
	p.want(2, "--write is empty", "run", "--write", "")
	p.want(2, "is not a user", "run", "--owner", "minji")
	p.want(2, "is not a user", "run", "--owner", "")
	r, said, ends := p.begin(file, "--write", "finance/documents/plans", "finance/doc")
	p.soon("open", func() bool {
		var open []object
		out, _ := p.run("write", "--json")
		return json.Unmarshal([]byte(out), &open) == nil && len(open) == 1
	})
	p.save("a.txt", "one\n")
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Fatalf("it goes on: %s", said)
	}
	if data, _ := p.fake.Has(plans + "/a.txt"); string(data) != "one\n" {
		t.Errorf("%q: %s", data, said)
	}
	// Another folder the next time, and the first one is closed.
	r, said, ends = p.begin(file, "--write", "Finance/Documents/Quarter 4", "finance/doc")
	p.soon("the other one", func() bool {
		out, _ := p.run("write", "--json")
		return strings.Contains(out, "Quarter 4") && !strings.Contains(out, "Plans")
	})
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Fatalf("it goes on: %s", said)
	}
	p.only()

	// What waits for a folder that is open the next time too is sent then, whatever the case of its name.
	r, said, ends = p.begin(file, "--write", "Finance/Documents/Plans", "finance/doc")
	p.soon("open again", func() bool { out, _ := p.run("write", "--json"); return strings.Contains(out, "Plans") })
	p.fake.Break(fakepoint.Faults{Full: true})
	p.save("b.txt", "two\n")
	p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why != "" })
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Fatalf("it goes on: %s", said)
	}
	p.fake.Break(fakepoint.Faults{})
	r, said, ends = p.begin(file, "--write", p.host+"/sites/finance/Shared%20Documents/PLANS", "finance/doc")
	p.has("b.txt", "two\n")
	p.fake.Break(fakepoint.Faults{Full: true})
	p.save("c.txt", "three\n")
	p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 1 && all[0].Why != "" })
	_ = r.Process.Signal(syscall.SIGTERM)
	if !ends(20 * time.Second) {
		t.Fatalf("it goes on: %s", said)
	}
	// Without it, nothing is open any more, and what waited is where somebody finds it.
	p.fake.Break(fakepoint.Faults{})
	r, said, ends = p.begin(file, "finance/doc")
	p.soon("ready", p.ready)
	p.want(0, "for reading only", "write")
	if got := p.rescued("c.txt"); got != "three\n" {
		t.Errorf("%q is left of it: %s", got, said)
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	ends(20 * time.Second)
	if _, there := p.fake.Has(plans + "/c.txt"); there {
		t.Error("it was sent from a folder that is not open")
	}
}

// TestSomebodyHearsOfTrouble saves into a site without room and over a file of somebody else, away from any terminal.
func TestSomebodyHearsOfTrouble(t *testing.T) {
	p := newWriter(t)
	p.want(0, "", "down")
	// From here on there is a screen.
	folder := p.desk()
	p.want(0, "", "up")
	p.fake.Break(fakepoint.Faults{Full: true})
	p.save("a.txt", "one\n")
	p.soon("a notification", func() bool { return strings.Contains(told(folder, "notices"), "a.txt is not on SharePoint") })
	if said := told(folder, "notices"); !strings.Contains(said, "There is no room left for it on SharePoint. The file is safe on this computer") || strings.Count(said, "\n") != 1 {
		t.Errorf("%s", said)
	}
	if err := os.WriteFile(filepath.Join(folder, "press"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p.soon("the folder opens", func() bool { return told(folder, "opened") == p.file("Finance/Documents/Plans")+"\n" })
	// It does not speak again for a while, and the end does not wait for that.
	p.save("b.txt", "two\n")
	p.soon("it was tried", func() bool { all := p.unsent(); return len(all) == 2 && all[1].Why != "" })
	began := time.Now()
	p.want(0, "2 changes are not on SharePoint yet", "down")
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("the end took %s", took)
	}
	if said := told(folder, "notices"); strings.Count(said, "not on SharePoint") != 1 {
		t.Errorf("%s", said)
	}
}

// TestWhyNothingCanBeSaved has programs change something in a folder that is not open for that. They say "Permission denied", and the
// log says why, once for each folder and not for each file.
func TestWhyNothingCanBeSaved(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if err := os.WriteFile(p.file("Finance/Documents/.~lock.Notes.txt#"), nil, 0o600); err == nil {
		t.Fatal("it was saved")
	}
	if out, _ := p.run("log"); strings.Contains(out, "not open for changes") {
		t.Errorf("nobody asked for a file that a program makes for itself: %s", out)
	}
	for i := range 20 {
		if out, err := exec.Command("touch", p.file("Finance/Documents/New "+strconv.Itoa(i)+".txt")).CombinedOutput(); err == nil || !strings.Contains(string(out), "Permission denied") {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if err := exec.Command("sh", "-c", `echo x >> "$0"`, p.file("Finance/Documents/Quarter 3/Plan.txt")).Run(); err == nil {
		t.Fatal("it was saved")
	}
	out, _ := p.run("log")
	if n := strings.Count(out, "Finance/Documents: this folder is not open for changes, and touch wanted to change New 0.txt. To open it: spoondrive write on Finance/Documents\n"); n != 1 || strings.Contains(out, "New 1.txt") {
		t.Errorf("the log has it %d times: %s", n, out)
	}
}
