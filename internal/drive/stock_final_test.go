package drive

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

// TestStockSavedWhileOthersCome has somebody save, rename or delete a file while the others in the same folder are on their way, as on the day on which
// they have chosen it. Then the connection ends. What is here of the folder has to be as they left it.
func TestStockSavedWhileOthersCome(t *testing.T) {
	for _, what := range []string{"saves", "deletes", "renames"} {
		for _, middle := range []bool{false, true} {
			// middle is whether the connection ends while the others in the same folder are still on their way.
			t.Run(fmt.Sprintf("%s, in the middle %v", what, middle), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
					dir := t.TempDir()
					n.folders["open/in"] = true
					n.save("open/in/a.txt", "old")
					for i := range 4 {
						n.save(fmt.Sprintf("open/in/b%d.txt", i), "other")
					}
					n.folders["open/in/more"] = true
					for i := range 100 {
						n.save(fmt.Sprintf("open/in/more/%d.txt", i), "more")
					}
					n.slowRead = 20 * time.Second
					n.starts()
					n.d.AllowDeleting([]string{"open"})
					n.d.Brake = &counter{most: 100}
					n.keeps(dir, "open/in")
					// The first one is here, and the others come.
					time.Sleep(45 * time.Second)
					readBy(t, n.d, "open/in/a.txt", saver)
					switch what {
					case "saves":
						if err := saves(t, n.d, "open/in/a.txt", "mine", 0, saver); err != nil {
							t.Fatal(err)
						}
					case "deletes":
						if err := n.d.Remove(By(t.Context(), saver), "open/in/a.txt", nil); err != nil {
							t.Fatal(err)
						}
					case "renames":
						if err := n.d.Rename(By(t.Context(), saver), "open/in/a.txt", "open/in/c.txt", true); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(10 * time.Second)
					// Those of this folder are here, and a folder in it has many more.
					if !middle {
						time.Sleep(5 * time.Minute)
					}
					t.Logf("%+v", n.d.Stocks()[0])
					n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
					time.Sleep(time.Minute)
					is, _ := n.d.blocks.stock.Load().holds("open/in")
					for _, e := range is.All {
						if e.Name < "b" || e.Name > "c" {
							t.Logf("the record has %s %s", e.Name, e.ETag)
						}
					}
					n.d.Keep()
					n.d.Close()
					finish(t, n.d)
					n.starts()
					n.keeps(dir, "open/in")
					time.Sleep(15 * time.Minute)
					got := ""
					buf := make([]byte, 100)
					f, err := n.d.Open(t.Context(), "open/in/a.txt")
					if err == nil {
						size, _ := f.ReadAt(t.Context(), buf, 0)
						got = string(buf[:size])
						f.Done()
					}
					names := n.d.names(t, "open/in")
					t.Logf("without a connection a.txt has %q (%v), and the folder %q", got, err, names)
					switch what {
					case "saves":
						if got == "old" {
							t.Errorf("without a connection the file that was saved here is as it was before")
						}
					default:
						if err == nil {
							t.Errorf("without a connection a.txt is there again")
						}
					}
					n.with(func() { n.fail = nil })
					n.d.Close()
					finish(t, n.d)
				})
			})
		}
	}
}

// TestStockRenamedHereThenOffline has a person give a folder another name that is kept on this computer, or that is in one, and go away right after that.
func TestStockRenamedHereThenOffline(t *testing.T) {
	for _, what := range []string{"a folder", "a file"} {
		for _, later := range []time.Duration{time.Second, 10 * time.Second, time.Minute, 3 * time.Minute, 10 * time.Minute} {
			for _, again := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %v later, another start %v", what, later, again), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
						dir := t.TempDir()
						n.folders["open/in"], n.folders["open/in/Draft"] = true, true
						n.save("open/in/Draft/a.txt", "what is in it")
						n.save("open/in/b.txt", "what is in it")
						n.starts()
						n.keeps(dir, "open/in")
						time.Sleep(time.Minute)
						from, to, at := "open/in/Draft", "open/in/Final", "open/in/Final/a.txt"
						if what == "a file" {
							from, to, at = "open/in/b.txt", "open/in/c.txt", "open/in/c.txt"
						}
						n.d.names(t, "open/in")
						n.d.names(t, "open/in/Draft")
						if err := n.d.Rename(By(t.Context(), saver), from, to, true); err != nil {
							t.Fatal(err)
						}
						time.Sleep(later)
						n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
						if again {
							n.d.Keep()
							n.d.Close()
							finish(t, n.d)
							n.starts()
							n.keeps(dir, "open/in")
						}
						time.Sleep(time.Minute)
						f, err := n.d.Open(t.Context(), at)
						got := ""
						if err == nil {
							buf := make([]byte, 100)
							size, _ := f.ReadAt(t.Context(), buf, 0)
							got = string(buf[:size])
							f.Done()
						}
						if got != "what is in it" {
							t.Errorf("without a connection %s opens with %q: %v. %+v", at, got, err, n.d.Stocks())
						}
						n.with(func() { n.fail = nil })
						n.d.Close()
						finish(t, n.d)
					})
				})
			}
		}
	}
}
