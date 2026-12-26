package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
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
	d := New(s, 1<<20, nil, "x")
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
	d := New(s, 1<<20, nil, "x")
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
		d := New(s, 64<<20, nil, "x")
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
		if n := len(d.blocks.byKey); n != 2 {
			t.Errorf("%d blocks before the time is over", n)
		}
		time.Sleep(2 * time.Second)
		d.Rest()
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
	d := New(s, 1<<20, nil, "x")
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

func TestManyLooksAreOneRequest(t *testing.T) {
	s := &shelf{data: content(10, 0), wait: 50 * time.Millisecond}
	d := New(s, 1<<20, nil, "x")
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
	d := New(s, 1<<20, open(1<<30), "x")
	if _, err := read(t, d, 0, 3*blockSize); err != nil {
		t.Fatal(err)
	}
	// The copies are written after the reader has its data.
	files := func() (all []string) {
		// Without those that are being written, which start with a dot.
		all, _ = filepath.Glob(dir + "/*/[0-9a-f]*")
		return all
	}
	for end := time.Now().Add(5 * time.Second); len(files()) < 3 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := len(files()); n != 3 {
		t.Fatalf("%d copies", n)
	}

	// After a new start nothing is fetched again.
	before := s.reads
	d = New(s, 1<<20, open(1<<30), "x")
	if got, err := read(t, d, 0, 3*blockSize); err != nil || !bytes.Equal(got, s.data) {
		t.Fatalf("from the copies: %v", err)
	}
	if s.reads != before {
		t.Errorf("%d requests for what was here", s.reads-before)
	}

	// Another library with the same path has other files.
	if _, err := read(t, New(s, 1<<20, open(1<<30), "y"), 0, 10); err != nil || s.reads == before {
		t.Errorf("a copy of another library was used: %v", err)
	}

	// A copy that a power cut left broken is never handed out.
	for _, f := range files() {
		body, _ := os.ReadFile(f)
		body[100] ^= 1
		if err := os.WriteFile(f, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := open(1 << 30)
	d = New(s, 1<<20, c, "x")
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
	other := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Limit(blockSize + 1000)
	if has, limit := c.Size(); has > limit {
		t.Errorf("%d bytes with a limit of %d", has, limit)
	}
	// Some of the parts above may still be on their way to the disk. None may turn up later.
	d.Close()
	c.Clear()
	time.Sleep(100 * time.Millisecond)
	if n := len(files()); n != 0 {
		t.Errorf("%d copies after clearing", n)
	}
	if _, err := os.Stat(other); err != nil {
		t.Error(err)
	}
}

func TestActivity(t *testing.T) {
	s := &shelf{data: content(10*blockSize+5, 0)}
	d := New(s, 1<<20, nil, "x")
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
