package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// When many new files of a program are on their way, a file that it deletes is hidden at once and goes after them. These tests are about all
// that can happen in between.

// packed has a program read a file, copy many others, and make something out of the first one in the end.
func (p *played) packed(from, to string) {
	p.Helper()
	f, _ := p.opens(saver, from)
	p.reads(f)
	f.Done()
	p.copies(60)
	time.Sleep(50 * time.Millisecond)
	p.writes(saver, to, "made of it")
}

// waitsStill starts the drive with the folders that the tests need, and with some files. All of them are there before anybody looks.
func waitsStill(t *testing.T, more ...string) *played {
	p := play(t, t.TempDir())
	p.c.with(func() { p.c.folders["open/in"], p.c.folders["open/out"] = true, true })
	p.c.save("open/in/old.txt", "old")
	p.c.save("open/in/next.txt", "next")
	for _, at := range more {
		p.c.save(at, "old")
	}
	looks(t, p.d)
	return p
}

// over ends such a test. What is on its way gets there.
func (p *played) over() {
	p.Helper()
	p.c.with(func() { p.c.fail, p.c.arrives = nil, nil })
	stops(p.T, p.d)
	time.Sleep(2 * time.Hour)
}

// anywhere says whether a text is in any file on the server.
func (p *played) anywhere(text string) bool {
	return p.c.some(func(data string) bool { return data == text })
}

// back says whether a person has heard that a file was not deleted.
func (p *played) back(at string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.heard, func(h Trouble) bool { return h.Path == at && h.Stays != "" })
}

// The tests that write to a hidden file do that through one that is open for reading only, as far as the drive knows. It hides no other, and
// what they look at is only the net below that.

// TestInTheHandsOfAnother has a program delete a file while many others go out, and another program can write to that. The file is not hidden,
// and the first one hears that it is in use. With one that only reads, it goes.
func TestInTheHandsOfAnother(t *testing.T) {
	const at, work = "open/in/old.txt", "the work of a day"
	for how, opens := range map[string]func(p *played) *File{
		"to write": func(p *played) *File { f, _ := p.opens(another, at); return f },
		"to read":  func(p *played) *File { f, _ := p.shows(another, at); return f },
		"to write, an older version": func(p *played) *File {
			f, _ := p.opens(another, at)
			p.c.save(at, "theirs")
			for range 5 {
				time.Sleep(time.Minute)
				p.d.Rest()
				p.d.names(p.T, "open/in")
			}
			return f
		},
		"to write, and saved before": func(p *played) *File {
			f, _ := p.opens(another, at)
			p.overwrites(f, "saved before")
			time.Sleep(time.Minute)
			return f
		},
		"to write, and somebody else has saved since": func(p *played) *File {
			f, _ := p.opens(another, at)
			p.overwrites(f, "saved before")
			time.Sleep(time.Minute)
			p.c.save(at, "theirs")
			for range 5 {
				time.Sleep(time.Minute)
				p.d.Rest()
				p.d.names(p.T, "open/in")
			}
			return f
		},
		"to write, and it is closed": func(p *played) *File {
			f, _ := p.opens(another, at)
			f.Done()
			return nil
		},
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				f := opens(p)
				p.copies(60)
				began := time.Now()
				err := p.d.Remove(p.by(saver), at, nil)
				took := time.Since(began)
				if f == nil || how == "to read" {
					if err != nil || took > brief+time.Second {
						t.Errorf("deleting: %v after %v", err, took)
					}
				} else if !errors.Is(err, ErrBusy) || took > awaited+time.Second {
					t.Errorf("deleting: %v after %v", err, took)
				}
				if f != nil && how != "to read" {
					p.overwrites(f, work)
				}
				if f != nil {
					f.Done()
				}
				time.Sleep(20 * time.Minute)
				if f != nil && how != "to read" {
					if !p.anywhere(work) {
						t.Errorf("what was saved is nowhere: %q", p.c.names())
					}
					if p.back(at) {
						t.Errorf("a person hears of a deletion that nobody has begun: %+v", p.heard)
					}
				} else {
					expect(t, "the server", p.c.has(at), "nothing")
				}
			})
		})
	}
}

// TestSavedInWhatIsDeleted has another program save something in a file that it has open, after the first one has deleted that. If the file
// stays after all, that counts, also when nobody has the file open any more.
func TestSavedInWhatIsDeleted(t *testing.T) {
	const at = "open/in/old.txt"
	for _, same := range []bool{false, true} {
		for _, closed := range []bool{false, true} {
			for _, stays := range []bool{false, true} {
				t.Run(fmt.Sprintf("a new file in the same folder %v, closed %v, it stays %v", same, closed, stays), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := waitsStill(t)
						p.copies(60)
						if same {
							p.writes(saver, "open/in/new.txt", "new")
						}
						f, _ := p.shows(another, at)
						p.removes(saver, at)
						if stays {
							p.c.with(func() {
								p.c.fail = func(what, _ string) error {
									if what == "recycle" {
										return ErrLocked
									}
									return nil
								}
							})
						}
						p.overwrites(f, "the work of a day")
						if closed {
							f.Done()
						}
						time.Sleep(20 * time.Minute)
						if stays {
							if !p.back(at) {
								t.Errorf("nobody has heard that it stays: %+v", p.heard)
							}
							expect(t, "here", p.d.has(t, at), "the work of a day")
							expect(t, "the server", p.c.has(at), "the work of a day")
						} else {
							expect(t, "the server", p.c.has(at), "nothing")
						}
						if !closed {
							f.Done()
						}
						p.over()
					})
				})
			}
		}
	}
}

// TestSavedInAnOlderVersion has a file open since before it changed on the server. Then a program here deletes it, or gives it the name of a
// backup, and whoever has it open saves something. If only the tag is new, that is the same file. Otherwise somebody else has worked on it too,
// and nothing of anybody is lost.
func TestSavedInAnOlderVersion(t *testing.T) {
	const at, work = "open/in/old.txt", "the work of a day"
	for _, changed := range []bool{false, true} {
		for _, does := range []string{"goes", "stays", "a backup"} {
			for _, closed := range []bool{false, true} {
				t.Run(fmt.Sprintf("changed %v, %s, closed %v", changed, does, closed), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := waitsStill(t)
						f, _ := p.shows(another, at)
						now := "old"
						if changed {
							now = "theirs"
							p.c.save(at, now)
						} else {
							p.c.touch(at)
						}
						for range 5 {
							time.Sleep(time.Minute)
							p.d.Rest()
							p.d.names(t, "open/in")
						}
						expect(t, "the new version here", p.d.has(t, at), now)
						if does == "a backup" {
							p.renames(saver, at, at+".bak")
						} else {
							p.copies(60)
							p.removes(saver, at)
						}
						if does == "stays" {
							p.c.with(func() {
								p.c.fail = func(what, _ string) error {
									if what == "recycle" {
										return ErrLocked
									}
									return nil
								}
							})
						}
						p.overwrites(f, work)
						if closed {
							f.Done()
						}
						time.Sleep(20 * time.Minute)
						switch {
						case changed:
							if !p.anywhere(work) {
								t.Errorf("what was saved is nowhere: %q", p.c.names())
							}
							if does == "stays" {
								expect(t, "the server", p.c.has(at), now)
							}
						case does == "stays":
							expect(t, "here", p.d.has(t, at), work)
							expect(t, "the server", p.c.has(at), work)
						case does == "goes":
							expect(t, "the server", p.c.has(at), "nothing")
						default:
							expect(t, "the backup", p.c.has(at+".bak"), work)
						}
						if !closed {
							f.Done()
						}
						p.over()
					})
				})
			}
		}
	}
}

// TestTheCopyChangesWhileItWaits does something to what was made of a file, before that is on SharePoint and the file is deleted there. The
// file does not go without it.
func TestTheCopyChangesWhileItWaits(t *testing.T) {
	const at = "open/in/old.txt"
	for name, does := range map[string]func(p *played, to string){
		"somebody writes to it": func(p *played, to string) {
			f, _ := p.opens(another, to)
			p.overwrites(f, "more")
			time.AfterFunc(20*time.Minute, f.Done)
		},
		"it gets a name of programs": func(p *played, to string) { p.renames(another, to, to+"~") },
		"it gets another name":       func(p *played, to string) { p.renames(another, to, "open/out/else.bin") },
		"it is replaced": func(p *played, to string) {
			p.writes(another, to+".tmp", "another")
			p.renames(another, to+".tmp", to)
		},
		"it is saved with a backup": func(p *played, to string) {
			p.renames(another, to, to+"~")
			p.writes(another, to, "edited")
			p.removes(another, to+"~")
		},
	} {
		for _, to := range []string{"open/out/old.txt", "open/out/pack.zip"} {
			for _, after := range []time.Duration{time.Second, 5 * time.Second} {
				t.Run(fmt.Sprintf("%s, %s, after %v", name, to, after), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := waitsStill(t)
						p.packed(at, to)
						p.c.with(func() {
							p.c.fail = func(what, at string) error {
								if what == "put" && !strings.Contains(at, "photo") {
									return ErrOffline
								}
								return nil
							}
						})
						go p.d.Remove(p.by(saver), at, nil)
						time.Sleep(after)
						does(p, to)
						time.Sleep(9 * time.Minute)
						expect(t, "the server, without what was made of it", p.c.has(at), "old")
						// The end does not wait for what cannot go out.
						began := time.Now()
						p.d.Settle(t.Context())
						if took := time.Since(began); took > time.Minute {
							t.Errorf("the end waited for %v", took)
						}
						time.Sleep(10 * time.Minute)
						if _, err := p.d.Lookup(t.Context(), at); err != nil {
							t.Errorf("it is not there again: %v", err)
						}
						p.over()
					})
				})
			}
		}
	}
}

// TestNobodyKnowsWhoDeletes has a file packed and deleted on Windows, which does not say which program deletes. The archive takes minutes. A
// file that nobody has read does not wait for that.
func TestNobodyKnowsWhoDeletes(t *testing.T) {
	for _, after := range []time.Duration{time.Second, 30 * time.Second} {
		t.Run(after.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				p.packed("open/in/old.txt", "open/pack.zip")
				p.slowly(5 * time.Minute)
				time.Sleep(after)
				for _, at := range []string{"open/in/old.txt", "open/in/next.txt"} {
					if err := p.d.Remove(t.Context(), at, nil); err != nil {
						t.Fatal(err)
					}
				}
				for i := range 12 {
					// Others go on working.
					time.Sleep(10 * time.Second)
					p.writes(another, fmt.Sprintf("open/out/note%d.txt", i), "a note")
				}
				expect(t, "the archive after 2 minutes", p.c.has("open/pack.zip"), "nothing")
				expect(t, "what it was made of", p.c.has("open/in/old.txt"), "old")
				expect(t, "what nobody has read", p.c.has("open/in/next.txt"), "nothing")
				time.Sleep(10 * time.Minute)
				expect(t, "the archive in the end", p.c.has("open/pack.zip"), "made of it")
				expect(t, "what it was made of, in the end", p.c.has("open/in/old.txt"), "nothing")
				p.over()
			})
		})
	}
}

// TestTurnedOffWhileItWaits turns deleting or saving off while a deletion waits, and on again. The file is there again at once, and an order
// from before that counts for nothing.
func TestTurnedOffWhileItWaits(t *testing.T) {
	const at = "open/in/old.txt"
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("saving too %v", all), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				p.packed(at, "open/out/pack.zip")
				p.removes(saver, at)
				if p.d.AllowDeleting(nil); all {
					if err := p.d.Allow(nil, "", t.Logf); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := p.d.Lookup(t.Context(), at); err != nil {
					t.Errorf("it is not there again: %v", err)
				}
				if !p.back(at) {
					t.Errorf("nobody has heard of it: %+v", p.heard)
				} else if why := p.heard[0].Stays; !all && why != errTurned.Error() {
					t.Errorf("the reason is %q", why)
				}
				if all {
					if err := p.d.Allow([]string{"open"}, "", t.Logf); err != nil {
						t.Fatal(err)
					}
				}
				p.d.AllowDeleting([]string{"open"})
				time.Sleep(20 * time.Minute)
				expect(t, "the archive", p.c.has("open/out/pack.zip"), "made of it")
				expect(t, "the server", p.c.has(at), "old")
				p.over()
			})
		})
	}
}

// TestTurnedOffRightBeforeItGoes turns deleting off and on when all is ready, and the request only waits for something else at that place.
func TestTurnedOffRightBeforeItGoes(t *testing.T) {
	const at = "open/in/old.txt"
	synctest.Test(t, func(t *testing.T) {
		p := waitsStill(t)
		p.copies(60)
		p.removes(saver, at)
		o := p.d.out.Load()
		o.mu.Lock()
		a, h := o.aways[at], o.hold(false, at)
		o.mu.Unlock()
		over := make(chan error, 1)
		go func() {
			_, err := o.recycle(t.Context(), time.Now().Add(awaited), at, a.verdict.have, a.verdict.tag, a)
			over <- err
		}()
		time.Sleep(time.Second)
		p.d.AllowDeleting(nil)
		p.d.AllowDeleting([]string{"open"})
		o.mu.Lock()
		o.letGo(h)
		o.mu.Unlock()
		cannot(t, "deleting", <-over, errTurned)
		time.Sleep(20 * time.Minute)
		expect(t, "the server", p.c.has(at), "old")
		p.over()
	})
}

// TestTurnedOffWhileItGoes turns deleting off when the request is on its way. The file is not shown again only to go after that, and it is if
// the server says no.
func TestTurnedOffWhileItGoes(t *testing.T) {
	const at = "open/in/old.txt"
	for _, taken := range []bool{true, false} {
		t.Run(fmt.Sprintf("the server does it %v", taken), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, goes := waitsStill(t), make(chan bool)
				p.copies(60)
				p.removes(saver, at)
				p.c.with(func() {
					p.c.arrives = func(what, _ string) {
						if what == "recycle" {
							close(goes)
							time.Sleep(10 * time.Second)
							if !taken {
								// Somebody else saves it before the server comes to that.
								p.c.save(at, "theirs")
							}
						}
					}
				})
				<-goes
				p.d.AllowDeleting(nil)
				if _, err := p.d.Lookup(t.Context(), at); !errors.Is(err, ErrNotFound) {
					t.Errorf("it is shown while nobody knows: %v", err)
				}
				time.Sleep(time.Minute)
				expect(t, "whether a person heard that it stays", p.back(at), !taken)
				if _, err := p.d.Lookup(t.Context(), at); (err == nil) == taken {
					t.Errorf("after that: %v", err)
				}
				p.over()
			})
		})
	}
}

// TestTheFolderOfTheCopyIsNotMade has new files in a folder that SharePoint does not take, or without a network. The program hears that nothing
// was deleted, and the end does not wait.
func TestTheFolderOfTheCopyIsNotMade(t *testing.T) {
	const at = "open/in/old.txt"
	for _, why := range []error{ErrRefused, ErrOffline} {
		t.Run(why.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "folder" || what == "put" {
							return why
						}
						return nil
					}
				})
				if _, err := p.d.Mkdir(p.by(saver), "open/new"); err != nil {
					t.Fatal(err)
				}
				p.packed(at, "open/new/pack.zip")
				time.Sleep(10 * time.Second)
				cannot(t, "deleting", p.d.Remove(p.by(saver), at, nil), ErrBusy)
				if _, err := p.d.Lookup(t.Context(), at); err != nil {
					t.Errorf("it is hidden: %v", err)
				}
				// Each of the others gets one more try.
				began := time.Now()
				p.d.Settle(t.Context())
				if took := time.Since(began); took > 5*time.Minute {
					t.Errorf("the end waited for %v", took)
				}
				expect(t, "the server", p.c.has(at), "old")
				p.over()
			})
		})
	}
}

// TestManyDeletionsSideBySide has a program delete more files at a time than may wait.
func TestManyDeletionsSideBySide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var old []string
		for i := range 3 * mostPutOff {
			old = append(old, fmt.Sprintf("open/in/%03d.txt", i))
		}
		p := waitsStill(t, old...)
		p.copies(120)
		var all sync.WaitGroup
		for _, at := range old {
			all.Go(func() {
				if err := p.d.Remove(p.by(saver), at, nil); err != nil && !errors.Is(err, ErrBusy) {
					t.Error(err)
				}
			})
		}
		time.Sleep(brief + time.Second)
		o := p.d.out.Load()
		o.mu.Lock()
		waits, _ := o.putOff(saver)
		o.mu.Unlock()
		expect(t, "how many wait", waits, mostPutOff)
		all.Wait()
		p.over()
	})
}

// TestTheNameOfWhatIsDeleted gives the name of a file that waits for its deletion to something else. A program has heard that it is free.
func TestTheNameOfWhatIsDeleted(t *testing.T) {
	const at = "open/in/old.txt"
	for name, takes := range map[string]func(p *played) error{
		"a file of the server": func(p *played) error { return p.d.Rename(p.by(saver), "open/in/next.txt", at, true) },
		"a folder": func(p *played) error {
			_, err := p.d.Mkdir(p.by(saver), at)
			return err
		},
	} {
		for _, many := range []int{25, 100} {
			t.Run(fmt.Sprintf("%s, %d files before it", name, many), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := waitsStill(t)
					p.copies(many)
					p.removes(saver, at)
					began := time.Now()
					err := takes(p)
					if took := time.Since(began); took > awaited+15*time.Second {
						t.Errorf("the answer took %v", took)
					}
					if many < 50 && err != nil {
						t.Errorf("it is gone in a moment: %v", err)
					}
					if many > 50 {
						cannot(t, "it takes too long", err, errGoing)
					}
					time.Sleep(10 * time.Minute)
					if err != nil {
						if err := takes(p); err != nil {
							t.Errorf("after that: %v", err)
						}
					}
					time.Sleep(time.Minute)
					want := "next"
					if name == "a folder" {
						want = "nothing"
						p.c.with(func() { expect(t, "the folder", p.c.folders[at], true) })
					}
					expect(t, "the server", p.c.has(at), want)
					p.over()
				})
			})
		}
	}
}

// TestSavedAfterItWasCalledOff turns deleting off and on while a deletion waits, so that the file is there again with a program in it. Later somebody else
// saves the file, and the drive lets go of its draft while the program still has it open. What the program writes after that has to be somewhere.
func TestSavedAfterItWasCalledOff(t *testing.T) {
	const at = "open/in/old.txt"
	for _, deleted := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted %v", deleted), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				f, _ := p.shows(another, at)
				p.packed(at, "open/pack.zip")
				p.slowly(5 * time.Minute)
				if deleted {
					p.removes(saver, at)
				}
				p.overwrites(f, "first")
				p.d.AllowDeleting(nil)
				time.Sleep(time.Second)
				p.d.AllowDeleting([]string{"open"})
				time.Sleep(3 * time.Minute)
				expect(t, "the server, after it was called off", p.c.has(at), "first")
				p.c.save(at, "theirs")
				for range 8 {
					time.Sleep(time.Minute)
					p.d.Rest()
					p.d.names(t, "open/in")
				}
				expect(t, "the archive", p.c.has("open/pack.zip"), "made of it")
				p.overwrites(f, "the work of a day")
				f.Done()
				time.Sleep(10 * time.Minute)
				if !p.anywhere("the work of a day") {
					t.Errorf("what was saved is nowhere: %q", p.c.names())
				}
			})
		})
	}
}

// TestDeletedOnceMore has a file deleted, called off, and deleted once more while the first judge is still waiting. What was saved in it has
// to be there if the second deletion fails.
func TestDeletedOnceMore(t *testing.T) {
	const at = "open/in/old.txt"
	for _, off := range []bool{false, true} {
		for _, after := range []time.Duration{4 * time.Minute, 5 * time.Minute, 330 * time.Second} {
			t.Run(fmt.Sprintf("called off in between %v, once more after %v", off, after), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := waitsStill(t)
					defer p.over()
					f, _ := p.shows(another, at)
					p.packed(at, "open/pack.zip")
					p.slowly(5 * time.Minute)
					if off {
						p.removes(saver, at)
					}
					p.overwrites(f, "first")
					if off {
						p.d.AllowDeleting(nil)
						time.Sleep(time.Second)
						p.d.AllowDeleting([]string{"open"})
					}
					time.Sleep(after)
					// The program goes on with others.
					for i := range 90 {
						p.writes(saver, fmt.Sprintf("open/out/later%03d.jpg", i), "a photo")
					}
					p.removes(saver, at)
					p.c.with(func() {
						p.c.fail = func(what, _ string) error {
							if what == "recycle" {
								return ErrLocked
							}
							return nil
						}
					})
					p.overwrites(f, "the work of a day")
					f.Done()
					time.Sleep(20 * time.Minute)
					if !p.back(at) {
						t.Errorf("nobody heard: %+v", p.heard)
					}
					expect(t, "here", p.d.has(t, at), "the work of a day")
					expect(t, "the server", p.c.has(at), "the work of a day")
				})
			})
		}
	}
}

// TestTheCopyIsInAnotherLibrary has the copy in another library, while a large file of the same program goes out in the first one. The copy changes
// before that is there.
func TestTheCopyIsInAnotherLibrary(t *testing.T) {
	const at = "open/in/old.txt"
	for name, does := range map[string]func(p *played, to string){
		"nothing": func(p *played, to string) {},
		"somebody writes to it": func(p *played, to string) {
			f, _ := p.opens(another, to)
			p.overwrites(f, "more")
			// It goes on writing.
			_, _ = f.WriteAt(p.Context(), []byte("m"), 0)
			time.AfterFunc(20*time.Minute, f.Done)
		},
		"it gets a name of programs": func(p *played, to string) { p.renames(another, to, to+"~") },
		"it gets another name":       func(p *played, to string) { p.renames(another, to, "open/out/else.bin") },
		"it is saved with a backup": func(p *played, to string) {
			p.renames(another, to, to+"~")
			p.writes(another, to, "edited")
			p.removes(another, to+"~")
		},
		"its library is closed": func(p *played, to string) {
			if err := p.d.Allow(nil, "", p.Logf); err != nil {
				p.Fatal(err)
			}
			_, _ = p.d.Rescue(p.TempDir())
		},
	} {
		for _, to := range []string{"open/out/old.txt", "open/out/pack.zip"} {
			t.Run(fmt.Sprintf("%s, %s", name, to), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p, q := waitsStill(t), play(t, t.TempDir())
					defer p.over()
					defer q.over()
					q.c.with(func() {
						q.c.folders["open/out"] = true
						// No copy gets there.
						q.c.arrives = nil
						q.c.slow = time.Minute
					})
					p.d.Others = func() []*Drive { return []*Drive{p.d, q.d} }
					p.c.with(func() {
						p.c.arrives = func(what, at string) {
							if strings.Contains(at, "large") {
								time.Sleep(3 * time.Minute)
							}
						}
					})
					f, _ := p.opens(saver, at)
					p.reads(f)
					f.Done()
					p.writes(saver, "open/out/large.iso", "large")
					// The other library is behind with others.
					for i := range 30 {
						q.writes(another, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
					}
					time.Sleep(time.Second)
					q.writes(saver, to, "made of it")
					p.removes(saver, at)
					time.Sleep(5 * time.Second)
					arrived := func() bool {
						return q.c.got("made of it") || q.c.got("edited") || q.c.got("more") || q.c.got("more"[:4])
					}
					if arrived() {
						t.Fatal("the copy is there too early for this test")
					}
					does(q, to)
					for range 30 * 60 {
						time.Sleep(time.Second)
						if p.c.has(at) == "nothing" {
							break
						}
					}
					if p.c.has(at) == "nothing" && !arrived() {
						t.Errorf("the file is deleted, and no version of its copy was ever on SharePoint: %q", q.c.names())
					}
					t.Logf("deleted %v, the copy arrived %v, back %v", p.c.has(at) == "nothing", arrived(), p.back(at))
				})
			})
		}
	}
}

// TestTheCopyIsThereAndGetsABackup has the copy arrive while another file still waits. Then an editor saves the copy and keeps a backup as copy~, as emacs
// does. All of it is on SharePoint, and so the old file goes.
func TestTheCopyIsThereAndGetsABackup(t *testing.T) {
	const at, to = "open/in/old.txt", "open/out/copy.txt"
	for name, does := range map[string]func(p *played){
		"nothing": func(p *played) {},
		"a backup stays": func(p *played) {
			p.renames(another, to, to+"~")
			p.writes(another, to, "edited")
		},
		"a backup goes": func(p *played) {
			p.renames(another, to, to+"~")
			p.writes(another, to, "edited")
			p.removes(another, to+"~")
		},
		"a backup.bak": func(p *played) {
			p.renames(another, to, to+".bak")
			p.writes(another, to, "edited")
		},
		"put away": func(p *played) {
			p.renames(another, to, to+"~")
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				p.c.with(func() {
					p.c.arrives = func(what, at string) {
						if strings.Contains(at, "large") {
							time.Sleep(3 * time.Minute)
						}
					}
				})
				f, _ := p.opens(saver, at)
				p.reads(f)
				f.Done()
				p.writes(saver, "open/out/large.iso", "large")
				p.c.with(func() { p.c.slow = 5 * time.Second })
				p.writes(saver, to, "made of it")
				p.removes(saver, at)
				time.Sleep(20 * time.Second)
				expect(t, "the copy", p.c.has(to), "made of it")
				does(p)
				time.Sleep(20 * time.Minute)
				expect(t, "the large one", p.c.has("open/out/large.iso"), "large")
				expect(t, "the old one", p.c.has(at), "nothing")
				p.mu.Lock()
				for _, h := range p.heard {
					t.Errorf("a person hears %+v", h)
				}
				p.mu.Unlock()
			})
		})
	}
}

// TestANewFolderGetsTheNameOfWhatIsDeleted gives a hidden file's name to a folder that is only here.
func TestANewFolderGetsTheNameOfWhatIsDeleted(t *testing.T) {
	const at = "open/in/old.txt"
	for _, inside := range []bool{false, true} {
		t.Run(fmt.Sprintf("with a file in it %v", inside), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				p.copies(25)
				p.removes(saver, at)
				if _, err := p.d.Mkdir(p.by(saver), "open/in/new"); err != nil {
					t.Fatal(err)
				}
				if inside {
					p.writes(saver, "open/in/new/a.txt", "a")
				}
				began := time.Now()
				err := p.d.Rename(p.by(saver), "open/in/new", at, false)
				t.Logf("after %v: %v", time.Since(began), err)
				if err != nil {
					t.Errorf("after %v: %v", time.Since(began), err)
				}
				time.Sleep(20 * time.Minute)
				p.c.with(func() { t.Logf("the folder %v", p.c.folders[at]) })
			})
		})
	}
}

// TestTheEndWithTheCopyElsewhere has the copy in another library without a network. The end waits for nothing.
func TestTheEndWithTheCopyElsewhere(t *testing.T) {
	const at = "open/in/old.txt"
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("side by side %v", both), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, q := waitsStill(t), play(t, t.TempDir())
				defer p.over()
				defer q.over()
				q.c.with(func() { q.c.folders["open/out"], q.c.slow = true, 2*time.Second })
				p.d.Others = func() []*Drive { return []*Drive{p.d, q.d} }
				f, _ := p.opens(saver, at)
				p.reads(f)
				f.Done()
				q.copies(60)
				q.writes(saver, "open/out/pack.zip", "made of it")
				p.removes(saver, at)
				q.c.with(func() { q.c.fail = func(string, string) error { return ErrOffline }; q.c.slow = 0 })
				time.Sleep(3 * time.Minute)
				began := time.Now()
				if both {
					go q.d.Settle(t.Context())
				} else {
					q.d.Settle(t.Context())
				}
				p.d.Settle(t.Context())
				if took := time.Since(began); took > 30*time.Second {
					t.Errorf("the end waited for %v", took)
				} else {
					t.Logf("it took %v", took)
				}
				time.Sleep(20 * time.Minute)
			})
		})
	}
}

// TestKilledAfterASaveInWhatIsDeleted has the drive end at once after something was saved in a file whose deletion waits. The next one has it.
func TestKilledAfterASaveInWhatIsDeleted(t *testing.T) {
	const at = "open/in/old.txt"
	for _, closed := range []bool{false, true} {
		for _, gone := range []bool{false, true} {
			t.Run(fmt.Sprintf("closed %v, deleted before the end %v", closed, gone), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					dir := t.TempDir()
					p := play(t, dir)
					p.c.with(func() { p.c.folders["open/in"], p.c.folders["open/out"] = true, true })
					p.c.save(at, "old")
					looks(t, p.d)
					p.copies(60)
					f, _ := p.shows(another, at)
					p.removes(saver, at)
					p.overwrites(f, "the work of a day")
					if closed {
						f.Done()
					}
					if gone {
						time.Sleep(5 * time.Minute)
						expect(t, "the server", p.c.has(at), "nothing")
					}
					was := map[string][]byte{}
					for _, one := range left(t, dir) {
						was[one], _ = os.ReadFile(one)
					}
					if !closed {
						f.Done()
					}
					p.c.with(func() { p.c.fail = func(string, string) error { return ErrOffline } })
					stops(t, p.d)
					time.Sleep(20 * time.Minute)
					for _, one := range left(t, dir) {
						os.Remove(one)
					}
					for one, data := range was {
						if err := os.WriteFile(one, data, 0o600); err != nil {
							t.Fatal(err)
						}
					}
					p.c.with(func() { p.c.fail = nil })
					next := &played{T: t, c: p.c}
					next.start(dir)
					defer next.over()
					time.Sleep(20 * time.Minute)
					want := "the work of a day"
					if gone {
						want = "nothing"
					}
					expect(t, "the server", next.c.has(at), want)
				})
			})
		}
	}
}

// TestTheCopyChangesWhileTheNextWaits has a program make an archive of a file and a list in its folder, and delete the file. The list may be the
// next version of the file, and until that has arrived something happens to the archive.
func TestTheCopyChangesWhileTheNextWaits(t *testing.T) {
	const at, to = "open/in/old.txt", "open/pack.zip"
	for name, does := range map[string]func(p *played){
		"nothing": func(p *played) {},
		"somebody writes to it": func(p *played) {
			f, _ := p.opens(another, to)
			p.overwrites(f, "more")
			_, _ = f.WriteAt(p.Context(), []byte("m"), 0)
			time.AfterFunc(20*time.Minute, f.Done)
		},
		"it gets a name of programs": func(p *played) { p.renames(another, to, to+"~") },
		"it is saved with a backup": func(p *played) {
			p.renames(another, to, to+"~")
			p.writes(another, to, "edited")
			p.removes(another, to+"~")
		},
	} {
		for _, who := range []int{saver, 0} {
			t.Run(fmt.Sprintf("%s, deleted by %d", name, who), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := waitsStill(t)
					defer p.over()
					p.c.with(func() {
						p.c.arrives = func(what, at string) {
							switch {
							case what != "put":
							case strings.Contains(at, "pack"):
								time.Sleep(5 * time.Minute)
							default:
								time.Sleep(20 * time.Second)
							}
						}
					})
					// Others are in front of both.
					for i := range 12 {
						p.writes(another, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
					}
					time.Sleep(3 * time.Second)
					f, _ := p.opens(saver, at)
					p.reads(f)
					f.Done()
					p.writes(saver, to, "made of it")
					time.Sleep(time.Second)
					// Without a number only a name of programs counts.
					list := "open/in/list.txt"
					if who == 0 {
						list = "open/in/list.tmp"
					}
					p.writes(saver, list, "a list")
					p.removes(who, at)
					if who == 0 {
						time.AfterFunc(10*time.Second, func() { p.renames(saver, list, "open/in/list.txt") })
					}
					time.Sleep(3 * time.Second)
					does(p)
					arrived := func() bool { return p.c.got("made of it") || p.c.got("edited") || p.c.got("more") }
					for range 30 * 60 {
						time.Sleep(time.Second)
						if p.c.has(at) == "nothing" {
							break
						}
					}
					if p.c.has(at) == "nothing" && !arrived() {
						t.Errorf("the file is deleted, and no version of its copy was ever on SharePoint: %q", p.c.names())
					}
					t.Logf("deleted %v, the copy arrived %v, back %v", p.c.has(at) == "nothing", arrived(), p.back(at))
				})
			})
		}
	}
}

// TestTheEndWithTheCopyOpen has the copy in this library or in another one. A program goes on writing to it, or it has the name of a
// backup. Then a person sends all that there is, which the service does side by side for all libraries. Nothing more can go out.
func TestTheEndWithTheCopyOpen(t *testing.T) {
	const at, to = "open/in/old.txt", "open/out/copy.txt"
	for _, two := range []bool{false, true} {
		for _, open := range []bool{false, true} {
			t.Run(fmt.Sprintf("in another library %v, open %v", two, open), func(t *testing.T) {
				slowest := time.Duration(0)
				for range 3 {
					synctest.Test(t, func(t *testing.T) {
						p := waitsStill(t)
						defer p.over()
						q := p
						all := []*Drive{p.d}
						if two {
							q = play(t, t.TempDir())
							defer q.over()
							q.c.with(func() { q.c.folders["open/out"] = true })
							all = append(all, q.d)
						}
						p.d.Others = func() []*Drive { return all }
						f, _ := p.opens(saver, at)
						p.reads(f)
						f.Done()
						q.copies(30)
						q.writes(saver, to, "made of it")
						p.removes(saver, at)
						if open {
							f, _ := q.opens(another, to)
							p.overwrites(f, "more")
							_, _ = f.WriteAt(p.Context(), []byte("m"), 0)
							time.AfterFunc(20*time.Minute, f.Done)
						} else {
							q.renames(another, to, to+"~")
						}
						time.Sleep(2 * time.Minute)
						if _, err := p.d.Lookup(t.Context(), at); err == nil {
							t.Fatal("it does not wait any more")
						}
						began := time.Now()
						ctx, stop := context.WithTimeout(t.Context(), 5*time.Minute)
						defer stop()
						var both sync.WaitGroup
						for _, d := range all {
							both.Go(func() { d.Settle(ctx) })
						}
						both.Wait()
						slowest = max(slowest, time.Since(began))
						time.Sleep(20 * time.Minute)
					})
				}
				if slowest > 30*time.Second {
					t.Errorf("sending waited for %v", slowest)
				}
			})
		}
	}
}

// TestALogGoesOnWhileItWaits has a program that keeps a log open and writes to that every few seconds, and deletes a file that it has never read. What
// was only written lately holds that up for a minute at most.
func TestALogGoesOnWhileItWaits(t *testing.T) {
	const at, log = "open/in/next.txt", "open/out/run.log"
	for _, who := range []int{saver, 0} {
		t.Run(fmt.Sprint("deleted by ", who), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				p.copies(60)
				p.writes(saver, log, "it begins\n")
				p.removes(who, at)
				f, _ := p.opens(saver, log)
				began := time.Now()
				for i := range 90 {
					if _, err := f.WriteAt(t.Context(), []byte("a line\n"), int64(10+7*i)); err != nil {
						t.Fatal(err)
					}
					time.Sleep(10 * time.Second)
				}
				f.Done()
				t.Logf("after %v: the server has %q, a person heard %v", time.Since(began), p.c.has(at), p.back(at))
				expect(t, "the server", p.c.has(at), "nothing")
			})
		})
	}
}

// inParts is a server that takes some files in pieces, as SharePoint does with large ones: an empty file takes the name first.
type inParts struct {
	*cabinet
	// large says which, slowly is how long the pieces are on their way, and breaks what comes of them in the end.
	large  func(p string) bool
	slowly time.Duration
	breaks func() error
}

func (c *inParts) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	if !c.large(p) {
		return c.cabinet.Put(ctx, p, content, size, base, part, keep)
	}
	if part.Tag == "" {
		if part.Tag = base; base == "" {
			c.mu.Lock()
			if c.files[p] != nil {
				c.mu.Unlock()
				return "", ErrConflict
			}
			part.Tag = c.store(p, nil).etag()
			c.mu.Unlock()
		}
		keep()
	}
	time.Sleep(c.slowly)
	c.mu.Lock()
	err := c.breaks()
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	return c.cabinet.Put(ctx, p, content, size, part.Tag, part, keep)
}

// TestALargeCopyBreaksOff copies a large file elsewhere and deletes the first one, as mv does. The connection breaks off in the middle of the
// copy, when only the empty file that goes before it is there.
func TestALargeCopyBreaksOff(t *testing.T) {
	const at = "open/in/old.txt"
	for _, to := range []string{"open/out/old.txt", "open/out/pack.zip"} {
		for _, takes := range []time.Duration{10 * time.Second, time.Minute} {
			t.Run(fmt.Sprintf("%s, breaks off after %v", to, takes), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					c.with(func() { c.folders["open/in"], c.folders["open/out"] = true, true })
					c.save(at, "old")
					r := &inParts{cabinet: c, large: func(p string) bool { return p == to }, slowly: takes, breaks: func() error { return fmt.Errorf("the connection broke off: %w", ErrOffline) }}
					d := New(r, NewMemory(1<<20), nil, "x")
					p := &played{T: t, c: c, d: d}
					d.Brake, d.Trouble = &counter{}, func(tr Trouble) { p.mu.Lock(); p.heard = append(p.heard, tr); p.mu.Unlock() }
					if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting([]string{"open"})
					looks(t, d)
					d.names(t, "open/in")
					f, _ := p.opens(saver, at)
					p.reads(f)
					f.Done()
					p.writes(saver, to, "made of it")
					time.Sleep(time.Second)
					began := time.Now()
					err := d.Remove(p.by(saver), at, nil)
					t.Logf("the program hears %v after %v", err, time.Since(began))
					for range 30 * 60 {
						time.Sleep(time.Second)
						if c.has(at) == "nothing" {
							break
						}
					}
					if c.has(at) == "nothing" && !p.c.got("made of it") {
						t.Errorf("after %v it is deleted, and its copy on the server has %q", time.Since(began), c.has(to))
					}
					t.Logf("the server has %q, back %v", c.has(at), p.back(at))
					c.with(func() { r.breaks = func() error { return nil } })
					p.over()
				})
			})
		}
	}
}

// TestTheCopyTakesTheNameOfAnother has a program make something new out of a file, delete that, and give the new one the name of a file that
// is on the server already. The server does not take that one, because somebody has it open.
func TestTheCopyTakesTheNameOfAnother(t *testing.T) {
	const at, tmp, to = "open/in/old.txt", "open/out/all.new", "open/out/all.zip"
	synctest.Test(t, func(t *testing.T) {
		p := waitsStill(t, to)
		defer p.over()
		p.c.with(func() {
			p.c.slow = 2 * time.Second
			p.c.fail = func(what, at string) error {
				if what == "put" && strings.Contains(at, "all.") {
					return ErrLocked
				}
				return nil
			}
		})
		f, _ := p.opens(saver, at)
		p.reads(f)
		f.Done()
		for i := range 40 {
			time.Sleep(50 * time.Millisecond)
			p.writes(saver, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
		}
		p.writes(saver, tmp, "made of it")
		began := time.Now()
		err := p.d.Remove(p.by(saver), at, nil)
		t.Logf("the program hears %v after %v", err, time.Since(began))
		if err != nil {
			if !errors.Is(err, ErrBusy) {
				t.Error(err)
			}
		}
		p.renames(saver, tmp, to)
		for range 30 * 60 {
			time.Sleep(time.Second)
			if p.c.has(at) == "nothing" {
				break
			}
		}
		if p.c.has(at) == "nothing" && !p.c.got("made of it") {
			t.Errorf("after %v it is deleted, and the server has %q in the other one", time.Since(began), p.c.has(to))
		}
		t.Logf("the server has %q, back %v", p.c.has(at), p.back(at))
	})
}

// TestOneGoesOnWritingToAnOlderVersion has a program write to a file, and somebody else save it after that. A second program opens that version, and a third one
// deletes it. While the deletion waits, the first one goes on writing for some minutes, and the second one saves something too.
func TestOneGoesOnWritingToAnOlderVersion(t *testing.T) {
	const at, work, theirs = "open/in/old.txt", "the work of a day", "the work of a night"
	const second = 9
	for _, both := range []bool{false, true} {
		for _, stays := range []bool{false, true} {
			t.Run(fmt.Sprintf("the second one saves too %v, the server says no %v", both, stays), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := waitsStill(t)
					defer p.over()
					f, _ := p.shows(another, at)
					p.overwrites(f, "first")
					time.Sleep(time.Minute)
					p.c.save(at, "theirs")
					for range 12 {
						time.Sleep(time.Minute)
						p.d.Rest()
						p.d.names(t, "open/in")
					}
					expect(t, "here", p.d.has(t, at), "theirs")
					g, _ := p.shows(second, at)
					p.c.with(func() { p.c.slow = 2 * time.Second })
					for i := range 40 {
						time.Sleep(50 * time.Millisecond)
						p.writes(saver, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
					}
					err := p.d.Remove(p.by(saver), at, nil)
					t.Logf("the program hears %v", err)
					if err != nil {
						if !errors.Is(err, ErrBusy) {
							t.Error(err)
						}
						f.Done()
						g.Done()
						return
					}
					if stays {
						p.c.with(func() {
							p.c.fail = func(what, _ string) error {
								if what == "recycle" {
									return ErrLocked
								}
								return nil
							}
						})
					}
					if both {
						p.overwrites(g, theirs)
						g.Done()
					}
					for i := range 30 {
						if _, err := f.WriteAt(t.Context(), []byte(work), int64(i*len(work))); err != nil {
							t.Fatal(err)
						}
						time.Sleep(10 * time.Second)
					}
					if err := f.Flush(); err != nil {
						t.Error(err)
					}
					f.Done()
					if !both {
						g.Done()
					}
					time.Sleep(20 * time.Minute)
					first, other := false, false
					p.c.with(func() {
						for name, one := range p.c.files {
							if !strings.Contains(name, "photo") {
								t.Logf("the server has %s: %.40q", name, one.data)
							}
							// The history counts too.
							for i, old := range append([]string{string(one.data)}, one.older...) {
								if i > 0 && !strings.Contains(name, "photo") {
									t.Logf("  and before that %.40q", old)
								}
								first = first || strings.Contains(old, work)
								other = other || old == theirs
							}
						}
					})
					if !first {
						t.Error("what the first one saved is nowhere")
					}
					if both && !other && p.c.has(at) != "nothing" {
						t.Error("the file stays, and what the second one saved in it is nowhere")
					}
					if !stays && p.c.has(at) == "theirs" {
						t.Errorf("the deletion did not take place, and nothing was in its way")
					}
					p.mu.Lock()
					for _, h := range p.heard {
						t.Logf("a person hears %+v", h)
						if strings.Contains(h.Stays, errAgain.Error()) {
							t.Errorf("a person hears a reason that is none: %q", h.Stays)
						}
					}
					p.mu.Unlock()
				})
			})
		}
	}
}

// TestOpenedWithoutATag has a program open a file from a listing without tags, as those out of the index for a while. Then the folder is listed
// with tags, and another program deletes the file or puts it out of the way. Nobody else has ever saved it.
func TestOpenedWithoutATag(t *testing.T) {
	const at = "open/in/old.txt"
	for _, does := range []string{"goes", "stays", "a backup"} {
		t.Run(does, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				p.d.names(t, "open/in")
				p.d.mu.Lock()
				have := p.d.folders["open/in"]
				e := have.byName["old.txt"]
				e.ETag = ""
				have.byName["old.txt"] = e
				p.d.mu.Unlock()
				f, _ := p.shows(another, at)
				for range 3 {
					time.Sleep(time.Minute)
					p.d.Rest()
					p.d.names(t, "open/in")
				}
				if does == "a backup" {
					p.renames(saver, at, at+".bak")
				} else {
					p.c.with(func() { p.c.slow = 2 * time.Second })
					for i := range 60 {
						time.Sleep(50 * time.Millisecond)
						p.writes(saver, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
					}
					p.removes(saver, at)
					if does == "stays" {
						p.c.with(func() {
							p.c.fail = func(what, _ string) error {
								if what == "recycle" {
									return ErrLocked
								}
								return nil
							}
						})
					}
				}
				p.overwrites(f, "the work of a day")
				f.Done()
				time.Sleep(20 * time.Minute)
				for _, name := range p.c.names() {
					t.Logf("the server has %s", name)
					if strings.Contains(name, "conflict") {
						t.Errorf("a conflict, and nobody else has saved it: %s", name)
					}
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				for _, h := range p.heard {
					t.Logf("a person hears %+v", h)
				}
			})
		})
	}
}

// inHand counts the open files of what is here of a file and those that can write to it, and says whether the drive hides it.
func (p *played) inHand(at string) (users, hands int, hides bool) {
	o := p.d.out.Load()
	o.mu.Lock()
	defer o.mu.Unlock()
	one := o.at(at)
	if one != nil {
		users, hands = one.users, one.hands
	}
	return users, hands, !o.inHand(at, one)
}

// TestDeletedAfterItWasSavedHere has a program copy a file elsewhere while many others go out, and delete the first one. That was saved
// here a minute ago, or not, and somebody has read it since. Nobody can write to it, and so it is hidden.
func TestDeletedAfterItWasSavedHere(t *testing.T) {
	const at, to = "open/in/plan.txt", "open/out/plan.txt"
	for _, saved := range []bool{false, true} {
		// Windows opens a file to delete it, and does not say who does.
		for _, handle := range []bool{false, true} {
			t.Run(fmt.Sprintf("saved here %v, opened to be deleted %v", saved, handle), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var p *played
					if saved {
						p = waitsStill(t)
						p.writes(saver, at, "the plan")
						time.Sleep(time.Minute)
					} else {
						p = waitsStill(t, at)
					}
					defer p.over()
					for range 3 {
						f, _ := p.shows(saver, at)
						f.Done()
					}
					if users, hands, hides := p.inHand(at); users != 0 || hands != 0 || !hides {
						t.Errorf("nobody has it open: %d have, %d can write to it, it can be hidden %v", users, hands, hides)
					}
					p.copies(60)
					time.Sleep(50 * time.Millisecond)
					p.writes(saver, to, "made of it")
					who := saver
					var h *File
					if handle {
						who = 0
						h, _ = p.shows(saver, at)
					}
					began := time.Now()
					err := p.d.Remove(p.by(who), at, nil)
					took := time.Since(began)
					if h != nil {
						h.Done()
					}
					if err != nil || took > brief+time.Second {
						t.Errorf("deleting: %v after %v", err, took)
					}
				})
			})
		}
	}
}

// TestClosedWhileItWasHidden has a program close a file that it could write to while that is hidden, since another one was about to save
// the next version of it. SharePoint does not delete it, and it is there again. Nobody has it open then.
func TestClosedWhileItWasHidden(t *testing.T) {
	const at, next = "open/in/old.txt", "open/in/old.new"
	for _, how := range []string{"it closes", "it writes and closes", "it writes, and closes once it is there again"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := waitsStill(t)
				defer p.over()
				f, _ := p.opens(another, at)
				g, _ := p.opens(saver, at)
				g.Done()
				p.writes(saver, next, "the next one")
				if err := p.d.Remove(p.by(saver), at, nil); err != nil {
					t.Fatal(err)
				}
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "recycle" {
							return ErrLocked
						}
						return nil
					}
				})
				if how != "it closes" {
					p.overwrites(f, "the work of a day")
				}
				if how != "it writes, and closes once it is there again" {
					f.Done()
				}
				time.Sleep(20 * time.Minute)
				if !p.back(at) {
					t.Fatal("it is not there again")
				}
				p.c.with(func() { p.c.fail = nil })
				if how == "it writes, and closes once it is there again" {
					f.Done()
					time.Sleep(20 * time.Minute)
				}
				if users, hands, hides := p.inHand(at); !hides {
					t.Errorf("nobody has it open: %d have, %d can write to it, and it is not hidden", users, hands)
				}
			})
		})
	}
}

// TestALargeCopyBreaksOffBeforeTheEnd is the same with a drive that ends when only the empty file is there. The next one knows from the disk that
// this is not the copy yet.
func TestALargeCopyBreaksOffBeforeTheEnd(t *testing.T) {
	const at, to = "open/in/old.txt", "open/out/old.txt"
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.with(func() { c.folders["open/in"], c.folders["open/out"] = true, true })
		c.save(at, "old")
		breaks := func() error { return fmt.Errorf("the connection broke off: %w", ErrOffline) }
		r := &inParts{cabinet: c, large: func(p string) bool { return p == to }, slowly: 5 * time.Second, breaks: breaks}
		start := func() *played {
			d := New(r, NewMemory(1<<20), nil, "x")
			p := &played{T: t, c: c, d: d}
			d.Brake, d.Trouble = &counter{}, func(tr Trouble) { p.mu.Lock(); p.heard = append(p.heard, tr); p.mu.Unlock() }
			if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			d.AllowDeleting([]string{"open"})
			looks(t, d)
			d.names(t, "open/in")
			return p
		}
		p := start()
		p.writes(saver, to, "made of it")
		time.Sleep(20 * time.Second)
		if got := c.has(to); got != "" {
			t.Fatalf("the server has %q, and not only the empty file", got)
		}
		stops(t, p.d)
		p = start()
		if err := p.d.Remove(p.by(another), at, nil); err != nil {
			t.Logf("the program hears %v", err)
		}
		for range 30 * 60 {
			time.Sleep(time.Second)
			if c.has(at) == "nothing" && c.has(to) == "" {
				t.Fatal("it is deleted, and the server has only the empty file")
			}
		}
		c.with(func() { r.breaks = func() error { return nil } })
		time.Sleep(time.Hour)
		expect(t, "the copy", c.has(to), "made of it")
		p.over()
	})
}
