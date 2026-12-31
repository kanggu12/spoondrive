package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// readBy has a program read a file.
func readBy(t *testing.T, d *Drive, p string, program int) string {
	t.Helper()
	f, err := d.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Done()
	buf := make([]byte, 4096)
	n, err := f.By(program).Shared().ReadAt(t.Context(), buf, 0)
	if !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return string(buf[:n])
}

func roundsOr(rounds int) int {
	if testing.Short() || runtime.GOOS == "windows" {
		// The disks of the runners with Windows take ten times as long to be sure of a file.
		rounds /= 4
	}
	if n, err := strconv.Atoi(os.Getenv("SPOONDRIVE_ROUNDS")); err == nil {
		rounds = n
	}
	return rounds
}

// One program here has an old version on the screen. Another one has read what somebody else saved since then, and has saved on top
// of it. The first one does not know of either.
func TestAnotherProgramWasFaster(t *testing.T) {
	const p = "open/Plan.txt"
	for _, wait := range []time.Duration{100 * time.Millisecond, time.Second, time.Minute, time.Hour} {
		for how := range ways {
			t.Run(fmt.Sprintf("%v later, %d", wait, how), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					d := desk(t, c, t.TempDir())
					was := readBy(t, d, p, 1)
					time.Sleep(time.Minute)
					c.save(p, "the old plan\ntheirs\n")
					time.Sleep(20 * time.Minute)
					if err := saves(t, d, p, readBy(t, d, p, 2)+"of the second\n", 0, 2); err != nil {
						t.Fatal(err)
					}
					time.Sleep(wait)
					d.Rest()
					if err := saves(t, d, p, was+"\nof the first\n", how, 1); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Hour)
					if got := c.has(p); got != "the old plan\ntheirs\nof the second\n" {
						t.Errorf("it has %q", got)
					}
					if !c.got(was + "\nof the first\n") {
						t.Errorf("what the first one saved is in none of %q", c.names())
					}
					finish(t, d)
				})
			})
		}
	}
}

// Somebody puts both versions together in the copy, which cannot be sent yet. Then the program that the copy is from saves the
// original once more.
func TestSomebodyWorksOnTheCopy(t *testing.T) {
	const p = "open/Plan.txt"
	for _, waits := range []bool{false, true} {
		t.Run(fmt.Sprintf("it waits %v", waits), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				was := readBy(t, d, p, 1)
				c.save(p, "theirs")
				if err := saves(t, d, p, was+", one", 0, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				beside := "open/" + c.names()[0]
				if waits {
					c.with(func() {
						c.fail = func(what, at string) error {
							if what == "put" && at == beside {
								return ErrLocked
							}
							return nil
						}
					})
				}
				readBy(t, d, beside, 2)
				if err := saves(t, d, beside, "both together", 0, 2); err != nil {
					t.Fatal(err)
				}
				if waits {
					time.Sleep(time.Minute)
				}
				if err := saves(t, d, p, was+", one, two", 0, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				c.with(func() { c.fail = nil })
				d.Retry()
				time.Sleep(time.Hour)
				for _, text := range []string{"theirs", "both together", was + ", one, two"} {
					if !c.some(func(data string) bool { return data == text }) {
						t.Errorf("%q is in none of %q", text, c.names())
					}
				}
				finish(t, d)
			})
		})
	}
}

// A program saves again and again after somebody else has changed the file. It gets one copy, and not one for each time.
func TestOneCopyForAProgram(t *testing.T) {
	const p = "open/Plan.txt"
	for how := range ways {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			text := readBy(t, d, p, 1)
			c.save(p, "theirs")
			for n := range 5 {
				text += fmt.Sprint(", ", n)
				if err := saves(t, d, p, text, how, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep([]time.Duration{time.Millisecond, time.Second, time.Minute, time.Hour}[n%4])
				d.Rest()
			}
			time.Sleep(time.Hour)
			if len(c.names()) != 2 || c.has(p) != "theirs" || !c.got(text) {
				t.Errorf("%d: there is %q, the first has %q, and the text is there: %v", how, c.names(), c.has(p), c.got(text))
			}
			finish(t, d)
		})
	}
}

// Something that was saved has a name for a program now, and its folder is closed. Nobody has it anywhere else.
func TestPutAsideAndClosed(t *testing.T) {
	for _, name := range []string{"open/Plan.txt", "open/New.txt"} {
		for _, ended := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the drive ended %v", name, ended), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
					d := desk(t, c, dir)
					c.with(func() { c.fail = silent })
					if name == "open/Plan.txt" {
						d.over(t, name, "saved")
					} else {
						d.make(t, name, "saved")
					}
					time.Sleep(time.Minute)
					d.move(t, name, name+"~")
					d.move(t, name+"~", "open/x.tmp")
					time.Sleep(time.Hour)
					if all := d.Changes(); len(all) != 1 || all[0].Path != "open/x.tmp" || all[0].State != Refused || all[0].Why == "" {
						t.Errorf("nobody hears that it stays here: %+v", all)
					}
					var saved []string
					var err error
					if ended {
						finish(t, d)
						if all, err := Unsent(dir, []string{"open"}); len(all) != 1 || err != nil {
							t.Errorf("nobody hears of it while the drive is down: %+v, %v", all, err)
						}
						saved, err = Rescue(dir, nil, to)
					} else {
						if err := d.Allow(nil, dir, t.Logf); err != nil {
							t.Fatal(err)
						}
						saved, err = d.Rescue(to)
						finish(t, d)
					}
					if err != nil || len(saved) != 1 {
						t.Fatalf("%q, %v", saved, err)
					}
					if data, err := os.ReadFile(saved[0]); string(data) != "saved" || err != nil {
						t.Errorf("%q, %v", data, err)
					}
				})
			})
		}
	}
}

// A program saves with a backup, and nothing of that is left when all of it has gone well.
func TestABackupIsNobodysWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.over(t, "open/Plan.txt", "first")
		time.Sleep(time.Minute)
		d.move(t, "open/Plan.txt", "open/Plan.txt~")
		d.make(t, "open/Plan.txt", "second")
		time.Sleep(time.Minute)
		if all := d.Changes(); len(all) != 1 || all[0].Path != "open/Plan.txt" {
			t.Errorf("%+v", all)
		}
		finish(t, d)
		if all, err := Unsent(dir, []string{"open"}); len(all) != 1 || err != nil {
			t.Errorf("%+v, %v", all, err)
		}
		if saved, err := Rescue(dir, nil, to); len(saved) != 1 || err != nil {
			t.Errorf("%q, %v", saved, err)
		}
	})
}

// The disk takes nothing for a moment, just when a program begins to write to a file that is whole. That program hears of it, and
// the file is as good as before.
func TestADiskThatIsFullForAMoment(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("everything can be written there")
	}
	for _, sent := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, dir := newCabinet(), t.TempDir()
			d := desk(t, c, dir)
			if !sent {
				c.with(func() { c.fail = silent })
			}
			d.over(t, "open/Plan.txt", "saved")
			time.Sleep(time.Minute)
			f, err := d.Open(t.Context(), "open/Plan.txt")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(t.Context(), []byte("X"), 0); err == nil {
				t.Error("the program does not hear of it")
			}
			_ = f.Flush()
			f.Done()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			c.with(func() { c.fail = nil })
			d.Retry()
			time.Sleep(time.Hour)
			if got := c.has("open/Plan.txt"); got != "saved" || len(d.Changes()) > 0 {
				t.Errorf("sent before %v: %q, %+v", sent, got, d.Changes())
			}
			c.save("open/Plan.txt", "theirs, a day later")
			time.Sleep(time.Hour)
			d.Rest()
			d.names(t, "open")
			time.Sleep(time.Minute)
			if got := d.has(t, "open/Plan.txt"); got != "theirs, a day later" {
				t.Errorf("sent before %v: here it is still %q", sent, got)
			}
			finish(t, d)
		})
	}
}

// The answers of the server do not fit together: something is in the way, and nothing is there. All of the file goes there each time,
// so it must not go on like that.
func TestAnswersThatDoNotFit(t *testing.T) {
	for _, folder := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			c.with(func() { c.folders["open/in"] = true })
			d := desk(t, c, t.TempDir())
			puts := 0
			c.with(func() {
				c.fail = func(what, p string) error {
					switch {
					case what == "put":
						puts++
						return ErrConflict
					case what == "stat" && (folder || p == "open/in/New.txt"):
						return ErrNotFound
					}
					return nil
				}
			})
			d.make(t, "open/in/New.txt", "mine")
			time.Sleep(time.Hour)
			synctest.Wait()
			all := d.Changes()
			at := slices.IndexFunc(all, func(c Change) bool { return c.Path == "open/in/New.txt" })
			if puts > 100 || at < 0 || all[at].Why == "" {
				t.Errorf("%d times in an hour, and people hear %+v", puts, all)
			}
			c.with(func() { c.fail = nil })
			d.Retry()
			time.Sleep(time.Hour)
			if got := c.has("open/in/New.txt"); got != "mine" {
				t.Errorf("then it is %q", got)
			}
			finish(t, d)
		})
	}
}

// The server gives the file another tag each time, just before a new version of it arrives. After a while the drive stops for longer.
// The version after that begins anew, and one more such answer is no reason to stop again.
func TestTheNextVersionBeginsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		readBy(t, d, p, 1)
		left := 1000
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "put" && left > 0 {
					left--
					c.files[p].version++
				}
				return nil
			}
		})
		if err := saves(t, d, p, "one", 0, 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(9 * time.Minute)
		if all := d.Changes(); len(all) != 1 || all[0].State != Refused {
			t.Fatalf("%+v", all)
		}
		c.with(func() { left = 1 })
		if err := saves(t, d, p, "two", 0, 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		if got := c.has(p); got != "two" {
			t.Errorf("it has %q, and %+v waits", got, d.Changes())
		}
		finish(t, d)
	})
}

// SharePoint gives a file another tag, and a program opens it and reads nothing. Nobody knows then that it is still the same, and the
// next one that saves must not go by it: the editor would find its own work beside the file.
func TestOpenedAndNotRead(t *testing.T) {
	for how := range 2 * ways {
		// The one that opens it is the one that saves, or another one.
		how, opens := how/2, 2+how%2
		t.Run(fmt.Sprint(how, opens), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/Plan.txt"
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				readBy(t, d, p, 1)
				if err := saves(t, d, p, "one", 1, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(15 * time.Minute)
				c.touch(p)
				time.Sleep(15 * time.Minute)
				d.names(t, "open")
				f, err := d.Open(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				f.By(opens).Shared().Begins(true)
				f.Done()
				if err := saves(t, d, p, "one, two", how, 3); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if err := saves(t, d, p, "one, two, three", 1, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if got := c.has(p); got != "one, two, three" || len(c.names()) != 1 {
					t.Errorf("it has %q, and there is %q", got, c.names())
				}
				finish(t, d)
			})
		})
	}
}

// A record goes to the disk while a program puts the file away and gives its name to a new one. The race detector sees whether both go by
// the same lock.
func TestRecordedWhileItIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p, backup, next = "open/Plan.txt", "open/Plan.txt~", "open/Plan.tmp"
		d := desk(t, newCabinet(), t.TempDir())
		o, ctx := d.out.Load(), By(t.Context(), 1)
		for i := range 40 {
			if err := saves(t, d, p, fmt.Sprint("one ", i), 0, 1); err != nil {
				t.Fatal(err)
			}
			if err := saves(t, d, next, fmt.Sprint("two ", i), 0, 1); err != nil {
				t.Fatal(err)
			}
			o.mu.Lock()
			one := o.at(p)
			o.mu.Unlock()
			var done atomic.Bool
			var both sync.WaitGroup
			both.Go(func() {
				// No more than these: time stands still in this test while something runs, and Windows can make the other one wait.
				for range 2000 {
					if done.Load() {
						return
					}
					if err := o.noteAll(one, ""); err != nil {
						t.Error(err)
						return
					}
				}
			})
			err := errors.Join(d.Rename(ctx, p, backup, true), d.Rename(ctx, next, p, true))
			done.Store(true)
			both.Wait()
			if err != nil {
				t.Fatal(err)
			}
		}
		finish(t, d)
	})
}

// Somebody else empties a file that a program here has read. Another one opens it and saves: it has seen that there is nothing in it, and no
// system asks a drive for what is in an empty file.
func TestOpenedAndEmpty(t *testing.T) {
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/Plan.txt"
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				readBy(t, d, p, 1)
				c.save(p, "")
				time.Sleep(15 * time.Minute)
				d.names(t, "open")
				f, err := d.Open(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				f.By(2).Shared().Begins(true)
				f.Done()
				if err := saves(t, d, p, "a line", how, 2); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if got := c.has(p); got != "a line" || len(c.names()) != 1 {
					t.Errorf("it has %q, and there is %q", got, c.names())
				}
				finish(t, d)
			})
		})
	}
}

// A file gets another name while it is on its way, and the server does not take it at the place that it had. The new place has not said
// anything yet.
func TestTheOldPlaceRefusesIt(t *testing.T) {
	for _, why := range []error{ErrRefused, ErrLocked, ErrConflict} {
		t.Run(why.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				c.slow = 10 * time.Second
				c.fail = func(what, p string) error {
					if what == "put" && p == "open/Plan.txt" {
						return why
					}
					return nil
				}
				d := desk(t, c, t.TempDir())
				d.over(t, "open/Plan.txt", "mine")
				time.Sleep(3 * time.Second)
				d.move(t, "open/Plan.txt", "open/Plan.txt~")
				d.move(t, "open/Plan.txt~", "open/New.txt")
				time.Sleep(30 * time.Second)
				if got := c.has("open/New.txt"); got != "mine" {
					t.Errorf("it has %q, and %+v waits", got, d.Changes())
				}
				finish(t, d)
			})
		})
	}
}

// Files on the server can have names that programs use too. What is changed in them goes out, also after a restart.
func TestSuchANameOnTheServer(t *testing.T) {
	for _, name := range []string{"open/00012345", "open/Data.tmp"} {
		synctest.Test(t, func(t *testing.T) {
			c, dir := newCabinet(), t.TempDir()
			c.save(name, "what is there")
			d := desk(t, c, dir)
			c.with(func() { c.fail = silent })
			readBy(t, d, name, 1)
			d.over(t, name, "saved here")
			time.Sleep(time.Minute)
			finish(t, d)
			c.with(func() { c.fail = nil })
			d = desk(t, c, dir)
			time.Sleep(time.Hour)
			if got := c.has(name); got != "saved here" || len(c.names()) != 2 {
				t.Errorf("%s: %q in %q, and %+v", name, got, c.names(), d.Changes())
			}
			finish(t, d)
		})
	}
}

// A new file with a name like those of Excel is somebody's when it stays. Until then people see that it waits, and whoever asks for
// it to be sent gets that.
func TestANumberForAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.make(t, "open/00012345", "a number")
		time.Sleep(time.Second)
		if all := d.Changes(); len(all) != 1 || all[0].Why == "" || all[0].State != Waiting {
			t.Errorf("%+v", all)
		}
		began := time.Now()
		if left := d.Settle(t.Context()); left != 0 || c.has("open/00012345") != "a number" {
			t.Errorf("%d are left, and the server has %q", left, c.names())
		}
		if took := time.Since(began); took < aside/2 || took > 2*aside {
			t.Errorf("it took %v", took)
		}
		finish(t, d)
	})
}

// A file could not be taken out of a folder that was closed. Whoever asks for everything to be sent does not wait for it.
func TestWhatIsLeftInAClosedFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.make(t, "open/New.txt", "saved")
		time.Sleep(time.Minute)
		if err := d.Allow(nil, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		if left := d.Settle(t.Context()); left != 1 || time.Since(began) > time.Minute {
			t.Errorf("%d are left after %v", left, time.Since(began))
		}
		if all := d.Changes(); len(all) != 1 || all[0].Why != ErrClosed.Error() {
			t.Errorf("%+v", all)
		}
		finish(t, d)
	})
}

// Two programs have old versions open, and write to them in the same second.
func TestTwoCopiesInOneSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		var open []*File
		for n := range 2 {
			f, err := d.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			open = append(open, f.By(n+1).Shared())
			c.save(p, fmt.Sprint("theirs ", n))
			time.Sleep(20 * time.Minute)
			d.names(t, "open")
			time.Sleep(time.Second)
		}
		if err := saves(t, d, p, "of 3", 0, 3); err != nil {
			t.Fatal(err)
		}
		for n, f := range open {
			if err := f.Truncate(t.Context(), 0); err != nil {
				t.Fatal(err)
			}
			put(t, f, fmt.Sprint("of ", n+1))
			shut(t, f)
		}
		time.Sleep(time.Hour)
		for _, text := range []string{"of 1", "of 2", "of 3"} {
			if !c.got(text) {
				t.Errorf("%q did not go out: there is %q, and %+v waits", text, c.names(), d.Changes())
			}
		}
		finish(t, d)
	})
}

// The first write to a file has to get it from the server, and meanwhile another program puts it out of the way.
func TestPutAsideWhileItIsFetched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		f.By(1).Shared()
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "read" {
					time.Sleep(10 * time.Second)
				}
				return nil
			}
		})
		done := make(chan error)
		go func() {
			_, err := f.WriteAt(t.Context(), []byte(" and more"), int64(len("the old plan")))
			err = errors.Join(err, f.Flush())
			f.Done()
			done <- err
		}()
		time.Sleep(time.Second)
		d.move(t, p, p+"~")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		c.with(func() { c.fail = nil })
		time.Sleep(time.Hour)
		if got := d.has(t, p+"~"); got != "the old plan and more" {
			t.Errorf("%q has %q", d.names(t, "open"), got)
		}
		finish(t, d)
	})
}

// A program has a file open under the name that it had for a moment, and writes to it when it has its own again.
func TestWritingToAFileThatWasPutBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.move(t, p, "open/x.tmp")
		f, err := d.Open(t.Context(), "open/x.tmp")
		if err != nil {
			t.Fatal(err)
		}
		f.By(1).Shared()
		d.move(t, "open/x.tmp", p)
		time.Sleep(time.Minute)
		if len(d.Changes()) > 0 {
			t.Errorf("nothing has changed yet: %+v", d.Changes())
		}
		if _, err := f.WriteAt(t.Context(), []byte(" and more"), int64(len("the old plan"))); err != nil {
			t.Fatal(err)
		}
		shut(t, f)
		if got := d.has(t, p); got != "the old plan and more" {
			t.Errorf("here it is %q", got)
		}
		time.Sleep(time.Hour)
		if got := c.has(p); got != "the old plan and more" || len(c.names()) != 1 {
			t.Errorf("%q has %q", c.names(), got)
		}
		finish(t, d)
	})
}

// A program has an old version on the screen, opens the new one, writes all of its text to it from the start, and cuts off the rest.
func TestWrittenFirstAndCutLater(t *testing.T) {
	const p = "open/Plan.txt"
	for _, another := range []bool{false, true} {
		t.Run(fmt.Sprintf("another program was there %v", another), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				text := readBy(t, d, p, 1) + ", mine"
				theirs := "what somebody else worked on all morning"
				c.save(p, theirs)
				time.Sleep(time.Hour)
				d.names(t, "open")
				time.Sleep(time.Second)
				if another {
					theirs = readBy(t, d, p, 2) + ", and more"
					if err := saves(t, d, p, theirs, 0, 2); err != nil {
						t.Fatal(err)
					}
				}
				if err := saves(t, d, p, text, 3, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				if c.has(p) != theirs || !c.got(text) {
					t.Errorf("%q has %q, and the text is there: %v", c.names(), c.has(p), c.got(text))
				}
				finish(t, d)
			})
		})
	}
}

// One that only adds something at the end keeps all that is there, whoever wrote it. So it goes into the file itself.
func TestSomethingAtTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Log.txt"
		c := newCabinet()
		c.save(p, "one\n")
		d := desk(t, c, t.TempDir())
		readBy(t, d, p, 1)
		c.save(p, "one\ntheirs\n")
		time.Sleep(time.Hour)
		d.names(t, "open")
		time.Sleep(time.Second)
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.By(1).Shared().WriteAt(t.Context(), []byte("mine\n"), f.Entry().Size); err != nil {
			t.Fatal(err)
		}
		shut(t, f)
		time.Sleep(time.Hour)
		if got := c.has(p); got != "one\ntheirs\nmine\n" || len(c.names()) != 2 {
			t.Errorf("%q has %q", c.names(), got)
		}
		finish(t, d)
	})
}

// The server gives a file another tag after it was read, and the drive starts anew before what was saved here goes out.
func TestANewTagAndAnotherStart(t *testing.T) {
	const p = "open/Plan.txt"
	for how := range ways {
		synctest.Test(t, func(t *testing.T) {
			c, dir := newCabinet(), t.TempDir()
			d := desk(t, c, dir)
			text := readBy(t, d, p, 1) + ", mine"
			time.Sleep(time.Second)
			c.touch(p)
			c.with(func() { c.fail = silent })
			if err := saves(t, d, p, text, how, 1); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			finish(t, d)
			c.with(func() { c.fail = nil })
			d = desk(t, c, dir)
			time.Sleep(time.Hour)
			if len(c.names()) != 1 || c.has(p) != text {
				t.Errorf("%d: nobody else changed it, and there is %q with %q", how, c.names(), c.has(p))
			}
			finish(t, d)
		})
	}
}

// Something reads a file every few seconds, each time as another process, and something else reads all files. The drive does not
// remember all of them, and does not forget the editor that still runs.
func TestProgramsThatEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		o := d.out.Load()
		o.runs = func(program int) bool { return program == 1 }
		was := readBy(t, d, p, 1)
		for i := range 5000 {
			readBy(t, d, p, 1000+i)
			time.Sleep(5 * time.Second)
		}
		n := 0
		o.mu.Lock()
		for _, v := range o.views[p] {
			n += len(v.by)
		}
		o.mu.Unlock()
		if n > 2*mostPrograms {
			t.Errorf("%d programs are remembered", n)
		}
		c.save(p, "theirs")
		time.Sleep(time.Hour)
		d.names(t, "open")
		time.Sleep(time.Second)
		readBy(t, d, p, 9000)
		if err := saves(t, d, p, was+", mine", 1, 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if c.has(p) != "theirs" || !c.got(was+", mine") {
			t.Errorf("the editor is forgotten: %q has %q", c.names(), c.has(p))
		}
		for i := range 3 * mostViews {
			f := d.OpenAt(fmt.Sprintf("open/%d.txt", i), Entry{Size: 1, Modified: time.Now(), ETag: "x"}, new(Seen))
			f.By(2 + i%2).Shared()
			f.looked()
			f.Done()
		}
		readBy(t, d, p, 1)
		d.Rest()
		o.mu.Lock()
		if n := len(o.views); n > mostViews || o.views[p] == nil {
			t.Errorf("%d files are remembered, and that of the editor is one: %v", n, o.views[p] != nil)
		}
		o.mu.Unlock()
		finish(t, d)
	})
}

// TestNobodyElseIsThere has several programs here read and save the same files in all ways, while the server gives them other tags,
// answers get lost, and the drive crashes or the computer goes off. Nobody else changes anything, so there is never a reason for a copy.
func TestNobodyElseIsThere(t *testing.T) {
	for seed := range roundsOr(80) {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { alone(t, seed) })
		})
	}
}

func alone(t *testing.T, seed int) {
	r, dice := rand.New(rand.NewPCG(uint64(seed), 31)), rand.New(rand.NewPCG(uint64(seed), 32))
	c, dir, store := newCabinet(), t.TempDir(), t.TempDir()
	c.slow = time.Duration(r.IntN(3000)) * time.Millisecond
	faults, ends, touches := seed%4 > 0, seed%3 > 0, seed%5 > 0
	c.fail = func(what, _ string) error {
		if faults && what != "list" && dice.IntN(8) == 0 {
			return []error{ErrOffline, ErrSignedOut, ErrLocked}[dice.IntN(3)]
		}
		return nil
	}
	c.lose = func(string, string) bool { return faults && dice.IntN(6) == 0 }
	names, last := []string{"open/a.txt", "open/b.docx", "open/c.txt"}, map[string]string{}
	in := func(p, line string) string {
		if strings.HasSuffix(p, ".docx") {
			return linked("the same", "https://example.com/"+line)
		}
		return line
	}
	for _, p := range names {
		last[p] = in(p, "begin")
		c.save(p, last[p])
	}
	start := func() *Drive {
		copies, err := OpenCopies(store, 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d := New(c, NewMemory(1<<24), copies, "x")
		if seed%2 > 0 {
			// Only the drive has crashed, and the programs go on.
			d.began = func(int) string { return "long ago" }
		}
		if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := start()
	var log []string
	note := func(format string, args ...any) {
		log = append(log, time.Now().Format("15:04:05.0 ")+fmt.Sprintf(format, args...))
	}
	open := map[int]*File{}
	leave := func(who int) {
		if f := open[who]; f != nil {
			f.Done()
			delete(open, who)
		}
	}
	for n := range 60 {
		pause := []time.Duration{100 * time.Millisecond, 2500 * time.Millisecond, 40 * time.Second, 15 * time.Minute}[r.IntN(4)]
		if time.Sleep(pause); pause > between && seed%2 > 0 {
			// The service does that every two seconds.
			d.Rest()
		}
		number := r.IntN(len(names))
		p, who := names[number], number*3+r.IntN(3)+1
		switch what := r.IntN(12); {
		case what < 3:
			leave(who)
			f, err := d.Open(t.Context(), p)
			if err != nil {
				continue
			}
			if _, err := f.By(who).Shared().ReadAt(t.Context(), make([]byte, 1<<16), 0); !errors.Is(err, io.EOF) || r.IntN(2) == 0 {
				f.Done()
			} else {
				open[who] = f
			}
			note("%s is read by %d, and stays open: %v", p, who, open[who] != nil)
		case what < 8:
			line, how := fmt.Sprint("line-", n), r.IntN(ways)
			if err := saves(t, d, p, in(p, line), how, who); err != nil {
				note("%s is not saved by %d, %d: %v", p, who, how, err)
				continue
			}
			last[p] = in(p, line)
			note("%s is saved by %d, %d: %s", p, who, how, line)
		case what == 8 && touches:
			c.touch(p)
			note("%s has a new tag", p)
		case what == 9:
			d.Rest()
		case what > 9 && ends && r.IntN(2) == 0:
			// The disk is as it was in that moment. What was on its way arrives all the same, or does not.
			after, arrives := copiedTo(t, dir), r.IntN(2) == 0
			was := c.fail
			if !arrives {
				c.with(func() { c.fail = silent })
			}
			for _, who := range slices.Sorted(maps.Keys(open)) {
				leave(who)
			}
			finish(t, d)
			c.with(func() { c.fail = was })
			dir = after
			d = start()
			note("the end came without a warning, and what was under way arrives: %v", arrives)
		}
	}
	for _, who := range slices.Sorted(maps.Keys(open)) {
		leave(who)
	}
	c.with(func() { c.fail, c.lose = nil, nil })
	d.Retry()
	time.Sleep(time.Hour)
	if all := d.Changes(); len(all) != 0 {
		t.Errorf("seed %d: %+v did not go out", seed, all)
	}
	// Plan.txt is there from the beginning.
	if all := c.names(); len(all) != len(names)+1 {
		t.Errorf("seed %d: nobody else was there, and there is %q", seed, all)
	}
	for _, p := range names {
		got, want := c.has(p), last[p]
		if strings.HasSuffix(p, ".docx") {
			// The server adds something to these.
			got, want = part(got, linksOf), part(want, linksOf)
		}
		if got != want {
			t.Errorf("seed %d: %s is not the last one that was saved: %.100q", seed, p, got)
		}
	}
	d.Rest()
	finish(t, d)
	if t.Failed() {
		t.Log("\n" + strings.Join(log, "\n"))
	}
}

// TestManyAtOnce has programs do everything at the same time, for races and for locks that wait for each other. At the end all is
// sent, and nothing is left on the disk that nobody knows.
func TestManyAtOnce(t *testing.T) {
	for seed := range min(roundsOr(40), 400) {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { programsAtOnce(t, seed) })
		})
	}
}

func programsAtOnce(t *testing.T, seed int) {
	c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
	c.slow = time.Duration(seed%7) * 300 * time.Millisecond
	var rolling sync.Mutex
	dice := rand.New(rand.NewPCG(uint64(seed), 41))
	roll := func(n int) int {
		rolling.Lock()
		defer rolling.Unlock()
		return dice.IntN(n)
	}
	c.fail = func(string, string) error {
		if roll(10) == 0 {
			return []error{ErrOffline, ErrSignedOut, ErrLocked}[roll(3)]
		}
		return nil
	}
	c.lose = func(string, string) bool { return roll(10) == 0 }
	names := []string{"open/a.txt", "open/b.txt", "open/00012345", "open/in/c.txt"}
	c.with(func() { c.folders["open/in"] = true })
	for _, p := range names[:2] {
		c.save(p, "begin")
	}
	d := New(still{c}, NewMemory(1<<20), nil, "x")
	c.with(func() { c.open = []string{"open"} })
	if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for who := 1; who <= 8; who++ {
		all.Go(func() {
			r := rand.New(rand.NewPCG(uint64(seed), uint64(100+who)))
			ctx := By(t.Context(), who)
			var kept []*File
			for n := range 40 {
				time.Sleep(time.Duration(r.IntN(2000)) * time.Millisecond)
				p := names[r.IntN(len(names))]
				// Much of this is refused, and that is as it should be.
				switch what := r.IntN(12); {
				case what < 3:
					f, err := d.Create(ctx, p, false)
					if err != nil {
						continue
					}
					_, _ = f.Shared().ReadAt(ctx, make([]byte, 100), 0)
					if r.IntN(2) == 0 {
						_, _ = f.WriteAt(ctx, fmt.Appendf(nil, "%d-%d ", who, n), int64(r.IntN(10)))
					}
					if r.IntN(2) == 0 {
						kept = append(kept, f)
						continue
					}
					_ = f.Flush()
					f.Done()
				case what < 5 && len(kept) > 0:
					f := kept[0]
					kept = kept[1:]
					_ = f.Truncate(ctx, int64(r.IntN(3)))
					_, _ = f.WriteAt(ctx, []byte("old"), 0)
					_ = f.Sync()
					f.Done()
				case what < 8:
					fresh, old := fmt.Sprintf("open/%d.tmp", who), fmt.Sprintf("open/%d.old.tmp", who)
					f, err := d.Create(ctx, fresh, false)
					if err != nil {
						continue
					}
					_ = f.Truncate(ctx, 0)
					_, _ = f.WriteAt(ctx, fmt.Append(nil, "new ", who, n), 0)
					_ = f.Flush()
					f.Done()
					if r.IntN(2) == 0 {
						_ = d.Rename(ctx, p, old, true)
					}
					_ = d.Rename(ctx, fresh, p, true)
					_ = d.Remove(ctx, old, nil)
				case what == 8 && who == 1:
					// Somebody closes the folder, and opens it again.
					_ = d.Allow(nil, dir, t.Logf)
					_, _ = d.Rescue(to)
					_ = d.Allow([]string{"open"}, dir, t.Logf)
				case what == 8:
					c.with(func() {
						if c.folders[parent(p)] {
							c.store(p, fmt.Append(nil, "theirs ", n))
						}
					})
				case what == 9:
					_, _ = d.List(ctx, "open")
					d.Changes()
					d.Rest()
				case what == 10:
					c.with(func() {
						if f := c.files[p]; f != nil {
							f.version++
						}
					})
				case who == 2:
					// Somebody elsewhere deletes a folder.
					c.with(func() {
						delete(c.folders, "open/in")
						maps.DeleteFunc(c.files, func(p string, _ *paper) bool { return strings.HasPrefix(p, "open/in/") })
					})
				default:
					if e, err := d.Lookup(ctx, p); err == nil {
						d.Now(p, e)
						d.SetTime(p, e, time.Now())
					}
				}
			}
			for _, f := range kept {
				f.Done()
			}
		})
	}
	all.Wait()
	c.with(func() { c.fail, c.lose = nil, nil })
	d.Retry()
	time.Sleep(20 * time.Minute)
	// Then it is quiet.
	asked := 0
	c.with(func() { c.fail = func(string, string) error { asked++; return nil } })
	time.Sleep(time.Hour)
	synctest.Wait()
	c.with(func() { c.fail = nil })
	waits := slices.DeleteFunc(d.Changes(), func(c Change) bool {
		// Its program heard that the drive did not get the rest of it.
		return c.State == Refused && strings.HasPrefix(c.Why, errHole.Error())
	})
	if len(waits) > 0 || asked > 20 {
		t.Errorf("seed %d: the server was asked %d times in an hour, and %+v waits", seed, asked, waits)
	}
	d.Rest()
	synctest.Wait()
	ours := 0
	o := d.out.Load()
	o.mu.Lock()
	for _, in := range o.in {
		ours += len(in)
	}
	o.mu.Unlock()
	if on := left(t, dir); len(on) > 2*ours {
		t.Errorf("seed %d: %d files are here, and on the disk is %q", seed, ours, on)
	}
	finish(t, d)
}

// still does not mind when a folder is closed while something is on its way there.
type still struct{ *cabinet }

func (still) Allow([]string) {}

// A program writes a new file, puts it out of the way before it went out, and writes it once more. Somebody elsewhere has made one
// with that name a moment before, which nobody here has seen.
func TestANewFileThatIsPutAside(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/New.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.names(t, "open")
		c.with(func() { c.store(p, []byte("theirs")) })
		// The listing is a little old, so it is used once more while the next one is on its way. That one has the file.
		time.Sleep(40 * time.Second)
		if err := saves(t, d, p, "one", 0, 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if err := saves(t, d, p, "two", 2, 1); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if c.has(p) != "theirs" || !c.got("two") {
			t.Errorf("it has %q, and there is %q", c.has(p), c.names())
		}
		finish(t, d)
	})
}

// The second program has the file as the first one saved it, which nobody has sent yet. Then the first one saves it once more, and it
// goes beside the file because of somebody elsewhere. What the second one saves now does not go by the version from there.
func TestReadBeforeItWasReplaced(t *testing.T) {
	for _, how := range []int{1, 2, 4, 5} {
		synctest.Test(t, func(t *testing.T) {
			const p = "open/Plan.txt"
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			readBy(t, d, p, 1)
			c.save(p, "theirs")
			time.Sleep(20 * time.Minute)
			d.names(t, "open")
			time.Sleep(time.Second)
			readBy(t, d, p, 2)
			if err := saves(t, d, p, "one", 0, 1); err != nil {
				t.Fatal(err)
			}
			if got := readBy(t, d, p, 2); got != "one" {
				t.Fatalf("it reads %q", got)
			}
			if err := saves(t, d, p, "one, two", how, 1); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			if err := saves(t, d, p, "one, of the second", 0, 2); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			if c.has(p) != "theirs" || !c.got("one, of the second") {
				t.Errorf("%d: it has %q, and there is %q", how, c.has(p), c.names())
			}
			finish(t, d)
		})
	}
}

// Two versions turn out to be the same one. A copy beside the file is for those who made it, and what others save does not take its
// place.
func TestTheCopyOfAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		d := desk(t, newCabinet(), t.TempDir())
		defer finish(t, d)
		o := d.out.Load()
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, others := range []map[int]int{nil, {1: 0}, {2: 0}, {1: 0, 2: 1}} {
			for from, to := range map[string]string{"a": "b", "b": "a"} {
				o.views[p] = []*view{
					{Entry: Entry{ETag: "a"}, by: map[int]int{1: 0}, left: time.Now(), beside: "open/copy.txt", copy: &target{}},
					{Entry: Entry{ETag: "b"}, by: maps.Clone(others), left: time.Now(), users: others[2]},
				}
				o.called(p, from, Entry{ETag: to}, "")
				_, another := others[2]
				if all := o.views[p]; len(all) != 1 || all[0].ETag != to || (all[0].beside == "") != another || (all[0].copy == nil) != another {
					t.Errorf("%v, %s: %+v", others, to, all)
				}
			}
		}
		delete(o.views, p)
	})
}

// The server gives a file another tag, and two programs save it a moment after each other. One has it under the old tag, and one under
// the new one.
func TestOnlyTheTagIsAnother(t *testing.T) {
	for how := range ways {
		synctest.Test(t, func(t *testing.T) {
			const p = "open/Plan.txt"
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			readBy(t, d, p, 1)
			c.touch(p)
			time.Sleep(20 * time.Minute)
			d.names(t, "open")
			time.Sleep(time.Second)
			readBy(t, d, p, 2)
			for program := 1; program <= 2; program++ {
				if err := saves(t, d, p, fmt.Sprint("of ", program), how, program); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(time.Hour)
			if c.has(p) != "of 2" || len(c.names()) != 1 {
				t.Errorf("%d: it has %q, and there is %q", how, c.has(p), c.names())
			}
			finish(t, d)
		})
	}
}

// A program cannot write all of a file, because the rest of it does not come from the server.
func TestAFileWithAHole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Plan.txt"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		var heard []Trouble
		d.Trouble = func(t Trouble) { heard = append(heard, t) }
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		// This one has it here, and the old contents are still on the server only.
		d.move(t, p, "open/x.tmp")
		d.move(t, "open/x.tmp", p)
		c.with(func() { c.fail = func(string, string) error { return ErrSignedOut } })
		f = f.By(1).Shared()
		if err := f.Truncate(t.Context(), 3); !errors.Is(err, ErrSignedOut) {
			t.Fatalf("the program hears %v", err)
		}
		c.with(func() { c.fail = nil })
		put(t, f, "xx")
		if err := f.Flush(); !errors.Is(err, ErrSignedOut) {
			t.Errorf("the program hears %v when it closes the file", err)
		}
		f.Done()
		time.Sleep(time.Hour)
		all := d.Changes()
		if len(all) != 1 || all[0].State != Refused || !strings.HasPrefix(all[0].Why, "not all of it") || len(heard) != 1 || !heard[0].Hole {
			t.Errorf("%+v, %+v", all, heard)
		}
		if got := c.has(p); got != "the old plan" {
			t.Errorf("the server has %q", got)
		}
		d.over(t, p, "whole")
		time.Sleep(time.Hour)
		if got := c.has(p); got != "whole" || len(d.Changes()) != 0 {
			t.Errorf("the server has %q, and %+v waits", got, d.Changes())
		}
		finish(t, d)
	})
}

// Somebody elsewhere saves a file, and a second program here goes on from that. The first one still has the version before on the
// screen, and puts the file out of the way for its own. That it moved the file does not say that it has read it.
func TestPutAsideByWhoHasAnOldVersion(t *testing.T) {
	const p = "open/Plan.txt"
	for _, how := range []int{2, 4, 5} {
		for _, wait := range []time.Duration{100 * time.Millisecond, time.Minute, 5 * time.Minute, time.Hour} {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				text := readBy(t, d, p, 1)
				c.save(p, "theirs")
				time.Sleep(20 * time.Minute)
				d.names(t, "open")
				time.Sleep(time.Second)
				if err := saves(t, d, p, readBy(t, d, p, 2)+", of the second", 0, 2); err != nil {
					t.Fatal(err)
				}
				time.Sleep(wait)
				d.Rest()
				for n := range 2 {
					text += fmt.Sprint(", ", n)
					if err := saves(t, d, p, text, how, 1); err != nil {
						t.Fatal(err)
					}
					time.Sleep(3 * time.Minute)
				}
				time.Sleep(time.Hour)
				if c.has(p) != "theirs, of the second" || len(c.names()) != 2 || !c.some(func(s string) bool { return s == text }) {
					t.Errorf("%d after %v: it has %q, and there is %q", how, wait, c.has(p), c.names())
				}
				finish(t, d)
			})
		}
	}
}

// A program that keeps its backup saves twice. The first backup is what another program here saved a moment before, which the server
// does not have yet, and nobody has read.
func TestABackupThatIsTheOnlyOne(t *testing.T) {
	const p = "open/Plan.txt"
	for _, program := range []int{0, 1} {
		for _, offline := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d := desk(t, c, t.TempDir())
				text := readBy(t, d, p, 1)
				c.save(p, "theirs")
				time.Sleep(20 * time.Minute)
				d.names(t, "open")
				time.Sleep(time.Second)
				readBy(t, d, p, 2)
				if offline {
					c.with(func() { c.fail = silent })
				}
				if err := saves(t, d, p, "theirs, of the second", 0, 2); err != nil {
					t.Fatal(err)
				}
				time.Sleep(100 * time.Millisecond)
				for n := range 2 {
					text += fmt.Sprint(", ", n)
					d.make(t, "open/x.tmp", "")
					if err := saves(t, d, "open/x.tmp", text, 0, 1); err != nil {
						t.Fatal(err)
					}
					// Windows does not say who does this, and Linux does.
					ctx := By(t.Context(), program)
					if err := errors.Join(d.Rename(ctx, p, p+"~", true), d.Rename(ctx, "open/x.tmp", p, true)); err != nil {
						t.Fatal(err)
					}
					time.Sleep(3 * time.Minute)
				}
				c.with(func() { c.fail = nil })
				d.Retry()
				time.Sleep(time.Hour)
				for _, want := range []string{"theirs, of the second", text} {
					if !c.some(func(s string) bool { return s == want }) {
						t.Errorf("by %d, offline %v: %q is not there, but %q", program, offline, want, c.names())
					}
				}
				if all := d.Changes(); len(all) != 0 {
					t.Errorf("%+v waits", all)
				}
				finish(t, d)
			})
		}
	}
}

// A file is on its way, and gets another name twice. It would be on its way twice, and the first one to arrive would let the program
// write to what the second one still reads.
func TestOnItsWayOnce(t *testing.T) {
	const old, fresh = "AAAAAAAAAAAA", "BBBBBBBBBBBB"
	for wait := range 16 {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			c.slow = 10 * time.Second
			d := desk(t, c, t.TempDir())
			d.over(t, "open/Plan.txt", old)
			time.Sleep(3 * time.Second)
			d.move(t, "open/Plan.txt", "open/Plan.txt~")
			time.Sleep(time.Second)
			d.move(t, "open/Plan.txt~", "open/New.txt")
			time.Sleep(time.Duration(wait) * time.Second)
			d.over(t, "open/New.txt", fresh)
			time.Sleep(time.Hour)
			if got := c.has("open/New.txt"); got != fresh || len(d.Changes()) != 0 {
				t.Errorf("after %d seconds: it has %q, and %+v waits", wait, got, d.Changes())
			}
			if n := len(slices.DeleteFunc(c.changes(), func(one string) bool { return one != "put open/New.txt" })); n > 2 {
				t.Errorf("after %d seconds: it went out %d times", wait, n)
			}
			finish(t, d)
		})
	}
	// The same with a program that goes on writing to what it has saved beside the file.
	for wait := range 16 {
		synctest.Test(t, func(t *testing.T) {
			const p = "open/Plan.txt"
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			readBy(t, d, p, 1)
			c.save(p, "theirs")
			time.Sleep(20 * time.Minute)
			d.names(t, "open")
			time.Sleep(time.Second)
			readBy(t, d, p, 2)
			if err := saves(t, d, p, "theirs, of the second", 0, 2); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			c.with(func() { c.slow = 10 * time.Second })
			f, err := d.Create(By(t.Context(), 1), "open/x.tmp", false)
			if err != nil {
				t.Fatal(err)
			}
			put(t, f.Shared(), old)
			if err := f.Flush(); err != nil {
				t.Fatal(err)
			}
			d.move(t, p, "open/old.tmp")
			d.move(t, "open/x.tmp", p)
			time.Sleep(4 * time.Second)
			d.delete(t, "open/old.tmp")
			time.Sleep(time.Duration(wait) * time.Second)
			put(t, f, fresh)
			shut(t, f)
			time.Sleep(time.Hour)
			if c.has(p) != "theirs, of the second" || !c.some(func(s string) bool { return s == fresh }) || len(d.Changes()) != 0 {
				t.Errorf("after %d seconds: it has %q, and there is %q, and %+v waits", wait, c.has(p), c.names(), d.Changes())
			}
			finish(t, d)
		})
	}
}

// pieces is a server that breaks off every file on its way, until somebody says that it does not.
type pieces struct {
	*cabinet
	breaks bool
	// said are the names of the uploads that somebody wanted to go on with, by the path.
	said map[string]string
}

func (c *pieces) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	var breaks bool
	c.with(func() {
		c.said[p], breaks = part.ID, c.breaks
	})
	if breaks {
		*part = Part{ID: "of " + p, Tag: base, Sent: size / 2}
		keep()
		return "", ErrOffline
	}
	return c.cabinet.Put(ctx, p, content, size, base, part, keep)
}

// Half of a file is on the server when a program gives it another name. There it begins from the start, also after a restart.
func TestPartsBelongToOnePlace(t *testing.T) {
	for _, moved := range []bool{false, true} {
		for _, ended := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				c, dir := &pieces{cabinet: newCabinet(), breaks: true, said: map[string]string{}}, t.TempDir()
				start := func() *Drive {
					d := New(c, NewMemory(1<<20), nil, "x")
					if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					return d
				}
				d := start()
				d.make(t, "open/a.txt", "all of it")
				time.Sleep(4 * time.Second)
				to, want := "open/a.txt", "of open/a.txt"
				if moved {
					to, want = "open/b.txt", ""
					d.move(t, "open/a.txt", to)
				}
				if c.with(func() { c.breaks = false }); ended {
					finish(t, d)
					d = start()
				}
				time.Sleep(time.Hour)
				if c.has(to) != "all of it" || c.said[to] != want {
					t.Errorf("moved %v, ended %v: there is %q, and it went on with %q", moved, ended, c.names(), c.said[to])
				}
				finish(t, d)
			})
		}
	}
}

// TestAnOldVersionAndALookInBetween has a program open what another one here has saved, to write a new version over it. It has read the
// one before, and somebody else saved in between. Before the first write a listing shows that SharePoint has changed something about
// the file, and what was sent from here gives way to that.
func TestAnOldVersionAndALookInBetween(t *testing.T) {
	for name, writes := range map[string]func(ctx context.Context, f *File, text string) error{
		"cut off first": func(ctx context.Context, f *File, text string) error {
			if err := f.Shared().Truncate(ctx, 0); err != nil {
				return err
			}
			_, err := f.WriteAt(ctx, []byte(text), 0)
			return err
		},
		"cut off last": func(ctx context.Context, f *File, text string) error {
			if _, err := f.Shared().WriteAt(ctx, []byte(text), 0); err != nil {
				return err
			}
			return f.Truncate(ctx, int64(len(text)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, p := newCabinet(), "open/Plan.txt"
				d, _ := bench(t, c, t.TempDir())
				_ = readBy(t, d, p, 2)
				time.Sleep(time.Hour)
				c.save(p, "of a colleague")
				time.Sleep(time.Hour)
				all := readBy(t, d, p, 3) + ", and more"
				if err := saves(t, d, p, all, 0, 3); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if c.has(p) != all {
					t.Fatalf("it has %q", c.has(p))
				}
				ctx := By(t.Context(), 2)
				f, err := d.Create(ctx, p, false)
				if err != nil {
					t.Fatal(err)
				}
				c.with(func() { c.files[p].version++ })
				time.Sleep(fresh + time.Second)
				d.names(t, "open")
				if err := errors.Join(writes(ctx, f, "mine"), f.Flush()); err != nil {
					t.Error(err)
				}
				f.Done()
				time.Sleep(time.Hour)
				if c.has(p) != all || !c.got("mine") || len(c.names()) != 2 {
					t.Errorf("there is %q, and the file has %q", c.names(), c.has(p))
				}
				finish(t, d)
			})
		})
	}
}

// TestAnOldVersionOfWhatIsGone has a program write into a file that it has open and that is not in its place any more, or not to be
// written to. It has read an older version, and that makes no copy out of what counts for nobody.
func TestAnOldVersionOfWhatIsGone(t *testing.T) {
	const p = "open/Plan.txt"
	shut := func(t *testing.T, d *Drive, dir string) {
		for _, all := range [][]string{nil, {"open"}} {
			if err := d.Allow(all, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, one := range map[string]struct {
		// sent is whether what is in it went to the server before that.
		sent bool
		goes func(t *testing.T, d *Drive, dir string)
		says error
		has  string
		// copies is whether what the program writes goes beside the file.
		copies bool
	}{
		"deleted": {true, func(t *testing.T, d *Drive, _ string) {
			time.Sleep(justNow)
			if err := d.Remove(By(t.Context(), 3), p, nil); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
		}, nil, "nothing", false},
		"deleted for a new one": {true, func(t *testing.T, d *Drive, _ string) {
			ctx := By(t.Context(), 3)
			if err := errors.Join(saves(t, d, "open/x.tmp", "new", 0, 3), d.Remove(ctx, p, nil)); err != nil {
				t.Fatal(err)
			}
		}, nil, "new", false},
		"deleted for a new one long ago": {true, func(t *testing.T, d *Drive, _ string) {
			ctx := By(t.Context(), 3)
			if err := errors.Join(saves(t, d, "open/x.tmp", "new", 0, 3), d.Remove(ctx, p, nil), d.Rename(ctx, "open/x.tmp", p, true)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
		}, nil, "new", false},
		// What was sent is on the server like any other file then.
		"closed and open again":           {true, shut, nil, "of a colleague, and more", true},
		"closed and open again, not sent": {false, shut, nil, "of a colleague, and more", true},
		"taken elsewhere": {false, func(t *testing.T, d *Drive, dir string) {
			err := d.Allow(nil, dir, t.Logf)
			if _, wrong := d.Rescue(t.TempDir()); errors.Join(err, wrong, d.Allow([]string{"open"}, dir, t.Logf)) != nil {
				t.Fatal(err, wrong)
			}
		}, ErrClosed, "of a colleague", false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				d, _ := bench(t, c, dir)
				_ = readBy(t, d, p, 2)
				time.Sleep(time.Hour)
				c.save(p, "of a colleague")
				time.Sleep(time.Hour)
				all := readBy(t, d, p, 3) + ", and more"
				if !one.sent {
					// From here on the server cannot be reached.
					c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
				}
				if err := saves(t, d, p, all, 0, 3); err != nil {
					t.Fatal(err)
				}
				if one.sent {
					time.Sleep(time.Minute)
					d.names(t, "open")
				}
				ctx := By(t.Context(), 2)
				f, err := d.Create(ctx, p, false)
				if err != nil {
					t.Fatal(err)
				}
				// As every program asks how long it is.
				_, _ = f.Now()
				one.goes(t, d, dir)
				c.with(func() { c.fail = nil })
				if err := f.Shared().Truncate(ctx, 0); !errors.Is(err, one.says) {
					t.Errorf("to cut it off: %v", err)
				}
				if _, err := f.WriteAt(ctx, []byte("mine"), 0); !errors.Is(err, one.says) {
					t.Errorf("to write: %v", err)
				}
				_ = f.Flush()
				if _, err := d.Lookup(t.Context(), "open/x.tmp"); err == nil {
					if err := d.Rename(By(t.Context(), 3), "open/x.tmp", p, true); err != nil {
						t.Error(err)
					}
				}
				f.Done()
				time.Sleep(time.Hour)
				if c.has(p) != one.has || c.got("mine") != one.copies || !one.copies && len(c.names()) > 1 {
					t.Errorf("there is %q, and the file has %q", c.names(), c.has(p))
				}
				finish(t, d)
			})
		})
	}
}

// Somebody opens the copy beside the file and brings the two together there. The program that made the copy still has its own text on
// the screen, and saves it once more. Nobody may be able to tell the two programs apart, and they can even be one.
func TestSomebodyBringsTheTwoTogether(t *testing.T) {
	const p = "open/Plan.txt"
	for _, program := range []int{0, 1} {
		for how := range ways {
			for _, waits := range []bool{false, true} {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					d := desk(t, c, t.TempDir())
					was := readBy(t, d, p, program)
					c.save(p, "theirs")
					if err := saves(t, d, p, was+", one", 0, program); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					beside := "open/" + c.names()[0]
					if waits {
						c.with(func() {
							c.fail = func(what, at string) error {
								if what == "put" && at == beside {
									return ErrLocked
								}
								return nil
							}
						})
					}
					readBy(t, d, beside, program)
					if err := saves(t, d, beside, "both together", how, program); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					if err := saves(t, d, p, was+", one, two", 0, program); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					c.with(func() { c.fail = nil })
					d.Retry()
					time.Sleep(time.Hour)
					for _, text := range []string{"theirs", "both together", was + ", one, two"} {
						if !c.some(func(s string) bool { return s == text }) {
							t.Errorf("by %d, %d, waits %v: %q is not there, but %q", program, how, waits, text, c.names())
						}
					}
					finish(t, d)
				})
			}
		}
	}
}

// An editor has a file on the screen while a search goes through all of the library. Programs without a number can all be the editor.
func TestASearchThroughEverything(t *testing.T) {
	const p = "open/Plan.txt"
	for _, one := range []struct{ editor, search, files int }{{0, 0, mostViews + 1}, {1, 2, mostViews + 1}, {1, 2, atMost + 1}, {1, 0, atMost + 1}} {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			o := d.out.Load()
			o.runs = func(int) bool { return true }
			was := readBy(t, d, p, one.editor)
			c.save(p, "theirs")
			time.Sleep(20 * time.Minute)
			for i := range one.files {
				f := d.OpenAt(fmt.Sprintf("open/%d.txt", i), Entry{Size: 1, Modified: time.Now(), ETag: "x"}, new(Seen))
				f.By(one.search).Shared()
				f.looked()
				f.Done()
			}
			time.Sleep(time.Minute)
			d.Rest()
			o.mu.Lock()
			if n := len(o.views); n > atMost {
				t.Errorf("%+v: %d files are remembered", one, n)
			}
			o.mu.Unlock()
			d.names(t, "open")
			time.Sleep(time.Second)
			if err := saves(t, d, p, was+", mine", 1, one.editor); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			if c.has(p) != "theirs" || !c.got(was+", mine") {
				t.Errorf("%+v: it has %q, and there is %q", one, c.has(p), c.names())
			}
			finish(t, d)
		})
	}
}

// An editor reads a file in a folder that is for reading only. Somebody opens the folder for changes after that, and somebody
// elsewhere saves the file, before the editor does.
func TestReadBeforeTheFolderWasOpen(t *testing.T) {
	const p = "open/Plan.txt"
	for _, before := range [][]string{nil, {"shut"}} {
		for how := range ways {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				d := New(c, NewMemory(1<<20), nil, "x")
				allow := func(folders ...string) {
					if err := d.Allow(folders, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
				}
				allow(before...)
				was := readBy(t, d, p, 1)
				time.Sleep(time.Minute)
				allow("open")
				c.save(p, "theirs")
				time.Sleep(20 * time.Minute)
				d.names(t, "open")
				time.Sleep(time.Second)
				if err := saves(t, d, p, was+", mine", how, 1); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				if c.has(p) != "theirs" || !c.got(was+", mine") {
					t.Errorf("%q, %d: it has %q, and there is %q", before, how, c.has(p), c.names())
				}
				finish(t, d)
			})
		}
	}
}

// The second program reads what the first one has saved, and that never gets to the server, because somebody closes the folder. It goes
// on from there once the folder is open again.
func TestReadBeforeTheFolderWasClosed(t *testing.T) {
	const p = "open/Plan.txt"
	for how := range ways {
		synctest.Test(t, func(t *testing.T) {
			c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
			d := desk(t, c, dir)
			if err := saves(t, d, p, readBy(t, d, p, 1)+", one", how, 1); err != nil {
				t.Fatal(err)
			}
			text := readBy(t, d, p, 2)
			if err := d.Allow(nil, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			if all, err := d.Rescue(to); len(all) != 1 || err != nil {
				t.Fatalf("%q, %v", all, err)
			}
			if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			c.save(p, "theirs")
			time.Sleep(20 * time.Minute)
			d.names(t, "open")
			time.Sleep(time.Second)
			readBy(t, d, p, 3)
			if err := saves(t, d, p, text+", two", 0, 2); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			if c.has(p) != "theirs" || !c.got(text+", two") {
				t.Errorf("%d: it has %q, and there is %q", how, c.has(p), c.names())
			}
			finish(t, d)
		})
	}
}

// later is a server whose listings have tags only after a while, as those that come from the index.
type later struct {
	untagged
	tags *atomic.Bool
}

func (c later) List(ctx context.Context, p string) ([]Entry, error) {
	if c.tags.Load() {
		return c.cabinet.List(ctx, p)
	}
	return c.untagged.List(ctx, p)
}

// The first program reads a file out of a listing without tags. Somebody elsewhere saves it, the second program goes on from that, and
// then the first one saves too.
func TestReadWithoutATag(t *testing.T) {
	const p = "open/Plan.txt"
	for _, tags := range []bool{false, true} {
		for how := range ways {
			for _, wait := range []time.Duration{100 * time.Millisecond, time.Minute, time.Hour} {
				for _, theirs := range []bool{false, true} {
					synctest.Test(t, func(t *testing.T) {
						c, on := newCabinet(), new(atomic.Bool)
						d := New(later{untagged{c}, on}, NewMemory(1<<20), nil, "x")
						if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
							t.Fatal(err)
						}
						was := readBy(t, d, p, 1)
						on.Store(tags)
						time.Sleep(time.Minute)
						if theirs {
							c.save(p, "theirs")
						}
						time.Sleep(20 * time.Minute)
						d.names(t, "open")
						time.Sleep(time.Second)
						text := readBy(t, d, p, 2) + ", of the second"
						if err := saves(t, d, p, text, 0, 2); err != nil {
							t.Fatal(err)
						}
						time.Sleep(wait)
						d.Rest()
						if err := saves(t, d, p, was+", of the first", how, 1); err != nil {
							t.Fatal(err)
						}
						time.Sleep(time.Hour)
						want, files := was+", of the first", 1
						if theirs {
							want, files = text, 2
						}
						if c.has(p) != want || len(c.names()) != files || !c.got(was+", of the first") {
							t.Errorf("tags %v, %d after %v, theirs %v: it has %q, and there is %q", tags, how, wait, theirs, c.has(p), c.names())
						}
						finish(t, d)
					})
				}
			}
		}
	}
}

// Two programs have read different versions, and the listing had no tag for either. Each gets a copy of its own.
func TestTwoOldVersionsWithoutTags(t *testing.T) {
	const p = "open/Plan.txt"
	for _, programs := range [][2]int{{1, 2}, {0, 0}} {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			d := New(untagged{c}, NewMemory(1<<20), nil, "x")
			if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
				t.Fatal(err)
			}
			readBy(t, d, p, programs[0])
			for n := range 2 {
				c.save(p, strings.Repeat("theirs ", n+1))
				time.Sleep(20 * time.Minute)
				d.names(t, "open")
				time.Sleep(time.Second)
				if n == 0 {
					readBy(t, d, p, programs[1])
				}
			}
			for n, program := range programs {
				if err := saves(t, d, p, fmt.Sprint("of the program ", n), 1, program); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
			}
			time.Sleep(time.Hour)
			for _, want := range []string{"of the program 0", "of the program 1", "theirs theirs "} {
				if !c.some(func(s string) bool { return s == want }) {
					t.Errorf("%v: %q is not there, but %q", programs, want, c.names())
				}
			}
			finish(t, d)
		})
	}
}

// A person gives a file the name of a backup, another program reads it there, and somebody else saves it in the moment in which the
// server gives it that name. What the program saves later is not the next version of that.
func TestABackupThatSomebodyElseSavesAsItMoves(t *testing.T) {
	for way := range 2 * ways {
		how, other := way/2, way%2 == 1
		t.Run(fmt.Sprintf("%d, somebody else %v", how, other), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const from, to = "open/Plan.txt", "open/Plan.old"
				c := newCabinet()
				d := New(stiller{still{c}}, NewMemory(1<<20), nil, "x")
				d.Brake = &counter{most: 100}
				c.with(func() { c.open, c.deleting = []string{"open"}, []string{"open"} })
				if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
					t.Fatal(err)
				}
				d.AllowDeleting([]string{"open"})
				d.names(t, "open")
				c.with(func() {
					c.arrives = func(what, _ string) {
						c.with(func() {
							if what == "move" && other && c.files[from] != nil {
								c.store(from, []byte("the plan of somebody else"))
							}
						})
					}
				})
				if err := d.Rename(By(t.Context(), 1), from, to, true); err != nil {
					t.Fatal(err)
				}
				expect(t, "what 4 has on the screen", readBy(t, d, to, 4), "the old plan")
				// Until it is there, and then until nobody has it in his hands any more.
				time.Sleep(30 * time.Minute)
				if err := saves(t, d, to, "the old plan, and more", how, 4); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				all := c.names()
				if !other {
					expect(t, "the files", all, []string{"Plan.old"})
					expect(t, "the backup", c.has(to), "the old plan, and more")
				} else {
					expect(t, "what somebody else has saved", c.has(to), "the plan of somebody else")
					if len(all) != 2 || !c.some(func(data string) bool { return data == "the old plan, and more" }) {
						t.Errorf("there is %q", all)
					}
				}
				finish(t, d)
			})
		})
	}
}

// TestATemporaryFileThatWasThere has a program save by way of a temporary file, and another program has left one with that name when it
// could not save. The two have read different versions of the file, and the new one goes by what its own program has read.
func TestATemporaryFileThatWasThere(t *testing.T) {
	for how := range ways {
		for _, knows := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, it has read the last version %v", how, knows), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					const p = "open/Plan.txt"
					c := newCabinet()
					d, _ := bench(t, c, t.TempDir())
					older, newer := 1, 4
					_ = readBy(t, d, p, older)
					time.Sleep(time.Minute)
					c.save(p, "theirs")
					time.Sleep(time.Hour)
					_ = readBy(t, d, p, newer)
					saver, other := older, newer
					if knows {
						saver, other = newer, older
					}
					// There is no such file, and so the temporary one stays.
					if err := saves(t, d, "open/Missing.txt", "left", 5, other); !errors.Is(err, ErrNotFound) {
						t.Fatal(err)
					}
					time.Sleep(time.Hour)
					if err := saves(t, d, p, "mine", how, saver); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					if got, copies := c.has(p), strings.Contains(fmt.Sprint(c.names()), "conflict"); knows && (got != "mine" || copies) || !knows && (got != "theirs" || !copies) {
						t.Errorf("it has %q, and there is %q", got, c.names())
					}
					finish(t, d)
				})
			})
		}
	}
}

// TestATemporaryFileOfTwo has a program write over the temporary file of another one from the start, and cut off the rest after that. Until
// then something of both is in it, and it goes by the older of the versions that they have read.
func TestATemporaryFileOfTwo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p, temp = "open/Plan.txt", "open/x.tmp"
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		older, newer := By(t.Context(), 1), By(t.Context(), 4)
		_ = readBy(t, d, p, 1)
		time.Sleep(time.Minute)
		c.save(p, "theirs")
		time.Sleep(time.Hour)
		_ = readBy(t, d, p, 4)
		for _, ctx := range []context.Context{newer, older} {
			f, err := d.Create(ctx, temp, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(ctx, []byte("mine"), 0); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.Truncate(ctx, 4), f.Flush()); err != nil {
				t.Fatal(err)
			}
			f.Done()
			time.Sleep(time.Minute)
		}
		if err := d.Rename(older, temp, p, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if got := c.has(p); got != "theirs" || len(c.names()) != 2 {
			t.Errorf("it has %q, and there is %q", got, c.names())
		}
		finish(t, d)
	})
}

// TestATemporaryFileCutByAnother has a program in the middle of a temporary file when another one cuts that off at the start and leaves
// it. The first one goes on, and what it saves is still its own.
func TestATemporaryFileCutByAnother(t *testing.T) {
	for _, cuts := range []int{0, 1, 3} {
		t.Run(fmt.Sprint(cuts), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p, temp = "open/Plan.txt", "open/x.tmp"
				c := newCabinet()
				d, _ := bench(t, c, t.TempDir())
				_ = readBy(t, d, p, 1)
				time.Sleep(time.Hour)
				c.save(p, "theirs")
				time.Sleep(time.Hour)
				_ = readBy(t, d, p, 2)
				saver, other := By(t.Context(), 1), By(t.Context(), cuts)
				f, err := d.Create(saver, temp, false)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteAt(saver, []byte("part"), 0); err != nil {
					t.Fatal(err)
				}
				g, err := d.Create(other, temp, false)
				if err != nil {
					t.Fatal(err)
				}
				if err := g.Truncate(other, 0); err != nil {
					t.Fatal(err)
				}
				goes, by := f, saver
				if cuts == 0 {
					// Nobody knows who that is. It can be the first one, by another way.
					goes, by = g, other
				}
				if _, err := goes.WriteAt(by, []byte("mine"), 0); err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(g.Flush(), f.Flush()); err != nil {
					t.Fatal(err)
				}
				g.Done()
				f.Done()
				// Windows does not say who gives a file another name.
				if err := d.Rename(t.Context(), temp, p, true); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if got := c.has(p); got != "theirs" || len(c.names()) != 2 {
					t.Errorf("it has %q, and there is %q", got, c.names())
				}
				finish(t, d)
			})
		})
	}
}

// TestATemporaryFileOverADraft has a program that has read an old version write over the temporary file of another one, which has saved
// the file itself just now. That may be on no server yet, and so nothing may take its place without a copy.
func TestATemporaryFileOverADraft(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprint("on the server ", sent), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p, temp = "open/Plan.txt", "open/x.tmp"
				c := newCabinet()
				d, _ := bench(t, c, t.TempDir())
				_ = readBy(t, d, p, 1)
				time.Sleep(time.Hour)
				c.save(p, "theirs")
				time.Sleep(time.Hour)
				_ = readBy(t, d, p, 2)
				if err := errors.Join(saves(t, d, temp, "what is left", 0, 2), saves(t, d, p, "theirs, and more", 0, 2)); err != nil {
					t.Fatal(err)
				}
				if sent {
					time.Sleep(time.Minute)
				}
				saver := By(t.Context(), 1)
				f, err := d.Create(saver, temp, false)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteAt(saver, []byte("mine"), 0); err != nil {
					t.Fatal(err)
				}
				// It cuts off the rest only at the end, and until then something of both is in the file.
				if err := errors.Join(f.Truncate(saver, 4), f.Flush()); err != nil {
					t.Fatal(err)
				}
				f.Done()
				if err := d.Rename(saver, temp, p, true); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if got := c.has(p); got != "theirs, and more" || !c.got("mine") {
					t.Errorf("it has %q, and there is %q", got, c.names())
				}
				finish(t, d)
			})
		})
	}
}
