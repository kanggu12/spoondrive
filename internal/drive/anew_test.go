package drive

import (
	"errors"
	"fmt"
	"os"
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
