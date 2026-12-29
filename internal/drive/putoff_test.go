package drive

import (
	"errors"
	"fmt"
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
	p.c.with(func() { p.c.fail = nil })
	stops(p.T, p.d)
	time.Sleep(time.Hour)
}

// back says whether a person has heard that a file was not deleted.
func (p *played) back(at string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.heard, func(h Trouble) bool { return h.Path == at && h.Stays != "" })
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
						f, _ := p.opens(another, at)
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
