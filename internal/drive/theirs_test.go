package drive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// silent is a server that does not answer to changes.
func silent(what, _ string) error {
	if what == "put" || what == "folder" {
		return ErrOffline
	}
	return nil
}

// zipped is a document with these parts: a name, what is in it, the next name, and so on.
func zipped(parts ...string) string {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for i := 0; i < len(parts); i += 2 {
		w, _ := z.Create(parts[i])
		io.WriteString(w, parts[i+1])
	}
	z.Close()
	return out.String()
}

const linksOf = "word/_rels/document.xml.rels"

// linked is a document with a text and a link.
func linked(text, to string) string {
	return zipped("[Content_Types].xml", "types", "word/document.xml", text, linksOf,
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="`+to+`" TargetMode="External"/></Relationships>`)
}

// some says whether any file on the server is like this.
func (c *cabinet) some(like func(data string) bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.files {
		if like(string(f.data)) {
			return true
		}
	}
	return false
}

// got says whether something ever arrived.
func (c *cabinet) got(data string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent[data]
}

// TestOnlyALinkChanged changes nothing but where a link leads, here and elsewhere. It is as much a change as any other.
func TestOnlyALinkChanged(t *testing.T) {
	const p = "open/Talk.docx"
	t.Run("here", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			d := desk(t, c, t.TempDir())
			d.make(t, p, linked("text", "https://old.example.com"))
			time.Sleep(time.Minute)
			c.touch(p)
			d.over(t, p, linked("text", "https://new.example.com"))
			time.Sleep(time.Minute)
			if links := part(c.has(p), linksOf); !strings.Contains(links, "new.example") {
				t.Errorf("the link was not sent: %s", links)
			}
			expect(t, "names", c.names(), []string{"Plan.txt", "Talk.docx"})
			finish(t, d)
		})
	})
	t.Run("elsewhere", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := newCabinet()
			c.save(p, linked("text", "https://old.example.com"))
			d := desk(t, c, t.TempDir())
			f, err := d.Open(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			// In its place, as a program that keeps the file open.
			buf := make([]byte, 4)
			f.ReadAt(t.Context(), buf, 0)
			put(t, f, string(buf))
			c.save(p, linked("text", "https://theirs.example.com"))
			if err := f.Truncate(t.Context(), 0); err != nil {
				t.Fatal(err)
			}
			put(t, f, linked("another text", "https://old.example.com"))
			shut(t, f)
			time.Sleep(time.Minute)
			if !c.some(func(data string) bool { return strings.Contains(part(data, linksOf), "theirs.example") }) {
				t.Errorf("their link is gone: %q", c.names())
			}
			finish(t, d)
		})
	})
}

// TestWhatCountsInADocument compares sums of documents that differ in one thing.
func TestWhatCountsInADocument(t *testing.T) {
	const (
		relations = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">%</Relationships>`
		kind      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
		page      = `<Relationship Id="rId1" Type="` + kind + `hyperlink" Target="https://example.com" TargetMode="External"/>`
		item      = `<Relationship Id="rId9" Type="` + kind + `customXml" Target="../customXml/item1.xml"/>`
		core      = `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/">%</cp:coreProperties>`
	)
	with := func(in, what string) string { return strings.Replace(in, "%", what, 1) }
	plain := []string{"[Content_Types].xml", "types", "word/document.xml", "text"}
	more := func(parts ...string) string { return zipped(append(slices.Clone(plain), parts...)...) }
	of := func(data string) string {
		is, err := sum(strings.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	is := of(more())
	for name, data := range map[string]string{
		"its types":                more("[trash]/0000.dat", "x"),
		"a schema of a library":    more("customXml/item1.xml", `<ct:contentTypeSchema xmlns:ct="http://schemas.microsoft.com/office/2006/metadata/contentType"/>`),
		"a form of a library":      more("customXml/item2.xml", `<FormTemplates xmlns="http://schemas.microsoft.com/sharepoint/v3/contenttype/forms"/>`, "customXml/itemProps2.xml", "x", "customXml/_rels/item2.xml.rels", "x"),
		"relations to these":       more(linksOf, with(relations, item)),
		"properties of a program":  more("docProps/app.xml", "<Properties><Application>Word</Application><TotalTime>4</TotalTime></Properties>", "docProps/custom.xml", "x"),
		"who saved it, and when":   more("docProps/core.xml", with(core, "<cp:lastModifiedBy>Minji</cp:lastModifiedBy><cp:revision>4</cp:revision>")),
		"the order, and a comment": zipped("word/document.xml", "text", "[Content_Types].xml", "other types"),
	} {
		if got := of(data); got != is {
			t.Errorf("%s makes it another document: %s and %s", name, got, is)
		}
	}
	seen := map[string]string{is: "nothing"}
	for name, data := range map[string]string{
		"a link":                     more(linksOf, with(relations, page+item)),
		"another link":               more(linksOf, with(relations, strings.Replace(page, "example.com", "example.org", 1))),
		"links that cannot be read":  more(linksOf, "<Relationships"),
		"a query":                    more("customXml/item1.xml", "\xff\xfe<\x00D\x00a\x00t\x00a\x00M\x00a\x00s\x00h\x00u\x00p\x00>\x00"),
		"another query":              more("customXml/item1.xml", "\xff\xfe<\x00D\x00a\x00t\x00a\x00>\x00"),
		"a title":                    more("docProps/core.xml", with(core, "<dc:title>Plan</dc:title>")),
		"another title":              more("docProps/core.xml", with(core, "<dc:title>Plans</dc:title>")),
		"the same as its keywords":   more("docProps/core.xml", with(core, "<cp:keywords>Plans</cp:keywords>")),
		"the text":                   zipped("[Content_Types].xml", "types", "word/document.xml", "Text"),
		"a picture beside the text":  more("word/media/image1.png", "x"),
		"a file that is no document": "text",
	} {
		got := of(data)
		if other, twice := seen[got]; twice {
			t.Errorf("%s and %s are the same: %s", name, other, got)
		}
		seen[got] = name
	}
}

// TestSavedOverWhatNobodySaw has somebody else save while a file is open here, and programs that save in their ways after that.
func TestSavedOverWhatNobodySaw(t *testing.T) {
	const p = "open/Plan.txt"
	for name, save := range map[string]func(t *testing.T, d *Drive, data string){
		"in its place": func(t *testing.T, d *Drive, data string) { d.over(t, p, data) },
		"a new file over it": func(t *testing.T, d *Drive, data string) {
			d.make(t, "open/x.tmp", data)
			d.move(t, "open/x.tmp", p)
		},
		"the old one out of the way": func(t *testing.T, d *Drive, data string) {
			d.make(t, "open/~WRD1.tmp", data)
			d.move(t, p, "open/~WRL1.tmp")
			d.move(t, "open/~WRD1.tmp", p)
			d.delete(t, "open/~WRL1.tmp")
		},
	} {
		for _, closed := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", closed", false: ", still open"}[closed], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					d := desk(t, c, t.TempDir())
					f, err := d.Open(t.Context(), p)
					if err != nil {
						t.Fatal(err)
					}
					f.Shared()
					buf := make([]byte, 20)
					f.ReadAt(t.Context(), buf, 0)
					if closed {
						f.Done()
					}
					time.Sleep(time.Minute)
					c.save(p, "theirs")
					time.Sleep(20 * time.Minute)
					if !closed {
						// Something else looks at the new one, as a file manager does for its preview.
						d.has(t, p)
					}
					save(t, d, "mine")
					time.Sleep(time.Minute)
					expect(t, "the file", c.has(p), "theirs")
					names := c.names()
					if len(names) != 2 || !strings.HasPrefix(names[0], "Plan (conflict ") || c.has("open/"+names[0]) != "mine" {
						t.Fatalf("%q", names)
					}
					// The program goes on, and what it saves goes into the copy that it has already.
					save(t, d, "mine, longer")
					time.Sleep(20 * time.Minute)
					save(t, d, "mine, the longest")
					time.Sleep(time.Minute)
					expect(t, "names", c.names(), names)
					expect(t, "the file", c.has(p), "theirs")
					expect(t, "the copy", c.has("open/"+names[0]), "mine, the longest")
					// Now somebody looks at what the others saved, and saves over it.
					if !closed {
						f.Done()
					}
					time.Sleep(time.Hour)
					expect(t, "here", d.has(t, p), "theirs")
					save(t, d, "both")
					time.Sleep(time.Minute)
					expect(t, "names", c.names(), names)
					expect(t, "the file", c.has(p), "both")
					finish(t, d)
				})
			})
		}
	}
}

// TestSavedAgainAndAgain has a program that keeps the first version open while another one saves many times, with nobody else
// there. None of that is a conflict.
func TestSavedAgainAndAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		const p = "open/Plan.txt"
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		f.Shared()
		f.ReadAt(t.Context(), make([]byte, 5), 0)
		for i, wait := range []time.Duration{time.Second, 5 * time.Second, 40 * time.Second, time.Hour, 24 * time.Hour, time.Minute} {
			data := strings.Repeat("x", i+1)
			if i%2 == 0 {
				d.make(t, "open/x.tmp", data)
				d.move(t, "open/x.tmp", p)
			} else {
				d.over(t, p, data)
			}
			time.Sleep(wait)
			d.Rest()
			c.touch(p)
			time.Sleep(wait)
		}
		expect(t, "names", c.names(), []string{"Plan.txt"})
		expect(t, "the file", c.has(p), "xxxxxx")
		f.Done()
		finish(t, d)
	})
}

// TestANewTagSinceItWasRead gives a file another tag after a program here has read it, and nothing else changes.
func TestANewTagSinceItWasRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		const p = "open/Plan.txt"
		d.has(t, p)
		c.touch(p)
		d.make(t, "open/x.tmp", "mine")
		d.move(t, "open/x.tmp", p)
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"Plan.txt"})
		expect(t, "the file", c.has(p), "mine")
		finish(t, d)
	})
}

// untagged is a server whose listings have no tags, as those that come from the index for a while.
type untagged struct{ *cabinet }

func (c untagged) List(ctx context.Context, p string) ([]Entry, error) {
	all, err := c.cabinet.List(ctx, p)
	for i := range all {
		all[i].ETag = ""
	}
	return all, err
}

func TestAListingWithoutTags(t *testing.T) {
	const p = "open/Plan.txt"
	saves := map[string]func(t *testing.T, d *Drive){
		"in its place":       func(t *testing.T, d *Drive) { d.over(t, p, "mine") },
		"a new file over it": func(t *testing.T, d *Drive) { d.make(t, "open/x.tmp", "mine"); d.move(t, "open/x.tmp", p) },
		"the old one out of the way": func(t *testing.T, d *Drive) {
			d.make(t, "open/~WRD1.tmp", "mine")
			d.move(t, p, "open/~WRL1.tmp")
			d.move(t, "open/~WRD1.tmp", p)
		},
	}
	for name, save := range saves {
		for _, others := range []bool{false, true} {
			for _, read := range []bool{false, true} {
				t.Run(name+map[bool]string{true: ", somebody else saves"}[others]+map[bool]string{true: ", read before"}[read], func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c := newCabinet()
						d := New(untagged{c}, NewMemory(1<<20), nil, "x")
						if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
							t.Fatal(err)
						}
						expect(t, "names here", d.names(t, "open"), []string{"Plan.txt"})
						if read {
							d.has(t, p)
						}
						want := []string{"mine"}
						if others {
							time.Sleep(5 * time.Second)
							c.save(p, "theirs, and longer")
							want = append(want, "theirs, and longer")
						}
						save(t, d)
						time.Sleep(time.Minute)
						for _, data := range want {
							if !c.some(func(is string) bool { return is == data }) {
								t.Errorf("%q is gone: %q", data, c.names())
							}
						}
						if len(c.names()) != len(want) {
							t.Errorf("%q", c.names())
						}
						finish(t, d)
					})
				})
			}
		}
	}
}

// TestAnOldHandle has two programs here. One has had the file open since before somebody else saved it, and writes after the other.
func TestAnOldHandle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		const p = "open/Plan.txt"
		a, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		a.Shared()
		time.Sleep(time.Minute)
		c.save(p, "theirs")
		time.Sleep(20 * time.Minute)
		d.names(t, "open")
		time.Sleep(justNow)
		d.over(t, p, "of the second")
		time.Sleep(time.Minute)
		if err := a.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		put(t, a, "of the first")
		shut(t, a)
		time.Sleep(time.Minute)
		if !c.got("of the first") || c.has(p) != "of the second" {
			t.Errorf("closed without an error, and nowhere: %q, %q", c.names(), c.has(p))
		}
		finish(t, d)
	})
}

// TestWritingToAFileThatWasPutAside opens a file, gives it a name for a backup, and writes to it only then.
func TestWritingToAFileThatWasPutAside(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		f.Shared()
		d.move(t, "open/Plan.txt", "open/Plan.txt~")
		put(t, f, "THE")
		expect(t, "the backup", d.has(t, "open/Plan.txt~"), "THE old plan")
		shut(t, f)
		time.Sleep(time.Hour)
		expect(t, "the server", c.has("open/Plan.txt"), "the old plan")
		finish(t, d)
	})
}

// TestTheSameSize has somebody else save a version with as many bytes while the one before is open here.
func TestTheSameSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		const p = "open/Plan.txt"
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		c.save(p, "the NEW plan")
		_, err = f.WriteAt(t.Context(), []byte("mine"), 0)
		shut(t, f)
		time.Sleep(time.Minute)
		if !errors.Is(err, ErrChanged) || c.has(p) != "the NEW plan" {
			t.Errorf("%v: %q has %q", err, c.names(), c.has(p))
		}
		// The next one who opens it has the new one.
		expect(t, "here", d.has(t, p), "the NEW plan")
		finish(t, d)
	})
}

// TestADateIsAName makes files and folders with names that Excel could give its own.
func TestADateIsAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		for _, p := range []string{"open/20261228", "open/12345678", "open/New folder"} {
			if _, err := d.Mkdir(t.Context(), p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
		// As the Explorer makes one.
		d.move(t, "open/New folder", "open/20261229")
		d.make(t, "open/20261229/a.txt", "a")
		c.with(func() { c.fail = silent })
		finish(t, d)
		c.with(func() { c.fail = nil })
		d = desk(t, c, dir)
		d.make(t, "open/20261230", "with a date")
		time.Sleep(5 * time.Second)
		expect(t, "with a date", c.has("open/20261230"), "with a date")
		// Excel is done with its file at once, and a person is not.
		d.make(t, "open/5A3F2C10", "of Excel")
		d.move(t, "open/5A3F2C10", "open/Book.xlsx")
		d.make(t, "open/00012345", "a number")
		time.Sleep(time.Minute)
		expect(t, "a number, too early", c.has("open/00012345"), "nothing")
		time.Sleep(10 * time.Minute)
		expect(t, "a number", c.has("open/00012345"), "a number")
		expect(t, "names", c.names(), []string{"00012345", "12345678/", "20261228/", "20261229/", "20261229/a.txt", "20261230", "Book.xlsx", "Plan.txt"})
		finish(t, d)
	})
}

// copiedTo takes a folder as the disk has it at this moment.
func copiedTo(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	for _, p := range left(t, from) {
		data, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err == nil {
			if err := os.WriteFile(filepath.Join(to, filepath.Base(p)), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return to
}

// TestTheEndInARename ends the program between the steps of a rename.
func TestTheEndInARename(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		const p = "open/Plan.txt"
		c.with(func() { c.fail = silent })
		d.over(t, p, "saved and closed")
		d.make(t, "open/x.tmp", "the next one")
		one := d.out.Load().at("open/x.tmp")
		// The disk is slow for this record.
		one.io.RLock()
		done := make(chan error)
		go func() { done <- d.Rename(t.Context(), "open/x.tmp", p, true) }()
		for one.entry().Name != "Plan.txt" {
			runtime.Gosched()
		}
		// Time stands still while somebody waits for a lock.
		for range 10_000 {
			runtime.Gosched()
		}
		after := copiedTo(t, dir)
		one.io.RUnlock()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		// After it, only the new one is there.
		if all := left(t, dir); len(all) != 2 {
			t.Errorf("%q", all)
		}
		finish(t, d)
		c.with(func() { c.fail = nil })
		e := desk(t, c, after)
		expect(t, "after a restart", e.has(t, p), "saved and closed")
		time.Sleep(time.Hour)
		expect(t, "the server", c.has(p), "saved and closed")
		finish(t, e)
	})
	// A folder, of whose files not all have been written down under the new path.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.Mkdir(t.Context(), "open/New folder")
		d.make(t, "open/New folder/a.txt", "a")
		record := d.out.Load().at("open/New folder").key
		// The record of the folder is the first one. Everything else is still as it was before.
		after := copiedTo(t, dir)
		before, err := os.ReadFile(filepath.Join(after, record))
		if err := errors.Join(err, d.Rename(t.Context(), "open/New folder", "open/Plans", true)); err != nil {
			t.Fatal(err)
		}
		now, err := os.ReadFile(filepath.Join(dir, record))
		if err := errors.Join(err, os.WriteFile(filepath.Join(after, record), now, 0o600)); err != nil || bytes.Equal(before, now) {
			t.Fatalf("%s, and before %s: %v", now, before, err)
		}
		finish(t, d)
		c.with(func() { c.fail = nil })
		e := desk(t, c, after)
		time.Sleep(time.Hour)
		if all := e.Changes(); len(all) > 0 || !c.got("a") {
			t.Errorf("%+v does not go out: %q", all, c.names())
		}
		finish(t, e)
	})
}

// TestTheEndWhileItIsSent switches the computer off while a version arrives.
func TestTheEndWhileItIsSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		const p = "open/Plan.txt"
		after := ""
		c.arrives = func(string, string) {
			if after == "" {
				after = copiedTo(t, dir)
			}
		}
		d.over(t, p, "second")
		time.Sleep(time.Minute)
		synctest.Wait()
		expect(t, "the server", c.has(p), "second")
		finish(t, d)
		// The next morning nobody is signed in yet, and the person goes on with the file.
		c.with(func() { c.fail = func(string, string) error { return ErrSignedOut } })
		e := desk(t, c, after)
		time.Sleep(time.Minute)
		expect(t, "here", e.has(t, p), "second")
		e.over(t, p, "third")
		c.with(func() { c.fail = nil })
		e.Retry()
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"Plan.txt"})
		expect(t, "the server", c.has(p), "third")
		finish(t, e)
	})
}

// TestAWriteThatFails has the disk refuse something in the middle of a file.
func TestAWriteThatFails(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("nothing is refused")
	}
	// refuses lets nothing new be made in a folder while something is done.
	refuses := func(dir string, do func()) {
		os.Chmod(dir, 0o500)
		defer os.Chmod(dir, 0o700)
		do()
	}
	// The first part is on its way, and the second one is lost.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		c.slow = 10 * time.Second
		d := desk(t, c, dir)
		f := create(t, d, "open/New.txt", "aaaa....")
		if err := f.Flush(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		refuses(dir, func() {
			if _, err := f.WriteAt(t.Context(), []byte("bbbb"), 4); err == nil {
				t.Error("it was written")
			}
		})
		if _, err := f.WriteAt(t.Context(), []byte("cccc"), 8); err != nil {
			t.Error(err)
		}
		if err := f.Flush(); err == nil {
			t.Error("a file with a hole was closed without an error")
		}
		f.Done()
		time.Sleep(time.Minute)
		if got := c.has("open/New.txt"); got != "aaaa...." {
			t.Errorf("a file with a hole went out: %q", got)
		}
		finish(t, d)
	})
	// The same with a file that is on the server, whose first change fails.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), filepath.Join(t.TempDir(), "outbox")
		os.Mkdir(dir, 0o700)
		d := desk(t, c, dir)
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		refuses(dir, func() {
			if _, err := f.WriteAt(t.Context(), []byte("THE"), 0); err == nil {
				t.Error("it was written")
			}
		})
		if _, err := f.WriteAt(t.Context(), []byte("PLAN"), 8); err != nil {
			t.Error(err)
		}
		if err := f.Flush(); err == nil {
			t.Error("a file with a hole was closed without an error")
		}
		// It begins anew, and all is well.
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Error(err)
		}
		put(t, f, "a new plan")
		shut(t, f)
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "a new plan")
		finish(t, d)
	})
	// Half a version is on the disk under a record that says that it is whole.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		const p = "open/Plan.txt"
		d.over(t, p, "1111 2222 3333")
		f, err := d.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		refuses(dir, func() { f.WriteAt(t.Context(), []byte("AAAA"), 0) })
		put(t, f, "AAAA")
		after := copiedTo(t, dir)
		f.Done()
		finish(t, d)
		c.with(func() { c.fail = nil })
		e := desk(t, c, after)
		time.Sleep(time.Minute)
		expect(t, "the server", c.has(p), "the old plan")
		finish(t, e)
	})
	// The disk is full when the drive starts.
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.over(t, "open/Plan.txt", "saved")
		f := create(t, d, "open/New.txt", "half")
		synctest.Wait()
		after := copiedTo(t, dir)
		f.Done()
		finish(t, d)
		c.with(func() { c.fail = nil })
		var e *Drive
		refuses(after, func() { e = desk(t, c, after) })
		time.Sleep(time.Hour)
		expect(t, "the server", c.has("open/Plan.txt"), "saved")
		if len(e.Changes()) > 0 || !c.some(func(data string) bool { return data == "half" }) {
			t.Errorf("%+v, %q", e.Changes(), c.names())
		}
		finish(t, e)
	})
}

// TestAClockThatWasWrong starts with something that was saved in the future.
func TestAClockThatWasWrong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.make(t, "open/a.txt", "a")
		finish(t, d)
		for _, p := range left(t, dir) {
			if data, _ := os.ReadFile(p); filepath.Ext(p) == ".json" {
				os.WriteFile(p, []byte(strings.ReplaceAll(string(data), `"2000-`, `"2001-`)), 0o600)
			}
		}
		c.with(func() { c.fail = nil })
		d = desk(t, c, dir)
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/a.txt"), "a")
		finish(t, d)
	})
}

// TestADiskThatTakesLong closes a file whose contents take longer to get to the disk than a closed file waits. The program gives it
// its name only then.
func TestADiskThatTakesLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		f := create(t, d, "open/.big.bin.LOe05W", "all of it")
		d.out.Load().sync = func(f *os.File) error {
			time.Sleep(3 * time.Second)
			return f.Sync()
		}
		if err := f.Flush(); err != nil {
			t.Fatal(err)
		}
		f.Done()
		time.Sleep(time.Second)
		d.move(t, "open/.big.bin.LOe05W", "open/big.bin")
		time.Sleep(time.Minute)
		expect(t, "names", c.names(), []string{"Plan.txt", "big.bin"})
		finish(t, d)
	})
}

// TestClosedWhileItIsOpen closes a folder in which programs have files open.
func TestClosedWhileItIsOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
		d := desk(t, c, dir)
		// One that SharePoint has, one that waits, one that is for the program alone, and one that is only half there.
		var all []*File
		sent := create(t, d, "open/sent.txt", "sent, ")
		sent.Flush()
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/sent.txt"), "sent, ")
		c.with(func() { c.fail = silent })
		waits := create(t, d, "open/waits.txt", "waits, ")
		waits.Flush()
		all = append(all, sent, waits, create(t, d, "open/x.tmp", "scratch, "), create(t, d, "open/half.txt", "half, "))
		// Saved here, and out of the way for a new version that never came.
		d.make(t, "open/Old.txt", "saved, and nowhere else")
		d.move(t, "open/Old.txt", "open/Old.txt~")
		d.make(t, "open/00012345", "a number")
		for range 2 {
			d.Allow(nil, dir, t.Logf)
			saved, err := d.Rescue(to)
			for i := range saved {
				saved[i] = strings.TrimPrefix(filepath.ToSlash(saved[i]), filepath.ToSlash(to)+"/open/")
			}
			slices.Sort(saved)
			if err != nil {
				t.Error(err)
			}
			if len(saved) > 0 && (len(saved) != 4 || saved[0] != "00012345" || saved[1] != "Old.txt~" || !strings.HasPrefix(saved[2], "half (recovered ") || saved[3] != "waits.txt") {
				t.Errorf("%q", saved)
			}
			for _, f := range all {
				if _, err := f.WriteAt(t.Context(), []byte("and more"), 6); !errors.Is(err, ErrClosed) {
					t.Errorf("%s: written, and nowhere: %v", f.here().path, err)
				}
			}
			// They are not written to either when the folder is open again: what was in them is elsewhere.
			d.Allow([]string{"open"}, dir, t.Logf)
		}
		for _, f := range all {
			if _, err := f.WriteAt(t.Context(), []byte("and more"), 6); !errors.Is(err, ErrClosed) {
				t.Errorf("%s: written, and nowhere: %v", f.here().path, err)
			}
			f.Done()
		}
		finish(t, d)
	})
}

// TestOpenAgainMeanwhile opens a folder again while something is still being taken out of it.
func TestOpenAgainMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir, to := newCabinet(), t.TempDir(), t.TempDir()
		d := desk(t, c, dir)
		c.with(func() { c.fail = silent })
		d.make(t, "open/a.txt", "a")
		d.Allow(nil, dir, t.Logf)
		one := d.out.Load().at("open/a.txt")
		one.io.Lock()
		done := make(chan []string)
		go func() { saved, _ := d.Rescue(to); done <- saved }()
		for range 10_000 {
			runtime.Gosched()
		}
		d.Allow([]string{"open"}, dir, t.Logf)
		one.io.Unlock()
		saved := <-done
		c.with(func() { c.fail = nil })
		d.Retry()
		time.Sleep(time.Minute)
		if len(saved) > 0 || c.has("open/a.txt") != "a" {
			t.Errorf("%q, and the server has %q", saved, c.has("open/a.txt"))
		}
		if _, err := os.Stat(filepath.Join(to, "open/a.txt")); err == nil {
			t.Error("there is a copy of it too")
		}
		finish(t, d)
	})
}

// TestNobodysWorkIsWrittenOver has people here and elsewhere add lines to the same files, each to the text that they have read, in
// any order and with a bad connection. A line that was saved and is in no file at the end was written over by somebody who had never
// seen it.
func TestNobodysWorkIsWrittenOver(t *testing.T) {
	for seed := range roundsOr(90) {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { manyAuthors(t, seed) })
		})
	}
}

// author is a program here that has a text on the screen.
type author struct {
	text string
	// open is the file, for one that keeps it open.
	open *File
}

func manyAuthors(t *testing.T, seed int) {
	r := rand.New(rand.NewPCG(uint64(seed), 21))
	c, dir, kept := newCabinet(), t.TempDir(), t.TempDir()
	c.slow = time.Duration(r.IntN(8000)) * time.Millisecond
	dice := rand.New(rand.NewPCG(uint64(seed), 22))
	c.fail = func(what, _ string) error {
		if what != "list" && dice.IntN(8) == 0 {
			return []error{ErrOffline, ErrSignedOut, ErrLocked}[dice.IntN(3)]
		}
		return nil
	}
	c.lose = func(string, string) bool { return dice.IntN(8) == 0 }
	// The last one is not there yet.
	names := []string{"open/a.txt", "open/b.txt", "open/c.txt", "open/d.txt"}
	for _, p := range names[:3] {
		c.save(p, "begin\n")
	}
	start := func() *Drive {
		d := New(still{c}, NewMemory(1<<20), nil, "x")
		c.with(func() { c.open = []string{"open"} })
		if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := start()
	// Up to three programs have a file on the screen, and there is one more, which only looks.
	here, many, looks := map[int]*author{}, 1+seed%3, 99
	// saved are the lines that have to be somewhere at the end, by the path that they were saved under.
	saved := map[string][]string{}
	var log []string
	note := func(format string, args ...any) {
		log = append(log, time.Now().Format("04:05.0 ")+fmt.Sprintf(format, args...))
	}
	leave := func(who int) {
		if a := here[who]; a != nil && a.open != nil {
			a.open.Done()
		}
		delete(here, who)
	}
	keeps := func(p, text, line string) {
		// A program that has not read what another one here saved writes over that, as on every disk. What somebody else wrote
		// has to stay.
		saved[p] = append(slices.DeleteFunc(saved[p], func(one string) bool {
			return !strings.HasPrefix(one, "theirs") && !strings.Contains("\n"+text, "\n"+one)
		}), line)
	}
	for n := range 60 {
		time.Sleep([]time.Duration{100 * time.Millisecond, 3 * time.Second, 40 * time.Second, 15 * time.Minute}[r.IntN(4)])
		number := r.IntN(len(names))
		p, who := names[number], number*many+r.IntN(many)+1
		line := fmt.Sprintf("line %d\n", n)
		a := here[who]
		switch what := r.IntN(10); {
		case what < 3 || what < 6 && a == nil:
			// Somebody opens it, or opens it anew.
			leave(who)
			f, err := d.Open(t.Context(), p)
			if err != nil {
				continue
			}
			f.By(who).Shared()
			buf := make([]byte, 4096)
			size, err := f.ReadAt(t.Context(), buf, 0)
			if !errors.Is(err, io.EOF) {
				f.Done()
				continue
			}
			here[who] = &author{text: string(buf[:size])}
			if r.IntN(2) == 0 {
				here[who].open = f
			} else {
				f.Done()
			}
			note("%s is read by %d: %q", p, who, here[who].text)
		case what < 6:
			text := a.text + line
			how := r.IntN(ways)
			if err := saves(t, d, p, text, how, who); err != nil {
				note("%s is not saved by %d, %d: %v", p, who, how, err)
				continue
			}
			a.text = text
			keeps(p, text, line)
			note("%s is saved by %d, %d: %q", p, who, how, text)
		case what == 6:
			// A file manager looks at it.
			if f, err := d.Open(t.Context(), p); err == nil {
				f.By(looks).Shared().ReadAt(t.Context(), make([]byte, 10), 0)
				f.Done()
				note("%s is looked at: %s", p, f.Entry().ETag)
			} else if a == nil && errors.Is(err, ErrNotFound) {
				// Somebody else can have made one a moment ago, and then this one is not new.
				f, err := d.Create(By(t.Context(), who), p, true)
				if err != nil {
					continue
				}
				put(t, f.Shared(), line)
				shut(t, f)
				here[who] = &author{text: line}
				keeps(p, line, line)
				note("%s is new, by %d: %q", p, who, line)
			}
		case what == 7:
			c.mu.Lock()
			if f := c.files[p]; f != nil {
				f.version++
			}
			c.mu.Unlock()
			note("%s has a new tag", p)
		case what == 8:
			c.mu.Lock()
			text := "theirs, " + line
			if f := c.files[p]; f != nil {
				text = string(f.data) + text
			}
			c.store(p, []byte(text))
			c.mu.Unlock()
			saved[p] = append(saved[p], "theirs, "+line)
			note("%s is saved elsewhere: %q", p, text)
		case r.IntN(3) == 0:
			// Somebody closes the folder, and opens it again. What was not sent is kept elsewhere.
			if err := d.Allow(nil, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Rescue(kept); err != nil {
				t.Fatal(err)
			}
			if r.IntN(2) == 0 {
				time.Sleep(time.Minute)
			}
			if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
				t.Fatal(err)
			}
			note("closed for a moment")
		case r.IntN(3) == 0:
			// The drive ends, and with it what it knows of who has read what.
			for _, who := range slices.Sorted(maps.Keys(here)) {
				leave(who)
			}
			note("the end, and another begin")
			finish(t, d)
			d = start()
		}
	}
	for _, who := range slices.Sorted(maps.Keys(here)) {
		leave(who)
	}
	c.with(func() { c.fail, c.lose = nil, nil })
	d.Retry()
	time.Sleep(time.Hour)
	if all := d.Changes(); len(all) != 0 {
		t.Errorf("seed %d: %+v did not go out", seed, all)
	}
	var beside []string
	_ = filepath.WalkDir(kept, func(at string, e os.DirEntry, _ error) error {
		if e != nil && !e.IsDir() {
			data, _ := os.ReadFile(at)
			beside = append(beside, string(data))
		}
		return nil
	})
	for _, line := range slices.Concat(slices.Collect(maps.Values(saved))...) {
		has := func(data string) bool { return strings.Contains("\n"+data, "\n"+line) }
		if !c.some(has) && !slices.ContainsFunc(beside, has) {
			t.Errorf("seed %d: %q is gone\n%s", seed, line, strings.Join(log, "\n"))
			break
		}
	}
	finish(t, d)
}

// ways is how many ways of saving there are.
const ways = 6

// saves writes a text as one of these kinds of programs does.
func saves(t *testing.T, d *Drive, p, text string, how, program int) error {
	ctx := By(t.Context(), program)
	write := func(p string) error {
		f, err := d.Create(ctx, p, false)
		if err != nil {
			return err
		}
		defer f.Done()
		if err := f.Shared().Truncate(ctx, 0); err != nil {
			return err
		}
		if _, err := f.WriteAt(ctx, []byte(text), 0); err != nil {
			return err
		}
		return f.Flush()
	}
	fresh, old := path.Dir(p)+"/x.tmp", path.Dir(p)+"/old.tmp"
	switch how {
	case 0:
		return write(p)
	case 3:
		// It writes all of it from the start, and cuts off the rest of the old one after that.
		f, err := d.Create(ctx, p, false)
		if err != nil {
			return err
		}
		defer f.Done()
		if _, err := f.Shared().WriteAt(ctx, []byte(text), 0); err != nil {
			return err
		}
		return errors.Join(f.Truncate(ctx, int64(len(text))), f.Flush())
	case 4:
		// As vim: it writes the new one right into the place of the old one, which it has put out of the way.
		if err := d.Rename(ctx, p, p+"~", true); err != nil {
			return err
		}
		if err := write(p); err != nil {
			return errors.Join(err, d.Rename(ctx, p+"~", p, true))
		}
		return d.Remove(ctx, p+"~", nil)
	}
	if err := write(fresh); err != nil {
		return err
	}
	if how == 1 {
		return d.Rename(ctx, fresh, p, true)
	}
	mover := ctx
	if how == 2 {
		// Windows does not say who does this.
		mover = t.Context()
	}
	if err := d.Rename(mover, p, old, true); err != nil {
		return err
	}
	if err := d.Rename(mover, fresh, p, true); err != nil {
		return errors.Join(err, d.Rename(mover, old, p, true))
	}
	return d.Remove(ctx, old, nil)
}

// TestOverAVersionThatNobodyHasSeen has a program write to a name without a look at what is there, as an export does. Somebody else has
// saved that a moment ago. The drive may know of it already, because the folder is in view, and no program here does.
func TestOverAVersionThatNobodyHasSeen(t *testing.T) {
	for how := range ways {
		for _, p := range []string{"open/Plan.txt", "open/New.txt"} {
			for _, knows := range []string{"", "the drive", "a listing just now", "a listing"} {
				t.Run(fmt.Sprintf("%s, %d, %s knows it", p, how, knows), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c := newCabinet()
						d, _ := bench(t, c, t.TempDir())
						d.names(t, "open")
						var w *Watched
						if knows != "" {
							w = d.Watch("open", func(bool) {})
						}
						time.Sleep(20 * time.Second)
						c.save(p, "theirs")
						time.Sleep(20 * time.Second)
						list := func() ([]Entry, bool) {
							all, err := d.List(t.Context(), "open")
							return all, err == nil
						}
						if knows == "the drive" {
							list = func() ([]Entry, bool) { return d.Shown("open") }
						}
						for has := knows == ""; !has; time.Sleep(time.Second) {
							all, _ := list()
							has = slices.ContainsFunc(all, func(e Entry) bool { return "open/"+e.Name == p && e.Size == int64(len("theirs")) })
						}
						if knows == "a listing" {
							time.Sleep(justNow)
						}
						// A listing that is too old for this ends some of them with an error, and nothing has happened then.
						err := saves(t, d, p, "mine", how, saver)
						time.Sleep(time.Hour)
						switch got := c.has(p); {
						case strings.HasPrefix(knows, "a listing"):
							if err != nil || got != "mine" {
								t.Errorf("%v, and it has %q", err, got)
							}
						case got != "theirs" || err == nil && !c.got("mine"):
							t.Errorf("%v, and there is %q: %q", err, c.names(), got)
						}
						if w != nil {
							over(w)
						}
						finish(t, d)
					})
				})
			}
		}
	}
}

// TestAReportOverRestarts has a computer that is off at night. Each evening something changes about the document on SharePoint, and what
// is in it stays: a column of the library is filled in, or SharePoint writes into it. The next day a program writes it anew.
func TestAReportOverRestarts(t *testing.T) {
	for _, p := range []string{"open/Report.csv", "open/Report.docx"} {
		t.Run(p, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, disk, dir := newCabinet(), t.TempDir(), t.TempDir()
				text := func(day int) string { return fmt.Sprintf("day %d", day) }
				if strings.HasSuffix(p, ".docx") {
					text = func(day int) string { return wordy(fmt.Sprintf("day %d", day)) }
				}
				today := func(day int) {
					copies, err := OpenCopies(disk, 1<<24)
					if err != nil {
						t.Fatal(err)
					}
					d := New(c, NewMemory(1<<20), copies, "x")
					if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					if err := saves(t, d, p, text(day), day%2, 100+day); err != nil {
						t.Fatal(err)
					}
					// The listing of this day is on the disk, with the file in it.
					time.Sleep(12 * time.Minute)
					d.names(t, "open")
					time.Sleep(time.Minute)
					finish(t, d)
				}
				for day := range 4 {
					today(day)
					time.Sleep(time.Hour)
					c.with(func() {
						f := c.files[p]
						f.data, f.modified, f.version = stamped(f.data), f.modified.Add(time.Hour), f.version+1
					})
					time.Sleep(20 * time.Hour)
					expect(t, "the files", c.names(), []string{"Plan.txt", path.Base(p)})
				}
				c.save(p, "of a colleague")
				time.Sleep(time.Hour)
				today(4)
				if len(c.names()) != 3 || c.has(p) != "of a colleague" {
					t.Errorf("there is %q, and it has %q", c.names(), c.has(p))
				}
			})
		})
	}
}

// TestAnOldVersionAfterWhatWentFromHere has a program save that has read an old version. Since then a colleague has saved the file, and
// another program here on top of that. That one is known as ours on the disk, and it is still news for the first program.
func TestAnOldVersionAfterWhatWentFromHere(t *testing.T) {
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/Plan.txt"
				c := newCabinet()
				copies, err := OpenCopies(t.TempDir(), 1<<24)
				if err != nil {
					t.Fatal(err)
				}
				d := New(c, NewMemory(1<<20), copies, "x")
				if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
					t.Fatal(err)
				}
				old := readBy(t, d, p, 2)
				time.Sleep(time.Hour)
				c.save(p, "of a colleague")
				time.Sleep(time.Hour)
				all := readBy(t, d, p, 3) + ", and more"
				if err := saves(t, d, p, all, 0, 3); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				c.with(func() { c.files[p].version++ })
				time.Sleep(time.Hour)
				d.names(t, "open")
				time.Sleep(time.Minute)
				if err := saves(t, d, p, old+", mine", how, 2); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				if c.has(p) != all || !c.got(old+", mine") || len(c.names()) != 2 {
					t.Errorf("there is %q, and the file has %q", c.names(), c.has(p))
				}
				finish(t, d)
			})
		})
	}
}

// TestAReportOfEachDay has a program write the same document day after day, and it never looks at the one of the day before. SharePoint
// writes something into each of them. That is no reason for a copy, and somebody else who works on one is.
func TestAReportOfEachDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Report.docx"
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.names(t, "open")
		aDay := func() {
			for range 24 {
				time.Sleep(time.Hour)
				// It forgets who has read what after some hours.
				d.Rest()
			}
		}
		for day := range 5 {
			if err := saves(t, d, p, wordy(fmt.Sprintf("day %d", day)), []int{0, 1}[day%2], 100+day); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			c.with(func() {
				f := c.files[p]
				f.data, f.modified = []byte(wordy(fmt.Sprintf("day %d", day))), f.modified.Add(3*time.Second)
				f.version++
			})
			aDay()
			expect(t, "the files", c.names(), []string{"Plan.txt", "Report.docx"})
		}
		c.save(p, wordy("of a colleague"))
		time.Sleep(time.Minute)
		if err := saves(t, d, p, wordy("the last day"), 1, 200); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if len(c.names()) != 3 || part(c.has(p), "word/document.xml") != "of a colleague" {
			t.Errorf("there is %q", c.names())
		}
		aDay()
		// A person has heard of that. There is no other copy for the same version on each day after that.
		for day := range 3 {
			if err := saves(t, d, p, wordy(fmt.Sprintf("another day %d", day)), []int{0, 1}[day%2], 300+day); err != nil {
				t.Fatal(err)
			}
			aDay()
			if got := part(c.has(p), "word/document.xml"); len(c.names()) != 3 || got != fmt.Sprintf("another day %d", day) {
				t.Errorf("there is %q, and it has %q", c.names(), got)
			}
		}
		// The next one of a colleague is another one.
		c.save(p, wordy("of a colleague, again"))
		time.Sleep(time.Minute)
		if err := saves(t, d, p, wordy("the last day"), 1, 400); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if len(c.names()) != 4 || part(c.has(p), "word/document.xml") != "of a colleague, again" {
			t.Errorf("there is %q", c.names())
		}
		finish(t, d)
	})
}
