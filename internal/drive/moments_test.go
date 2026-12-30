package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// What is here is about rare moments. In each of them, something that was saved could have got lost, a version could have been deleted
// that nobody here had seen, or a program could have heard something that was not so.

// asksFor is what the system does before unlink: it looks the name up, and hands on what it found.
func asksFor(t *testing.T, d *Drive, program int, p string) error {
	t.Helper()
	shown, err := d.Lookup(t.Context(), p)
	if err != nil {
		return err
	}
	return d.Remove(By(t.Context(), program), p, &shown)
}

// TestAskedOnceMoreAfterARefusal is a program that repeats a delete because the file was in use. Somebody else has just saved that file,
// and a second later nobody here has seen it either.
func TestAskedOnceMoreAfterARefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		c.save("open/Plan.txt", "of a colleague")
		cannot(t, "the first try", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		time.Sleep(1100 * time.Millisecond)
		cannot(t, "the next one, a second later", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the server", c.has("open/Plan.txt"), "of a colleague")
		expect(t, "the bin", c.thrown(), []string{})
		finish(t, d)
	})
}

// TestDeletedRightAfterAConflict is about the version of somebody else that comes to be known here because a file was saved here too.
func TestDeletedRightAfterAConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.over(t, "open/Plan.txt", "from here")
		c.save("open/Plan.txt", "of a colleague")
		time.Sleep(3 * time.Second)
		cannot(t, "right after the conflict", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the server", c.has("open/Plan.txt"), "of a colleague")
		expect(t, "the bin", c.thrown(), []string{})
		time.Sleep(time.Minute)
		finish(t, d)
	})
}

// TestDeletedRightAfterAFailedRead is about one that comes to be known because a program read the file.
func TestDeletedRightAfterAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		c.save("open/Plan.txt", "of a colleague")
		if _, err := f.ReadAt(t.Context(), make([]byte, 100), 0); !errors.Is(err, ErrChanged) {
			t.Fatalf("reading: %v", err)
		}
		f.Done()
		cannot(t, "right after that", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the bin", c.thrown(), []string{})
		finish(t, d)
	})
}

// TestAFolderMadeAnew is rm -r out, mkdir out and new files in it, or mv out older and the same. The new folder is there from then on.
func TestAFolderMadeAnew(t *testing.T) {
	for _, how := range []string{"rm -r", "mv"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				c.folders["open/out"] = true
				c.save("open/out/a.txt", "old")
				d, _ := bench(t, c, t.TempDir())
				looks(t, d)
				d.names(t, "open/out")
				time.Sleep(20 * time.Second)
				if how == "mv" {
					d.move(t, "open/out", "open/older")
				} else {
					d.delete(t, "open/out/a.txt")
					d.delete(t, "open/out")
				}
				if _, err := d.Mkdir(t.Context(), "open/out"); err != nil {
					t.Fatal(err)
				}
				began, bad := time.Now(), []string{}
				for i := range 60 {
					// Anything that is asked about the folder above, such as an open window of it.
					d.names(t, "open")
					if _, err := d.Lookup(t.Context(), "open/out"); err != nil {
						bad = append(bad, fmt.Sprintf("%v: %v", time.Since(began), err))
					} else {
						d.make(t, fmt.Sprintf("open/out/%02d.txt", i), "new")
					}
					time.Sleep(time.Second)
				}
				expect(t, "when the folder was not there", bad, []string{})
				time.Sleep(time.Minute)
				finish(t, d)
			})
		})
	}
}

// TestMovedIntoAFolderThatIsBeingListed has the listing asked for before a file is moved there, and it comes after that.
func TestMovedIntoAFolderThatIsBeingListed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/x.txt", "x")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		time.Sleep(time.Minute)
		c.with(func() { c.late, c.slow = 3*time.Second, time.Second })
		// The system looks the new name up first, and that has the listing asked for again behind the scenes.
		if _, err := d.Lookup(t.Context(), "open/in/Plan.txt"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		d.move(t, "open/Plan.txt", "open/in/Plan.txt")
		began, bad := time.Now(), []string{}
		for range 60 {
			if _, err := d.Lookup(t.Context(), "open/in/Plan.txt"); err != nil {
				bad = append(bad, fmt.Sprint(time.Since(began).Round(time.Second)))
			}
			time.Sleep(time.Second)
		}
		expect(t, "when the moved file was not there", bad, []string{})
		finish(t, d)
	})
}

// TestABackupThatIsReplaced is a person who gives a file the name of a backup, and an editor that saves it there within the minute by a
// new file that takes the name.
func TestABackupThatIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.renames(another, "open/Plan.txt", "open/Plan.old")
		time.Sleep(20 * time.Second)
		p.writes(saver, "open/.goutputstream-X1Y2Z3", "edited after that")
		p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
		time.Sleep(24 * time.Hour)
		looks(t, p.d)
		t.Logf("a day later: here %q, on the server %q with %q, what waits %+v, what a person heard %+v",
			p.d.names(t, "open"), p.c.names(), p.c.has("open/Plan.txt"), p.d.Changes(), p.heard)
		if !p.c.some(func(data string) bool { return data == "edited after that" }) {
			t.Error("what was saved is not on the server")
		}
		if e, err := p.d.Lookup(t.Context(), "open/Plan.txt"); p.c.has("open/Plan.txt") != "nothing" && err != nil {
			t.Errorf("Plan.txt is on the server, and here: %+v %v", e, err)
		}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		began := time.Now()
		p.d.Settle(ctx)
		if took := time.Since(began); took > 10*time.Second {
			t.Errorf("to stop the drive took %v", took)
		}
		finish(t, p.d)
	})
}

// TestAFolderIsClosedWhileABackupWaits closes one of two folders within a minute after a file in it got the name of a backup.
func TestAFolderIsClosedWhileABackupWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/a"], c.folders["open/b"] = true, true
		c.save("open/a/Plan.txt", "the plan")
		d, _ := bench(t, c, t.TempDir())
		both := []string{"open/a", "open/b"}
		open := func(folders []string) {
			if err := d.Allow(folders, "", t.Logf); err != nil {
				t.Fatal(err)
			}
			d.AllowDeleting(folders)
			if _, err := d.Rescue(t.TempDir()); err != nil {
				t.Fatal(err)
			}
		}
		open(both)
		looks(t, d)
		d.names(t, "open/a")
		d.move(t, "open/a/Plan.txt", "open/a/Plan.old")
		time.Sleep(5 * time.Second)
		open([]string{"open/b"})
		time.Sleep(time.Hour)
		expect(t, "the server", c.has("open/a/Plan.txt"), "the plan")
		expect(t, "the folder an hour later", d.names(t, "open/a"), []string{"Plan.txt"})
		// Open again, and somebody saves it.
		open(both)
		if err := saves(t, d, "open/a/Plan.txt", "the next plan", 0, saver); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Hour)
		t.Logf("what waits: %+v", d.Changes())
		expect(t, "the server", c.has("open/a/Plan.txt"), "the next plan")
		finish(t, d)
	})
}

// TestWrittenToAFileThatIsGone is about a program that has read a file and still has it open when another one deletes it. What it writes
// then goes nowhere, as on any disk.
func TestWrittenToAFileThatIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		f, _ := p.opens(saver, "open/Plan.txt")
		p.removes(another, "open/Plan.txt")
		time.Sleep(5 * time.Minute)
		if _, err := f.WriteAt(t.Context(), []byte("one more line"), 12); err != nil {
			t.Log(err)
		}
		shut(t, f)
		time.Sleep(time.Minute)
		expect(t, "the folder", p.d.names(t, "open"), []string(nil))
		expect(t, "the server", p.c.names(), []string(nil))
		finish(t, p.d)
	})
}

// TestWrittenAfterItIsBack is about a file that is there again, because it could not be deleted. A program has had it open all the time,
// and goes on writing to it.
func TestWrittenAfterItIsBack(t *testing.T) {
	for _, had := range []string{"saved here before", "begun while it waits", "begun after it is back"} {
		t.Run(had, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				f, _ := p.opens(saver, "open/Plan.txt")
				if had == "saved here before" {
					p.overwrites(f, "saved before")
					time.Sleep(20 * time.Second)
				}
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "recycle" {
							return ErrLocked
						}
						return nil
					}
				})
				// It writes a report, and deletes the plan. A colleague has that open.
				p.writes(another, "open/Report.txt", "a report")
				p.removes(another, "open/Plan.txt")
				if had == "begun while it waits" {
					p.overwrites(f, "written while it waits")
				}
				time.Sleep(time.Minute)
				expect(t, "the folder", p.d.names(t, "open"), []string{"Plan.txt", "Report.txt"})
				p.overwrites(f, "saved after that")
				shut(t, f)
				time.Sleep(10 * time.Minute)
				expect(t, "here", p.d.has(t, "open/Plan.txt"), "saved after that")
				expect(t, "the server", p.c.has("open/Plan.txt"), "saved after that")
				finish(t, p.d)
			})
		})
	}
}

// TestAnArchiveThatArrivesSlowly is zip -m with an archive that takes ten minutes to arrive. The files in it stay as long.
func TestAnArchiveThatArrivesSlowly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		for i := range 6 {
			p.c.save(fmt.Sprintf("open/%d.txt", i), fmt.Sprint(i))
		}
		looks(t, p.d)
		p.c.with(func() {
			p.c.arrives = func(what, _ string) {
				if what == "put" {
					time.Sleep(10 * time.Minute)
				}
			}
		})
		for i := range 6 {
			f, _ := p.opens(saver, fmt.Sprintf("open/%d.txt", i))
			f.Done()
		}
		p.writes(saver, "open/archive.zip", "all of them")
		began := time.Now()
		for i := range 6 {
			err := asksFor(t, p.d, saver, fmt.Sprintf("open/%d.txt", i))
			t.Logf("%v: %d.txt: %v", time.Since(began).Round(time.Second), i, err)
		}
		if p.c.has("open/archive.zip") != "nothing" {
			t.Fatal("it is there already")
		}
		expect(t, "the bin while the archive is only here", p.c.thrown(), []string{})
		time.Sleep(time.Hour)
		finish(t, p.d)
	})
}

// TestAnArchiveThatIsNotInTheWay is about new files on their way that are no reason to keep something: SharePoint does not take the one,
// and the program has never read what it deletes now.
func TestAnArchiveThatIsNotInTheWay(t *testing.T) {
	for _, why := range []string{"refused", "not read"} {
		t.Run(why, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				if why == "refused" {
					f, _ := p.opens(saver, "open/Plan.txt")
					f.Done()
				}
				p.c.with(func() {
					p.c.arrives = func(what, _ string) {
						if what == "put" && why == "not read" {
							time.Sleep(10 * time.Minute)
						}
					}
					p.c.fail = func(what, _ string) error {
						if what == "put" && why == "refused" {
							return ErrFull
						}
						return nil
					}
				})
				p.writes(saver, "open/archive.zip", "all of them")
				time.Sleep(2 * time.Minute)
				if err := asksFor(t, p.d, saver, "open/Plan.txt"); err != nil {
					t.Error(err)
				}
				expect(t, "the archive", p.c.has("open/archive.zip"), "nothing")
				p.c.with(func() { p.c.fail, p.c.arrives = nil, nil })
				time.Sleep(time.Hour)
				finish(t, p.d)
			})
		})
	}
}

// TestAMoveThatTakesLong has the server take long to move something. After a minute this computer waits no longer for the answer, and it
// is done some time after that. What is saved meanwhile goes where it is then.
func TestAMoveThatTakesLong(t *testing.T) {
	for _, one := range []struct {
		what, from, to, file string
		after                time.Duration
	}{
		{"move folder", "open/in", "open/out", "/a.txt", 270 * time.Second},
		{"move", "open/in/a.txt", "open/in/b.txt", "", 90 * time.Second},
	} {
		t.Run(one.what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.c.save("open/in/a.txt", "a")
				p.start(t.TempDir())
				p.c.with(func() {
					p.c.arrives = func(what, _ string) {
						if what == one.what {
							time.Sleep(time.Minute)
						}
					}
					p.c.delays = func(string, string) time.Duration { return one.after }
				})
				began := time.Now()
				cannot(t, "without an answer", p.d.Rename(p.by(another), one.from, one.to, true), ErrBusy)
				p.c.with(func() { p.c.arrives, p.c.delays = nil, nil })
				// SharePoint is still at it. Somebody saves something shortly before it is done, and after that.
				saved := false
				for _, at := range []time.Duration{-10 * time.Second, 10 * time.Second} {
					time.Sleep(time.Until(began.Add(time.Minute + one.after + at)))
					// It may hear that this does not work now. If it does not, that is somewhere at the end.
					err := saves(t, p.d, one.from+one.file, "saved around the end", 0, saver)
					saved = saved || err == nil
				}
				time.Sleep(time.Hour)
				if all := p.c.names(); slices.Contains(all, strings.TrimPrefix(one.from, "open/")+"/") {
					t.Errorf("the old folder is there again: %q", all)
				}
				if saved && !p.c.some(func(data string) bool { return data == "saved around the end" }) {
					t.Errorf("what was saved is not there: %q", p.c.names())
				}
				for _, one := range p.heard {
					if strings.Contains(one.Stays, "did not move") {
						t.Errorf("somebody heard that it stays: %+v", one)
					}
				}
				expect(t, "how often it was moved", p.c.has(one.to+one.file) != "nothing", true)
				finish(t, p.d)
			})
		})
	}
}

// TestDeletedToSaveWithoutATag is a program that writes a new file, deletes the old one and gives the new one its name. The listing comes
// out of the index, and has no tags yet.
func TestDeletedToSaveWithoutATag(t *testing.T) {
	for _, how := range []string{"rm", "mv .bak"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.d.mu.Lock()
				f := p.d.folders["open"]
				e := f.byName["Plan.txt"]
				e.ETag = ""
				f.byName["Plan.txt"], f.entries[0] = e, e
				p.d.mu.Unlock()
				p.writes(saver, "open/ziA1b2C3", "the new plan")
				if how == "rm" {
					p.removes(saver, "open/Plan.txt")
				} else {
					p.renames(saver, "open/Plan.txt", "open/Plan.bak")
				}
				p.renames(saver, "open/ziA1b2C3", "open/Plan.txt")
				time.Sleep(10 * time.Minute)
				t.Logf("on the server: %q, heard: %+v", p.c.names(), p.heard)
				p.plan("open/Plan.txt", "the new plan", "the old plan")
				finish(t, p.d)
			})
		})
	}
}

// TestHowLongALargeFileTakes deletes a large file that was sent from here and has got another tag. To compare it, all of it is read, and
// nobody waits for that longer than for anything else.
func TestHowLongALargeFileTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.writes(saver, "open/Film.mp4", strings.Repeat("0123456789abcdef", 40<<20/16))
		time.Sleep(20 * time.Second)
		p.c.touch("open/Film.mp4")
		p.c.with(func() { p.c.slowRead = 10 * time.Second })
		began := time.Now()
		err := asksFor(t, p.d, another, "open/Film.mp4")
		if took := time.Since(began); took > awaited+time.Second {
			t.Errorf("the answer took %v: %v", took, err)
		}
		// What was being read then is still on its way.
		time.Sleep(time.Minute)
		finish(t, p.d)
	})
}

// TestAFolderMadeDuringAMove makes a folder while something else in the library is renamed.
func TestAFolderMadeDuringAMove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"], c.folders["open/deep"] = true, true
		c.save("open/in/x.txt", "x")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		c.with(func() { c.slow, c.late = time.Second, 2*time.Second })
		done := make(chan error)
		go func() { done <- d.Rename(t.Context(), "open/in/x.txt", "open/in/y.txt", true) }()
		time.Sleep(500 * time.Millisecond)
		if _, err := d.Mkdir(t.Context(), "open/deep/new"); err != nil {
			t.Errorf("a folder elsewhere: %v", err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
		time.Sleep(time.Minute)
		finish(t, d)
	})
}

// TestAllOfAFolderAtOnce is a program that writes a file into a folder, and deletes all of the folder right after that.
func TestAllOfAFolderAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/out"] = true
		c.save("open/out/a.txt", "a")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/out")
		c.with(func() { c.slow = 300 * time.Millisecond })
		if err := saves(t, d, "open/out/new.txt", "new", 0, saver); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"open/out/a.txt", "open/out/new.txt", "open/out"} {
			if err := asksFor(t, d, saver, p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
		time.Sleep(time.Minute)
		expect(t, "the server", c.names(), []string{"Plan.txt"})
		finish(t, d)
	})
}

// keptIn says whether some file below a folder has this in it.
func keptIn(t *testing.T, dir, data string) (at []string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if got, _ := os.ReadFile(p); string(got) == data {
				at = append(at, e.Name())
			}
		}
		return nil
	})
	return at
}

// TestABackupIsSavedAndTheFolderClosed saves a file with the name of a backup within its minute, and closes the folder then. What was
// saved has to be somewhere.
func TestABackupIsSavedAndTheFolderClosed(t *testing.T) {
	const edited = "edited after that"
	for _, how := range []string{"in place", "by a new file with its name"} {
		for i, wait := range []time.Duration{5 * time.Second, 5 * time.Second, time.Hour} {
			t.Run(fmt.Sprintf("%s, closed after %v, %d", how, wait, i), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					dir, unsent := t.TempDir(), t.TempDir()
					p := play(t, dir)
					p.renames(another, "open/Plan.txt", "open/Plan.old")
					time.Sleep(20 * time.Second)
					if how == "in place" {
						p.d.over(t, "open/Plan.old", edited)
					} else {
						p.writes(saver, "open/.goutputstream-X1Y2Z3", edited)
						p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
					}
					time.Sleep(wait)
					if err := p.d.Allow(nil, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					if i == 1 {
						// What waited for the end of that minute has seen by then that the folder is closed.
						synctest.Wait()
					}
					saved, err := p.d.Rescue(unsent)
					time.Sleep(time.Hour)
					here, there := keptIn(t, unsent, edited), p.c.some(func(data string) bool { return data == edited })
					t.Logf("rescued %d (%v), kept there %d, on the server %v %q, still in the outbox %d", len(saved), err, len(here), there, p.c.names(), len(keptIn(t, dir, edited)))
					if len(here) == 0 && !there {
						t.Error("what was saved is neither on the server nor on this computer")
					}
				})
			})
		}
	}
}

// TestABackupIsReplacedAndTheDriveRestarts is the same with a restart of the drive instead.
func TestABackupIsReplacedAndTheDriveRestarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := play(t, dir)
		p.renames(another, "open/Plan.txt", "open/Plan.old")
		time.Sleep(20 * time.Second)
		p.writes(saver, "open/.goutputstream-X1Y2Z3", "edited after that")
		p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
		time.Sleep(time.Hour)
		if err := p.d.Allow(nil, "", t.Logf); err != nil {
			t.Fatal(err)
		}
		c := p.c
		p = &played{T: t, c: c}
		p.start(dir)
		time.Sleep(time.Hour)
		t.Logf("after a restart: here %q, on the server %q, waits %+v, heard %+v", p.d.names(t, "open"), c.names(), p.d.Changes(), p.heard)
		if !c.some(func(data string) bool { return data == "edited after that" }) {
			t.Error("what was saved is not on the server")
		}
		finish(t, p.d)
	})
}

// TestABackupIsEditedAndTakenBack has a program rename a file as a backup, write to that, and give it the old name again. That is the next
// version of the file, and nobody else has changed anything. Then it does so once more, at once.
func TestABackupIsEditedAndTakenBack(t *testing.T) {
	const at, bak = "open/a.txt", "open/a.txt.bak"
	for _, wait := range []time.Duration{0, 3 * time.Second, 12 * time.Second, 50 * time.Second, 2 * time.Minute} {
		for _, slow := range []time.Duration{0, 4 * time.Second} {
			for _, again := range []bool{false, true} {
				t.Run(fmt.Sprintf("after %v, a request takes %v, once more %v", wait, slow, again), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := play(t, t.TempDir())
						p.c.with(func() { p.c.slow = slow })
						p.c.save(at, "a at first")
						looks(t, p.d)
						edits := func(text string) {
							f, _ := p.opens(saver, bak)
							p.overwrites(f, text)
							f.Done()
						}
						want := "edited"
						p.renames(saver, at, bak)
						time.Sleep(3 * time.Second)
						edits(want)
						time.Sleep(wait)
						p.renames(saver, bak, at)
						if again {
							want = "edited again"
							p.renames(saver, at, bak)
							edits(want)
							p.renames(saver, bak, at)
						}
						expect(t, "here", p.d.has(t, at), want)
						time.Sleep(time.Hour)
						expect(t, "the server", p.c.has(at), want)
						expect(t, "the backup", p.c.has(bak), "nothing")
						if len(p.heard) > 0 {
							t.Errorf("a person hears of it: %+v", p.heard)
						}
						stops(t, p.d)
						time.Sleep(time.Minute)
					})
				})
			}
		}
	}
}

// TestABackupIsTakenBackOverANewOne gives a file the name of a backup, writes a new one, and takes the backup back over that at once. That is the next version.
func TestABackupIsTakenBackOverANewOne(t *testing.T) {
	const at, bak = "open/a.txt", "open/a.txt.bak"
	for _, edited := range []bool{false, true} {
		for _, wait := range []time.Duration{0, 100 * time.Millisecond, time.Second} {
			for _, slow := range []time.Duration{0, 2 * time.Second} {
				t.Run(fmt.Sprintf("edited %v, after %v, a request takes %v", edited, wait, slow), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := play(t, t.TempDir())
						defer func() { stops(t, p.d); time.Sleep(time.Hour) }()
						p.c.with(func() { p.c.slow, p.c.slowRead = slow, slow })
						p.c.save(at, "a at first")
						looks(t, p.d)
						want := "a at first"
						p.renames(saver, at, bak)
						if edited {
							want = "edited"
							f, _ := p.opens(saver, bak)
							p.overwrites(f, want)
							f.Done()
						}
						time.Sleep(3 * time.Second)
						p.writes(saver, at, "a new one")
						time.Sleep(wait)
						p.renames(saver, bak, at)
						expect(t, "here", p.d.has(t, at), want)
						time.Sleep(time.Hour)
						expect(t, "the server", p.c.has(at), want)
						if names := p.c.names(); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "conflict") }) {
							t.Errorf("there is %q", names)
						}
						if len(p.heard) > 0 {
							t.Errorf("a person hears of it: %+v", p.heard)
						}
					})
				})
			}
		}
	}
}

// TestABackupThatStays has the move of a backup fail after some seconds. A program that has waited for it writes the file anew.
func TestABackupThatStays(t *testing.T) {
	stuck, rounds := 0, 100
	for i := range rounds {
		synctest.Test(t, func(t *testing.T) {
			p := play(t, t.TempDir())
			p.c.with(func() {
				p.c.fail = func(what, _ string) error {
					if what == "move" {
						return ErrLocked
					}
					return nil
				}
			})
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			time.Sleep(aside - time.Second)
			p.c.with(func() { p.c.slow = 3 * time.Second })
			time.Sleep(2 * time.Second)
			// The server is busy with the move by now.
			f, err := p.d.Create(p.by(saver), "open/Plan.txt", true)
			if err != nil {
				return
			}
			put(t, f, "the new plan")
			shut(t, f)
			p.c.with(func() { p.c.fail, p.c.slow = nil, 0 })
			time.Sleep(time.Hour)
			if !p.c.some(func(data string) bool { return data == "the new plan" }) {
				stuck++
				if stuck == 1 {
					t.Logf("round %d: an hour later: here %q, on the server %q, waits %+v, heard %+v", i, p.d.names(t, "open"), p.c.names(), p.d.Changes(), p.heard)
				}
			}
			_ = p.d.Allow(nil, "", t.Logf)
		})
	}
	t.Logf("in %d of %d rounds the new version waits for ever", stuck, rounds)
	if stuck > 0 {
		t.Fail()
	}
}

// TestAFolderOverUnsentFiles has somebody delete a folder while something that was saved in it here is not on the server yet, and a
// program here moves another folder there.
func TestAFolderOverUnsentFiles(t *testing.T) {
	for _, isNew := range []bool{false, true} {
		t.Run(fmt.Sprint("a new folder: ", isNew), func(t *testing.T) { overUnsentFiles(t, isNew) })
	}
}

// overUnsentFiles has the folder that is moved there on the server, or only here.
func overUnsentFiles(t *testing.T, isNew bool) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"], c.folders["open/out"] = true, true
		c.save("open/in/a.txt", "a of in")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		d.over(t, "open/in/a.txt", "a of in, saved here")
		time.Sleep(20 * time.Second)
		c.with(func() {
			c.fail = func(what, p string) error {
				if what == "put" && strings.HasPrefix(p, "open/out/") || p == "open/new" {
					return ErrLocked
				}
				return nil
			}
		})
		d.make(t, "open/out/a.txt", "only here")
		time.Sleep(10 * time.Second)
		c.with(func() { delete(c.folders, "open/out") })
		looks(t, d)
		t.Logf("the folder: %q", d.names(t, "open"))
		from := "open/in"
		if isNew {
			from = "open/new"
			if _, err := d.Mkdir(t.Context(), from); err != nil {
				t.Fatal(err)
			}
			d.make(t, "open/new/a.txt", "a of new")
		}
		err := d.Rename(t.Context(), from, "open/out", true)
		t.Logf("moving: %v; the folder: %q, in it %q", err, d.names(t, "open"), func() []string {
			if err != nil {
				return nil
			}
			return d.names(t, "open/out")
		}())
		c.with(func() { c.fail = nil })
		time.Sleep(time.Hour)
		t.Logf("the server: %q", c.names())
		if !c.some(func(data string) bool { return data == "only here" }) {
			t.Error("what was saved here is gone")
		}
		if !c.some(func(data string) bool { return data == "a of in, saved here" }) || isNew && !c.some(func(data string) bool { return data == "a of new" }) {
			t.Error("what was in the folder is gone")
		}
		finish(t, d)
	})
}

// TestClosedAndOpenAgain closes a folder for a moment. A program has read a file before that which had just got the name of a backup. It
// has not seen what somebody else saves there after that, and does not write over it.
func TestClosedAndOpenAgain(t *testing.T) {
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.renames(another, "open/Plan.txt", "open/Plan.old")
				f, _ := p.opens(saver, "open/Plan.old")
				f.Done()
				time.Sleep(2 * time.Minute)
				for _, folders := range [][]string{nil, {"open"}} {
					if err := p.d.Allow(folders, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					p.d.AllowDeleting(folders)
					if _, err := p.d.Rescue(t.TempDir()); err != nil {
						t.Fatal(err)
					}
				}
				p.c.save("open/Plan.old", "of somebody else")
				time.Sleep(time.Minute)
				err := saves(t, p.d, "open/Plan.old", "from here, once more", how, saver)
				if err != nil && !(how == 3 && errors.Is(err, ErrChanged)) {
					// That one goes on with what is in the file, and the version that it has read is not there any more.
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				expect(t, "the file", p.c.has("open/Plan.old"), "of somebody else")
				if err == nil && !p.c.some(func(data string) bool { return data == "from here, once more" }) {
					t.Errorf("what was saved here is not there: %q", p.c.names())
				}
				finish(t, p.d)
			})
		})
	}
}

// TestAnotherFileOfTheSameSize has somebody put another file in the place of one that a program has read. It has the same size and the
// same time, and is not the same all the same.
func TestAnotherFileOfTheSameSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.save("open/Copy.txt", "the old copy")
		looks(t, p.d)
		f, _ := p.opens(saver, "open/Plan.txt")
		f.Done()
		p.c.with(func() {
			other := p.c.files["open/Copy.txt"]
			other.modified = p.c.files["open/Plan.txt"].modified
			delete(p.c.files, "open/Copy.txt")
			p.c.files["open/Plan.txt"] = other
		})
		if err := saves(t, p.d, "open/Plan.txt", "from here", 0, saver); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		expect(t, "the file", p.c.has("open/Plan.txt"), "the old copy")
		if !p.c.some(func(data string) bool { return data == "from here" }) {
			t.Errorf("what was saved here is not there: %q", p.c.names())
		}
		finish(t, p.d)
	})
}

// TestWhatCameWhileAListingWasOnItsWay puts what went to the server from here into a listing that was asked for before that. What the
// listing has itself counts if it is newer, or another file.
func TestWhatCameWhileAListingWasOnItsWay(t *testing.T) {
	tag := func(id string, turn int) string { return fmt.Sprintf("\"{%s},%d\"", id, turn) }
	for _, one := range []struct {
		name       string
		has, later Entry
		want       string
	}{
		{"not there yet", Entry{Name: "other"}, Entry{Name: "a", ETag: tag("A", 1)}, tag("A", 1)},
		{"an older one", Entry{Name: "a", ETag: tag("A", 1)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 2)},
		{"a newer one", Entry{Name: "a", ETag: tag("A", 3)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 3)},
		{"another file", Entry{Name: "a", ETag: tag("B", 1)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("B", 1)},
		{"a folder", Entry{Name: "a", Folder: true}, Entry{Name: "a", ETag: tag("A", 2)}, ""},
		{"no tag", Entry{Name: "a"}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 2)},
	} {
		f := &folder{entries: []Entry{one.has}, byName: map[string]Entry{one.has.Name: one.has}, later: []Entry{one.later}}
		f.amend()
		expect(t, one.name, f.byName["a"].ETag, one.want)
		n := 0
		for _, e := range f.entries {
			if e.Name == "a" {
				n++
				expect(t, one.name+", in the list", e.ETag, one.want)
			}
		}
		expect(t, one.name+", how often", n, 1)
	}
}

// anew ends the drive and starts the next one with what is on the disk.
func (p *played) anew(dir string) *played {
	p.Helper()
	if err := p.d.Allow(nil, "", p.Logf); err != nil {
		p.Fatal(err)
	}
	next := &played{T: p.T, c: p.c}
	next.start(dir)
	return next
}

// TestWrittenWhileItWaits has a program write to a file that another one deletes in order to save it. The file is another one then, and
// what is written to the old one goes nowhere, whenever that is.
func TestWrittenWhileItWaits(t *testing.T) {
	for _, when := range []string{"before the new one has the name", "after that", "both"} {
		for _, replace := range []bool{false, true} {
			for _, saved := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, may replace %v, saved here before %v", when, replace, saved), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						dir := t.TempDir()
						p := play(t, dir)
						f, _ := p.opens(saver, "open/Plan.txt")
						if saved {
							p.overwrites(f, "saved before")
							time.Sleep(20 * time.Second)
						}
						p.writes(another, "open/x.tmp", "the new plan")
						p.removes(another, "open/Plan.txt")
						if when != "after that" {
							p.overwrites(f, "written to the old one")
							expect(t, "the folder, where it was deleted", p.d.names(t, "open"), []string{"x.tmp"})
						}
						if err := p.d.Rename(p.by(another), "open/x.tmp", "open/Plan.txt", replace); err != nil {
							t.Errorf("giving it the name: %v", err)
						}
						// Nothing has had the time to look at the old one since.
						if when != "before the new one has the name" {
							p.overwrites(f, "written to the old one, later")
						}
						shut(t, f)
						time.Sleep(30 * time.Minute)
						p.d.Rest()
						time.Sleep(time.Minute)
						expect(t, "the server", p.c.names(), []string{"Plan.txt"})
						expect(t, "the file", p.c.has("open/Plan.txt"), "the new plan")
						expect(t, "what waits", len(p.d.Changes()), 0)
						expect(t, "what a person hears", fmt.Sprintf("%+v", p.heard), "[]")
						p = p.anew(dir)
						time.Sleep(time.Hour)
						expect(t, "the server after a restart", p.c.names(), []string{"Plan.txt"})
						expect(t, "what a person hears then", fmt.Sprintf("%+v", p.heard), "[]")
						finish(t, p.d)
						expect(t, "what is left on the disk", len(left(t, dir)), 0)
					})
				})
			}
		}
	}
}

// TestReplacedWhileItWaits has nobody find a file any more from the moment on in which another one takes its place.
func TestReplacedWhileItWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		f, _ := p.opens(saver, "open/Plan.txt")
		p.writes(another, "open/x.tmp", "the new plan")
		p.removes(another, "open/Plan.txt")
		p.overwrites(f, "written to the old one")
		o := p.d.out.Load()
		o.mu.Lock()
		a := o.aways["open/Plan.txt"]
		o.instead("open/Plan.txt", a, another)
		a.d.mu.Lock()
		expect(t, "whether it is over", a.d.dead, true)
		a.d.mu.Unlock()
		o.mu.Unlock()
		shut(t, f)
		finish(t, p.d)
	})
}

// TestALogIsDeletedWhileItIsWritten has a script write its report and delete a log then, to which a program adds a line each second. The
// report is a file of its own, and so the log goes.
func TestALogIsDeletedWhileItIsWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		f, _ := p.opens(saver, "open/Plan.txt")
		for i := range 40 {
			if _, err := f.WriteAt(t.Context(), []byte("a line\n"), int64(12+7*i)); err != nil {
				t.Fatal(err)
			}
			if err := f.Flush(); err != nil {
				t.Fatal(err)
			}
			if i == 20 {
				time.Sleep(20 * time.Second)
				p.writes(another, "open/Report.txt", "a report")
				p.removes(another, "open/Plan.txt")
			}
			time.Sleep(time.Second)
		}
		shut(t, f)
		time.Sleep(10 * time.Minute)
		expect(t, "the server", p.c.names(), []string{"Report.txt"})
		expect(t, "what a person hears", fmt.Sprintf("%+v", p.heard), "[]")
		finish(t, p.d)
	})
}

// TestAFolderIsClosedWhileAFileWaits closes the folder while nobody knows yet what becomes of a file in it, to which a program has
// written since it was deleted. That is somewhere then, and the folder is as on the server.
func TestAFolderIsClosedWhileAFileWaits(t *testing.T) {
	const text = "written to the old one"
	for i := range 20 {
		// In every other round, what waits for the file has not heard yet that the folder is closed.
		unheard := i%2 == 0
		synctest.Test(t, func(t *testing.T) {
			dir, unsent := t.TempDir(), t.TempDir()
			p := play(t, dir)
			f, _ := p.opens(saver, "open/Plan.txt")
			p.writes(another, "open/Report.txt", "a report")
			p.c.with(func() { p.c.slow = 5 * time.Second })
			p.removes(another, "open/Plan.txt")
			p.overwrites(f, text)
			open := func(folders []string) {
				if err := p.d.Allow(folders, "", t.Logf); err != nil {
					t.Fatal(err)
				}
				p.d.AllowDeleting(folders)
				if _, err := p.d.Rescue(unsent); err != nil {
					t.Fatal(err)
				}
			}
			if unheard {
				o := p.d.out.Load()
				o.mu.Lock()
				o.open = nil
				o.mu.Unlock()
				if _, err := p.d.Rescue(unsent); err != nil {
					t.Fatal(err)
				}
			}
			open(nil)
			time.Sleep(time.Hour)
			expect(t, "what was written", len(keptIn(t, unsent, text)), 1)
			expect(t, "in the file", p.d.has(t, "open/Plan.txt"), p.c.has("open/Plan.txt"))
			open([]string{"open"})
			if err := saves(t, p.d, "open/Plan.txt", "the next one", 0, another); err != nil {
				t.Error(err)
			}
			time.Sleep(time.Hour)
			if !p.c.some(func(data string) bool { return data == "the next one" }) {
				t.Errorf("round %d: the next one is not on the server: %+v, %q", i, p.d.Changes(), p.c.names())
			}
			f.Done()
			finish(t, p.d)
			expect(t, "what is left of it in the outbox", len(keptIn(t, dir, text)), 0)
		})
		if t.Failed() {
			return
		}
	}
}

// TestWrittenWithoutATag has a program write to a file that waits, and that it has opened from a listing without tags. The file stays,
// and what the program has saved is in it.
func TestWrittenWithoutATag(t *testing.T) {
	for _, meanwhile := range []bool{false, true} {
		t.Run(fmt.Sprint("written while it waits: ", meanwhile), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.d.mu.Lock()
				l := p.d.folders["open"]
				e := l.byName["Plan.txt"]
				e.ETag = ""
				l.byName["Plan.txt"], l.entries[0] = e, e
				p.d.mu.Unlock()
				f, _ := p.opens(saver, "open/Plan.txt")
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "recycle" {
							return ErrLocked
						}
						return nil
					}
				})
				p.writes(another, "open/Report.txt", "a report")
				p.removes(another, "open/Plan.txt")
				if meanwhile {
					p.overwrites(f, "written while it waits")
				}
				time.Sleep(time.Minute)
				p.overwrites(f, "saved after that")
				shut(t, f)
				time.Sleep(10 * time.Minute)
				expect(t, "the server", p.c.names(), []string{"Plan.txt", "Report.txt"})
				expect(t, "the file", p.c.has("open/Plan.txt"), "saved after that")
				finish(t, p.d)
			})
		})
	}
}

// TestAllHearThatAFileIsGone has many wait until it is clear what becomes of a file, as whoever deletes its folder does. Some of them look
// a moment before that, and none waits for ever.
func TestAllHearThatAFileIsGone(t *testing.T) {
	for _, stays := range []bool{false, true} {
		t.Run(fmt.Sprint("it stays: ", stays), func(t *testing.T) {
			// Who of them looks before that is a matter of luck.
			for range 40 {
				allHear(t, stays)
			}
		})
	}
}

func allHear(t *testing.T, stays bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		name := "open/Report.txt"
		if stays {
			// The program never gives this its name.
			name = "open/x.tmp"
		}
		p.writes(another, name, "a report")
		p.removes(another, "open/Plan.txt")
		o := p.d.out.Load()
		var waiting atomic.Int32
		for range 200 {
			waiting.Add(1)
			go func() {
				o.mu.Lock()
				defer o.mu.Unlock()
				for until := time.Now().Add(5 * time.Minute); o.judged("open") && time.Now().Before(until); {
					_ = o.pause(context.Background(), until, o.moved, nil)
				}
				waiting.Add(-1)
			}()
		}
		time.Sleep(2 * time.Minute)
		expect(t, "how many wait", int(waiting.Load()), 0)
		time.Sleep(time.Hour)
		finish(t, p.d)
	})
}

// TestHowLongAFolderWaits deletes the files of a folder, and the folder right after that. It hears of the last one at once.
func TestHowLongAFolderWaits(t *testing.T) {
	for i := range 300 {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			c.folders["open/out"] = true
			c.save("open/out/a.txt", "a")
			d, _ := bench(t, c, t.TempDir())
			looks(t, d)
			d.names(t, "open/out")
			c.with(func() { c.slow = 300 * time.Millisecond })
			if err := saves(t, d, "open/out/new.txt", "new", 0, saver); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"open/out/a.txt", "open/out/new.txt"} {
				if err := asksFor(t, d, saver, p); err != nil {
					t.Errorf("%s: %v", p, err)
				}
			}
			began := time.Now()
			if err := asksFor(t, d, saver, "open/out"); err != nil || time.Since(began) > 5*time.Second {
				t.Errorf("round %d: after %v: %v", i, time.Since(began), err)
			}
			finish(t, d)
		})
		if t.Failed() {
			return
		}
	}
}

// TestAFolderOverWhatIsOnlyHere gives a folder the name of one that somebody else has moved away, and in which a program has left
// something that never goes to the server. What a person can miss is in the folder with that name then.
func TestAFolderOverWhatIsOnlyHere(t *testing.T) {
	// Excel saves under a name like the last one, and leaves the file there if it cannot go on.
	for _, name := range []string{"Thumbs.db", "x.tmp", "1A2B3C4D"} {
		for _, isNew := range []bool{false, true} {
			for _, both := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, a new folder: %v, in both: %v", name, isNew, both), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						dir := t.TempDir()
						p := &played{T: t, c: newCabinet()}
						p.c.folders["open/Photos"], p.c.folders["open/in"] = true, true
						p.c.save("open/in/a.txt", "a")
						p.start(dir)
						p.d.make(t, "open/Photos/"+name, "of the old one")
						time.Sleep(20 * time.Second)
						p.c.with(func() { delete(p.c.folders, "open/Photos"); p.c.folders["open/Photos 2025"] = true })
						looks(t, p.d)
						from := "open/in"
						if isNew {
							from = "open/New folder"
							if _, err := p.d.Mkdir(t.Context(), from); err != nil {
								t.Fatal(err)
							}
						}
						if both {
							p.d.make(t, from+"/"+name, "of the new one")
						}
						err := p.d.Rename(t.Context(), from, "open/Photos", true)
						if both && name == "1A2B3C4D" {
							cannot(t, "with a file of a person in both", err, ErrBusy)
							expect(t, "in the one", p.d.has(t, "open/Photos/"+name), "of the old one")
							expect(t, "in the other", p.d.has(t, from+"/"+name), "of the new one")
							finish(t, p.d)
							return
						}
						if err != nil {
							t.Error(err)
							finish(t, p.d)
							return
						}
						want := "of the old one"
						if both {
							want = "of the new one"
						}
						expect(t, "in it", p.d.has(t, "open/Photos/"+name), want)
						time.Sleep(time.Hour)
						if !p.c.some(func(data string) bool { return data != "of the old one" && data != "of the new one" }) {
							t.Error("the others are gone")
						}
						finish(t, p.d)
					})
				})
			}
		}
	}
}

// TestABackupThatIsPutAway has an editor save a file that got the name of a backup within the last minute. It puts that out of the way
// first. The file has its new name, and is not there under the old one again.
func TestABackupThatIsPutAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.renames(another, "open/Plan.txt", "open/Plan.old")
		time.Sleep(10 * time.Second)
		p.writes(saver, "open/~WRD0000.tmp", "edited")
		p.renames(saver, "open/Plan.old", "open/~WRL0001.tmp")
		p.renames(saver, "open/~WRD0000.tmp", "open/Plan.old")
		p.removes(saver, "open/~WRL0001.tmp")
		time.Sleep(time.Hour)
		looks(t, p.d)
		expect(t, "the server", p.c.names(), []string{"Plan.old"})
		expect(t, "the file", p.c.has("open/Plan.old"), "edited")
		expect(t, "here", p.d.names(t, "open"), []string{"Plan.old"})
		p.c.with(func() {
			expect(t, "the versions before that", p.c.files["open/Plan.old"].older, []string{"the old plan"})
		})
		finish(t, p.d)
	})
}

// ever says whether a file on the server has something in it, or had it in a version before that.
func (c *cabinet) ever(data string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.files {
		if string(f.data) == data || slices.Contains(f.older, data) {
			return true
		}
	}
	return false
}

// TestABackupIsPutAwayWhileTheServerCannot is the same as TestABackupThatIsPutAway, and the server does not give the file its new name just
// then. The editor can save all the same.
func TestABackupIsPutAwayWhileTheServerCannot(t *testing.T) {
	for why, fails := range map[string]error{"offline": ErrOffline, "locked": ErrLocked, "denied": ErrDenied, "the name is taken": nil, "deleting is off": nil} {
		for _, first := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, written in place before %v", why, first), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := play(t, t.TempDir())
					p.renames(another, "open/Plan.txt", "open/Plan.old")
					if first {
						p.d.over(t, "open/Plan.old", "in place")
					}
					time.Sleep(10 * time.Second)
					p.c.with(func() {
						p.c.fail = func(what, _ string) error {
							if what == "move" || why == "offline" {
								return fails
							}
							return nil
						}
					})
					switch why {
					case "the name is taken":
						p.c.save("open/Plan.old", "of a colleague")
					case "deleting is off":
						p.d.AllowDeleting(nil)
					}
					p.writes(saver, "open/~WRD0000.tmp", "edited")
					began := time.Now()
					p.renames(saver, "open/Plan.old", "open/~WRL0001.tmp")
					p.renames(saver, "open/~WRD0000.tmp", "open/Plan.old")
					p.removes(saver, "open/~WRL0001.tmp")
					if took := time.Since(began); took > 5*time.Second {
						t.Errorf("the editor waited %v", took)
					}
					time.Sleep(2 * time.Minute)
					p.c.with(func() { p.c.fail = nil })
					p.d.AllowDeleting([]string{"open"})
					time.Sleep(2 * time.Hour)
					for _, data := range []string{"edited", "the old plan"} {
						if !p.c.ever(data) {
							t.Errorf("%q is not on the server: %q", data, p.c.names())
						}
					}
					finish(t, p.d)
				})
			})
		}
	}
}

// TestOpenWhileTheFolderIsClosed has a program only look at a file, which another one deletes to save it and a third one writes to. The folder
// is closed before anybody knows what becomes of the file, and opened again later. What the first one writes then is not lost.
func TestOpenWhileTheFolderIsClosed(t *testing.T) {
	const third = 9
	for range 10 {
		synctest.Test(t, func(t *testing.T) {
			p := play(t, t.TempDir())
			unsent := t.TempDir()
			f, _ := p.opens(saver, "open/Plan.txt")
			g, _ := p.opens(third, "open/Plan.txt")
			p.writes(another, "open/Report.txt", "a report")
			p.removes(another, "open/Plan.txt")
			p.overwrites(f, "written to the old one")
			o := p.d.out.Load()
			o.mu.Lock()
			o.open = nil
			o.mu.Unlock()
			for range 2 {
				if _, err := p.d.Rescue(unsent); err != nil {
					t.Error(err)
				}
				if err := p.d.Allow(nil, "", t.Logf); err != nil {
					t.Error(err)
				}
				p.d.AllowDeleting(nil)
			}
			expect(t, "what was written", len(keptIn(t, unsent, "written to the old one")), 1)
			time.Sleep(10 * time.Minute)
			if err := p.d.Allow([]string{"open"}, "", t.Logf); err != nil {
				t.Error(err)
			}
			p.d.AllowDeleting([]string{"open"})
			time.Sleep(time.Minute)
			expect(t, "the file", p.d.has(t, "open/Plan.txt"), "the old plan")
			p.overwrites(g, "of the third one")
			shut(t, g)
			f.Done()
			time.Sleep(time.Hour)
			if !p.c.ever("of the third one") {
				t.Errorf("it was saved without an error, and is nowhere: %q", p.c.names())
			}
			finish(t, p.d)
		})
	}
}

// TestAFolderOverAFileThatWaits gives a folder the name of one that somebody else has deleted, within the minute in which a file of that one
// has another name only here. Nothing of the folder is hidden because of that, and nothing is lost.
func TestAFolderOverAFileThatWaits(t *testing.T) {
	for _, name := range []string{"Plan.old", "~WRL0001.tmp"} {
		for _, written := range []bool{false, true} {
			for _, both := range []bool{false, true} {
				if name != "Plan.old" && both {
					continue
				}
				t.Run(fmt.Sprintf("%s, written in place %v, in both %v", name, written, both), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := &played{T: t, c: newCabinet()}
						p.c.folders["open/in"], p.c.folders["open/out"] = true, true
						p.c.save("open/in/Plan.txt", "plan of in")
						p.c.save("open/out/Plan.txt", "plan of out")
						p.start(t.TempDir())
						p.d.names(t, "open/in")
						p.d.names(t, "open/out")
						time.Sleep(fresh)
						p.renames(another, "open/out/Plan.txt", "open/out/"+name)
						if written && name == "Plan.old" {
							p.d.over(t, "open/out/Plan.old", "in place")
						}
						p.c.with(func() { delete(p.c.folders, "open/out"); delete(p.c.files, "open/out/Plan.txt") })
						p.d.names(t, "open")
						time.Sleep(time.Second)
						if both {
							p.renames(another, "open/in/Plan.txt", "open/in/Plan.old")
						}
						moves := func() error { return p.d.Rename(p.by(another), "open/in", "open/out", true) }
						if err := moves(); !errors.Is(err, ErrBusy) && !(looking() && errors.Is(err, ErrExists)) {
							// With the folder in view, the listing is some seconds old and has the folder still.
							t.Errorf("within the minute: %v", err)
						}
						// It is over by itself.
						time.Sleep(2 * time.Hour)
						p.d.names(t, "open")
						time.Sleep(fresh)
						if name != "Plan.old" {
							if err := moves(); err != nil {
								t.Errorf("two hours later: %v", err)
							} else {
								expect(t, "in it", p.d.has(t, "open/out/Plan.txt"), "plan of in")
							}
						}
						if !p.c.ever("plan of in") || written && name == "Plan.old" && !p.c.ever("in place") {
							t.Errorf("something is gone: %q", p.c.names())
						}
						finish(t, p.d)
					})
				})
			}
		}
	}
}

// TestToldOnceThatItIsNewer deletes a file that somebody else has saved since it was listed. Whoever was told so and tries again a moment
// later means that version, and is not told the same a second time.
func TestToldOnceThatItIsNewer(t *testing.T) {
	for _, before := range []time.Duration{2 * time.Second, 2 * time.Minute} {
		for _, looked := range []bool{false, true} {
			// With a slow answer to the request the new listing is here before it, and otherwise after it.
			for _, slow := range []time.Duration{0, time.Second} {
				t.Run(fmt.Sprintf("listed %v before, and again after that: %v, an answer after %v", before, looked, slow), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := play(t, t.TempDir())
						p.c.with(func() {
							p.c.arrives = func(what, _ string) {
								if what == "recycle" {
									time.Sleep(slow)
								}
							}
						})
						time.Sleep(before)
						p.c.save("open/Plan.txt", "of a colleague")
						del := func() error { return p.d.Remove(p.by(saver), "open/Plan.txt", nil) }
						cannot(t, "the first time", del(), ErrBusy)
						cannot(t, "at once again", del(), ErrBusy)
						time.Sleep(justNow - 2*time.Second)
						cannot(t, "too early", del(), ErrBusy)
						expect(t, "the bin", p.c.thrown(), []string{})
						time.Sleep(2 * time.Second)
						if looked {
							expect(t, "what is in it", p.d.has(t, "open/Plan.txt"), "of a colleague")
						}
						// Another one that nobody has heard of is as new as the first.
						p.c.save("open/Plan.txt", "once more of a colleague")
						cannot(t, "one more", del(), ErrBusy)
						time.Sleep(justNow)
						if err := del(); err != nil {
							t.Errorf("a moment later: %v", err)
						}
						expect(t, "the bin after that", p.c.thrown(), []string{"open/Plan.txt: once more of a colleague"})
						finish(t, p.d)
					})
				})
			}
		}
	}
}

// TestDownRightAfterTheLastWrite has a program keep a new file open until the drive sends what there is of it, write the rest, and close it.
// The first part is on its way still when the drive ends. It is no version that anybody wants, and the next start does not bring it back.
func TestDownRightAfterTheLastWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const at, first, all = "open/new.txt", "the first part", "the first part, and the rest"
		dir, again := t.TempDir(), t.TempDir()
		p := play(t, dir)
		p.c.with(func() { p.c.slow = time.Hour })
		f := create(t, p.d, at, first)
		if err := f.Flush(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(heldNew + time.Minute)
		if all := p.d.Changes(); len(all) != 1 || all[0].State != Sending {
			t.Fatalf("the first part is not on its way: %+v", all)
		}
		p.overwrites(f, all)
		f.Done()
		time.Sleep(time.Second)
		// The drive ends here, and the next one starts with what is on the disk.
		if err := os.CopyFS(again, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		q := &played{T: t, c: newCabinet()}
		q.start(again)
		time.Sleep(time.Hour)
		expect(t, "the server", q.c.names(), []string{"Plan.txt", "new.txt"})
		expect(t, "the file", q.c.has(at), all)
		finish(t, q.d)
		time.Sleep(3 * time.Hour)
		finish(t, p.d)
	})
}

// TestSentAndThenATemporaryName saves a file, waits until the server has it, and gives it a name that programs use for themselves. The server
// never hears of such a name. Then the drive starts anew, and the file is still there under it.
func TestSentAndThenATemporaryName(t *testing.T) {
	const at, tmp = "open/notes.txt", "open/notes.tmp"
	for how, one := range map[string]struct {
		does func(p *played)
		// want is what the temporary one has in it after the start, and there what the server has under the first name.
		want, there string
	}{
		"nothing else": {func(*played) {}, "my notes", "my notes"},
		"somebody deletes the one that is there again": {func(p *played) {
			// It stands for the old name until then.
			time.Sleep(aside + time.Minute)
			p.d.names(p.T, "open")
			p.removes(another, at)
		}, "my notes", "nothing"},
		"somebody deletes it on the web": {func(p *played) { time.Sleep(aside + time.Minute); p.c.remove(at) }, "my notes", "nothing"},
		"it gets its name back":          {func(p *played) { p.renames(saver, tmp, at) }, ErrNotFound.Error(), "my notes"},
		"it is deleted":                  {func(p *played) { p.removes(saver, tmp) }, ErrNotFound.Error(), "my notes"},
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				p := play(t, dir)
				looks(t, p.d)
				p.writes(saver, at, "my notes")
				time.Sleep(time.Minute)
				p.renames(saver, at, tmp)
				one.does(p)
				time.Sleep(20 * time.Minute)
				q := p.anew(dir)
				time.Sleep(time.Hour)
				expect(t, "the temporary one", q.d.has(t, tmp), one.want)
				expect(t, "the server", q.c.has(at), one.there)
				finish(t, q.d)
				time.Sleep(3 * time.Hour)
			})
		})
	}
}

// TestSentAndThenANameOfNumbers is the same with a name that Excel uses for a moment, and that people give a file too. It goes out under that
// when nobody else has done anything with it for a while.
func TestSentAndThenANameOfNumbers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		looks(t, p.d)
		p.writes(saver, "open/notes.txt", "my notes")
		time.Sleep(time.Minute)
		p.renames(saver, "open/notes.txt", "open/12345678")
		for range 3600 {
			// The service does that all the time.
			time.Sleep(2 * time.Second)
			p.d.Rest()
			if got := p.d.has(t, "open/12345678"); got != "my notes" {
				t.Fatalf("%v: %s", time.Now(), got)
			}
		}
		expect(t, "the server", p.c.has("open/12345678"), "my notes")
		finish(t, p.d)
		time.Sleep(3 * time.Hour)
	})
}
