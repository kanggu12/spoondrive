//go:build !windows

package mount

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// desktop stands for the helper on Windows. shows are the folders that Explorer has open.
type desktop struct {
	mu      sync.Mutex
	shows   []string
	again   []string
	starts  int
	closed  int
	breaks  bool
	without bool
	// slow is how long Windows takes to say what is open, and went is called when a window goes somewhere else.
	slow time.Duration
	went func(to string)
}

const inWindows = `\\wsl.localhost\Ubuntu\home\minji\SharePoint`

func (w *desktop) Windows() ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.breaks {
		return nil, errors.New("Windows does not answer")
	}
	all := slices.Clone(w.shows)
	w.mu.Unlock()
	// By now a window can be somewhere else.
	time.Sleep(w.slow)
	w.mu.Lock()
	return all, nil
}

func (w *desktop) Again(at string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.again = append(w.again, at)
	return nil
}

func (w *desktop) Goes(at, to string) error {
	w.mu.Lock()
	went := w.went
	for i, one := range w.shows {
		if one == at {
			w.shows[i] = to
		}
	}
	w.mu.Unlock()
	if went != nil {
		went(to)
	}
	return nil
}

func (w *desktop) Close() { w.mu.Lock(); defer w.mu.Unlock(); w.closed++ }

func (w *desktop) set(change func()) { w.mu.Lock(); defer w.mu.Unlock(); change() }

// until waits for all of these to be read again.
func (w *desktop) until(t *testing.T, most time.Duration, want ...string) {
	t.Helper()
	began := time.Now()
	for {
		w.mu.Lock()
		got := slices.Clone(w.again)
		w.mu.Unlock()
		if !slices.ContainsFunc(want, func(one string) bool { return !slices.Contains(got, one) }) {
			t.Logf("after %s", time.Since(began).Round(100*time.Millisecond))
			return
		}
		if time.Since(began) > most {
			t.Errorf("after %s Explorer has read %q again, and not all of %q", most, got, want)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// onWSL has the next drive believe that it is on WSL, with this helper.
func onWSL(t *testing.T, w *desktop) {
	t.Helper()
	was, wasOn := helperOf, windows
	helperOf = func(string) (talker, string, error) {
		// As slow as Windows is.
		time.Sleep(time.Second)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.starts++
		if w.without {
			return nil, "", errors.New("there is no Windows")
		}
		return w, inWindows, nil
	}
	windows = true
	t.Cleanup(func() {
		// The drive is gone, and a helper that was on its way has come.
		time.Sleep(1100 * time.Millisecond)
		helperOf, windows = was, wasOn
	})
}

// TestInExplorer has a folder open in Explorer, which gets to it through the program init of WSL and does not listen to it on Linux.
func TestInExplorer(t *testing.T) {
	there := inWindows + `\Finance\Documents\Quarter 3`
	other := strings.Replace(there, "wsl.localhost", "wsl$", 1)
	w := &desktop{shows: []string{`\\server\share`, inWindows, there, other}}
	onWSL(t, w)
	folder, m, fake, all := setup(t)
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	if err := lib.Drive.Allow([]string{"Quarter 3"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	put := func(name, data string) {
		fake.Put(docs+"/Quarter 3/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
	}
	put("There.txt", "one")
	// A program of Linux that lists it starts nothing on Windows.
	names(t, at)
	time.Sleep(3 * time.Second)
	w.set(func() {
		if w.starts != 0 {
			t.Error("there is a helper on Windows, and no program of Windows has asked for anything")
		}
	})
	windowOn(t, at, "init").ends()
	listensNow(t, m, "Quarter 3", true)
	is := func(want bool, name string, size int64) {
		t.Helper()
		if got, err := os.Stat(filepath.Join(at, name)); (err == nil) != want || want && got.Size() != size {
			t.Errorf("what Explorer reads of %s then is the old state: %v %v", name, got, err)
		}
	}
	// Explorer asks for a name before it is there, and the kernel remembers that for a while.
	is(false, "From somebody.txt", 0)
	is(true, "There.txt", 3)
	put("From somebody.txt", "one")
	put("There.txt", "two and more")
	w.until(t, 30*time.Second, there, other)
	is(true, "From somebody.txt", 3)
	is(true, "There.txt", 12)
	w.set(func() { w.again = nil })
	fake.Remove(docs + "/Quarter 3/From somebody.txt")
	w.until(t, 30*time.Second, there, other)
	is(false, "From somebody.txt", 0)
	// What a program of Linux does Windows does not hear either.
	w.set(func() { w.again = nil })
	if err := os.WriteFile(filepath.Join(at, "Mine.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.until(t, 5*time.Second, there, other)
	w.set(func() {
		if slices.Contains(w.again, inWindows) || len(w.again) > 4 {
			t.Errorf("for one file it has read %q again", w.again)
		}
		if w.starts != 1 || w.closed != 0 {
			t.Errorf("there were %d helpers, and %d have ended", w.starts, w.closed)
		}
		w.shows = nil
	})
	listensNow(t, m, "Quarter 3", false)
}

// TestAWindowOfWindowsGoesAlong has somebody else move the folder that Explorer shows, twice, while Windows takes its time to say what is
// open. The window lists the folder at its new place, and hears of what comes there after that.
func TestAWindowOfWindowsGoesAlong(t *testing.T) {
	const in = inWindows + `\Finance\Documents\`
	w := &desktop{slow: 700 * time.Millisecond}
	onWSL(t, w)
	folder, m, fake, _ := setup(t)
	put := func(p string) {
		fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("a"), Modified: time.Now()})
	}
	at := func(p string) string { return filepath.Join(folder, "Finance", "Documents", p) }
	went := make(chan string, 10)
	w.set(func() {
		w.shows = []string{in + "Quarter 3"}
		w.went = func(to string) { went <- to }
	})
	windowOn(t, at("Quarter 3"), "init").ends()
	listensNow(t, m, "Quarter 3", true)
	was := "Quarter 3"
	for i := range 2 {
		now := fmt.Sprintf("Quarter 3, %d", i)
		if !fake.Move(docs+"/"+was, docs+"/"+now) {
			t.Fatal("it did not move")
		}
		select {
		case to := <-went:
			if to != in+now {
				t.Fatalf("the window goes to %s", to)
			}
		case <-time.After(60 * time.Second):
			t.Fatal("the window stays where it was")
		}
		// Explorer takes a moment more or less until it has listed the folder.
		time.Sleep(time.Duration(i) * 500 * time.Millisecond)
		windowOn(t, at(now), "init").ends()
		time.Sleep(3 * time.Second)
		w.set(func() { w.again = nil })
		put(now + "/New.txt")
		w.until(t, 30*time.Second, in+now)
		was = now
	}
}

// TestAWindowGoesAlongFromAFolderThatTheKernelHasForgotten has the folder that Explorer shows move, or the one above it, after the kernel has
// forgotten it. A window of Windows keeps nothing open on Linux, so this can come at any time.
func TestAWindowGoesAlongFromAFolderThatTheKernelHasForgotten(t *testing.T) {
	const in = inWindows + `\Finance\Documents\`
	for _, c := range []struct{ name, shows, moves, to, now string }{
		{"the folder", "Quarter 3", "Quarter 3", "Quarter 3 again", "Quarter 3 again"},
		{"the one above", "Work/Today", "Work", "Works", "Works/Today"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := &desktop{}
			onWSL(t, w)
			folder, m, fake, all := setup(t)
			lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
			put := func(p string) {
				fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("a"), Modified: time.Now()})
			}
			at := func(p string) string { return filepath.Join(folder, "Finance", "Documents", filepath.FromSlash(p)) }
			windows := func(p string) string { return in + strings.ReplaceAll(p, "/", `\`) }
			put(c.shows + "/Alpha.txt")
			went := make(chan string, 10)
			w.set(func() {
				w.shows = []string{windows(c.shows)}
				w.went = func(to string) { went <- to }
			})
			windowOn(t, at(c.shows), "init").ends()
			listensNow(t, m, c.shows, true)
			// What the kernel does when it needs the memory, or when somebody asks for the name at the wrong moment.
			above := m.known(lib, "")
			for until := time.Now().Add(10 * time.Second); above.GetChild(c.moves) != nil; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(until) {
					t.Fatal("the kernel keeps it")
				}
				above.NotifyEntry(c.moves)
			}
			if !fake.Move(docs+"/"+c.moves, docs+"/"+c.to) {
				t.Fatal("it did not move")
			}
			select {
			case to := <-went:
				if to != windows(c.now) {
					t.Fatalf("the window goes to %s", to)
				}
			case <-time.After(60 * time.Second):
				t.Fatal("the window stays where it was")
			}
			// It hears of what comes at the new place.
			windowOn(t, at(c.now), "init").ends()
			time.Sleep(3 * time.Second)
			w.set(func() { w.again = nil })
			put(c.now + "/New.txt")
			w.until(t, 30*time.Second, windows(c.now))
		})
	}
}

// TestAWindowOpensRightBeforeTheNews has a folder in view on Linux for some time when Explorer opens it too. Something is new in it before the drive
// has looked who shows it.
func TestAWindowOpensRightBeforeTheNews(t *testing.T) {
	const there = inWindows + `\Finance\Documents\Quarter 3`
	w := &desktop{}
	onWSL(t, w)
	folder, m, fake, all := setup(t)
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	if err := lib.Drive.Allow([]string{"Quarter 3"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	windowOn(t, at, "nautilus")
	// Somebody was here from Windows a moment ago, so there is a helper.
	windowOn(t, at, "init").ends()
	listensNow(t, m, "Quarter 3", true)
	for i, news := range []func() error{
		func() error { return os.WriteFile(filepath.Join(at, "Mine.txt"), []byte("mine"), 0o644) },
		func() error {
			fake.Put(docs+"/Quarter 3/Theirs.txt", fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
			// This is what the drive does every few seconds.
			_, _, _, err := lib.Drive.Latest(t.Context(), "Quarter 3")
			lib.Drive.MakeSure(t.Context(), "Quarter 3/Theirs.txt")
			return err
		},
	} {
		w.set(func() { w.shows, w.again = nil, nil })
		// By now it looks only now and then who shows a folder.
		time.Sleep(mayLook + latest)
		w.set(func() { w.shows = []string{there} })
		windowOn(t, at, "init").ends()
		if err := news(); err != nil {
			t.Fatal(i, err)
		}
		w.until(t, latest/2, there)
	}
}

// TestNoHelper has a Windows that does not start the helper, and one that stops to answer. Nobody tries again at once.
func TestNoHelper(t *testing.T) {
	w := &desktop{without: true}
	onWSL(t, w)
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	window := windowOn(t, at, "init")
	listensNow(t, m, "Quarter 3", true)
	fake.Put(docs+"/Quarter 3/New.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	// Those of Linux hear all of it.
	window.until(t, 30*time.Second, "came New.txt 1")
	w.set(func() {
		if w.starts != 1 {
			t.Errorf("the helper was started %d times", w.starts)
		}
		w.without, w.breaks = false, true
	})
	l := &m.tree.lookers
	l.mu.Lock()
	if time.Until(l.windows.later) < notNow/2 {
		t.Errorf("after one that did not start, the next try is in %s", time.Until(l.windows.later))
	}
	l.mu.Unlock()
	// Windows can be busy once, and another helper starts soon. When that one does not answer either, there is something wrong.
	for i, most := range []time.Duration{soon, notNow} {
		l.mu.Lock()
		l.windows.later, l.windows.listed = time.Now(), time.Now()
		l.mu.Unlock()
		for until := time.Now().Add(25 * time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
			done := false
			w.set(func() { done = w.closed > i })
			if done {
				break
			}
		}
		w.set(func() {
			if w.starts != i+2 || w.closed != i+1 {
				t.Errorf("the helper was started %d times, and has ended %d times", w.starts, w.closed)
			}
		})
		time.Sleep(100 * time.Millisecond)
		l.mu.Lock()
		if next := time.Until(l.windows.later); next > most || next < most/2 || l.windows.helper != nil {
			t.Errorf("the next try is in %s, and not in %s", next, most)
		}
		l.mu.Unlock()
	}
}

// TestExplorerOfWSL has a real window of Explorer open on a folder of a real WSL while somebody else changes that on the server. Nobody
// touches the window.
func TestExplorerOfWSL(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	folder, _, fake, _ := setup(t)
	put := func(name, data string) {
		fake.Put(docs+"/Quarter 3/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
	}
	// Two that are there have no place in the count of the test.
	for _, name := range []string{"보고서 최종.pdf", "[draft] plan #2 100%.docx"} {
		fake.Remove(docs + "/Quarter 3/" + name)
	}
	// Windows says nothing of a folder of Linux by itself, and so nobody knows what it does there while a name is being changed.
	inExplorer(t, filepath.Join(folder, "Finance", "Documents", "Quarter 3"), &habits{}, put, func(name string) { fake.Remove(docs + "/Quarter 3/" + name) })
}

// TestExplorerOfWSLGoesAlong has somebody else move the folder that such a window shows.
func TestExplorerOfWSLGoesAlong(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	folder, _, fake, _ := setup(t)
	windowGoesAlong(t, fake, filepath.Join(folder, "Finance", "Documents"))
}
