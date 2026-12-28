//go:build !windows

package mount

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// hears waits until a window has heard all of these.
func (w *window) hears(t *testing.T, most time.Duration, want ...string) {
	t.Helper()
	for until := time.Now().Add(most); ; time.Sleep(100 * time.Millisecond) {
		said := w.said()
		missing := slices.DeleteFunc(slices.Clone(want), func(one string) bool {
			return slices.ContainsFunc(said, func(s string) bool { return strings.HasPrefix(s, one) })
		})
		if len(missing) == 0 {
			return
		}
		if time.Now().After(until) {
			t.Errorf("it never heard %q, only %q", missing, said)
			return
		}
	}
}

// another has the drive start something else as its herald, or wait for it another time.
func (h *herald) another(waits time.Duration, is func() *exec.Cmd) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waits, h.is = waits, is
}

// TestNewsThatNobodyHears has somebody else save a file while the window of a person hears nothing. A program may not delete that version then.
func TestNewsThatNobodyHears(t *testing.T) {
	for _, why := range []string{"it is heard", "there is no herald", "the window is closed"} {
		t.Run(why, func(t *testing.T) {
			at, m, fake, lib, _ := deletable(t)
			if why == "there is no herald" {
				m.tree.herald.another(0, func() *exec.Cmd { return exec.Command("/nonexistent/spoondrive", "herald") })
			}
			w := windowOn(t, at, "nautilus")
			listensNow(t, m, "Quarter 3", true)
			if why == "the window is closed" {
				time.Sleep(1500 * time.Millisecond)
				w.ends()
			}
			fake.Put(docs+"/Quarter 3/Dear.txt", fakepoint.File{Data: []byte("another"), Modified: time.Now()})
			lib.Drive.Awake()
			time.Sleep(8 * time.Second)
			err := exec.Command("rm", filepath.Join(at, "Dear.txt")).Run()
			if _, there := fake.Has(docs + "/Quarter 3/Dear.txt"); there != (why != "it is heard") {
				t.Errorf("rm: %v, and it is there: %v", err, there)
			}
		})
	}
}

// TestSizeOfAFileThatIsBack has the herald come for a file that is gone and that a program has made again meanwhile. What the program adds
// goes to the end of its own file.
func TestSizeOfAFileThatIsBack(t *testing.T) {
	at, m, fake, _, in := deletable(t)
	f, err := os.OpenFile(filepath.Join(at, "Log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("0123456789", 100)
	if _, err := f.WriteString(want); err != nil {
		t.Fatal(err)
	}
	// The kernel asks for the name anew after a second.
	time.Sleep(1200 * time.Millisecond)
	for _, what := range []deed{gone, came} {
		if err := m.tree.herald.tell(errand{order{Deed: what, In: at, Name: "Log.txt"}, in, drive.Entry{Name: "Log.txt", Size: 4}}); err == nil {
			t.Errorf("%v was done", what)
		}
		if is, err := f.Stat(); err != nil || is.Size() != int64(len(want)) {
			t.Errorf("after %v the program sees %d bytes in its own file: %v", what, is.Size(), err)
		}
		if _, err := f.WriteString("END"); err != nil {
			t.Fatal(err)
		}
		want += "END"
		time.Sleep(1200 * time.Millisecond)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if data, _ := fake.Has(docs + "/Quarter 3/Log.txt"); string(data) == want {
			return
		} else if time.Now().After(until) {
			t.Fatalf("the server has %d bytes and not %d: %.20q", len(data), len(want), data)
		}
	}
}

// TestAHeraldThatIsLate has one end only after the next one has begun. The drive still knows that one.
func TestAHeraldThatIsLate(t *testing.T) {
	_, m, _, _, _ := deletable(t)
	h := &m.tree.herald
	// What it has started holds its output for 3 seconds.
	h.another(time.Second, func() *exec.Cmd { return exec.Command("sh", "-c", "sleep 3 & wait") })
	meet := errand{order: order{Deed: meets, In: h.folder}}
	if err := h.tell(meet); err == nil {
		t.Fatal("it said its number")
	}
	h.another(time.Second, nil)
	if err := h.tell(meet); err != nil {
		t.Fatal(err)
	}
	thread := h.thread.Load()
	time.Sleep(4 * time.Second)
	if now := h.thread.Load(); now != thread || thread == 0 {
		t.Errorf("the drive knew %d, and now %d", thread, now)
	}
}

// TestNewsWait has a program hold a folder for longer than the herald waits, while there are news in it.
func TestNewsWait(t *testing.T) {
	at, m, fake, lib, _ := deletable(t)
	m.tree.herald.another(time.Second, nil)
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	fake.Break(fakepoint.Faults{Slow: 6 * time.Second})
	done := make(chan error, 1)
	go func() { done <- exec.Command("rm", filepath.Join(at, "Dear.txt")).Run() }()
	time.Sleep(500 * time.Millisecond)
	fake.Break(fakepoint.Faults{})
	fake.Put(docs+"/Quarter 3/New.txt", fakepoint.File{Data: []byte("one"), Modified: time.Now()})
	lib.Drive.Awake()
	if err := <-done; err != nil {
		t.Errorf("rm: %v", err)
	}
	w.hears(t, 40*time.Second, "came New.txt")
}

// TestOneKindBecomesAnother has a folder take the place of a file, and only then somebody deletes the folder that is in view itself.
func TestOneKindBecomesAnother(t *testing.T) {
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	fake.Put(docs+"/Quarter 3/Thing", fakepoint.File{Data: []byte("one"), Modified: time.Now()})
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	time.Sleep(12 * time.Second)
	w.forget()
	fake.Remove(docs + "/Quarter 3/Thing")
	fake.Put(docs+"/Quarter 3/Thing/in.txt", fakepoint.File{Data: []byte("one"), Modified: time.Now()})
	w.hears(t, 30*time.Second, "gone Thing", "folder came Thing")
	// Nobody looks at the folder above, whose list still has it.
	fake.Remove(docs + "/Quarter 3")
	w.hears(t, 80*time.Second, "itself gone")
}

// TestConflictInView has a program here save a file that somebody else has changed since it was opened. The drive puts the two beside each
// other, and no program did that, so the window has to be told.
func TestConflictInView(t *testing.T) {
	at, m, fake, _, _ := deletable(t)
	f, err := os.OpenFile(filepath.Join(at, "Dear.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	fake.Put(docs+"/Quarter 3/Dear.txt", fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
	if _, err := f.WriteAt([]byte("mine"), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	w.hears(t, 45*time.Second, "came Dear (conflict")
}
