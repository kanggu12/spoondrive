package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// heap is how many MB are in use, and disk how many this program has read and written so far.
func heap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc >> 20
}

func diskUse() (read, written int64) {
	data, _ := os.ReadFile("/proc/self/io")
	for line := range strings.Lines(string(data)) {
		fmt.Sscanf(line, "rchar: %d", &read)
		fmt.Sscanf(line, "wchar: %d", &written)
	}
	return read >> 10, written >> 10
}

// TestStockLoad says what a large folder costs: requests, memory, and the disk. Without news it asks for next to nothing.
func TestStockLoad(t *testing.T) {
	folders, each := roundsOr(400), 5
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		for i := range folders {
			for j := range each {
				k.put(fmt.Sprintf("Work/%03d/%02d.txt", i, j), 100)
			}
		}
		k.put("elsewhere.txt", 1000)
		time.Sleep(time.Minute)
		before := heap()
		began := time.Now()
		k.open(Stocked{Path: "Work"})
		k.until(Here, 5*time.Hour)
		reads, _ := k.took()
		t.Logf("%d files in %d folders: %v until here, %d reads, requests for listings, marks, censuses, tags: %v. Memory %d MB, before %d MB", folders*each, folders, time.Since(began).Round(time.Second), reads, k.counts(), heap(), before)
		time.Sleep(time.Hour)
		k.counts()
		r, w := diskUse()
		time.Sleep(10 * time.Hour)
		rr, ww := diskUse()
		idle := k.counts()
		t.Logf("an hour without news: requests %v in 10 hours, %d KB read and %d KB written in each", idle, (rr-r)/10, (ww-w)/10)
		if idle[0] > 200 {
			t.Errorf("%d listings in 10 hours in which nothing changes", idle[0])
		}
		for i := range 60 {
			k.put(fmt.Sprintf("Work/%03d/00.txt", i), 100)
			time.Sleep(10 * time.Minute)
		}
		reads, _ = k.took()
		r, w = diskUse()
		t.Logf("one change of somebody else each 10 minutes: requests %v and %d reads in 10 hours, %d KB read and %d KB written in each", k.counts(), reads, (r-rr)/10, (w-ww)/10)
	})
}

// TestStockManyFoldersWithoutNames has a library that is too large for the list of all its names, and somebody works in another part of it all day.
func TestStockManyFoldersWithoutNames(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		for i := range 300 {
			k.put(fmt.Sprintf("Work/%04d/a.txt", i), 100)
		}
		k.noCensus = errors.New("too many")
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, 5*time.Hour)
		time.Sleep(time.Hour)
		k.counts()
		for i := range 60 {
			k.put(fmt.Sprintf("Others/%d.txt", i), 100)
			time.Sleep(10 * time.Minute)
		}
		c := k.counts()
		t.Logf("in 10 hours %v", c)
		if an := c[0] / 10; an > 4*400 {
			t.Errorf("%d listings in each hour for 300 folders in which nothing changes", an)
		}
	})
}

// TestStockPeopleFirst has somebody open files while a large one comes, and says how long that takes.
func TestStockPeopleFirst(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		k.put("Work/film.mp4", 200<<20)
		for i := range 20 {
			k.put(fmt.Sprintf("other/%d.txt", i), 1000)
		}
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Coming, time.Minute)
		var most time.Duration
		for i := range 20 {
			began := time.Now()
			if err := k.whole(fmt.Sprintf("other/%d.txt", i)); err != nil {
				t.Error(err)
			}
			most = max(most, time.Since(began))
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("at most %v for one of 20 files. %+v", most, k.d.Stocks())
		if most > 2*time.Second {
			t.Errorf("somebody waits %v", most)
		}
	})
}

// slowly is a server that does not answer at all after a while, until somebody gives up.
type slowly struct {
	*cellar
	from time.Time
}

func (s slowly) hang(ctx context.Context) error {
	if time.Now().Before(s.from) {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s slowly) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	if err := s.hang(ctx); err != nil {
		return nil, Version{}, err
	}
	return s.cellar.Read(ctx, p, off, n)
}

func (s slowly) Mark(ctx context.Context) (Mark, error) {
	if err := s.hang(ctx); err != nil {
		return Mark{}, err
	}
	return s.cellar.Mark(ctx)
}

// TestStockEndsAtAnyMoment ends it at each moment of its work, while the server answers and while it does not.
func TestStockEndsAtAnyMoment(t *testing.T) {
	for i := range 60 {
		for _, hangs := range []bool{false, true} {
			at := time.Duration(i) * 130 * time.Millisecond
			keepingIn(t, func(k *keeping) {
				defer time.Sleep(5 * time.Minute)
				k.put("Work/film.mp4", 21<<20)
				for j := range 14 {
					k.put(fmt.Sprintf("Work/%d/a.txt", j), 1000)
				}
				time.Sleep(time.Minute)
				from := time.Now().Add(1000 * time.Hour)
				if hangs {
					from = time.Now().Add(at / 2)
				}
				copies, err := OpenCopies(k.TempDir(), 1<<30)
				if err != nil {
					t.Fatal(err)
				}
				k.d = New(slowly{k.cellar, from}, NewMemory(8<<20), copies, "x")
				k.keep(Stocked{Path: "Work"})
				time.Sleep(at)
				began := time.Now()
				for range 2 {
					if _, err := k.d.KeepsNoMore(k.dir); err != nil {
						t.Error(err)
					}
				}
				if took := time.Since(began); took > time.Second {
					t.Errorf("after %v (hangs %v) it takes %v to end", at, hangs, took)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if left, err := os.ReadDir(k.dir); err == nil && len(left) > 0 {
					t.Errorf("after %v (hangs %v) %d are left", at, hangs, len(left))
				}
				if k.d.Keeping() || len(k.d.Stocks()) != 0 {
					t.Errorf("it still says %v", k.d.Stocks())
				}
				// It begins again, and the drive ends with it.
				k.keep(Stocked{Path: "Work"})
				time.Sleep(at / 3)
				k.d.Close()
				k.d.Close()
				if err := k.d.Keeps(k.dir, []Stocked{{Path: "Work"}}, nil, nil); err != nil || k.d.Keeping() {
					t.Errorf("after the end it keeps something: %v", err)
				}
			})
		}
	}
}
