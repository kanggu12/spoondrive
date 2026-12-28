package mount

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// told is what Explorer would hear.
type told struct {
	mu  sync.Mutex
	all []string
}

func (h *told) hear(event uintptr, at string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := map[uintptr]string{fileCame: "came", fileGone: "gone", folderCame: "folder came", folderGone: "folder gone", folderOther: "another folder", fileOther: "another file"}
	h.all = append(h.all, names[event]+" "+at)
}

// until waits for something to be told, and returns how long that took.
func (h *told) until(t *testing.T, most time.Duration, want ...string) {
	t.Helper()
	began := time.Now()
	for {
		h.mu.Lock()
		got := slices.Clone(h.all)
		h.mu.Unlock()
		if !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) }) {
			t.Logf("%q after %s", want, time.Since(began).Round(100*time.Millisecond))
			break
		}
		if time.Since(began) > most {
			t.Errorf("after %s it was told %q, and not %q", most, got, want)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.mu.Lock()
	h.all = nil
	h.mu.Unlock()
}

// look keeps a folder open as a window of Explorer does.
func look(t *testing.T, at string) (leave func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(at)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(h) }
}

func namesIn(t *testing.T, at string) (all []string) {
	t.Helper()
	entries, err := os.ReadDir(at)
	if err != nil {
		t.Error(err)
	}
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return all
}

// TestInView has a folder open while somebody else changes it on the server.
func TestInView(t *testing.T) {
	m, fake := lettered(t)
	var h told
	m.letters.views.tell = h.hear
	root := filepath.Join(m.Folder(), "Finance", "Documents")
	at := filepath.Join(root, "Quarter 3")
	leave := look(t, at)
	first := namesIn(t, at)
	put := func(name string, data string) {
		fake.Put(docs+"/Quarter 3/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
	}
	put("From somebody.txt", "one")
	put("새 폴더/안.txt", "one")
	h.until(t, 30*time.Second, "came "+filepath.Join(at, "From somebody.txt"), "folder came "+filepath.Join(at, "새 폴더"))
	// Whoever is told looks at once, and finds it.
	if got := namesIn(t, at); len(got) != len(first)+2 || !slices.Contains(got, "From somebody.txt") {
		t.Errorf("there is %q", got)
	}
	put("From somebody.txt", "two and more")
	h.until(t, 30*time.Second, "another file "+filepath.Join(at, "From somebody.txt"))
	if i, err := os.Stat(filepath.Join(at, "From somebody.txt")); err != nil || i.Size() != 12 {
		t.Errorf("%v %v", i, err)
	}
	fake.Remove(docs + "/Quarter 3/From somebody.txt")
	h.until(t, 30*time.Second, "gone "+filepath.Join(at, "From somebody.txt"))
	for i := range few + 20 {
		put(fmt.Sprintf("many %d.txt", i), "x")
	}
	h.until(t, 45*time.Second, "another folder "+at)
	leave()

	// Nobody looks any more, and nobody asks.
	time.Sleep(3 * time.Second)
	fake.Counts()
	put("Late.txt", "x")
	time.Sleep(15 * time.Second)
	if asked := fake.Counts(); asked["api"]+asked["list"] != 0 {
		t.Errorf("nobody looks, and it asked: %v", asked)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.all) != 0 {
		t.Errorf("nobody looks, and it was told %q", h.all)
	}
}

// TestInViewLibraries takes libraries on and off the drive while Explorer shows them.
func TestInViewLibraries(t *testing.T) {
	m, _ := lettered(t)
	time.Sleep(answersItself + 500*time.Millisecond)
	var h told
	m.letters.views.tell = h.hear
	lib, _ := m.tree.library("Finance", "Documents")
	more, site := lib, lib
	more.Name, site.Name = "Finance/Plans", "Design/Assets"
	m.Set([]Library{lib, more})
	h.until(t, 5*time.Second, "another folder "+m.letter+`\Finance`)
	m.Set([]Library{lib, more, site})
	h.until(t, 5*time.Second, "another folder "+m.letter+`\`)
	m.Set([]Library{lib, more, site})
	time.Sleep(answersItself + 500*time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.all) != 0 {
		t.Errorf("nothing is another, and it was told %q", strings.Join(h.all, ", "))
	}
}
