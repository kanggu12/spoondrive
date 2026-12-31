package drive

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// withAFolder returns a cabinet with a folder in it that has a document, and a drive that has seen both.
func withAFolder(t *testing.T, files ...string) (*cabinet, *Drive) {
	t.Helper()
	c := newCabinet()
	c.folders["open/team"], c.folders["open/team/may"] = true, true
	for _, p := range append(files, "open/team/may/Plan of May.docx") {
		c.save(p, wordy("one"))
	}
	d, _ := bench(t, c, t.TempDir())
	runsHere(d, func(int) bool { return true })
	for _, p := range []string{"", "open", "open/team", "open/team/may"} {
		d.names(t, p)
	}
	return c, d
}

// runsHere says which programs have not ended.
func runsHere(d *Drive, runs func(int) bool) {
	d.runs = runs
	o := d.out.Load()
	if o == nil {
		// It gets that when the first folder is opened, and looks around at once.
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.runs = runs
}

// opensInWord reads a document as Word does: all of it at once, with a file beside it that says who has it open.
func opensInWord(t *testing.T, d *Drive, p string, program int) (closes func() error) {
	t.Helper()
	ctx := By(t.Context(), program)
	readBy(t, d, p, program)
	lock := parent(p) + "/~$" + p[len(parent(p))+3:]
	f, err := d.Create(ctx, lock, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, []byte("Minji Kim"), 0); err != nil {
		t.Fatal(err)
	}
	done := sync.OnceFunc(f.Done)
	t.Cleanup(func() {
		// Windows deletes no file that is still open, also when Word stays open to the end of a test.
		done()
		synctest.Wait()
	})
	return func() error {
		done()
		return d.Remove(ctx, lock, nil)
	}
}

// savesInWord writes a document as Word does.
func savesInWord(t *testing.T, d *Drive, p, text string, program int) error {
	t.Helper()
	return savesAs(By(t.Context(), program), d, p, text)
}

func savesAs(ctx context.Context, d *Drive, p, text string) error {
	fresh, old := parent(p)+"/1A2B3C4D.tmp", parent(p)+"/5E6F7A8B.tmp"
	f, err := d.Create(ctx, fresh, true)
	if err != nil {
		return fmt.Errorf("the new one: %w", err)
	}
	if _, err := f.WriteAt(ctx, []byte(wordy(text)), 0); err != nil {
		return err
	}
	if err := f.Flush(); err != nil {
		return err
	}
	f.Done()
	switch _, err := d.Lookup(ctx, p); {
	case err == nil:
		if err := d.Rename(ctx, p, old, true); err != nil {
			return fmt.Errorf("the old one out of the way: %w", err)
		}
	case !errors.Is(err, ErrNotFound):
		return err
	default:
		old = ""
	}
	if err := d.Rename(ctx, fresh, p, true); err != nil {
		return fmt.Errorf("the new one into its place: %w", err)
	}
	if old != "" {
		return d.Remove(ctx, old, nil)
	}
	return nil
}

// TestSomebodyDeletesTheFolderOfADocument has the folder go while a document in it is open. The person saves it, and it is on the server.
func TestSomebodyDeletesTheFolderOfADocument(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, gone := range []string{"open/team/may", "open/team"} {
		for _, wait := range []time.Duration{0, 5 * time.Second, time.Minute, time.Hour} {
			t.Run(fmt.Sprintf("%s, %v", gone, wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t)
					defer finish(t, d)
					closes := opensInWord(t, d, p, 7)
					time.Sleep(20 * time.Second)
					c.discard(gone)
					if wait > 0 {
						time.Sleep(wait)
						// Somebody looks through the folders meanwhile, as a file manager does.
						_, _ = d.List(By(t.Context(), 9), parent(p))
						_, _ = d.List(By(t.Context(), 9), "open")
					}
					if err := savesInWord(t, d, p, "two", 7); err != nil {
						t.Fatal(err)
					}
					if err := savesInWord(t, d, p, "three", 7); err != nil {
						t.Fatal(err)
					}
					if err := closes(); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					if got := part(c.has(p), "word/document.xml"); !strings.Contains(got, "three") {
						t.Errorf("it has %q, and there are %q", got, c.names())
					}
				})
			})
		}
	}
}

// TestSomebodyMovesTheFolderOfADocument has the folder get another name while a document in it is open. What is saved goes to where the
// document is now, and nothing appears under the old name.
func TestSomebodyMovesTheFolderOfADocument(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, move := range [][2]string{{"open/team/may", "open/team/May 2027"}, {"open/team", "open/group"}, {"open/team/may", "open/may"}, {p, "open/team/may/Plan of June.docx"}, {p, "open/team/Plan of May.docx"}} {
		for _, wait := range []time.Duration{0, 5 * time.Second, time.Minute, time.Hour} {
			t.Run(fmt.Sprintf("%s to %s, %v", move[0], move[1], wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t)
					defer finish(t, d)
					closes := opensInWord(t, d, p, 7)
					time.Sleep(20 * time.Second)
					c.carry(move[0], move[1])
					was := c.names()
					if wait > 0 {
						time.Sleep(wait)
						_, _ = d.List(By(t.Context(), 9), parent(p))
						_, _ = d.List(By(t.Context(), 9), "open")
					}
					for _, text := range []string{"two", "three"} {
						if err := savesInWord(t, d, p, text, 7); err != nil {
							t.Fatal(err)
						}
					}
					if err := closes(); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					expect(t, "the server", c.names(), was)
					if now := move[1] + strings.TrimPrefix(p, move[0]); !strings.Contains(part(c.has(now), "word/document.xml"), "three") {
						t.Errorf("%s has %q", now, part(c.has(now), "word/document.xml"))
					}
				})
			})
		}
	}
}

// TestAtAnyMomentOfASave has the folder go elsewhere, or go for good, in the middle of saving, once at each point at which the drive wants to know
// which program asks. The drive finds out about it right then.
func TestAtAnyMomentOfASave(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, c := range []struct{ name, from, to string }{
		{"its folder", "open/team/may", "open/team/June"}, {"the one above", "open/team", "open/group"}, {"gone", "open/team/may", ""}, {"all of it gone", "open/team", ""},
		{"the document", p, "open/team/may/Plan of June.docx"}, {"to another folder", p, "open/team/Plan of May.docx"}, {"the document gone", p, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for moment, more := 1, true; more; moment++ {
				synctest.Test(t, func(t *testing.T) {
					k, d := withAFolder(t, "open/side/x.docx")
					defer finish(t, d)
					k.with(func() { k.folders["open/side"] = true })
					time.Sleep(time.Minute)
					d.names(t, "open")
					time.Sleep(time.Minute)
					d.names(t, "open/side")
					// The program is not asked for before there is anything that leads elsewhere.
					ends := opensInWord(t, d, "open/side/x.docx", 7)
					k.carry("open/side", "open/aside")
					time.Sleep(time.Minute)
					_, _ = d.List(By(t.Context(), 9), "open")
					time.Sleep(time.Minute)
					closes, was, asked := opensInWord(t, d, p, 7), k.names(), 0
					ctx := Whose(t.Context(), func() int {
						if o := d.out.Load(); !o.mu.TryLock() {
							// Nothing else can happen while somebody has that.
							return 7
						} else {
							o.mu.Unlock()
						}
						if asked++; asked == moment {
							if c.to == "" {
								k.discard(c.from)
							} else {
								k.carry(c.from, c.to)
								was = k.names()
							}
							for _, at := range []string{"open/team/may", "open/team", "open"} {
								_, _ = d.renew(at)
							}
							time.Sleep(time.Second)
						}
						return 7
					})
					err := savesAs(ctx, d, p, "two")
					if c.to == "" && errors.Is(err, ErrNotFound) {
						// The program has just seen the document, wants to put it out of the way, and hears that it is gone. That is so, and
						// the person saves once more.
						err = d.Remove(ctx, "open/team/may/1A2B3C4D.tmp", nil)
					}
					if err != nil {
						t.Errorf("at moment %d: %v", moment, err)
					}
					more = asked >= moment
					if err := errors.Join(savesInWord(t, d, p, "three", 7), closes(), ends()); err != nil {
						t.Errorf("after moment %d: %v", moment, err)
					}
					time.Sleep(time.Hour)
					now := p
					if c.to != "" && more {
						now = c.to + strings.TrimPrefix(p, c.from)
						expect(t, "the server", k.names(), was)
					}
					if got := part(k.has(now), "word/document.xml"); !strings.Contains(got, "three") {
						t.Errorf("at moment %d: %s has %q, and there are %q", moment, now, got, k.names())
					}
				})
				if t.Failed() || moment > 200 {
					return
				}
			}
		})
	}
}

// TestSomebodyMovesWhatAnEditorHasRead is for programs that read a file, close it, and save it an hour later in one of many ways. Nothing says
// meanwhile that they have it on the screen.
func TestSomebodyMovesWhatAnEditorHasRead(t *testing.T) {
	const p = "open/team/may/Notes.txt"
	for how := range ways {
		for _, move := range [][2]string{{p, "open/team/may/Notes of May.txt"}, {p, "open/team/Notes.txt"}, {"open/team/may", "open/team/june"}, {"open/team", "open/group"}} {
			for _, wait := range []time.Duration{0, 5 * time.Second, time.Minute, time.Hour} {
				t.Run(fmt.Sprintf("%d, %s to %s, %v", how, move[0], move[1], wait), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, d := withAFolder(t, p)
						defer finish(t, d)
						text := readBy(t, d, p, 7)
						time.Sleep(20 * time.Second)
						c.carry(move[0], move[1])
						was := c.names()
						if wait > 0 {
							time.Sleep(wait)
							_, _ = d.List(By(t.Context(), 9), parent(p))
							_, _ = d.List(By(t.Context(), 9), "open")
						}
						for i := range 3 {
							text += fmt.Sprintf(", line %d", i)
							err := saves(t, d, p, text, how, 7)
							if how == 2 && errors.Is(err, ErrNotFound) {
								// Nobody says here who asks, and so the old one is not there. Then it saves a new one, and says who it is.
								err = saves(t, d, p, text, 0, 7)
							}
							if err != nil {
								t.Fatal(err)
							}
							time.Sleep(time.Duration(i) * 30 * time.Second)
						}
						time.Sleep(time.Hour)
						expect(t, "the server", c.names(), was)
						expect(t, "the file", c.has(move[1]+strings.TrimPrefix(p, move[0])), text)
						if all := d.Changes(); len(all) > 0 {
							t.Errorf("these wait: %+v", all)
						}
					})
				})
			}
		}
	}
}

// TestSomebodyDeletesWhatAnEditorHasRead is the same with a folder or a file that is nowhere after that.
func TestSomebodyDeletesWhatAnEditorHasRead(t *testing.T) {
	const p = "open/team/may/Notes.txt"
	for how := range ways {
		for _, gone := range []string{p, "open/team/may", "open/team"} {
			for _, wait := range []time.Duration{0, 5 * time.Second, time.Minute, time.Hour} {
				t.Run(fmt.Sprintf("%d, %s, %v", how, gone, wait), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, d := withAFolder(t, p)
						defer finish(t, d)
						text := readBy(t, d, p, 7) + ", two"
						time.Sleep(20 * time.Second)
						c.discard(gone)
						if wait > 0 {
							time.Sleep(wait)
							_, _ = d.List(By(t.Context(), 9), parent(p))
							_, _ = d.List(By(t.Context(), 9), "open")
						}
						if err := saves(t, d, p, text, how, 7); err != nil {
							// These want the old one to be there, and a person saves once more then.
							if err = saves(t, d, p, text, 0, 7); err != nil {
								t.Fatal(err)
							}
						}
						time.Sleep(time.Hour)
						expect(t, "the file", c.has(p), text)
					})
				})
			}
		}
	}
}

// TestOnlyThoseWhoWorkThere has a folder get another name, and another one go, while a file manager and other programs look on.
func TestOnlyThoseWhoWorkThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d := withAFolder(t, "open/team/may/Notes.txt", "open/old/Plan.txt")
		c.with(func() { c.folders["open/old"] = true })
		const editor, manager, other = 7, 8, 9
		d.Browses = func(program int) bool { return program == manager }
		defer finish(t, d)
		looks(t, d)
		for _, p := range []string{"open/team/may/Notes.txt", "open/old/Plan.txt"} {
			readBy(t, d, p, manager)
		}
		readBy(t, d, "open/team/may/Notes.txt", editor)
		c.carry("open/team/may", "open/team/june")
		c.discard("open/old")
		time.Sleep(time.Minute)
		see := func(who int, p string) error {
			_, err := d.List(By(t.Context(), who), p)
			return err
		}
		for range 3 {
			_ = see(other, "open")
			_ = see(other, "open/team")
			_ = see(other, "open/team/may")
			_ = see(other, "open/old")
			time.Sleep(time.Second)
		}
		cannot(t, "the old name for the file manager", see(manager, "open/team/may"), ErrNotFound)
		cannot(t, "the old name for another program", see(other, "open/team/may"), ErrNotFound)
		cannot(t, "the old name for the editor", see(editor, "open/team/may"), nil)
		cannot(t, "what is gone for the file manager", see(manager, "open/old"), ErrNotFound)
		expect(t, "the folder", d.names(t, "open/team"), []string{"june/"})
		expect(t, "all folders", d.names(t, "open"), []string{"Plan.txt", "team/"})

		// Somebody makes another folder with the old name, and from then on that is the one.
		c.with(func() { c.folders["open/team/may"] = true })
		c.save("open/team/may/Notes.txt", "of another May")
		looks(t, d)
		_ = d.names(t, "open/team")
		time.Sleep(time.Minute)
		_ = d.names(t, "open/team")
		expect(t, "the new one", readBy(t, d, "open/team/may/Notes.txt", editor), "of another May")
		time.Sleep(time.Minute)
	})
}

// TestNobodyKnowsWhereItIs has a folder be missing from a listing while the server does not say where it is, and then again say that it is
// where it always was. Nothing changes for those who work in it.
func TestNobodyKnowsWhereItIs(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, wrong := range []bool{false, true} {
		t.Run(fmt.Sprintf("it answers %v", wrong), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t)
				defer finish(t, d)
				closes := opensInWord(t, d, p, 7)
				c.with(func() {
					c.fail = func(what, at string) error {
						switch {
						case what == "list" && below("open/team/may", at):
							return ErrNotFound
						case what == "where" && !wrong:
							return ErrOffline
						}
						return nil
					}
				})
				time.Sleep(time.Minute)
				for range 5 {
					if all := d.names(t, "open/team/may"); len(all) != 2 {
						t.Errorf("it has %q", all)
					}
					time.Sleep(40 * time.Second)
				}
				c.with(func() { c.fail = nil })
				if err := savesInWord(t, d, p, "two", 7); err != nil {
					t.Fatal(err)
				}
				if err := closes(); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Hour)
				if got := part(c.has(p), "word/document.xml"); got != "two" {
					t.Errorf("it has %q", got)
				}
			})
		})
	}
}

// TestTheNameOfOneThatWentElsewhere: a drive starts with the listings of the last time on the disk, and a program gives a folder another name before
// anybody looks into that. Then somebody else gives its old name to another folder. What is on the disk is about the first one, and each of them has
// what is in it.
func TestTheNameOfOneThatWentElsewhere(t *testing.T) {
	for _, looks := range [][]string{{}, {"open"}, {"open/in"}, {"open", "open/in"}} {
		for _, later := range []time.Duration{time.Second, time.Minute, 4 * time.Hour} {
			t.Run(fmt.Sprintf("%q, %v", looks, later), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					c, dir, disk := newCabinet(), t.TempDir(), t.TempDir()
					c.folders["open/in"], c.folders["open/out"] = true, true
					c.save("open/out/First.txt", "first")
					c.save("open/in/Second.txt", "second")
					var said sync.Map
					start := func() *Drive {
						copies, err := OpenCopies(disk, 1<<24)
						if err != nil {
							t.Fatal(err)
						}
						d := New(c, NewMemory(1<<20), copies, "x")
						if err := d.Allow([]string{"open"}, dir, func(format string, args ...any) { said.Store(fmt.Sprintf(format, args...), true) }); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting([]string{"open"})
						return d
					}
					d := start()
					for _, p := range []string{"", "open", "open/in", "open/out"} {
						d.names(t, p)
					}
					waitsFor(d, time.Minute)
					stops(t, d)
					d = start()
					defer finish(t, d)
					for _, p := range looks {
						d.names(t, p)
					}
					if err := d.Rename(By(t.Context(), 7), "open/out", "open/on", false); err != nil {
						t.Fatal(err)
					}
					// That one works in the other folder, and everything there goes along with it.
					readBy(t, d, "open/in/Second.txt", 9)
					waitsFor(d, later)
					c.carry("open/in", "open/out")
					sees(t, d, "open/in", "open/out", "open", "open/on")
					waitsFor(d, 10*time.Minute)
					said.Range(func(line, _ any) bool {
						if one := line.(string); strings.HasSuffix(one, "ed on SharePoint") && one != "open/in is now open/out, because it was renamed on SharePoint" {
							t.Errorf("it says that %s", one)
						}
						return true
					})
					for p, want := range map[string]string{"open": `["Plan.txt" "on/" "out/"]`, "open/out": `["Second.txt"]`, "open/on": `["First.txt"]`} {
						if got := fmt.Sprintf("%q", d.names(t, p)); got != want {
							t.Errorf("%s has %s, and there is %s", p, got, want)
						}
					}
				})
			})
		}
	}
}

// TestTheFolderAboveStays: a folder that got another name goes along when a person opens it under the new one, and just then the network goes, or the
// server takes long to answer. The folder above can be seen all the time, as whenever the network goes.
func TestTheFolderAboveStays(t *testing.T) {
	const doc = "open/team/may/Notes.txt"
	for _, waits := range []bool{false, true} {
		for _, gone := range []int{0, 1, 2, 3} {
			t.Run(fmt.Sprintf("something waits %v, gone after %d", waits, gone), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, doc)
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					readBy(t, d, doc, 7)
					time.Sleep(time.Minute)
					c.carry("open", "new")
					waitsFor(d, time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					if waits {
						if err := saves(t, d, doc, "mine", 0, 7); err != nil {
							t.Fatal(err)
						}
					}
					waitsFor(d, 5*time.Minute)
					sees(t, d, "")
					c.with(func() {
						if gone == 0 {
							c.late = 30 * time.Second
							return
						}
						// It is there for so many of the questions where something is, and then away for ten minutes.
						asked, back := 0, time.Time{}
						c.fail = func(what, _ string) error {
							if what == "where" {
								if asked++; asked == gone {
									back = time.Now().Add(10 * time.Minute)
									return nil
								}
							}
							if time.Now().Before(back) {
								return ErrOffline
							}
							return nil
						}
					})
					if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					for range 300 {
						time.Sleep(200 * time.Millisecond)
						began := time.Now()
						if _, err := d.folder(t.Context(), "", time.Minute); err != nil {
							t.Fatalf("the folder above cannot be seen: %v", err)
						}
						if long := time.Since(began); long > 2*enough {
							t.Fatalf("somebody who looks at the folder above waits %v", long)
						}
					}
					c.with(func() { c.fail, c.late = nil, 0 })
				})
			})
		}
	}
}

// TestOfflineAfterAnotherCame: another folder has come in the place of one, and somebody has looked into it since, but not at the one above. The drive
// starts again without a network, and what was seen of the folder last is there.
func TestOfflineAfterAnotherCame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir, disk := newCabinet(), t.TempDir(), t.TempDir()
		c.folders["open/in"] = true
		c.save("open/in/First.txt", "first")
		start := func() *Drive {
			copies, err := OpenCopies(disk, 1<<24)
			if err != nil {
				t.Fatal(err)
			}
			d := New(c, NewMemory(1<<20), copies, "x")
			if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			return d
		}
		d := start()
		sees(t, d, "", "open", "open/in")
		waitsFor(d, time.Minute)
		c.discard("open/in")
		c.with(func() { c.folders["open/in"] = true })
		c.save("open/in/Second.txt", "second")
		waitsFor(d, 3*time.Minute)
		for range 2 {
			// The first one is the old listing, and the new one comes after it.
			_, _ = d.List(t.Context(), "open/in")
			time.Sleep(3 * time.Second)
		}
		stops(t, d)
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		d = start()
		defer finish(t, d)
		d.names(t, "open")
		if got := fmt.Sprintf("%q", d.names(t, "open/in")); got != `["Second.txt"]` {
			t.Errorf("it has %s", got)
		}
	})
}
