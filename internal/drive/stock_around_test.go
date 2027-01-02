package drive

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestStockRenamedAndANewOneInItsPlace has somebody else keep the old plan under another name and put a new one in its place, between two rounds. As soon
// as the drive says that all is here, both have to open without a connection.
func TestStockRenamedAndANewOneInItsPlace(t *testing.T) {
	for _, after := range []time.Duration{time.Second, 11 * time.Minute, 50 * time.Minute, 2 * time.Hour} {
		t.Run(after.String(), func(t *testing.T) {
			keepingIn(t, func(k *keeping) {
				k.put("Work/Plan.txt", 1000)
				time.Sleep(time.Minute)
				k.open(Stocked{Path: "Work"})
				k.until(Here, time.Minute)
				time.Sleep(3 * time.Minute)
				k.rename("Work/Plan.txt", "Work/Plan old.txt")
				k.put("Work/Plan.txt", 2000)
				time.Sleep(11 * time.Minute)
				if is := k.until(Here, 20*time.Minute); is.Files != 2 {
					k.Errorf("%+v", is)
				}
				k.took()
				k.mu.Lock()
				k.read = nil
				k.mu.Unlock()
				time.Sleep(after)
				k.Logf("%+v, read since then: %q", k.d.Stocks()[0], k.read)
				k.broken(ErrOffline)
				for _, p := range []string{"Work/Plan.txt", "Work/Plan old.txt"} {
					if err := k.whole(p); err != nil {
						k.Errorf("%v after it said that all is here, %s does not open without a connection: %v", after, p, err)
					}
				}
				k.d.Close()
				time.Sleep(time.Minute)
			})
		})
	}
}

// TestStockFoldersGoAround has a person rename folders, make new ones with the names from before, save and delete, and then the connection ends. What
// opens without one has to be what the server has at that path, and what the server does not have is not there.
func TestStockFoldersGoAround(t *testing.T) {
	stories := 40
	if n, err := strconv.Atoi(os.Getenv("STORIES")); err == nil {
		stories = n
	}
	wrong, ghosts, missing, all := 0, 0, 0, 0
	said := map[string]int{}
	tells := func(t *testing.T, kind, format string, args ...any) {
		if said[kind]++; said[kind] <= 4 {
			t.Logf(kind+": "+format, args...)
		}
	}
	for seed := range stories {
		synctest.Test(t, func(t *testing.T) {
			r := rand.New(rand.NewPCG(uint64(seed), 7))
			n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
			dir := t.TempDir()
			n.folders["open/in"] = true
			for _, f := range []string{"A", "B", "A/x", "B/x", "B/y"} {
				n.folders["open/in/"+f] = true
				for i := range 2 {
					n.save(fmt.Sprintf("open/in/%s/%d.txt", f, i), fmt.Sprintf("%s %d", f, i))
				}
			}
			n.starts()
			n.d.Brake = &counter{most: 1000}
			n.keeps(dir, "open/in")
			time.Sleep(time.Minute)
			var line []string
			does := func(what string, err error) {
				line = append(line, what)
				if err != nil {
					line = append(line, "("+err.Error()+")")
				}
			}
			ctx := By(t.Context(), saver)
			for range 1 + r.IntN(5) {
				var folders []string
				n.with(func() {
					for f := range n.folders {
						if strings.HasPrefix(f, "open/in/") {
							folders = append(folders, f)
						}
					}
				})
				slices.Sort(folders)
				names := []string{"A", "B", "C", "x", "y"}
				if len(folders) == 0 {
					break
				}
				f := folders[r.IntN(len(folders))]
				// A program lists a folder before it does something in it.
				_, _ = n.d.List(ctx, parent(f))
				_, _ = n.d.List(ctx, f)
				switch r.IntN(6) {
				case 0, 1, 2:
					to := path.Join(parent(f), names[r.IntN(len(names))])
					does("rename "+f+" "+to, n.d.Rename(ctx, f, to, true))
				case 3:
					to := path.Join(parent(f), names[r.IntN(len(names))])
					_, err := n.d.Mkdir(ctx, to)
					does("mkdir "+to, err)
				case 4:
					p := f + "/0.txt"
					there := false
					if n.with(func() { there = n.files[p] != nil }); there {
						does("save "+p, saves(t, n.d, p, fmt.Sprintf("saved %d", len(line)), 0, saver))
					}
				case 5:
					p := f + "/1.txt"
					there := false
					if n.with(func() { there = n.files[p] != nil }); there {
						does("delete "+p, n.d.Remove(ctx, p, nil))
					}
				}
				time.Sleep([]time.Duration{time.Second, 5 * time.Second, 25 * time.Second, 3 * time.Minute}[r.IntN(4)])
			}
			// What was saved has gone out by now.
			time.Sleep([]time.Duration{15 * time.Second, 40 * time.Second}[r.IntN(2)])
			for range 100 {
				if len(n.d.Changes()) == 0 {
					break
				}
				time.Sleep(time.Second)
			}
			if r.IntN(2) == 0 {
				line = append(line, "starts anew")
			}
			n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
			if line[len(line)-1] == "starts anew" {
				n.d.Keep()
				n.d.Close()
				finish(t, n.d)
				n.starts()
				n.keeps(dir, "open/in")
			}
			time.Sleep(time.Minute)
			files, folders := map[string]string{}, map[string]bool{}
			n.with(func() {
				for p, f := range n.files {
					if below("open/in", p) {
						files[p] = string(f.data)
					}
				}
				folders = maps.Clone(n.folders)
			})
			reads := func(p string) (string, error) {
				f, err := n.d.Open(ctx, p)
				if err != nil {
					return "", err
				}
				defer f.Done()
				buf := make([]byte, 100)
				size, err := f.ReadAt(ctx, buf, 0)
				if size == 0 && err != nil {
					return "", err
				}
				return string(buf[:size]), nil
			}
			for _, p := range slices.Sorted(maps.Keys(files)) {
				all++
				switch got, err := reads(p); {
				case err != nil:
					missing++
					tells(t, "missing", "story %d: %s does not open: %v. %q", seed, p, err, line)
				case got != files[p]:
					wrong++
					tells(t, "wrong", "story %d: %s has %q and not %q. %q", seed, p, got, files[p], line)
				}
			}
			for at := []string{"open/in"}; len(at) > 0; {
				p := at[len(at)-1]
				at = at[:len(at)-1]
				entries, err := n.d.List(ctx, p)
				if err != nil {
					tells(t, "no listing", "story %d: %s: %v. %q", seed, p, err, line)
					continue
				}
				for _, e := range entries {
					one := path.Join(p, e.Name)
					if e.Folder {
						at = append(at, one)
					}
					if _, is := files[one]; !e.Folder && !is || e.Folder && !folders[one] {
						ghosts++
						what := "a folder"
						if !e.Folder {
							got, err := reads(one)
							what = fmt.Sprintf("%q, %v", got, err)
						}
						tells(t, "ghost", "story %d: %s is listed (%s), and the server does not have it. %q", seed, one, what, line)
					}
				}
			}
			n.with(func() { n.fail = nil })
			n.d.Close()
			finish(t, n.d)
		})
	}
	t.Logf("%d stories, %d files: %d have something else in them, %d do not open, %d are listed that are not there. %v", stories, all, wrong, missing, ghosts, said)
	if wrong+ghosts > 0 {
		t.Errorf("something is not as it is on the server")
	}
}

// savedHere does what the drive does when a file has gone to the server from here.
func (k *keeping) savedHere(p string, size int64) {
	k.put(p, size)
	k.mu.Lock()
	i := k.items[p]
	e := Entry{Name: path.Base(p), Size: i.Size, Modified: i.Modified, ETag: k.tag(i)}
	k.mu.Unlock()
	k.d.patch(p, e, true)
}

// TestStockALargeFileAndASmallOne has somebody save a large file every minute, with and without a small one beside it, and counts what comes down again.
func TestStockALargeFileAndASmallOne(t *testing.T) {
	for _, small := range []bool{false, true} {
		keepingIn(t, func(k *keeping) {
			k.put("Work/film.mp4", 20<<20)
			k.put("Work/notes.txt", 100)
			time.Sleep(time.Minute)
			k.open(Stocked{Path: "Work"})
			k.until(Here, time.Hour)
			time.Sleep(5 * time.Minute)
			k.took()
			for range 30 {
				k.savedHere("Work/film.mp4", 20<<20)
				time.Sleep(5 * time.Second)
				if small {
					k.savedHere("Work/notes.txt", 100)
				}
				time.Sleep(55 * time.Second)
			}
			_, bytes := k.took()
			k.Logf("a film of 20 MB saved 30 times in 30 minutes, a small file after each: %v. Downloaded again: %d MB", small, bytes>>20)
			if bytes > 100<<20 {
				k.Errorf("each version of the film came down again because of the small file")
			}
			k.d.Close()
			time.Sleep(5 * time.Minute)
		})
	}
}

// TestStockSavesInAVeryLargeLibrary has somebody save a small file every minute for an hour. Looking for it each time would take many requests there.
func TestStockSavesInAVeryLargeLibrary(t *testing.T) {
	for _, beside := range []int{0, 200_000} {
		keepingIn(t, func(k *keeping) {
			k.beside = beside
			k.put("Work/notes.txt", 100)
			time.Sleep(time.Minute)
			k.open(Stocked{Path: "Work"})
			k.until(Here, time.Hour)
			time.Sleep(5 * time.Minute)
			k.counts()
			for range 60 {
				k.savedHere("Work/notes.txt", 100)
				time.Sleep(time.Minute)
			}
			rounds := k.counts()[1]
			k.Logf("with %d others: %d rounds in an hour", beside, rounds)
			if beside == 0 && rounds < 50 || beside > 0 && rounds > 15 {
				k.Errorf("with %d others: %d rounds in an hour", beside, rounds)
			}
			// It comes all the same, once nobody saves any more.
			time.Sleep(3 * time.Minute)
			k.until(Here, 0)
			k.broken(ErrOffline)
			if err := k.whole("Work/notes.txt"); err != nil {
				k.Errorf("with %d others, without a connection: %v", beside, err)
			}
			k.d.Close()
			time.Sleep(5 * time.Minute)
		})
	}
}
