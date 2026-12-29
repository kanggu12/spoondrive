package drive

import (
	"bytes"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// TestALongFile reads one from its start to its end. It takes a few requests for much, and each part is what is
// in the file, also at the end, which is no whole block.
func TestALongFile(t *testing.T) {
	const blocks = 50
	synctest.Test(t, func(t *testing.T) {
		s := &shelf{data: content((blocks-1)*blockSize+12345, 0)}
		d := New(s, NewMemory(64<<20), nil, "x")
		f, err := d.Open(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		all := func(from int64) {
			t.Helper()
			buf := make([]byte, 128<<10)
			for off := from; off < int64(len(s.data)); {
				n, err := f.ReadAt(t.Context(), buf, off)
				if n == 0 || !bytes.Equal(buf[:n], s.data[off:off+int64(n)]) {
					t.Fatalf("at %d: %d bytes, %v", off, n, err)
				}
				off += int64(n)
			}
			synctest.Wait()
		}
		all(0)
		if s.reads > long+ahead+(blocks-long)/together+1 {
			t.Errorf("%d requests for %d blocks", s.reads, blocks)
		}
		if n := len(d.blocks.byKey); n > 2*d.blocks.room {
			t.Errorf("%d blocks are in memory", n)
		}
		// Whoever looks at places here and there gets those only.
		time.Sleep(2 * idle)
		d.blocks.rest()
		s.reads = 0
		for i := range int64(10) {
			if _, err := f.ReadAt(t.Context(), make([]byte, 10), (i*7%blocks)*blockSize); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if s.reads != 10 {
			t.Errorf("%d requests for 10 places", s.reads)
		}
	})
}

// TestJumpsInALongFile looks at a film here and there. What was to come after a place before takes no room from
// what comes after this one, nor does a file that is closed.
func TestJumpsInALongFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &shelf{data: content(200*blockSize, 0)}
		d := New(s, NewMemory(64<<20), nil, "x")
		early := func() int {
			synctest.Wait()
			d.blocks.mu.Lock()
			defer d.blocks.mu.Unlock()
			return d.blocks.early()
		}
		f, err := d.Open(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		for jump := range int64(6) {
			s.reads = 0
			for i := range int64(20) {
				if _, err := f.ReadAt(t.Context(), make([]byte, 10), (jump*30+i)*blockSize); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
			}
			if s.reads > 17 {
				t.Errorf("%d requests for 20 blocks after jump %d", s.reads, jump)
			}
			if n := early(); n < together || n > 3*together+ahead {
				t.Errorf("%d blocks are here early after jump %d", n, jump)
			}
		}
		f.Done()
		if n := early(); n != 0 {
			t.Errorf("%d blocks are here early after the end", n)
		}
	})
}

// TestLongFilesTogether has more programs go through files than there is memory for. All of them get to the end.
func TestLongFilesTogether(t *testing.T) {
	copies, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	s := &shelf{data: content(20*blockSize+5, 0)}
	d := New(s, NewMemory(16<<20), copies, "x")
	defer func() {
		d.Close()
		copies.writing.Lock()
		//lint:ignore SA2001 It only waits for those who write.
		copies.writing.Unlock()
	}()
	var all sync.WaitGroup
	for i := range 6 {
		all.Go(func() {
			f := d.OpenAt("a", Entry{Name: "a", Size: int64(len(s.data)), ETag: s.etag()}, new(Seen))
			buf := make([]byte, 1<<20+int64(i)*1000)
			for off := int64(0); off < int64(len(s.data)); {
				n, err := f.ReadAt(t.Context(), buf, off)
				if n == 0 || !bytes.Equal(buf[:n], s.data[off:off+int64(n)]) {
					t.Errorf("at %d: %d bytes, %v", off, n, err)
					return
				}
				off += int64(n)
			}
		})
	}
	all.Wait()
}
