package drive

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLittleRoom has parts that are more than a tenth of all there is. What comes is there at least until the
// next one does.
func TestLittleRoom(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	c, err := OpenCopies(t.TempDir(), 5*taken(1000+tail))
	if err != nil {
		t.Fatal(err)
	}
	yes := func() bool { return true }
	for i := range 4 {
		c.Put(fmt.Sprint("daily", i), "", make([]byte, 1000), yes)
		c.Get(fmt.Sprint("daily", i))
	}
	for i := range 20 {
		c.Put(fmt.Sprint("new", i), "", make([]byte, 1000), yes)
		if !c.Has(fmt.Sprint("new", i)) {
			t.Fatalf("number %d is not there", i)
		}
	}
}

// TestAWalkLeavesWhatPeopleUse has a program go through far more than there is room for. What was read more than
// once before is still there after it, also when the service starts again in the middle.
func TestAWalkLeavesWhatPeopleUse(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	dir := t.TempDir()
	const one = 1000
	open := func() *Copies {
		c, err := OpenCopies(dir, 100*taken(one+tail))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := open()
	data := make([]byte, one)
	yes := func() bool { return true }
	here := func(kind string, n int) (all int) {
		for i := range n {
			if c.Has(fmt.Sprint(kind, i)) {
				all++
			}
		}
		return all
	}
	for i := range 30 {
		c.Put(fmt.Sprint("daily", i), "", data, yes)
	}
	for i := range 30 {
		if _, _, found := c.Get(fmt.Sprint("daily", i)); !found {
			t.Fatal("it is not there")
		}
	}
	walk := func(kind string) {
		for i := range 300 {
			c.Put(fmt.Sprint(kind, i), "", data, yes)
			if has, limit := c.Size(); has > limit {
				t.Fatalf("%d bytes of %d", has, limit)
			}
		}
	}
	walk("first")
	if n := here("daily", 30); n != 30 {
		t.Errorf("%d of 30 are left after a walk", n)
	}
	// The rest of the room is not empty meanwhile.
	if n := here("first", 300); n != 70 {
		t.Errorf("%d of the walk are here", n)
	}
	c = open()
	walk("second")
	if n := here("daily", 30); n != 30 {
		t.Errorf("%d of 30 are left after a start and another walk", n)
	}
	// What comes back soon after it left was missed, and stays the next time.
	c.Put("second200", "", data, yes)
	walk("third")
	if !c.Has("second200") {
		t.Error("what was wanted twice did not stay")
	}
	// What nobody uses any more makes room in the end, whatever it was before.
	for round := range 6 {
		for i := range 100 {
			name := fmt.Sprint("new", round, " ", i)
			c.Put(name, "", data, yes)
			c.Get(name)
		}
	}
	if n := here("daily", 30); n != 0 {
		t.Errorf("%d are still there", n)
	}
	size := int64(0)
	files, _ := filepath.Glob(dir + "/??/*")
	for _, f := range files {
		i, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		size += taken(i.Size())
	}
	if has, _ := c.Size(); has != size {
		t.Errorf("it counts %d bytes, and there are %d", has, size)
	}
	c.Clear()
	if c.ofFresh != 0 || c.fresh.Len()+c.proven.Len()+len(c.left) != 0 {
		t.Error("something is left after clearing")
	}
}

// TestTheTimeOfACopy reads what was written into the last digits of a time, and nothing out of those of others.
func TestTheTimeOfACopy(t *testing.T) {
	now := time.Date(2026, 12, 28, 1, 2, 3, 456_789_012, time.UTC)
	for used := range uint8(4) {
		for _, proven := range []bool{false, true} {
			at := (&copied{used: used, proven: proven}).stamp(now)
			var back copied
			if back.stamped(at); back.used != used || back.proven != proven || at.Sub(now).Abs() > digits {
				t.Errorf("%d %v: %+v at %v", used, proven, back, at)
			}
			// Windows counts in steps of 100 nanoseconds.
			if at.Nanosecond()%100 != 0 {
				t.Errorf("%v is lost on Windows", at)
			}
		}
	}
	for _, n := range []int{0, 1, 419_900, 420_001, 420_400, 420_999, 421_400, 422_000, 999_999} {
		var o copied
		if o.stamped(now.Truncate(time.Second).Add(time.Duration(n))); o.used != 0 || o.proven {
			t.Errorf("%d: %+v", n, o)
		}
	}
}
