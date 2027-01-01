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
