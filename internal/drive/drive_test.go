package drive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// shelf is a remote with one file, which the test changes as it likes.
type shelf struct {
	mu      sync.Mutex
	data    []byte
	version int
	fail    error
	lists   int
	reads   int
	wait    time.Duration
}

func (s *shelf) List(_ context.Context, folder string) ([]Entry, error) {
	time.Sleep(s.wait)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists++
	if s.fail != nil {
		return nil, s.fail
	}
	return []Entry{{Name: "a", Size: int64(len(s.data)), ETag: s.etag()}, {Name: "sub", Folder: true}, {Name: "../x"}, {Name: "a"}}, nil
}

func (s *shelf) etag() string { return fmt.Sprintf(`"%d"`, s.version) }

func (s *shelf) Read(_ context.Context, _ string, off, n int64) ([]byte, Version, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.fail != nil {
		return nil, Version{}, s.fail
	}
	return bytes.Clone(s.data[off : off+n]), Version{ETag: s.etag(), Size: int64(len(s.data))}, nil
}

func (s *shelf) change(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data, s.version = data, s.version+1
}

func (s *shelf) broken(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = err
}

// content makes bytes that differ from place to place.
func content(n int, seed byte) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i>>12) ^ byte(i) ^ seed
	}
	return out
}

// age makes a listing older than it is.
func (d *Drive) age(p string, by time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.folders[p].at = d.folders[p].at.Add(-by)
	d.folders[p].missed = d.folders[p].missed.Add(-by)
}

func read(t *testing.T, d *Drive, off, n int) ([]byte, error) {
	t.Helper()
	f, err := d.Open(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, n)
	got, err := f.ReadAt(context.Background(), buf, int64(off))
	return buf[:got], err
}

func TestReadsAcrossBlocks(t *testing.T) {
	s := &shelf{data: content(3*blockSize+100, 0)}
	d := New(s, NewMemory(1<<20), nil, "x")
	for _, at := range [][2]int{{0, 10}, {blockSize - 5, 10}, {blockSize - 5, 2*blockSize + 10}, {3 * blockSize, 100}} {
		got, err := read(t, d, at[0], at[1])
		if err != nil || !bytes.Equal(got, s.data[at[0]:at[0]+at[1]]) {
			t.Errorf("%v: %v", at, err)
		}
	}
	if len(d.Readings()) != 0 {
		t.Error("a file that no program opened is shown")
	}
}

func TestTwoVersionsNeverMix(t *testing.T) {
	s := &shelf{data: content(2*blockSize, 1)}
	d := New(s, NewMemory(1<<20), nil, "x")
	f, err := d.Open(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	if _, err := f.ReadAt(context.Background(), buf, 0); err != nil {
		t.Fatal(err)
	}
	// The same size, so that only the version tells them apart.
	s.change(content(2*blockSize, 2))
	if _, err := f.ReadAt(context.Background(), buf, blockSize); !errors.Is(err, ErrChanged) {
		t.Errorf("got %v", err)
	}
	// Opened again it is the new version at once, and not after the listing ran out.
	if got, err := read(t, d, blockSize, 100); err != nil || !bytes.Equal(got, s.data[blockSize:blockSize+100]) {
		t.Errorf("the new version: %v", err)
	}
}

func TestMemoryIsGivenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &shelf{data: content(5*blockSize, 1)}
		d := New(s, NewMemory(64<<20), nil, "x")
		f, err := d.Open(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		read := func(index int64) {
			t.Helper()
			buf := make([]byte, 100)
			if _, err := f.ReadAt(t.Context(), buf, index*blockSize); err != nil || !bytes.Equal(buf, s.data[index*blockSize:][:100]) {
				t.Errorf("block %d: %v", index, err)
			}
		}
		read(4)
		read(2)
		time.Sleep(idle - time.Second)
		read(2)
		d.Rest()
		d.blocks.Rest()
		if n := len(d.blocks.byKey); n != 2 {
			t.Errorf("%d blocks before the time is over", n)
		}
		time.Sleep(2 * time.Second)
		d.Rest()
		d.blocks.Rest()
		if n := len(d.blocks.byKey); n != 1 || d.blocks.order.Len() != 1 {
			t.Errorf("%d blocks, and one was used just now", n)
		}
		// An open file goes on, and only what is gone is fetched again.
		read(2)
		read(4)
		if s.reads != 3 {
			t.Errorf("%d requests", s.reads)
		}
	})
}

func TestOldListingWhileTheServerIsAway(t *testing.T) {
	s := &shelf{data: content(10, 0)}
	d := New(s, NewMemory(1<<20), nil, "x")
	if _, err := d.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []error{ErrOffline, ErrSignedOut} {
		s.broken(gone)
		d.age("", time.Hour)
		if e, err := d.List(context.Background(), ""); err != nil || len(e) != 2 {
			t.Errorf("%v: %v %v", gone, e, err)
		}
	}
	// A folder that is gone has to look gone.
	s.broken(ErrNotFound)
	d.age("", time.Hour)
	if _, err := d.List(context.Background(), ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted folder: %v", err)
	}
}

// TestListingsOnTheDisk starts the drive again and again, as after a restart of the computer.
func TestListingsOnTheDisk(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	dir, ctx := t.TempDir(), context.Background()
	s := &shelf{data: content(10, 0)}
	start := func() (*Drive, *Copies) {
		t.Helper()
		c, err := OpenCopies(dir, 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		return New(s, NewMemory(1<<20), c, "x"), c
	}
	// It is written after the answer is out.
	soon := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	onDisk := func(d *Drive, size int64) func() bool {
		return func() bool { f := d.copied(""); return f != nil && f.byName["a"].Size == size }
	}
	d, _ := start()
	if _, err := d.List(ctx, ""); err != nil {
		t.Fatal(err)
	}
	soon("no listing on the disk", onDisk(d, 10))

	// After a start it is there at once, and nobody asks the server for what is new enough.
	d, _ = start()
	if all, err := d.List(ctx, ""); err != nil || len(all) != 2 || s.lists != 1 {
		t.Errorf("after a start: %v %v with %d requests", all, err, s.lists)
	}
	// An older one is shown at once too, and the new one takes its place in both.
	s.change(content(20, 0))
	d.age("", time.Minute)
	if e, err := d.Lookup(ctx, "a"); err != nil || e.Size != 10 {
		t.Errorf("an older one: %v %v", e, err)
	}
	soon("the new one is not on the disk", onDisk(d, 20))
	soon("the new one is not shown", func() bool { e, err := d.Lookup(ctx, "a"); return err == nil && e.Size == 20 })

	// Without a network, what was seen before is there after a start.
	s.broken(ErrOffline)
	d, _ = start()
	if e, err := d.Lookup(ctx, "a"); err != nil || e.Size != 20 {
		t.Errorf("without a network: %v %v", e, err)
	}
	if _, err := d.List(ctx, "sub"); !errors.Is(err, ErrOffline) {
		t.Errorf("a folder that nobody saw: %v", err)
	}

	// What is known to be wrong does not come back from the disk, and neither does a folder that is gone.
	s.broken(nil)
	s.change(content(30, 0))
	d.forget("a")
	if e, err := d.Lookup(ctx, "a"); err != nil || e.Size != 30 {
		t.Errorf("after it was found to be old: %v %v", e, err)
	}
	soon("the listing after that is not on the disk", onDisk(d, 30))
	s.broken(ErrDenied)
	d.age("", time.Hour)
	if _, err := d.List(ctx, ""); !errors.Is(err, ErrDenied) {
		t.Errorf("a folder that is closed now: %v", err)
	}
	soon("a listing that nobody may see any more is on the disk", func() bool { return d.copied("") == nil })

	// Clearing takes the listings with it.
	s.broken(nil)
	d, c := start()
	if _, err := d.List(ctx, ""); err != nil {
		t.Fatal(err)
	}
	soon("no listing on the disk", onDisk(d, 30))
	c.Clear()
	if d.copied("") != nil {
		t.Error("it is there after clearing")
	}
}

// BenchmarkListingOnTheDisk is a folder with 5,000 files after a start.
func BenchmarkListingOnTheDisk(b *testing.B) {
	c, err := OpenCopies(b.TempDir(), 1<<30)
	if err != nil {
		b.Fatal(err)
	}
	f := &folder{at: time.Now(), done: make(chan struct{})}
	var all []Entry
	for i := range 5000 {
		all = append(all, Entry{Name: fmt.Sprintf("Quarterly report of the finance team %04d.xlsx", i), Size: int64(i) << 10, Modified: time.Now(), ETag: fmt.Sprintf(`"{0B9A2C3D-1111-4222-8333-44445555%04d},12"`, i)})
	}
	f.fill(all)
	d := New(nil, NewMemory(1<<20), c, "x")
	d.folders["big"] = f
	d.copy("big", f)
	for b.Loop() {
		if d.copied("big") == nil {
			b.Fatal("nothing")
		}
	}
	has, _ := c.Size()
	b.ReportMetric(float64(has), "bytes")
}

func TestManyLooksAreOneRequest(t *testing.T) {
	s := &shelf{data: content(10, 0), wait: 50 * time.Millisecond}
	d := New(s, NewMemory(1<<20), nil, "x")
	var wait sync.WaitGroup
	for range 50 {
		wait.Go(func() {
			if _, err := d.Lookup(context.Background(), "a"); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if s.lists != 1 {
		t.Errorf("%d requests", s.lists)
	}
}

func TestCopies(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	dir := t.TempDir()
	open := func(limit int64) *Copies {
		t.Helper()
		c, err := OpenCopies(dir, limit)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	s := &shelf{data: content(3*blockSize, 0)}
	d := New(s, NewMemory(1<<20), open(1<<30), "x")
	if _, err := read(t, d, 0, 3*blockSize); err != nil {
		t.Fatal(err)
	}
	// The copies are written after the reader has its data.
	files := func() (all []string) {
		// Without those that are being written, which start with a dot.
		all, _ = filepath.Glob(dir + "/*/[0-9a-f]*")
		return all
	}
	for end := time.Now().Add(5 * time.Second); len(files()) < 4 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	// Three parts and the listing.
	if n := len(files()); n != 4 {
		t.Fatalf("%d copies", n)
	}

	// After a new start nothing is fetched again.
	before := s.reads
	d = New(s, NewMemory(1<<20), open(1<<30), "x")
	if got, err := read(t, d, 0, 3*blockSize); err != nil || !bytes.Equal(got, s.data) {
		t.Fatalf("from the copies: %v", err)
	}
	if s.reads != before {
		t.Errorf("%d requests for what was here", s.reads-before)
	}

	// Another library with the same path has other files.
	others := open(1 << 30)
	other := New(s, NewMemory(1<<20), others, "y")
	if _, err := read(t, other, 0, 10); err != nil || s.reads == before {
		t.Errorf("a copy of another library was used: %v", err)
	}
	// None of its copies turns up later, when those who count them know nothing of it.
	other.Close()
	others.writing.Lock()
	//lint:ignore SA2001 It only waits for those who write.
	others.writing.Unlock()

	// A copy that a power cut left broken is never handed out.
	for _, f := range files() {
		body, _ := os.ReadFile(f)
		body[100] ^= 1
		if err := os.WriteFile(f, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := open(1 << 30)
	d = New(s, NewMemory(1<<20), c, "x")
	if got, err := read(t, d, 0, 3*blockSize); err != nil || !bytes.Equal(got, s.data) {
		t.Errorf("with broken copies: %v", err)
	}

	// What a killed service left half written goes at the next start, and what is new may be in work.
	left, fresh := filepath.Join(filepath.Dir(files()[0]), unfinished+"1"), filepath.Join(filepath.Dir(files()[0]), unfinished+"2")
	for _, f := range []string{left, fresh} {
		if err := os.WriteFile(f, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(left, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	open(1 << 30)
	if _, err := os.Stat(left); err == nil {
		t.Error("the half copy is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a copy in work was deleted")
	}

	// Files of others in the folder stay, whatever happens to the copies.
	mine := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(mine, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Limit(blockSize + 1000)
	// Nobody waits for the deleting, and so this has to.
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		has, limit := c.Size()
		if has <= limit {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d bytes with a limit of %d", has, limit)
		}
	}
	// Some of the parts above may still be on their way to the disk. None may turn up later.
	d.Close()
	c.Clear()
	time.Sleep(100 * time.Millisecond)
	if n := len(files()); n != 0 {
		t.Errorf("%d copies after clearing", n)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Error(err)
	}
}

func TestActivity(t *testing.T) {
	s := &shelf{data: content(10*blockSize+5, 0)}
	d := New(s, NewMemory(1<<20), nil, "x")
	closed := d.Opened("a", int64(len(s.data)), "soffice")
	if _, err := read(t, d, 5*blockSize, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := read(t, d, 10*blockSize, 5); err != nil {
		t.Fatal(err)
	}
	all := d.Readings()
	if len(all) != 1 || !slices.Equal(all[0].Programs, []string{"soffice"}) || all[0].Have != blockSize+5 {
		t.Fatalf("%+v", all)
	}
	for i, here := range all[0].Parts {
		if here != (i == 5 || i == 10) {
			t.Errorf("part %d is %v", i, here)
		}
	}
	closed()
	// Twice does no harm.
	closed()
	if all := d.Readings(); len(all) != 1 || len(all[0].Programs) != 0 {
		t.Errorf("after closing: %+v", all)
	}
	data, err := json.Marshal(all[0].Parts)
	var back Parts
	if err != nil || string(data) != `"00000100001"` || json.Unmarshal(data, &back) != nil || !slices.Equal(back, all[0].Parts) {
		t.Errorf("%s %v", data, err)
	}
}

// forest is a remote with folders in folders. Each answer takes as long as one from far away.
type forest struct {
	mu      sync.Mutex
	folders map[string][]Entry
	lists   int
	reads   int
	busy    int
	most    int
}

// grow makes a forest: folders with 5 folders and files each, down to a depth. The names come in
// no order that a program would use.
func grow(p string, depth int, into map[string][]Entry) {
	var all []Entry
	for i := range 12 {
		all = append(all, Entry{Name: fmt.Sprintf("%x-%d.txt", (i*7+3)%12, i), Size: int64(1000 + i), ETag: fmt.Sprintf("%s %d", p, i)})
	}
	for i := range 5 {
		if depth > 0 {
			e := Entry{Name: fmt.Sprintf("%x folder", (i*3+2)%5), Folder: true}
			all = append(all, e)
			grow(path.Join(p, e.Name), depth-1, into)
		}
	}
	into[p] = all
}

func (f *forest) answer(n *int) {
	f.mu.Lock()
	*n++
	f.busy++
	f.most = max(f.most, f.busy)
	f.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	f.mu.Lock()
	f.busy--
	f.mu.Unlock()
}

func (f *forest) List(_ context.Context, folder string) ([]Entry, error) {
	f.answer(&f.lists)
	return f.folders[folder], nil
}

func (f *forest) Read(_ context.Context, p string, _, n int64) ([]byte, Version, error) {
	f.answer(&f.reads)
	for _, e := range f.folders[parent(p)] {
		if e.Name == path.Base(p) {
			return make([]byte, n), Version{ETag: e.ETag, Size: e.Size}, nil
		}
	}
	return nil, Version{}, ErrNotFound
}

// TestWalks goes through a tree in the ways that programs do. The time is that of the test's own
// clock, so it says exactly how many requests ran side by side.
func TestWalks(t *testing.T) {
	folders := map[string][]Entry{}
	grow("", 3, folders)
	for _, c := range []struct {
		name  string
		files bool
		order func(d *Drive, p string, all []Entry) func(a, b Entry) int
	}{
		{"find", false, nil},
		{"ls -R", false, func(*Drive, string, []Entry) func(a, b Entry) int {
			return func(a, b Entry) int { return strings.Compare(a.Name, b.Name) }
		}},
		{"grep -r", true, nil},
		{"cp -r", true, func(d *Drive, p string, _ []Entry) func(a, b Entry) int {
			return func(a, b Entry) int {
				return cmp.Compare(d.Number(path.Join(p, a.Name), a), d.Number(path.Join(p, b.Name), b))
			}
		}},
	} {
		synctest.Test(t, func(t *testing.T) {
			f := &forest{folders: folders}
			d := New(f, NewMemory(32<<20), nil, "x")
			visited, read := 0, 0
			var walk func(p string)
			walk = func(p string) {
				all, err := d.List(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				visited++
				all = slices.Clone(all)
				if c.order != nil {
					slices.SortFunc(all, c.order(d, p, all))
				}
				for _, e := range all {
					q := path.Join(p, e.Name)
					if e.Folder {
						walk(q)
					} else if c.files {
						file, err := d.Open(t.Context(), q)
						if err != nil {
							t.Fatal(err)
						}
						if n, err := file.ReadAt(t.Context(), make([]byte, e.Size), 0); err != nil || int64(n) != e.Size {
							t.Fatalf("%s: %d %v", q, n, err)
						}
						read++
					}
				}
			}
			began := time.Now()
			walk("")
			took, alone := time.Since(began), time.Duration(visited+read)*300*time.Millisecond
			// Until the last ones are here that nobody asked for.
			time.Sleep(time.Minute)
			synctest.Wait()
			t.Logf("%s: %d folders and %d files in %s, one by one %s; %d and %d requests, %d at once", c.name, visited, read, took, alone, f.lists, f.reads, f.most)
			if took > alone/3 {
				t.Errorf("%s took %s, and one by one would take %s", c.name, took, alone)
			}
			// Hardly anything that was not wanted, and never many at once.
			if f.lists > visited+waiting || f.reads > read+waiting || !c.files && f.reads > 0 || f.most > 2*(wide+1) {
				t.Errorf("%s: %d listings and %d reads, %d at once", c.name, f.lists, f.reads, f.most)
			}
		})
	}
}

// TestNoWalk looks at a few things without any order. Nothing is fetched that was not asked for.
func TestNoWalk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folders := map[string][]Entry{}
		grow("", 0, folders)
		f := &forest{folders: folders}
		d := New(f, NewMemory(32<<20), nil, "x")
		for _, i := range []int{5, 2, 9, 0, 7, 1} {
			file, err := d.Open(t.Context(), folders[""][i].Name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.ReadAt(t.Context(), make([]byte, 100), 0); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if f.reads > 6+wide {
			t.Errorf("%d requests for 6 files", f.reads)
		}
	})
}

// TestManyReadersFetchNothingTwice has more parts under way than there is room for.
func TestManyReadersFetchNothingTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const readers, parts = 12, 10
		f := &forest{folders: map[string][]Entry{"": nil}}
		for i := range readers {
			f.folders[""] = append(f.folders[""], Entry{Name: fmt.Sprintf("%d.bin", i), Size: parts * blockSize, ETag: fmt.Sprint(i)})
		}
		d := New(f, NewMemory(32<<20), nil, "x")
		var wait sync.WaitGroup
		for _, e := range f.folders[""] {
			wait.Go(func() {
				file, err := d.Open(t.Context(), e.Name)
				if err != nil {
					t.Error(err)
					return
				}
				buf := make([]byte, 128<<10)
				for off := int64(0); off < e.Size; off += int64(len(buf)) {
					if _, err := file.ReadAt(t.Context(), buf, off); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		wait.Wait()
		if f.reads != readers*parts {
			t.Errorf("%d requests for %d parts", f.reads, readers*parts)
		}
	})
}

// TestListingsHaveALimit looks into folders with many files. What is remembered of them stays below a limit,
// and the last one is always there.
func TestListingsHaveALimit(t *testing.T) {
	folders := map[string][]Entry{}
	for i := range 30 {
		for j := range 10_000 {
			folders[fmt.Sprint(i)] = append(folders[fmt.Sprint(i)], Entry{Name: fmt.Sprintf("%d.txt", j), ETag: "1"})
		}
	}
	d := New(&forest{folders: folders}, NewMemory(1<<20), nil, "x")
	for i := range 30 {
		if _, err := d.List(t.Context(), fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		n, last := 0, d.folders[fmt.Sprint(i)]
		for _, f := range d.folders {
			n += len(f.entries)
		}
		d.mu.Unlock()
		if n > manyEntries+10_000 || last == nil {
			t.Fatalf("%d entries after folder %d, which is there: %t", n, i, last != nil)
		}
	}
}

// TestReplaceWhileItIsRead has several readers at a copy that changes all the time. On Windows nothing takes the place of
// a file that somebody reads.
func TestReplaceWhileItIsRead(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	var (
		readers sync.WaitGroup
		done    = make(chan struct{})
	)
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					c.Get("listing")
				}
			}
		})
	}
	always := func() bool { return true }
	lost := 0
	for i := range 200 {
		want := fmt.Sprint(i)
		c.Replace("listing", want, content(1000+i, 0), always)
		_, got, _ := c.Get("listing")
		if got != want {
			lost++
		}
	}
	close(done)
	readers.Wait()
	if lost > 0 {
		t.Errorf("%d of 200 are not on the disk", lost)
	}
}

// shelves is a server with many folders.
type shelves struct {
	n    int
	wait time.Duration
	fail error
	asks atomic.Int32
}

func (s *shelves) List(_ context.Context, p string) (all []Entry, _ error) {
	s.asks.Add(1)
	time.Sleep(s.wait)
	if s.fail != nil {
		return nil, s.fail
	}
	if p != "" {
		return []Entry{{Name: "a.txt", Size: 1, ETag: "1"}}, nil
	}
	for i := range s.n {
		all = append(all, Entry{Name: fmt.Sprintf("d%02d", i), Folder: true})
	}
	return all, nil
}

func (s *shelves) Read(context.Context, string, int64, int64) ([]byte, Version, error) {
	return nil, Version{}, ErrOffline
}

// TestWalkAfterAStart goes through all folders again after a start. What is on the disk has to do, also for a folder that
// the walk was about to ask for.
func TestWalkAfterAStart(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	walk := func(d *Drive) (failed int) {
		if _, err := d.List(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		for i := range 20 {
			if _, err := d.List(t.Context(), fmt.Sprintf("d%02d", i)); err != nil {
				failed++
			}
		}
		return failed
	}
	first := New(&shelves{n: 20, wait: 5 * time.Millisecond}, NewMemory(1<<20), c, "x")
	walk(first)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		kept := 0
		for i := range 20 {
			if c.Has(first.listing(fmt.Sprintf("d%02d", i))) {
				kept++
			}
		}
		if kept == 20 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d of 20 are on the disk", kept)
		}
	}
	for _, away := range []error{ErrOffline, nil} {
		s := &shelves{n: 20, wait: 200 * time.Millisecond, fail: away}
		began := time.Now()
		if failed := walk(New(s, NewMemory(1<<20), c, "x")); failed > 0 || s.asks.Load() > 0 || time.Since(began) > 3*time.Second {
			t.Errorf("%v: %d of 20 fail, with %d requests in %s", away, failed, s.asks.Load(), time.Since(began))
		}
	}
}

// TestNotKept has no room for a listing on its way to the disk. The next look has to try again.
func TestNotKept(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	d := New(&shelves{n: 3}, NewMemory(1<<20), c, "x")
	look := func() {
		if _, err := d.List(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for range atOnce {
		c.turns <- struct{}{}
	}
	look()
	time.Sleep(patience)
	for range atOnce {
		<-c.turns
	}
	if c.Has(d.listing("")) {
		t.Fatal("it is on the disk, with no turn to write it")
	}
	d.age("", time.Minute)
	look()
	if !c.Has(d.listing("")) {
		t.Error("it is not on the disk after the second look")
	}
	// The same after the copies were deleted.
	c.Clear()
	d.age("", time.Minute)
	look()
	if !c.Has(d.listing("")) {
		t.Error("it is not on the disk after clearing")
	}
}

// TestSameNameAgain writes a copy at the moment at which the one before it is being deleted.
func TestSameNameAgain(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	always := func() bool { return true }
	for i := range 100 {
		name := fmt.Sprint(i)
		c.Replace(name, "old", content(1000, 0), always)
		// Somebody reads it, and Windows does not delete it then.
		f, err := os.Open(c.file(ident(name)))
		if err != nil {
			t.Fatal(err)
		}
		c.Drop(name)
		go func() { time.Sleep(5 * time.Millisecond); f.Close() }()
		if !c.Replace(name, "new", content(1000, 1), always) {
			t.Fatal("it was not written")
		}
	}
	time.Sleep(100 * time.Millisecond)
	for i := range 100 {
		if _, version, _ := c.Get(fmt.Sprint(i)); version != "new" {
			t.Errorf("copy %d is %q", i, version)
		}
	}
}

// TestOneSlowRead has the disk hang with one copy. The others do not wait for it, also while a listing is written.
func TestOneSlowRead(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" || runtime.GOOS == "windows" {
		t.Skip("needs a pipe with a name, and a computer that is thrown away")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	always := func() bool { return true }
	c.Put("slow", "", []byte("x"), always)
	c.Put("other", "", []byte("x"), always)
	at := c.file(ident("slow"))
	os.Remove(at)
	if out, err := exec.Command("mkfifo", at).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	over := make(chan struct{})
	go func() { c.Get("slow"); close(over) }()
	time.Sleep(50 * time.Millisecond)
	go c.Replace("listing", "", []byte("x"), always)
	time.Sleep(50 * time.Millisecond)
	got := make(chan bool, 1)
	go func() { _, _, found := c.Get("other"); got <- found }()
	select {
	case found := <-got:
		if !found {
			t.Error("the other copy is gone")
		}
	case <-time.After(5 * time.Second):
		t.Error("the other copy waits for the slow one")
	}
	f, err := os.OpenFile(at, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	<-over
}

// TestHangingDisk has the disk hang with a listing that the walk is about to want. Nobody else waits for it.
func TestHangingDisk(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" || runtime.GOOS == "windows" {
		t.Skip("needs a pipe with a name, and a computer that is thrown away")
	}
	c, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	first := New(&shelves{n: 20}, NewMemory(1<<20), c, "x")
	for i := range 21 {
		if _, err := first.List(t.Context(), []string{"", fmt.Sprintf("d%02d", i-1)}[min(i, 1)]); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		first.Close()
		c.writing.Lock()
		//lint:ignore SA2001 It only waits for those who write.
		c.writing.Unlock()
	}()
	at := c.file(ident(first.listing("d06")))
	for end := time.Now().Add(5 * time.Second); !c.Has(first.listing("d06")); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it is not on the disk")
		}
	}
	if out, err := exec.Command("sh", "-c", `rm "$0" && mkfifo "$0"`, at).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	d := New(&shelves{n: 20}, NewMemory(1<<20), c, "x")
	over := make(chan string, 1)
	go func() {
		for i := range 6 {
			if _, err := d.List(t.Context(), []string{"", fmt.Sprintf("d%02d", i-1)}[min(i, 1)]); err != nil {
				over <- err.Error()
				return
			}
		}
		// The service calls these two with its own lock held.
		d.Rest()
		d.Close()
		over <- ""
	}()
	select {
	case failed := <-over:
		if failed != "" {
			t.Error(failed)
		}
	case <-time.After(5 * time.Second):
		t.Error("all wait for the disk")
	}
}
