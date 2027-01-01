package drive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// cabinet is a remote that takes changes, and that others change as well.
type cabinet struct {
	// ahead is how far its clock is ahead, and timeless is whether it does not say what time it is.
	ahead    time.Duration
	timeless bool
	mu       sync.Mutex
	files    map[string]*paper
	folders  map[string]bool
	open     []string
	last     int
	// slow is how long each change takes.
	slow time.Duration
	// late is how long a listing is on its way after it was made.
	late time.Duration
	// slowRead is how long what is in a file is on its way.
	slowRead time.Duration
	// fail says what goes wrong with a request, before anything happens, and lose whether its answer gets lost.
	fail func(what, p string) error
	lose func(what, p string) bool
	// done are the changes that came, in their order.
	done []string
	// arrives is called when a change has arrived, before it is made.
	arrives func(what, p string)
	reads   int
	// sent are the contents of all versions that came from here.
	sent map[string]bool
	// yields says of what came whether nobody waited for it.
	yields map[string]bool
	shredder
}

type paper struct {
	data        []byte
	id, version int
	modified    time.Time
	// older are the versions before this one.
	older []string
}

func (f *paper) etag() string { return fmt.Sprintf(`"{%d},%d"`, f.id, f.version) }

func newCabinet() *cabinet {
	c := &cabinet{files: map[string]*paper{}, sent: map[string]bool{}, yields: map[string]bool{}, folders: map[string]bool{"": true, "open": true, "shut": true}}
	c.save("open/Plan.txt", "the old plan")
	c.save("shut/Theirs.txt", "not ours")
	return c
}

// save is what somebody else does.
func (c *cabinet) save(p, data string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store(p, []byte(data))
}

func (c *cabinet) store(p string, data []byte) *paper {
	f := c.files[p]
	if f == nil {
		c.last++
		f = &paper{id: c.last}
		c.files[p] = f
	}
	if f.version > 0 {
		f.older = append(f.older, string(f.data))
	}
	f.data, f.version, f.modified = bytes.Clone(data), f.version+1, time.Now().Add(c.ahead).UTC().Truncate(time.Second)
	if strings.HasSuffix(p, ".docx") {
		f.data = stamped(f.data)
	}
	return f
}

// touch gives a file another tag and leaves what is in it, as the server does after it has looked at a picture.
func (c *cabinet) touch(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[p].version++
}

func (c *cabinet) remove(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.files, p)
}

func (c *cabinet) has(p string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f := c.files[p]; f != nil {
		return string(f.data)
	}
	return "nothing"
}

// names are all files and folders in the open folder.
func (c *cabinet) names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var all []string
	for p := range c.files {
		if strings.HasPrefix(p, "open/") {
			all = append(all, p[len("open/"):])
		}
	}
	for p := range c.folders {
		if strings.HasPrefix(p, "open/") {
			all = append(all, p[len("open/"):]+"/")
		}
	}
	slices.Sort(all)
	return all
}

func (c *cabinet) changes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.done
	c.done = nil
	return was
}

// takes waits for as long as a change takes.
func (c *cabinet) takes() {
	var slow time.Duration
	c.with(func() { slow = c.slow })
	time.Sleep(slow)
}

func (c *cabinet) trouble(what, p string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return c.fail(what, p)
	}
	return nil
}

// meets lets something happen while a request is at the server, which takes as long as it likes.
func (c *cabinet) meets(what, p string) {
	c.mu.Lock()
	arrives := c.arrives
	c.mu.Unlock()
	if arrives != nil {
		arrives(what, p)
	}
}

// with does something to it, or to what its functions use, while nobody else does.
// unheard is what follows from an upload that nobody answered.
func (c *cabinet) unheard(err error) error {
	if errors.Is(err, ErrOffline) && !errors.Is(err, ErrNotOut) {
		return Unanswered(err, []time.Time{time.Now()})
	}
	return err
}

// Ahead says how far the clock of the server is ahead.
func (c *cabinet) Ahead() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ahead, !c.timeless
}

func (c *cabinet) with(do func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	do()
}

func (c *cabinet) List(_ context.Context, folder string) ([]Entry, error) {
	if err := c.trouble("list", folder); err != nil {
		return nil, err
	}
	defer time.Sleep(c.late)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.folders[folder] {
		return nil, ErrNotFound
	}
	// The first answer is about the folder itself.
	all := []Entry{{Name: ".", Folder: true, ETag: c.tag(folder)}}
	for p, f := range c.files {
		if parent(p) == folder && !c.unseen[p] {
			all = append(all, Entry{Name: path.Base(p), Size: int64(len(f.data)), Modified: f.modified, ETag: f.etag()})
		}
	}
	for p := range c.folders {
		if p != "" && parent(p) == folder {
			all = append(all, Entry{Name: path.Base(p), Folder: true, ETag: c.tag(p)})
		}
	}
	return all, nil
}

func (c *cabinet) Read(_ context.Context, p string, off, n int64) ([]byte, Version, error) {
	if err := c.trouble("read", p); err != nil {
		return nil, Version{}, err
	}
	c.mu.Lock()
	by := c.slowRead
	c.mu.Unlock()
	time.Sleep(by)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	f := c.files[p]
	if f == nil {
		return nil, Version{}, ErrNotFound
	}
	size := int64(len(f.data))
	off = min(off, size)
	return bytes.Clone(f.data[off:min(off+n, size)]), Version{ETag: f.etag(), Size: size}, nil
}

func (c *cabinet) Allow(folders []string) { c.with(func() { c.open = folders }) }

func (c *cabinet) Fits(p string) error {
	if strings.ContainsAny(p, ":*?") {
		return ErrName
	}
	return nil
}

func (c *cabinet) Stat(_ context.Context, p string) (Entry, error) {
	if err := c.trouble("stat", p); err != nil {
		return Entry{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.folders[p] {
		return Entry{Name: path.Base(p), Folder: true, ETag: c.tag(p)}, nil
	}
	f := c.files[p]
	if f == nil {
		return Entry{}, ErrNotFound
	}
	return Entry{Name: path.Base(p), Size: int64(len(f.data)), Modified: f.modified, ETag: f.etag()}, nil
}

func (c *cabinet) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, _ *Part, _ func()) (string, error) {
	inside := false
	if c.with(func() { inside = Inside(c.open, p) }); !inside {
		panic("a change outside: " + p)
	}
	data := make([]byte, size)
	if n, err := content.ReadAt(data[:size/2], 0); int64(n) != size/2 {
		return "", err
	}
	c.takes()
	// By now somebody can wait for it.
	c.with(func() { c.yields[p] = Yields(ctx) })
	if n, err := content.ReadAt(data[size/2:], size/2); int64(n) != size-size/2 {
		return "", err
	}
	if err := c.trouble("put", p); err != nil {
		return "", c.unheard(err)
	}
	c.meets("put", p)
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.files[p]
	if c.folders[p] || !c.folders[parent(p)] || base == "" && f != nil || base != "" && (f == nil || f.etag() != base) {
		return "", ErrConflict
	}
	c.done, c.sent[string(data)] = append(c.done, "put "+p), true
	f = c.store(p, data)
	if c.lose != nil && c.lose("put", p) {
		return "", c.unheard(ErrOffline)
	}
	return f.etag(), nil
}

func (c *cabinet) MakeFolder(_ context.Context, p string) error {
	if !Inside(c.open, p) {
		panic("a change outside: " + p)
	}
	c.takes()
	if err := c.trouble("folder", p); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.folders[p] || c.files[p] != nil:
		return ErrExists
	case !c.folders[parent(p)]:
		return ErrNotFound
	}
	c.done = append(c.done, "folder "+p)
	c.folders[p] = true
	if c.lose != nil && c.lose("folder", p) {
		return ErrOffline
	}
	return nil
}

// wordy is a file of Office with one part in it.
func wordy(text string) string {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, name := range []string{"[Content_Types].xml", "word/document.xml"} {
		w, _ := z.Create(name)
		io.WriteString(w, text)
	}
	z.Close()
	return out.String()
}

// part is what one part of a document has in it.
func part(data, name string) string {
	z, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		return err.Error()
	}
	f, err := z.Open(name)
	if err != nil {
		return err.Error()
	}
	defer f.Close()
	text, err := io.ReadAll(f)
	if err != nil {
		return err.Error()
	}
	return string(text)
}

// stamped is a document with what the server writes into it.
func stamped(data []byte) []byte {
	old, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return data
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range old.File {
		if f.Name != "customXml/item1.xml" {
			z.Copy(f)
		}
	}
	w, _ := z.Create("customXml/item1.xml")
	io.WriteString(w, `<p:properties xmlns:p="http://schemas.microsoft.com/office/2006/metadata/properties">`+strings.Repeat("properties ", 50)+"</p:properties>")
	z.Close()
	return out.Bytes()
}

// desk is a drive with the open folder open for changes.
func desk(t *testing.T, c *cabinet, dir string) *Drive {
	t.Helper()
	d := New(c, NewMemory(1<<20), nil, "x")
	if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
		t.Fatal(err)
	}
	inView(t, d)
	return d
}

// inView has somebody look at the folders while a test goes on, if SPOONDRIVE_TEST_IN_VIEW is set. The drive lists them again and again
// then, and compares what is in them at each change. Everything has to come out the same.
func inView(t *testing.T, d *Drive) {
	if !looking() {
		return
	}
	for _, p := range []string{"open", "open/a", "open/in"} {
		w := d.Watch(p, func(bool) {
			if !d.blocks.closed.Load() {
				d.Shown(p)
			}
		})
		t.Cleanup(func() {
			w.Stop()
			// Until the last answer is here.
			time.Sleep(5 * time.Minute)
		})
	}
}

func looking() bool { return os.Getenv("SPOONDRIVE_TEST_IN_VIEW") != "" }

// stops closes all folders of a drive. What is on its way then still gets there.
func stops(t *testing.T, d *Drive) {
	t.Helper()
	synctest.Wait()
	if err := d.Allow(nil, "", t.Logf); err != nil {
		t.Error(err)
	}
	synctest.Wait()
}

// finish makes sure that nothing goes on after the test, and that nothing is left over.
func finish(t *testing.T, d *Drive) {
	t.Helper()
	stops(t, d)
	o := d.out.Load()
	if o == nil {
		return
	}
	// On Windows another program can have a file for a moment, and the drive tries again to delete it, for two seconds.
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		all := strays(t, o)
		if len(all) > 0 && time.Now().Before(end) {
			continue
		}
		for _, name := range all {
			t.Errorf("%s is left, and nobody knows of it", name)
		}
		return
	}
}

// strays are the contents on the disk that belong to nothing any more.
func strays(t *testing.T, o *outbox) (all []string) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	known := map[string]bool{}
	for _, all := range o.in {
		for _, one := range all {
			known[one.id] = true
			if one.spare != nil {
				// A program has not finished the version that takes its place.
				known[one.spare.id] = true
			}
		}
	}
	for _, a := range o.aways {
		known[a.d.id] = true
	}
	for _, at := range left(t, o.dir) {
		if name := filepath.Base(at); strings.HasSuffix(name, ".data") && !known[name] {
			all = append(all, name)
		}
	}
	return all
}

func create(t *testing.T, d *Drive, p, data string) *File {
	t.Helper()
	f, err := d.Create(t.Context(), p, true)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	put(t, f, data)
	return f
}

func put(t *testing.T, f *File, data string) {
	t.Helper()
	if n, err := f.WriteAt(t.Context(), []byte(data), 0); err != nil || n != len(data) {
		t.Fatalf("%s: %d %v", f.here().path, n, err)
	}
}

func shut(t *testing.T, f *File) {
	t.Helper()
	if err := f.Flush(); err != nil {
		t.Errorf("%s: %v", f.here().path, err)
	}
	f.Done()
}

// make writes a new file and closes it.
func (d *Drive) make(t *testing.T, p, data string) {
	t.Helper()
	shut(t, create(t, d, p, data))
}

// asked is the error of a question.
func asked(_ Entry, err error) error { return err }

// again writes over a file that is there.
func (d *Drive) over(t *testing.T, p, data string) {
	t.Helper()
	f, err := d.Open(t.Context(), p)
	if err == nil {
		err = f.Truncate(t.Context(), 0)
	}
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	put(t, f, data)
	shut(t, f)
}

func (d *Drive) move(t *testing.T, from, to string) {
	t.Helper()
	if err := d.Rename(t.Context(), from, to, true); err != nil {
		t.Fatalf("%s to %s: %v", from, to, err)
	}
}

func (d *Drive) delete(t *testing.T, p string) {
	t.Helper()
	if err := d.Remove(t.Context(), p, nil); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
}

// has reads all of a file.
func (d *Drive) has(t *testing.T, p string) string {
	t.Helper()
	f, err := d.Open(t.Context(), p)
	if err != nil {
		return err.Error()
	}
	defer f.Done()
	e := d.Now(p, f.here().entry)
	buf := make([]byte, e.Size+10)
	n, err := f.ReadAt(t.Context(), buf, 0)
	if !errors.Is(err, io.EOF) {
		t.Errorf("%s: %v", p, err)
	}
	if int64(n) != e.Size {
		t.Errorf("%s: %d bytes, and it says %d", p, n, e.Size)
	}
	return string(buf[:n])
}

// names lists the open folder.
func (d *Drive) names(t *testing.T, p string) []string {
	t.Helper()
	all, err := d.List(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range all {
		if e.Folder {
			e.Name += "/"
		}
		names = append(names, e.Name)
	}
	slices.Sort(names)
	return names
}

func expect(t *testing.T, what string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// left are the files in the folder of the outbox.
func left(t *testing.T, dir string) []string {
	t.Helper()
	all, _ := filepath.Glob(filepath.Join(dir, "*"))
	return all
}

func TestANewFileIsHereAtOnceAndOnTheServerSoon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.slow = time.Second
		d := desk(t, c, dir)
		f := create(t, d, "open/New.txt", "hello")
		expect(t, "while it is written", d.has(t, "open/New.txt"), "hello")
		time.Sleep(time.Minute)
		expect(t, "the server, while a program writes", c.names(), []string{"Plan.txt"})
		shut(t, f)
		expect(t, "the folder", d.names(t, "open"), []string{"New.txt", "Plan.txt"})
		e, err := d.Lookup(t.Context(), "open/New.txt")
		if err != nil || e.Size != 5 {
			t.Error(e, err)
		}
		number := d.Number("open/New.txt", e)
		time.Sleep(quiet + time.Second/2)
		if all := d.Changes(); len(all) != 1 || all[0].State != Sending || all[0].Path != "open/New.txt" || all[0].Sent != 2 {
			t.Errorf("%+v", all)
		}
		time.Sleep(time.Second)
		expect(t, "the server", c.has("open/New.txt"), "hello")
		expect(t, "what waits", len(d.Changes()), 0)
		// The server has another time for it, and no program shall think that somebody changed it.
		time.Sleep(5 * time.Minute)
		now, err := d.Lookup(t.Context(), "open/New.txt")
		if err != nil || !now.Modified.Equal(e.Modified) || d.Number("open/New.txt", now) != number || !d.Current(t.Context(), "open/New.txt", e) {
			t.Errorf("it was %+v, and is %+v: %v", e, now, err)
		}
		time.Sleep(mine)
		d.Rest()
		synctest.Wait()
		expect(t, "the folder after a while", d.names(t, "open"), []string{"New.txt", "Plan.txt"})
		expect(t, "the file after a while", d.has(t, "open/New.txt"), "hello")
		expect(t, "what is left on the disk", left(t, dir), []string{})
		expect(t, "changes", c.changes(), []string{"put open/New.txt"})
		finish(t, d)
	})
}

func TestAListingFromBeforeDoesNotHideWhatWasSentSince(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.late = 10 * time.Second
		d := desk(t, c, t.TempDir())
		d.names(t, "open")
		time.Sleep(time.Minute)
		// This asks for a new listing behind the scenes.
		d.names(t, "open")
		d.make(t, "open/New.txt", "new")
		d.over(t, "open/Plan.txt", "changed")
		time.Sleep(5 * time.Second)
		expect(t, "the server", c.names(), []string{"New.txt", "Plan.txt"})
		for range 10 {
			time.Sleep(time.Second)
			expect(t, "here", d.names(t, "open"), []string{"New.txt", "Plan.txt"})
			expect(t, "the new one", d.has(t, "open/New.txt"), "new")
			expect(t, "the other", d.has(t, "open/Plan.txt"), "changed")
		}
		finish(t, d)
	})
}

func TestAFileOfTheServerIsChangedInItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		reader, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		number := d.Number("open/Plan.txt", f.here().entry)
		if _, err := f.WriteAt(t.Context(), []byte("new"), 4); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), []byte(", at last"), 12); err != nil {
			t.Fatal(err)
		}
		expect(t, "another program", d.has(t, "open/Plan.txt"), "the new plan, at last")
		buf := make([]byte, 100)
		n, _ := reader.ReadAt(t.Context(), buf, 0)
		expect(t, "one that had it open before", string(buf[:n]), "the new plan, at last")
		shut(t, reader)
		time.Sleep(10 * time.Second)
		expect(t, "the server, while a program writes", c.has("open/Plan.txt"), "the old plan")
		shut(t, f)
		time.Sleep(3 * time.Second)
		expect(t, "the server", c.has("open/Plan.txt"), "the new plan, at last")
		e, _ := d.Lookup(t.Context(), "open/Plan.txt")
		if d.Number("open/Plan.txt", e) != number {
			t.Error("it is another file for the system now")
		}
		// And once more, over the version that just went out.
		d.over(t, "open/Plan.txt", "short")
		expect(t, "at once", d.has(t, "open/Plan.txt"), "short")
		time.Sleep(3 * time.Second)
		expect(t, "the server", c.has("open/Plan.txt"), "short")
		expect(t, "changes", c.changes(), []string{"put open/Plan.txt", "put open/Plan.txt"})
		finish(t, d)
	})
}

func TestOnlyWhatIsOpenCanBeChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.folders["openly"], c.folders["open/in"] = true, true })
		ctx := t.Context()
		refused := func(what string, err error) {
			t.Helper()
			if !errors.Is(err, ErrClosed) {
				t.Errorf("%s: %v", what, err)
			}
		}
		for _, p := range []string{"x", "shut/x", "openly/x", "open"} {
			_, err := d.Create(ctx, p, true)
			refused("a file at "+p, err)
			_, err = d.Mkdir(ctx, p)
			refused("a folder at "+p, err)
			d.make(t, "open/mine", "x")
			refused("moving to "+p, d.Rename(ctx, "open/mine", p, true))
			d.delete(t, "open/mine")
			if d.May(p) {
				t.Errorf("%s can be changed", p)
			}
		}
		f, err := d.Open(ctx, "shut/Theirs.txt")
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteAt(ctx, []byte("x"), 0)
		refused("writing", err)
		refused("cutting off", f.Truncate(ctx, 0))
		f.Done()
		refused("deleting", d.Remove(ctx, "shut/Theirs.txt", nil))
		refused("moving away", d.Rename(ctx, "shut/Theirs.txt", "open/Theirs.txt", true))
		refused("deleting the folder", d.Remove(ctx, "open", nil))
		expect(t, "the folder and what is in it", []bool{d.Holds("open"), d.Holds("open/in"), d.Holds(""), d.Holds("shut")}, []bool{true, true, false, false})
		time.Sleep(time.Hour)
		expect(t, "changes", len(c.changes()), 0)
		expect(t, "what is left on the disk", left(t, dir), []string{})
		finish(t, d)
	})
}

func TestWhatIsOnTheServerIsNeitherDeletedNorMoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/Deep.txt", "deep")
		d := desk(t, c, t.TempDir())
		d.make(t, "open/New.txt", "new")
		time.Sleep(3 * time.Second)
		for _, p := range []string{"open/Plan.txt", "open/New.txt", "open/in", "open/in/Deep.txt"} {
			for what, err := range map[string]error{"deleting": d.Remove(t.Context(), p, nil), "asking": asked(d.MayRemove(t.Context(), p)),
				"moving": d.Rename(t.Context(), p, "open/Other", true), "moving down": d.Rename(t.Context(), p, "open/in/Other", true)} {
				if !errors.Is(err, ErrStays) {
					t.Errorf("%s %s: %v", what, p, err)
				}
			}
		}
		expect(t, "the folder", d.names(t, "open"), []string{"New.txt", "Plan.txt", "in/"})
		expect(t, "the server", c.names(), []string{"New.txt", "Plan.txt", "in/", "in/Deep.txt"})
		if _, err := d.Create(t.Context(), "open/plan.TXT", false); !errors.Is(err, ErrExists) {
			t.Errorf("a name that differs in its letters only: %v", err)
		}
		if _, err := d.Mkdir(t.Context(), "open/IN"); !errors.Is(err, ErrExists) {
			t.Errorf("a folder that differs in its letters only: %v", err)
		}
		if _, err := d.Create(t.Context(), "open/Plan.txt", true); !errors.Is(err, ErrExists) {
			t.Errorf("a file that is there: %v", err)
		}
		if _, err := d.Create(t.Context(), "open/a:b", true); !errors.Is(err, ErrName) {
			t.Errorf("a name that SharePoint does not take: %v", err)
		}
		finish(t, d)
	})
}

// TestProgramsSaveInTheirWays goes through what editors were seen to do. The server gets one new version in all of them.
func TestProgramsSaveInTheirWays(t *testing.T) {
	const p = "open/Plan.txt"
	for name, save := range map[string]func(t *testing.T, d *Drive){
		"in its place, as Notepad and nano": func(t *testing.T, d *Drive) { d.over(t, p, "saved") },
		"a new file over it, as sed and gedit": func(t *testing.T, d *Drive) {
			d.make(t, "open/.goutputstream-AB12CD", "saved")
			d.move(t, "open/.goutputstream-AB12CD", p)
		},
		"a new file with any name over it, as rsync": func(t *testing.T, d *Drive) {
			d.make(t, "open/.Plan.txt.x7Fq2a", "saved")
			d.move(t, "open/.Plan.txt.x7Fq2a", p)
		},
		"the old one out of the way, as vim": func(t *testing.T, d *Drive) {
			d.make(t, "open/.Plan.txt.swp", "swap")
			d.move(t, p, "open/Plan.txt~")
			if _, err := d.Lookup(t.Context(), p); !errors.Is(err, ErrNotFound) {
				t.Error("it is still there")
			}
			expect(t, "the backup", d.has(t, "open/Plan.txt~"), "the old plan")
			d.make(t, p, "saved")
			d.delete(t, "open/Plan.txt~")
			d.delete(t, "open/.Plan.txt.swp")
		},
		"two names, as Word": func(t *testing.T, d *Drive) {
			d.make(t, "open/~$Plan.txt", "minji")
			f := create(t, d, "open/~WRD0001.tmp", "saved")
			if err := f.Flush(); err != nil {
				t.Error(err)
			}
			time.Sleep(5 * time.Second)
			d.move(t, p, "open/~WRL0002.tmp")
			d.move(t, "open/~WRD0001.tmp", p)
			shut(t, f)
			d.delete(t, "open/~WRL0002.tmp")
			d.delete(t, "open/~$Plan.txt")
		},
		"eight digits, as Excel": func(t *testing.T, d *Drive) {
			d.make(t, "open/5B1C2D3E", "saved")
			time.Sleep(10 * time.Second)
			d.move(t, p, "open/A1B2C3D4.tmp")
			d.move(t, "open/5B1C2D3E", p)
			d.delete(t, "open/A1B2C3D4.tmp")
		},
		"an empty file first, as ReplaceFile of Windows": func(t *testing.T, d *Drive) {
			d.make(t, "open/next.tmp", "saved")
			d.make(t, "open/Plan.txt~RF4e348.TMP", "")
			d.move(t, p, "open/Plan.txt~RF4e348.TMP")
			d.move(t, "open/next.tmp", p)
			d.delete(t, "open/Plan.txt~RF4e348.TMP")
		},
		"with a lock, as LibreOffice": func(t *testing.T, d *Drive) {
			d.make(t, "open/.~lock.Plan.txt#", "minji")
			d.make(t, "open/lu1234ab.tmp", "saved")
			d.move(t, "open/lu1234ab.tmp", p)
			d.delete(t, "open/.~lock.Plan.txt#")
		},
		"a test of the folder first, as vim": func(t *testing.T, d *Drive) {
			d.make(t, "open/4913", "")
			d.delete(t, "open/4913")
			d.over(t, p, "saved")
		},
		"twice in a second": func(t *testing.T, d *Drive) {
			d.over(t, p, "almost")
			time.Sleep(time.Second)
			d.over(t, p, "saved")
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				d := desk(t, c, dir)
				for round := range 2 {
					save(t, d)
					expect(t, "at once", d.has(t, p), "saved")
					expect(t, "the folder", d.names(t, "open"), []string{"Plan.txt"})
					time.Sleep(time.Minute)
					expect(t, "the server", c.has(p), "saved")
					expect(t, "changes", c.changes(), []string{"put " + p})
					expect(t, "the version", c.files[p].version, 2+round)
					c.mu.Lock()
					c.files[p].data = []byte("the old plan")
					c.mu.Unlock()
					// The program that had the file goes on with what is there after a while.
					time.Sleep(time.Hour)
					d.Rest()
					synctest.Wait()
					expect(t, "what is left on the disk", left(t, dir), []string{})
				}
				finish(t, d)
			})
		})
	}
}

func TestWhatAProgramPutsAsideComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		// Put back by the program itself, since it could not save.
		d.move(t, "open/Plan.txt", "open/Plan.txt~")
		d.move(t, "open/Plan.txt~", "open/Plan.txt")
		expect(t, "put back", d.names(t, "open"), []string{"Plan.txt"})
		expect(t, "put back", d.has(t, "open/Plan.txt"), "the old plan")
		// The program died in the middle.
		d.move(t, "open/Plan.txt", "open/Plan.txt~")
		expect(t, "out of the way", d.names(t, "open"), []string{"Plan.txt~"})
		time.Sleep(aside + time.Second)
		expect(t, "after a while", d.names(t, "open"), []string{"Plan.txt", "Plan.txt~"})
		// What is written to it now is about this file, and not about the one that was put aside.
		d.over(t, "open/Plan.txt", "new")
		expect(t, "the backup", d.has(t, "open/Plan.txt~"), "the old plan")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "new")
		expect(t, "names there", c.names(), []string{"Plan.txt"})

		// The same with one that was changed here and is not on the server yet.
		c.save("open/Other.txt", "old")
		time.Sleep(time.Hour)
		c.with(func() { c.fail = func(what, _ string) error { return map[string]error{"put": ErrOffline}[what] } })
		d.over(t, "open/Other.txt", "newer")
		d.move(t, "open/Other.txt", "open/Other.txt~")
		time.Sleep(aside + time.Second)
		expect(t, "what the server has", d.has(t, "open/Other.txt"), "old")
		d.over(t, "open/Other.txt", "newest")
		expect(t, "the backup", d.has(t, "open/Other.txt~"), "newer")
		expect(t, "the file", d.has(t, "open/Other.txt"), "newest")
		c.with(func() { c.fail = nil })
		d.Retry()
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Other.txt"), "newest")
		finish(t, d)
	})
}

// TestABackupTakesThePlaceOfTheLastOne has an editor that leaves its backup there, and makes another one with every version.
func TestABackupTakesThePlaceOfTheLastOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.save("open/Theirs.tmp", "theirs")
		c.save("open/Mine.tmp", "old")
		d := desk(t, c, dir)
		was := "the old plan"
		for i := range 3 {
			d.move(t, "open/Plan.txt", "open/Plan.txt~")
			d.make(t, "open/Plan.txt", fmt.Sprint("plan ", i))
			expect(t, "the backup", d.has(t, "open/Plan.txt~"), was)
			was = fmt.Sprint("plan ", i)
			// Once before it is sent, and then after that.
			time.Sleep(time.Duration(i) * time.Minute)
		}
		expect(t, "the server", c.has("open/Plan.txt"), "plan 2")

		// What the server has under such a name stays, whether it was changed here or not.
		d.over(t, "open/Mine.tmp", "mine")
		for _, name := range []string{"open/Theirs.tmp", "open/Mine.tmp"} {
			if err := d.Rename(t.Context(), "open/Plan.txt", name, true); !errors.Is(err, ErrStays) {
				t.Errorf("over %s: %v", name, err)
			}
		}
		time.Sleep(time.Minute)
		expect(t, "what was there", []string{c.has("open/Theirs.tmp"), c.has("open/Mine.tmp"), c.has("open/Plan.txt")}, []string{"theirs", "mine", "plan 2"})
		expect(t, "names there", c.names(), []string{"Mine.tmp", "Plan.txt", "Theirs.tmp"})
		finish(t, d)
	})
}

func TestTwoPeopleSaveTheSameFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "mine")
		c.save("open/Plan.txt", "theirs")
		shut(t, f)
		time.Sleep(time.Minute)
		names := c.names()
		if len(names) != 2 || !strings.HasPrefix(names[0], "Plan (conflict ") || !strings.HasSuffix(names[0], ").txt") {
			t.Fatal(names)
		}
		expect(t, "theirs", c.has("open/Plan.txt"), "theirs")
		expect(t, "mine", c.has("open/"+names[0]), "mineold plan")
		expect(t, "here", d.names(t, "open"), names)
		expect(t, "theirs here", d.has(t, "open/Plan.txt"), "theirs")
		expect(t, "mine here", d.has(t, "open/"+names[0]), "mineold plan")
		// Each goes on by itself.
		d.over(t, "open/Plan.txt", "together")
		time.Sleep(time.Minute)
		expect(t, "after that", c.has("open/Plan.txt"), "together")
		expect(t, "mine after that", c.has("open/"+names[0]), "mineold plan")
		finish(t, d)
	})
}

func TestTwoPeopleMakeTheSameFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.make(t, "open/New.txt", "mine")
		c.save("open/New.txt", "theirs")
		time.Sleep(time.Minute)
		names := c.names()
		if len(names) != 3 || c.has("open/New.txt") != "theirs" || c.has("open/"+names[0]) != "mine" {
			t.Error(names)
		}
		// An empty one has nothing that could get lost, and one that says the same is no conflict.
		d.make(t, "open/Empty.txt", "mine")
		c.save("open/Empty.txt", "")
		d.make(t, "open/Same.txt", "same")
		c.save("open/Same.txt", "same")
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"Empty.txt", names[0], "New.txt", "Plan.txt", "Same.txt"})
		expect(t, "over an empty one", c.has("open/Empty.txt"), "mine")
		finish(t, d)
	})
}

func TestSomebodyDeletesWhatIsChangedHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.over(t, "open/Plan.txt", "mine")
		c.remove("open/Plan.txt")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "mine")
		// And when nothing was changed here since, it goes here too.
		c.remove("open/Plan.txt")
		time.Sleep(time.Minute)
		d.names(t, "open")
		time.Sleep(time.Second)
		expect(t, "here", len(d.names(t, "open")), 0)
		// The folder that it goes into is not there any more.
		c.with(func() { c.folders["open/in"] = true })
		d.names(t, "open/in")
		d.make(t, "open/in/x", "x")
		c.with(func() { delete(c.folders, "open/in") })
		time.Sleep(time.Minute)
		expect(t, "the folder comes back with it", c.names(), []string{"in/", "in/x"})
		// The one that is open for changes is made by nobody here, and what goes into it waits.
		d.make(t, "open/y", "y")
		c.with(func() { delete(c.folders, "open") })
		time.Sleep(time.Minute)
		if all := d.Changes(); len(all) != 1 || all[0].State != Refused || !strings.Contains(all[0].Why, "folder") {
			t.Errorf("%+v", all)
		}
		finish(t, d)
	})
}

func TestSomebodyChangesWhatWasSentFromHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.over(t, "open/Plan.txt", "mine")
		time.Sleep(time.Minute)
		c.save("open/Plan.txt", "theirs, later")
		time.Sleep(time.Minute)
		d.names(t, "open")
		time.Sleep(time.Second)
		expect(t, "here", d.has(t, "open/Plan.txt"), "theirs, later")
		d.over(t, "open/Plan.txt", "both")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "both")
		expect(t, "names", c.names(), []string{"Plan.txt"})
		finish(t, d)
	})
}

func TestTheAnswerToAChangeGetsLost(t *testing.T) {
	for name, content := range map[string]string{"a.txt": "text", "a.docx": wordy("words"), "empty": ""} {
		synctest.Test(t, func(t *testing.T) {
			c, times := newCabinet(), 0
			d := desk(t, c, t.TempDir())
			c.lose = func(string, string) bool { times++; return times%2 == 1 }
			if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			c.with(func() { times = 1 })
			d.make(t, "open/in/"+name, content)
			time.Sleep(5 * time.Minute)
			expect(t, "names", c.names(), []string{"Plan.txt", "in/", "in/" + name})
			c.with(func() { times = 0 })
			d.over(t, "open/in/"+name, content+content)
			time.Sleep(5 * time.Minute)
			expect(t, "names after a second version", c.names(), []string{"Plan.txt", "in/", "in/" + name})
			expect(t, "what waits", len(d.Changes()), 0)
			expect(t, "here", d.has(t, "open/in/"+name) == content+content, true)
			finish(t, d)
		})
	}
}

func TestNothingIsLostWhileTheServerIsAway(t *testing.T) {
	for _, gone := range []error{ErrOffline, ErrSignedOut} {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			d.names(t, "open")
			tries := 0
			c.fail = func(what, p string) error {
				if what == "put" {
					tries++
				}
				return gone
			}
			d.make(t, "open/New.txt", "new")
			time.Sleep(time.Hour)
			synctest.Wait()
			if tries < 30 || tries > 80 {
				t.Errorf("%v: %d tries in an hour", gone, tries)
			}
			all := d.Changes()
			if len(all) != 1 || all[0].State != Waiting || all[0].Why == "" {
				t.Errorf("%+v", all)
			}
			expect(t, "here", d.names(t, "open"), []string{"New.txt", "Plan.txt"})
			expect(t, "its contents", d.has(t, "open/New.txt"), "new")
			c.with(func() { c.fail = nil })
			// Somebody signed in.
			d.Retry()
			time.Sleep(time.Second)
			expect(t, "the server", c.has("open/New.txt"), "new")
			finish(t, d)
		})
	}
}

func TestARefusalIsToldAndTriedSeldom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		tries, why := 0, ErrDenied
		c.fail = func(what, p string) error {
			if what == "put" {
				tries++
				return why
			}
			return nil
		}
		d.make(t, "open/New.txt", "new")
		time.Sleep(time.Hour + stubborn/2)
		synctest.Wait()
		if all := d.Changes(); len(all) != 1 || all[0].State != Refused || all[0].Why != ErrDenied.Error() || tries > 7 {
			t.Errorf("%d tries: %+v", tries, all)
		}
		// Saved once more, it goes out at once.
		c.with(func() { tries = 0 })
		d.over(t, "open/New.txt", "newer")
		time.Sleep(3 * time.Second)
		synctest.Wait()
		expect(t, "tries after another version", tries, 1)
		// It can still be deleted and renamed, since it is only here.
		d.move(t, "open/New.txt", "open/Newest.txt")
		d.delete(t, "open/Newest.txt")
		c.with(func() { why, tries = ErrLocked, 0 })
		d.over(t, "open/Plan.txt", "mine")
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if all := d.Changes(); len(all) != 1 || all[0].State != Waiting || tries < 15 || tries > 25 {
			t.Errorf("%d tries: %+v", tries, all)
		}
		finish(t, d)
	})
}

func TestAFolderGoesOutBeforeWhatIsInIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.slow = time.Second / 2
		d := desk(t, c, t.TempDir())
		mkdir := func(p string) {
			t.Helper()
			if _, err := d.Mkdir(t.Context(), p); err != nil {
				t.Fatal(p, err)
			}
		}
		// As cp -r does it.
		mkdir("open/a")
		mkdir("open/a/b")
		d.make(t, "open/a/b/x", "x")
		d.make(t, "open/a/y", "y")
		expect(t, "at once", []any{d.names(t, "open/a"), d.names(t, "open/a/b")}, []any{[]string{"b/", "y"}, []string{"x"}})
		time.Sleep(10 * time.Second)
		done := c.changes()
		expect(t, "the first two", done[:2], []string{"folder open/a", "folder open/a/b"})
		expect(t, "the server", c.names(), []string{"Plan.txt", "a/", "a/b/", "a/b/x", "a/y"})

		// A file manager makes a folder first, and then the person gives it a name.
		mkdir("open/New folder")
		time.Sleep(10 * time.Second)
		if err := d.Rename(t.Context(), "open/New folder", "open/Minutes", false); err != nil {
			t.Fatal(err)
		}
		mkdir("open/New folder")
		if err := d.Rename(t.Context(), "open/New folder", "open/Photos", false); err != nil {
			t.Fatal(err)
		}
		expect(t, "here", d.names(t, "open"), []string{"Minutes/", "Photos/", "Plan.txt", "a/"})
		time.Sleep(naming + 2*time.Second)
		slices.Sort(done)
		done = c.changes()
		slices.Sort(done)
		expect(t, "the server", done, []string{"folder open/Minutes", "folder open/Photos"})
		if err := d.Remove(t.Context(), "open/Minutes", nil); !errors.Is(err, ErrStays) {
			t.Errorf("deleting one that is there: %v", err)
		}

		// One with something in it takes that along.
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		mkdir("open/c")
		mkdir("open/c/d")
		d.make(t, "open/c/d/z", "z")
		if err := d.Remove(t.Context(), "open/c", nil); !errors.Is(err, ErrNotEmpty) {
			t.Errorf("deleting one that is not empty: %v", err)
		}
		d.move(t, "open/c", "open/e")
		expect(t, "after it was moved", d.has(t, "open/e/d/z"), "z")
		c.with(func() { c.fail = nil })
		d.Retry()
		time.Sleep(10 * time.Second)
		expect(t, "the server", c.has("open/e/d/z"), "z")
		finish(t, d)
	})
}

func TestAProgramWritesWhileTheFileIsOnItsWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.slow = 10 * time.Second
		d := desk(t, c, t.TempDir())
		d.make(t, "open/New.txt", "first one")
		time.Sleep(5 * time.Second)
		d.over(t, "open/New.txt", "second")
		expect(t, "at once", d.has(t, "open/New.txt"), "second")
		time.Sleep(8 * time.Second)
		expect(t, "the server gets a whole one", c.has("open/New.txt"), "first one")
		expect(t, "here", d.has(t, "open/New.txt"), "second")
		time.Sleep(20 * time.Second)
		expect(t, "the server", c.has("open/New.txt"), "second")
		// A rename waits until it is clear whether the file is there.
		d.make(t, "open/Other.txt", "other")
		time.Sleep(5 * time.Second)
		if err := d.Rename(t.Context(), "open/Other.txt", "open/Name.txt", true); !errors.Is(err, ErrStays) {
			t.Errorf("a rename while it is sent: %v", err)
		}
		expect(t, "names", c.names(), []string{"New.txt", "Other.txt", "Plan.txt"})
		// The place of one that is on its way can be taken at any time.
		d.over(t, "open/Plan.txt", "a")
		time.Sleep(5 * time.Second)
		d.make(t, "open/x.tmp", "b")
		d.move(t, "open/x.tmp", "open/Plan.txt")
		expect(t, "here", d.has(t, "open/Plan.txt"), "b")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "b")
		expect(t, "names", c.names(), []string{"New.txt", "Other.txt", "Plan.txt"})
		finish(t, d)
	})
}

func TestAFileThatStaysOpenGoesOutToo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "THE")
		time.Sleep(held + 2*time.Second)
		expect(t, "the server", c.has("open/Plan.txt"), "THE old plan")
		put(t, f, "OUR")
		time.Sleep(held + 2*time.Second)
		expect(t, "the server later", c.has("open/Plan.txt"), "OUR old plan")
		shut(t, f)
		time.Sleep(time.Minute)
		expect(t, "changes", len(c.changes()), 2)
		finish(t, d)
	})
}

func TestAFileWithAHoleDoesNotGoOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "THE")
		// The disk is full.
		real := f.draft.data
		f.draft.data, err = os.Open(real.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), []byte("X"), 0); err == nil {
			t.Fatal("nobody heard of it")
		}
		f.draft.data.Close()
		f.draft.data = real
		if err := f.Flush(); err == nil {
			t.Error("the program thinks that it is saved")
		}
		f.Done()
		time.Sleep(time.Hour)
		expect(t, "the server", c.has("open/Plan.txt"), "the old plan")
		if all := d.Changes(); len(all) != 1 || all[0].State != Refused {
			t.Errorf("%+v", all)
		}
		d.over(t, "open/Plan.txt", "once more")
		time.Sleep(time.Minute)
		expect(t, "the server later", c.has("open/Plan.txt"), "once more")
		finish(t, d)
	})
}

func TestTheProgramEndsInTheMiddle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		d.names(t, "open")
		c.fail = func(string, string) error { return ErrOffline }
		if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
			t.Fatal(err)
		}
		d.make(t, "open/in/New.txt", "new")
		c.with(func() { c.fail = nil })
		d.over(t, "open/Plan.txt", "changed")
		d.make(t, "open/~$Plan.txt", "minji")
		d.make(t, "open/x.tmp", "scratch")
		half, touched := create(t, d, "open/Half.txt", "half"), create(t, d, "open/Touched.txt", "")
		synctest.Wait()
		// Nobody hears of the first one any more, as after a power cut.
		was := map[string][]byte{}
		for _, p := range left(t, dir) {
			was[p], _ = os.ReadFile(p)
		}
		finish(t, d)
		d.Allow([]string{"shut"}, dir, t.Logf)
		clear(c.files)
		c.save("open/Plan.txt", "the old plan")
		c.files["open/Plan.txt"].id = 1
		c.changes()
		for p, data := range was {
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		finish(t, d)

		e := desk(t, c, dir)
		names := e.names(t, "open")
		if len(names) != 4 || !strings.HasPrefix(names[0], "Half (recovered ") {
			t.Fatal(names)
		}
		expect(t, "here", names[1:], []string{"Plan.txt", "in/", "x.tmp"})
		expect(t, "what was changed", e.has(t, "open/Plan.txt"), "changed")
		time.Sleep(time.Minute)
		expect(t, "the server", c.names(), []string{names[0], "Plan.txt", "in/", "in/New.txt"})
		expect(t, "contents", []string{c.has("open/Plan.txt"), c.has("open/in/New.txt"), c.has("open/" + names[0])}, []string{"changed", "new", "half"})
		// The first drive is not really gone and has two files open, which Windows does not delete. What is left then goes at the next start.
		stops(t, e)
		// The test deletes them all at its end.
		half.Done()
		touched.Done()
	})
}

func TestARecordThatCannotBeReadIsLeftAlone(t *testing.T) {
	c, dir := newCabinet(), t.TempDir()
	for name, data := range map[string]string{"1.json": "{", "1.data": "work"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, heard := New(c, NewMemory(1<<20), nil, "x"), 0
	if err := d.Allow([]string{"open"}, dir, func(string, ...any) { heard++ }); err != nil {
		t.Errorf("nothing can be changed because of one file: %v", err)
	}
	expect(t, "how often the log has it", heard, 1)
	expect(t, "what is there", len(left(t, dir)), 2)
}

func TestAFolderIsClosedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "THE")
		if err := f.Flush(); err != nil {
			t.Fatal(err)
		}
		if err := d.Allow([]string{"shut"}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), []byte("x"), 0); !errors.Is(err, ErrClosed) {
			t.Errorf("writing goes on: %v", err)
		}
		if err := f.Flush(); !errors.Is(err, ErrClosed) {
			t.Errorf("the program does not hear of it: %v", err)
		}
		f.Done()
		time.Sleep(time.Hour)
		expect(t, "changes", len(c.changes()), 0)
		if all := d.Changes(); len(all) != 1 || all[0].Why != ErrClosed.Error() {
			t.Errorf("%+v", all)
		}
		if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		expect(t, "open again", c.has("open/Plan.txt"), "THE old plan")
		finish(t, d)
	})
}

func TestEverythingGoesOutBeforeTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.slow = time.Second
		d := desk(t, c, dir)
		if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
			t.Fatal(err)
		}
		for i := range 7 {
			d.make(t, fmt.Sprintf("open/in/%d", i), "x")
		}
		began := time.Now()
		if n := d.Settle(t.Context()); n != 0 || time.Since(began) > 5*time.Second {
			t.Errorf("%d are left after %v", n, time.Since(began))
		}
		expect(t, "the server", len(c.names()), 9)
		// What does not go out does not hold anybody up, and neither does what a program still writes.
		c.with(func() { c.fail = func(what, p string) error { return ErrOffline } })
		d.make(t, "open/late", "x")
		f := create(t, d, "open/writing", "x")
		began = time.Now()
		if n := d.Settle(t.Context()); n != 2 || time.Since(began) > 5*time.Second {
			t.Errorf("%d are left after %v", n, time.Since(began))
		}
		shut(t, f)
		finish(t, d)
	})
}

func TestScratchStaysHere(t *testing.T) {
	for _, name := range []string{"~$Plan.docx", "~WRD0001.tmp", "~WRL12.tmp", "x.tmp", "Plan.txt~", ".Plan.txt.swp", ".Plan.txt.swx", ".#Plan.txt", ".~lock.Plan.odt#", ".goutputstream-X1", "A1B2C3D4", "12345678",
		"film.mp4.part", "x.crdownload", "x.PARTIAL", ".DS_Store", "._x", "Thumbs.db", "Desktop.ini", ".Trash-1000", ".fuse_hidden01", ".nfs01"} {
		if !scratch(name) {
			t.Errorf("%s would go out", name)
		}
	}
	for _, name := range []string{"Plan.docx", "~x", "tmp", "x.tmp.txt", "swp", "a.swp", ".profile", ".gitignore", "a1b2c3d4", "A1B2C3D45", "ABCDEFGH", "part", "Thumbs", ".swp", "2026-12-28", "partial.txt", "Trash"} {
		if scratch(name) {
			t.Errorf("%s would stay here", name)
		}
	}
}

// TestNobodyLosesAnything does what programs do in any order, while the connection breaks, others save, and the drive ends in
// the middle of all. In the end every version that anybody saved is on the server, or was followed by a later one of the
// same person.
func TestNobodyLosesAnything(t *testing.T) {
	rounds := 60
	if testing.Short() {
		rounds = 15
	}
	if n, err := strconv.Atoi(os.Getenv("SPOONDRIVE_ROUNDS")); err == nil {
		rounds = n
	}
	for seed := range rounds {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { anyOrder(t, seed) })
		})
	}
}

func anyOrder(t *testing.T, seed int) {
	r := rand.New(rand.NewPCG(uint64(seed), 7))
	c, dir := newCabinet(), t.TempDir()
	c.slow = time.Duration(r.IntN(3000)) * time.Millisecond
	// The faults have dice of their own, which only the remote throws.
	dice := rand.New(rand.NewPCG(uint64(seed), 8))
	c.fail = func(what, _ string) error {
		if what != "list" && dice.IntN(5) == 0 {
			return []error{ErrOffline, ErrSignedOut, ErrLocked}[dice.IntN(3)]
		}
		return nil
	}
	c.lose = func(string, string) bool { return dice.IntN(6) == 0 }
	d := desk(t, c, dir)
	names := []string{"a.txt", "b.txt", "in/c.txt", "in/d.txt", "Plan.txt"}
	// mine is what was saved here last under each name, and theirs what others saved.
	mine, theirs, n := map[string]string{}, map[string]bool{}, 0
	var log []string
	note := func(format string, args ...any) {
		log = append(log, time.Now().Format("04:05.0 ")+fmt.Sprintf(format, args...))
	}
	fail := func(format string, args ...any) {
		t.Errorf("seed %d: "+format+"\n%s", append(append([]any{seed}, args...), strings.Join(log, "\n"))...)
	}
	d.Mkdir(t.Context(), "open/in")
	for range 40 {
		time.Sleep(time.Duration(r.IntN(4000)) * time.Millisecond)
		name := names[r.IntN(len(names))]
		p := "open/" + name
		n++
		data := fmt.Sprintf("%d of %s", n, name)
		switch r.IntN(8) {
		case 0, 1:
			f, err := d.Create(t.Context(), p, false)
			if err == nil {
				err = f.Truncate(t.Context(), 0)
				if err == nil {
					_, err = f.WriteAt(t.Context(), []byte(data), 0)
				}
				if err == nil {
					err = f.Flush()
				}
				f.Done()
			}
			note("write %s: %v", data, err)
			if err == nil {
				mine[name] = data
			}
		case 2, 3:
			tmp := path.Join(path.Dir(p), "x.tmp")
			d.Remove(t.Context(), tmp, nil)
			f, err := d.Create(t.Context(), tmp, true)
			if err != nil {
				note("scratch: %v", err)
				continue
			}
			f.WriteAt(t.Context(), []byte(data), 0)
			err = f.Flush()
			f.Done()
			if err == nil {
				err = d.Rename(t.Context(), tmp, p, true)
			}
			note("replace %s: %v", data, err)
			if err == nil {
				mine[name] = data
			}
		case 4:
			err := d.Rename(t.Context(), p, p+"~", true)
			note("aside %s: %v", name, err)
			if err != nil {
				continue
			}
			f, err := d.Create(t.Context(), p, true)
			if err == nil {
				f.WriteAt(t.Context(), []byte(data), 0)
				err = f.Flush()
				f.Done()
			}
			note("in its place %s: %v", data, err)
			if err == nil {
				mine[name] = data
				d.Remove(t.Context(), p+"~", nil)
			} else {
				// So do programs that could not save.
				note("back: %v", d.Rename(t.Context(), p+"~", p, true))
			}
		case 5:
			c.mu.Lock()
			if c.folders[parent(p)] {
				data = "theirs " + data
				c.store(p, []byte(data))
				theirs[data] = true
				note("somebody saves %s", data)
			}
			c.mu.Unlock()
		case 6:
			if want, is := mine[name]; is {
				f, err := d.Open(t.Context(), p)
				if err != nil {
					continue
				}
				buf := make([]byte, 100)
				size, err := f.ReadAt(t.Context(), buf, 0)
				f.Done()
				if !errors.Is(err, io.EOF) {
					// The connection broke, or somebody saved it since its folder was listed.
					continue
				}
				got := string(buf[:size])
				if got != want && !strings.HasPrefix(got, "theirs") && !strings.HasPrefix(got, "the old") {
					// After a conflict the name can lead to an older one of mine that somebody saved over.
					if !strings.HasSuffix(got, " of "+name) {
						fail("%s has %q, and %q was saved", name, got, want)
					}
				}
			}
		case 7:
			if r.IntN(3) > 0 {
				continue
			}
			note("the end, and another begin")
			was := map[string][]byte{}
			synctest.Wait()
			for _, p := range left(t, dir) {
				was[p], _ = os.ReadFile(p)
			}
			// The one before must not do anything any more, and nobody looks at it.
			d.Close()
			d.Allow(nil, dir, t.Logf)
			o := d.out.Load()
			for {
				o.mu.Lock()
				busy, moved := o.busy, o.moved
				o.mu.Unlock()
				if busy == 0 {
					break
				}
				<-moved
			}
			synctest.Wait()
			for _, p := range left(t, dir) {
				os.Remove(p)
			}
			for p, data := range was {
				os.WriteFile(p, data, 0o600)
			}
			d = desk(t, c, dir)
		}
	}
	c.with(func() { c.fail, c.lose = nil, nil })
	d.Retry()
	time.Sleep(time.Hour)
	if all := d.Changes(); len(all) != 0 {
		fail("%+v did not go out", all)
	}
	for name, data := range mine {
		if !c.sent[data] {
			fail("%s with %q is nowhere: %v", name, data, slices.Sorted(maps.Keys(c.sent)))
		}
	}
	for p, f := range c.files {
		if strings.Contains(p, ".tmp") || strings.Contains(p, "~") {
			fail("%s with %q went out", p, f.data)
		}
	}
	d.Rest()
	synctest.Wait()
	time.Sleep(time.Hour)
	d.Rest()
	finish(t, d)
}

// TestWhatCannotGoOutIsKept closes a folder in which something waits, with the drive and without it.
func TestWhatCannotGoOutIsKept(t *testing.T) {
	for _, running := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
			d := desk(t, c, dir)
			d.names(t, "open")
			d.has(t, "open/Plan.txt")
			c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
			if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
				t.Fatal(err)
			}
			d.make(t, "open/in/New.txt", "new")
			d.over(t, "open/Plan.txt", "changed")
			d.make(t, "open/~$Plan.txt", "minji")
			d.make(t, "open/empty.txt", "")
			// One of that name is there from another time, and stays.
			if err := os.MkdirAll(filepath.Join(to, "open"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(to, "open/Plan.txt"), []byte("from last week"), 0o600); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			all, err := Unsent(dir, []string{"open"})
			if err != nil || len(all) != 4 {
				t.Errorf("%+v %v", all, err)
			}
			expect(t, "what the drive says", len(d.Changes()), 4)

			// While the folder is open, nothing is taken out of it.
			keep := func(open ...string) (saved []string) {
				if running {
					// What this sends again is through before the next one closes the folder.
					if err := d.Allow(open, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					saved, err = d.Rescue(to)
				} else {
					saved, err = Rescue(dir, open, to)
				}
				if err != nil {
					t.Error(err)
				}
				slices.Sort(saved)
				return saved
			}
			if !running {
				finish(t, d)
			}
			expect(t, "saved from an open folder", keep("open"), []string{})
			expect(t, "saved", keep("shut"), []string{filepath.Join(to, "open/Plan (2).txt"), filepath.Join(to, "open/in/New.txt")})
			for name, want := range map[string]string{"open/Plan (2).txt": "changed", "open/in/New.txt": "new", "open/Plan.txt": "from last week"} {
				data, _ := os.ReadFile(filepath.Join(to, name))
				expect(t, name, string(data), want)
			}
			expect(t, "saved again", keep("shut"), []string{})
			expect(t, "what is left in the outbox", left(t, dir), []string{})
			all, err = Unsent(dir, []string{"open"})
			expect(t, "what waits", []any{len(all), err}, []any{0, nil})
			c.with(func() { c.fail = nil })
			c.changes()
			if running {
				expect(t, "what the drive says", len(d.Changes()), 0)
				if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
					t.Fatal(err)
				}
				d.Rest()
				expect(t, "the folder", d.names(t, "open"), []string{"Plan.txt"})
				expect(t, "the file", d.has(t, "open/Plan.txt"), "the old plan")
				time.Sleep(time.Hour)
				finish(t, d)
			}
			expect(t, "changes", len(c.changes()), 0)
		})
	}
}

// TestNothingIsTakenAwayThatWasNotKept has no room for what waits.
func TestNothingIsTakenAwayThatWasNotKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		d.names(t, "open")
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, "open/New.txt", "new")
		// A file is where the folder should be.
		to := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(to, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := d.Allow(nil, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		if saved, err := d.Rescue(to); err == nil || len(saved) != 0 {
			t.Errorf("%q %v", saved, err)
		}
		expect(t, "what waits", len(d.Changes()), 1)
		finish(t, d)
		if saved, err := Rescue(dir, nil, to); err == nil || len(saved) != 0 {
			t.Errorf("%q %v", saved, err)
		}
		all, err := Unsent(dir, []string{"open"})
		expect(t, "what is on the disk", []any{len(all), err}, []any{1, nil})
	})
}

// TestADamagedRecord has three files wait, and the disk loses what one of them is called. The other two go out all the same, and the
// contents of the third are where a person finds them.
func TestADamagedRecord(t *testing.T) {
	for how, damage := range map[string]func(at string) error{
		"empty": func(at string) error { return os.WriteFile(at, nil, 0o600) },
		"cut": func(at string) error {
			data, err := os.ReadFile(at)
			return errors.Join(err, os.WriteFile(at, data[:len(data)/2], 0o600))
		},
		"zeros":    func(at string) error { return os.WriteFile(at, make([]byte, 300), 0o600) },
		"a folder": func(at string) error { return errors.Join(os.Remove(at), os.Mkdir(at, 0o700)) },
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
				d := desk(t, c, dir)
				d.names(t, "open")
				c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
				d.make(t, "open/One.txt", "first")
				time.Sleep(time.Hour)
				first, err := filepath.Glob(filepath.Join(dir, "*.json"))
				if err != nil || len(first) != 1 {
					t.Fatal(first, err)
				}
				d.make(t, "open/Two.txt", "second")
				d.make(t, "open/Three.txt", "third")
				time.Sleep(time.Hour)
				finish(t, d)
				if err := damage(first[0]); err != nil {
					t.Fatal(err)
				}

				// A library that is turned on again gets here without Rescue. Nothing is lost then either.
				var heard atomic.Int32
				d = New(c, NewMemory(1<<20), nil, "x")
				if err := d.Allow([]string{"open"}, dir, func(format string, args ...any) {
					// What waits is tried at the same time, and says so too.
					if strings.HasPrefix(fmt.Sprintf(format, args...), first[0]+" is damaged") {
						heard.Add(1)
					}
				}); err != nil {
					t.Fatal(err)
				}
				expect(t, "what waits", len(d.Changes()), 2)
				expect(t, "how often the log has it", int(heard.Load()), 1)
				stops(t, d)

				saved, err := Rescue(dir, []string{"open"}, to)
				if err != nil || len(saved) != 1 || !strings.HasPrefix(filepath.Base(saved[0]), "recovered ") {
					t.Fatalf("%q %v", saved, err)
				}
				data, _ := os.ReadFile(saved[0])
				expect(t, "what is in it", string(data), "first")
				saved, err = Rescue(dir, []string{"open"}, to)
				expect(t, "saved again", []any{len(saved), err}, []any{0, nil})

				c.with(func() { c.fail = nil })
				d = desk(t, c, dir)
				d.Rest()
				time.Sleep(time.Hour)
				names := c.names()
				slices.Sort(names)
				expect(t, "on the server", names, []string{"Plan.txt", "Three.txt", "Two.txt"})
				finish(t, d)
				// The contents of what went out may stay until the next start.
				notes := slices.DeleteFunc(left(t, dir), func(at string) bool { return strings.HasSuffix(at, ".data") })
				expect(t, "the records that are left", notes, []string{first[0] + damaged})
			})
		})
	}
}

// TestAllSeeTheSameVersion opens a file twice, and one of the two begins to write. The system has one set of pages for both.
func TestAllSeeTheSameVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		open := func() *File {
			f, err := d.Open(t.Context(), "open/Plan.txt")
			if err != nil {
				t.Fatal(err)
			}
			return f.Shared()
		}
		read := func(f *File) string {
			buf := make([]byte, 100)
			n, err := f.ReadAt(t.Context(), buf, 0)
			if err != nil && !errors.Is(err, io.EOF) {
				t.Error(err)
			}
			return string(buf[:n])
		}
		reader, gone, writer := open(), open(), open()
		gone.Done()
		expect(t, "before", read(reader), "the old plan")
		put(t, writer, "THE")
		expect(t, "while it is written", read(reader), "THE old plan")
		late := open()
		expect(t, "for one that comes later", read(late), "THE old plan")
		shut(t, writer)
		// It is on the server long since, and the disk has let go of it.
		time.Sleep(quiet + mine + time.Hour)
		d.Rest()
		synctest.Wait()
		expect(t, "the server", c.has("open/Plan.txt"), "THE old plan")
		expect(t, "after a while", []string{read(reader), read(late)}, []string{"THE old plan", "THE old plan"})
		reader.Done()
		late.Done()
		finish(t, d)
		o := d.out.Load()
		if o != nil && len(o.files) != 0 {
			t.Errorf("%d files are still known as open", len(o.files))
		}
	})
}

// TestNamesInAnyCase is what a system needs on which programs write names as they like.
func TestNamesInAnyCase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.folders["open/Deep"] = true
		c.save("open/Deep/Budget.xlsx", "1")
		d := desk(t, c, dir)
		d.make(t, "open/Deep/New.txt", "new")
		if _, err := d.Mkdir(t.Context(), "open/Deep/Made"); err != nil {
			t.Fatal(err)
		}
		d.make(t, "open/Deep/Made/보고서.txt", "x")
		for p, want := range map[string]string{
			"open/Plan.txt": "open/Plan.txt", "OPEN/PLAN.TXT": "open/Plan.txt", "Open": "open", "open/deep/budget.XLSX": "open/Deep/Budget.xlsx", "open/deep/new.txt": "open/Deep/New.txt",
			"open/DEEP/made/보고서.TXT": "open/Deep/Made/보고서.txt",
			// What is not there stays as somebody writes it, in the folder as that is written.
			"OPEN/deep/Other.TXT": "open/Deep/Other.TXT", "OPEN/none/deep/X": "open/none/deep/X",
			// Elsewhere, and where a name only begins the same.
			"SHUT/theirs.txt": "SHUT/theirs.txt", "OPENED/x": "OPENED/x", "": "",
		} {
			expect(t, p, d.Spelled(t.Context(), p), want)
		}
		// Only the case of a name changes, for a file that is here alone.
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, "open/note.txt", "note")
		d.move(t, "open/note.txt", "open/Note.txt")
		expect(t, "the folder", d.names(t, "open"), []string{"Deep/", "Note.txt", "Plan.txt"})
		expect(t, "the file", d.has(t, "open/Note.txt"), "note")
		c.with(func() { c.fail = nil })
		if err := d.Allow([]string{""}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		expect(t, "with all of it open", d.Spelled(t.Context(), "Open/plan.TXT"), "open/Plan.txt")
		finish(t, d)
		expect(t, "with nothing open", d.Spelled(t.Context(), "Open/plan.TXT"), "Open/plan.TXT")
	})
}

// TestTheDiskRestsWhileAFileWaits has files that cannot go out for a day. Nothing about them changes, and so nothing is written.
func TestTheDiskRestsWhileAFileWaits(t *testing.T) {
	for _, why := range []error{ErrOffline, ErrSignedOut, ErrLocked, ErrFull} {
		synctest.Test(t, func(t *testing.T) {
			c, dir := newCabinet(), t.TempDir()
			d := desk(t, c, dir)
			tries := 0
			c.with(func() {
				c.fail = func(what, _ string) error {
					if what == "put" {
						tries++
						return why
					}
					return nil
				}
			})
			d.make(t, "open/new.txt", "new")
			d.over(t, "open/Plan.txt", "another plan")
			time.Sleep(time.Minute)
			records := func() (all []os.FileInfo) {
				names, err := filepath.Glob(dir + "/*.json")
				if err != nil || len(names) != 2 {
					t.Fatalf("%v: %q, %v", why, names, err)
				}
				for _, name := range names {
					one, err := os.Stat(name)
					if err != nil {
						t.Fatal(err)
					}
					all = append(all, one)
				}
				return all
			}
			before := records()
			c.with(func() { tries = 0 })
			time.Sleep(24 * time.Hour)
			n := 0
			c.with(func() { n = tries })
			for i, one := range records() {
				if !os.SameFile(one, before[i]) || !one.ModTime().Equal(before[i].ModTime()) {
					t.Errorf("%v: after %d tries, %s was written again", why, n, one.Name())
				}
			}
			if n < 100 {
				t.Errorf("%v: it was tried %d times in a day", why, n)
			}
			// It goes on from there after a restart too.
			finish(t, d)
			c.with(func() { c.fail = nil })
			d = desk(t, c, dir)
			time.Sleep(time.Hour)
			if c.has("open/new.txt") != "new" || c.has("open/Plan.txt") != "another plan" || len(d.Changes()) != 0 {
				t.Errorf("%v: there is %q, and %+v waits", why, c.names(), d.Changes())
			}
			finish(t, d)
		})
	}
}

// TestAPersonHearsOfWhatNeedsOne collects what the engine wants somebody to know about.
func TestAPersonHearsOfWhatNeedsOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := New(c, NewMemory(1<<20), nil, "x")
		var mu sync.Mutex
		var heard []Trouble
		d.Trouble = func(one Trouble) { mu.Lock(); heard = append(heard, one); mu.Unlock() }
		if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
			t.Fatal(err)
		}
		defer finish(t, d)
		take := func() []Trouble { mu.Lock(); defer mu.Unlock(); all := heard; heard = nil; return all }
		because := func(err error) {
			c.with(func() {
				c.fail = func(what, _ string) error {
					if what == "put" || err == ErrOffline {
						// Without a network nothing gets an answer.
						return err
					}
					return nil
				}
			})
		}
		// Without a network and without a sign-in there is nothing to do about this file.
		for _, err := range []error{ErrOffline, ErrSignedOut, ErrClosed} {
			because(nil)
			f := create(t, d, "open/"+err.Error()+".txt", "x")
			because(err)
			shut(t, f)
			time.Sleep(2 * time.Hour)
			if all := take(); len(all) != 0 {
				t.Errorf("%v: %+v", err, all)
			}
		}
		because(nil)
		time.Sleep(20 * time.Minute)
		// One that somebody else has open goes out mostly by itself.
		because(ErrLocked)
		shut(t, create(t, d, "open/locked.txt", "x"))
		time.Sleep(5 * time.Minute)
		if all := take(); len(all) != 0 {
			t.Errorf("after five minutes: %+v", all)
		}
		time.Sleep(5 * time.Hour)
		if all := take(); len(all) != 1 || all[0] != (Trouble{Path: "open/locked.txt", Why: ErrLocked.Error()}) {
			t.Errorf("locked: %+v", all)
		}
		because(nil)
		time.Sleep(time.Minute)
		if all := take(); len(all) != 1 || all[0] != (Trouble{Path: "open/locked.txt", Sent: true}) {
			t.Errorf("it went out after that: %+v", all)
		}
		because(ErrFull)
		shut(t, create(t, d, "open/full.txt", "x"))
		time.Sleep(5 * time.Hour)
		if all := take(); len(all) != 1 || all[0] != (Trouble{Path: "open/full.txt", Why: ErrFull.Error()}) {
			t.Errorf("full: %+v", all)
		}
		because(nil)
		d.Retry()
		time.Sleep(time.Minute)

		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "the new plan")
		c.save("open/Plan.txt", "what somebody else saved")
		shut(t, f)
		time.Sleep(time.Minute)
		all := take()
		if len(all) != 1 || all[0].Path != "open/Plan.txt" || all[0].Why != "" || c.has("open/"+all[0].Kept) != "the new plan" {
			t.Errorf("conflict: %+v, %q", all, c.names())
		}
	})
}

// TestANewTagAloneIsNoConflict has the server give files another tag some time after it got them, and nobody else change them.
func TestANewTagAloneIsNoConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.save("open/Report.docx", wordy("the old report"))
		d := desk(t, c, dir)
		// A file that is there already.
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "THE")
		c.touch("open/Plan.txt")
		shut(t, f)
		time.Sleep(time.Minute)
		expect(t, "the plan", c.has("open/Plan.txt"), "THE old plan")
		// The next versions of it, of a document, and of a new picture. All of them go on from what was sent before.
		d.over(t, "open/Report.docx", wordy("the report"))
		d.make(t, "open/Photo.png", "a picture")
		for i := range 3 {
			time.Sleep(time.Minute)
			for _, name := range []string{"open/Plan.txt", "open/Report.docx", "open/Photo.png"} {
				c.touch(name)
			}
			d.over(t, "open/Plan.txt", fmt.Sprint("plan ", i))
			d.over(t, "open/Report.docx", wordy(fmt.Sprint("report ", i)))
			d.make(t, "open/Photo.tmp", fmt.Sprint("picture ", i))
			d.move(t, "open/Photo.tmp", "open/Photo.png")
		}
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"Photo.png", "Plan.txt", "Report.docx"})
		expect(t, "the last ones", []string{c.has("open/Plan.txt"), c.has("open/Photo.png")}, []string{"plan 2", "picture 2"})
		expect(t, "the report", part(c.has("open/Report.docx"), "word/document.xml"), "report 2")

		// It is known after a restart too.
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.over(t, "open/Plan.txt", "after that")
		time.Sleep(time.Minute)
		finish(t, d)
		c.with(func() { c.fail = nil })
		c.touch("open/Plan.txt")
		e := desk(t, c, dir)
		time.Sleep(time.Minute)
		expect(t, "after a restart", []any{c.names(), c.has("open/Plan.txt")}, []any{[]string{"Photo.png", "Plan.txt", "Report.docx"}, "after that"})
		finish(t, e)
	})
}

// TestTheContentsDecide has two people save, with tags that say nothing about who did.
func TestTheContentsDecide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		for _, name := range []string{"open/Plan.txt", "open/Report.docx"} {
			mine, theirs := "mine", "them"
			if strings.HasSuffix(name, ".docx") {
				mine, theirs = wordy(mine), wordy(theirs)
			}
			f, err := d.Create(t.Context(), name, false)
			if err != nil {
				t.Fatal(err)
			}
			put(t, f, mine)
			shut(t, f)
			time.Sleep(time.Minute)
			g, err := d.Open(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			put(t, g, "more")
			c.save(name, theirs)
			c.touch(name)
			shut(t, g)
			time.Sleep(time.Minute)
			if got := c.has(name); got != theirs && got != string(stamped([]byte(theirs))) {
				t.Errorf("%s was written over: %q", name, got)
			}
		}
		if names := c.names(); len(names) != 4 || !strings.HasPrefix(names[0], "Plan (conflict ") || !strings.HasPrefix(names[2], "Report (conflict ") {
			t.Errorf("%q", names)
		}
		finish(t, d)
	})
}

// TestSavedAgainBeforeTheAnswerCame loses the answer to a version, and somebody saves the next one before the drive has asked again.
// What the server has then came from here, and is nobody else's.
func TestSavedAgainBeforeTheAnswerCame(t *testing.T) {
	const p = "open/New.txt"
	for name, next := range map[string]func(t *testing.T, d *Drive){
		"in its place": func(t *testing.T, d *Drive) { d.over(t, p, "second") },
		"a new file over it": func(t *testing.T, d *Drive) {
			d.make(t, "open/x.tmp", "second")
			d.move(t, "open/x.tmp", p)
		},
		"the old one out of the way": func(t *testing.T, d *Drive) {
			d.move(t, p, p+"~")
			f, err := d.Create(t.Context(), p, true)
			if err != nil {
				t.Fatal(err)
			}
			put(t, f, "second")
			shut(t, f)
			d.delete(t, p+"~")
		},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " ", restart), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, dir := newCabinet(), t.TempDir()
					d := desk(t, c, dir)
					first := true
					c.with(func() {
						c.lose = func(string, string) bool { was := first; first = false; return was }
						c.fail = func(what, _ string) error {
							if !first && what == "put" {
								return ErrOffline
							}
							return nil
						}
					})
					d.make(t, p, "first")
					time.Sleep(10 * time.Second)
					expect(t, "the first one", c.has(p), "first")
					if restart {
						finish(t, d)
						d = desk(t, c, dir)
					}
					next(t, d)
					c.with(func() { c.fail = nil })
					d.Retry()
					time.Sleep(time.Minute)
					expect(t, "names", c.names(), []string{"New.txt", "Plan.txt"})
					expect(t, "the server", c.has(p), "second")
					finish(t, d)
				})
			})
		}
	}

	// Only the first one of many arrives. Those after it are written in the same place, and none of them gets through.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		first := true
		c.with(func() {
			c.lose = func(string, string) bool { was := first; first = false; return was }
			c.fail = func(what, _ string) error {
				if !first && what == "put" {
					return ErrOffline
				}
				return nil
			}
		})
		d.make(t, p, "first")
		for i := range 5 {
			time.Sleep(time.Minute)
			d.over(t, p, fmt.Sprint("version ", i))
		}
		time.Sleep(time.Minute)
		finish(t, d)
		d = desk(t, c, dir)
		d.over(t, p, "the last")
		time.Sleep(time.Minute)
		// The last one arrives too, and its answer gets lost as well.
		c.with(func() { first = true })
		time.Sleep(time.Hour)
		c.with(func() { c.fail, c.lose = nil, nil })
		d.over(t, p, "one more")
		d.Retry()
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"New.txt", "Plan.txt"})
		expect(t, "the server", c.has(p), "one more")
		finish(t, d)
	})

	// The same, and somebody else saves in between.
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		first := true
		c.with(func() { c.lose = func(string, string) bool { was := first; first = false; return was } })
		d.make(t, p, "first")
		time.Sleep(quiet + time.Second/2)
		expect(t, "the first one", c.has(p), "first")
		c.save(p, "their")
		d.over(t, p, "second")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has(p), "their")
		if names := c.names(); len(names) != 3 {
			t.Errorf("%q", names)
		}
		finish(t, d)
	})
}

// closes is a close after which the program still has the file open.
func closes(t *testing.T, _ *Drive, f *File) {
	t.Helper()
	if err := f.Closes(); err != nil {
		t.Error(err)
	}
}

// TestClosingSaysThatNothingIsSaved has no room on the disk when a program closes what it has written over a saved version.
func TestClosingSaysThatNothingIsSaved(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("nothing is refused")
	}
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		d.names(t, "open")
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, p, "the first version")
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		put(t, f, "the second")
		// A folder that takes no new file is as good as a full disk.
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		if err := f.Closes(); err == nil {
			t.Error("the program hears nothing")
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := f.Closes(); err != nil {
			t.Error(err)
		}
		f.Done()
		c.with(func() { c.fail = nil })
		d.Retry()
		time.Sleep(20 * time.Minute)
		expect(t, "the server", c.has(p), "the second")
		finish(t, d)
	})
}

// TestNoOldVersionOverANewOne has a version arrive while a program writes the next one, and then everything ends.
func TestNoOldVersionOverANewOne(t *testing.T) {
	const p = "open/New.txt"
	for _, one := range []struct {
		name string
		// does is what programs do while the version is on its way. It returns the file that is still open.
		does func(t *testing.T, d *Drive, f *File) *File
		want map[string]string
	}{
		{"the next command of a shell writes", func(t *testing.T, _ *Drive, f *File) *File {
			if _, err := f.WriteAt(t.Context(), []byte(" two"), 3); err != nil {
				t.Fatal(err)
			}
			return f
		}, map[string]string{"New.txt": "one", "recovered": "one two"}},
		{"another version is saved, and the one after it begun", func(t *testing.T, d *Drive, f *File) *File {
			f.Done()
			d.over(t, p, "the version after that")
			f, err := d.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(t.Context(), 0); err != nil {
				t.Fatal(err)
			}
			put(t, f, "half of")
			return f
		}, map[string]string{"New.txt": "the version after that", "recovered": "half of"}},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				d := desk(t, c, dir)
				d.names(t, "open")
				c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
				d.make(t, p, "the version from before")
				f, err := d.Open(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(t.Context(), 0); err != nil {
					t.Fatal(err)
				}
				put(t, f, "one")
				closes(t, d, f)
				c.with(func() { c.fail, c.slow = nil, 10*time.Second })
				d.Retry()
				time.Sleep(5 * time.Second)
				f = one.does(t, d, f)
				if c.has(p) == "one" {
					t.Error("it was there too early")
				}
				for n := 0; n < 30 && c.has(p) != "one"; n++ {
					time.Sleep(time.Second)
				}
				time.Sleep(time.Second)
				expect(t, "the server before the end", c.has(p), "one")
				// Nothing more goes out from here, and another drive has what is on the disk now.
				synctest.Wait()
				now := copiedTo(t, dir)
				f.Done()
				if err := d.Allow(nil, "", t.Logf); err != nil {
					t.Fatal(err)
				}
				c.with(func() { c.slow = 0 })
				e := desk(t, c, now)
				time.Sleep(time.Minute)
				sent := map[string]string{}
				for _, name := range c.names() {
					data := c.has("open/" + name)
					if strings.HasPrefix(name, "New (recovered ") {
						name = "recovered"
					}
					sent[name] += data
				}
				one.want["Plan.txt"] = "the old plan"
				expect(t, "the server after that", sent, one.want)
				finish(t, e)
			})
		})
	}
}

// TestThePowerGoesWhileAVersionArrives ends everything before the answer comes, while a program writes on. An older version is only here.
func TestThePowerGoesWhileAVersionArrives(t *testing.T) {
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		d.names(t, "open")
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, p, "the version from before")
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		put(t, f, "one")
		closes(t, d, f)
		c.with(func() { c.fail, c.slow = nil, 10*time.Second })
		d.Retry()
		time.Sleep(5 * time.Second)
		if _, err := f.WriteAt(t.Context(), []byte(" two"), 3); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		now := copiedTo(t, dir)
		for n := 0; n < 30 && c.has(p) != "one"; n++ {
			time.Sleep(time.Second)
		}
		expect(t, "the server gets it", c.has(p), "one")
		f.Done()
		if err := d.Allow(nil, "", t.Logf); err != nil {
			t.Fatal(err)
		}
		c.with(func() { c.slow = 0 })
		e := desk(t, c, now)
		time.Sleep(time.Minute)
		sent := map[string]string{}
		for _, name := range c.names() {
			kind := name
			for _, one := range []string{"recovered", "conflict"} {
				if strings.HasPrefix(name, "New ("+one+" ") {
					kind = one
				}
			}
			sent[kind] += c.has("open/" + name)
		}
		expect(t, "the server after that", sent, map[string]string{"Plan.txt": "the old plan", "New.txt": "one",
			"conflict": "the version from before", "recovered": "one two"})
		finish(t, e)
	})
}

// TestACommandThatSaysNothing has a shell open a file for a command that takes long, over a version that the server does not have yet.
func TestACommandThatSaysNothing(t *testing.T) {
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		d.make(t, p, "the first version")
		time.Sleep(10 * time.Second)
		d.over(t, p, "the second version")
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		closes(t, d, f)
		time.Sleep(time.Hour)
		expect(t, "an hour later", c.has(p), "the first version")
		synctest.Wait()
		// If everything ended now, the second version would go out.
		e := desk(t, newCabinet(), copiedTo(t, dir))
		expect(t, "after a crash", e.has(t, p), "the second version")
		finish(t, e)
		put(t, f, "done")
		f.Done()
		time.Sleep(10 * time.Second)
		expect(t, "at the end", c.has(p), "done")
		finish(t, d)
	})
}

// TestHalfAVersionIsNotSent has a program begin the next version in the moment between the look at what is due and the sending.
func TestHalfAVersionIsNotSent(t *testing.T) {
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.names(t, "open")
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, p, "the saved version")
		time.Sleep(10 * time.Minute)
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		put(t, f, "half of")
		c.with(func() { c.fail = nil })
		o := d.out.Load()
		o.mu.Lock()
		j := job{o.at(p), o.at(p).to, p}
		o.mu.Unlock()
		if _, err := o.deliver(j); !errors.Is(err, errAgain) {
			t.Error(err)
		}
		expect(t, "the server", c.names(), []string{"Plan.txt"})
		f.Done()
		d.Retry()
		time.Sleep(time.Minute)
		expect(t, "the server at the end", c.has(p), "half of")
		finish(t, d)
	})
}

// TestWhatDidNotGetOutIsTriedAgain takes two versions of a file out of a folder that was closed, and the disk does not take the first.
func TestWhatDidNotGetOutIsTriedAgain(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("nothing keeps this one from reading a file")
	}
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
		d := desk(t, c, dir)
		d.names(t, "open")
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d.make(t, p, "the saved version")
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		put(t, f, "half of")
		synctest.Wait()
		now, half := copiedTo(t, dir), ""
		for _, at := range left(t, now) {
			if data, err := os.ReadFile(at); err == nil && string(data) == "half of" {
				half = at
			}
		}
		if err := os.Chmod(half, 0); err != nil {
			t.Fatal(err)
		}
		if saved, err := Rescue(now, nil, to); err == nil || len(saved) != 0 {
			t.Errorf("%q %v", saved, err)
		}
		if err := os.Chmod(half, 0o600); err != nil {
			t.Fatal(err)
		}
		saved, err := Rescue(now, nil, to)
		if err != nil {
			t.Error(err)
		}
		var all []string
		for _, at := range saved {
			data, _ := os.ReadFile(at)
			all = append(all, string(data))
		}
		slices.Sort(all)
		expect(t, "what is there", all, []string{"half of", "the saved version"})
		expect(t, "what is left", len(left(t, now)), 0)
		c.with(func() { c.fail = nil })
		f.Done()
		finish(t, d)
	})
}

// TestASavedVersionStaysUntilTheNextOne writes over a version that the server does not have yet, and everything ends in the middle.
func TestASavedVersionStaysUntilTheNextOne(t *testing.T) {
	const p, first, half = "open/New.txt", "all of the first version", "half of"
	// after returns what a new drive has in the folder that is open, and what the server gets from it.
	after := func(t *testing.T, was map[string][]byte) (here, sent map[string]string) {
		c, dir := newCabinet(), t.TempDir()
		for name, data := range was {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// It is the same after another end, before anything went out.
		c.fail = func(string, string) error { return ErrOffline }
		stops(t, desk(t, c, dir))
		c.with(func() { c.fail = nil })
		d := desk(t, c, dir)
		here, sent = map[string]string{}, map[string]string{}
		name := func(name string) string {
			if strings.HasPrefix(name, "New (recovered ") {
				return "recovered"
			}
			return name
		}
		for _, one := range d.names(t, "open") {
			here[name(one)] += d.has(t, "open/"+one)
		}
		time.Sleep(time.Minute)
		for _, one := range c.names() {
			sent[name(one)] += c.has("open/" + one)
		}
		finish(t, d)
		return here, sent
	}
	for _, one := range []struct {
		name string
		// sending is whether the first version is on its way at that moment, and refused whether it does not get there.
		sending, refused bool
		then             string
		// next is what happens then, while the program still has it open another way.
		next func(t *testing.T, d *Drive, f *File)
		want map[string]string
	}{
		{name: "a shell has closed it before anything is in it", next: closes, want: map[string]string{"New.txt": first}},
		{name: "one command is done", then: half, next: closes, want: map[string]string{"New.txt": half, "recovered": first}},
		{name: "the next one writes", then: half, next: func(t *testing.T, d *Drive, f *File) {
			closes(t, d, f)
			if _, err := f.WriteAt(t.Context(), []byte(" the second"), int64(len(half))); err != nil {
				t.Error(err)
			}
		}, want: map[string]string{"New.txt": first, "recovered": half + " the second"}},
		{name: "somebody else has saved it since", then: half, next: func(t *testing.T, d *Drive, f *File) {
			closes(t, d, f)
			d.over(t, p, "another version")
		}, want: map[string]string{"New.txt": "another version"}},
		{name: "one command is done while the first version is on its way", sending: true, then: half, next: closes, want: map[string]string{"New.txt": half, "recovered": first}},
		{name: "it waits", then: half, want: map[string]string{"New.txt": first, "recovered": half}},
		{name: "nothing is written yet", then: "", want: map[string]string{"New.txt": first}},
		{name: "it is on its way", sending: true, then: half, want: map[string]string{"New.txt": first, "recovered": half}},
		{name: "it does not arrive", sending: true, refused: true, then: half, want: map[string]string{"New.txt": first, "recovered": half}},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				d := desk(t, c, dir)
				d.names(t, "open")
				c.with(func() {
					c.fail = func(string, string) error {
						if one.sending && !one.refused {
							return nil
						}
						return ErrOffline
					}
					if one.sending {
						c.slow = 10 * time.Second
					}
				})
				d.make(t, p, first)
				if one.sending {
					time.Sleep(5 * time.Second)
				}
				f, err := d.Open(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(t.Context(), 0); err != nil {
					t.Fatal(err)
				}
				if one.then != "" {
					put(t, f, one.then)
				}
				if one.next != nil {
					one.next(t, d, f)
				}
				if one.refused {
					time.Sleep(10 * time.Second)
				}
				synctest.Wait()
				was := map[string][]byte{}
				for _, at := range left(t, dir) {
					data, err := os.ReadFile(at)
					if err != nil {
						t.Fatal(err)
					}
					was[filepath.Base(at)] = data
				}
				here, sent := after(t, was)
				one.want["Plan.txt"] = "the old plan"
				expect(t, "here after that", here, one.want)
				expect(t, "the server after that", sent, one.want)
				// Without such an end there is only the last version.
				if err := f.Truncate(t.Context(), 0); err != nil {
					t.Fatal(err)
				}
				put(t, f, "the second version")
				if err := f.Flush(); err != nil {
					t.Fatal(err)
				}
				f.Done()
				c.with(func() { c.fail, c.slow = nil, 0 })
				d.Retry()
				time.Sleep(20 * time.Minute)
				expect(t, "the server", c.names(), []string{"New.txt", "Plan.txt"})
				expect(t, "contents", c.has(p), "the second version")
				finish(t, d)
				// The last version stays until a listing has it.
				if on := left(t, dir); len(on) > 1 {
					t.Errorf("on the disk is still %q", on)
				}
			})
		})
	}
}
