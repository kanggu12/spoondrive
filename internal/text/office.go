package text

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// each calls f for every token of a part. A part that is damaged ends there, with what was read until then.
func each(z *archive, name string, f func(xml.Token) error) error {
	r, err := z.open(name)
	if err != nil {
		return err
	}
	defer r.Close()
	d := xml.NewDecoder(r)
	d.Strict = false
	d.CharsetReader = func(name string, r io.Reader) (io.Reader, error) {
		if name = strings.ToLower(name); name == "iso-8859-1" || name == "windows-1252" {
			return charmap.Windows1252.NewDecoder().Reader(r), nil
		}
		// The others that are written here are parts of Unicode, such as us-ascii.
		return r, nil
	}
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		var bad *xml.SyntaxError
		if errors.As(err, &bad) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f(t); err != nil {
			return err
		}
	}
}

// attr returns an attribute by its name without the prefix.
func attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// related returns the targets of a part's relations by their ids, and those of one kind in order.
func related(z *archive, part, kind string) (byID map[string]string, ofKind []string, err error) {
	byID = map[string]string{}
	dir, base := path.Split(part)
	err = each(z, dir+"_rels/"+base+".rels", func(t xml.Token) error {
		if s, is := t.(xml.StartElement); is && s.Name.Local == "Relationship" && attr(s, "TargetMode") != "External" {
			to := attr(s, "Target")
			if !strings.HasPrefix(to, "/") {
				to = path.Join(dir, to)
			}
			byID[attr(s, "Id")] = to
			if strings.HasSuffix(attr(s, "Type"), "/"+kind) {
				ofKind = append(ofKind, to)
			}
		}
		return nil
	})
	return byID, ofKind, err
}

// first returns the part that belongs to another one as its kind, or the usual one when nothing says so.
func first(z *archive, part, kind, usual string) (string, error) {
	_, found, err := related(z, part, kind)
	if err != nil || len(found) == 0 {
		return usual, err
	}
	return found[0], nil
}

// paragraphs writes the text of a part that is made of paragraphs, as Word and PowerPoint write them. The cells
// of a table stand in one line, with a tab between them.
func paragraphs(z *archive, name string, w *writer) error {
	if !z.once(name) {
		return nil
	}
	// around is a paragraph with a text box in it, which has paragraphs of its own.
	type around struct {
		line  *bytes.Buffer
		cells int
	}
	var (
		inText, number bool
		// cells is how many tables are around, and skip how many elements whose text is no part of the document.
		cells, skip int
		line        = &bytes.Buffer{}
		// boxes is how many text boxes are around, and outside what is around the first of them.
		boxes   int
		outside []around
	)
	end := func() error {
		text := strings.TrimRight(line.String(), " \t")
		line.Reset()
		if text == "" {
			return nil
		}
		return w.add(text + "\n")
	}
	err := each(z, name, func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback", "moveFrom":
				// A drawing for old programs, with the same words as the new one before it. And with changes that
				// are tracked, what was moved is there twice.
				skip++
			case "txbxContent":
				if boxes++; len(outside) < 20 {
					outside = append(outside, around{line, cells})
					line, cells = &bytes.Buffer{}, 0
				}
			case "fld":
				// The number of the slide, which stands on each of them and on the notes too.
				if number = attr(t, "type") == "slidenum"; number {
					skip++
				}
			case "t":
				inText = skip == 0
			case "tab", "ptab":
				// One with attributes says where the tabs of the paragraph are.
				if skip == 0 && (len(t.Attr) == 0 || t.Name.Local == "ptab") {
					line.WriteByte('\t')
				}
			case "br", "cr":
				if skip == 0 {
					line.WriteByte(map[bool]byte{true: ' ', false: '\n'}[cells > 0])
				}
			case "noBreakHyphen":
				if skip == 0 {
					line.WriteByte('-')
				}
			case "tbl":
				cells++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "Fallback", "moveFrom":
				skip--
			case "txbxContent":
				if boxes--; boxes >= 0 && boxes < len(outside) {
					err := end()
					line, cells, outside = outside[boxes].line, outside[boxes].cells, outside[:boxes]
					return err
				}
				boxes = max(boxes, 0)
			case "fld":
				if number {
					number = false
					skip--
				}
			case "t":
				inText = false
			case "p":
				if skip > 0 {
					break
				}
				if cells == 0 {
					return end()
				}
				line.WriteByte(' ')
			case "tc":
				line.Truncate(len(bytes.TrimRight(line.Bytes(), " ")))
				line.WriteByte('\t')
			case "tr":
				return end()
			case "tbl":
				cells--
			}
		case xml.CharData:
			if inText {
				line.Write(t)
			}
		}
		if line.Len() > Most {
			return end()
		}
		return nil
	})
	if err != nil {
		return err
	}
	return end()
}

// word reads a document of Word: the text, and then its notes.
func word(z *archive, w *writer) error {
	main, err := first(z, "", "officeDocument", "word/document.xml")
	if err != nil {
		return err
	}
	if !z.has(main) {
		return ErrDamaged
	}
	if err := paragraphs(z, main, w); err != nil {
		return err
	}
	for _, kind := range []string{"footnotes", "endnotes", "comments"} {
		_, found, err := related(z, main, kind)
		if err != nil {
			return err
		}
		for _, part := range found {
			notes := &writer{}
			err := paragraphs(z, part, notes)
			if said := strings.TrimSpace(notes.String()); said != "" {
				err = errors.Join(err, w.title("%s", strings.ToUpper(kind[:1])+kind[1:]), w.add(said+"\n"))
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// slides reads a presentation, in the order in which it is shown, each with what the speaker noted.
func slides(z *archive, w *writer) error {
	main, err := first(z, "", "officeDocument", "ppt/presentation.xml")
	if err != nil {
		return err
	}
	if !z.has(main) {
		return ErrDamaged
	}
	byID, _, err := related(z, main, "")
	if err != nil {
		return err
	}
	var order []string
	err = each(z, main, func(t xml.Token) error {
		if s, is := t.(xml.StartElement); is && s.Name.Local == "sldId" {
			for _, a := range s.Attr {
				// There is an "id" too, and it is another one.
				if a.Name.Space != "" && a.Name.Local == "id" && byID[a.Value] != "" {
					order = append(order, byID[a.Value])
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, slide := range order {
		if err := errors.Join(w.title("Slide %d", i+1), paragraphs(z, slide, w)); err != nil {
			return err
		}
		// A drawing made of boxes and arrows, which Office calls SmartArt, has its words in a part of its own.
		_, drawings, err := related(z, slide, "diagramData")
		if err != nil {
			return err
		}
		for _, d := range drawings {
			if err := paragraphs(z, d, w); err != nil {
				return err
			}
		}
		_, notes, err := related(z, slide, "notesSlide")
		if err != nil {
			return err
		}
		for _, n := range notes {
			said := &writer{}
			err := paragraphs(z, n, said)
			if text := strings.TrimSpace(said.String()); text != "" {
				err = errors.Join(err, w.add("Notes: "+text+"\n"))
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// sheets reads a workbook: every sheet, a line for each row, with a tab between the cells.
func sheets(z *archive, w *writer) error {
	main, err := first(z, "", "officeDocument", "xl/workbook.xml")
	if err != nil {
		return err
	}
	if !z.has(main) {
		return ErrDamaged
	}
	byID, _, err := related(z, main, "")
	if err != nil {
		return err
	}
	type sheet struct {
		name, part string
		hidden     bool
	}
	var all []sheet
	from1904 := false
	err = each(z, main, func(t xml.Token) error {
		s, is := t.(xml.StartElement)
		switch {
		case is && s.Name.Local == "sheet":
			part := ""
			for _, a := range s.Attr {
				if a.Name.Space != "" && a.Name.Local == "id" {
					part = byID[a.Value]
				}
			}
			all = append(all, sheet{attr(s, "name"), part, attr(s, "state") != "" && attr(s, "state") != "visible"})
		case is && s.Name.Local == "workbookPr":
			v := attr(s, "date1904")
			from1904 = v == "1" || v == "true"
		}
		return nil
	})
	if err != nil {
		return err
	}
	texts, err := first(z, main, "sharedStrings", "xl/sharedStrings.xml")
	if err != nil {
		return err
	}
	shared, err := sharedTexts(z, texts)
	// With too many of them the cells at the end have none, and the answer says that something is missing.
	short := errors.Is(err, errFull)
	if err != nil && !short {
		return err
	}
	looks, err := first(z, main, "styles", "xl/styles.xml")
	if err != nil {
		return err
	}
	dates, err := dateStyles(z, looks)
	if err != nil {
		return err
	}
	for _, s := range all {
		name := s.name
		if s.hidden {
			name += " (hidden)"
		}
		if err := errors.Join(w.title("Sheet %s", name), cells(z, s.part, shared, dates, from1904, w)); err != nil {
			return err
		}
	}
	if short {
		return errFull
	}
	return nil
}

// sharedTexts are the texts that cells point to, or as many of them as fit and errFull.
func sharedTexts(z *archive, part string) (all []string, err error) {
	var one strings.Builder
	inText, phonetic, size := false, false, 0
	err = each(z, part, func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = !phonetic
			case "rPh":
				// How a Japanese name is said, which stands above it in small letters.
				phonetic = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "rPh":
				phonetic = false
			case "si":
				all = append(all, inOne(meant(one.String())))
				// An empty one takes memory too.
				size += one.Len() + 32
				one.Reset()
				if size > unpacked/2 {
					return errFull
				}
			}
		case xml.CharData:
			if inText {
				if one.Write(t); one.Len() > Most {
					return errFull
				}
			}
		}
		return nil
	})
	return all, err
}

// dateStyles says for each style of a cell whether it shows a number as a date: 1 for a day, 2 with the time, 3
// for a time alone.
func dateStyles(z *archive, part string) (styles []int, err error) {
	custom := map[string]int{}
	inCells := false
	err = each(z, part, func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				custom[attr(t, "numFmtId")] = dateFormat(attr(t, "formatCode"))
			case "cellXfs":
				inCells = true
			case "xf":
				if !inCells || len(styles) >= 65_536 {
					break
				}
				id := attr(t, "numFmtId")
				kind, own := custom[id]
				if n, _ := strconv.Atoi(id); !own {
					switch {
					case n >= 14 && n <= 17, n >= 27 && n <= 31, n == 36, n >= 50 && n <= 58:
						kind = 1
					case n == 22:
						kind = 2
					case n >= 18 && n <= 21, n >= 32 && n <= 35, n >= 45 && n <= 47:
						kind = 3
					}
				}
				styles = append(styles, kind)
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inCells = false
			}
		}
		return nil
	})
	return styles, err
}

// meant takes back how Excel writes letters that XML cannot have: _x000D_ is the end of a line.
func meant(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if len(s)-i >= 7 && s[i] == '_' && s[i+1] == 'x' && s[i+6] == '_' {
			if n, err := strconv.ParseUint(s[i+2:i+6], 16, 16); err == nil {
				b.WriteRune(rune(n))
				i += 6
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// inOne puts the lines of a cell behind each other. A cell is one place in a line.
func inOne(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == '\t' }), " ")
}

// dateFormat looks into a format such as yyyy-mm-dd hh:mm. What is in quotes, in brackets or after a
// backslash is no part of a date.
func dateFormat(code string) int {
	day, hour := false, false
	quoted, bracket := false, false
	for i := 0; i < len(code); i++ {
		switch c := code[i] | 0x20; {
		case code[i] == '"':
			quoted = !quoted
		case quoted:
		case code[i] == '\\', code[i] == '_', code[i] == '*':
			// The letter behind stands for itself, for room as wide as it is, or for what fills the cell.
			i++
		case code[i] == '[':
			bracket = true
		case code[i] == ']':
			bracket = false
		case bracket:
			// [h]:mm is a length of time, and [Red] a colour.
			hour = hour || c == 'h' && i+1 < len(code) && (code[i+1] == ']' || code[i+1]|0x20 == 'h')
		case code[i] == ';':
			// The first part is for numbers above zero, and that says enough.
			i = len(code)
		case c == 'y' || c == 'd':
			day = true
		case c == 'h' || c == 's':
			hour = true
		}
	}
	switch {
	case day && hour:
		return 2
	case day:
		return 1
	case hour:
		return 3
	}
	return 0
}

// cells reads one sheet.
func cells(z *archive, part string, shared []string, dates []int, from1904 bool, w *writer) error {
	if part == "" || !z.once(part) {
		return nil
	}
	var (
		row          strings.Builder
		value        strings.Builder
		kind, style  string
		column, last int
		reading      bool
	)
	return each(z, part, func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row.Reset()
				last = 0
			case "c":
				kind, style = attr(t, "t"), attr(t, "s")
				column = columnOf(attr(t, "r"))
				if column == 0 {
					column = last + 1
				}
				value.Reset()
			case "v", "t":
				reading = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "t":
				reading = false
			case "c":
				text := value.String()
				switch kind {
				case "s":
					n, err := strconv.Atoi(strings.TrimSpace(text))
					text = ""
					if err == nil && n >= 0 && n < len(shared) {
						text = shared[n]
					}
				case "str", "inlineStr":
					text = inOne(meant(text))
				case "b":
					text = map[bool]string{true: "TRUE", false: "FALSE"}[text == "1"]
				case "", "n":
					if s, err := strconv.Atoi(style); err == nil && s < len(dates) && s >= 0 && dates[s] > 0 {
						text = asDate(text, dates[s], from1904)
					} else {
						text = asNumber(text)
					}
				}
				if text == "" {
					return nil
				}
				// A gap in a row stays one, but a cell far out does not make a line of a thousand tabs.
				row.WriteString(strings.Repeat("\t", max(0, min(column-max(last, 1), 50))))
				row.WriteString(text)
				last = column
				if w.Len()+row.Len() > Most {
					return w.add(row.String())
				}
			case "row":
				if row.Len() > 0 {
					return w.add(row.String() + "\n")
				}
			}
		case xml.CharData:
			if reading {
				if value.Write(t); value.Len() > Most {
					return errFull
				}
			}
		}
		return nil
	})
}

// columnOf is the number of the column in a place such as AB12, or 0.
func columnOf(place string) (n int) {
	for _, r := range place {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A') + 1
	}
	return n
}

// asNumber writes a number without what comes from counting in twos: 0.30000000000000004 is 0.3.
func asNumber(text string) string {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || len(text) < 16 || !strings.Contains(text, ".") {
		return text
	}
	return strconv.FormatFloat(v, 'g', 15, 64)
}

// asDate writes a number of days as a date.
func asDate(text string, kind int, from1904 bool) string {
	days, err := strconv.ParseFloat(text, 64)
	if err != nil || days < 0 || days > 2_958_466 {
		return text
	}
	begin := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if from1904 {
		begin = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if !from1904 && days >= 1 && days < 60 {
		// Excel counts a February 29 in 1900, and there was none.
		begin = begin.AddDate(0, 0, 1)
	}
	seconds := int64(days*86400 + 0.5)
	at := begin.AddDate(0, 0, int(seconds/86400)).Add(time.Duration(seconds%86400) * time.Second)
	switch kind {
	case 1:
		return at.Format("2006-01-02")
	case 2:
		return at.Format("2006-01-02 15:04")
	}
	// A length of time can be longer than a day.
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
