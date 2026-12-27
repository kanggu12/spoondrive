package text

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/korean"
)

// pack makes a file out of parts: a name and then what is in it.
func pack(t testing.TB, parts ...string) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(parts); i += 2 {
		w, err := z.Create(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, parts[i+1])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b.Bytes())
}

// relations is a part that says what belongs to another one: an id, a kind and a target for each.
func relations(all ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i < len(all); i += 3 {
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`, all[i], all[i+1], all[i+2])
	}
	return b.String() + `</Relationships>`
}

func of(t *testing.T, name string, r interface {
	io.ReaderAt
	Size() int64
}) string {
	t.Helper()
	text, cut, err := Of(name, r, r.Size())
	if err != nil || cut {
		t.Fatalf("%s: cut %v, %v", name, cut, err)
	}
	return text
}

func same(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

func TestWord(t *testing.T) {
	const w = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"`
	p := func(s string) string {
		return `<w:p><w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr><w:r>` + s + `</w:r></w:p>`
	}
	cell := func(s string) string { return `<w:tc><w:tcPr/>` + s + `</w:tc>` }
	file := pack(t,
		"_rels/.rels", relations("rId1", "officeDocument", "word/document.xml"),
		"word/_rels/document.xml.rels", relations("rId5", "footnotes", "footnotes.xml", "rId6", "comments", "/word/comments.xml"),
		"word/document.xml", `<w:document `+w+`><w:body>`+
			p(`<w:t>Quarter </w:t></w:r><w:r><w:t xml:space="preserve">3 &amp; 4</w:t>`)+
			p(``)+
			p(`<w:t>1.</w:t><w:tab/><w:t>계획</w:t><w:br/><w:t>second line</w:t>`)+
			// What was deleted while changes are tracked, and the code of a field.
			p(`<w:delText>old</w:delText><w:instrText>PAGE</w:instrText><w:t>new</w:t>`)+
			`<w:tbl><w:tr>`+cell(p(`<w:t>Name</w:t>`))+cell(p(`<w:t>two</w:t>`)+p(`<w:t>lines</w:t>`))+`</w:tr><w:tr>`+cell(p(``))+cell(p(`<w:t>5</w:t>`))+`</w:tr></w:tbl>`+
			// A text box is there twice: once for Word, and once for programs from before 2010.
			p(`<mc:AlternateContent><mc:Choice Requires="wps"><w:txbxContent>`+p(`<w:t>In a box</w:t>`)+`</w:txbxContent></mc:Choice><mc:Fallback><w:txbxContent>`+p(`<w:t>In a box</w:t>`)+`</w:txbxContent></mc:Fallback></mc:AlternateContent>`)+
			// One in the middle of a sentence has lines of its own.
			p(`<w:t>Before, </w:t><mc:AlternateContent><mc:Choice><w:txbxContent>`+p(`<w:t>beside</w:t>`)+`<w:tbl><w:tr>`+cell(p(`<w:t>x</w:t>`))+cell(p(`<w:t>y</w:t>`))+`</w:tr></w:tbl></w:txbxContent></mc:Choice><mc:Fallback>`+p(`<w:t>beside</w:t>`)+`</mc:Fallback></mc:AlternateContent><w:t>after</w:t>`)+
			// The number of the page stands on the right, and a sentence was moved while changes are tracked.
			p(`<w:t>Left</w:t><w:ptab w:relativeTo="margin" w:alignment="right"/><w:t>Right</w:t>`)+
			`<w:p><w:moveFrom w:id="1"><w:r><w:t>Moved.</w:t></w:r></w:moveFrom></w:p><w:p><w:moveTo w:id="2"><w:r><w:t>Moved.</w:t></w:r></w:moveTo></w:p>`+
			`</w:body></w:document>`,
		"word/footnotes.xml", `<w:footnotes `+w+`>`+p(`<w:t>See page 2.</w:t>`)+`</w:footnotes>`,
		"word/comments.xml", `<w:comments `+w+`>`+p(``)+`</w:comments>`)
	same(t, of(t, "Plan.DOCX", file), "Quarter 3 & 4\n1.\t계획\nsecond line\nnew\nName\ttwo lines\n\t5\nIn a box\nbeside\nx\ty\nBefore, after\nLeft\tRight\nMoved.\n\n--- Footnotes ---\nSee page 2.\n")
}

func TestSlides(t *testing.T) {
	const a = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	slide := func(texts ...string) string {
		s := `<p:sld ` + a + `>`
		for _, one := range texts {
			s += `<a:p><a:r><a:t>` + one + `</a:t></a:r></a:p>`
		}
		return s + `</p:sld>`
	}
	// The second slide was made first: the numbers of the parts are not the order.
	file := pack(t,
		"_rels/.rels", relations("rId1", "officeDocument", "ppt/presentation.xml"),
		"ppt/presentation.xml", `<p:presentation `+a+`><p:sldIdLst><p:sldId id="257" r:id="rId3"/><p:sldId id="256" r:id="rId2"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels", relations("rId2", "slide", "slides/slide1.xml", "rId3", "slide", "slides/slide2.xml"),
		"ppt/slides/slide1.xml", slide("End"),
		"ppt/slides/slide2.xml", slide("Title", "점 하나"),
		"ppt/slides/_rels/slide2.xml.rels", relations("rId1", "notesSlide", "../notesSlides/notesSlide1.xml", "rId4", "diagramData", "../diagrams/data1.xml"),
		"ppt/slides/_rels/slide1.xml.rels", relations("rId1", "notesSlide", "../notesSlides/notesSlide2.xml"),
		"ppt/diagrams/data1.xml", slide("Step 1"),
		"ppt/notesSlides/notesSlide1.xml", strings.Replace(slide("Say hello", "NUMBER"), "<a:r><a:t>NUMBER</a:t></a:r>", `<a:fld id="{1}" type="slidenum"><a:t>1</a:t></a:fld>`, 1),
		"ppt/notesSlides/notesSlide2.xml", slide(""))
	same(t, of(t, "deck.pptx", file), "--- Slide 1 ---\nTitle\n점 하나\nStep 1\nNotes: Say hello\n\n--- Slide 2 ---\nEnd\n")
}

func TestSheets(t *testing.T) {
	const x = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	file := pack(t,
		"_rels/.rels", relations("rId1", "officeDocument", "xl/workbook.xml"),
		"xl/workbook.xml", `<workbook `+x+`><workbookPr/><sheets><sheet name="예산" sheetId="1" r:id="rId1"/><sheet name="Old" sheetId="2" state="hidden" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", relations("rId1", "worksheet", "worksheets/sheet1.xml", "rId2", "worksheet", "worksheets/sheet2.xml", "rId3", "styles", "styles.xml", "rId4", "sharedStrings", "sharedStrings.xml"),
		"xl/sharedStrings.xml", `<sst `+x+`><si><t>Item</t></si><si><r><rPr><b/></rPr><t>rich_x000D_`+"\n"+`</t></r><r><t>text</t></r></si><si><t>東京</t><rPh sb="0" eb="2"><t>トウキョウ</t></rPh></si></sst>`,
		"xl/styles.xml", `<styleSheet `+x+`><numFmts><numFmt numFmtId="164" formatCode="yyyy&quot;년&quot;\ m&quot;월&quot;"/><numFmt numFmtId="165" formatCode="#,##0&quot; days&quot;"/><numFmt numFmtId="166" formatCode="[h]:mm"/><numFmt numFmtId="167" formatCode="_-* #,##0.00\ _D_M_-"/></numFmts>`+
			`<cellStyleXfs><xf numFmtId="14"/></cellStyleXfs><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="22"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="166"/><xf numFmtId="167"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml", `<worksheet `+x+`><sheetData>`+
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>99</v></c></row>`+
			`<row r="2"/>`+
			`<row r="3"><c r="B3" s="1"><v>46379</v></c><c r="C3" s="2"><v>46379.5</v></c><c r="D3" s="3"><v>46379</v></c><c r="E3" s="4"><v>46379</v></c><c r="F3" s="5"><v>1.0625</v></c></row>`+
			`<row r="4"><c r="A4"><f>B4*3</f><v>0.30000000000000004</v></c><c r="C4" t="b"><v>1</v></c><c r="D4" t="e"><v>#DIV/0!</v></c><c r="E4" t="str"><f>"a"</f><v>a</v></c><c r="F4" t="inlineStr"><is><t>two`+"\n"+`lines</t></is></c><c r="G4"><v>1234567890123456</v></c></row>`+
			`<row r="5"><c r="XFD5" s="6"><v>1</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml", `<worksheet `+x+`><sheetData><row><c><v>1</v></c><c><v>2</v></c></row></sheetData></worksheet>`)
	same(t, of(t, "a.xlsx", file), "--- Sheet 예산 ---\nItem\trich text\t東京\n\t2026-12-23\t2026-12-23 12:00\t2026-12-23\t46379\t25:30:00\n0.3\t\tTRUE\t#DIV/0!\ta\ttwo lines\t1234567890123456\n"+
		strings.Repeat("\t", 50)+"1\n\n--- Sheet Old (hidden) ---\n1\t2\n")
	// A Mac counted from another day once.
	if got := asDate("0", 1, true) + " " + asDate("1", 1, false) + " " + asDate("60", 1, false) + " " + asDate("61", 1, false); got != "1904-01-01 1900-01-01 1900-02-28 1900-03-01" {
		t.Error(got)
	}
}

func TestPlain(t *testing.T) {
	const said = "이름: 회의록\r\nsecond, 줄\n"
	old, err := korean.EUCKR.NewEncoder().String(said)
	if err != nil {
		t.Fatal(err)
	}
	wide := []byte{0xff, 0xfe}
	other := []byte{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(said)) {
		wide, other = append(wide, byte(u), byte(u>>8)), append(other, byte(u>>8), byte(u))
	}
	for name, data := range map[string]string{"a.txt": said, "b.csv": "\xef\xbb\xbf" + said, "c.log": old, "d.txt": string(wide), "README": string(other)} {
		if got := of(t, name, bytes.NewReader([]byte(data))); got != said {
			t.Errorf("%s: %q", name, got)
		}
	}
	for data, want := range map[string]string{
		"na\xefve caf\xe9": "naïve café",
		// Signs that Windows has where others have none.
		"\x80 5 \x96 \x93it\x92s\x94": "€ 5 – “it’s”",
		// A degree and a letter are no Korean one.
		"Lab;20 \xb0C\nHall;18 \xb0C": "Lab;20 °C\nHall;18 °C",
		// Old Korean in which half a letter is missing.
		strings.Repeat("\xb0\xa1", 30) + "\xb0\n" + strings.Repeat("\xb0\xa1", 30): strings.Repeat("가", 30) + "\ufffd\n" + strings.Repeat("가", 30),
		// One byte of something else in a log.
		"한글 로그\n\xff\n끝": "한글 로그\n\ufffd\n끝",
	} {
		same(t, of(t, "e.txt", bytes.NewReader([]byte(data))), want)
	}
	same(t, of(t, "empty.txt", bytes.NewReader(nil)), "")
}

func TestNoWords(t *testing.T) {
	broken := func() *bytes.Reader {
		r := pack(t, "word/document.xml", strings.Repeat("<w:t>something</w:t>", 100))
		data, _ := io.ReadAll(r)
		data[60] ^= 0xff
		return bytes.NewReader(data)
	}
	// The list at the end of a packed file says that a part begins before the file.
	misplaced, _ := io.ReadAll(pack(t, "word/document.xml", "<w:p/>"))
	at := bytes.LastIndex(misplaced, []byte("PK\x05\x06"))
	copy(misplaced[at+16:], "\xf0\xff\xff\x00")
	for _, c := range []struct {
		name string
		data *bytes.Reader
		want error
	}{
		{"a.png", bytes.NewReader([]byte("anything")), ErrNone},
		{"unknown.xyz", bytes.NewReader([]byte("\x7fELF\x00\x00")), ErrNone},
		{"a.docx", bytes.NewReader([]byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1 and more")), ErrLocked},
		{"a.docx", bytes.NewReader([]byte("this is not a document at all")), ErrDamaged},
		{"a.docx", bytes.NewReader(nil), ErrDamaged},
		{"a.docx", broken(), ErrDamaged},
		{"a.docx", pack(t, "notes/readme.txt", "another packed file"), ErrDamaged},
		{"a.xlsx", pack(t), ErrDamaged},
		{"a.docx", bytes.NewReader(misplaced), ErrDamaged},
	} {
		if text, _, err := Of(c.name, c.data, c.data.Size()); !errors.Is(err, c.want) {
			t.Errorf("%s: %q %v, not %v", c.name, text, err, c.want)
		}
	}
	// The line went away in the middle of it, and that is no fault of the file.
	r := pack(t, "word/document.xml", "<w:p/>")
	if _, _, err := Of("a.docx", away{r}, r.Size()); !errors.Is(err, errAway) {
		t.Errorf("without a line: %v", err)
	}
	// It can go away at any place, and what came before is never taken for all of it. Go says so with an io.EOF
	// that has something around it.
	for name, r := range map[string]*bytes.Reader{
		"a.txt": bytes.NewReader([]byte(strings.Repeat("a line of text\n", 10_000))), "a.docx": r,
		"a.xlsx": pack(t, "xl/workbook.xml", `<workbook><sheets><sheet name="A" r:id="r1"/></sheets></workbook>`, "xl/_rels/workbook.xml.rels", relations("r1", "worksheet", "worksheets/sheet1.xml"),
			"xl/worksheets/sheet1.xml", "<worksheet><sheetData><row><c><v>1</v></c></row></sheetData></worksheet>"),
		"a.pdf": page("BT /F 10 Tf (one) Tj ET", plain, helvetica),
	} {
		whole := &leaving{ReaderAt: r, after: 1 << 30}
		if _, _, err := Of(name, whole, r.Size()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for after := range whole.reads {
			l := &leaving{ReaderAt: r, after: after}
			if text, _, err := Of(name, l, r.Size()); !errors.Is(err, errCut) || text != "" {
				t.Errorf("%s with %d of %d reads: %q, %v", name, after, whole.reads, text, err)
			} else if l.reads > after+1 {
				t.Errorf("%s asks %d times more", name, l.reads-after-1)
			}
		}
	}
}

// leaving is a file whose line is cut after some reads.
type leaving struct {
	io.ReaderAt
	reads, after int
}

var errCut error = &url.Error{Op: "Get", URL: "https://contoso.sharepoint.com", Err: io.EOF}

func (l *leaving) ReadAt(b []byte, off int64) (int, error) {
	if l.reads++; l.reads > l.after {
		return 0, errCut
	}
	return l.ReaderAt.ReadAt(b, off)
}

var errAway = errors.New("away")

type away struct{ io.ReaderAt }

func (away) ReadAt([]byte, int64) (int, error) { return 0, errAway }

func TestLongOnesAreCut(t *testing.T) {
	line := "한글 a line that is long enough to be one\n"
	long := strings.Repeat(line, Most/len(line)+1000)
	text, cut, err := Of("a.log", strings.NewReader(long), int64(len(long)))
	if err != nil || !cut || len(text) > Most || len(text) < Most-4 || !strings.HasPrefix(long, text) {
		t.Errorf("plain: %d bytes, cut %v, %v", len(text), cut, err)
	}
	for _, begin := range []string{"", "a"} {
		// The end is in the middle of a letter in one of them.
		old := begin + strings.Repeat("\xb0\xa1", Most/2+100)
		text, cut, err = Of("a.log", strings.NewReader(old), int64(len(old)))
		if err != nil || !cut || strings.Trim(strings.TrimPrefix(text, begin), "가") != "" || len(text) < Most-4 {
			t.Errorf("old Korean: %d bytes, cut %v, %v", len(text), cut, err)
		}
	}
	r := pack(t, "word/document.xml", "<w:document>"+strings.Repeat("<w:p><w:r><w:t>"+line+"</w:t></w:r></w:p>", Most/len(line)+1000)+"</w:document>")
	text, cut, err = Of("a.docx", r, r.Size())
	if err != nil || !cut || len(text) > Most+len(line) {
		t.Errorf("Word: %d bytes, cut %v, %v", len(text), cut, err)
	}
}

// FuzzOf gives it damaged files. It has to say so, and not end the drive.
func FuzzOf(f *testing.F) {
	for _, name := range []string{"word/document.xml", "ppt/presentation.xml", "xl/workbook.xml"} {
		r := pack(f, name, `<a><tbl><tc><t>x</t></tc></tbl><sheet name="a" r:id="b"/></a>`, "_rels/.rels", relations("b", "officeDocument", name))
		data, _ := io.ReadAll(r)
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range []string{"a.docx", "a.pptx", "a.xlsx", "a.txt"} {
			Of(name, bytes.NewReader(data), int64(len(data)))
		}
	})
}

// FuzzXML does the same with what is in the parts.
func FuzzXML(f *testing.F) {
	f.Add(`<w:p><w:r><w:t>a</w:t></w:r></w:p></w:tbl></mc:Fallback>`, `<c r="A1" s="-1" t="s"><v>-5</v></c><row></row>`, `<xf numFmtId="14"/><cellXfs><xf numFmtId="x"/><numFmt numFmtId="1" formatCode="[h"/>`)
	f.Fuzz(func(t *testing.T, a, b, c string) {
		for name, parts := range map[string][]string{
			"a.docx": {"word/document.xml", a}, "a.pptx": {"ppt/presentation.xml", `<x r:id="r"/><sldId r:id="r"/>`, "ppt/_rels/presentation.xml.rels", relations("r", "slide", "s.xml"), "ppt/s.xml", a},
			"a.xlsx": {"xl/workbook.xml", `<sheet r:id="r"/>`, "xl/_rels/workbook.xml.rels", relations("r", "worksheet", "s.xml"), "xl/s.xml", b, "xl/styles.xml", c, "xl/sharedStrings.xml", a}} {
			r := pack(t, parts...)
			Of(name, r, r.Size())
		}
	})
}
