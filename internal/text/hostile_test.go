package text

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

// flat packs a text as most PDFs do.
func flat(s string) []string {
	var b bytes.Buffer
	z, _ := zlib.NewWriterLevel(&b, 9)
	io.WriteString(z, s)
	z.Close()
	return []string{"/Filter /FlateDecode", b.String()}
}

// TestSmallFilesThatAreLargeInside reads files that say in a few bytes what takes gigabytes or years. Anybody
// who may write into a library can put one there, and the drives of all who search it have to go on.
func TestSmallFilesThatAreLargeInside(t *testing.T) {
	if raced {
		t.Skip("this takes minutes with the race detector")
	}
	many := strings.Repeat
	word := func(body string) *bytes.Reader {
		return pack(t, "word/document.xml", "<w:document><w:body>"+body+"</w:body></w:document>")
	}
	workbook := func(sheets, shared, sheet string) *bytes.Reader {
		return pack(t, "xl/workbook.xml", "<workbook><sheets>"+sheets+"</sheets></workbook>", "xl/_rels/workbook.xml.rels", relations("r1", "worksheet", "worksheets/sheet1.xml"),
			"xl/sharedStrings.xml", "<sst>"+shared+"</sst>", "xl/worksheets/sheet1.xml", "<worksheet><sheetData>"+sheet+"</sheetData></worksheet>")
	}
	one := `<sheet name="A" r:id="r1"/>`
	for name, c := range map[string]struct {
		file string
		make func() *bytes.Reader
		// cut is whether there is more than was read, and err what else it says.
		cut bool
		err error
	}{
		"a place below zero in the table": {"a.pdf", func() *bytes.Reader {
			var b bytes.Buffer
			b.WriteString("%PDF-1.7\n")
			at := b.Len()
			fmt.Fprintf(&b, "5 0 obj\n<</Type /ObjStm /N 1 /First 4 /Length 32>>\nstream\n%-32s\nendstream\nendobj\n", "1 0 <</Type /Catalog>>")
			table := b.Len()
			data := "\x02" + many("\x00", 7) + "\x05" + many("\xff", 8) + "\x01" + many("\x00", 7) + string(rune(at)) + many("\x00", 8)
			fmt.Fprintf(&b, "9 0 obj\n<</Type /XRef /W [1 8 8] /Index [1 1 5 1] /Size 10 /Root 1 0 R /Length %d>>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", len(data), data, table)
			return bytes.NewReader(b.Bytes())
		}, false, ErrDamaged},
		"pages that have themselves twice": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Type /Pages /Kids 3 0 R>>"}, []string{"[<</Kids 3 0 R>> <</Kids 3 0 R>>]"})
		}, true, nil},
		"trailers without an end": {"a.pdf", func() *bytes.Reader { return bytes.NewReader([]byte("%PDF-1.4\n" + many("trailer[", 1<<17))) }, false, ErrDamaged},
		"objects without an end": {"a.pdf", func() *bytes.Reader {
			var b bytes.Buffer
			b.WriteString("%PDF-1.4\n")
			for i := range 10_000 {
				fmt.Fprintf(&b, "%d 0 obj[ ", i+1)
			}
			return bytes.NewReader(b.Bytes())
		}, false, ErrDamaged},
		"the same font a million times": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Contents 4 0 R /Resources <</Font 6 0 R>>>>"},
				flat(many("/F 1 Tf ", 1<<20)+"BT (end) Tj ET"), helvetica, []string{"<<" + many("/A 1 ", 50_000) + "/F 5 0 R>>"})
		}, false, nil},
		"a letter that means a book": {"a.pdf", func() *bytes.Reader {
			return page("BT /F 10 Tf (abc) Tj ET", plain, []string{"<</Subtype /Type1 /ToUnicode 6 0 R>>"}, flat("beginbfrange <0000> <FFFF> <"+many("0041", 50_000)+"> endbfrange"))
		}, false, nil},
		"fonts with a million letters": {"a.pdf", func() *bytes.Reader {
			fonts, use := "/Font <<", "BT "
			objects := [][]string{flat("beginbfchar " + many("<0001> <0041> ", 150_000) + "endbfchar")}
			for i := range 40 {
				objects = append(objects, []string{"<</Subtype /Type0 /Encoding /Identity-H /ToUnicode 5 0 R>>"})
				fonts += fmt.Sprintf("/F%d %d 0 R ", i, i+6)
				use += fmt.Sprintf("/F%d 10 Tf ", i)
			}
			return page(use+"<0001> Tj ET", fonts+">>", objects...)
		}, true, nil},
		"one line of millions of letters": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Contents 4 0 R /Resources <<" + plain + ">>>>"},
				flat("BT /F 10 Tf ("+many("abcdefgh", 2<<20)+") Tj ET"), helvetica)
		}, true, nil},
		"the same note on a page a hundred times": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Annots [" + many("<</Subtype /Text /Contents 4 0 R>>", 100) + "]>>"}, []string{"(" + many("a", 5<<20) + ")"})
		}, true, nil},
		"lists in lists": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Contents 4 0 R /Resources <<" + plain + ">>>>"},
				flat(many("["+many("[]", 1<<20)+"] ", 8)+"TJ"), helvetica)
		}, false, ErrPictures},
		"a word that stands for a book": {"a.pdf", func() *bytes.Reader {
			return page("BT /F 10 Tf "+many("/S /P BDC (a) Tj EMC ", 10_000)+"ET", plain+" /Properties 6 0 R", helvetica, []string{"<</P <</ActualText (" + many("a", 1<<20) + ")>>>>"})
		}, true, nil},
		"the same book for nothing": {"a.pdf", func() *bytes.Reader {
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Contents 4 0 R /Resources <<" + plain + " /Properties 6 0 R>>>>"},
				flat(many("/S /P BDC ", 6<<20)), helvetica, []string{"<</P <</ActualText (" + many("a", 1<<20) + ")>>>>"})
		}, true, nil},
		"fonts with the same long list of widths": {"a.pdf", func() *bytes.Reader {
			fonts, use, objects := "/Font <<", "", [][]string{{"[" + many("0 0 1 ", 170_000) + "]"}}
			for i := range 480 {
				objects = append(objects, []string{"<</Subtype /Type0 /Encoding /Identity-H /DescendantFonts [<</W 5 0 R>>]>>"})
				fonts += fmt.Sprintf("/F%d %d 0 R ", i, i+6)
				use += fmt.Sprintf("/F%d 1 Tf ", i)
			}
			return page(use, fonts+">>", objects...)
		}, true, nil},
		"fonts that stand where they are used": {"a.pdf", func() *bytes.Reader {
			var fonts, use strings.Builder
			for i := range 250_000 {
				fmt.Fprintf(&fonts, "/%x<<>>", i)
				fmt.Fprintf(&use, "/%x 1 Tf ", i)
			}
			return page(use.String(), "/Font <<"+fonts.String()+">>")
		}, true, nil},
		"what is packed twice, and wrong the second time": {"a.pdf", func() *bytes.Reader {
			packed := flat(many("a", 63<<20))
			packed[0] = "/Filter [/FlateDecode /FlateDecode]"
			return document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"}, []string{"<</Contents [" + many("4 0 R ", 100_000) + "]>>"}, packed)
		}, true, nil},
		"pictures without an end": {"a.pdf", func() *bytes.Reader { return page(many("BI/F/A85 ID EI ", 250_000), plain, helvetica) }, false, nil},
		"cells without anything":  {"a.docx", func() *bytes.Reader { return word("<w:p><w:t>x</w:t></w:p>" + many("<tc/>", 20<<20)) }, false, nil},
		"boxes in a long line": {"a.docx", func() *bytes.Reader {
			return word("<w:p><w:t>" + many("a", 7<<20) + "</w:t>" + many("<txbxContent/>", 10<<20) + "</w:p>")
		}, false, nil},
		"one word of a hundred megabytes": {"a.docx", func() *bytes.Reader { return word("<w:p><w:t>" + many("a", 100<<20) + "</w:t></w:p>") }, true, nil},
		"nothing at all, very often":      {"a.docx", func() *bytes.Reader { return word(many("<a/>", 70<<20)) }, true, nil},
		"a row of long cells": {"a.xlsx", func() *bytes.Reader {
			return workbook(one, "<si><t>"+many("a", 4<<20)+"</t></si>", "<row>"+many(`<c t="s"><v>0</v></c>`, 100_000)+"</row>")
		}, true, nil},
		"a row of long cells with nothing in them": {"a.xlsx", func() *bytes.Reader {
			return workbook(one, "<si><t>"+many("\n", 4<<20)+"</t></si>", "<row>"+many(`<c t="s"><v>0</v></c>`, 100_000)+"</row>")
		}, false, nil},
		"empty texts": {"a.xlsx", func() *bytes.Reader { return workbook(one, many("<si/>", 30<<20), "") }, true, nil},
		"the same sheet a thousand times": {"a.xlsx", func() *bytes.Reader {
			return workbook(many(one, 1000), "", many("<c/>", 1<<20))
		}, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.make()
			runtime.GC()
			var before runtime.MemStats
			runtime.ReadMemStats(&before)
			most, done, seen := uint64(0), make(chan bool), make(chan bool)
			go func() {
				defer close(seen)
				for {
					var now runtime.MemStats
					runtime.ReadMemStats(&now)
					most = max(most, now.HeapAlloc-min(now.HeapAlloc, before.HeapAlloc))
					select {
					case <-done:
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
			}()
			began := time.Now()
			text, cut, err := Of(c.file, r, r.Size())
			took := time.Since(began)
			close(done)
			<-seen
			t.Logf("%d KB: %v and %d MB for %d bytes", r.Size()>>10, took.Round(time.Millisecond), most>>20, len(text))
			if cut != c.cut || !errors.Is(err, c.err) || len(text) > Most {
				t.Errorf("cut %v, %v", cut, err)
			}
			if most > 500<<20 || took > 40*time.Second {
				t.Errorf("it took %d MB and %v", most>>20, took)
			}
		})
	}
}
