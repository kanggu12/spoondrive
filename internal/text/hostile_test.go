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

// TestLongDocumentsAreWhole reads documents that people have, and that ask for as much work as those above.
func TestLongDocumentsAreWhole(t *testing.T) {
	if raced {
		t.Skip("this takes minutes with the race detector")
	}
	const pages = 4000
	// What FPDF writes: one list for all pages, with the picture of each of them.
	shared := func() *bytes.Reader {
		var kids, pictures strings.Builder
		var rest [][]string
		for i := range pages {
			at := 5 + 3*i
			fmt.Fprintf(&kids, "%d 0 R ", at)
			fmt.Fprintf(&pictures, "/I%d %d 0 R\n", i+1, at+2)
			rest = append(rest, []string{fmt.Sprintf("<</Type /Page /Parent 2 0 R /Resources 3 0 R /Contents %d 0 R>>", at+1)},
				flat(fmt.Sprintf("BT /F1 12 Tf 31.19 794.57 Td (Page %d of the report) Tj ET q 100 0 0 100 50 50 cm /I%d Do Q", i+1, i+1)),
				[]string{"/Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceRGB /BitsPerComponent 8", "abc"})
		}
		return document(append([][]string{{"<</Type /Catalog /Pages 2 0 R>>"}, {"<</Type /Pages /Kids [" + kids.String() + "]>>"},
			{"<</Font <</F1 4 0 R>> /XObject <<" + pictures.String() + ">>>>"}, helvetica}, rest...)...)
	}
	// What puts many letters together: each page has fonts of its own.
	merged := func() *bytes.Reader {
		var kids strings.Builder
		all := [][]string{{"<</Type /Catalog /Pages 2 0 R>>"}, {""}}
		for i := range pages {
			fonts, use := "", ""
			for f := range 4 {
				at := len(all) + 1
				fonts += fmt.Sprintf("/F%d %d 0 R ", f, at)
				use += fmt.Sprintf("BT /F%d 10 Tf 50 %d Td (LINE %d OF PAGE %d) Tj ET\n", f, 700-20*f, f, i+1)
				all = append(all, []string{fmt.Sprintf("<</Type /Font /Subtype /TrueType /BaseFont /ABCDEF+Arial /Encoding /WinAnsiEncoding /FirstChar 32 /ToUnicode %d 0 R /Widths [%s]>>", at+1, strings.Repeat("556 ", 60))},
					flat("begincodespacerange <00> <FF> endcodespacerange beginbfrange <20> <5B> <0020> endbfrange"))
			}
			at := len(all) + 1
			fmt.Fprintf(&kids, "%d 0 R ", at)
			all = append(all, []string{fmt.Sprintf("<</Type /Page /Parent 2 0 R /Resources <</Font <<%s>>>> /Contents %d 0 R>>", fonts, at+1)}, flat(use))
		}
		all[1] = []string{"<</Type /Pages /Kids [" + kids.String() + "]>>"}
		return document(all...)
	}
	// One place in the table is wrong, and the file is too long to look for what was there.
	misplaced := func() *bytes.Reader {
		data, _ := io.ReadAll(document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R 6 0 R]>>"}, []string{"<</Contents 4 0 R /Resources <<" + plain + ">>>>"},
			[]string{"", "BT /F 10 Tf (first) Tj ET"}, helvetica, []string{"<</Contents 4 0 R /Resources <<" + plain + ">>>>"}, []string{"/Subtype /Image", strings.Repeat("p", mostRebuilt)}))
		copy(data[bytes.LastIndex(data, []byte("\nxref\n"))+len("\nxref\n0 8\n")+6*20:], "0000000011")
		return bytes.NewReader(data)
	}
	// Word keeps the look of an old drawing in one attribute.
	drawing := func() *bytes.Reader {
		return pack(t, "word/document.xml", `<w:document><w:body><w:p><w:t>before</w:t></w:p><w:p><w:pict><v:shape o:gfxdata="`+strings.Repeat("UEsDBBQABgAIAAAAIQ", 170_000)+`"/></w:pict></w:p><w:p><w:t>after</w:t></w:p></w:body></w:document>`)
	}
	for _, c := range []struct {
		name, file string
		r          *bytes.Reader
		last       string
		cut        bool
	}{
		{"one list for all pages", "a.pdf", shared(), "Page 4000 of the report", false},
		{"fonts for each page", "a.pdf", merged(), "LINE 3 OF PAGE 4000", false},
		{"a drawing", "a.docx", drawing(), "after", false},
		{"a wrong place", "a.pdf", misplaced(), "first", true},
		{"a long word for a letter", "a.pdf", page("/Span <</ActualText ("+strings.Repeat("abcd ", 1000)+")>> BDC BT /F 10 Tf (x) Tj ET EMC", plain, helvetica), "abcd", true},
	} {
		began := time.Now()
		text, cut, err := Of(c.file, c.r, c.r.Size())
		t.Logf("%s: %d KB, %v", c.name, c.r.Size()>>10, time.Since(began).Round(time.Millisecond))
		if err != nil || cut != c.cut || !strings.Contains(text, c.last) {
			t.Errorf("%s: %d bytes, cut %v, %v", c.name, len(text), cut, err)
		}
	}
}
