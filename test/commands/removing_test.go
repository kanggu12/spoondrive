//go:build !windows

package commands

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// newCleaner is somebody with a folder that is open for deleting too.
func newCleaner(t *testing.T, there ...string) *person {
	t.Helper()
	p := newWriter(t, there...)
	p.want(0, "", "write", "on", "--delete", "finance/documents/plans")
	t.Cleanup(func() {
		p.only()
		if odd := p.fake.Strange(); len(odd) > 0 {
			t.Errorf("SharePoint was asked for what nothing here may ask for: %q", odd)
		}
	})
	return p
}

// sh runs a line in the folder that is open, as somebody types it.
func (p *person) sh(line string) (string, error) {
	p.Helper()
	c := exec.Command("sh", "-c", line)
	c.Dir = p.file("Finance/Documents/Plans")
	c.Env = append(os.Environ(), "HOME="+p.home, "LC_ALL=C.UTF-8")
	out, err := c.CombinedOutput()
	return string(out), err
}

// does runs a line that has to work and say nothing.
func (p *person) does(line string) {
	p.Helper()
	if out, err := p.sh(line); err != nil || out != "" {
		p.Fatalf("%s: %v: %s", line, err, out)
	}
}

// refuses runs a line that must not work, and has to say why.
func (p *person) refuses(why, line string) {
	p.Helper()
	if out, err := p.sh(line); err == nil || !strings.Contains(out, why) {
		p.Errorf("%s: %v, want %q: %s", line, err, why, out)
	}
}

// left waits until these files and empty folders are in the folder on the server, and no others.
func (p *person) left(what string, want ...string) {
	p.Helper()
	var got []string
	same := func() bool {
		got = nil
		for _, at := range p.fake.Names(plans) {
			// A folder comes right before what is in it.
			if n := len(got); n > 0 && strings.HasSuffix(got[n-1], "/") && strings.HasPrefix(strings.TrimPrefix(at, plans+"/"), got[n-1]) {
				got = got[:n-1]
			}
			got = append(got, strings.TrimPrefix(at, plans+"/"))
		}
		return slices.Equal(got, want)
	}
	for end := time.Now().Add(40 * time.Second); !same(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			p.Errorf("%s: %q, want %q", what, got, want)
			return
		}
	}
}

// binned returns the names of what is in the recycle bin.
func (p *person) binned() (names []string) {
	for _, one := range p.fake.Bin() {
		names = append(names, strings.TrimPrefix(one.Path, plans+"/"))
	}
	slices.Sort(names)
	return names
}

// needs leaves a test out where a program is missing. The container of these tests has all of them.
func needs(t *testing.T, programs ...string) {
	t.Helper()
	for _, name := range programs {
		if _, err := exec.LookPath(name); err != nil {
			if os.Getenv("SPOONDRIVE_THROWAWAY") != "" {
				t.Fatal(err)
			}
			t.Skip(err)
		}
	}
}

func TestDeleting(t *testing.T) {
	p := newCleaner(t, "a.txt", "b.txt", "old/one.txt", "old/two.txt", "old/deep/three.txt", "stays/x.txt", "find/1.log", "find/2.log", "find/3.txt")
	p.does("rm a.txt")
	p.refuses("No such file", "cat a.txt")
	p.left("rm", "b.txt", "find/1.log", "find/2.log", "find/3.txt", "old/deep/three.txt", "old/one.txt", "old/two.txt", "stays/x.txt")
	p.refuses("Directory not empty", "rmdir old")
	p.does("rm -r old")
	p.does("find find -name '*.log' -delete")
	p.left("rm -r and find -delete", "b.txt", "find/3.txt", "stays/x.txt")
	if got, want := p.binned(), []string{"a.txt", "find/1.log", "find/2.log", "old", "old/deep", "old/deep/three.txt", "old/one.txt", "old/two.txt"}; !slices.Equal(got, want) {
		t.Errorf("the recycle bin has %q, want %q", got, want)
	}
	// The name is free, and what is new under it has nothing to do with the old one.
	p.save("a.txt", "mine\n")
	p.has("a.txt", "mine\n")
	p.does("ls old 2>/dev/null; mkdir old && echo new > old/one.txt")
	p.has("old/one.txt", "new\n")
	// Beside the folder that is open.
	if err := os.Remove(p.file("Finance/Documents/Notes.txt")); !os.IsPermission(err) {
		t.Errorf("a file outside: %v", err)
	}
	// Somebody saves a new version, and this computer has shown the old one.
	p.does("cat b.txt > /dev/null")
	p.fake.Put(plans+"/b.txt", fakepoint.File{Data: []byte("much newer\n")})
	if out, err := p.sh("rm b.txt"); err == nil {
		t.Errorf("a version that nobody here has seen was deleted: %s", out)
	}
	if data, there := p.fake.Has(plans + "/b.txt"); !there || string(data) != "much newer\n" {
		t.Errorf("%q, %v", data, there)
	}
	// Whoever saves only cannot delete.
	p.want(0, "", "write", "on", "finance/documents/plans")
	p.refuses("Permission denied", "rm stays/x.txt")
	p.refuses("Permission denied", "mv stays gone")
}

func TestMovingAndRenaming(t *testing.T) {
	p := newCleaner(t, "a.txt", "b.txt", "May/1.txt", "May/deep/2.txt", "over.txt", "done/")
	id, folder := p.fake.ID(plans+"/a.txt"), p.fake.ID(plans+"/May")
	p.does("mv a.txt c.txt && mv c.txt done/ && cat done/c.txt | grep -q theirs")
	p.does("mv May June && cat June/deep/2.txt | grep -q theirs")
	if got := p.fake.ID(plans + "/done/c.txt"); got != id || p.fake.ID(plans+"/June") != folder {
		t.Errorf("they are others now: %s for %s, %s for %s", got, id, p.fake.ID(plans+"/June"), folder)
	}
	// A program that has a file open writes on under the new name of its folder.
	p.does("exec 3>> June/1.txt; echo more >&3; mv June July; echo and more >&3")
	p.has("July/1.txt", "theirs\nmore\nand more\n")
	p.does("mv b.txt B.txt")
	// Over something, as mv does it from here and from another disk.
	p.does("echo mine > " + p.home + "/over.txt && mv -f " + p.home + "/over.txt over.txt")
	p.has("over.txt", "mine\n")
	p.left("all of it", "B.txt", "July/1.txt", "July/deep/2.txt", "done/c.txt", "over.txt")
	// Away from the drive: a copy, and then it is deleted here.
	p.does("mv done/c.txt " + p.home + "/c.txt && grep -q theirs " + p.home + "/c.txt")
	p.left("moved to another disk", "B.txt", "July/1.txt", "July/deep/2.txt", "done/", "over.txt")
}

// TestProgramsThatClean runs what deletes and renames in the course of its work.
func TestProgramsThatClean(t *testing.T) {
	needs(t, "rsync", "zip", "unzip", "git")
	p := newCleaner(t, "sync/a.txt", "sync/b.txt", "sync/gone.txt", "conf.txt", "in/1.txt", "in/2.txt")
	// Two folders are made the same.
	p.does("mkdir ~/from && echo new > ~/from/a.txt && echo theirs > ~/from/b.txt && echo c > ~/from/c.txt && rsync -rc --delete ~/from/ sync/")
	p.has("sync/a.txt", "new\n")
	p.left("rsync --delete", "conf.txt", "in/1.txt", "in/2.txt", "sync/a.txt", "sync/b.txt", "sync/c.txt")
	// The old one becomes the backup, and keeps its history there or stays where it was.
	p.does("sed -i.bak s/theirs/ours/ conf.txt")
	p.has("conf.txt", "ours\n")
	p.has("conf.txt.bak", "theirs\n")
	// An archive takes the files in, and deletes them once it is whole.
	p.does("zip -qm all.zip in/1.txt")
	p.does("zip -qu all.zip in/2.txt")
	p.does("unzip -qqt all.zip")
	p.left("zip", "all.zip", "conf.txt", "conf.txt.bak", "in/2.txt", "sync/a.txt", "sync/b.txt", "sync/c.txt")
	at := p.home + "/all.zip"
	p.does("cp all.zip " + at)
	if data, _ := p.fake.Has(plans + "/all.zip"); string(data) != p.content(at) {
		p.has("all.zip", p.content(at))
	}
	// A repository in the folder writes hundreds of small files, renames them, and puts them away.
	p.does("rm -r sync in all.zip conf.txt conf.txt.bak")
	p.does("git init -q -b main repo && cd repo && git config user.name Minji && git config user.email minji@example.com && for i in 1 2 3; do echo $i > a.txt; git add a.txt; git commit -qm $i; done")
	p.does("cd repo && git fsck --strict 2>/dev/null && git status --porcelain")
	if out, err := p.sh("cd repo && git log --format=%s | tr '\\n' ' '"); err != nil || out != "3 2 1 " {
		t.Errorf("%v: %q", err, out)
	}
	p.within(time.Minute, "all of the repository is on the server", func() bool { return len(p.unsent()) == 0 })
	for _, at := range p.fake.Names(plans + "/repo") {
		if strings.HasSuffix(at, ".lock") || strings.Contains(at, "/tmp_obj_") {
			t.Errorf("%s is left there", at)
		}
	}
}

// content returns what is in a file on this disk.
func (p *person) content(at string) string {
	data, err := os.ReadFile(at)
	if err != nil {
		p.Error(err)
	}
	return string(data)
}

// TestTooMuchAtOnce deletes a folder with more in it than anybody means to delete.
func TestTooMuchAtOnce(t *testing.T) {
	var there []string
	for i := range service.MostDeleted + 20 {
		there = append(there, fmt.Sprintf("many/%03d.txt", i))
	}
	p := newCleaner(t, append(there, "other.txt")...)
	p.want(0, "", "down")
	folder := p.desk()
	p.want(0, "", "up")
	out, err := p.sh("rm -r many")
	if err == nil || !strings.Contains(out, "Permission denied") {
		t.Errorf("%v: %.300s", err, out)
	}
	if n := len(p.fake.Names(plans + "/many")); n != 20 || len(p.fake.Bin()) != service.MostDeleted {
		t.Errorf("%d are left and %d are in the recycle bin", n, len(p.fake.Bin()))
	}
	p.soon("a notification says so", func() bool {
		said := told(folder, "notices")
		return strings.Contains(said, "100 files were deleted in 10 minutes") && strings.Contains(said, "spoondrive write on --delete Finance/Documents/Plans")
	})
	if said := told(folder, "notices"); strings.Contains(said, "is not on in") {
		t.Errorf("each folder is named too: %s", said)
	}
	p.want(0, "off, because too much was deleted at once", "status")
	// Saving goes on, and nothing else is deleted, also after a restart.
	p.save("new.txt", "new\n")
	p.has("new.txt", "new\n")
	p.refuses("Permission denied", "rm other.txt")
	p.want(0, "", "down")
	p.want(0, "", "up")
	p.refuses("Permission denied", "rm other.txt")
	p.want(0, "", "write", "on", "--delete", "finance/documents/plans")
	p.does("rm other.txt && rm -r many")
	p.left("after a person said so", "new.txt")
}

// TestNothingWasDeleted has a server that refuses each of many files. Then none of them is in the recycle bin, and nobody says so.
func TestNothingWasDeleted(t *testing.T) {
	var there []string
	for i := range service.MostDeleted + 20 {
		there = append(there, fmt.Sprintf("many/%03d.txt", i))
	}
	p := newCleaner(t, there...)
	p.want(0, "", "down")
	folder := p.desk()
	p.want(0, "", "up")
	for i := range there {
		p.fake.Open(plans+"/"+there[i], true)
	}
	p.refuses("busy", "rm -r many")
	if n := len(p.fake.Bin()); n != 0 || !p.status().Braked.IsZero() || strings.Contains(told(folder, "notices"), "were deleted") {
		t.Errorf("%d are in the recycle bin, and it stopped at %v: %s", n, p.status().Braked, told(folder, "notices"))
	}
	for i := range there {
		p.fake.Open(plans+"/"+there[i], false)
	}
	p.does("rm many/000.txt")
}

// TestDeletingIsNotOn tells a person once where files can be saved only.
func TestDeletingIsNotOn(t *testing.T) {
	p := newWriter(t, "a.txt", "b.txt")
	p.want(0, "", "down")
	folder := p.desk()
	p.want(0, "", "up")
	p.refuses("Permission denied", "rm a.txt")
	p.refuses("Permission denied", "rm b.txt")
	p.refuses("Permission denied", "mv a.txt c.txt")
	p.soon("a notification", func() bool { return strings.Contains(told(folder, "notices"), "Deleting is not on in Plans") })
	time.Sleep(time.Second)
	if said := told(folder, "notices"); strings.Count(said, "\n") != 1 || !strings.Contains(said, "spoondrive write on --delete Finance/Documents/Plans") {
		t.Errorf("%s", said)
	}
	p.left("nothing happened", "a.txt", "b.txt")
}

// TestDeletingWithoutAConnection wants an answer in seconds, and all of it as it was.
func TestDeletingWithoutAConnection(t *testing.T) {
	p := newCleaner(t, "a.txt", "b.txt")
	p.does("cat a.txt b.txt > /dev/null")
	p.fake.SignOut()
	began := time.Now()
	if out, err := p.sh("rm a.txt"); err == nil {
		t.Errorf("signed out: %s", out)
	}
	if out, err := p.sh("mv b.txt c.txt"); err == nil {
		t.Errorf("signed out: %s", out)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("it took %s", took)
	}
	p.left("signed out", "a.txt", "b.txt")
	p.signIn()
	p.soon("it works again", func() bool { _, err := p.sh("rm a.txt"); return err == nil })
	p.does("mv b.txt c.txt")
	p.left("signed in", "c.txt")
	if _, err := os.Stat(filepath.Join(p.file("Finance/Documents/Plans"), "c.txt")); err != nil {
		t.Error(err)
	}
}

// TestMovingToAnotherLibrary is a copy that is deleted where it came from, after it is on SharePoint in the other place.
func TestMovingToAnotherLibrary(t *testing.T) {
	const assets = "/sites/design/Assets/in"
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder(assets)
	p.fake.Folder(plans + "/old")
	p.fake.Folder(plans + "/old/empty")
	for _, name := range []string{"/a.txt", "/b.txt", "/old/deep/one.txt"} {
		p.fake.Put(plans+name, fakepoint.File{Data: []byte("theirs\n")})
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc", "design/assets")
	p.want(0, "", "write", "on", "--delete", "finance/documents/plans")
	p.want(0, "", "write", "on", "design/assets/in")
	p.does("mv a.txt ../../../Design/Assets/in/")
	if data, there := p.fake.Has(assets + "/a.txt"); !there || string(data) != "theirs\n" {
		t.Errorf("it was deleted, and the copy is not there yet: %q, %v", data, there)
	}
	p.left("moved", "b.txt", "old/deep/one.txt", "old/empty/")
	// A folder goes with all that is in it, one thing after the other.
	p.does("mv old ../../../Design/Assets/in/")
	if data, there := p.fake.Has(assets + "/old/deep/one.txt"); !there || string(data) != "theirs\n" {
		t.Errorf("the folder was deleted, and the copy is not there yet: %q, %v", data, there)
	}
	p.left("the folder has moved", "b.txt")
	// The copy cannot get there, and so the file stays.
	p.fake.Close(assets, true)
	if out, err := p.sh("mv b.txt ../../../Design/Assets/in/"); err == nil {
		t.Errorf("without a copy on SharePoint: %s", out)
	}
	p.left("not moved", "b.txt")
	p.fake.Close(assets, false)
}

// TestAFolderThatIsOnTwice has a library on, and a folder of it as another one. What is in both is not deleted by way of the larger one.
func TestAFolderThatIsOnTwice(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder(plans + "/2027")
	p.fake.Put(plans+"/2027/May.txt", fakepoint.File{Data: []byte("theirs\n")})
	p.fake.Put(plans+"/old.txt", fakepoint.File{Data: []byte("theirs\n")})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "is on", "on", p.host+"/sites/finance/Shared%20Documents/Plans/2027")
	p.want(0, "", "write", "on", "--delete", "finance/documents/plans")
	p.refuses("Permission denied", "rm 2027/May.txt")
	p.refuses("Permission denied", "mv 2027 2028")
	p.does("rm old.txt")
	p.left("in both", "2027/May.txt")
}

// TestWhatMayHaveArrived saves a new file, SharePoint takes it, and the answer gets lost. A program deletes the file here then, or gives
// it another name, before anybody knows. It must not come back under the old one.
func TestWhatMayHaveArrived(t *testing.T) {
	for how, line := range map[string]string{"deleted": "rm draft.txt", "renamed": "mv draft.txt final.txt"} {
		for _, killed := range []bool{false, true} {
			t.Run(how+" after a kill "+strconv.FormatBool(killed), func(t *testing.T) {
				p := newCleaner(t)
				var arrived atomic.Bool
				cut := func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut && !arrived.Load() {
						return false
					}
					if r.Method == http.MethodPut && !arrived.Load() {
						p.fake.ServeHTTP(httptest.NewRecorder(), r)
						arrived.Store(true)
					}
					// From here on the network is away.
					if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
						c.Close()
					}
					return true
				}
				p.way.Store(&cut)
				p.save("draft.txt", "mine\n")
				if killed {
					p.soon("the server has it", arrived.Load)
					for _, pid := range p.services() {
						if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
							t.Fatal(err)
						}
					}
					p.soon("it is dead", func() bool { return len(p.services()) == 0 })
					p.way.Store(nil)
					p.want(0, "is up", "up")
				} else {
					p.soon("nobody knows whether it arrived", func() bool { all := p.unsent(); return arrived.Load() && len(all) == 1 && all[0].Why != "" })
					p.way.Store(nil)
				}
				p.does(line)
				p.want(0, "", "send")
				if how == "deleted" {
					p.left("what is on the server")
				} else {
					p.left("what is on the server", "final.txt")
				}
			})
		}
	}
}

// TestDeletingWhatNeverWentOut has no network from the start. What was made here goes at once then, and asks nobody.
func TestDeletingWhatNeverWentOut(t *testing.T) {
	p := newCleaner(t)
	p.does("ls")
	address := p.web.Listener.Addr().String()
	p.web.CloseClientConnections()
	p.web.Listener.Close()
	p.save("draft.txt", "mine\n")
	p.save("plan.txt", "mine\n")
	p.within(40*time.Second, "both wait for the network", func() bool {
		all := p.unsent()
		return len(all) == 2 && all[0].Why != "" && all[1].Why != ""
	})
	began := time.Now()
	p.does("rm draft.txt && mv plan.txt final.txt")
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("without a network it took %s", took)
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	again := &http.Server{Handler: p.fake}
	go again.Serve(l)
	defer again.Close()
	p.want(0, "", "send", "--wait", "40")
	p.left("what is on the server", "final.txt")
}
