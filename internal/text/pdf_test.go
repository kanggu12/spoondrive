package text

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// document writes a PDF. The first object is the catalog, and an object with two parts has data behind it.
func document(objects ...[]string) *bytes.Reader {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	places := make([]int, len(objects))
	for i, o := range objects {
		places[i] = b.Len()
		if len(o) == 1 {
			fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o[0])
			continue
		}
		fmt.Fprintf(&b, "%d 0 obj\n<<%s /Length %d>>\nstream\n%s\nendstream\nendobj\n", i+1, o[0], len(o[1]), o[1])
	}
	table := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, at := range places {
		fmt.Fprintf(&b, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&b, "trailer\n<</Size %d /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, table)
	return bytes.NewReader(b.Bytes())
}

// page is a document with one page. more are objects from the number 5 on.
func page(content, resources string, more ...[]string) *bytes.Reader {
	return document(append([][]string{
		{"<</Type /Catalog /Pages 2 0 R>>"},
		{"<</Type /Pages /Kids [3 0 R] /Count 1 /Resources <<" + resources + ">>>>"},
		{"<</Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Contents 4 0 R /Annots [<</Subtype /Link /Contents (no)>> <</Subtype /Text /Contents <FEFFD55CAE000020006E006F00740065>>> <</Subtype /Widget /Rect [10 5 90 20] /AP <</N <</On 9 0 R /Off null>>>> /AS /On>>]>>"},
		{"", content}}, more...)...)
}

const plain = "/Font <</F 5 0 R>>"

var helvetica = []string{"<</Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding /FirstChar 32 /Widths [" + strings.Repeat("500 ", 224) + "]>>"}

func TestPDF(t *testing.T) {
	for name, c := range map[string]struct{ content, want string }{
		"lines":                            {"BT /F 10 Tf 50 700 Td (One) Tj 0 -12 Td (Two \\(2\\)) Tj 12 TL T* (Thr\\145e) Tj (Four) ' 1 0 (Five) \" ET", "One\nTwo (2)\nThree\nFour\nFive\n"},
		"room for a space":                 {"BT /F 10 Tf 50 700 Td [(un)20(der)-300(stand)] TJ ET", "under stand\n"},
		"words that are put":               {"BT /F 10 Tf 1 0 0 1 50 700 Tm (left) Tj 1 0 0 1 73 700 Tm (right) Tj 1 0 0 1 300 700 Tm (far) Tj ET", "left right\tfar\n"},
		"letters apart":                    {"BT /F 10 Tf 3 Tc 50 700 Td (THEN) Tj ET BT /F 10 Tf 50 600 Td [(P)-300(L)-300(A)-300(N)-1200(B)-300(I)-300(G)] TJ ET", "THEN\nPLAN BIG\n"},
		"a small letter":                   {"BT /F 10 Tf 50 700 Td (x) Tj /F 6 Tf 0 -2 Td 5 0 Td (max) Tj /F 40 Tf 20 0 Td (04) Tj /F 8 Tf 40 0 Td (CHAPTER) Tj ET", "xmax 04 CHAPTER\n"},
		"drawn twice":                      {"BT /F 10 Tf 50 700 Td (Bold ll) Tj ET BT /F 10 Tf 50.3 700 Td (Bold ll) Tj ET BT /F 10 Tf 50 600 Td (Bold) Tj ET", "Bold ll\nBold\n"},
		"turned":                           {"q 0 1 -1 0 300 100 cm BT /F 10 Tf 10 0 Td (up) Tj 15 0 Td (the side) Tj ET Q BT /F 10 Tf 0 1 -1 0 50 50 Tm (more) Tj ET", "up the side\nmore\n"},
		"said instead":                     {"BT /F 10 Tf 50 700 Td (No ) Tj /Span <</ActualText <FEFFD55CAE00>>> BDC (xy) Tj (z) Tj EMC ( and) Tj /P /M BDC ( so on) Tj EMC ET", "No 한글 and so on\n"},
		"more of it instead":               {"BT /F 10 Tf 50 700 Td /Span <</ActualText (Hello there)>> BDC (xyzxy) Tj (zxyzx) Tj EMC ( and ) Tj /Span <</ActualText (l)>> BDC (abcd) Tj EMC (o) Tj ET", "Hello there and lo\n"},
		"a part":                           {"q 2 0 0 2 0 0 cm /X Do Q /Y Do BT /F 10 Tf 50 100 Td (after) Tj ET", "inside\nafter\n"},
		"a picture between":                {"BT /F 10 Tf 50 700 Td (a) Tj ET BI /W 2 /H 1 ID x)EI(Tj EI BT /F 10 Tf 50 600 Td (b) Tj ET", "a\nb\n"},
		"a picture without room behind it": {"BT /F 10 Tf 50 700 Td (a) Tj ET BI /W 1 /H 1 /BPC 8 /CS /G ID xEI Q BI /W 4 /H 1 /BPC 8 /CS /RGB ID x EI Q (no) EI BI /F /A85 /W 1 /H 1 ID a EI b~> EI BT /F 10 Tf 50 600 Td (b) Tj ET", "a\nb\n"},
		"a size below zero":                {"BT /F -10 Tf -1 0 0 -1 50 700 Tm (Hello world) Tj ET", "Hello world\n"},
		"signs":                            {"BT /F 10 Tf 50 700 Td (\\2235 \\226 caf\\351) Tj ET", "“5 – café\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := page(c.content, plain+" /XObject <</X 6 0 R /Y 7 0 R>>  /Properties <</M <</MCID 1>>>>", helvetica,
				[]string{"/Type /XObject /Subtype /Form /Resources <<" + plain + ">>", "/X Do BT /F 10 Tf 50 200 Td (inside) Tj ET"},
				[]string{"/Type /XObject /Subtype /Image /Width 1 /Height 1", "BT (no) Tj ET"},
				[]string{"null"}, []string{"/Subtype /Form /Resources <<" + plain + ">>", "BT /F 10 Tf 2 4 Td (typed in) Tj ET"})
			same(t, of(t, "a.pdf", r), "--- Page 1 ---\n"+c.want+"한글 note\ntyped in\n")
		})
	}
}

func TestLettersOfPDF(t *testing.T) {
	table := func(s string) []string { return []string{"", "1 begincodespacerange " + s + " endcmap"} }
	for name, c := range map[string]struct {
		content, want string
		fonts         [][]string
	}{
		"thousands of letters": {"<00010002000300050010> Tj", "가나다XY끝", [][]string{
			{"<</Type /Font /Subtype /Type0 /Encoding /Identity-H /DescendantFonts [<</DW 1000 /W [1 [900 900] 3 5 800]>>] /ToUnicode 6 0 R>>"},
			table("<0000> <FFFF> endcodespacerange 1 beginbfrange <0001> <0001> <AC00> endbfrange 2 beginbfrange <0002> <0003> [<B098> <B2E4>] <0005> <0005> <00580059> endbfrange 1 beginbfchar <0010> <B05D> endbfchar")}},
		"old Korean":    {"<B0A1B3AA41> Tj", "가나A", [][]string{{"<</Subtype /Type0 /Encoding /KSCms-UHC-H /DescendantFonts [<</DW 1000>>]>>"}}},
		"Unicode":       {"<AC00D83DDE000041> Tj", "가😀A", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UTF16-H /DescendantFonts [<</DW 1000>>]>>"}}},
		"named letters": {"<0102030405060741> Tj", "fiÄü한•zA", [][]string{{"<</Subtype /Type1 /Encoding <</Differences [1 /fi /Adieresis /udieresis /uniD55C /bullet /g77 /z.alt]>> /FirstChar 1 /Widths [500 500 500 500 500 0 500]>>"}}},
		// "שלום (x) 12.5", with the brackets as they look and as they are meant, and a word in an English line.
		"Hebrew drawn from the left":       {"<00310032002E003500200028007800290020 05DD05D505DC05E9> Tj", "שלום (x) 12.5", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UCS2-H /DescendantFonts [<</DW 1000>>]>>"}}},
		"brackets that say what they mean": {"<00290078002800200 5DD05D505DC05E9> Tj", "שלום (x)", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UCS2-H /DescendantFonts [<</DW 1000>>]>>"}}},
		"Hebrew in English":                {"<0061006200630020 05D005D1002005D205D3 002000640065> Tj", "abc דג בא de", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UCS2-H /DescendantFonts [<</DW 1000>>]>>"}}},
		"Hebrew drawn from the right":      {"1 0 0 1 90 700 Tm <05E9> Tj 1 0 0 1 80 700 Tm <05DC> Tj 1 0 0 1 70 700 Tm <05D5> Tj 1 0 0 1 60 700 Tm <05DD> Tj", "שלום", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UCS2-H /DescendantFonts [<</DW 500>>]>>"}}},
		"a font of TeX": {"<6F0E63652070616765> Tj", "office page", [][]string{{"<</Subtype /Type1 /BaseFont /ABCDEF+CMR10 /FirstChar 14 /Widths [500] /FontDescriptor <</Flags 4 /FontFile 6 0 R /MissingWidth 500>>>>"},
			{"", "%!PS-AdobeFont-1.0: CMR10\n/FontName /CMR10 def\n/Encoding 256 array\n0 1 255 {1 index exch /.notdef put} for\ndup 14 /ffi put\ndup 111 /o put\nreadonly def\ncurrentfile eexec\x00\x01"}}},
		"more names of letters":         {"<0102030405060708> Tj", "ąłőÞffiЖёǽ", [][]string{{"<</Subtype /Type1 /Encoding <</Differences [1 /aogonek /lslash /ohungarumlaut /Thorn /f_f_i /afii10024 /afii10071 /aeacute]>> /FirstChar 1 /Widths [500 500 500 500 500 500 500 500]>>"}}},
		"a font that every program has": {"1 0 0 1 50 700 Tm (little) Tj 1 0 0 1 70.56 700 Tm (tilt) Tj 1 0 0 1 83.34 700 Tm (will) Tj", "little tilt will", [][]string{{"<</Subtype /Type1 /BaseFont /ABCDEF+Helvetica /Encoding /WinAnsiEncoding>>"}}},
		"narrow letters in old Korean": {"1 0 0 1 50 700 Tm (hello) Tj 1 0 0 1 80 700 Tm (world) Tj 1 0 0 1 110 700 Tm <C7D1B1DB> Tj 1 0 0 1 135 700 Tm (end) Tj", "hello world 한글 end",
			[][]string{{"<</Subtype /Type0 /Encoding /KSCms-UHC-H /DescendantFonts [<</DW 1000 /W [1 95 500]>>]>>"}}},
		"a table that is wrong about lengths": {"<004100420043> Tj", "ABC", [][]string{{"<</Subtype /Type0 /Encoding /Identity-H /DescendantFonts [<</DW 500>>] /ToUnicode 6 0 R>>"},
			table("<00> <FF> endcodespacerange 1 beginbfrange <0041> <0061> <0041> endbfrange")}},
		"codes of two lengths": {"<41814142> Tj", "A가B", [][]string{{"<</Subtype /Type0 /Encoding 7 0 R /DescendantFonts [<</DW 1000>>] /ToUnicode 6 0 R>>"},
			table("<00> <80> <8140> <FEFE> endcodespacerange 3 beginbfchar <41> <0041> <42> <0042> <8141> <AC00> endbfchar")}},
		"from the top to the bottom": {"<AC00B098> Tj", "가나", [][]string{{"<</Subtype /Type0 /Encoding /UniKS-UCS2-V /DescendantFonts [<</DW 1000>>]>>"}}},
		"a list in Word":             {"<B7> Tj", "•", [][]string{{"<</Subtype /TrueType /FontDescriptor <</Flags 4>> /ToUnicode 6 0 R>>"}, table("<00> <FF> endcodespacerange 1 beginbfchar <B7> <F0B7> endbfchar")}},
		"a drawn font":               {"<0101> Tj", "xx", [][]string{{"<</Subtype /Type3 /FontMatrix [0.01 0 0 0.01 0 0] /FirstChar 1 /Widths [50] /Encoding <</Differences [1 /x]>>>>"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := of(t, "a.pdf", page("BT /F 10 Tf 50 700 Td "+c.content+" ET", plain, c.fonts...))
			same(t, got, "--- Page 1 ---\n"+c.want+"\n한글 note\n")
		})
	}
}

// TestTablesThatAreWrong reads documents in which something is not where the table says.
func TestTablesThatAreWrong(t *testing.T) {
	const content = "BT /F 10 Tf 50 700 Td (Here it is) Tj ET"
	data, _ := io.ReadAll(page(content, plain, helvetica))
	want := of(t, "a.pdf", bytes.NewReader(data))
	if !strings.Contains(want, "Here it is") {
		t.Fatal(want)
	}
	// The place of the page itself.
	at := bytes.Index(data, []byte("\nxref\n")) + len("\nxref\n0 6\n") + 3*20
	wrong := bytes.Clone(data)
	copy(wrong[at:], "0000000011")
	same(t, of(t, "a.pdf", bytes.NewReader(wrong)), want)
	// No table at all, and two packs with the same page in them. The later one counts.
	pack := func(number, contents int) string {
		in := fmt.Sprintf("3 0 <</Type /Page /Contents %d 0 R /Resources <<%s>>>>", contents, plain)
		return fmt.Sprintf("%d 0 obj\n<</Type /ObjStm /N 1 /First 4 /Length %d>>\nstream\n%s\nendstream\nendobj\n", number, len(in), in)
	}
	draws := func(number int, said string) string {
		return fmt.Sprintf("%d 0 obj\n<<>>\nstream\nBT /F 10 Tf 50 700 Td (%s) Tj ET\nendstream\nendobj\n", number, said)
	}
	packed := "%PDF-1.5\n1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n2 0 obj\n<</Kids [3 0 R]>>\nendobj\n5 0 obj\n" + helvetica[0] + "\nendobj\n" +
		draws(6, "before") + pack(7, 6) + draws(8, "after") + pack(9, 8) + "trailer\n<</Root 1 0 R>>\n"
	same(t, of(t, "a.pdf", strings.NewReader(packed)), "--- Page 1 ---\nafter\n")
	// The length of what draws the page: none, too much and too little.
	for _, length := range []string{"", "/Length 9999999", "/Length 5"} {
		other := bytes.Replace(data, fmt.Appendf(nil, "/Length %d", len(content)), []byte(length), 1)
		same(t, of(t, "a.pdf", bytes.NewReader(other)), want)
	}
}

// TestPackedPDF reads the same page packed in each way that has no picture in it.
func TestPackedPDF(t *testing.T) {
	const content = "BT /F 10 Tf 50 700 Td (Packed, packed and packed) Tj ET"
	var flat, eighty bytes.Buffer
	z := zlib.NewWriter(&flat)
	z.Write([]byte(content))
	z.Close()
	e := ascii85.NewEncoder(&eighty)
	e.Write(flat.Bytes())
	e.Close()
	// Rows of ten, each with another way to say what is different from the ones around it.
	var rows bytes.Buffer
	z = zlib.NewWriter(&rows)
	text := []byte(content + strings.Repeat(" ", 10-len(content)%10))
	for i := 0; i < len(text); i += 10 {
		how := byte(i / 10 % 5)
		row := []byte{how}
		for j := range 10 {
			var left, above, corner byte
			if j > 0 {
				left = text[i+j-1]
			}
			if i > 0 {
				above = text[i+j-10]
			}
			if i > 0 && j > 0 {
				corner = text[i+j-11]
			}
			row = append(row, text[i+j]-[]byte{0, left, above, byte((int(left) + int(above)) / 2), paeth(left, above, corner)}[how])
		}
		z.Write(row)
	}
	z.Close()
	for name, c := range map[string][2]string{
		"flate":       {"/Filter /FlateDecode", flat.String()},
		"two of them": {"/Filter [/ASCII85Decode /FlateDecode] /DecodeParms [null null]", eighty.String() + "~>"},
		"rows":        {"/Filter /FlateDecode /DecodeParms <</Predictor 15 /Columns 10>>", rows.String()},
		"hex":         {"/Filter [/AHx]", fmt.Sprintf("%x>", content)},
		"runs":        {"/Filter /RunLengthDecode", string(rune(len(content)-1)) + content + "\x80"},
		"LZW":         {"/Filter /LZWDecode", string(lzw([]byte(content)))},
		"broken":      {"/Filter /FlateDecode", flat.String()[:flat.Len()-4]},
	} {
		t.Run(name, func(t *testing.T) {
			r := document([]string{"<</Type /Catalog /Pages 2 0 R>>"}, []string{"<</Kids [3 0 R]>>"},
				[]string{"<</Contents [4 0 R] /Resources <<" + plain + ">>>>"}, []string{c[0], c[1]}, helvetica)
			same(t, of(t, "a.pdf", r), "--- Page 1 ---\nPacked, packed and packed\n")
		})
	}
}

// lzw packs with codes of nine bits only, and starts again before they have to grow.
func lzw(data []byte) (out []byte) {
	bits, have := 0, 0
	put := func(code int) {
		bits, have = bits<<9|code, have+9
		for have >= 8 {
			have -= 8
			out = append(out, byte(bits>>have))
			bits &= 1<<have - 1
		}
	}
	table := map[string]int{}
	code := func(s string) int {
		if len(s) == 1 {
			return int(s[0])
		}
		return table[s]
	}
	put(256)
	last := ""
	for _, c := range data {
		if now := last + string([]byte{c}); len(now) == 1 || table[now] != 0 {
			last = now
			continue
		}
		put(code(last))
		table[last+string([]byte{c})] = 258 + len(table)
		last = string([]byte{c})
	}
	put(code(last))
	put(257)
	return append(out, byte(bits<<(8-have)))
}

// TestPDFOfOthers reads files that qpdf made of one page: locked in all ways without a password, with the
// objects packed, and torn.
func TestPDFOfOthers(t *testing.T) {
	const want = "--- Page 1 ---\nThe plan for the summer 여름 계획\nCosts\t12,000\n"
	files, err := filepath.Glob("testdata/*.pdf")
	if err != nil || len(files) < 9 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(f, "password") {
				if s, _, err := Of(f, bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrLocked) {
					t.Errorf("%q %v", s, err)
				}
				return
			}
			same(t, of(t, f, bytes.NewReader(data)), want)
			// Without the table at the end the objects are looked for.
			end := bytes.LastIndex(data, []byte("startxref"))
			same(t, of(t, f, bytes.NewReader(data[:end])), want)
		})
	}
}

// counting says how much of a file was read.
type counting struct {
	io.ReaderAt
	n     int64
	fails bool
}

func (c *counting) ReadAt(b []byte, off int64) (int, error) {
	if c.fails && off > 10_000 {
		return 0, errAway
	}
	c.n += int64(len(b))
	return c.ReaderAt.ReadAt(b, off)
}

func TestScans(t *testing.T) {
	picture := strings.Repeat("\x00picture", 10_000)
	kids := ""
	objects := [][]string{{"<</Type /Catalog /Pages 2 0 R>>"}, {""}}
	for i := range 200 {
		kids += fmt.Sprintf("%d 0 R ", 3+3*i)
		objects = append(objects, []string{fmt.Sprintf("<</Contents %d 0 R /Resources <</XObject <</I %d 0 R>>>>>>", 4+3*i, 5+3*i)},
			[]string{"", "q 600 0 0 800 0 0 cm /I Do Q"}, []string{"/Subtype /Image /Filter /DCTDecode", picture})
	}
	objects[1] = []string{"<</Kids [" + kids + "]>>"}
	r := document(objects...)
	c := &counting{ReaderAt: r}
	if s, _, err := Of("a.pdf", c, r.Size()); !errors.Is(err, ErrPictures) {
		t.Errorf("%q %v", s, err)
	}
	if c.n > r.Size()/5 {
		t.Errorf("%d bytes were read of %d", c.n, r.Size())
	}
	// A line that is gone is no fault of the document.
	c.fails = true
	if s, _, err := Of("a.pdf", c, r.Size()); !errors.Is(err, errAway) {
		t.Errorf("%q %v", s, err)
	}
	for name, data := range map[string]string{"other": "Hello", "empty": "", "only a head": "%PDF-1.4\n"} {
		if s, _, err := Of("a.pdf", strings.NewReader(data), int64(len(data))); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %q %v", name, s, err)
		}
	}
}

// TestPDFWithoutEnd has documents that lead back to themselves, or make much out of little.
func TestPDFWithoutEnd(t *testing.T) {
	again := strings.Repeat("/X Do ", 50)
	var big bytes.Buffer
	z, _ := zlib.NewWriterLevel(&big, 9)
	for range 60 {
		z.Write(bytes.Repeat([]byte("0 "), 1<<19))
	}
	z.Close()
	many := strings.Repeat("3 0 R ", 1000)
	for name, r := range map[string]*bytes.Reader{
		"parts in themselves": page(again, "/XObject <</X 5 0 R>>", []string{"/Subtype /Form", again}),
		"much of little":      page(again, "/XObject <</X 5 0 R>>", []string{"/Subtype /Form /Filter /FlateDecode", big.String()}),
		"pages in themselves": document([]string{"<</Pages 2 0 R>>"}, []string{"<</Kids [2 0 R 3 0 R]>>"}, []string{"<</Kids [2 0 R " + many + "<</Kids [2 0 R]>>]>>"}),
		"references":          document([]string{"<</Pages 2 0 R>>"}, []string{"3 0 R"}, []string{"2 0 R"}),
		"deep":                document([]string{"<</Pages 2 0 R>>"}, []string{strings.Repeat("[<</Kids ", 100_000)}),
		"a length of its own": document([]string{"<</Pages 2 0 R>>"}, []string{"/Kids [2 0 R] /Length 2 0 R", "x"}),
	} {
		began := time.Now()
		if s, _, err := Of("a.pdf", r, r.Size()); err == nil && !strings.Contains(s, "note") {
			t.Errorf("%s: %q", name, s)
		}
		t.Logf("%s: %v", name, time.Since(began).Round(time.Millisecond))
	}
}

func FuzzPDF(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.pdf")
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	data, _ := io.ReadAll(page("BT /F 10 Tf 50 700 Td [(a)-300<62>] TJ ET /X Do", plain, helvetica))
	f.Add(data)
	f.Fuzz(func(t *testing.T, data []byte) {
		Of("a.pdf", bytes.NewReader(data), int64(len(data)))
	})
}
