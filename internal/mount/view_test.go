//go:build !windows

package mount

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"golang.org/x/sys/unix"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// listen is a window of a file manager: it lists a folder, and says what the system tells it of that until its input ends.
func listen(folder string) error {
	if name := os.Getenv("SPOONDRIVE_TEST_NAME"); name != "" {
		// Each thread has a name of its own. The drive sees the one that asks, which stays the same from here on, and of a program that
		// listens it sees the first.
		runtime.LockOSThread()
		for _, thread := range []string{"self", "thread-self"} {
			if err := os.WriteFile("/proc/"+thread+"/comm", []byte(name), 0); err != nil {
				return err
			}
		}
	}
	in, err := unix.InotifyInit1(unix.IN_CLOEXEC)
	if err != nil {
		return err
	}
	if _, err := unix.InotifyAddWatch(in, folder, unix.IN_ALL_EVENTS&^(unix.IN_OPEN|unix.IN_ACCESS|unix.IN_CLOSE_NOWRITE)); err != nil {
		return err
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, e := range entries {
		// It shows the size of each.
		if _, err := e.Info(); err != nil {
			return err
		}
	}
	fmt.Println("listens")
	go func() {
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(0)
	}()
	words := []struct {
		mask uint32
		word string
	}{{unix.IN_CREATE, "came"}, {unix.IN_DELETE, "gone"}, {unix.IN_MODIFY, "changed"}, {unix.IN_CLOSE_WRITE, "closed"}, {unix.IN_ATTRIB, "touched"}, {unix.IN_MOVED_FROM, "from"},
		{unix.IN_MOVED_TO, "to"}, {unix.IN_DELETE_SELF, "itself gone"}, {unix.IN_MOVE_SELF, "itself moved"}, {unix.IN_IGNORED, "ignored"}, {unix.IN_Q_OVERFLOW, "too many"}}
	buf := make([]byte, 64<<10)
	for {
		n, err := unix.Read(in, buf)
		if err != nil {
			return err
		}
		for i := 0; i < n; {
			mask, long := binary.LittleEndian.Uint32(buf[i+4:]), int(binary.LittleEndian.Uint32(buf[i+12:]))
			name := strings.TrimRight(string(buf[i+16:i+16+long]), "\x00")
			i += 16 + long
			for _, w := range words {
				if mask&w.mask == 0 {
					continue
				}
				kind := ""
				if mask&unix.IN_ISDIR != 0 {
					kind = "folder "
				}
				size := ""
				if w.mask == unix.IN_CREATE || w.mask == unix.IN_CLOSE_WRITE || w.mask == unix.IN_ATTRIB {
					// What a file manager does at once.
					if is, err := os.Lstat(filepath.Join(folder, name)); err != nil {
						size = " missing"
					} else if !is.IsDir() {
						size = fmt.Sprintf(" %d", is.Size())
					}
				}
				fmt.Println(strings.TrimSpace(kind + w.word + " " + name + size))
			}
		}
	}
}

// window is such a program while it runs.
type window struct {
	mu   sync.Mutex
	all  []string
	ends func()
}

func (w *window) said() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.all)
}

func (w *window) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all = nil
}

// until waits for all of these to be said.
func (w *window) until(t *testing.T, most time.Duration, want ...string) {
	t.Helper()
	began := time.Now()
	for {
		got := w.said()
		if !slices.ContainsFunc(want, func(one string) bool { return !slices.Contains(got, one) }) {
			t.Logf("%q after %s", want, time.Since(began).Round(100*time.Millisecond))
			return
		}
		if time.Since(began) > most {
			t.Errorf("after %s the window heard %q, and not all of %q", most, got, want)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// windowOn opens a window on a folder. name is what the program is called.
func windowOn(t *testing.T, folder, name string) *window {
	t.Helper()
	c := exec.Command("/proc/self/exe")
	c.Dir = "/"
	c.Env = append(os.Environ(), "SPOONDRIVE_TEST_LISTEN="+folder, "SPOONDRIVE_TEST_NAME="+name)
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	w := &window{}
	ready := make(chan bool, 1)
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			if lines.Text() == "listens" {
				ready <- true
				continue
			}
			w.mu.Lock()
			w.all = append(w.all, lines.Text())
			w.mu.Unlock()
		}
	}()
	w.ends = sync.OnceFunc(func() {
		in.Close()
		_ = c.Wait()
	})
	t.Cleanup(w.ends)
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("the window does not open")
	}
	return w
}

// listensNow waits until the drive knows that somebody listens to a folder.
func listensNow(t *testing.T, m *Mount, p string, want bool) {
	t.Helper()
	l := &m.tree.lookers
	// It takes as long as a program may still begin to listen, and until the next look after that.
	for until := time.Now().Add(mayLook + 2*latest); ; time.Sleep(20 * time.Millisecond) {
		is := false
		l.mu.Lock()
		for _, one := range l.all {
			is = is || one.path == p && one.watched != nil
		}
		l.mu.Unlock()
		if is == want {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("the drive takes it for %v that somebody listens to %s", is, p)
		}
	}
}

// TestInView has a folder open in a window while somebody else changes it on the server.
func TestInView(t *testing.T) {
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	put := func(name, data string) {
		fake.Put(docs+"/Quarter 3/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
	}
	put("There.txt", "one")
	put("Old folder/in it.txt", "one")
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	put("From somebody.txt", "one")
	put("새 폴더/안.txt", "one")
	w.until(t, 30*time.Second, "came From somebody.txt 3", "folder came 새 폴더")
	w.forget()
	// Another program looks at the file all the time, and so the kernel always has something about it that is not a second old.
	looks, over := make(chan bool), make(chan bool)
	go func() {
		defer close(over)
		for {
			select {
			case <-looks:
				return
			case <-time.After(5 * time.Millisecond):
				_, _ = os.Lstat(filepath.Join(at, "There.txt"))
			}
		}
	}()
	put("There.txt", "two and more")
	w.until(t, 30*time.Second, "changed There.txt", "closed There.txt 12")
	close(looks)
	<-over
	w.forget()
	fake.Remove(docs + "/Quarter 3/From somebody.txt")
	fake.Remove(docs + "/Quarter 3/Old folder")
	w.until(t, 30*time.Second, "gone From somebody.txt", "folder gone Old folder")
	time.Sleep(time.Second)
	if got := w.said(); len(got) != 2 {
		t.Errorf("it heard %q", got)
	}
	if got := names(t, at); slices.Contains(got, "From somebody.txt") || slices.Contains(got, "Old folder") || !slices.Contains(got, "새 폴더") {
		t.Errorf("there is %q", got)
	}
	w.forget()
	for i := range 300 {
		put(fmt.Sprintf("many %d.txt", i), "x")
	}
	w.until(t, 45*time.Second, "came many 0.txt 1", "came many 299.txt 1")

	// Nobody looks any more, and nobody asks.
	w.ends()
	listensNow(t, m, "Quarter 3", false)
	time.Sleep(time.Second)
	fake.Counts()
	put("Late.txt", "x")
	time.Sleep(12 * time.Second)
	if asked := fake.Counts(); asked["api"]+asked["list"] != 0 {
		t.Errorf("nobody looks, and it asked: %v", asked)
	}
	if refused := fake.Refused(); refused != 0 {
		t.Errorf("the server refused %d changes, and none should come", refused)
	}
}

// TestInViewOfOwn does things in a folder that is in view itself. The kernel tells of them, and the drive does not do so once more.
func TestInViewOfOwn(t *testing.T) {
	folder, m, _, all := setup(t)
	var lib Library
	for _, l := range all {
		if l.Name == "Finance/Documents" {
			lib = l
		}
	}
	if err := lib.Drive.Allow([]string{"Quarter 3"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	if err := os.WriteFile(filepath.Join(at, "Mine.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(at, "My folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Second)
	got := w.said()
	count := func(what string) (n int) {
		for _, one := range got {
			if strings.HasPrefix(one, what) {
				n++
			}
		}
		return n
	}
	if count("came Mine.txt") != 1 || count("folder came My folder") != 1 || count("closed Mine.txt") != 1 || count("gone") != 0 {
		t.Errorf("it heard %q", got)
	}
	t.Logf("%q", got)
}

// TestAnyProgram has a folder open in a program that is no file manager, and one in the terminal that only lists it.
func TestAnyProgram(t *testing.T) {
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents")
	names(t, at)
	time.Sleep(3 * time.Second)
	listensNow(t, m, "", false)
	w := windowOn(t, at, "inotifywait")
	listensNow(t, m, "", true)
	fake.Put(docs+"/New.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	w.until(t, 30*time.Second, "came New.txt 1")
	m.tree.lookers.mu.Lock()
	for _, one := range m.tree.lookers.all {
		if one.person {
			t.Error("it takes that program for a person")
		}
	}
	m.tree.lookers.mu.Unlock()
}

// TestFolderGoneInView has somebody delete the folder that a window shows.
func TestFolderGoneInView(t *testing.T) {
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	above := windowOn(t, filepath.Dir(at), "nautilus")
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	fake.Remove(docs + "/Quarter 3")
	w.until(t, 60*time.Second, "itself gone")
	above.until(t, 60*time.Second, "folder gone Quarter 3")
}

// free is a brake that never stops anything.
type free struct{}

func (free) Take(string) error { return nil }
func (free) Give()             {}

// deletable is a drive in which programs may delete what is in Quarter 3, and there is a file in it.
func deletable(t *testing.T) (at string, m *Mount, fake *fakepoint.Server, lib Library, in *fs.Inode) {
	t.Helper()
	folder, m, fake, all := setup(t)
	lib = all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	lib.Drive.Brake = free{}
	if err := lib.Drive.Allow([]string{"Quarter 3"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	lib.Drive.AllowDeleting([]string{"Quarter 3"})
	fake.Put(docs+"/Quarter 3/Dear.txt", fakepoint.File{Data: []byte("dear"), Modified: time.Now().Add(-time.Hour)})
	at = filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	if got := names(t, at); !slices.Contains(got, "Dear.txt") {
		t.Fatalf("there is %q", got)
	}
	if _, err := os.Stat(filepath.Join(at, "Dear.txt")); err != nil {
		t.Fatal(err)
	}
	// So far a program has seen it for long enough to delete it.
	time.Sleep(6 * time.Second)
	in = m.root.GetChild("Finance").GetChild("Documents").GetChild("Quarter 3")
	return at, m, fake, lib, in
}

// TestTheHeraldChangesNothing has the herald ask for all that it can ask for, in a folder in which every program may delete. What is
// there stays, and nothing goes to the server.
func TestTheHeraldChangesNothing(t *testing.T) {
	at, m, fake, lib, in := deletable(t)
	dear, there := lib.Drive.Here("Quarter 3/Dear.txt")
	if !there {
		t.Fatal("the drive does not know the file")
	}
	fake.Counts()
	h := &m.tree.herald
	for _, one := range []struct {
		deed   deed
		folder bool
		name   string
	}{
		// It is there, and so none of this is news.
		{gone, false, "Dear.txt"}, {gone, true, "Dear.txt"}, {came, true, "Dear.txt"}, {came, false, "Not there.txt"}, {came, true, "Not there"},
		{changed, false, "Not there.txt"}, {touched, false, "Not there.txt"},
	} {
		err := h.tell(errand{order{Deed: one.deed, Folder: one.folder, In: at, Name: one.name}, in, dear})
		if err == nil {
			t.Errorf("%+v was done", one)
		}
	}
	// And what is asked for without an errand, as when the two did not understand each other.
	h.mu.Lock()
	h.errand.Store(nil)
	major, minor, _ := number(h.folder)
	for _, o := range []order{{Deed: gone, Name: "Dear.txt"}, {Deed: gone, Name: "Dear.txt", Folder: true}, {Deed: came, Name: "Another.txt"}, {Deed: came, Name: "Another", Folder: true}, {Deed: changed, Name: "Dear.txt"}} {
		o.In, o.Major, o.Minor = at, major, minor
		data, _ := json.Marshal(o)
		if _, err := h.runs.orders.Write(append(data, '\n')); err != nil {
			t.Fatal(err)
		}
		if got := <-h.runs.replies; got.Error == 0 {
			t.Errorf("%+v was done", o)
		}
	}
	h.mu.Unlock()
	if data, err := os.ReadFile(filepath.Join(at, "Dear.txt")); err != nil || string(data) != "dear" {
		t.Errorf("%q %v", data, err)
	}
	if got := names(t, at); slices.Contains(got, "Another.txt") || slices.Contains(got, "Another") || slices.Contains(got, "Not there.txt") {
		t.Errorf("there is %q", got)
	}
	if n := len(fake.Bytes(docs+"/Quarter 3/Dear.txt", 0, 10)); n != 4 {
		t.Errorf("the server has %d bytes of it", n)
	}
	// Somebody else can delete it, or this would show nothing.
	if err := os.Remove(filepath.Join(at, "Dear.txt")); err != nil {
		t.Errorf("a program cannot delete it: %v", err)
	}
}

// TestAHeraldOfAnotherDrive has one delete that this drive never started, as when a drive before this one was killed.
func TestAHeraldOfAnotherDrive(t *testing.T) {
	at, _, fake, _, _ := deletable(t)
	major, minor, _ := number(filepath.Dir(filepath.Dir(filepath.Dir(at))))
	c := itself()
	in, _ := c.StdinPipe()
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	replies := json.NewDecoder(out)
	var hello, said reply
	if err := replies.Decode(&hello); err != nil || hello.Thread == 0 {
		t.Fatalf("%+v %v", hello, err)
	}
	if err := json.NewEncoder(in).Encode(order{Deed: gone, In: at, Name: "Dear.txt", Major: major, Minor: minor}); err != nil {
		t.Fatal(err)
	}
	if err := replies.Decode(&said); err != nil || said.Error == 0 {
		t.Errorf("%+v %v", said, err)
	}
	if err := json.NewEncoder(in).Encode(order{Deed: came, Folder: true, In: at, Name: "Not there", Major: major, Minor: minor}); err != nil {
		t.Fatal(err)
	}
	if err := replies.Decode(&said); err != nil || said.Error == 0 || slices.Contains(names(t, at), "Not there") {
		t.Errorf("it made a folder: %+v %v", said, err)
	}
	// Nor does it do anything in a real folder, where the drive was before.
	real := t.TempDir()
	if err := os.WriteFile(filepath.Join(real, "Dear.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(in).Encode(order{Deed: gone, In: real, Name: "Dear.txt", Major: major, Minor: minor}); err != nil {
		t.Fatal(err)
	}
	if err := replies.Decode(&said); err != nil || syscall.Errno(said.Error) != syscall.ENODEV {
		t.Errorf("%+v %v", said, err)
	}
	in.Close()
	if err := c.Wait(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(real, "Dear.txt")); err != nil {
		t.Error(err)
	}
	if n := len(fake.Bytes(docs+"/Quarter 3/Dear.txt", 0, 10)); n != 4 {
		t.Errorf("the server has %d bytes of it", n)
	}
}

// TestAHeraldThatHangs has a program hold the folder while there are news. The drive does not take the one that hangs for a program.
func TestAHeraldThatHangs(t *testing.T) {
	at, m, fake, _, in := deletable(t)
	h := &m.tree.herald
	h.another(500*time.Millisecond, nil)
	if err := h.tell(errand{order{Deed: came, In: at, Name: "Not there.txt"}, in, drive.Entry{}}); !isNumber(err) {
		t.Fatal(err)
	}
	// Whoever lists a folder has it for himself until the server answers.
	fake.Break(fakepoint.Faults{Slow: 4 * time.Second})
	time.Sleep(31 * time.Second)
	listed := make(chan bool)
	go func() { defer close(listed); _, _ = os.ReadDir(at) }()
	time.Sleep(300 * time.Millisecond)
	if err := h.tell(errand{order{Deed: gone, In: at, Name: "Dear.txt"}, in, drive.Entry{Name: "Dear.txt", Size: 4}}); err == nil || isNumber(err) {
		t.Errorf("it did not hang, and this shows nothing: %v", err)
	}
	if err := h.tell(errand{order{Deed: gone, In: at, Name: "Dear.txt"}, in, drive.Entry{Name: "Dear.txt", Size: 4}}); err != errLeaving {
		t.Logf("the one before has ended already: %v", err)
	}
	<-listed
	fake.Break(fakepoint.Faults{})
	time.Sleep(time.Second)
	if n := len(fake.Bytes(docs+"/Quarter 3/Dear.txt", 0, 10)); n != 4 {
		t.Errorf("the server has %d bytes of it", n)
	}
	if err := h.tell(errand{order{Deed: came, In: at, Name: "Not there.txt"}, in, drive.Entry{}}); !isNumber(err) {
		t.Errorf("after that there is no herald any more: %v", err)
	}
}

// TestLibrariesInView takes libraries on and off the drive while windows show them.
func TestLibrariesInView(t *testing.T) {
	folder, m, _, all := setup(t)
	time.Sleep(200 * time.Millisecond)
	top, site := windowOn(t, folder, "nautilus"), windowOn(t, filepath.Join(folder, "Finance"), "nautilus")
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	for range 2 {
		m.Set([]Library{lib})
		top.until(t, 5*time.Second, "folder gone 서울 사무소")
		site.until(t, 5*time.Second, "folder gone Reports")
		top.forget()
		site.forget()
		m.Set(all)
		top.until(t, 5*time.Second, "folder came 서울 사무소")
		site.until(t, 5*time.Second, "folder came Reports")
		top.forget()
		site.forget()
		// They work as before.
		if got := names(t, filepath.Join(folder, "서울 사무소", "문서")); len(got) == 0 {
			t.Error("there is nothing in a library that is on again")
		}
		if got := names(t, filepath.Join(folder, "Finance", "Reports")); len(got) == 0 {
			t.Error("there is nothing in the other one")
		}
	}
	m.Set(all)
	time.Sleep(300 * time.Millisecond)
	if got := append(top.said(), site.said()...); len(got) > 0 {
		t.Errorf("nothing is another, and they heard %q", got)
	}
}

// TestLibrariesInAHurry takes a library on and off the drive faster than anybody can be told. Nothing piles up, and the window shows what
// is there in the end.
func TestLibrariesInAHurry(t *testing.T) {
	folder, m, _, all := setup(t)
	time.Sleep(200 * time.Millisecond)
	w := windowOn(t, folder, "nautilus")
	lib := all[slices.IndexFunc(all, func(l Library) bool { return l.Name == "Finance/Documents" })]
	most, before := 0, runtime.NumGoroutine()
	for began := time.Now(); time.Since(began) < time.Second; {
		m.Set([]Library{lib})
		m.Set(all)
		most = max(most, runtime.NumGoroutine())
	}
	if most > before+50 {
		t.Errorf("there were %d goroutines, and %d before", most, before)
	}
	quiet := func() bool {
		m.tree.rack.mu.Lock()
		defer m.tree.rack.mu.Unlock()
		return !m.tree.rack.telling
	}
	for until := time.Now().Add(10 * time.Second); !quiet(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("they are told on and on")
		}
	}
	// What was told last may be on its way to the window.
	time.Sleep(300 * time.Millisecond)
	there := true
	for _, one := range w.said() {
		switch one {
		case "folder gone 서울 사무소":
			there = false
		case "folder came 서울 사무소":
			there = true
		}
	}
	t.Logf("%d news", len(w.said()))
	if !there {
		t.Error("the window shows no library that is there")
	}
	// It hears of the next one too.
	w.forget()
	m.Set([]Library{lib})
	w.until(t, 5*time.Second, "folder gone 서울 사무소")
}

// TestCloseWhileItTells takes the drive off in the middle of a lot of news, and with a window on it.
func TestCloseWhileItTells(t *testing.T) {
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	w := windowOn(t, at, "nautilus")
	listensNow(t, m, "Quarter 3", true)
	for i := range 3000 {
		fake.Put(docs+fmt.Sprintf("/Quarter 3/many %d.txt", i), fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	}
	for until := time.Now().Add(30 * time.Second); len(w.said()) < 50 && time.Now().Before(until); {
		time.Sleep(time.Millisecond)
	}
	began := time.Now()
	if err := m.Close(false); err != nil {
		t.Errorf("no program has a file open: %v", err)
	}
	took, told := time.Since(began), len(w.said())
	t.Logf("it took %s, after %d news", took.Round(time.Millisecond), told)
	if took > 3*time.Second || told < 50 || told >= 3000 {
		t.Error("it took too long, or this shows nothing")
	}
	if On(folder) != "" {
		t.Error("the folder is there still")
	}
}

// holdAndTell has the herald do one thing after the other, and writes down the number of its process.
func holdAndTell(m *Mount) {
	h := &m.tree.herald
	say := make(chan bool)
	go func() {
		for first := true; ; first = false {
			if err := h.tell(errand{order: order{Deed: meets, In: h.folder}}); err != nil {
				panic(err)
			}
			if first {
				close(say)
			}
		}
	}()
	<-say
	fmt.Println(h.runs.c.Process.Pid)
}

// TestKilledWhileItTells kills the service while the herald is on its way into the folder. Neither the folder nor the herald may hang then,
// and the next service takes over.
func TestKilledWhileItTells(t *testing.T) {
	folder, m, _, _ := setup(t)
	if err := m.Close(false); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "SPOONDRIVE_TEST_HOLD="+folder, "SPOONDRIVE_TEST_TELLS=1")
		out, _ := c.StdoutPipe()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		var herald int
		if _, err := fmt.Fscan(out, &herald); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", herald))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if to, _ := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", herald, f.Name())); strings.Contains(to, "fuse") {
				// Without this end the folder hangs, and the test with it.
				_ = syscall.Kill(herald, syscall.SIGKILL)
				t.Fatalf("the herald holds the drive itself: %s", to)
			}
		}
		_ = c.Process.Kill()
		began := time.Now()
		_ = c.Wait()
		done := make(chan error, 1)
		go func() { _, err := os.ReadDir(folder); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("the service lives, and this shows nothing")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("whoever looks into the folder hangs")
		}
		for lives(herald) && programOf(herald) == ourName {
			if time.Since(began) > 5*time.Second {
				t.Fatal("the herald lives on")
			}
			time.Sleep(5 * time.Millisecond)
		}
		again, err := New(folder, Who{}, func(string, string, error) {})
		if err != nil {
			t.Fatal(err)
		}
		if err := again.Close(false); err != nil {
			t.Fatal(err)
		}
	}
}

// lives says whether a process goes on. One that has ended keeps its name until its parent has heard of that, and in a container nobody
// may listen.
func lives(pid int) bool {
	is, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	return err == nil && !strings.Contains(string(is), "State:\tZ")
}

// TestHeraldThatDied kills the herald itself. The drive forgets its number, and has another one for the next news.
func TestHeraldThatDied(t *testing.T) {
	folder, m, _, _ := setup(t)
	h := &m.tree.herald
	meet := errand{order: order{Deed: meets, In: folder}}
	if err := h.tell(meet); err != nil {
		t.Fatal(err)
	}
	first := h.thread.Load()
	h.mu.Lock()
	err := h.runs.c.Process.Kill()
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); h.thread.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("its number still counts")
		}
	}
	if err := h.tell(meet); err != nil || h.thread.Load() == first {
		t.Errorf("there is no other one: %v", err)
	}
}

// TestShow is for a person who looks at a real file manager: _work has the script. It waits for the program to list the folder, and
// takes a picture of the screen before and after somebody else changes what is in there.
func TestShow(t *testing.T) {
	to := os.Getenv("SPOONDRIVE_TEST_SHOW")
	if to == "" {
		t.Skip("somebody has to look")
	}
	folder, m, fake, _ := setup(t)
	at := filepath.Join(folder, "Finance", "Documents", "Quarter 3")
	put := func(name string, size int) {
		fake.Put(docs+"/Quarter 3/"+name, fakepoint.File{Data: make([]byte, size), Modified: time.Now()})
	}
	put("There.txt", 10)
	put("Goes.txt", 10)
	if err := os.WriteFile(to, []byte(at), 0o600); err != nil {
		t.Fatal(err)
	}
	picture := func(name string) {
		t.Helper()
		if out, err := exec.Command("import", "-window", "root", filepath.Join(filepath.Dir(to), name+".png")).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
	listensNow(t, m, "Quarter 3", true)
	time.Sleep(3 * time.Second)
	picture("1 before")
	fake.Counts()
	put("From somebody.txt", 2000)
	put("새 폴더/안.txt", 1)
	put("There.txt", 50_000)
	fake.Remove(docs + "/Quarter 3/Goes.txt")
	time.Sleep(14 * time.Second)
	picture("2 after")
	t.Logf("the server was asked %v", fake.Counts())
	l := &m.tree.lookers
	l.mu.Lock()
	for _, one := range l.all {
		t.Logf("%q: a person sees it: %v", one.path, one.person)
	}
	l.mu.Unlock()
}
