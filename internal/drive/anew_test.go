package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestTheOpenFolderIsNamedAnewAndMore: the same, and the drive starts again before the person opens the folder by its new name, or SharePoint does
// not answer at that moment. What was saved still is the next version of each file, and no second one.
func TestTheOpenFolderIsNamedAnewAndMore(t *testing.T) {
	const doc, notes, made = "/team/may/Plan of May.docx", "/team/may/Notes.docx", "/team/may/New.txt"
	for _, how := range []string{"it starts again", "it starts again with the new name", "it starts again and more is saved", "one request fails", "there is no network"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				c.folders["open/team"], c.folders["open/team/may"] = true, true
				c.save("open"+doc, wordy("one"))
				c.save("open"+notes, wordy("one"))
				d, _ := bench(t, c, dir)
				defer func() { finish(t, d) }()
				defer time.Sleep(time.Hour)
				last := "two"
				allow := func(folders ...string) {
					d.Trouble = func(what Trouble) {
						if what.Gone {
							t.Errorf("a person hears that it was deleted: %+v", what)
						}
					}
					if err := d.Allow(folders, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting(folders)
					runsHere(d, func(int) bool { return true })
				}
				starts := func(folders ...string) {
					// It ends as with a crash: the next one has what is on the disk at this moment, and nothing else.
					again := t.TempDir()
					if err := os.CopyFS(again, os.DirFS(dir)); err != nil {
						t.Fatal(err)
					}
					finish(t, d)
					dir = again
					d = New(c, NewMemory(1<<20), nil, "x")
					d.Brake = &counter{}
					allow(folders...)
					waitsFor(d, 2*time.Minute)
				}
				runsHere(d, func(int) bool { return true })
				for _, at := range []string{"", "open", "open/team", "open/team/may"} {
					d.names(t, at)
				}
				_, _ = opensInWord(t, d, "open"+doc, 7), opensInWord(t, d, "open"+notes, 8)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may")
				for program, at := range map[int]string{7: doc, 8: notes} {
					if err := savesInWord(t, d, "open"+at, "two", program); err != nil {
						t.Fatal(err)
					}
				}
				f, err := d.Create(By(t.Context(), 8), "open"+made, true)
				if err != nil {
					t.Fatal(err)
				}
				put(t, f.Shared(), "new")
				shut(t, f)
				waitsFor(d, 10*time.Minute)
				switch how {
				case "it starts again":
					starts("open")
					allow("new", "open")
				case "it starts again with the new name":
					starts("new", "open")
				case "it starts again and more is saved":
					starts("open")
					waitsFor(d, 20*time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					last = "three"
					for program, at := range map[int]string{7: doc, 8: notes} {
						if err := savesInWord(t, d, "open"+at, last, program); err != nil {
							t.Fatal(err)
						}
					}
					waitsFor(d, 20*time.Minute)
					allow("new", "open")
				case "one request fails":
					c.with(func() {
						c.fail = func(what, _ string) error {
							if what == "where" {
								c.fail = nil
								return ErrOffline
							}
							return nil
						}
					})
					allow("new", "open")
				case "there is no network":
					c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
					allow("new", "open")
					time.Sleep(time.Minute)
					c.with(func() { c.fail = nil })
				}
				waitsFor(d, 30*time.Minute)
				expect(t, "the document", says(c, "new"+doc), last)
				expect(t, "the other one", says(c, "new"+notes), last)
				expect(t, "the new one", c.has("new"+made), "new")
				c.with(func() {
					for at := range c.files {
						if strings.HasPrefix(at, "open/") || strings.Contains(at, "(") {
							t.Errorf("there is %s too", at)
						}
					}
				})
				if left := d.Changes(); len(left) > 0 {
					t.Errorf("these wait: %+v", left)
				}
			})
		})
	}
}

// TestSavedInTheMomentOfANewName: a person saves a document again and again. Somebody gives the opened folder another name, and the next save is what
// finds that out. Nobody else has changed the document, and so there is one of it in the end, with the last text.
func TestSavedInTheMomentOfANewName(t *testing.T) {
	const notes = "open/team/may/Notes.txt"
	for how := range ways {
		for _, back := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, it gets its name back %v", how, back), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, notes)
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					files := len(texts(c))
					readBy(t, d, notes, 8)
					time.Sleep(20 * time.Second)
					if err := saves(t, d, notes, "one", how, 8); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					c.carry("open", "new")
					time.Sleep(2 * time.Second)
					if err := saves(t, d, notes, "two", how, 8); errors.Is(err, ErrNotFound) {
						t.Skip("the program hears that it is not there any more")
					} else if err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					now := "new"
					if back {
						c.carry("new", "open")
						now = "open"
						waitsFor(d, 20*time.Minute)
						sees(t, d, "", "open", "open/team", "open/team/may")
					} else if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 20*time.Minute)
					expect(t, "the file", c.has(now+"/team/may/Notes.txt"), "two")
					if all := texts(c); len(all) != files {
						t.Errorf("the server has %q", all)
					}
					if left := d.Changes(); len(left) > 0 {
						t.Errorf("these wait: %+v", left)
					}
				})
			})
		}
	}
}

// TestReadUnderTheNewName: something waits here for a folder that has another name. A person reads the document by the new name, which has the old
// text, opens the folder by that, and saves the document in another program. Both texts are there after that.
func TestReadUnderTheNewName(t *testing.T) {
	const notes, now = "open/team/may/Notes.txt", "new/team/may/Notes.txt"
	for how := range ways {
		for _, wait := range []time.Duration{0, 10 * time.Second, 10 * time.Minute} {
			t.Run(fmt.Sprintf("%d, %v after that", how, wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, notes)
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					c.with(func() { c.slow = 2 * time.Second })
					readBy(t, d, notes, 7)
					time.Sleep(time.Minute)
					c.carry("open", "new")
					waitsFor(d, time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may", "new", "new/team", "new/team/may")
					if err := saves(t, d, notes, "this waits", 0, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					readBy(t, d, now, 8)
					time.Sleep(time.Minute)
					if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting([]string{"new", "open"})
					time.Sleep(wait)
					if err := saves(t, d, now, "this is another one", how, 8); err != nil {
						// The person tries it once more.
						t.Log("saving:", err)
						time.Sleep(time.Minute)
						if err := saves(t, d, now, "this is another one", how, 8); err != nil {
							t.Fatal(err)
						}
					}
					waitsFor(d, time.Hour)
					for _, text := range []string{"this waits", "this is another one"} {
						if !c.got(text) {
							t.Errorf("%q never got there", text)
						}
						if wait > 0 && !isIn(c, text) {
							t.Errorf("%q is not there any more", text)
						}
					}
					if left := d.Changes(); len(left) > 0 {
						t.Errorf("these wait: %+v", left)
					}
				})
			})
		}
	}
}

// texts is what the server has in each file.
func texts(c *cabinet) map[string]string {
	all := map[string]string{}
	c.with(func() {
		for p, f := range c.files {
			all[p] = string(f.data)
		}
	})
	return all
}

// isIn says whether some file has a text now.
func isIn(c *cabinet, text string) bool {
	for _, is := range texts(c) {
		if is == text {
			return true
		}
	}
	return false
}

// TestTheSameTemporaryName: a program writes each version into a file with a name that is always the same, and gives that the name of the document.
// That has failed once in a folder that has another name now, and what it wrote is still there. In the moment in which all of the folder goes to its
// new place, the program saves another document there. Each document has its own text after that.
func TestTheSameTemporaryName(t *testing.T) {
	const a, b = "open/team/may/A.txt", "new/team/may/B.txt"
	for _, at := range []time.Duration{0, 500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 2 * time.Second, 3 * time.Second} {
		for _, between := range []time.Duration{0, 300 * time.Millisecond, time.Second} {
			t.Run(fmt.Sprintf("%v after that, %v between writing and renaming", at, between), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, a, "open/team/may/B.txt")
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					c.with(func() { c.slow = time.Second })
					readBy(t, d, a, 7)
					put := func(p, text string) error {
						f, err := d.Create(By(t.Context(), 7), p, false)
						if err != nil {
							return err
						}
						defer f.Done()
						_, err = f.Shared().WriteAt(t.Context(), []byte(text), 0)
						return errors.Join(err, f.Flush())
					}
					// This is left of a save that did not come to its end.
					if err := put("open/team/may/x.tmp", "the text of A"); err != nil {
						t.Fatal(err)
					}
					c.carry("open", "new")
					waitsFor(d, time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					waitsFor(d, 5*time.Minute)
					if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting([]string{"new", "open"})
					time.Sleep(at)
					if err := put(parent(b)+"/x.tmp", "the text of B"); err != nil {
						t.Skip("the program hears of it: ", err)
					}
					time.Sleep(between)
					if err := d.Rename(By(t.Context(), 7), parent(b)+"/x.tmp", b, true); err != nil {
						t.Log("the program hears of it:", err)
					}
					waitsFor(d, 30*time.Minute)
					if is := c.has(b); is == "the text of A" {
						t.Error("one document has the text of the other")
					}
				})
			})
		}
	}
}

// TestATemporaryFileInEachOfThem: a folder that a person has opened gets another name, and somebody makes a new one with the old name. A program that
// works in the first one has left a file of its own there, and another program saves a document in the second one, by a file with the same name.
// Windows does not say which of them gives it the name of the document. The document has the text that was written for it. That is so in whatever
// order the folders are listed again.
func TestATemporaryFileInEachOfThem(t *testing.T) {
	const a, b, tmp = "open/team/may/A.txt", "open/team/may/B.txt", "open/team/may/x.tmp"
	for i, order := range everyOrder([]string{"", "open", "open/team", "open/team/may"}) {
		first := []string{a, b}[i%2]
		t.Run(fmt.Sprintf("%s, %q", first, order), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, a)
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				put := func(p, text string, program int) {
					t.Helper()
					f, err := d.Create(By(t.Context(), program), p, false)
					if err != nil {
						t.Fatal(err)
					}
					defer f.Done()
					if _, err := f.Shared().WriteAt(t.Context(), []byte(text), 0); err != nil {
						t.Fatal(err)
					}
				}
				readBy(t, d, a, 7)
				put(tmp, "an old text", 7)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				c.with(func() { c.folders["open"], c.folders["open/team"], c.folders["open/team/may"] = true, true, true })
				c.save(b, "of somebody else")
				if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
					t.Fatal(err)
				}
				d.AllowDeleting([]string{"new", "open"})
				waitsFor(d, time.Minute)
				for _, p := range order {
					_, _ = d.List(By(t.Context(), 9), p)
					synctest.Wait()
					// Windows asks for the whole path, and nobody has listed what is above it.
					f, err := d.Open(By(t.Context(), 7), b)
					if err != nil {
						t.Fatalf("the program that works in the first one looks for what is in the second one, after %q: %v", p, err)
					}
					f.Done()
				}
				readBy(t, d, b, 8)
				texts, now := map[string]string{a: "the text of A", b: "the text of B"}, map[string]string{a: "new/team/may/A.txt", b: b}
				for p, program := first, map[string]int{a: 7, b: 8}; len(texts) > 0; {
					put(tmp, texts[p], program[p])
					time.Sleep(time.Second)
					if err := d.Rename(t.Context(), tmp, p, true); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					expect(t, p, c.has(now[p]), texts[p])
					delete(texts, p)
					// The other one is next.
					for p = range texts {
						break
					}
				}
			})
		})
	}
}

// everyOrder returns some names in every order.
func everyOrder(names []string) (all [][]string) {
	if len(names) == 0 {
		return [][]string{nil}
	}
	for i, name := range names {
		for _, rest := range everyOrder(slices.Delete(slices.Clone(names), i, i+1)) {
			all = append(all, append([]string{name}, rest...))
		}
	}
	return all
}

// TestAPartIsOpenedThere: a folder gets another name, and things could be saved in two folders in it. A person opens one of these under the new name, and
// the other one after that. What was saved in each goes out then.
func TestAPartIsOpenedThere(t *testing.T) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed %v", listed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				c.folders["work"], c.folders["work/alpha"], c.folders["work/beta"] = true, true, true
				c.save("work/alpha/Notes.txt", "one")
				c.save("work/beta/Notes.txt", "one")
				d := New(c, NewMemory(1<<20), nil, "x")
				d.Brake = &counter{}
				allow := func(folders ...string) {
					if err := d.Allow(folders, t.TempDir(), t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting(folders)
				}
				allow("work/alpha", "work/beta")
				runsHere(d, func(int) bool { return true })
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				sees(t, d, "", "work", "work/alpha", "work/beta")
				readBy(t, d, "work/alpha/Notes.txt", 7)
				readBy(t, d, "work/beta/Notes.txt", 8)
				time.Sleep(time.Minute)
				c.carry("work", "work 2027")
				waitsFor(d, time.Minute)
				if listed {
					sees(t, d, "", "work", "work/alpha", "work/beta")
				}
				for program, p := range map[int]string{7: "work/alpha/Notes.txt", 8: "work/beta/Notes.txt"} {
					if err := saves(t, d, p, "two", 1, program); err != nil {
						t.Fatal(err)
					}
				}
				waitsFor(d, 10*time.Minute)
				allow("work/alpha", "work/beta", "work 2027/alpha")
				waitsFor(d, 30*time.Minute)
				expect(t, "the one that is opened", c.has("work 2027/alpha/Notes.txt"), "two")
				expect(t, "the other one", c.has("work 2027/beta/Notes.txt"), "one")
				allow("work/alpha", "work/beta", "work 2027/alpha", "work 2027/beta")
				waitsFor(d, 30*time.Minute)
				expect(t, "the other one, opened too", c.has("work 2027/beta/Notes.txt"), "two")
				if left := d.Changes(); len(left) > 0 {
					t.Errorf("these wait: %+v", left)
				}
			})
		})
	}
}

// TestTheNextFolderWithThatName: a folder that a person has opened gets another name, and somebody makes a new one with the old name and a file of
// the same name in it. What a program here saves by the old path goes beside that. Then the second folder gets another name too, and what the program
// saves after that still is not written over the file of somebody else.
func TestTheNextFolderWithThatName(t *testing.T) {
	const notes = "open/team/may/Notes.txt"
	for how := range ways {
		for _, third := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, there is a third one %v", how, third), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, notes)
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					readBy(t, d, notes, 8)
					time.Sleep(time.Minute)
					again := func(text string) {
						c.with(func() { c.folders["open"], c.folders["open/team"], c.folders["open/team/may"] = true, true, true })
						c.save(notes, text)
					}
					allow := func(all ...string) {
						if err := d.Allow(all, "", t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(all)
						waitsFor(d, 30*time.Second)
					}
					c.carry("open", "newer")
					again("of the second folder")
					allow("newer", "open")
					sees(t, d, "", "open", "open/team", "open/team/may")
					if err := saves(t, d, notes, "mine", how, 8); err != nil {
						t.Log("saving:", err)
					}
					waitsFor(d, 5*time.Minute)
					c.carry("open", "new")
					if third {
						again("of the third folder")
					}
					allow("new", "newer", "open")
					for _, text := range []string{"mine, and more", "mine, and still more"} {
						if err := saves(t, d, notes, text, how, 8); err != nil {
							t.Log("saving:", err)
						}
						waitsFor(d, 10*time.Minute)
					}
					if !isIn(c, "of the second folder") || third && !isIn(c, "of the third folder") {
						t.Error("something of somebody else was written over")
					}
				})
			})
		}
	}
}

// opensAnew has a file waiting for the opened folder open, which is called new meanwhile, and then the person opens that one too.
func opensAnew(t *testing.T, d *Drive) {
	t.Helper()
	if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
		t.Fatal(err)
	}
	d.AllowDeleting([]string{"new", "open"})
}

// TestSavedSoonAfterOpeningTheNewName: a person opens the folder with its new name, and saves there under that name before the drive has found out where
// the file belongs that waits. Both are kept, also when it is the same program that has read the document by its new name after it had saved the other
// one: that text has never been on SharePoint, so no version there has it.
func TestSavedSoonAfterOpeningTheNewName(t *testing.T) {
	const notes, now = "open/team/may/Notes.txt", "new/team/may/Notes.txt"
	for try := range 2 * ways * 16 {
		how, wait, program := try%ways, time.Duration(try/ways%16)*750*time.Millisecond, 7+try/(16*ways)
		t.Run(fmt.Sprintf("program %d, %d, %v after that", program, how, wait), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, notes)
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				c.with(func() {
					c.slow = time.Second
					c.arrives = func(what, _ string) {
						if what == "where" {
							time.Sleep(time.Second)
						}
					}
				})
				readBy(t, d, notes, 7)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may", "new", "new/team", "new/team/may")
				if err := saves(t, d, notes, "this waits", 0, 7); err != nil {
					t.Fatal(err)
				}
				waitsFor(d, 5*time.Minute)
				readBy(t, d, now, program)
				time.Sleep(time.Minute)
				opensAnew(t, d)
				time.Sleep(wait)
				if err := saves(t, d, now, "this is another one", how, program); err != nil {
					// A program that hears this shows it, and the person saves once more.
					time.Sleep(time.Minute)
					if err := saves(t, d, now, "this is another one", how, program); err != nil {
						t.Fatal(err)
					}
				}
				waitsFor(d, time.Hour)
				for _, text := range []string{"this waits", "this is another one"} {
					if !isIn(c, text) {
						t.Errorf("%q is not there: %q", text, texts(c))
					}
				}
			})
		})
	}
}

// TestSavedUnderBothNames: one program has saved a document in a folder that got another name, and that waits. It opens the document under the new name,
// and saves there too, before and after what waited comes there. At one moment that comes there just when the program is about to write. All that it has
// saved first has never been on SharePoint, and is somewhere in the end.
func TestSavedUnderBothNames(t *testing.T) {
	const doc, now = "open/team/may/Notes.txt", "new/team/may/Notes.txt"
	for _, how := range []int{0, 1, 4, 5} {
		for after := time.Duration(0); after <= 8*time.Second; after += 100 * time.Millisecond {
			t.Run(fmt.Sprintf("%d, %v after the second one", how, after), func(t *testing.T) {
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
					if err := saves(t, d, doc, "this waits", 0, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					readBy(t, d, now, 7)
					time.Sleep(5 * time.Second)
					c.with(func() { c.slow = 500 * time.Millisecond })
					opensAnew(t, d)
					// A program that hears an error shows it, and has lost nothing.
					one := saves(t, d, now, "second", 0, 7)
					time.Sleep(after)
					two := saves(t, d, now, "second, third", how, 7)
					waitsFor(d, 3*time.Hour)
					if !isIn(c, "this waits") {
						t.Errorf("what waited is gone (%v, %v): %q", one, two, texts(c))
					}
				})
			})
		}
	}
}

// TestAnotherWritesLater: somebody else has saved a document that two programs here have read. The first one saves, and that goes beside it while the
// second one has the document open to write. The first one saves once more, and then the second one writes. All that is in some file in the end.
func TestAnotherWritesLater(t *testing.T) {
	const doc = "open/team/may/Notes.txt"
	for _, how := range []int{0, 1, 4, 5} {
		for _, slow := range []time.Duration{0, 3 * time.Second} {
			for after := 50 * time.Millisecond; after <= 9*time.Second; after += 350 * time.Millisecond {
				t.Run(fmt.Sprintf("%d, answers after %v, written %v later", how, slow, after), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						c, d := withAFolder(t, doc)
						c.save(doc, "one")
						waitsFor(d, time.Minute)
						sees(t, d, "", "open", "open/team", "open/team/may")
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						readBy(t, d, doc, 7)
						readBy(t, d, doc, 9)
						time.Sleep(time.Minute)
						c.save(doc, "theirs")
						if err := saves(t, d, doc, "mine", 0, 7); err != nil {
							t.Fatal(err)
						}
						ctx := By(t.Context(), 9)
						f, err := d.Create(ctx, doc, false)
						if err != nil {
							t.Fatal(err)
						}
						f.Shared()
						waitsFor(d, 40*time.Second)
						c.with(func() { c.slow = slow })
						if err = saves(t, d, doc, "mine, more", how, 7); err != nil {
							t.Fatal(err)
						}
						time.Sleep(after)
						if err = f.Truncate(ctx, 0); err == nil {
							_, err = f.WriteAt(ctx, []byte("nine"), 0)
						}
						if err == nil {
							err = f.Flush()
						}
						f.Done()
						waitsFor(d, 3*time.Hour)
						for _, text := range []string{"theirs", "nine"} {
							if !isIn(c, text) {
								t.Errorf("%q is gone (%v): %q", text, err, texts(c))
							}
						}
						// The second one can have gone over that, as in any folder.
						c.with(func() {
							if !c.sent["mine, more"] {
								t.Errorf("NEVERSENT mine, more")
							}
						})
					})
				})
			}
		}
	}
}

// TestALookAtTheCopy: what a program saves goes beside what somebody else has saved. It saves once more, and opens the copy to look at it before that is
// there. All that it has saved is one text, and one copy is enough.
func TestALookAtTheCopy(t *testing.T) {
	const doc = "open/team/may/Notes.txt"
	for _, how := range []int{0, 1, 4} {
		for _, wait := range []time.Duration{0, 100 * time.Millisecond, time.Second, 5 * time.Second} {
			t.Run(fmt.Sprintf("%d, %v later", how, wait), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, doc)
					c.save(doc, "one")
					waitsFor(d, time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					copies := func(names []string) (all []string) {
						for _, name := range names {
							if strings.Contains(name, "conflict") {
								all = append(all, name)
							}
						}
						return all
					}
					readBy(t, d, doc, 7)
					time.Sleep(time.Minute)
					c.save(doc, "theirs")
					if err := saves(t, d, doc, "mine", 0, 7); err != nil {
						t.Fatal(err)
					}
					var there []string
					for range 100 {
						if there = copies(d.names(t, "open/team/may")); len(there) > 0 {
							break
						}
						time.Sleep(100 * time.Millisecond)
					}
					if len(there) != 1 {
						t.Fatalf("the copies are %q", there)
					}
					if err := saves(t, d, doc, "mine, more", how, 7); err != nil {
						t.Fatal(err)
					}
					time.Sleep(wait)
					readBy(t, d, "open/team/may/"+there[0], 7)
					waitsFor(d, 3*time.Hour)
					if all := copies(d.names(t, "open/team/may")); len(all) != 1 || !isIn(c, "mine, more") || !isIn(c, "theirs") {
						t.Errorf("the copies are %q, and there is %q", all, texts(c))
					}
				})
			})
		}
	}
}

// TestSavedUnderTheNameThatCameBack: a folder gets another name and then its old one again, and what a program saves in between waits. The program reads
// the document under the name that is back, which is the version that it has saved there before. What it saves after that has nothing of what waits.
func TestSavedUnderTheNameThatCameBack(t *testing.T) {
	const doc = "open/team/may/Notes.txt"
	for _, how := range []int{0, 1, 4, 5} {
		for _, after := range []time.Duration{0, time.Second, 5 * time.Second, time.Minute} {
			t.Run(fmt.Sprintf("%d, %v after that", how, after), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := withAFolder(t, doc)
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					allow := func(folders ...string) {
						if err := d.Allow(folders, "", t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(folders)
					}
					readBy(t, d, doc, 7)
					time.Sleep(time.Minute)
					c.carry("open", "new")
					allow("new")
					waitsFor(d, time.Minute)
					sees(t, d, "", "new", "new/team", "new/team/may")
					if err := saves(t, d, doc, "one", 0, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 10*time.Minute)
					expect(t, "the document", c.has("new/team/may/Notes.txt"), "one")
					c.carry("new", "open")
					waitsFor(d, 2*time.Minute)
					if err := saves(t, d, doc, "this waits", 0, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 16*time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					readBy(t, d, doc, 7)
					allow("open", "new")
					time.Sleep(after)
					if err := saves(t, d, doc, "one, and another", how, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, time.Hour)
					for _, text := range []string{"this waits", "one, and another"} {
						if !isIn(c, text) {
							t.Errorf("%q is not there: %q", text, texts(c))
						}
					}
				})
			})
		}
	}
}

// TestAnotherLooksUnderTheNewName: a program has saved a document in a folder that got another name, and that waits. Another one, such as one that makes
// small pictures of files, reads it under the new name. What the first one saves after that is the next version of its own text, and needs no second file.
func TestAnotherLooksUnderTheNewName(t *testing.T) {
	const doc, now = "open/team/may/Notes.txt", "new/team/may/Notes.txt"
	for _, both := range []bool{false, true} {
		for _, how := range []int{0, 1, 4} {
			for _, wait := range []time.Duration{0, time.Second, time.Minute} {
				t.Run(fmt.Sprintf("the first one too %v, %d, %v after that", both, how, wait), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, d := withAFolder(t, doc)
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						readBy(t, d, doc, 7)
						time.Sleep(time.Minute)
						c.carry("open", "new")
						waitsFor(d, time.Minute)
						sees(t, d, "", "open", "open/team", "open/team/may")
						if both {
							// It has read that before it saved, and goes on with what it has saved.
							readBy(t, d, now, 7)
							time.Sleep(time.Second)
						}
						if err := saves(t, d, doc, "mine", 0, 7); err != nil {
							t.Fatal(err)
						}
						waitsFor(d, 5*time.Minute)
						readBy(t, d, now, 9)
						opensAnew(t, d)
						time.Sleep(wait)
						if err := saves(t, d, doc, "mine, and more", how, 7); err != nil {
							t.Fatal(err)
						}
						waitsFor(d, time.Hour)
						expect(t, "the document", c.has(now), "mine, and more")
						if all := c.names(); slices.ContainsFunc(all, func(p string) bool { return strings.Contains(p, "conflict") }) {
							t.Errorf("there is a copy beside it for nothing: %q", all)
						}
					})
				})
			}
		}
	}
}

// TestTheNewNameIsNeverEmpty lists the folder with its new name while what waited goes there. All that has always been in it is there all the time.
func TestTheNewNameIsNeverEmpty(t *testing.T) {
	const notes = "open/team/may/Notes.txt"
	for _, away := range []time.Duration{0, time.Minute} {
		t.Run(fmt.Sprintf("making a folder fails for %v", away), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, notes, "open/team/may/Other.txt")
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				c.with(func() { c.slow = time.Second })
				readBy(t, d, notes, 7)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may")
				if err := saves(t, d, notes, "mine", 0, 7); err != nil {
					t.Fatal(err)
				}
				waitsFor(d, 5*time.Minute)
				sees(t, d, "", "new", "new/team", "new/team/may")
				opensAnew(t, d)
				began := time.Now()
				c.with(func() {
					c.fail = func(what, _ string) error {
						if what == "folder" && time.Since(began) < away {
							return ErrOffline
						}
						return nil
					}
				})
				for time.Since(began) < 2*time.Minute {
					time.Sleep(100 * time.Millisecond)
					all, err := d.List(By(t.Context(), 9), "new/team/may")
					if !slices.ContainsFunc(all, func(e Entry) bool { return e.Name == "Other.txt" }) {
						t.Fatalf("%v after that it is not there: %v, %v", time.Since(began), all, err)
					}
				}
				waitsFor(d, 30*time.Minute)
				expect(t, "the file", c.has("new/team/may/Notes.txt"), "mine")
			})
		})
	}
}

// TestSomebodyHearsOfANewFolder: a person makes a folder in one that has another name now. That waits, and they hear of it, and of what is in it once
// there is something. That the folder above is made again for it is nothing that they have to know.
func TestSomebodyHearsOfANewFolder(t *testing.T) {
	for _, file := range []bool{false, true} {
		t.Run(fmt.Sprintf("with a file %v", file), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, "open/team/may/Notes.txt")
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				var about []string
				d.Trouble = func(what Trouble) {
					if what.Why != "" {
						about = append(about, what.Path)
					}
				}
				readBy(t, d, "open/team/may/Notes.txt", 7)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may")
				if _, err := d.Mkdir(By(t.Context(), 7), "open/team/may/June"); err != nil {
					t.Fatal(err)
				}
				hears := "open/team/may/June"
				if file {
					hears += "/Notes.txt"
					if err := saves(t, d, hears, "mine", 0, 7); err != nil {
						t.Fatal(err)
					}
				}
				waitsFor(d, 5*time.Minute)
				expect(t, "what somebody hears of", fmt.Sprint(about), fmt.Sprint([]string{hears}))
			})
		})
	}
}

// TestTheNewNameHasToWait: the folder with the new name cannot be followed for long, because something that was saved there waits for somebody else. What
// is on the screen meanwhile is true, and after that all of it goes out.
func TestTheNewNameHasToWait(t *testing.T) {
	const notes, budget = "open/team/may/Notes.txt", "new/team/may/Budget.txt"
	synctest.Test(t, func(t *testing.T) {
		c, d := withAFolder(t, notes, "open/team/may/Budget.txt")
		defer finish(t, d)
		defer time.Sleep(time.Hour)
		d.Name = "Finance/Documents"
		about := map[string]string{}
		d.Trouble = func(what Trouble) {
			if what.Why != "" {
				about[what.Path] = what.Why
			}
		}
		why := func() string {
			for _, one := range d.Changes() {
				if path.Base(one.Path) == "Notes.txt" {
					return one.State + ": " + one.Why
				}
			}
			return ""
		}
		readBy(t, d, notes, 7)
		time.Sleep(time.Minute)
		c.carry("open", "new")
		waitsFor(d, time.Minute)
		sees(t, d, "", "open", "open/team", "open/team/may")
		if err := saves(t, d, notes, "two", 0, 7); err != nil {
			t.Fatal(err)
		}
		waitsFor(d, 5*time.Minute)
		const closed = "the folder is Finance/Documents/new now, and saving is not on there"
		expect(t, "before anybody has opened it", why(), "refused: "+closed)
		// That the folder is to be made again is nothing that a person has to know of.
		expect(t, "what somebody hears", fmt.Sprint(about), fmt.Sprint(map[string]string{notes: closed}))
		expect(t, "how much waits", len(d.Changes()), 1)
		readBy(t, d, budget, 8)
		c.with(func() {
			c.fail = func(what, p string) error {
				if what == "put" && p == budget {
					return ErrLocked
				}
				return nil
			}
		})
		opensAnew(t, d)
		if err := saves(t, d, budget, "mine", 0, 8); err != nil {
			t.Fatal(err)
		}
		waitsFor(d, 40*time.Minute)
		if is := why(); strings.Contains(is, "saving is not on") {
			t.Errorf("a person has turned it on, and it says %q", is)
		}
		c.with(func() { c.fail = nil })
		waitsFor(d, 30*time.Minute)
		expect(t, "what waited", c.has("new/team/may/Notes.txt"), "two")
		expect(t, "what was saved there", c.has(budget), "mine")
	})
}

// TestTheFolderInItIsGoneToo: the opened folder has another name, and somebody has deleted the folder in it for which a file waits here. The drive starts
// again. After the person has opened the folder with its new name, the file is there, in a folder that is made again.
func TestTheFolderInItIsGoneToo(t *testing.T) {
	const notes = "/team/may/Notes.txt"
	for _, gone := range [][2]string{{"the one that it is in", "new/team/may"}, {"the one above that", "new/team"}} {
		for _, before := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, before it starts again %v", gone[0], before), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, dir := newCabinet(), t.TempDir()
					c.folders["open/team"], c.folders["open/team/may"] = true, true
					c.save("open"+notes, "one")
					d, _ := bench(t, c, dir)
					defer func() { finish(t, d) }()
					defer time.Sleep(time.Hour)
					runsHere(d, func(int) bool { return true })
					sees(t, d, "", "open", "open/team", "open/team/may")
					readBy(t, d, "open"+notes, 7)
					time.Sleep(time.Minute)
					c.carry("open", "new")
					waitsFor(d, time.Minute)
					sees(t, d, "", "open", "open/team", "open/team/may")
					if err := saves(t, d, "open"+notes, "two", 0, 7); err != nil {
						t.Fatal(err)
					}
					waitsFor(d, 5*time.Minute)
					if before {
						c.discard(gone[1])
					}
					again := t.TempDir()
					if err := os.CopyFS(again, os.DirFS(dir)); err != nil {
						t.Fatal(err)
					}
					finish(t, d)
					d = New(c, NewMemory(1<<20), nil, "x")
					d.Brake = &counter{}
					allow := func(folders ...string) {
						if err := d.Allow(folders, again, t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(folders)
						waitsFor(d, 20*time.Minute)
					}
					allow("open")
					if !before {
						c.discard(gone[1])
					}
					allow("new", "open")
					waitsFor(d, time.Hour)
					expect(t, "what waited", c.has("new"+notes), "two")
					if left := d.Changes(); len(left) > 0 {
						t.Errorf("these wait: %+v", left)
					}
				})
			})
		}
	}
}

// TestNewsInAFolderMadeHere: somebody else saves a file in a folder that was made here, and then the folder above it gets another name. Nobody here has
// seen that version, so it is not deleted.
func TestNewsInAFolderMadeHere(t *testing.T) {
	const doc = "open/team/sub/Notes.txt"
	synctest.Test(t, func(t *testing.T) {
		c, d := withAFolder(t)
		defer finish(t, d)
		defer time.Sleep(time.Hour)
		if _, err := d.Mkdir(By(t.Context(), 7), "open/team/sub"); err != nil {
			t.Fatal(err)
		}
		if err := saves(t, d, doc, "one", 0, 7); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		d.names(t, "open/team/sub")
		time.Sleep(time.Minute)
		c.save(doc, "of somebody else")
		_, _ = d.renew("open/team/sub")
		synctest.Wait()
		c.carry("open/team", "open/group")
		_, _ = d.renew("open")
		synctest.Wait()
		time.Sleep(time.Second)
		const at = "open/group/sub/Notes.txt"
		_, _ = d.Lookup(By(t.Context(), 7), at)
		t.Log("deleting it:", d.Remove(By(t.Context(), 7), at, nil))
		time.Sleep(2 * time.Minute)
		expect(t, "what somebody else has saved", c.has(at), "of somebody else")
	})
}

// anyFolder is a caseless one in which a person has opened more than one folder.
type anyFolder struct{ caseless }

func (c *anyFolder) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	return c.cabinet.Put(ctx, c.at(p), content, size, base, part, keep)
}

// TestThereAndBackAgain: a folder gets another name, its old one again, and so on, the last time in capital letters. Two programs work in it, each with
// a document of its own. Somebody else saves one of them, and the program still has the version before that on its screen. Both are kept.
func TestThereAndBackAgain(t *testing.T) {
	const doc, other = "open/team/Notes.txt", "open/team/Budget.txt"
	for how := range ways {
		// What goes wrong here can depend on the order in which the drive looks at the things that it knows.
		for round := range 3 {
			t.Run(fmt.Sprintf("%d, %d", how, round), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := &anyFolder{caseless{newCabinet()}}
					c.folders["open/team"] = true
					c.save(doc, "one")
					c.save(other, "one")
					d := New(c, NewMemory(1<<20), nil, "x")
					d.Brake = &counter{}
					allow := func(folders ...string) {
						if err := d.Allow(folders, t.TempDir(), t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(folders)
						// The drive asks with the case that it knows, which is inside of what is open, and it is this fake that asks with the other one.
						c.with(func() { c.open, c.deleting = append(c.open, "Open"), append(c.deleting, "Open") })
					}
					allow("open")
					runsHere(d, func(int) bool { return true })
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					// The system looks up each name on the way.
					saves := func(p, text string, how, program int) {
						t.Helper()
						for i, one := range p {
							if one == '/' {
								_, _ = d.Lookup(By(t.Context(), program), p[:i])
							}
						}
						if err := saves(t, d, p, text, how, program); err != nil {
							t.Fatal(err)
						}
					}
					sees(t, d, "", "open", "open/team")
					readBy(t, d, doc, 3)
					readBy(t, d, other, 1)
					c.carry("open", "new")
					waitsFor(d, 18*time.Minute)
					allow("new", "open")
					saves(doc, "mine 1", 1, 3)
					time.Sleep(20 * time.Second)
					c.carry("new", "open")
					saves(other, "budget 1", 1, 1)
					time.Sleep(30 * time.Second)
					c.carry("open", "new")
					saves(other, "budget 2", 3, 1)
					waitsFor(d, 13*time.Minute)
					c.carry("new", "Open")
					sees(t, d, "", "Open", "Open/team")
					c.save("Open/team/Notes.txt", "of the colleague")
					waitsFor(d, 10*time.Minute)
					allow("Open", "open")
					waitsFor(d, 19*time.Minute)
					saves(doc, "mine 2", how, 3)
					waitsFor(d, time.Hour)
					if left := d.Changes(); len(left) > 0 {
						t.Errorf("these wait: %+v", left)
					}
					for _, text := range []string{"of the colleague", "mine 2", "budget 2"} {
						if !isIn(c.cabinet, text) {
							t.Errorf("%q is not there: %q", text, texts(c.cabinet))
						}
					}
				})
			})
		}
	}
}
