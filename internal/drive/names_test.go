package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Of all that others do to a folder, these are the cases in which something else gets the old name, while programs here still know what was
// there before.

// says returns what a document on the server says.
func says(c *cabinet, p string) string {
	if got := c.has(p); got == "nothing" {
		return got
	} else if strings.HasSuffix(p, ".docx") {
		return part(got, "word/document.xml")
	} else {
		return got
	}
}

// sees has the listings of all folders be new, as programs of other people cause it.
func sees(t *testing.T, d *Drive, folders ...string) {
	t.Helper()
	for range 2 {
		for _, p := range folders {
			_, _ = d.List(By(t.Context(), 9), p)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
	}
}

// waits lets time go by with the service doing what it does every other second.
func waitsFor(d *Drive, long time.Duration) {
	for until := time.Now().Add(long); time.Now().Before(until); {
		time.Sleep(min(long, 10*time.Second))
		d.Rest()
	}
	synctest.Wait()
}

// strict is a cabinet that takes no path of more than 400 letters, as SharePoint does. It counts the listings of such paths that somebody asks for,
// and says that it is away after 30 of them, so that a test ends.
type strict struct {
	*cabinet
	long int
}

func (c *strict) Fits(p string) error {
	if len(p) > 400 {
		return ErrLong
	}
	return c.cabinet.Fits(p)
}

func (c *strict) List(ctx context.Context, p string) ([]Entry, error) {
	if len(p) > 400 {
		if c.with(func() { c.long++ }); c.long > 30 {
			return nil, ErrOffline
		}
		return nil, ErrNotFound
	}
	return c.cabinet.List(ctx, p)
}

// atStrict is withAFolder with such a cabinet.
func atStrict(t *testing.T, files ...string) (*strict, *Drive) {
	t.Helper()
	c := &strict{cabinet: newCabinet()}
	c.folders["open/team"], c.folders["open/team/may"] = true, true
	for _, p := range append(files, "open/team/may/Plan of May.docx") {
		c.save(p, wordy("one"))
	}
	d := New(c, NewMemory(1<<20), nil, "x")
	d.Brake = &counter{}
	if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
		t.Fatal(err)
	}
	d.AllowDeleting([]string{"open"})
	runsHere(d, func(int) bool { return true })
	for _, p := range []string{"", "open", "open/team", "open/team/may"} {
		d.names(t, p)
	}
	return c, d
}

// TestFolderIntoItsSuccessor: "team" gets the name "old team", a new "team" is made, and "old team" goes into it. That is how people
// put something into an archive. A document in it is open here all the time.
func TestFolderIntoItsSuccessor(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, word := range []bool{true, false} {
		for _, between := range []string{"nothing", "a save", "somebody lists", "a save at each step", "only the folder itself is listed"} {
			t.Run(fmt.Sprintf("word %v, between: %s", word, between), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, d := atStrict(t, "open/team/may/Notes.txt")
					defer finish(t, d)
					defer func() {
						if c.long > 0 {
							t.Errorf("%d listings of paths that nobody has", c.long)
						}
					}()
					p := p
					save := func(text string) {
						if word {
							if err := savesInWord(t, d, p, text, 7); err != nil {
								t.Errorf("saving %s: %v", text, err)
							}
						} else if err := saves(t, d, p, text, 1, 7); err != nil {
							t.Errorf("saving %s: %v", text, err)
						}
					}
					closes := func() error { return nil }
					if word {
						closes = opensInWord(t, d, p, 7)
					} else {
						p = "open/team/may/Notes.txt"
						readBy(t, d, p, 7)
					}
					time.Sleep(20 * time.Second)
					c.carry("open/team", "open/old team")
					switch between {
					case "a save", "a save at each step":
						save("two")
						time.Sleep(time.Minute)
					case "somebody lists":
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), "open")
						time.Sleep(time.Minute)
					case "only the folder itself is listed":
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 7), "open/team/may")
						time.Sleep(time.Minute)
					}
					c.with(func() { c.folders["open/team"] = true })
					if between == "a save at each step" {
						save("two and a half")
						time.Sleep(time.Minute)
					}
					c.carry("open/old team", "open/team/old team")
					if between != "a save at each step" {
						time.Sleep(time.Minute)
					}
					was := c.names()
					save("three")
					time.Sleep(time.Minute)
					save("four")
					if err := closes(); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					expect(t, "the server", c.names(), was)
					if got := says(c.cabinet, "open/team/old team/may/"+p[len("open/team/may/"):]); got != "four" {
						t.Errorf("the document has %q", got)
					}
					if all := d.Changes(); len(all) > 0 {
						t.Errorf("these wait: %+v", all)
					}
				})
			})
		}
	}
}

// TestNewFolderWithTheOldName: "may" gets another name, and somebody makes a new "may" for the next month. A document is open here.
func TestNewFolderWithTheOldName(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, first := range []string{"at once", "after a save", "after a listing"} {
		t.Run(first, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t)
				defer finish(t, d)
				closes := opensInWord(t, d, p, 7)
				time.Sleep(20 * time.Second)
				c.carry("open/team/may", "open/team/june")
				switch first {
				case "after a save":
					if err := savesInWord(t, d, p, "two", 7); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Minute)
				case "after a listing":
					time.Sleep(time.Minute)
					_, _ = d.List(By(t.Context(), 9), "open/team")
					time.Sleep(time.Minute)
				}
				c.with(func() { c.folders["open/team/may"] = true })
				c.save("open/team/may/Other.txt", "other")
				time.Sleep(time.Minute)
				_, _ = d.List(By(t.Context(), 9), "open/team")
				time.Sleep(time.Minute)
				was := c.names()
				if err := savesInWord(t, d, p, "three", 7); err != nil {
					t.Error(err)
				}
				if err := closes(); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Hour)
				expect(t, "the server", c.names(), was)
				if got := says(c, "open/team/june/Plan of May.docx"); got != "three" {
					t.Errorf("the document has %q", got)
				}
			})
		})
	}
}

// TestTheFolderIsBack: somebody deletes a folder and takes it out of the bin again, with more in it. The program that works there goes on
// in it, and nobody lists the folder above.
func TestTheFolderIsBack(t *testing.T) {
	const p = "open/team/may/Plan of May.docx"
	for _, again := range []string{"the same", "another one"} {
		t.Run(again, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, "open/team/may/Notes.txt")
				defer finish(t, d)
				closes := opensInWord(t, d, p, 7)
				readBy(t, d, "open/team/may/Notes.txt", 7)
				time.Sleep(20 * time.Second)
				var files map[string]*paper
				id := ""
				c.with(func() {
					id = c.number("open/team/may")
					files = map[string]*paper{p: c.files[p], "open/team/may/Notes.txt": c.files["open/team/may/Notes.txt"]}
				})
				c.discard("open/team/may")
				time.Sleep(time.Minute)
				// The program looks into its folder, and it is there and empty.
				all, err := d.List(By(t.Context(), 7), "open/team/may")
				t.Logf("while it is gone: %v %v", all, err)
				time.Sleep(time.Minute)
				c.with(func() {
					c.folders["open/team/may"] = true
					if again == "the same" {
						c.numbers["open/team/may"] = id
						for at, f := range files {
							c.files[at] = f
						}
					}
				})
				c.save("open/team/may/New.txt", "new")
				for _, wait := range []time.Duration{time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour} {
					time.Sleep(wait)
					d.Rest()
					synctest.Wait()
					// As the kernel does it, from the top.
					for _, at := range []string{"open", "open/team", "open/team/may"} {
						if _, err := d.Lookup(By(t.Context(), 7), at); err != nil {
							t.Error(at, err)
						}
					}
					all, err = d.List(By(t.Context(), 7), "open/team/may")
					var names []string
					for _, e := range all {
						names = append(names, e.Name)
					}
					if len(names) < 2 {
						t.Errorf("%v later the program sees %q (%v)", wait, names, err)
					}
				}
				if again == "the same" {
					// The person saves the document that is there.
					if err := savesInWord(t, d, p, "two", 7); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					expect(t, "the server", c.names(), []string{"Plan.txt", "team/", "team/may/", "team/may/New.txt", "team/may/Notes.txt", "team/may/Plan of May.docx"})
					expect(t, "the document", says(c, p), "two")
				}
				_ = closes()
			})
		})
	}
}

// TestTwicePerDay: Draft.docx gets another name, somebody makes a new Draft.docx, and that gets another name too. Each one is open here
// at that time.
func TestTwicePerDay(t *testing.T) {
	const p = "open/team/may/Draft of May.docx"
	for _, word := range []bool{true, false} {
		for _, wait := range []time.Duration{time.Minute, time.Hour, 5 * time.Hour, 13 * time.Hour} {
			t.Run(fmt.Sprintf("word %v, %v", word, wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p, first, second := p, "open/team/may/Draft 1.docx", "open/team/may/Draft 2.docx"
					if !word {
						p, first, second = "open/team/may/Draft.txt", "open/team/may/Draft 1.txt", "open/team/may/Draft 2.txt"
					}
					c, d := withAFolder(t, p)
					defer finish(t, d)
					work := func(who int, to string) {
						_, _ = d.List(By(t.Context(), 9), "open/team/may")
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), "open/team/may")
						closes := func() error { return nil }
						if word {
							closes = opensInWord(t, d, p, who)
						} else {
							readBy(t, d, p, who)
						}
						time.Sleep(20 * time.Second)
						c.carry(p, to)
						was := c.names()
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), "open/team/may")
						mine := fmt.Sprint("saved by ", who)
						if word {
							if err := savesInWord(t, d, p, mine, who); err != nil {
								t.Error(err)
							}
						} else if err := saves(t, d, p, mine, 1, who); err != nil {
							t.Error(err)
						}
						if err := closes(); err != nil {
							t.Error(err)
						}
						time.Sleep(5 * time.Minute)
						expect(t, to+": the server", c.names(), was)
						expect(t, to, says(c, to), mine)
					}
					work(7, first)
					time.Sleep(wait)
					// The service does that every other second.
					d.Rest()
					synctest.Wait()
					c.save(p, wordy("the next one"))
					time.Sleep(time.Minute)
					work(8, second)
				})
			})
		}
	}
}

// parts takes some files in pieces, with the same steps in the same order as sharepoint.inPieces: an empty file takes the name of a new one, and
// the version is looked at before the first piece and before the last one.
type parts struct {
	*cabinet
	large  func(p string) bool
	slowly time.Duration
	// between is called when half of the pieces are there.
	between func()
	empties int
}

func (c *parts) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	if !c.large(p) {
		return c.cabinet.Put(ctx, p, content, size, base, part, keep)
	}
	if part.Tag == "" {
		if part.Tag = base; base == "" {
			tag, err := c.cabinet.Put(ctx, p, strings.NewReader(""), 0, "", part, keep)
			if err != nil {
				return "", err
			}
			c.empties++
			part.Tag = tag
		}
		keep()
	}
	unchanged := func() error {
		now, err := c.Stat(ctx, p)
		if errors.Is(err, ErrNotFound) || err == nil && now.ETag != part.Tag {
			return ErrConflict
		}
		return err
	}
	if err := unchanged(); err != nil {
		return "", err
	}
	time.Sleep(c.slowly)
	part.ID, part.Sent = "x", size/2
	keep()
	if c.between != nil {
		c.between()
	}
	time.Sleep(c.slowly)
	if err := unchanged(); err != nil {
		return "", err
	}
	return c.cabinet.Put(ctx, p, content, size, part.Tag, part, keep)
}

// TestALargeNewFile: somebody gives a large new file another name while its parts are on their way, when only the empty file is there.
func TestALargeNewFile(t *testing.T) {
	const p, to = "open/team/may/Film.mp4", "open/team/may/Film of May.mp4"
	for _, isNew := range []bool{true, false} {
		for _, folder := range []bool{false, true} {
			t.Run(fmt.Sprintf("new %v, folder %v", isNew, folder), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					c.folders["open/team"], c.folders["open/team/may"] = true, true
					if !isNew {
						c.save(p, "old film")
					}
					r := &parts{cabinet: c, large: func(p string) bool { return strings.HasSuffix(p, ".mp4") }, slowly: 90 * time.Second}
					d := New(r, NewMemory(1<<20), nil, "x")
					d.Brake = &counter{}
					if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting([]string{"open"})
					runsHere(d, func(int) bool { return true })
					defer func() {
						// What is on its way still gets there.
						d.Allow(nil, "", t.Logf)
						time.Sleep(10 * time.Minute)
						finish(t, d)
					}()
					for _, at := range []string{"", "open", "open/team", "open/team/may"} {
						d.names(t, at)
					}
					if !isNew {
						readBy(t, d, p, 7)
					}
					if err := saves(t, d, p, "a long film", 0, 7); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					t.Logf("in the middle: %q", c.names())
					now := to
					if folder {
						now = "open/team/june/Film.mp4"
						c.carry("open/team/may", "open/team/june")
					} else {
						c.carry(p, to)
					}
					was := c.names()
					time.Sleep(time.Hour)
					expect(t, "the server", c.names(), was)
					expect(t, "the film", c.has(now), "a long film")
				})
			})
		}
	}
}

// TestOutAndIn: somebody moves a document to where nothing can be saved, and then to where it can.
func TestOutAndIn(t *testing.T) {
	const p = "open/team/may/Notes.txt"
	for _, looksBetween := range []bool{false, true} {
		t.Run(fmt.Sprint(looksBetween), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, p)
				defer finish(t, d)
				readBy(t, d, p, 7)
				time.Sleep(time.Minute)
				c.carry(p, "shut/Notes.txt")
				time.Sleep(time.Minute)
				if looksBetween {
					sees(t, d, "open/team/may")
					_, err := d.Lookup(By(t.Context(), 7), p)
					if !errors.Is(err, ErrNotFound) {
						t.Error(err)
					}
					time.Sleep(time.Minute)
				}
				c.carry("shut/Notes.txt", "open/team/Notes.txt")
				time.Sleep(time.Minute)
				was := c.names()
				if err := saves(t, d, p, "two", 0, 7); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				expect(t, "the server", c.names(), was)
				expect(t, "the file", c.has("open/team/Notes.txt"), "two")
			})
		})
	}
}

// TestANewReport: a person has read "Report.txt" (or had "Report.docx" open in Word, and closed it). A colleague puts it into the archive.
// Later the person writes a new report with the old name, in the same program. The one in the archive stays what it was.
func TestANewReport(t *testing.T) {
	for _, how := range []string{"made as a new one", "Word, closed", "Word, never closed"} {
		for _, wait := range []time.Duration{10 * time.Second, 10 * time.Minute, 5 * time.Hour} {
			for _, found := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %v, found %v", how, wait, found), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p, to := "open/team/may/Report.docx", "open/team/archive/Report.docx"
						c, d := withAFolder(t, p)
						c.with(func() { c.folders["open/team/archive"] = true })
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						sees(t, d, "open/team", "open/team/may")
						time.Sleep(time.Minute)
						sees(t, d, "open/team", "open/team/may")
						closes := opensInWord(t, d, p, 7)
						time.Sleep(20 * time.Second)
						if how != "Word, never closed" {
							if err := closes(); err != nil {
								t.Fatal(err)
							}
						}
						waitsFor(d, time.Minute)
						c.carry(p, to)
						waitsFor(d, wait)
						if found {
							sees(t, d, "open/team", "open/team/archive", "open/team/may")
						}
						if strings.HasPrefix(how, "Word") {
							if err := savesInWord(t, d, p, "a wholly new report", 7); err != nil {
								t.Error(err)
							}
						} else {
							f, err := d.Create(By(t.Context(), 7), p, true)
							if errors.Is(err, ErrExists) {
								t.Skip("the program hears that it is there")
							} else if err != nil {
								t.Fatal(err)
							}
							put(t, f.By(7).Shared(), wordy("a wholly new report"))
							shut(t, f)
						}
						waitsFor(d, 10*time.Minute)
						sees(t, d, "open/team", "open/team/may", "open/team/archive")
						waitsFor(d, 10*time.Minute)
						if how == "Word, never closed" {
							expect(t, "the one that was open", says(c, to), "a wholly new report")
							return
						}
						expect(t, "the one in the archive", says(c, to), "one")
						expect(t, "the new one", says(c, p), "a wholly new report")
					})
				})
			}
		}
	}
}

// TestRotation: "current" gets the name "may", and "june" gets the name "current". Both have a "Report". A person here still has the one of
// May open, and saves it. The report of June stays what it is, whatever becomes of the other one.
func TestRotation(t *testing.T) {
	for how := range ways + 1 {
		for _, wait := range []time.Duration{0, time.Minute, 2 * time.Hour} {
			for _, found := range []string{"nothing", "at the end", "each step"} {
				t.Run(fmt.Sprintf("%d, %v, %s", how, wait, found), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						name := "Report.txt"
						if how == ways {
							name = "Report.docx"
						}
						p, june := "open/team/current/"+name, "open/team/june/"+name
						c, d := withAFolder(t)
						for _, f := range []string{"current", "june"} {
							c.with(func() { c.folders["open/team/"+f] = true })
						}
						c.save(p, "of May")
						c.save(june, "of June")
						if how == ways {
							c.save(p, wordy("of May"))
							c.save(june, wordy("of June"))
						}
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						time.Sleep(time.Minute)
						sees(t, d, "open/team", "open/team/current", "open/team/june")
						closes := func() error { return nil }
						if how == ways {
							closes = opensInWord(t, d, p, 7)
						} else {
							readBy(t, d, p, 7)
						}
						time.Sleep(20 * time.Second)
						c.carry("open/team/current", "open/team/may 2027")
						if found == "each step" {
							time.Sleep(time.Minute)
							sees(t, d, "open/team")
						}
						c.carry("open/team/june", "open/team/current")
						waitsFor(d, wait)
						if found != "nothing" {
							time.Sleep(time.Minute)
							sees(t, d, "open/team", "open/team/current")
						}
						var err error
						if how == ways {
							err = savesInWord(t, d, p, "of May, and more", 7)
						} else {
							err = saves(t, d, p, "of May, and more", how, 7)
						}
						if err != nil {
							t.Log("it was not saved:", err)
						}
						waitsFor(d, 10*time.Minute)
						if err := closes(); err != nil {
							t.Log("closed:", err)
						}
						sees(t, d, "open/team", "open/team/current", "open/team/may 2027")
						waitsFor(d, 10*time.Minute)
						all := map[string]string{}
						for _, at := range c.names() {
							if strings.Contains(at, "Report") {
								all[at] = says(c, "open/"+at)
							}
						}
						if says(c, p) != "of June" {
							t.Errorf("the report of June was written over: %q", all)
						} else if says(c, "open/team/may 2027/"+name) != "of May, and more" {
							t.Logf("two of them: %q", all)
						}
					})
				})
			}
		}
	}
}

// TestRotationWithAWay is TestRotation for a program that has gone along with the first rename already: it has read the report, or
// saved it once more, under the old path while that led to the new one.
func TestRotationWithAWay(t *testing.T) {
	for _, word := range []bool{false, true} {
		for _, then := range []string{"reads it", "saves it", "reads another one first"} {
			for how := range ways {
				if word && how > 0 {
					continue
				}
				t.Run(fmt.Sprintf("Word %v, %s, %d", word, then, how), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						name, text := "Report.txt", func(s string) string { return s }
						if word {
							name, text = "Report.docx", wordy
						}
						p, june := "open/team/current/"+name, "open/team/june/"+name
						c, d := withAFolder(t)
						c.with(func() { c.folders["open/team/current"], c.folders["open/team/june"] = true, true })
						c.save(p, text("of May"))
						c.save(june, text("of June"))
						c.save("open/team/current/Notes.txt", "notes")
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						time.Sleep(time.Minute)
						sees(t, d, "open/team", "open/team/current", "open/team/june")
						reads := func(p string) func() error {
							if word {
								return opensInWord(t, d, p, 7)
							}
							readBy(t, d, p, 7)
							return func() error { return nil }
						}
						save := func(s string) error {
							if word {
								return savesInWord(t, d, p, s, 7)
							}
							return saves(t, d, p, s, how, 7)
						}
						closes := func() error { return nil }
						if then == "reads another one first" {
							readBy(t, d, "open/team/current/Notes.txt", 7)
						} else {
							closes = reads(p)
						}
						time.Sleep(20 * time.Second)
						c.carry("open/team/current", "open/team/may 2027")
						waitsFor(d, time.Minute)
						sees(t, d, "open/team")
						want := "of May, and more"
						if then == "saves it" {
							if err := save("of May, and some"); err != nil {
								t.Error("saved once:", err)
							}
							waitsFor(d, time.Minute)
							expect(t, "saved once", says(c, "open/team/may 2027/"+name), "of May, and some")
						} else if err := closes(); err != nil {
							t.Error(err)
						} else {
							closes = reads(p)
						}
						waitsFor(d, 10*time.Minute)
						c.carry("open/team/june", "open/team/current")
						waitsFor(d, time.Minute)
						sees(t, d, "open/team", "open/team/current")
						if err := save(want); err != nil {
							t.Log("it was not saved:", err)
						}
						waitsFor(d, 10*time.Minute)
						if err := closes(); err != nil {
							t.Log("closed:", err)
						}
						sees(t, d, "open/team", "open/team/current", "open/team/may 2027")
						waitsFor(d, 10*time.Minute)
						all := map[string]string{}
						for _, at := range c.names() {
							if strings.Contains(at, "Report") {
								all[at] = says(c, "open/"+at)
							}
						}
						if says(c, p) != "of June" {
							t.Errorf("the report of June was written over: %q", all)
						} else if says(c, "open/team/may 2027/"+name) != want {
							t.Logf("two of them: %q", all)
						}
					})
				})
			}
		}
	}
}

// TestOpensLater: a folder got another name while one program worked in it. Another program opens a file there under the old path, which
// works, because the mount for Windows cannot say who looks. Then it can save it too.
func TestOpensLater(t *testing.T) {
	for how := -1; how < ways; how++ {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p, now = "open/team/current/Notes.txt", "open/team/may 2027/Notes.txt"
				c, d := withAFolder(t)
				c.with(func() { c.folders["open/team/current"] = true })
				c.save(p, "one")
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				time.Sleep(time.Minute)
				sees(t, d, "open/team", "open/team/current")
				readBy(t, d, p, 7)
				time.Sleep(20 * time.Second)
				c.carry("open/team/current", "open/team/may 2027")
				waitsFor(d, time.Minute)
				sees(t, d, "open/team")
				f, err := d.Open(t.Context(), p)
				if err != nil {
					t.Skip("it cannot open it: ", err)
				}
				f.By(8).Shared()
				buf := make([]byte, 100)
				n, _ := f.ReadAt(t.Context(), buf, 0)
				expect(t, "the second one reads", string(buf[:n]), "one")
				time.Sleep(time.Minute)
				if how < 0 {
					if _, err = f.WriteAt(t.Context(), []byte(", three"), 3); err == nil {
						err = f.Flush()
					}
					f.Done()
				} else {
					f.Done()
					err = saves(t, d, p, "one, three", how, 8)
				}
				if err != nil {
					t.Error("the second one hears", err)
				}
				waitsFor(d, 15*time.Minute)
				expect(t, "the file", c.has(now), "one, three")
			})
		})
	}
}

// TestRotationForAnother is TestRotationWithAWay for a second program. The first one has worked in the folder when that got another name,
// and so the old path still leads somewhere. The second one opens the report by that path. Before it does, nobody knows which program it is:
// that is how the mount for Windows asks.
func TestRotationForAnother(t *testing.T) {
	for how := range ways {
		for _, listed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, listed %v", how, listed), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					const p = "open/team/current/Report.txt"
					c, d := withAFolder(t)
					c.with(func() { c.folders["open/team/current"], c.folders["open/team/june"] = true, true })
					c.save(p, "of May")
					c.save("open/team/june/Report.txt", "of June")
					c.save("open/team/current/Notes.txt", "notes")
					defer finish(t, d)
					defer time.Sleep(time.Hour)
					time.Sleep(time.Minute)
					sees(t, d, "open/team", "open/team/current", "open/team/june")
					readBy(t, d, "open/team/current/Notes.txt", 7)
					time.Sleep(20 * time.Second)
					c.carry("open/team/current", "open/team/may 2027")
					waitsFor(d, time.Minute)
					sees(t, d, "open/team")
					expect(t, "the other program reads", readBy(t, d, p, 8), "of May")
					waitsFor(d, 10*time.Minute)
					c.carry("open/team/june", "open/team/current")
					waitsFor(d, time.Minute)
					if listed {
						sees(t, d, "open/team", "open/team/current")
					}
					if err := saves(t, d, p, "of May, and more", how, 8); err != nil {
						t.Log("it was not saved:", err)
					}
					waitsFor(d, 20*time.Minute)
					all := map[string]string{}
					for _, at := range c.names() {
						if strings.Contains(at, "Report") {
							all[at] = c.has("open/" + at)
						}
					}
					if c.has(p) != "of June" {
						t.Errorf("the report of June was written over: %q", all)
					} else {
						t.Logf("there is %q", all)
					}
				})
			})
		}
	}
}

// caseless is a cabinet that finds everything in any case, as SharePoint does.
type caseless struct {
	*cabinet
	// opened are the folders that a person has opened, as they wrote them.
	opened []string
}

func (c *caseless) Allow(folders []string) {
	c.with(func() { c.opened = folders })
	c.cabinet.Allow(folders)
}

func (c *caseless) at(p string) (is string) {
	c.with(func() {
		// The folder can be there when the file is not.
		if is = c.spelled(p); is == p && p != "" {
			is = c.spelled(parent(p)) + p[len(parent(p)):]
		}
	})
	return is
}

func (c *caseless) List(ctx context.Context, p string) ([]Entry, error) {
	return c.cabinet.List(ctx, c.at(p))
}

func (c *caseless) Stat(ctx context.Context, p string) (Entry, error) {
	return c.cabinet.Stat(ctx, c.at(p))
}

func (c *caseless) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	return c.cabinet.Read(ctx, c.at(p), off, n)
}

func (c *caseless) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	closed := false
	if c.with(func() { closed = !Inside(c.opened, p) }); closed {
		// The one for SharePoint compares every letter with what a person has opened.
		return "", ErrClosed
	}
	return c.cabinet.Put(ctx, c.at(p), content, size, base, part, keep)
}

func (c *caseless) Facts(ctx context.Context, p string, folder bool) (Facts, error) {
	return c.cabinet.Facts(ctx, c.at(p), folder)
}

// TestOnlyTheCase: somebody writes the name of a folder with another capital letter. SharePoint takes both, so that nothing stands in the way of
// what is saved here, and nothing is missing.
func TestOnlyTheCase(t *testing.T) {
	for _, move := range [][2]string{{"open/team/may", "open/team/May"}, {"open/team", "open/Team"}, {"open", "Open"}} {
		t.Run(move[1], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/team/may/Plan of May.docx"
				c := &caseless{cabinet: newCabinet()}
				c.folders["open/team"], c.folders["open/team/may"] = true, true
				c.save(p, wordy("one"))
				c.save("open/team/may/Notes.txt", "notes")
				d := New(c, NewMemory(1<<20), nil, "x")
				d.Brake = &counter{}
				if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
					t.Fatal(err)
				}
				d.AllowDeleting([]string{"open"})
				runsHere(d, func(int) bool { return true })
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				for _, at := range []string{"", "open", "open/team", "open/team/may"} {
					d.names(t, at)
				}
				closes := opensInWord(t, d, p, 7)
				time.Sleep(time.Minute)
				c.carry(move[0], move[1])
				// The drive asks with the old case, which is inside of what is open, and it is this fake that asks with the new one.
				c.with(func() { c.open = append(c.open, "Open") })
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may")
				was := c.names()
				for _, text := range []string{"two", "three"} {
					if err := savesInWord(t, d, p, text, 7); err != nil {
						t.Errorf("saving %s: %v", text, err)
					}
					waitsFor(d, 10*time.Minute)
				}
				all, err := d.List(By(t.Context(), 7), "open/team/may")
				names := []string{}
				for _, e := range all {
					names = append(names, e.Name)
				}
				if len(names) != 3 {
					t.Errorf("Word sees %q (%v)", names, err)
				}
				if err := closes(); err != nil {
					t.Error("closing:", err)
				}
				waitsFor(d, 10*time.Minute)
				expect(t, "the server", fmt.Sprint(c.names()), fmt.Sprint(was))
				expect(t, "the document", says(c.cabinet, c.at(p)), "three")
				if left := d.Changes(); len(left) > 0 {
					t.Errorf("these wait: %+v", left)
				}
			})
		})
	}
}

// TestAnotherWithTheOldName: Word has a report open, and a colleague puts that into the archive. No listing of the folder has it any more. Another
// program, such as Explorer, puts a new file with that name there. The mount for Windows asks for the spelling of the path first. The one in the
// archive does not get what that other program writes.
func TestAnotherWithTheOldName(t *testing.T) {
	const p, to = "open/team/may/Report.docx", "open/team/archive/Report.docx"
	for _, windows := range []bool{false, true} {
		for _, closed := range []bool{false, true} {
			for how := range 2 {
				t.Run(fmt.Sprintf("windows %v, closed %v, %d", windows, closed, how), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, d := withAFolder(t, p)
						c.with(func() { c.folders["open/team/archive"] = true })
						defer finish(t, d)
						defer time.Sleep(time.Hour)
						time.Sleep(time.Minute)
						sees(t, d, "open/team", "open/team/may")
						closes := opensInWord(t, d, p, 7)
						time.Sleep(time.Minute)
						c.carry(p, to)
						waitsFor(d, time.Minute)
						sees(t, d, "open/team/may", "open/team/archive")
						if closed {
							if err := closes(); err != nil {
								t.Fatal(err)
							}
							waitsFor(d, time.Hour)
						}
						all, err := d.List(By(t.Context(), 9), "open/team/may")
						for _, e := range all {
							if e.Name == "Report.docx" {
								t.Fatal("the folder still has it: ", err)
							}
						}
						at, who := p, By(t.Context(), 9)
						if windows {
							at = d.Spelled(who, p)
						}
						if e, err := d.Lookup(who, at); !errors.Is(err, ErrNotFound) {
							t.Errorf("the system hears that there is a %s of %d bytes, which no window shows (%v)", e.Name, e.Size, err)
						}
						if err := saves(t, d, at, wordy("of the other program"), how, 9); err != nil {
							t.Error(err)
						}
						waitsFor(d, 20*time.Minute)
						expect(t, "the one in the archive", says(c, to), "one")
						expect(t, "the new one", says(c, p), "of the other program")
						if !closed {
							_ = closes()
						}
					})
				})
			}
		}
	}
}

// TestTheOpenFolderIsNamedAnew: somebody gives the very folder another name that a person has opened for changes. What is saved then stays here,
// until the person opens it by its new name.
func TestTheOpenFolderIsNamedAnew(t *testing.T) {
	const p, now = "open/team/may/Plan of May.docx", "new/team/may/Plan of May.docx"
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("saved before %v", before), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, d := withAFolder(t, p)
				defer finish(t, d)
				defer time.Sleep(time.Hour)
				time.Sleep(time.Minute)
				closes := opensInWord(t, d, p, 7)
				time.Sleep(time.Minute)
				c.carry("open", "new")
				waitsFor(d, time.Minute)
				sees(t, d, "", "open", "open/team", "open/team/may")
				if before {
					if err := savesInWord(t, d, p, "two", 7); err != nil {
						t.Fatal(err)
					}
				}
				waitsFor(d, 10*time.Minute)
				expect(t, "before anybody opens it", says(c, now), "one")
				if err := d.Allow([]string{"new", "open"}, "", t.Logf); err != nil {
					t.Fatal(err)
				}
				d.AllowDeleting([]string{"new", "open"})
				waitsFor(d, 5*time.Minute)
				if before {
					expect(t, "what was saved before", says(c, now), "two")
				}
				if err := savesInWord(t, d, p, "three", 7); err != nil {
					t.Fatal(err)
				}
				waitsFor(d, 5*time.Minute)
				expect(t, "what was saved after that", says(c, now), "three")
				if err := closes(); err != nil {
					t.Fatal(err)
				}
				waitsFor(d, 5*time.Minute)
				c.with(func() {
					for at := range c.files {
						if strings.HasPrefix(at, "open/") || strings.HasPrefix(at, "new/team/") && at != now {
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
