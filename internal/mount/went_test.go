//go:build !windows

package mount

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// worker is a shell that stays in a folder, as the one of a person does.
func worker(t *testing.T, in string) (does func(script string) string) {
	t.Helper()
	c := exec.Command("sh")
	c.Dir = in
	to, _ := c.StdinPipe()
	from, _ := c.StdoutPipe()
	c.Stderr = c.Stdout
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		to.Close()
		_ = c.Wait()
	})
	return func(script string) string {
		t.Helper()
		if _, err := to.Write([]byte("{ " + script + "; } 2>&1; echo '<end>'\n")); err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		for buf := make([]byte, 4096); !strings.HasSuffix(said.String(), "<end>\n"); {
			n, err := from.Read(buf)
			if err != nil {
				t.Fatalf("the shell has ended after %q", said.String())
			}
			said.Write(buf[:n])
		}
		return strings.TrimSpace(strings.TrimSuffix(said.String(), "<end>\n"))
	}
}

// TestSomebodyMovesAFolderInView has a window and a shell in a folder while somebody else gives that another name, or moves it or one above it.
func TestSomebodyMovesAFolderInView(t *testing.T) {
	for _, c := range []struct {
		name, moves, to, in, now string
		saves                    bool
	}{
		{"another name", "Quarter 3", "Third quarter", "Quarter 3", "Third quarter", true},
		{"another folder", "Work/Now", "Archive/Old", "Work/Now", "Archive/Old", true},
		{"the one above", "Work", "Works", "Work/Now", "Works/Now", true},
		{"for reading only", "Work", "Works", "Work/Now", "Works/Now", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			folder, m, fake, all := setup(t)
			lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
			for _, one := range []string{"Work/Now/Plan.txt", "Archive/Note.txt", "Quarter 3/Plan.txt"} {
				fake.Put(docs+"/"+one, fakepoint.File{Data: []byte("plan"), Modified: time.Now().Add(-time.Hour)})
			}
			if c.saves {
				if err := lib.Drive.Allow([]string{""}, t.TempDir(), teller(t)); err != nil {
					t.Fatal(err)
				}
			}
			root := filepath.Join(folder, "Finance", "Documents")
			w := windowOn(t, filepath.Join(root, c.in), "nautilus")
			above := windowOn(t, filepath.Join(root, path.Dir(c.moves)), "nautilus")
			listensNow(t, m, c.in, true)
			does := worker(t, filepath.Join(root, c.in))
			if !fake.Move(docs+"/"+c.moves, docs+"/"+c.to) {
				t.Fatal("it did not move")
			}
			lib.Drive.Awake()
			above.until(t, 30*time.Second, "folder from "+path.Base(c.moves))
			listensNow(t, m, c.now, true)
			if got, want := does("readlink /proc/self/cwd"), filepath.Join(root, c.now); got != want {
				t.Errorf("the shell is in %q and not in %q", got, want)
			}
			// What comes next is seen without a click.
			fake.Put(docs+"/"+c.now+"/New.txt", fakepoint.File{Data: []byte("new"), Modified: time.Now()})
			lib.Drive.Awake()
			w.hears(t, 45*time.Second, "came New.txt")
			if !c.saves {
				if got := does("cat New.txt"); got != "new" {
					t.Errorf("the shell saw %q", got)
				}
				return
			}
			if got := does("cat New.txt; echo mine >Mine.txt; ls Mine.txt New.txt Plan.txt"); got != "newMine.txt\nNew.txt\nPlan.txt" {
				t.Errorf("the shell saw %q", got)
			}
			sent(t, lib.Drive)
			if data, there := fake.Has(docs + "/" + c.now + "/Mine.txt"); !there || string(data) != "mine\n" {
				t.Errorf("the server has %q of what the shell wrote: %v", data, there)
			}
			if said := w.said(); slices.Contains(said, "itself gone") {
				t.Errorf("the window heard %q", said)
			}
			// Nobody else finds it where it was.
			if _, err := os.Stat(filepath.Join(root, c.moves)); !os.IsNotExist(err) {
				t.Errorf("under the old name: %v", err)
			}
			if got := names(t, filepath.Join(root, path.Dir(c.to))); !slices.Contains(got, path.Base(c.to)) {
				t.Errorf("there is %q", got)
			}
		})
	}
}

// TestSomebodyMovesAFolderThatIsKnownThere has a program find the folder under its new name before the window has gone along.
func TestSomebodyMovesAFolderThatIsKnownThere(t *testing.T) {
	folder, m, fake, all := setup(t)
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	if err := lib.Drive.Allow([]string{""}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(folder, "Finance", "Documents")
	w := windowOn(t, filepath.Join(root, "Quarter 3"), "nautilus")
	listensNow(t, m, "Quarter 3", true)
	fake.Move(docs+"/Quarter 3", docs+"/Third")
	for until := time.Now().Add(40 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(root, "Third")); err == nil {
			break
		} else if time.Now().After(until) {
			t.Fatal(err)
		}
	}
	worker(t, filepath.Join(root, "Third"))
	lib.Drive.Awake()
	// It is one or the other, and the window does not stay on something that is not there.
	for until := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if said := w.said(); slices.Contains(said, "itself gone") || slices.Contains(said, "itself moved") {
			break
		} else if time.Now().After(until) {
			t.Fatalf("the window heard %q", said)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Third")); err != nil {
		t.Error(err)
	}
}

// TestSomebodyDeletesAFolderInHand has a program work in a folder that somebody else deletes. Its window stays for as long as that takes.
func TestSomebodyDeletesAFolderInHand(t *testing.T) {
	folder, m, fake, all := setup(t)
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	if err := lib.Drive.Allow([]string{""}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	fake.Put(docs+"/Quarter 3/Dear.txt", fakepoint.File{Data: []byte("dear"), Modified: time.Now().Add(-time.Hour)})
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	f, err := os.OpenFile(filepath.Join(at, "Dear.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("DEAR"), 0); err != nil {
		t.Fatal(err)
	}
	fake.Recycle(docs + "/Quarter 3")
	lib.Drive.Awake()
	time.Sleep(20 * time.Second)
	if said := w.said(); slices.Contains(said, "itself gone") {
		t.Errorf("somebody works in it, and the window heard %q", said)
	}
	if err := f.Close(); err != nil {
		t.Errorf("save: %v", err)
	}
	for until := time.Now().Add(40 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if data, _ := fake.Has(docs + "/Quarter 3/Dear.txt"); string(data) == "DEAR" {
			break
		} else if time.Now().After(until) {
			t.Fatalf("the server has %q", data)
		}
	}
	if data, err := os.ReadFile(filepath.Join(at, "Dear.txt")); err != nil || string(data) != "DEAR" {
		t.Errorf("in the folder is %q: %v", data, err)
	}
}
