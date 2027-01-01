//go:build !windows

package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// stocked is a person with a library on, and these folders of it here as a whole.
func stocked(t *testing.T, folders ...string) *person {
	p := newPerson(t)
	day := time.Now().Add(-time.Hour)
	for _, name := range []string{"/Plans/a.txt", "/Plans/2027/b.txt", "/Plans 2027/c.txt", "/Other/d.txt"} {
		p.fake.Put(docs+name, fakepoint.File{Data: bytes.Repeat([]byte(name), 5000), Modified: day})
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	for _, f := range folders {
		p.want(0, "", "offline", "on", f)
	}
	p.within(time.Minute, "all of them are here", func() bool { return strings.Count(p.offline(), " here") == len(folders) })
	return p
}

// TestOfflineOffTakesNoOther names a folder that is in one of them by its whole path. Another one whose name has the same words is no part of that.
func TestOfflineOffTakesNoOther(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans", "Finance/Documents/Plans 2027")
	before := p.offline()
	out, code := p.run("offline", "off", "Finance/Documents/Plans/2027")
	if now := p.offline(); now != before || code == 0 {
		t.Errorf("ended with %d, and these are left: %s\n%s", code, now, out)
	}
	if !strings.Contains(out, "spoondrive offline off Finance/Documents/Plans\n") {
		t.Errorf("it does not say which folder it is in:\n%s", out)
	}
}

// TestTheMenuTakesNoOther presses "Stop keeping on this computer" on a folder that is none of them. With more than 16 of them Explorer has the line for
// every folder.
func TestTheMenuTakesNoOther(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans 2027")
	desk := p.desk()
	p.more = append(p.more, "WAYLAND_DISPLAY=x")
	for _, name := range []string{"Finance/Documents", "Finance/Documents/Plans", "Finance/Documents/Other"} {
		if err := os.WriteFile(filepath.Join(desk, "press"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		out, code := p.run("__online", p.file(name))
		t.Logf("%s: %d %s\n%s", name, code, out, told(desk, "notices"))
		if now := p.offline(); !strings.HasPrefix(now, "Finance/Documents/Plans 2027") {
			t.Errorf("after a press on %s these are left: %q", name, now)
			p.want(0, "", "offline", "on", "Finance/Documents/Plans 2027")
		}
	}
}

// TestOfflineAfterALogout asks how it stands after a sign-out. Nothing is wrong with the disk.
func TestOfflineAfterALogout(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	p.want(0, "", "logout")
	if out := p.want(0, "nobody is signed in", "offline"); strings.Contains(out, "cannot be used") {
		t.Error("it blames the disk")
	}
}

// TestOfflineGoesWithItsLibrary turns a library off, and on again some day. Nobody has asked then for its folders once more.
func TestOfflineGoesWithItsLibrary(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	p.want(0, "is off", "off", "finance/doc")
	p.want(0, "is on", "on", "finance/doc")
	time.Sleep(5 * time.Second)
	if now := p.offline(); now != "" || p.kept() > 0 {
		t.Errorf("it is kept again: %s, %d bytes", now, p.kept())
	}
}

// TestOffWhileTheDriveIsDown turns a library off that has such a folder, while the drive is down.
func TestOffWhileTheDriveIsDown(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	p.want(0, "", "down")
	p.want(0, "is off", "off", "finance/doc")
	if left := p.kept(); left > 0 {
		t.Errorf("%d bytes are still on the disk", left)
	}
}

// TestOfflineOffWithoutAConnection takes one of two folders of a library back, and is told that it is deleted.
func TestOfflineOffWithoutAConnection(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans", "Finance/Documents/Other")
	before := p.kept()
	p.unplugged()
	out := p.want(0, "", "offline", "off", "Finance/Documents/Plans")
	time.Sleep(3 * time.Second)
	if left := p.kept(); left > before/2 && strings.Contains(out, "is deleted") {
		t.Errorf("%d of %d bytes are still on the disk, and it says:\n%s", left, before, out)
	}
	p.want(0, "", "down")
	p.want(0, "", "up")
	time.Sleep(3 * time.Second)
	t.Logf("after a restart: %d of %d", p.kept(), before)
}

// TestOfflineOffOfALargeFolder has so much there that deleting it takes longer than a command waits for other answers.
func TestOfflineOffOfALargeFolder(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	all, _ := filepath.Glob(p.home + "/.cache/spoondrive/kept/*")
	if len(all) != 1 {
		t.Fatalf("%q", all)
	}
	p.want(0, "", "down")
	const n = 500_000
	var wait sync.WaitGroup
	for w := range 16 {
		wait.Go(func() {
			for i := w; i < n; i += 16 {
				sum := sha256.Sum256([]byte(fmt.Sprint(i)))
				id := hex.EncodeToString(sum[:])
				_ = os.MkdirAll(all[0]+"/"+id[:2], 0o700)
				if err := os.WriteFile(all[0]+"/"+id[:2]+"/"+id, []byte("x"), 0o600); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wait.Wait()
	// So that nothing looks through it before the command does.
	p.fake.SignOut()
	p.run("up")
	began := time.Now()
	slow := make(chan string, 2)
	go func() {
		time.Sleep(2 * time.Second)
		at := time.Now()
		if _, code := p.run("status"); code != 0 || time.Since(at) > 5*time.Second {
			slow <- fmt.Sprintf("status meanwhile took %v and ended with %d", time.Since(at), code)
		}
		close(slow)
	}()
	out, code := p.run("offline", "off", "Finance/Documents/Plans")
	t.Logf("it took %v: %d %s", time.Since(began), code, out)
	if code != 0 {
		t.Errorf("it ended with %d", code)
	}
	for said := range slow {
		t.Error(said)
	}
	if code == 0 && p.kept() > 0 {
		t.Errorf("it says that all is deleted, and there are %d bytes", p.kept())
	}
	p.within(3*time.Minute, "all is gone", func() bool { return p.kept() == 0 })
	t.Logf("gone after %v", time.Since(began))
}

// reading starts the drive in the foreground with this line, and returns what ends it.
func (p *person) reading(file string, words ...string) func() {
	p.Helper()
	r, said, ends := p.begin(file, words...)
	p.soon("it is up", func() bool { _, code := p.run("status", "--up"); return code == 0 })
	return func() { p.stop(r, said, ends) }
}

// TestRunKeepsWhatIsHere starts the drive with --offline for a folder that is here already, as somebody chose it by hand, and then with other letters.
// It does not come again.
func TestRunKeepsWhatIsHere(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: time.Now().Add(-time.Hour)})
	file, here := p.secret(), func() bool { return p.offline() == its+" here" }
	end := p.reading(file, "finance/doc")
	p.soon("it is ready", p.ready)
	p.want(0, "", "offline", "on", its)
	p.soon("it is here", here)
	end()
	p.fake.Counts()
	for _, name := range []string{its, "finance/documents/plans"} {
		end = p.reading(file, "--offline", name, "finance/doc")
		p.soon("it is here", here)
		end()
		if c := p.fake.Counts(); c["read"] > 0 {
			t.Errorf("--offline %s: %d files were downloaded again", name, c["read"])
		}
	}
}

// TestRunWithoutAnyNames starts the drive with --offline, then with a line that names nothing at all, and then with one that names only a library.
func TestRunWithoutAnyNames(t *testing.T) {
	const its = "Finance/Documents/Plans"
	p := newPerson(t)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: time.Now().Add(-time.Hour)})
	file := p.secret()
	end := p.reading(file, "--offline", its, "finance/doc")
	p.soon("it is here", func() bool { return p.offline() == its+" here" })
	end()
	r, said := p.command("run"), &lockedText{}
	r.Stdout, r.Stderr = said, said
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	ends := ending(r)
	p.soon("it is ready", p.ready)
	if now := p.offline(); now != its+" here" || p.kept() == 0 {
		t.Errorf("after a run without names: %q, %d bytes", now, p.kept())
	}
	p.stop(r, said, ends)
	end = p.reading(file, "finance/doc")
	p.soon("it is ready", p.ready)
	p.soon("nothing is kept", func() bool { return p.offline() == "" && p.kept() == 0 })
	end()
}

// TestKeptForNobodyElse looks at who can read what is kept, in a shell that lets everybody read what it writes.
func TestKeptForNobodyElse(t *testing.T) {
	p := stocked(t)
	p.want(0, "", "down")
	c := p.command()
	c.Path, c.Args = "/bin/sh", []string{"sh", "-c", "umask 000; " + program + " up; " + program + " offline on Finance/Documents/Plans"}
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	p.soon("it is here", func() bool { return p.offline() == "Finance/Documents/Plans here" })
	seen := 0
	if err := filepath.WalkDir(p.home+"/.cache/spoondrive/kept", func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		is, err := d.Info()
		if seen++; err == nil && is.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v", at, is.Mode())
		}
		return err
	}); err != nil || seen < 5 {
		t.Errorf("%d seen, %v", seen, err)
	}
}

// TestOnWhileALargeFolderGoes turns another library on while a large folder is deleted.
func TestOnWhileALargeFolderGoes(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	all, _ := filepath.Glob(p.home + "/.cache/spoondrive/kept/*")
	if len(all) != 1 {
		t.Fatalf("%q", all)
	}
	p.want(0, "", "down")
	const n = 500_000
	var wait sync.WaitGroup
	for w := range 16 {
		wait.Go(func() {
			for i := w; i < n; i += 16 {
				sum := sha256.Sum256([]byte(fmt.Sprint(i)))
				id := hex.EncodeToString(sum[:])
				_ = os.MkdirAll(all[0]+"/"+id[:2], 0o700)
				if err := os.WriteFile(all[0]+"/"+id[:2]+"/"+id, []byte("x"), 0o600); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wait.Wait()
	// So that nothing looks through it before the command does.
	p.fake.SignOut()
	p.run("up")
	began := time.Now()
	slow := make(chan string, 2)
	go func() {
		time.Sleep(2 * time.Second)
		at := time.Now()
		if _, code := p.run("status"); code != 0 || time.Since(at) > 5*time.Second {
			slow <- fmt.Sprintf("status meanwhile took %v and ended with %d", time.Since(at), code)
		}
		// Others change their settings meanwhile, and that has nothing to do with this folder. That nobody is signed in is said too.
		at = time.Now()
		if out, code := p.run("on", "design/assets"); code != 0 && code != 3 || time.Since(at) > 9*time.Second {
			slow <- fmt.Sprintf("on meanwhile took %v and ended with %d: %s", time.Since(at), code, out)
		}
		close(slow)
	}()
	out, code := p.run("offline", "off", "Finance/Documents/Plans")
	t.Logf("it took %v: %d %s", time.Since(began), code, out)
	if code != 0 {
		t.Errorf("it ended with %d", code)
	}
	for said := range slow {
		t.Error(said)
	}
	if code == 0 && p.kept() > 0 {
		t.Errorf("it says that all is deleted, and there are %d bytes", p.kept())
	}
	p.within(3*time.Minute, "all is gone", func() bool { return p.kept() == 0 })
}

// TestRunWithTheSameLineAfterAnotherChoice starts the drive twice with the same line, and somebody has chosen another folder by hand in between.
func TestRunWithTheSameLineAfterAnotherChoice(t *testing.T) {
	const its, other = "Finance/Documents/Plans", "Finance/Documents/Other"
	p := newPerson(t)
	day := time.Now().Add(-time.Hour)
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("one\n"), Modified: day})
	p.fake.Put(docs+"/Other/b.txt", fakepoint.File{Data: []byte("two\n"), Modified: day})
	file := p.secret()
	line := func(words ...string) func() {
		r, said, ends := p.begin(file, words...)
		p.soon("it is up", p.ready)
		return func() { p.stop(r, said, ends) }
	}
	end := line("--offline", its, "finance/doc")
	p.soon("the folder is here", func() bool { return p.offline() == its+" here" })
	// Somebody takes that one back and has another one, and the next start has the same line.
	p.want(0, "", "offline", "off", its)
	p.want(0, "", "offline", "on", other)
	end()
	end = line("--offline", its, "finance/doc")
	p.soon("both are here", func() bool { return p.offline() == other+" here|"+its+" here" })
	end()
}

// TestOfflineWithoutAFolderForIt has a file where the folder for what is kept would be.
func TestOfflineWithoutAFolderForIt(t *testing.T) {
	p := stocked(t)
	if err := os.WriteFile(p.home+"/.cache/spoondrive/kept", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(1, "the folder for it on this disk cannot be used", "offline", "on", "Finance/Documents/Plans")
	if now := p.status().Libraries[0].Offline; len(now) != 1 || !strings.Contains(now[0].Why, "on this disk") {
		t.Errorf("%+v", now)
	}
}
