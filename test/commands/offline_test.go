//go:build !windows

package commands

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// offline are the folders that are on this computer as a whole, with how far each is.
func (p *person) offline() string {
	var all []string
	for _, l := range p.status().Libraries {
		for _, k := range l.Offline {
			all = append(all, k.Path+" "+string(k.Stage))
		}
	}
	return strings.Join(all, "|")
}

// kept is how many bytes are on the disk for that.
func (p *person) kept() (bytes int64) {
	_ = filepath.WalkDir(filepath.Join(p.home, ".cache/spoondrive/kept"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if i, err := d.Info(); err == nil {
				bytes += i.Size()
			}
		}
		return nil
	})
	return bytes
}

// unplugged has the server answer nobody until the returned function is called.
func (p *person) unplugged() (again func()) {
	no := func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	p.way.Store(&no)
	return func() { p.way.Store(nil) }
}

// TestOffline keeps a folder on this computer, reads it without a server and after a restart, and lets it go again.
func TestOffline(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	day := time.Now().Add(-time.Hour)
	long := bytes.Repeat([]byte("0123456789abcdef"), 200_000)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: day})
	p.fake.Put(plans+"/2027/May/b.bin", fakepoint.File{Data: long, Modified: day})
	p.fake.Put(docs+"/Other/c.txt", fakepoint.File{Data: []byte("other\n"), Modified: day})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "No folder is on this computer as a whole", "offline")
	p.want(2, "offline on needs a folder", "offline", "on")
	p.want(2, "the name of the folder is empty", "offline", "on", "")
	p.want(2, "the name of the folder is empty", "offline", "off", " ")
	p.want(1, "there is no \"pla\"", "offline", "on", "finance/documents/pla")

	out := p.want(0, its+" opens without a connection too", "offline", "on", its)
	if !strings.Contains(out, "2 files") {
		t.Errorf("%s", out)
	}
	p.soon("all of it is here", func() bool { return p.offline() == its+" here" })
	p.want(0, "here", "offline")
	p.want(0, "Offline", "status")
	p.want(0, "is one of them already", "offline", "on", its)
	p.want(0, its+"/2027 is in "+its, "offline", "on", its+"/2027")
	var all []struct {
		Path, State, Folder string
		Files               int
		Bytes               int64
		BytesHere           int64 `json:"bytes_here"`
	}
	if p.json(0, &all, "offline"); len(all) != 1 || all[0].Folder != p.file(its) || all[0].Files != 2 || all[0].Bytes != int64(len(long)+4) || all[0].BytesHere != all[0].Bytes {
		t.Errorf("%+v", all)
	}

	// Nobody has opened anything in it so far. What was read once is no part of this: cache clear takes only that.
	p.want(0, "", "cache", "clear")
	again := p.unplugged()
	reads := func(when string) {
		t.Helper()
		if text, err := os.ReadFile(p.file(its + "/a.txt")); err != nil || string(text) != "one\n" {
			t.Errorf("%s: %q, %v", when, text, err)
		}
		if text, err := os.ReadFile(p.file(its + "/2027/May/b.bin")); err != nil || !bytes.Equal(text, long) {
			t.Errorf("%s: %d bytes, %v", when, len(text), err)
		}
	}
	reads("without a server")
	p.want(0, "", "down")
	p.want(0, "", "up")
	reads("after a restart without a server")
	again()
	p.want(0, "", "down")
	p.want(0, "", "up")

	// A colleague changes a file, and it comes without anybody opening it.
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("two two\n"), Modified: time.Now()})
	if text, err := os.ReadFile(p.file(its + "/2027/May/b.bin")); err != nil || len(text) != len(long) {
		t.Errorf("%d, %v", len(text), err)
	}

	if out := p.want(0, its+" is downloaded again when somebody opens it", "offline", "off", "plans"); !strings.Contains(out, "is deleted") {
		t.Errorf("%s", out)
	}
	p.soon("nothing of it is left on the disk", func() bool { return p.offline() == "" && p.kept() == 0 })
	p.want(1, "no folder that is on this computer as a whole is called", "offline", "off", "plans")
	p.want(0, "No folder is on this computer", "offline", "off")
	if got, _ := p.fake.Has(plans + "/a.txt"); string(got) != "two two\n" {
		t.Errorf("on SharePoint: %q", got)
	}
}

// TestOfflineFollowsItsFolder has a colleague give the folder another name. It stays offline, and nothing is downloaded twice.
func TestOfflineFollowsItsFolder(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Plans 2027"
	p := newPerson(t)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: time.Now().Add(-time.Hour)})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "offline", "on", its)
	p.soon("it is here", func() bool { return p.offline() == its+" here" })
	if !p.fake.Move(plans, plans+" 2027") {
		t.Fatal("it was not moved")
	}
	// A restart is the quickest way to the next look at it.
	p.want(0, "", "down")
	p.want(0, "", "up")
	p.within(time.Minute, "it has the new name", func() bool { return p.offline() == now+" here" })
	p.want(0, "a folder that stays on this computer is Plans 2027 now", "log")
}

// TestOfflineAndTheSignIn lets what was kept go with a sign-out, and with a library that is turned off, also while the drive is down.
func TestOfflineAndTheSignIn(t *testing.T) {
	const its = "Finance/Documents/Plans"
	start := func(t *testing.T) *person {
		p := newPerson(t)
		p.fake.Put(plans+"/a.txt", fakepoint.File{Data: bytes.Repeat([]byte("x"), 50_000), Modified: time.Now().Add(-time.Hour)})
		p.signIn()
		p.want(0, "is on", "on", "finance/doc")
		p.want(0, "", "offline", "on", its)
		p.soon("it is here", func() bool { return p.offline() == its+" here" && p.kept() > 50_000 })
		return p
	}
	for name, do := range map[string]func(p *person){
		"logout":                         func(p *person) { p.want(0, "Deleted", "logout") },
		"logout while the drive is down": func(p *person) { p.want(0, "", "down"); p.want(0, "Deleted", "logout") },
		"the library is off":             func(p *person) { p.want(0, "", "off", "finance/doc") },
		"reset":                          func(p *person) { p.want(0, "", "reset", "--yes", "--now") },
		"off while the drive is down":    func(p *person) { p.want(0, "", "down"); p.want(0, "", "offline", "off") },
	} {
		t.Run(name, func(t *testing.T) {
			p := start(t)
			do(p)
			p.soon("nothing of it is left on the disk", func() bool { return p.kept() == 0 })
			if _, err := os.Stat(filepath.Join(p.home, ".cache/spoondrive")); name == "reset" && !os.IsNotExist(err) {
				t.Errorf("the folder of the copies is still there: %v", err)
			}
			if name != "logout" {
				return
			}
			// With the next sign-in it comes again.
			p.signIn()
			p.soon("it is here again", func() bool { return p.offline() == its+" here" && p.kept() > 50_000 })
		})
	}
}

// TestOfflineForPrograms asks the service for it, as the extension of a browser or a script does.
func TestOfflineForPrograms(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: time.Now().Add(-time.Hour)})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	if said, code := p.post("/api/offline", url.Values{"folder": {its}}); code != http.StatusOK || !strings.Contains(said, `"path":"`+its+`"`) {
		t.Errorf("%d %s", code, said)
	}
	p.soon("it is here", func() bool { return p.offline() == its+" "+string(drive.Here) })
}

// TestAContainerIsOffline starts a drive with --offline, and again with another folder and without one.
func TestAContainerIsOffline(t *testing.T) {
	const its, other = "Finance/Documents/Plans", "Finance/Documents/Other"
	p := newPerson(t)
	day := time.Now().Add(-time.Hour)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: day})
	p.fake.Put(docs+"/Other/b.txt", fakepoint.File{Data: []byte("two\n"), Modified: day})
	file := p.secret()
	for i, one := range []struct{ folder, want string }{{its, its + " here"}, {its, its + " here"}, {other, other + " here"}, {"", ""}, {"", other + " here"}} {
		words := []string{"finance/doc"}
		if one.folder != "" {
			words = []string{"--offline", one.folder, "finance/doc"}
		}
		r, said, ends := p.begin(file, words...)
		p.soon("it is as the line says", func() bool { return p.ready() && p.offline() == one.want })
		if i == 3 {
			if left := p.kept(); left != 0 {
				t.Errorf("%d bytes are left", left)
			}
			// What somebody adds with docker exec is there after a restart with the same line.
			p.want(0, "", "offline", "on", other)
		}
		p.stop(r, said, ends)
	}
	p.want(2, "--offline is empty", "run", "--offline", "", "finance/doc")
	p.want(2, "--offline needs the library", "run", "--none", "--offline", its)
}

// TestWhatIsHere asks for the state of files while they are read, saved and refused.
func TestWhatIsHere(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	day := time.Now().Add(-time.Hour)
	long := bytes.Repeat([]byte("0123456789abcdef"), 1<<20)
	for name, data := range map[string][]byte{"/a.txt": []byte("one\n"), "/b.bin": long, "/c.txt": []byte("three\n"), "/Below/d.txt": []byte("four\n")} {
		p.fake.Put(plans+name, fakepoint.File{Data: data, Modified: day})
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	states := func(args ...string) string {
		t.Helper()
		var got struct {
			Files []struct{ Path, State string }
		}
		p.json(0, &got, append([]string{"find"}, args...)...)
		var all []string
		for _, f := range got.Files {
			all = append(all, strings.TrimPrefix(f.Path, its+"/")+" "+f.State)
		}
		return strings.Join(all, "|")
	}
	if got := states("--here", "--in", its); got != "Below |a.txt online|b.bin online|c.txt online" {
		t.Errorf("%s", got)
	}
	// With nothing here there is no column for it.
	if out := p.want(0, "FILE", "find", "--here", "--in", its); strings.Contains(out, "STATE") {
		t.Errorf("%s", out)
	}
	if _, err := os.ReadFile(p.file(its + "/a.txt")); err != nil {
		t.Error(err)
	}
	f, err := os.Open(p.file(its + "/b.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(make([]byte, 100)); err != nil {
		t.Error(err)
	}
	f.Close()
	want := "Below |a.txt here|b.bin part|c.txt online"
	p.soon("one is here and one in part", func() bool { return states("--here", "--in", its) == want })
	p.want(0, "STATE", "find", "--here", "--in", its)
	// After a start it is the same, by the names too, with nobody to ask.
	p.want(0, "", "down")
	again := p.unplugged()
	p.want(0, "", "up")
	if got := states("--here", "--in", its); got != want {
		t.Errorf("after a start: %s", got)
	}
	again()
	p.want(0, "", "down")
	p.want(0, "", "up")
	if got := states("--in", its, "--sort", "name", "--type", "file"); got != "a.txt here|b.bin part|Below/d.txt online|c.txt online" {
		t.Errorf("by name: %s", got)
	}
	p.want(0, "", "write", "on", its)
	again = p.unplugged()
	if err := os.WriteFile(p.file(its+"/new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.soon("the new one waits", func() bool { return strings.Contains(states("--here", "--in", its), "new.txt waiting") })
	again()
	p.want(0, "", "send")
	p.soon("and is here after that", func() bool { return strings.Contains(states("--here", "--in", its), "new.txt here") })
	p.want(0, "", "offline", "on", its)
	// The names of the whole library are from before the new one, and say so.
	here, named := "", ""
	defer func() { t.Logf("here: %s, by name: %s, offline: %s", here, named, p.offline()) }()
	p.soon("all of them are here", func() bool {
		here, named = states("--here", "--in", its), states("--in", its, "--type", "file", "--sort", "name")
		return here == "Below |a.txt here|b.bin here|c.txt here|new.txt here" && strings.HasPrefix(named, "a.txt here|b.bin here|Below/d.txt here|c.txt here")
	})
}
