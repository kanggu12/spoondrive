package drive

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// newsroom is a drive whose folder has files that somebody else has saved. The drive knows that, because the folder was in view, and no
// program here has seen it.
type newsroom struct {
	*testing.T
	*cabinet
	d           *Drive
	disk, state string
	// down is what happens while the drive is not there.
	down []func()
}

const (
	changed = "open/in/Plan.txt"
	made    = "open/in/New.txt"
)

func (n *newsroom) starts() {
	n.Helper()
	copies, err := OpenCopies(n.disk, 1<<24)
	if err != nil {
		n.Fatal(err)
	}
	n.d = New(n.cabinet, NewMemory(1<<20), copies, "x")
	n.d.Brake = &counter{}
	if err := n.d.Allow([]string{"open"}, n.state, n.Logf); err != nil {
		n.Fatal(err)
	}
	n.d.AllowDeleting([]string{"open"})
}

func (n *newsroom) opens() {
	n.Helper()
	n.folders["open/in"] = true
	n.save(changed, "old")
	n.starts()
	n.d.names(n.T, "open/in")
	w := n.d.Watch("open/in", func(bool) {})
	time.Sleep(20 * time.Second)
	n.save(changed, "theirs")
	n.save(made, "theirs")
	time.Sleep(time.Minute)
	over(w)
	if all, _ := n.d.Shown("open/in"); len(all) != 2 {
		n.Fatalf("the drive knows of %+v", all)
	}
	// The service has it do that every other second.
	n.d.Rest()
	synctest.Wait()
}

// many lists so many other folders that there is no room in the memory for all listings. As with a server far away, the disk has written
// one down by the time the next one comes. If it had none of them, the drive would have to let go of the oldest one all the same.
func (n *newsroom) many(in string) {
	n.Helper()
	n.with(func() {
		for i := range manyFolders + 10 {
			n.folders[fmt.Sprintf("%s/%04d", in, i)] = true
		}
	})
	for i := range manyFolders + 10 {
		n.d.names(n.T, fmt.Sprintf("%s/%04d", in, i))
		synctest.Wait()
	}
}

// TestUnseenAfterAll has something happen because of which the drive has no listing in its memory any more.
func TestUnseenAfterAll(t *testing.T) {
	for name, happens := range map[string]func(n *newsroom) (now string){
		"nothing": func(*newsroom) string { return "open/in" },
		"the drive starts again": func(n *newsroom) string {
			finish(n.T, n.d)
			n.starts()
			return "open/in"
		},
		"it starts twice": func(n *newsroom) string {
			for range 2 {
				finish(n.T, n.d)
				n.starts()
				time.Sleep(time.Minute)
				n.d.Rest()
				synctest.Wait()
			}
			return "open/in"
		},
		"it starts again, and the listing on the disk is gone": func(n *newsroom) string {
			finish(n.T, n.d)
			n.d.blocks.copies.Drop(n.d.listing("open/in"))
			n.starts()
			return "open/in"
		},
		"the library is off for a while": func(n *newsroom) string {
			n.d.Close()
			time.Sleep(time.Minute)
			n.d.Reopen()
			return "open/in"
		},
		"many other folders are listed": func(n *newsroom) string {
			n.many("open")
			return "open/in"
		},
		"many other listings count no more": func(n *newsroom) string {
			n.d.forget(changed)
			n.many("open")
			for i := range manyFolders + 10 {
				n.d.forget(fmt.Sprintf("open/%04d/x", i))
			}
			return "open/in"
		},
		"many are listed, and the folder gets another name": func(n *newsroom) string {
			n.many("open")
			if err := n.d.Rename(By(n.Context(), saver), "open/in", "open/out", true); err != nil {
				n.Fatal(err)
			}
			return "open/out"
		},
	} {
		t.Run(name, func(t *testing.T) {
			for what, does := range map[string]func(n *newsroom, p string){
				"deletes": func(n *newsroom, p string) {
					cannot(n.T, "nobody has seen "+p, n.d.Remove(By(n.Context(), saver), p, nil), ErrBusy)
				},
				"writes": func(n *newsroom, p string) {
					if err := saves(n.T, n.d, p, "mine", 0, saver); err != nil {
						n.Error(err)
					}
				},
			} {
				t.Run(what, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
						n.opens()
						in := happens(n)
						for _, p := range []string{changed, made} {
							p = in + p[len("open/in"):]
							does(n, p)
							time.Sleep(time.Minute)
							if n.has(p) != "theirs" || what == "writes" && !n.got("mine") {
								t.Errorf("%s has %q", p, n.has(p))
							}
						}
						finish(t, n.d)
					})
				})
			}
		})
	}
}

// TestSeenAfterAll is the other side: what somebody has seen, or saved here, is nobody's news after a restart.
func TestSeenAfterAll(t *testing.T) {
	for name, sees := range map[string]func(n *newsroom, p string){
		"it was in a list": func(n *newsroom, p string) { n.d.names(n.T, "open/in") },
		"it was read":      func(n *newsroom, p string) { _ = readBy(n.T, n.d, p, saver) },
		"it was saved here": func(n *newsroom, p string) {
			_ = readBy(n.T, n.d, p, saver)
			if err := saves(n.T, n.d, p, "here", 0, saver); err != nil {
				n.Error(err)
			}
		},
		"it was saved here, and somebody filled in a column of it while the drive was down": func(n *newsroom, p string) {
			_ = readBy(n.T, n.d, p, saver)
			if err := saves(n.T, n.d, p, "here", 0, saver); err != nil {
				n.Error(err)
			}
			// With this the listing on the disk has it.
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
			n.down = append(n.down, func() { n.files[p].version, n.files[p].modified = n.files[p].version+1, time.Now() })
		},
		"something from here went beside it": func(n *newsroom, p string) {
			if p == made {
				_ = readBy(n.T, n.d, p, saver)
			} else if err := saves(n.T, n.d, p, "here", 0, saver); err != nil {
				n.Error(err)
			}
			time.Sleep(time.Minute)
		},
		"it was deleted there, and is new again": func(n *newsroom, p string) {
			n.with(func() { delete(n.files, p) })
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
			n.save(p, "another")
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
			time.Sleep(time.Minute)
			n.d.names(n.T, "open/in")
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
				n.opens()
				for _, p := range []string{changed, made} {
					sees(n, p)
				}
				time.Sleep(time.Minute)
				n.d.Rest()
				synctest.Wait()
				finish(t, n.d)
				time.Sleep(time.Hour)
				for _, happens := range n.down {
					n.with(happens)
				}
				n.starts()
				if err := saves(t, n.d, changed, "mine", 0, saver+1); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Minute)
				err := n.d.Remove(By(t.Context(), saver+1), made, nil)
				time.Sleep(time.Minute)
				if n.has(changed) != "mine" || err != nil || n.has(made) != "nothing" {
					t.Errorf("%q and %q, %v", n.has(changed), n.has(made), err)
				}
				finish(t, n.d)
			})
		})
	}
}

// TestUnreadOfWhatIsGone has a folder go whose listing left the memory before.
func TestUnreadOfWhatIsGone(t *testing.T) {
	for name, goes := range map[string]func(n *newsroom) (left []string){
		"moved here": func(n *newsroom) []string {
			if err := n.d.Rename(By(n.Context(), saver), "open/in", "open/out", true); err != nil {
				n.Fatal(err)
			}
			return []string{"open/out/New.txt", "open/out/Plan.txt"}
		},
		"deleted by somebody else": func(n *newsroom) []string {
			n.with(func() {
				delete(n.folders, "open/in")
				delete(n.files, changed)
				delete(n.files, made)
			})
			for range 2 {
				if _, err := n.d.List(n.Context(), "open/in"); !errors.Is(err, ErrNotFound) {
					n.Fatal(err)
				}
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
				n.opens()
				n.d.names(t, "open")
				n.d.mu.Lock()
				n.d.folders["open/in"].leaves("open/in", n.d.unread)
				delete(n.d.folders, "open/in")
				n.d.mu.Unlock()
				n.d.blocks.copies.Drop(n.d.listing("open/in"))
				left := goes(n)
				time.Sleep(time.Minute)
				n.d.mu.Lock()
				expect(t, "what is unread", slices.Sorted(maps.Keys(n.d.unread)), left)
				n.d.mu.Unlock()
				finish(t, n.d)
			})
		})
	}
}

// TestManyThatAreGone has somebody else make files and delete them again, in a folder that a window shows and no program lists.
func TestManyThatAreGone(t *testing.T) {
	var f *folder
	for i := range 3 * manyGone {
		next := &folder{}
		next.fill([]Entry{{Name: "Plan.txt", Size: 1, ETag: "1"}, {Name: fmt.Sprintf("%05d.txt", i), Size: 1, ETag: fmt.Sprint(i)}})
		next.compare(f)
		f = next
	}
	if len(f.news) > manyGone+2 || f.news[f.entries[1].Name].counts() == false {
		t.Errorf("%d are kept", len(f.news))
	}
}

// TestUnreadIsBroken has something else on the disk than what the drive has put there.
func TestUnreadIsBroken(t *testing.T) {
	copies, err := OpenCopies(t.TempDir(), 1<<24)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", "null", "[]", "{", `{"a/b.txt": 1}`} {
		copies.Replace(unreadName("x"), "", []byte(data), func() bool { return true })
		d := New(newCabinet(), NewMemory(1<<20), copies, "x")
		if all, err := d.List(t.Context(), "open"); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %+v %v", data, all, err)
		}
	}
}

// TestUnseenAfterAMoment has somebody else save a file at a moment at which the drive could lose track of what was there before. A program
// that writes to the name without a look at it then takes nothing away.
func TestUnseenAfterAMoment(t *testing.T) {
	// theirs has somebody else save the file, and gives the drive time to find that out if it can.
	theirs := func(n *newsroom) {
		n.save(changed, "theirs")
		time.Sleep(2 * time.Minute)
	}
	// rests is the service for some time.
	rests := func(n *newsroom, times int) {
		for range times {
			time.Sleep(2 * time.Second)
			n.d.Rest()
			synctest.Wait()
		}
	}
	restarts := func(n *newsroom, between func()) {
		finish(n.T, n.d)
		between()
		n.starts()
	}
	inView := func(n *newsroom, does func()) {
		w := n.d.Watch("open/in", func(bool) {})
		defer over(w)
		time.Sleep(20 * time.Second)
		does()
	}
	for name, goes := range map[string]func(n *newsroom){
		"other folders were listed": func(n *newsroom) {
			inView(n, func() {
				n.many("open")
				theirs(n)
			})
		},
		"other folders were listed while the server was asked": func(n *newsroom) {
			n.save(changed, "theirs")
			n.with(func() { n.late = time.Minute })
			answered := make(chan struct{})
			go func() {
				defer close(answered)
				_, _ = n.d.renew("open/in")
			}()
			time.Sleep(time.Second)
			n.with(func() { n.late = 0 })
			n.many("open")
			<-answered
		},
		"a file beside it was saved here, and other folders were listed": func(n *newsroom) {
			if err := saves(n.T, n.d, "open/in/Other.txt", "mine", 0, saver); err != nil {
				n.Fatal(err)
			}
			// It is on the server by then, and the disk has no new listing yet.
			time.Sleep(time.Minute)
			n.many("open")
			theirs(n)
		},
		"the library was off": func(n *newsroom) {
			inView(n, func() {
				n.d.Close()
				theirs(n)
				n.d.Reopen()
				time.Sleep(time.Minute)
			})
		},
		"the cache was cleared": func(n *newsroom) {
			inView(n, func() { theirs(n) })
			rests(n, 1)
			n.d.blocks.copies.Clear()
			rests(n, 1)
			restarts(n, func() {})
		},
		"the disk was full": func(n *newsroom) {
			n.d.blocks.copies.Limit(1)
			inView(n, func() { theirs(n) })
			rests(n, 1)
			n.d.blocks.copies.Limit(1 << 24)
			rests(n, 1)
			restarts(n, func() {})
		},
		"the disk was slow": func(n *newsroom) {
			inView(n, func() {
				// Something else is noted already.
				n.save(made, "theirs")
				time.Sleep(time.Minute)
				turns := n.d.blocks.copies.turns
				for range cap(turns) {
					turns <- struct{}{}
				}
				theirs(n)
				rests(n, 1)
				for range cap(turns) {
					<-turns
				}
			})
			rests(n, 3)
			restarts(n, func() {})
		},
		"the drive ended at once": func(n *newsroom) {
			inView(n, func() {
				n.save(changed, "theirs")
				for late := time.Now().Add(time.Minute); !n.newer(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(late) {
						n.Fatal("the disk never got the new listing")
					}
				}
			})
			restarts(n, func() {})
		},
		"a file beside it was saved here, and the drive was off": func(n *newsroom) {
			if err := saves(n.T, n.d, "open/in/Other.txt", "mine", 0, saver); err != nil {
				n.Fatal(err)
			}
			rests(n, 3)
			restarts(n, func() { theirs(n) })
		},
		"a file beside it was saved here, and the drive ended": func(n *newsroom) {
			if err := saves(n.T, n.d, "open/in/Other.txt", "mine", 0, saver); err != nil {
				n.Fatal(err)
			}
			// The service waits for that too.
			time.Sleep(time.Minute)
			n.d.Keep()
			restarts(n, func() { theirs(n) })
		},
		"the server did not find the folder once": func(n *newsroom) {
			inView(n, func() { theirs(n) })
			n.once(ErrNotFound)
		},
		"the server did not find it now and then": func(n *newsroom) {
			inView(n, func() { theirs(n) })
			n.once(ErrNotFound)
			time.Sleep(time.Hour)
			// The system looks for a name in the folder, and nobody gets to see that.
			if all, err := n.d.Names(n.Context(), "open/in"); err != nil || len(all) != 1 {
				n.Fatal(all, err)
			}
			n.once(ErrNotFound)
		},
		"the folder was closed for a while": func(n *newsroom) {
			inView(n, func() { theirs(n) })
			n.once(ErrDenied)
			n.once(ErrDenied)
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
				n.folders["open/in"] = true
				n.save(changed, "old")
				n.starts()
				n.d.names(t, "open/in")
				time.Sleep(time.Minute)
				goes(n)
				// Long after that, and longer than anybody waits for.
				time.Sleep(time.Hour)
				if err := saves(t, n.d, changed, "mine", 0, saver+7); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Minute)
				if got := n.has(changed); got != "theirs" {
					t.Errorf("somebody else had saved it, and it has %q now", got)
				}
				finish(t, n.d)
			})
		})
	}
}

// newer says whether the disk has the listing with the version of somebody else.
func (n *newsroom) newer() bool {
	f := n.d.copied("open/in")
	return f != nil && f.byName[path.Base(changed)].Size == int64(len("theirs"))
}

// once has the server give a wrong answer to somebody who asks for the folder.
func (n *newsroom) once(why error) {
	n.Helper()
	n.with(func() {
		n.fail = func(what, p string) error {
			if what == "list" && p == "open/in" {
				return why
			}
			return nil
		}
	})
	time.Sleep(time.Hour)
	if _, err := n.d.List(n.Context(), "open/in"); !errors.Is(err, why) {
		n.Fatal(err)
	}
	n.with(func() { n.fail = nil })
}

// TestUnseenInAnotherFolder gives a file that nobody here has seen a place in a folder that nobody has listed, by its name alone.
func TestUnseenInAnotherFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.with(func() { n.folders["open/new"] = true })
		n.opens()
		if err := n.d.Rename(By(t.Context(), saver), changed, "open/new/Plan.txt", true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		cannot(t, "the file in its new place", n.d.Remove(By(t.Context(), saver+1), "open/new/Plan.txt", nil), ErrBusy)
		finish(t, n.d)
	})
}

// TestAListingAfterASave looks at when the listing of a folder goes to the disk again after something was saved there: not each time, but
// once nothing more happens to it.
func TestAListingAfterASave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.folders["open/in"] = true
		n.starts()
		n.d.names(t, "open/in")
		for i, there := range []bool{false, false, true, true} {
			if i < 2 {
				n.d.patch(changed, Entry{Name: path.Base(changed), Size: int64(i), ETag: fmt.Sprintf(`"{1},%d"`, i)}, true)
			}
			n.d.Rest()
			synctest.Wait()
			if got := n.d.blocks.copies.Has(n.d.listing("open/in")); got != there {
				t.Errorf("after look %d it is on the disk: %v", i, got)
			}
		}
		finish(t, n.d)
	})
}

// TestAReportOfEachNight has a program write the same file each evening, before the computer is turned off. Nobody ever lists the folder.
// One night somebody else saves the file.
func TestAReportOfEachNight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.folders["open/in"] = true
		for day := range 4 {
			n.starts()
			if err := saves(t, n.d, changed, fmt.Sprint("day ", day), 0, 100+day); err != nil {
				t.Error(err)
			}
			time.Sleep(time.Minute)
			n.d.Keep()
			finish(t, n.d)
			if day == 1 {
				n.save(changed, "theirs")
			}
			time.Sleep(23 * time.Hour)
		}
		// Theirs stays at the name until the report of the day after, and what was written meanwhile is beside it.
		if got := n.names(); len(got) != 4 || n.has(changed) != "day 3" {
			t.Errorf("%q, and it has %q", got, n.has(changed))
		}
	})
}

// TestSeenInTheIndex has a program go through many folders, which come out of the index then. It gets to see what somebody else has saved
// in one of them, of which the disk has an older listing. After a restart that version is not new.
func TestSeenInTheIndex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, disk := newTown(), t.TempDir()
		w.put("a/Plan.txt", 1)
		for i := range 2 * stormy {
			w.put(fmt.Sprintf("many/%02d/file.txt", i), 5)
		}
		time.Sleep(time.Minute)
		starts := func() *Drive {
			copies, err := OpenCopies(disk, 1<<24)
			if err != nil {
				t.Fatal(err)
			}
			return New(w, NewMemory(1<<20), copies, "x")
		}
		d := starts()
		storm := func() {
			for i := range 2 * stormy {
				d.names(t, fmt.Sprintf("many/%02d", i))
			}
			synctest.Wait()
		}
		d.names(t, "a")
		storm()
		time.Sleep(20 * time.Second)
		w.put("a/Plan.txt", 2)
		// The index is made anew behind the scenes, with that version in it.
		for range 3 {
			time.Sleep(20 * time.Minute)
			storm()
			time.Sleep(time.Minute)
		}
		storm()
		w.counts()
		d.names(t, "a")
		if asked := w.counts(); asked[0] != 0 {
			t.Fatalf("the listing is not out of the index: %v", asked)
		}
		d.Keep()
		synctest.Wait()
		if f := starts().copied("a"); f == nil || f.byName["Plan.txt"].Size != 2 {
			t.Errorf("the disk has %+v", f)
		}
		// Until the last answer is here.
		time.Sleep(time.Minute)
	})
}

// TestKeepOnASlowDisk ends a drive while the disk takes nothing. Whoever turns the computer off waits for that once and not for each folder.
func TestKeepOnASlowDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.starts()
		for i := range 50 {
			p := fmt.Sprintf("open/%02d", i)
			n.with(func() { n.folders[p] = true })
			n.d.names(t, p)
			n.d.patch(p+"/Plan.txt", Entry{Name: "Plan.txt", ETag: `"{1},1"`}, false)
		}
		turns := n.d.blocks.copies.turns
		for range cap(turns) {
			turns <- struct{}{}
		}
		began := time.Now()
		n.d.Keep()
		if took := time.Since(began); took > 2*patience {
			t.Errorf("it took %s", took)
		}
		for range cap(turns) {
			<-turns
		}
		n.d.Keep()
		n.d.mu.Lock()
		for p, f := range n.d.folders {
			if f.kept.IsZero() {
				t.Errorf("%s is not on the disk", p)
			}
		}
		n.d.mu.Unlock()
		finish(t, n.d)
	})
}

// TestAReportOverTwoStarts writes a report anew the next day, and the drive starts again before it is sent. SharePoint has given the one
// from the day before another tag, and that is no work of somebody else.
func TestAReportOverTwoStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.folders["open/in"] = true
		n.starts()
		if err := saves(t, n.d, changed, "the first day", 0, 100); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		n.d.Keep()
		finish(t, n.d)
		n.with(func() { f := n.files[changed]; f.modified, f.version = f.modified.Add(time.Hour), f.version+1 })
		time.Sleep(12 * time.Hour)
		n.starts()
		if err := saves(t, n.d, changed, "the second day", 0, 101); err != nil {
			t.Fatal(err)
		}
		n.with(func() { n.fail = silent })
		finish(t, n.d)
		n.with(func() { n.fail = nil })
		n.starts()
		time.Sleep(time.Hour)
		if n.has(changed) != "the second day" || len(n.names()) != 3 {
			t.Errorf("it has %q, and there is %q", n.has(changed), n.names())
		}
		finish(t, n.d)
	})
}

// TestNothingStaysOfADeletedFile looks at what the drive keeps on the disk of a file that went to the server from here and is deleted.
func TestNothingStaysOfADeletedFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.folders["open/in"] = true
		n.starts()
		if err := saves(t, n.d, changed, "mine", 0, saver); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		var e Entry
		n.with(func() { e.ETag = n.files[changed].etag() })
		if n.d.sentLast(e) == "" {
			t.Fatalf("nothing is known of what was sent as %s", e.ETag)
		}
		if err := n.d.Remove(By(t.Context(), saver), changed, nil); err != nil {
			t.Fatal(err)
		}
		if n.d.sentLast(e) != "" {
			t.Error("it is still there")
		}
		finish(t, n.d)
	})
}

// TestTooManyUnread has more files than the drive remembers. It writes them down once, and not each time that it looks.
func TestTooManyUnread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		n.starts()
		f := &folder{news: map[string]news{}, byName: map[string]Entry{}, kept: time.Now()}
		for i := range manyUnread + 2000 {
			name := fmt.Sprintf("%05d.txt", i)
			f.byName[name], f.news[name] = Entry{Name: name}, news{}
		}
		n.d.mu.Lock()
		n.d.folders["open/in"] = f
		n.d.mu.Unlock()
		n.d.Keep()
		was := n.d.noted
		if len(was) != manyUnread {
			t.Fatalf("%d are noted", len(was))
		}
		n.d.Keep()
		if !maps.Equal(was, n.d.noted) || fmt.Sprintf("%p", was) != fmt.Sprintf("%p", n.d.noted) {
			t.Error("they are written again")
		}
		finish(t, n.d)
	})
}
