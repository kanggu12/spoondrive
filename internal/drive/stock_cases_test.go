package drive

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestKeepsWhatMovedIntoAnother has two folders, and somebody else moves one of them into the other. The settings have only the other one then, and with it
// all that was here of the first.
func TestKeepsWhatMovedIntoAnother(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		for i := range 20 {
			k.put(fmt.Sprintf("Inner/%02d.txt", i), 1000)
		}
		k.put("Outer/b.txt", 1000)
		time.Sleep(time.Minute)
		inner, outer := fmt.Sprint(k.items["Inner"].ID), fmt.Sprint(k.items["Outer"].ID)
		k.open(Stocked{Path: "Inner", ID: inner}, Stocked{Path: "Outer", ID: outer})
		time.Sleep(time.Minute)
		k.took()
		k.rename("Inner", "Outer/Inner")
		// Until the drive has told it.
		for range 30 {
			k.mu.Lock()
			told := len(k.moves) > 0
			k.mu.Unlock()
			if time.Sleep(time.Minute); told {
				break
			}
		}
		k.mu.Lock()
		moves := strings.Join(k.moves, ", ")
		k.mu.Unlock()
		if !strings.Contains(moves, inner+" Outer/Inner") {
			t.Errorf("it has told %q", moves)
		}
		// That is what KeepMoved makes of it.
		k.keep(Stocked{Path: "Outer", ID: outer})
		time.Sleep(20 * time.Minute)
		if is := k.until(Here, 0); is.Files != 21 {
			t.Errorf("%+v", is)
		}
		if reads, _ := k.took(); reads > 0 {
			t.Errorf("%d files came again that were here", reads)
		}
	})
}

// TestKeepsEmptiedWithoutAConnection has a program tidy up the cache while there is no connection.
func TestKeepsEmptiedWithoutAConnection(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		k.put("Work/a.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		k.broken(ErrOffline)
		if err := os.RemoveAll(k.dir); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if is, err := k.d.Stocks()[0], k.whole("Work/a.txt"); is.Stage == Here && err != nil {
			t.Errorf("it says %+v, and opening gives: %v", is, err)
		}
	})
}

// TestKeepsNothingAfterItWasGivenUp gives a folder up while it comes, and the connection ends right after that.
func TestKeepsNothingAfterItWasGivenUp(t *testing.T) {
	for wait := time.Duration(0); wait < 12*time.Second; wait += 500 * time.Millisecond {
		keepingIn(t, func(k *keeping) {
			defer time.Sleep(5 * time.Minute)
			k.put("Work/a.txt", 1000)
			for i := range 6 {
				k.put(fmt.Sprintf("More/%d/film.mp4", i), 3<<20)
			}
			time.Sleep(time.Minute)
			k.open(Stocked{Path: "Work"})
			k.until(Here, time.Minute)
			time.Sleep(time.Minute)
			s := k.d.blocks.stock.Load()
			before := s.kept()
			k.keep(Stocked{Path: "Work"}, Stocked{Path: "More"})
			time.Sleep(wait)
			k.keep(Stocked{Path: "Work"})
			time.Sleep(700 * time.Millisecond)
			k.broken(ErrOffline)
			time.Sleep(24 * time.Hour)
			for _, id := range s.kept() {
				if slices.Contains(before, id) {
					continue
				}
				data, _ := os.ReadFile(s.copies.file(id))
				t.Errorf("given up after %v: a day later this is on the disk: %d bytes, %.90q", wait, len(data), data)
			}
		})
	}
}

// TestKeepsWithAClosedFolderInIt starts without a connection. There is a folder in the kept one that this account may not see, as there was all the time.
func TestKeepsWithAClosedFolderInIt(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		k.put("Work/a.txt", 1000)
		k.put("Work/Boss/b.txt", 1000)
		time.Sleep(time.Minute)
		f := &fickle{cellar: k.cellar, lists: func(p string) error {
			if p == "Work/Boss" {
				return ErrDenied
			}
			return nil
		}}
		k.on(f, Stocked{Path: "Work"})
		if is := k.until(Here, time.Minute); is.Files != 1 {
			t.Errorf("with a connection: %+v", is)
		}
		k.broken(ErrOffline)
		k.on(f, Stocked{Path: "Work"})
		time.Sleep(time.Minute)
		if is := k.d.Stocks()[0]; is.Stage != Here || is.FilesHere != 1 {
			t.Errorf("after a start without one: %+v", is)
		}
	})
}

// TestKeepsWhenASiteIsClosedForAMoment has the server refuse the folders in a kept one for ten minutes, as when somebody closes a site in the middle of a
// round. The folder itself gets an hour for that.
func TestKeepsWhenASiteIsClosedForAMoment(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		defer time.Sleep(5 * time.Minute)
		for i := range 5 {
			k.put(fmt.Sprintf("Work/%d/a.txt", i), 1000)
		}
		time.Sleep(time.Minute)
		f := &fickle{cellar: k.cellar}
		k.on(f, Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		time.Sleep(time.Minute)
		k.took()
		// Something new has the next round go through all of them.
		k.put("Work/new.txt", 1000)
		f.with(func() {
			f.lists = func(p string) error {
				if below("Work", p) && p != "Work" {
					return ErrDenied
				}
				return nil
			}
		})
		time.Sleep(rounds)
		during, left := k.d.Stocks()[0], 0
		for i := range 5 {
			all, err := k.cellar.List(k.Context(), fmt.Sprintf("Work/%d", i))
			if err != nil || len(all) != 1 {
				t.Errorf("%v, %v", all, err)
			} else if k.d.blocks.stock.Load().lacks(fmt.Sprintf("Work/%d/a.txt", i), all[0], nil) == 0 {
				left++
			}
		}
		if left < 5 {
			t.Errorf("after ten minutes %d of 5 files are left on the disk: %+v", left, during)
		}
		f.with(func() { f.lists = nil })
		time.Sleep(3 * rounds)
		if is := k.until(Here, 0); is.Files != 6 {
			t.Errorf("after that: %+v", is)
		}
	})
}
