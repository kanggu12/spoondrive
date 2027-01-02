//go:build !windows

// Package commands runs the program as a person does, against a fake SharePoint. It mounts folders,
// deletes copies and kills services, so it runs only where nothing else can be hit:
//
//	scripts/throwaway.sh go test ./test/...
package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
)

var program string

func TestMain(m *testing.M) {
	if folder := os.Getenv("BROWSE"); folder != "" {
		browse(folder, os.Args[1:])
		return
	}
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		return
	}
	dir, err := os.MkdirTemp("", "spoondrive")
	if err != nil {
		panic(err)
	}
	program = filepath.Join(dir, "spoondrive")
	if out, err := exec.Command("go", "build", "-race", "-ldflags", "-X github.com/kanggu12/spoondrive/internal/version.Version=1.2.3", "-o", program, "../../cmd/spoondrive").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// person is somebody with a home folder and a SharePoint.
type person struct {
	*testing.T
	home string
	fake *fakepoint.Server
	web  *httptest.Server
	host string
	// more is added to what the commands find in their environment.
	more []string
	// way answers a request in the place of the server, if it is there and says that it has.
	way atomic.Pointer[func(http.ResponseWriter, *http.Request) bool]
}

func newPerson(t *testing.T) *person {
	t.Helper()
	// Each has a home of its own, and most of the time is spent waiting.
	t.Parallel()
	fake := fakepoint.New().Sample().Abroad()
	// The folder of a test has its name in it, and a socket has room for 107 letters.
	home, err := os.MkdirTemp("", "home")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	p := &person{T: t, home: home, fake: fake}
	p.web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f := p.way.Load(); f == nil || !(*f)(w, r) {
			fake.ServeHTTP(w, r)
		}
	}))
	p.host = p.web.URL
	t.Cleanup(func() {
		p.run("down", "--now")
		p.web.Close()
	})
	return p
}

func (p *person) command(args ...string) *exec.Cmd {
	c := exec.Command(program, args...)
	c.Env = []string{"HOME=" + p.home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "XDG_RUNTIME_DIR=" + p.home + "/run"}
	c.Env = append(c.Env, p.more...)
	return c
}

// run runs a command and returns all that it wrote, and what it ended with.
func (p *person) run(args ...string) (string, int) {
	out, err := p.command(args...).CombinedOutput()
	if err != nil {
		if e, ended := err.(*exec.ExitError); ended {
			return string(out), e.ExitCode()
		}
		p.Fatal(err)
	}
	return string(out), 0
}

// want runs a command that has to end in a way and say something.
func (p *person) want(code int, says string, args ...string) string {
	p.Helper()
	out, got := p.run(args...)
	if got != code || !strings.Contains(out, says) {
		p.Errorf("spoondrive %s ended with %d, want %d with %q in it:\n%s", strings.Join(args, " "), got, code, says, out)
	}
	return out
}

func (p *person) signIn() {
	p.Helper()
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("Cookie: FedAuth=" + p.fake.SignIn() + "\n")
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), fakepoint.Email) {
		p.Fatalf("%v: %s", err, out)
	}
}

func (p *person) status() (st service.Status) {
	p.Helper()
	out, code := p.run("status", "--json")
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != 0 {
		p.Fatalf("%d %v: %s", code, err, out)
	}
	return st
}

// soon waits until something is true.
func (p *person) soon(what string, is func() bool) {
	p.Helper()
	p.within(20*time.Second, what, is)
}

func (p *person) within(most time.Duration, what string, is func() bool) {
	p.Helper()
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if is() {
			return
		}
	}
	p.Errorf("not in %v: %s", most, what)
}

func (p *person) file(name string) string { return filepath.Join(p.home, "SharePoint", name) }

// services returns the processes that keep the drive of this person up.
func (p *person) services() (pids []int) {
	all, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range all {
		line, _ := os.ReadFile(f)
		env, _ := os.ReadFile(filepath.Join(filepath.Dir(f), "environ"))
		if string(line) == program+"\x00serve\x00" && bytes.Contains(env, []byte("HOME="+p.home+"\x00")) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(f)))
			pids = append(pids, pid)
		}
	}
	return pids
}

// alone waits until none of them is left. The drive is down when a service has let go of all that it had, and the process goes a moment
// after that, or a longer one on a computer that is busy.
func (p *person) alone() {
	p.Helper()
	p.within(5*time.Second, "the service is gone", func() bool { return len(p.services()) == 0 })
}

func TestFromNothingToAFile(t *testing.T) {
	p := newPerson(t)
	p.want(0, "spoondrive login")
	p.want(3, "nobody is signed in", "ls")
	p.want(3, "Try: spoondrive login", "on", "finance")
	p.signIn()
	p.want(0, "Finance/Documents", "ls")
	p.want(0, "Finance/Documents is on: ~/SharePoint/Finance/Documents", "on", "finance/doc")
	got, err := os.ReadFile(p.file("Finance/Documents/Notes.txt"))
	if err != nil || string(got) != "The budget is due on Friday.\n" {
		t.Errorf("%q %v", got, err)
	}
	// The same again changes nothing.
	p.want(0, "is on", "on", "finance/documents")
	if st := p.status(); len(st.Libraries) != 1 || st.Version != "1.2.3" || !st.Running {
		t.Errorf("%+v", st)
	}
	p.want(0, "is off", "off", "finance")
	p.want(0, "was not on", "off", "finance/doc")
	p.soon("the folder is empty", func() bool {
		e, err := os.ReadDir(p.file(""))
		return err == nil && len(e) == 0
	})
	p.want(0, "is down", "down")
	p.want(0, "down already", "down")
	p.alone()
	if n := p.fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests that change something", n)
	}
}

func TestEmptyNamesAreNeverAll(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc", "design/assets")
	for _, c := range []string{"on", "off"} {
		p.want(2, "needs the name", c)
		p.want(2, "is empty", c, "")
		p.want(2, "is empty", c, "finance/doc", " ")
		p.want(2, "is empty", c, "/")
	}
	p.want(2, "is empty", "open", "")
	p.want(2, "one path", "folder", "")
	// One wrong name leaves the others as they are, too.
	p.want(1, "nothing that is on", "off", "finance/doc", "nothing")
	if n := len(p.status().Libraries); n != 2 {
		t.Errorf("%d are on", n)
	}
}

func TestSignInRunsOutAndComesBack(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	// No browser is here, as on a server, and somebody who is signed in misses none.
	p.want(0, "No problems found", "doctor")
	p.fake.SignOut()
	if _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); err == nil || !strings.Contains(err.Error(), "key has expired") {
		t.Errorf("signed out: %v", err)
	}
	// What was read stays readable, and the status says what to do.
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Errorf("a copy: %v", err)
	}
	p.want(0, "Next: spoondrive login", "status")
	p.want(1, "signed out", "doctor")
	p.want(3, "signed out", "on", "finance/reports")

	// A program waits in the middle of a file and goes on after the sign-in.
	read := make(chan error, 1)
	go func() {
		_, err := os.ReadFile(p.file("Finance/Documents/2026 budget.xlsx"))
		read <- err
	}()
	time.Sleep(time.Second)
	p.signIn()
	select {
	case err := <-read:
		if err != nil {
			t.Errorf("the waiting program: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the program still waits")
	}
	if st := p.status(); st.Accounts[0].State != service.Good {
		t.Errorf("%+v", st.Accounts)
	}
}

func TestNetworkGoesAndComesBack(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "design/assets", "finance/doc")
	want, err := os.ReadFile(p.file("Finance/Documents/Quarter 3/보고서 최종.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	at := p.web.Listener.Addr().String()
	p.web.CloseClientConnections()
	p.web.Close()
	read := make(chan int, 1)
	go func() {
		got, _ := os.ReadFile(p.file("Design/Assets/film.mp4"))
		read <- len(got)
	}()
	p.soon("the status says that there is no answer", func() bool { return p.status().Accounts[0].State == service.Offline })
	p.want(0, "does not answer. Files on this disk still open", "status")
	if got, err := os.ReadFile(p.file("Finance/Documents/Quarter 3/보고서 최종.pdf")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("a file that was read before: %v", err)
	}
	// The same server at the same place.
	l, err := net.Listen("tcp", at)
	if err != nil {
		t.Fatal(err)
	}
	p.web = &httptest.Server{Listener: l, Config: &http.Server{Handler: p.fake}}
	p.web.Start()
	select {
	case n := <-read:
		if n != 240<<20 {
			t.Errorf("the waiting program got %d bytes", n)
		}
	case <-time.After(30 * time.Second):
		t.Error("the program still waits")
	}
	p.soon("all is well", func() bool { return p.status().Accounts[0].State == service.Good })
}

func TestServiceIsKilled(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	pids := p.services()
	if len(pids) != 1 {
		t.Fatalf("%v", pids)
	}
	if err := syscall.Kill(pids[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	p.soon("the folder is dead", func() bool { _, err := os.ReadDir(p.file("")); return err != nil })
	p.want(0, "the drive is down", "status")
	p.want(0, "is up", "up")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Errorf("after coming back: %v", err)
	}
	// The other way out leaves no dead folder behind.
	if err := syscall.Kill(p.services()[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	p.soon("the folder is dead", func() bool { _, err := os.ReadDir(p.file("")); return err != nil })
	p.want(0, "The drive is down.", "down")
	if left, err := os.ReadDir(p.file("")); err != nil || len(left) != 0 {
		t.Errorf("after down: %v %v", left, err)
	}
}

func TestServiceHangs(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	for _, way := range []struct{ says, command string }{{"did not answer and is restarted", "up"}, {"The drive is down.", "down --now"}} {
		if err := syscall.Kill(p.services()[0], syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		if way.command == "up" {
			// What can take minutes ends as well.
			began := time.Now()
			if p.want(1, "the drive does not answer\nTry: spoondrive up\n", "find", "budget"); time.Since(began) > time.Minute {
				t.Errorf("that took %s", time.Since(began))
			}
		}
		p.want(0, way.says, strings.Fields(way.command)...)
	}
	if left, err := os.ReadDir(p.file("")); err != nil || len(left) != 0 {
		t.Errorf("after down: %v %v", left, err)
	}
	p.alone()
}

func TestLogoutLeavesNothing(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	state, copies := p.home+"/.local/state/spoondrive", p.home+"/.cache/spoondrive/copies"
	// The part of the file, and the listing of its folder.
	p.soon("the copies", func() bool { all, _ := filepath.Glob(copies + "/*/*"); return len(all) == 2 })
	p.want(0, "is down", "down")
	// The copies are on a larger disk by now, the settings were deleted, and a program was killed
	// while it wrote.
	if err := errors.Join(os.Rename(copies, p.home+"/large"), os.Symlink("../../large", copies), os.Remove(p.home+"/.config/spoondrive/config.json"),
		os.WriteFile(state+"/.new-1", []byte("FedAuth"), 0o600), os.WriteFile(copies+"/00-is-mine", nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	p.want(0, "of copies from this disk", "logout")
	data, err := os.ReadFile(state + "/sessions.json")
	if err != nil || bytes.Contains(data, []byte("FedAuth")) {
		t.Errorf("the sign-ins: %s %v", data, err)
	}
	if left, _ := filepath.Glob(p.home + "/large/*/*"); len(left) != 0 {
		t.Errorf("copies: %q", left)
	}
	if _, err := os.Stat(state + "/.new-1"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what was never finished: %v", err)
	}
	if _, err := os.Stat(copies + "/00-is-mine"); err != nil {
		t.Errorf("a file of somebody else: %v", err)
	}
	p.want(0, "Nobody is signed in.", "logout")
}

func TestPasteAtATerminal(t *testing.T) {
	p := newPerson(t)
	line := "Cookie: WSS=" + strings.Repeat("x", 6000) + "; FedAuth=" + p.fake.SignIn() + "; other=1"
	c := exec.Command("script", "-qec", program+" login "+p.host+" --stdin", "/dev/null")
	c.Env = p.command().Env
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if _, err := in.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	// It goes on with the libraries.
	time.Sleep(3 * time.Second)
	if _, err := in.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		if err != nil || !strings.Contains(out.String(), fakepoint.Email) || strings.Contains(out.String(), "FedAuth") {
			t.Errorf("%v: %s", err, out.String())
		}
	case <-time.After(20 * time.Second):
		c.Process.Kill()
		t.Errorf("it still waits: %s", out.String())
	}
}

func TestHomeBehindALink(t *testing.T) {
	p := newPerson(t)
	link := t.TempDir() + "/link"
	if err := os.Symlink(p.home, link); err != nil {
		t.Fatal(err)
	}
	p.home = link
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if err := syscall.Kill(p.services()[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	p.soon("the folder is dead", func() bool { _, err := os.ReadDir(p.file("")); return err != nil })
	p.want(0, "is up", "up")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Errorf("after coming back: %v", err)
	}
	c := exec.Command("sleep", "60")
	c.Dir = p.file("Finance")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	p.want(1, "sleep (", "down")
	p.want(0, "is down", "down", "--now")
	// The folder itself can be a link too, to a larger disk for example.
	if err := errors.Join(os.Remove(p.file("")), os.Mkdir(link+"/disk", 0o700), os.Symlink("disk", p.file(""))); err != nil {
		t.Fatal(err)
	}
	p.want(0, "is up", "up")
	if _, err := os.ReadFile(link + "/disk/Finance/Documents/Notes.txt"); err != nil {
		t.Errorf("through a link: %v", err)
	}
}

// TestASignInFromAnotherComputer starts the drive with a file that nobody here can unlock. Nobody has signed out, and so the folders stay
// where programs know them.
func TestASignInFromAnotherComputer(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "is down", "down")
	if err := os.WriteFile(p.home+"/.local/state/spoondrive/sessions.json", []byte(`{"locked":"AAAA"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(3, "Try: spoondrive login", "up")
	if all, err := os.ReadDir(p.file("Finance")); err != nil || len(all) != 1 {
		t.Errorf("the folder of the library: %v %v", all, err)
	}
	p.want(0, "Next: spoondrive login", "status")
	p.signIn()
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Errorf("after signing in again: %v", err)
	}
}

func TestDamagedFiles(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "is down", "down")
	sessions, settings := p.home+"/.local/state/spoondrive/sessions.json", p.home+"/.config/spoondrive/config.json"
	for _, half := range []string{"", `{"a`} {
		if err := os.WriteFile(sessions, []byte(half), 0o600); err != nil {
			t.Fatal(err)
		}
		p.want(0, "Next: spoondrive login", "status")
		p.signIn()
		p.want(0, "is up", "up")
		if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
			t.Errorf("after signing in again: %v", err)
		}
		p.want(0, "is down", "down")
	}
	if err := os.WriteFile(settings, []byte(`{"a`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"status", "up", "ls", "doctor"} {
		p.want(1, "the settings are damaged: ~/.config/spoondrive/config.json", c)
	}
	p.want(1, "Try: spoondrive login", "status")
	p.signIn()
	if kept, err := os.ReadFile(settings + ".damaged"); err != nil || string(kept) != `{"a` {
		t.Errorf("the damaged settings: %q %v", kept, err)
	}
	p.want(0, "is on", "on", "finance/doc")
}

func TestDownWaitsForPrograms(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	c := exec.Command("tail", "-f", p.file("Finance/Documents/Notes.txt"))
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	p.soon("tail has the file", func() bool { out, _ := p.run("status"); return strings.Contains(out, "tail") })
	p.want(1, "tail ("+strconv.Itoa(c.Process.Pid)+")", "down")
	// It stays up, whole.
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Error(err)
	}
	p.want(1, "tail", "folder", p.home+"/Elsewhere")
	if out, _ := p.run("folder"); strings.TrimSpace(out) != p.home+"/SharePoint" {
		t.Errorf("the folder moved: %s", out)
	}
	p.want(0, "is down", "down", "--now")
	p.alone()
}

func TestAnotherFolder(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	full := p.home + "/Mine"
	os.MkdirAll(full, 0o700)
	os.WriteFile(full+"/letter.txt", []byte("x"), 0o600)
	p.want(1, "has files in it", "folder", full)
	p.want(0, "is now ~/Company files", "folder", p.home+"/Company files")
	if _, err := os.ReadFile(p.home + "/Company files/Finance/Documents/Notes.txt"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(p.file("")); err == nil {
		t.Error("the old folder is still there")
	}
	if data, _ := os.ReadFile(full + "/letter.txt"); string(data) != "x" {
		t.Error("a file of the person is gone")
	}
}

func TestAddresses(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "People & Culture/Documents is on", "on", p.host+"/:f:/s/hr/EhT0c")
	p.want(0, "Finance/Quarter 3 is on", "on", p.host+"/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FQuarter%203")
	p.want(0, "서울 사무소/문서 is on", "on", p.host+"/sites/seoul/SitePages/Home.aspx")
	p.want(1, "a site, and it has 2 libraries", "on", p.host+"/sites/finance")
	// The name is that of the web, also before anybody asked for the list.
	if err := os.Remove(filepath.Join(p.home, ".local/state/spoondrive/libraries.json")); err != nil {
		t.Fatal(err)
	}
	p.want(0, "Finance/Documents is on", "on", p.host+"/sites/finance/Shared%20Documents")
	p.want(1, "no folder that you can open", "on", p.host+"/sites/finance/Shared%20Documents/nothing")
	p.want(2, "must start with https://", "on", "http://contoso.sharepoint.com/sites/x/y")
	if e, err := os.ReadDir(p.file("Finance/Quarter 3")); err != nil || len(e) != 2 {
		t.Errorf("%v %v", e, err)
	}
}

func TestLogoutAfterSomethingWentWrong(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	secret, _ := os.ReadFile(p.home + "/.local/state/spoondrive/sessions.json")
	if !strings.Contains(string(secret), "FedAuth") {
		t.Fatalf("%q", secret)
	}
	if _, err := os.ReadFile(p.file("Finance/Documents/2026 budget.xlsx")); err != nil {
		t.Fatal(err)
	}
	// All of it is 88 MB. A disk that is busy keeps a part of it from having a copy, since no program waits for that.
	p.soon("copies", func() bool { return p.status().Copies.Bytes >= 60<<20 })
	p.want(0, " MB of copies from this disk", "logout")
	p.want(0, "signed out", "status")
	if e, err := os.ReadDir(p.file("")); err != nil || len(e) != 0 {
		t.Errorf("still in the folder: %v %v", e, err)
	}
	value := strings.Split(string(secret), "FedAuth=")[1][:8]
	err := filepath.Walk(p.home, func(f string, i os.FileInfo, err error) error {
		if err != nil || i.IsDir() {
			// The folder itself has nothing to show any more.
			return nil
		}
		if i.Mode().Perm()&0o077 != 0 {
			t.Errorf("others can read %s", f)
		}
		if data, _ := os.ReadFile(f); bytes.Contains(data, []byte(value)) {
			t.Errorf("the sign-in is still in %s", f)
		} else if bytes.Contains(data, []byte("Reports")) {
			t.Errorf("a library that was not on is still named in %s", f)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	// What was on is there again with the next sign-in.
	p.signIn()
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Error(err)
	}
}

func TestOnlyOneService(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	done := make(chan string)
	for range 6 {
		go func() { out, _ := p.run("up"); done <- out }()
	}
	for range 6 {
		if out := <-done; !strings.Contains(out, "The drive is up") {
			t.Errorf("%s", out)
		}
	}
	if n := len(p.services()); n != 1 {
		t.Errorf("%d services", n)
	}
}

// aged makes the list of libraries so old.
func (p *person) aged(by time.Duration) {
	p.Helper()
	file := p.home + "/.local/state/spoondrive/libraries.json"
	data, err := os.ReadFile(file)
	all := map[string]any{}
	if err != nil || json.Unmarshal(data, &all) != nil {
		p.Fatalf("%v: %s", err, data)
	}
	all["at"] = time.Now().Add(-by)
	if data, err = json.Marshal(all); err == nil {
		err = os.WriteFile(file, data, 0o600)
	}
	if err != nil {
		p.Fatal(err)
	}
}

// TestTheListOfLibraries is about how seldom SharePoint is asked for it, and that a new library is found all the same.
func TestTheListOfLibraries(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	asked := func(what string, most int, does func()) {
		t.Helper()
		before := p.fake.Counts()["api"]
		does()
		if n := p.fake.Counts()["api"] - before; n > most {
			t.Errorf("%s: %d requests", what, n)
		}
	}
	p.aged(23 * time.Hour)
	p.fake.Library("/sites/finance/audit", "Audit", "/sites/finance/audit/Shared Documents", "Documents")
	p.fake.Library("/sites/finance", "Finance", "/sites/finance/Minutes", "Minutes")
	asked("a list of today", 0, func() {
		if out := p.want(0, "Finance/Reports", "ls"); strings.Contains(out, "Audit") {
			t.Errorf("%s", out)
		}
		p.want(0, "Finance/Reports", "ls", "reports")
		p.want(0, "is on", "on", "finance/rep")
	})
	asked("a new library", 3, func() { p.want(0, "Audit/Documents", "ls", "audit") })
	asked("one that is not there", 0, func() { p.want(1, "no library has \"nonsense\" in its name", "ls", "nonsense") })
	p.aged(23 * time.Hour)
	p.fake.Library("/sites/legal", "Legal", "/sites/legal/Shared Documents", "Documents")
	asked("turning on a new one", 6, func() { p.want(0, "Legal/Documents is on", "on", "legal") })
	p.aged(25 * time.Hour)
	asked("a list of yesterday", 3, func() { p.want(0, "Finance/Reports", "ls") })
	// The address of a site asks that site alone, also when it is in another one.
	p.aged(23 * time.Hour)
	asked("the address of a site", 8, func() { p.want(0, "Audit/Documents is on", "on", p.host+"/sites/finance/audit") })
	// The news of a library come from its own site.
	if all, err := os.ReadFile(p.home + "/.config/spoondrive/config.json"); !strings.Contains(string(all), `"web": "/sites/finance/audit"`) {
		t.Errorf("%v: %s", err, all)
	}
	p.want(0, "", "off", "audit")
	asked("the address of a folder there", 8, func() {
		p.want(0, "Audit/Documents is on", "on", p.host+"/sites/finance/audit/Shared%20Documents/Forms/AllItems.aspx")
	})
	// What is on keeps its name when the site gets another one.
	p.fake.Library("/sites/legal", "Law", "/sites/legal/Shared Documents", "Documents")
	if out := p.want(0, "Legal/Documents", "ls", "--refresh", "legal"); !strings.Contains(out, "on") {
		t.Errorf("%s", out)
	}
}

func TestWordsWithoutQuotes(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.fake.Library("/sites/culture", "Culture", "/sites/culture/Shared Documents", "Documents")
	p.want(0, "Culture/Documents", "ls", "--refresh")
	// One name of several words, and not the site Culture as well.
	p.want(0, "People & Culture/Documents is on", "on", "People", "&", "Culture")
	if st := p.status(); len(st.Libraries) != 1 {
		t.Errorf("%+v", st.Libraries)
	}
	p.want(0, "is on", "on", "finance/doc", "finance/rep", "culture/doc")
	if st := p.status(); len(st.Libraries) != 4 {
		t.Errorf("%+v", st.Libraries)
	}
	p.want(0, "People & Culture/Documents is off", "off", "people", "&", "culture")
	p.want(0, "Finance/Documents is off", "off", p.host+"/sites/finance/Shared%20Documents")
	if st := p.status(); len(st.Libraries) != 2 {
		t.Errorf("%+v", st.Libraries)
	}
}

// TestWaysOut follows what the commands say to do next, until it works.
func TestWaysOut(t *testing.T) {
	p := newPerson(t)
	p.want(2, "Try: spoondrive login\n", "login", "minji@contoso.com")
	p.want(2, "Try: spoondrive on finance/doc", "login", "finance/doc")
	p.want(1, "the sign-in does not work with Firefox", "login", p.host, "--browser", "/usr/bin/firefox")
	p.want(2, "Try: spoondrive help on", "help", "mount")
	p.signIn()
	// An older tool had its files in the same place.
	os.MkdirAll(p.file(""), 0o755)
	os.WriteFile(p.file("mine.txt"), []byte("x"), 0o600)
	out := p.want(1, "Finance/Documents is on, but ~/SharePoint has files in it", "on", "finance/doc")
	_, try, _ := strings.Cut(out, "Try: spoondrive folder ")
	p.want(0, "is now", "folder", strings.TrimSpace(try))
	p.want(0, "is up", "up")
	if _, err := os.ReadFile(p.file("Online/Finance/Documents/Notes.txt")); err != nil {
		t.Error(err)
	}
	if data, err := os.ReadFile(p.file("mine.txt")); string(data) != "x" {
		t.Errorf("a file of the person: %q %v", data, err)
	}
	p.want(2, "has no unit. Write 10G or 10M", "cache", "size", "10")
	p.want(2, "Try: spoondrive cache size 25G", "cache", "size", "25")
	// The hint of a command is never one that does more than was asked for.
	p.want(2, "Try: spoondrive status", "logout", "contoso", "fabrikam")
	p.want(2, "Try: spoondrive status", "logout", "https://")
	p.want(2, "Try: spoondrive login contoso.sharepoint.com", "login", "http://contoso.sharepoint.com")
	p.want(2, "In Teams, \"Open in SharePoint\" leads to one", "login", "https://teams.microsoft.com/l/team/19")
	p.want(2, "is not a SharePoint address", "on", "https://drive.contoso.com/sites/finance/doc")
	p.want(1, "Try: spoondrive on "+p.host+"/sites/design/Assets", "open", p.host+"/sites/design/Assets")
	p.want(0, "up to 20 GB", "cache", "size", "20", "G")
	// The page of a library with a file open in it means the folder that the file is in.
	p.want(0, "Finance/Quarter 4 is on", "on", p.host+"/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FQuarter%204%2Fempty.csv&parent=x")
	p.want(1, "no library is called", "on", "zzz")
	// Nobody has to sign in anew because the network is gone.
	cookie := p.fake.SignIn()
	p.web.Close()
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + cookie)
	if out, err := c.CombinedOutput(); err == nil || c.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "does not answer") {
		t.Errorf("%v %s", err, out)
	}
}

func TestTwoCompanies(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	first := p.host
	other := fakepoint.New().Sample()
	web := httptest.NewServer(other)
	t.Cleanup(web.Close)
	p.host, p.fake = web.URL, other
	p.signIn()
	p.want(0, "is on", "on", web.URL+"/sites/design/Assets")
	// Whoever signed in through an address has the libraries of the first server only, and they are fresh.
	list := filepath.Join(p.home, ".local/state/spoondrive/libraries.json")
	if err := config.ChangeFound(place.Places{State: filepath.Dir(list)}, func(f *config.Found) {
		f.Libraries = slices.DeleteFunc(f.Libraries, func(k config.Known) bool { return k.Host == web.URL })
		f.Asked = []string{first}
	}); err != nil {
		t.Fatal(err)
	}
	if out := p.want(0, "Design/Assets", "ls", "design"); strings.Count(out, "Design/Assets") != 2 {
		t.Errorf("%s", out)
	}
	// What is pasted without an address is for whatever server it says.
	c := p.command("login", "--stdin")
	c.Stdin = strings.NewReader(web.URL + " FedAuth=" + other.SignIn())
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), strings.TrimPrefix(web.URL, "http://")) {
		t.Errorf("%v %s", err, out)
	}
	c = p.command("login", first, "--stdin")
	c.Stdin = strings.NewReader(web.URL + " FedAuth=" + other.SignIn())
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "and not for") || !strings.Contains(string(out), "Try: spoondrive login 127.0.0.1:") {
		t.Errorf("%v %s", err, out)
	}
	p.want(1, "nobody is signed in to", "logout", "contoso")
	p.want(0, "Signed out of", "logout", web.URL)
	st := p.status()
	if len(st.Accounts) != 1 || st.Accounts[0].Host != first || st.Accounts[0].State != service.Good || len(st.Libraries) != 1 {
		t.Errorf("%+v", st)
	}
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Error(err)
	}
}

// TestSomebodyElse has another person sign in to the same server. What the first one had read is not for the second one,
// neither on the disk nor in the drive that is up.
func TestSomebodyElse(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	notes := p.file("Finance/Documents/Notes.txt")
	if _, err := os.ReadFile(notes); err != nil {
		t.Fatal(err)
	}
	copies := p.home + "/.cache/spoondrive/copies"
	kept := func() []string { all, _ := filepath.Glob(copies + "/*/*"); return all }
	p.soon("the copies", func() bool { return len(kept()) == 2 })
	// The same one signs in again, and everything stays.
	p.signIn()
	if len(kept()) != 2 {
		t.Errorf("after the same person: %q", kept())
	}
	p.fake.As("Alex Wilber", "alex@contoso.com")
	p.fake.Close("/sites/finance", true)
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "alex@contoso.com") {
		t.Fatalf("%v: %s", err, out)
	}
	if len(kept()) != 0 {
		t.Errorf("of the first person: %q", kept())
	}
	if _, err := os.ReadFile(notes); err == nil {
		t.Error("the second person reads what only the first one may")
	}
	if st := p.status(); len(st.Accounts) != 1 || st.Accounts[0].Email != "alex@contoso.com" || st.Accounts[0].State != service.Good {
		t.Errorf("%+v", st.Accounts)
	}
	if out, _ := p.run("ls"); strings.Contains(out, "Finance/Documents") {
		t.Errorf("the list is that of the first person:\n%s", out)
	}
}

// TestSomebodyUnknown has a person sign in who may open nothing that would say who it is.
func TestSomebodyUnknown(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	notes := p.file("Finance/Documents/Notes.txt")
	if _, err := os.ReadFile(notes); err != nil {
		t.Fatal(err)
	}
	p.fake.As("Alex Wilber", "alex@contoso.com")
	p.fake.Close("/", true)
	p.fake.Close("/sites/finance", true)
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if data, err := os.ReadFile(notes); err == nil {
		t.Errorf("the second person reads %q", data)
	}
}

// TestFolderIsAFile has a file with the name of the folder.
func TestFolderIsAFile(t *testing.T) {
	p := newPerson(t)
	if err := os.WriteFile(p.home+"/SharePoint", []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := p.run("doctor")
	if !strings.Contains(out, "spoondrive folder "+strconv.Quote(p.home+"/SharePoint Online")) {
		t.Errorf("%s", out)
	}
}

// TestTwoShells has one with folders of its own in the environment, and one without them.
func TestTwoShells(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	c := p.command("status")
	c.Env = slices.DeleteFunc(c.Env, func(v string) bool { return strings.HasPrefix(v, "XDG_RUNTIME_DIR=") })
	if out, err := c.CombinedOutput(); err != nil || strings.Contains(string(out), "down") {
		t.Errorf("%v %s", err, out)
	}
	c = p.command("down")
	c.Env = slices.DeleteFunc(c.Env, func(v string) bool { return strings.HasPrefix(v, "XDG_RUNTIME_DIR=") })
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, out)
	}
	p.alone()
}

// TestDownInItsOwnFolder is typed in a shell that stands in the folder.
func TestDownInItsOwnFolder(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	c := exec.Command("sh", "-c", program+" down; echo ended")
	c.Dir, c.Env = p.file("Finance/Documents"), p.command().Env
	out, _ := c.CombinedOutput()
	if !strings.Contains(string(out), ", this terminal") || !strings.Contains(string(out), "Try: cd && spoondrive down") || strings.Contains(string(out), "spoondrive (") {
		t.Errorf("%s", out)
	}
	p.want(0, "is down", "down")
}

// TestFolderInItsOwnFolder is typed in such a shell too. What it is told is the same command once more, and not one after which the drive is down.
func TestFolderInItsOwnFolder(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	c := exec.Command("sh", "-c", program+" folder ~/Work; echo ended")
	c.Dir, c.Env = p.file("Finance/Documents"), p.command().Env
	out, _ := c.CombinedOutput()
	if !strings.Contains(string(out), ", this terminal") || !strings.Contains(string(out), "Try: cd && spoondrive folder "+p.home+"/Work\n") {
		t.Errorf("%s", out)
	}
	p.want(0, "is now ~/Work", "folder", p.home+"/Work")
}

// TestFolderWithAnotherProgramInIt has a program of somebody in the folder. What is offered ends with the folder in its new place, and not with a drive that
// is down.
func TestFolderWithAnotherProgramInIt(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	other := exec.Command("sleep", "60")
	other.Dir = p.file("Finance/Documents")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = other.Process.Kill(), other.Wait() }()
	p.want(1, "Try: spoondrive down --now && spoondrive folder "+p.home+"/Work\n", "folder", p.home+"/Work")
	p.want(1, "Try: spoondrive down --now\n", "down")
	p.want(0, "is down", "down", "--now")
	p.want(0, "is now ~/Work", "folder", p.home+"/Work")
}

// TestInTheForeground is what a container does: everything comes from the command and a file.
func TestInTheForeground(t *testing.T) {
	p := newPerson(t)
	p.fake.Library("/sites/culture", "Culture", "/sites/culture/Shared Documents", "Documents")
	secret := filepath.Join(p.home, "cookie")
	p.want(1, "the drive is down", "status", "--up")
	p.want(2, "go together", "run", "--server", p.host)
	p.want(2, "a library name is empty", "run", "finance/doc", "")
	p.want(2, "has no unit", "run", "--cache", "10")
	begin := func(names ...string) (*exec.Cmd, func() string) {
		c := p.command(append([]string{"run", "--server", p.host, "--sign-in", secret, "--cache", "1G"}, names...)...)
		out, err := os.Create(filepath.Join(p.home, "out"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		c.Stdout, c.Stderr = out, out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return c, func() string { said, _ := os.ReadFile(out.Name()); return string(said) }
	}
	end := func(c *exec.Cmd, out func() string) string {
		c.Process.Signal(syscall.SIGTERM)
		if err := c.Wait(); err != nil {
			t.Errorf("%v: %s", err, out())
		}
		return out()
	}
	is := func(code int, args ...string) func() bool {
		return func() bool { _, got := p.run(args...); return got == code }
	}

	// The file is not there yet, and nothing gives up on that.
	c, out := begin("finance/doc", "people & culture", "nothing like it")
	p.soon("it is up", is(0, "status", "--up"))
	p.want(1, "nobody is signed in", "status", "--ready")
	p.want(4, "up already", "run")
	os.WriteFile(secret, []byte("Cookie: FedAuth="+p.fake.SignIn()+"\n"), 0o600)
	p.soon("two are on", func() bool { return len(p.status().Libraries) == 2 })
	// One that nobody knows does not keep the others from working, and is not forgotten.
	p.want(1, "not on yet: nothing like it", "status", "--ready")
	p.want(0, "nothing like it", "status")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Error(err)
	}
	said := end(c, out)
	for _, line := range []string{"No sign-in: open " + secret, "Signed in: Minji Kim", "Finance/Documents: on", `Not on yet: no library is called "nothing like it"`, "Down"} {
		if strings.Count(said, line) != 1 {
			t.Errorf("not once: %q in\n%s", line, said)
		}
	}
	if left, err := os.ReadDir(p.file("")); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}

	// With other names those are on, and what was on before is not. The sign-in that is kept goes on.
	c, out = begin("finance/rep")
	p.soon("it is ready", is(0, "status", "--ready"))
	if st := p.status(); len(st.Libraries) != 1 || !strings.HasPrefix(st.Libraries[0].Name, "Finance/Rep") || st.Copies.Limit != 1<<30 {
		t.Errorf("%+v", st)
	}
	if strings.Contains(out(), "Signed in") {
		t.Errorf("signed in twice: %s", out())
	}
	// It runs out. The file that it came from is no way back, and a new one is. Nobody has to read
	// anything for that to show.
	end(c, out)
	p.fake.SignOut()
	c, out = begin("finance/rep")
	p.soon("it is up again", is(0, "status", "--up"))
	p.soon("the sign-in is over", func() bool { said, _ := p.run("status", "--ready"); return strings.Contains(said, "signed out") })
	os.WriteFile(secret, []byte("FedAuth="+p.fake.SignIn()), 0o600)
	p.soon("it is ready again", is(0, "status", "--ready"))
	end(c, out)
}

// begin starts the drive in the foreground, as a container does.
func (p *person) begin(cookie string, more ...string) (r *exec.Cmd, said *lockedText, ends func(time.Duration) bool) {
	p.Helper()
	if len(more) == 0 {
		more = []string{"finance/doc"}
	}
	r, said = p.command(append([]string{"run", "--server", p.host, "--sign-in", cookie}, more...)...), &lockedText{}
	r.Stdout, r.Stderr = said, said
	if err := r.Start(); err != nil {
		p.Fatal(err)
	}
	return r, said, ending(r)
}

// ending says whether a program ends within a time.
func ending(c *exec.Cmd) func(time.Duration) bool {
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	return func(in time.Duration) bool {
		select {
		case <-done:
			return true
		case <-time.After(in):
			return false
		}
	}
}

// lockedText takes what a program writes while a test reads it.
type lockedText struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lockedText) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(b)
}

func (l *lockedText) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (p *person) mounted() bool {
	all, _ := os.ReadFile("/proc/self/mountinfo")
	return strings.Contains(string(all), " "+p.file("")+" ")
}

func (p *person) ready() bool { _, code := p.run("status", "--ready"); return code == 0 }

// secret writes a file with a sign-in.
func (p *person) secret() string {
	p.Helper()
	name := filepath.Join(p.home, "cookie")
	if err := os.WriteFile(name, []byte("FedAuth="+p.fake.SignIn()), 0o600); err != nil {
		p.Fatal(err)
	}
	return name
}

func TestTheForegroundEndsInOrder(t *testing.T) {
	t.Run("a pipe in place of the file", func(t *testing.T) {
		p := newPerson(t)
		pipe := filepath.Join(p.home, "pipe")
		if err := syscall.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
		r, said, ends := p.begin(pipe)
		p.soon("it says what is wrong", func() bool { return strings.Contains(said.String(), "is not a file") })
		_ = r.Process.Signal(syscall.SIGTERM)
		if !ends(10 * time.Second) {
			t.Errorf("it goes on: %s", said)
		}
	})
	t.Run("the terminal is closed", func(t *testing.T) {
		p := newPerson(t)
		r, said, ends := p.begin(p.secret())
		p.soon("ready", p.ready)
		_ = r.Process.Signal(syscall.SIGHUP)
		if !ends(10*time.Second) || p.mounted() {
			t.Errorf("the folder is there: %v. %s", p.mounted(), said)
		}
	})
	t.Run("nobody takes the output", func(t *testing.T) {
		p := newPerson(t)
		c := p.command("run", "--server", p.host, "--sign-in", p.secret(), "finance/doc")
		in, out, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		c.Stdout, c.Stderr = out, out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		out.Close()
		ends := ending(c)
		p.soon("ready", p.ready)
		in.Close()
		p.want(0, "is off", "off", "finance/doc")
		p.want(0, "", "status", "--up")
		_ = c.Process.Signal(syscall.SIGTERM)
		if !ends(10*time.Second) || p.mounted() {
			t.Errorf("the folder is there: %v", p.mounted())
		}
	})
	t.Run("Ctrl-S", func(t *testing.T) {
		p := newPerson(t)
		c := exec.Command("script", "-qec", "echo $$ > "+p.home+"/pid; exec "+program+" run --server "+p.host+" --sign-in "+p.secret()+" finance/doc", "/dev/null")
		c.Env = p.command().Env
		in, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		p.soon("ready", p.ready)
		if _, err := in.Write([]byte("\x13")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		p.want(0, "is off", "off", "finance/doc")
		p.want(0, "is on", "on", "finance/doc")
		text, err := os.ReadFile(p.home + "/pid")
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
		if err != nil {
			t.Fatal(err)
		}
		_ = syscall.Kill(pid, syscall.SIGTERM)
		p.soon("the folder is off", func() bool { return !p.mounted() })
		_, _ = in.Write([]byte("\x11"))
		in.Close()
		if !ending(c)(10 * time.Second) {
			t.Error("it goes on")
			_ = c.Process.Kill()
		}
	})
}

func TestTheFileWithTheSignIn(t *testing.T) {
	t.Run("a sign-in that is over is never ready", func(t *testing.T) {
		p := newPerson(t)
		file := p.secret()
		r, _, ends := p.begin(file)
		p.soon("ready", p.ready)
		_ = r.Process.Signal(syscall.SIGTERM)
		ends(10 * time.Second)
		p.fake.SignOut()
		p.fake.Break(fakepoint.Faults{Slow: time.Second})
		r, said, ends := p.begin(file)
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if p.ready() {
				t.Fatalf("ready: %s", said)
			}
		}
		_ = r.Process.Signal(syscall.SIGTERM)
		ends(10 * time.Second)
	})
	t.Run("a logout stays until there is another", func(t *testing.T) {
		p := newPerson(t)
		file := p.secret()
		r, _, ends := p.begin(file)
		p.soon("ready", p.ready)
		p.want(0, "", "logout")
		time.Sleep(7 * time.Second)
		p.want(3, "", "ls")
		p.secret()
		p.soon("the new one is taken", p.ready)
		_ = r.Process.Signal(syscall.SIGTERM)
		ends(10 * time.Second)
	})
	t.Run("what was kept is damaged or gone", func(t *testing.T) {
		p := newPerson(t)
		r, _, ends := p.begin(p.secret())
		p.soon("ready", p.ready)
		if err := os.WriteFile(p.home+"/.local/state/spoondrive/sessions.json", []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.soon("not ready", func() bool { return !p.ready() })
		p.soon("ready again", p.ready)
		_ = r.Process.Signal(syscall.SIGTERM)
		ends(10 * time.Second)
	})
	t.Run("another server", func(t *testing.T) {
		p := newPerson(t)
		file := filepath.Join(p.home, "other")
		if err := os.WriteFile(file, []byte("https://fabrikam.sharepoint.com FedAuth="+p.fake.SignIn()), 0o600); err != nil {
			t.Fatal(err)
		}
		r, said, ends := p.begin(file)
		p.soon("it says so", func() bool { return strings.Contains(said.String(), "is for fabrikam.sharepoint.com, and not for") })
		_ = r.Process.Signal(syscall.SIGTERM)
		ends(10 * time.Second)
	})
}

// TestWithoutAScreen signs in on a computer that cannot show a window, with nothing but "login".
func TestWithoutAScreen(t *testing.T) {
	p := newPerson(t)
	p.want(1, "no screen", "login", p.host)
	c := exec.Command("script", "-qec", program+" login", "/dev/null")
	c.Env = p.command().Env
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	said := &lockedText{}
	c.Stdout = said
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ends := ending(c)
	enter := func(text string) {
		if _, err := in.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	p.soon("it says how", func() bool { return strings.Contains(said.String(), "type ? and press Enter") })
	enter("?\n")
	p.soon("it says the other way", func() bool { return strings.Contains(said.String(), "https://www.office.com/launch/sharepoint") })
	enter("something else\n")
	p.soon("it asks again", func() bool { return strings.Contains(said.String(), "Paste it again") })
	enter("curl '" + p.host + "/sites/finance' \\\n  -H 'accept: text/html' \\\n")
	// A slow connection brings the rest later.
	time.Sleep(time.Second)
	enter("  -b 'WSS=" + strings.Repeat("x", 6000) + "; FedAuth=" + p.fake.SignIn() + "; other=1' \\\n  --compressed\n")
	// What was pasted is no answer to what comes now.
	p.soon("it asks which libraries", func() bool { return strings.Contains(said.String(), "Your choice") })
	enter("\n")
	if !ends(20 * time.Second) {
		_ = c.Process.Kill()
		t.Fatalf("it still waits: %s", said)
	}
	if out := said.String(); !strings.Contains(out, fakepoint.Email) || strings.Contains(out, "FedAuth") {
		t.Errorf("%s", out)
	}
	p.want(0, "is on", "on", "finance/doc")
}

// TestPastedWithoutAnAddress has somebody copy only the cookies out of the browser, which do not say where they are from.
func TestPastedWithoutAnAddress(t *testing.T) {
	p := newPerson(t)
	x := p.terminal(program)
	x.sees("to begin.")
	x.types("\n")
	x.sees("Paste the code here and press Enter")
	x.types("Cookie: FedAuth=" + p.fake.SignIn() + "; other=1\n")
	x.sees("Which SharePoint is it for, such as contoso.sharepoint.com?")
	x.types("some words\n")
	x.sees("Which SharePoint is it for, such as contoso.sharepoint.com?")
	x.types(p.host + "\n")
	x.sees("Which ones do you want")
	x.sees("› ")
	x.types("\n")
	if !x.ends(20 * time.Second) {
		t.Errorf("it goes on: %s", x.said)
	}
}

// TestHandOver brings a sign-in from one computer to another.
func TestHandOver(t *testing.T) {
	p := newPerson(t)
	c := p.command("login", p.host, "--stdin", "--print")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	line, err := c.Output()
	if err != nil || strings.Count(string(line), "\n") != 1 {
		t.Fatalf("%v: %q", err, line)
	}
	p.want(0, "Nobody is signed in.", "logout")
	c = p.command("login", "--stdin")
	c.Stdin = bytes.NewReader(line)
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), fakepoint.Email) {
		t.Errorf("%v: %s", err, out)
	}
	c = exec.Command("script", "-qec", program+" login --print", "/dev/null")
	c.Env = p.command().Env
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "it would show here") {
		t.Errorf("at a terminal: %v: %s", err, out)
	}
}

// TestCopy puts a sign-in on the clipboard, and brings it to another computer from there.
func TestCopy(t *testing.T) {
	p := newPerson(t)
	copied := func(env ...string) (string, error) {
		c := p.command("login", p.host, "--stdin", "--copy")
		c.Env = append(c.Env, env...)
		c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := copied(); err == nil || !strings.Contains(out, "no clipboard") {
		t.Errorf("without a screen: %v: %s", err, out)
	}
	if out, err := copied("DISPLAY=:0"); err == nil || !strings.Contains(out, "xclip") || !strings.Contains(out, "--print | ssh") {
		t.Errorf("without a program for it: %v: %s", err, out)
	}
	programs, board := filepath.Join(p.home, "programs"), filepath.Join(p.home, "board")
	if err := os.Mkdir(programs, 0o755); err != nil {
		t.Fatal(err)
	}
	// It stays behind to hand the text out, as the real one does.
	if err := os.WriteFile(programs+"/xclip", []byte("#!/bin/sh\ncat > "+board+"\nsleep 30 &\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	out, err := copied("DISPLAY=:0", "PATH="+programs+":"+os.Getenv("PATH"))
	if err != nil || !strings.Contains(out, "Copied") || !strings.Contains(out, "Next: paste it") || strings.Contains(out, "FedAuth") {
		t.Fatalf("%v: %s", err, out)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it waited %s for the program with the clipboard", took)
	}
	code, err := os.ReadFile(board)
	if err != nil || strings.ContainsAny(string(code), "\r\n") {
		t.Fatalf("%v: %q", err, code)
	}
	p.want(0, "Nobody is signed in.", "logout")
	c := p.command("login", "--stdin")
	c.Stdin = bytes.NewReader(code)
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), fakepoint.Email) {
		t.Errorf("%v: %s", err, out)
	}
	p.want(2, "one place", "login", "--copy", "--print")
}

// TestNoBrowserHere signs in at a computer with a screen and no browser for the window.
func TestNoBrowserHere(t *testing.T) {
	p := newPerson(t)
	for name, one := range map[string]struct{ browser, says string }{
		"none":           {"", "none of them is installed"},
		"it ends":        {"echo Something is missing >&2; exit 1", "It says: Something is missing"},
		"turned off":     {"echo DevTools remote debugging is disallowed by the system admin. >&2; sleep 30", "turned off what the sign-in needs"},
		"without a word": {"exit 1", "did not start"},
	} {
		programs := t.TempDir()
		if one.browser != "" {
			if err := os.WriteFile(programs+"/chromium", []byte("#!/bin/sh\n"+one.browser+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		c := p.command("login", p.host)
		c.Env = append(c.Env, "DISPLAY=:0", "PATH="+programs+":"+os.Getenv("PATH"))
		if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), one.says) || !strings.Contains(string(out), "--stdin") {
			t.Errorf("%s, with nobody there: %v: %s", name, err, out)
		}
		s := exec.Command("script", "-qec", program+" login "+p.host, "/dev/null")
		s.Env = c.Env
		in, err := s.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		said := &lockedText{}
		s.Stdout = said
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		ends := ending(s)
		p.soon("it says why and how: "+name, func() bool {
			return strings.Contains(said.String(), one.says) && strings.Contains(said.String(), "Paste the code here")
		})
		if _, err := in.Write([]byte(p.host + " FedAuth=" + p.fake.SignIn() + "\n")); err != nil {
			t.Fatal(err)
		}
		p.soon("it asks what to have: "+name, func() bool { return strings.Contains(said.String(), "Which ones do you want in") })
		if _, err := in.Write([]byte("\n")); err != nil {
			t.Fatal(err)
		}
		if !ends(20*time.Second) || !strings.Contains(said.String(), fakepoint.Email) {
			_ = s.Process.Kill()
			t.Errorf("%s: %s", name, said)
		}
	}
}

// on returns what the drive has on.
func (p *person) on() string {
	p.Helper()
	var names []string
	for _, l := range p.status().Libraries {
		names = append(names, l.Name)
	}
	return strings.Join(names, " ")
}

// TestAnotherListForTheForeground starts the drive again and again with other libraries.
func TestAnotherListForTheForeground(t *testing.T) {
	p := newPerson(t)
	file := p.secret()
	during := func(what string, more ...string) {
		t.Helper()
		r, said, ends := p.begin(file, more...)
		p.soon("up", func() bool { _, code := p.run("status", "--up"); return code == 0 })
		p.soon(what, func() bool { return p.on() == what })
		_ = r.Process.Signal(syscall.SIGTERM)
		if !ends(10 * time.Second) {
			t.Fatalf("it goes on: %s", said)
		}
	}
	during("Design/Assets Finance/Documents", "finance/doc", "design/assets")
	during("Finance/Documents", "finance/doc", "no-such-library")
	during("", "--none")
	during("Finance/Documents", "finance/doc")

	// One that runs is not changed by another that cannot start.
	r, _, ends := p.begin(file)
	p.soon("ready", p.ready)
	limit := p.status().Copies.Limit
	p.want(4, "up already", "run", "--none", "--cache", "20M")
	if st := p.status(); st.Copies.Limit != limit || p.on() != "Finance/Documents" {
		t.Errorf("%d and %q", st.Copies.Limit, p.on())
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	ends(10 * time.Second)

	// Another server takes the place of this one, with its account and its libraries.
	other := newServer(t)
	if err := os.WriteFile(file, []byte("FedAuth="+other.fake.SignIn()), 0o600); err != nil {
		t.Fatal(err)
	}
	p.host = other.host
	r, said, ends := p.begin(file)
	p.soon("ready", p.ready)
	if st := p.status(); len(st.Accounts) != 1 || st.Accounts[0].Host != other.host || len(st.Libraries) != 1 || st.Libraries[0].Host != other.host {
		t.Errorf("%+v: %s", st, said)
	}
	_ = r.Process.Signal(syscall.SIGTERM)
	ends(10 * time.Second)
}

// newServer is another SharePoint.
func newServer(t *testing.T) *person {
	fake := fakepoint.New().Sample().Abroad()
	web := httptest.NewServer(fake)
	t.Cleanup(web.Close)
	return &person{T: t, fake: fake, web: web, host: web.URL}
}
