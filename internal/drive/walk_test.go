package drive

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// many is a folder with a number of files that changes.
type many struct{ n atomic.Int64 }

func (m *many) List(context.Context, string) ([]Entry, error) {
	var all []Entry
	for i := range m.n.Load() {
		all = append(all, Entry{Name: fmt.Sprintf("%06d.jpg", i), Size: blockSize, ETag: "1"})
	}
	return all, nil
}

func (m *many) Read(_ context.Context, _ string, _, n int64) ([]byte, Version, error) {
	return make([]byte, n), Version{ETag: "1", Size: blockSize}, nil
}

// TestFilesGoWhileSomebodyWalks deletes half of a folder while a program is at its end.
func TestFilesGoWhileSomebodyWalks(t *testing.T) {
	m := &many{}
	m.n.Store(200)
	d := New(m, NewMemory(1<<20), nil, "x")
	if _, err := d.List(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	long := d.known("")
	m.n.Store(100)
	d.age("", time.Hour)
	if _, err := d.List(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	short := d.known("")
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			d.mu.Lock()
			d.folders[""] = []*folder{long, short}[i%2]
			d.mu.Unlock()
		}
	}()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		for i := 195; i < 200; i++ {
			d.step(fmt.Sprintf("%06d.jpg", i), false)
		}
	}
	close(stop)
	<-stopped
}

// TestALargeFileAfterAWalk reads one after a program that went through small ones and stopped.
func TestALargeFileAfterAWalk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &many{}
		m.n.Store(100)
		d := New(m, NewMemory(32<<20), nil, "x")
		for i := range 20 {
			f, err := d.Open(t.Context(), fmt.Sprintf("%06d.jpg", i))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.ReadAt(t.Context(), make([]byte, 100), 0); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		synctest.Wait()
		d.blocks.mu.Lock()
		defer d.blocks.mu.Unlock()
		if n := d.blocks.early(); n == 0 || d.blocks.room-n < ahead+1 {
			t.Errorf("%d of %d places are taken by what nobody read yet", n, d.blocks.room)
		}
	})
}

// TestTheWalkLetsGo looks that what was fetched ahead leaves the memory when nobody comes for it.
func TestTheWalkLetsGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &many{}
		m.n.Store(100)
		d := New(m, NewMemory(32<<20), nil, "x")
		for i := range 20 {
			f, err := d.Open(t.Context(), fmt.Sprintf("%06d.jpg", i))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.ReadAt(t.Context(), make([]byte, 100), 0); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		synctest.Wait()
		if len(d.walk.blocks) == 0 {
			t.Fatal("nothing was fetched ahead, so this shows nothing")
		}
		time.Sleep(time.Hour)
		d.Rest()
		d.blocks.Rest()
		if n := len(d.walk.blocks); n != 0 {
			t.Errorf("%d blocks are still held", n)
		}
	})
}

// TestAWalkThatGoesElsewhere goes through folders one at a time, as a loop in a shell does. At the end of each
// the next files are fetched of a folder that the program never comes to, and they must not be in the way.
func TestAWalkThatGoesElsewhere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &forest{folders: map[string][]Entry{"": {{Name: "a", Folder: true}, {Name: "b", Folder: true}}}}
		for i := range 100 {
			f.folders["b"] = append(f.folders["b"], Entry{Name: fmt.Sprintf("%d.txt", i), Size: 1000, ETag: "1"})
		}
		for i := range 10 {
			in := fmt.Sprintf("a/%d", i)
			f.folders["a"] = append(f.folders["a"], Entry{Name: fmt.Sprint(i), Folder: true})
			for j := range 100 {
				f.folders[in] = append(f.folders[in], Entry{Name: fmt.Sprintf("%d.txt", j), Size: 1000, ETag: "1"})
			}
		}
		d := New(f, NewMemory(64<<20), nil, "x")
		all := func(folder string) time.Duration {
			began := time.Now()
			// The system looks at each folder on the way, and so they are all known.
			for _, p := range []string{"a", folder} {
				if _, err := d.Lookup(t.Context(), p); err != nil {
					t.Fatal(err)
				}
			}
			entries, err := d.List(t.Context(), folder)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				file, err := d.Open(t.Context(), folder+"/"+e.Name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.ReadAt(t.Context(), make([]byte, e.Size), 0); err != nil {
					t.Fatal(err)
				}
			}
			return time.Since(began)
		}
		all("b")
		for _, i := range []int{0, 1, 2, 3, 7, 5, 6} {
			if took, alone := all(fmt.Sprintf("a/%d", i)), 100*300*time.Millisecond; took > alone/3 {
				t.Errorf("folder %d took %s, and one by one its files would take %s", i, took, alone)
			} else {
				t.Logf("folder %d took %s", i, took)
			}
		}
		// Until those are here that nobody asked for.
		time.Sleep(time.Second)
	})
}
