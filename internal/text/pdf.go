package text

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
)

// This file reads the objects that a PDF is made of, and pages.go the words on its pages. Of a file full of
// pictures only the ends and the pages are read: each object stands by itself, and a table says where.

// What an object can be, beside a float64, a bool, a string of bytes, an []any and nil.
type (
	name  string
	dict  map[name]any
	ref   struct{ number, generation int }
	token string // an operator, or a word such as obj
)

// streamed is an object with data behind it.
type streamed struct {
	dict
	// from is where the data begins in the file, or 0 when it stands in memory.
	from int64
	of   ref
}

// where is the place of an object: in the file, or as a part of another object.
type where struct {
	at    int64
	in    int
	index int
}

type pdf struct {
	r       *watched
	size    int64
	places  map[int]where
	trailer dict
	lock    *lock
	// packs are the objects that have others in them.
	packs map[int]*bundle
	fonts map[ref]*font
	// silent are parts of pages without words, such as a sign that a map has a thousand times.
	silent map[ref]bool
	deep   int
	// kept is how much packs has, codes how many those of all fonts are, and work how much was read. All of them
	// have an end, whatever the document says. short is whether something was left out for that.
	kept, codes, work int
	short             bool
	// wrong is whether an object is not where the table says.
	wrong bool
}

// tired says whether as much was read as is worth it for any document.
func (d *pdf) tired() bool {
	// A long file may have more in it. Those that are small and never end are not worth as much.
	if d.work <= mostWork+int(min(d.size, mostWork)) {
		return false
	}
	d.short = true
	return true
}

type bundle struct {
	data    []byte
	numbers []int
	offsets []int
}

// most sizes: more is a trick or a mistake.
const (
	mostNested  = 60
	mostStream  = 64 << 20
	mostObjects = 1_000_000
	mostRebuilt = 32 << 20
	mostKept    = 128 << 20
	mostWork    = 512 << 20
	// mostMany is how many things may be in one object.
	mostMany = 1 << 19
	// mostObject is how far an object may go in the file, without its data.
	mostObject = 32 << 20
)

func ofPDF(r *watched, size int64) (string, bool, error) {
	fresh := func() *pdf {
		return &pdf{r: r, size: size, places: map[int]where{}, packs: map[int]*bundle{}, fonts: map[ref]*font{}, silent: map[ref]bool{}}
	}
	d, w := fresh(), &writer{}
	err := d.open()
	if err == nil {
		err = d.pages(w)
	}
	if d.wrong && size <= mostRebuilt && r.went == nil {
		// Something is not where the table says, and a page may be missing for that. Whatever has more words is right.
		again, more := fresh(), &writer{}
		found := again.rebuild()
		if found == nil && again.catalog() != nil {
			if found = again.pages(more); (found == nil || errors.Is(found, errFull)) && more.Len() > w.Len() {
				w, err = more, found
			}
		}
	}
	// Nobody reads all of a long file to find what is at a wrong place, and so something may be missing.
	cut := errors.Is(err, errFull) || err == nil && d.wrong && size > mostRebuilt
	if err != nil && !cut {
		return "", false, err
	}
	return w.String(), cut, nil
}

// open finds the table of the objects.
func (d *pdf) open() error {
	head, err := part(d.r, 0, min(d.size, 1024))
	if err != nil {
		return err
	}
	if !bytes.Contains(head, []byte("%PDF-")) {
		return ErrDamaged
	}
	tail, err := part(d.r, max(0, d.size-2048), min(d.size, 2048))
	if err != nil {
		return err
	}
	if at := bytes.LastIndex(tail, []byte("startxref")); at >= 0 {
		l := lex(bytes.NewReader(tail[at+len("startxref"):]))
		if off, is := l.next().(float64); is {
			d.table(int64(off))
		}
	}
	if d.r.went != nil {
		return d.r.went
	}
	if err := d.unlock(); err != nil {
		return err
	}
	if d.catalog() == nil {
		// The table is not there or leads nowhere, and then the whole file has to be gone through.
		if err := d.rebuild(); err != nil {
			return err
		}
	}
	if d.catalog() == nil {
		return ErrDamaged
	}
	return nil
}

func (d *pdf) catalog() dict {
	c, _ := d.get(d.trailer["Root"]).(dict)
	if c == nil || d.get(c["Pages"]) == nil {
		return nil
	}
	return c
}

// table reads the table at a place, and those from before the last changes to the file.
func (d *pdf) table(at int64) {
	seen := map[int64]bool{}
	for at > 0 && at < d.size && !seen[at] && len(seen) < 1000 {
		seen[at] = true
		l := d.at(at)
		var t dict
		if first := l.next(); first == token("xref") {
			t = d.plainTable(l)
			if also, is := t["XRefStm"].(float64); is {
				if s := d.object(int64(also), 0); s != nil {
					d.packedTable(s)
				}
			}
		} else if s := d.object(at, 0); s != nil {
			t = d.packedTable(s)
		}
		if t == nil {
			return
		}
		if d.trailer == nil {
			d.trailer = t
		}
		before, _ := t["Prev"].(float64)
		at = int64(before)
	}
}

// add notes the place of an object. A newer one was there before.
func (d *pdf) add(number int, p where) {
	if _, there := d.places[number]; !there && len(d.places) < mostObjects {
		d.places[number] = p
	}
}

func (d *pdf) plainTable(l *lexer) dict {
	for {
		first := l.next()
		if first == token("trailer") {
			t, _ := l.object().(dict)
			return t
		}
		from, is := first.(float64)
		n, also := l.next().(float64)
		if !is || !also {
			return nil
		}
		for i := range int(n) {
			off, is := l.next().(float64)
			_, also := l.next().(float64)
			if !is || !also {
				return nil
			}
			if l.next() == token("n") && off > 0 {
				d.add(int(from)+i, where{at: int64(off)})
			}
		}
	}
}

func (d *pdf) packedTable(s *streamed) dict {
	if s.dict["Type"] != name("XRef") {
		return nil
	}
	data := d.data(s)
	widths, _ := s.dict["W"].([]any)
	if len(widths) < 3 {
		return nil
	}
	var w [3]int
	for i := range w {
		n, _ := widths[i].(float64)
		if n < 0 || n > 8 {
			return nil
		}
		w[i] = int(n)
	}
	index, _ := s.dict["Index"].([]any)
	if index == nil {
		index = []any{0.0, s.dict["Size"]}
	}
	row := w[0] + w[1] + w[2]
	for i := 0; i+1 < len(index) && row > 0; i += 2 {
		from, _ := index[i].(float64)
		n, _ := index[i+1].(float64)
		for j := 0; j < int(n) && len(data) >= row; j++ {
			var v [3]int64
			v[0] = 1
			at := 0
			for k := range w {
				if w[k] > 0 {
					v[k] = 0
				}
				for range w[k] {
					v[k] = v[k]<<8 | int64(data[at])
					at++
				}
			}
			data = data[row:]
			switch v[0] {
			case 1:
				d.add(int(from)+j, where{at: v[1]})
			case 2:
				if v[1] > 0 && v[2] >= 0 {
					d.add(int(from)+j, where{in: int(v[1]), index: int(v[2])})
				}
			}
		}
	}
	return s.dict
}

// rebuild looks for the objects themselves. The last one with a number counts.
func (d *pdf) rebuild() error {
	if d.size > mostRebuilt {
		return ErrDamaged
	}
	clear(d.places)
	clear(d.packs)
	d.trailer, d.lock = dict{}, nil
	data, err := part(d.r, 0, d.size)
	if err != nil {
		return err
	}
	var packs, tables []int
	for at := 0; ; {
		i := bytes.Index(data[at:], []byte(" obj"))
		if i < 0 {
			break
		}
		i += at
		at = i + 4
		// Before it stand two numbers.
		j := i
		for j > 0 && data[j-1] >= '0' && data[j-1] <= '9' {
			j--
		}
		k := j
		for k > 0 && (data[k-1] == ' ' || data[k-1] == '\n' || data[k-1] == '\r') {
			k--
		}
		end := k
		for k > 0 && data[k-1] >= '0' && data[k-1] <= '9' {
			k--
		}
		n, err := strconv.Atoi(string(data[k:end]))
		if j == i || err != nil || len(d.places) >= mostObjects {
			continue
		}
		d.places[n] = where{at: int64(k)}
		if s := data[at:min(at+300, len(data))]; bytes.Contains(s, []byte("/ObjStm")) {
			packs = append(packs, n)
		} else if bytes.Contains(s, []byte("/XRef")) {
			tables = append(tables, n)
		}
	}
	// The last changes are at the end.
	var ends []int
	for to := len(data); len(ends) < 100; {
		if to = bytes.LastIndex(data[:to], []byte("trailer")); to < 0 {
			break
		}
		ends = append(ends, to+len("trailer"))
	}
	for _, at := range slices.Backward(ends) {
		if t, is := lex(bytes.NewReader(data[at:min(at+64<<10, len(data))])).object().(dict); is {
			for k, v := range t {
				d.trailer[k] = v
			}
		}
	}
	for _, n := range tables {
		// The dictionary of a packed table is that of the document.
		if s := d.object(d.places[n].at, n); s != nil {
			for _, k := range []name{"Root", "Encrypt", "ID"} {
				if s.dict[k] != nil {
					d.trailer[k] = s.dict[k]
				}
			}
		}
	}
	if err := d.unlock(); err != nil {
		return err
	}
	for _, n := range slices.Backward(packs) {
		if p := d.pack(n); p != nil {
			for i, number := range p.numbers {
				// What stands later in the file is newer.
				if old, there := d.places[number]; !there || old.in == 0 && old.at < d.places[n].at {
					d.places[number] = where{in: n, index: i}
				}
			}
		}
	}
	if d.trailer["Root"] == nil {
		for _, n := range slices.Backward(slices.Sorted(maps.Keys(d.places))) {
			if c, is := d.get(ref{n, 0}).(dict); is && c["Type"] == name("Catalog") {
				d.trailer["Root"] = ref{n, 0}
				break
			}
		}
	}
	return nil
}

func (d *pdf) at(off int64) *lexer {
	return lex(bufio.NewReader(io.NewSectionReader(d.r, off, min(d.size-off, mostObject))))
}

// object reads the object at a place in the file. number is the one that it has to have, or 0.
func (d *pdf) object(off int64, number int) *streamed {
	if off < 0 || off >= d.size || d.tired() {
		return nil
	}
	l := d.at(off)
	// Something is counted for the smallest too.
	// To take it apart is more work than to unpack as much.
	defer func() { d.work += 4*int(l.read) + 1000 }()
	n, is := l.next().(float64)
	g, also := l.next().(float64)
	if !is || !also || l.next() != token("obj") || number != 0 && int(n) != number {
		return nil
	}
	of := ref{int(n), int(g)}
	v := l.object()
	s := &streamed{of: of}
	s.dict, is = v.(dict)
	if !is {
		// Something without data is handed on in the same way.
		s.dict = dict{"": v}
		return s
	}
	if l.next() == token("stream") {
		l.afterStream()
		s.from = off + l.read
	}
	return s
}

// get follows references until there is something.
func (d *pdf) get(v any) any {
	for range 20 {
		r, is := v.(ref)
		if !is {
			return v
		}
		p, there := d.places[r.number]
		if !there {
			return nil
		}
		if p.in != 0 {
			pack := d.pack(p.in)
			if pack == nil {
				return nil
			}
			at := p.index
			if at >= len(pack.numbers) || pack.numbers[at] != r.number {
				d.work += len(pack.numbers)
				if at = slices.Index(pack.numbers, r.number); at < 0 {
					d.wrong = true
					return nil
				}
			}
			if d.tired() {
				return nil
			}
			l := lex(bytes.NewReader(pack.data[pack.offsets[at]:]))
			v = l.object()
			d.work += int(l.read) + 100
			continue
		}
		s := d.object(p.at, r.number)
		switch {
		case s == nil:
			d.wrong = d.wrong || !d.tired()
			return nil
		case s.from != 0:
			return s
		}
		if plain, is := s.dict[""]; is && len(s.dict) == 1 {
			v = plain
		} else {
			v = s.dict
		}
		if d.lock != nil {
			v = d.lock.open(v, s.of)
		}
	}
	return nil
}

func (d *pdf) dict(v any) dict {
	switch v := d.get(v).(type) {
	case dict:
		return v
	case *streamed:
		return v.dict
	}
	return nil
}

func (d *pdf) number(v any, otherwise float64) float64 {
	if n, is := d.get(v).(float64); is {
		return n
	}
	return otherwise
}

// pack returns an object that has others in it.
func (d *pdf) pack(n int) *bundle {
	if p, there := d.packs[n]; there {
		return p
	}
	d.packs[n] = nil
	place, there := d.places[n]
	if !there || place.in != 0 {
		return nil
	}
	s := d.object(place.at, n)
	if s == nil || s.from == 0 || d.get(s.dict["Type"]) != name("ObjStm") {
		return nil
	}
	p := &bundle{data: d.data(s)}
	if d.kept += len(p.data); d.kept > mostKept {
		d.short = true
		return nil
	}
	first, count := int(d.number(s.dict["First"], 0)), int(d.number(s.dict["N"], 0))
	l := lex(bytes.NewReader(p.data))
	for range min(count, len(p.data), mostObjects) {
		number, is := l.next().(float64)
		off, also := l.next().(float64)
		if at := first + int(off); is && also && at >= 0 && at <= len(p.data) {
			p.numbers, p.offsets = append(p.numbers, int(number)), append(p.offsets, at)
		} else {
			break
		}
	}
	if d.kept += 16 * len(p.numbers); d.kept > mostKept {
		d.short = true
		return nil
	}
	d.packs[n] = p
	return p
}

// data returns what a stream has in it, unpacked. What is damaged ends early.
func (d *pdf) data(s *streamed) (out []byte) {
	if d.deep > 10 || d.tired() {
		return nil
	}
	d.deep++
	defer func() {
		d.deep--
		// Something is counted for the smallest too.
		d.work += len(out) + 5000
	}()
	var raw []byte
	length := int64(d.number(s.dict["Length"], -1))
	switch {
	case length < 0 || length > d.size-s.from || !d.ends(s.from+length):
		raw = d.until(s.from)
	case length > mostStream:
		d.short = true
		return nil
	default:
		raw, _ = part(d.r, s.from, length)
	}
	d.work += len(raw)
	if d.lock != nil && s.dict["Type"] != name("XRef") {
		raw = d.lock.data(raw, s.of, s.dict)
	}
	filters, all := []any{}, d.get(s.dict["Filter"])
	if many, is := all.([]any); is {
		filters = many
	} else if all != nil {
		filters = []any{all}
	}
	params := d.get(s.dict["DecodeParms"])
	for i, f := range filters {
		if i > 0 {
			// What comes out at the end is counted there, and may be nothing.
			d.work += len(raw)
		}
		if i >= 8 || d.tired() {
			return nil
		}
		p := params
		if many, is := params.([]any); is {
			p = nil
			if i < len(many) {
				p = many[i]
			}
		}
		kind, _ := d.get(f).(name)
		switch kind {
		case "FlateDecode", "Fl":
			raw = d.predicted(inflate(raw), d.dict(p))
		case "ASCIIHexDecode", "AHx":
			raw = unhex(raw)
		case "ASCII85Decode", "A85":
			raw = un85(raw)
		case "LZWDecode", "LZW":
			raw = d.predicted(unlzw(raw, d.number(d.dict(p)["EarlyChange"], 1) != 0), d.dict(p))
		case "RunLengthDecode", "RL":
			raw = unrun(raw)
		case "Crypt":
		default:
			// The rest are pictures.
			return nil
		}
	}
	return raw
}

// until reads the data of a stream whose length is wrong or not there. The word behind it says where it ends.
func (d *pdf) until(from int64) []byte {
	for n := int64(64 << 10); ; n *= 4 {
		raw, _ := part(d.r, from, min(n, d.size-from))
		d.work += len(raw)
		if i := bytes.Index(raw, []byte("endstream")); i >= 0 {
			return raw[:i]
		}
		if int64(len(raw)) < n || n >= mostStream {
			return raw
		}
	}
}

// ends says whether the data of a stream ends at a place.
func (d *pdf) ends(at int64) bool {
	near, _ := part(d.r, at, min(20, d.size-at))
	return bytes.HasPrefix(bytes.TrimLeft(near, "\r\n \t"), []byte("endstream"))
}

func inflate(raw []byte) []byte {
	r, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var b bytes.Buffer
	_, _ = io.Copy(&b, io.LimitReader(r, mostStream))
	return b.Bytes()
}

func unhex(raw []byte) []byte {
	out := make([]byte, 0, len(raw)/2)
	for _, c := range raw {
		if c == '>' {
			break
		}
		if !space(c) {
			out = append(out, c)
		}
	}
	if len(out)%2 == 1 {
		out = append(out, '0')
	}
	n, _ := hex.Decode(out, out)
	return out[:n]
}

func un85(raw []byte) []byte {
	raw = bytes.TrimPrefix(bytes.TrimSpace(raw), []byte("<~"))
	if i := bytes.Index(raw, []byte("~")); i >= 0 {
		raw = raw[:i]
	}
	// A z alone is four bytes. Decode ends when there is no more room.
	out := make([]byte, min(mostStream, 4*(bytes.Count(raw, []byte("z"))+len(raw)/5+2)))
	n, _, _ := ascii85.Decode(out, raw, true)
	return out[:n]
}

func unrun(raw []byte) (out []byte) {
	for i := 0; i < len(raw) && raw[i] != 128 && len(out) < mostStream; {
		n := int(raw[i])
		if i++; n < 128 {
			end := min(i+n+1, len(raw))
			out = append(out, raw[i:end]...)
			i = end
		} else if i < len(raw) {
			out = append(out, bytes.Repeat(raw[i:i+1], 257-n)...)
			i++
		}
	}
	return out
}

// unlzw unpacks what old programs packed. The library of Go has another kind of it: here the codes grow one
// earlier.
func unlzw(raw []byte, early bool) (out []byte) {
	const clear, end = 256, 257
	table := make([][]byte, 258, 4096)
	for i := range 256 {
		table[i] = []byte{byte(i)}
	}
	width, bits, have := 9, 0, 0
	var last []byte
	for _, c := range raw {
		bits, have = bits<<8|int(c), have+8
		if have < width {
			continue
		}
		have -= width
		code := bits >> have & (1<<width - 1)
		bits &= 1<<have - 1
		var now []byte
		switch {
		case code == clear:
			table, width, last = table[:258], 9, nil
			continue
		case code == end:
			return out
		case code < len(table):
			now = table[code]
		case code == len(table) && last != nil:
			now = append(last[:len(last):len(last)], last[0])
		default:
			return out
		}
		if out = append(out, now...); len(out) > mostStream {
			return out
		}
		if last != nil && len(table) < 4096 {
			table = append(table, append(last[:len(last):len(last)], now[0]))
		}
		last = now
		grown := len(table)
		if early {
			grown++
		}
		for width < 12 && grown >= 1<<width {
			width++
		}
	}
	return out
}

// predicted takes back what was done to rows of data so that they pack better.
func (d *pdf) predicted(data []byte, p dict) []byte {
	kind := int(d.number(p["Predictor"], 1))
	if kind < 10 {
		// 2 is for pictures only, and 1 is nothing.
		return data
	}
	row := (int(d.number(p["Columns"], 1))*int(d.number(p["Colors"], 1))*int(d.number(p["BitsPerComponent"], 8)) + 7) / 8
	step := max(1, int(d.number(p["Colors"], 1))*int(d.number(p["BitsPerComponent"], 8))/8)
	if row <= 0 || row > 1<<20 || step > row {
		return nil
	}
	out := make([]byte, 0, len(data)+row)
	above := make([]byte, row)
	for len(data) > 1 {
		how := data[0]
		now := out[len(out) : len(out)+row]
		clear(now)
		n := copy(now, data[1:])
		data = data[1+n:]
		for i := range now {
			var left, corner byte
			if i >= step {
				left, corner = now[i-step], above[i-step]
			}
			switch how {
			case 1:
				now[i] += left
			case 2:
				now[i] += above[i]
			case 3:
				now[i] += byte((int(left) + int(above[i])) / 2)
			case 4:
				now[i] += paeth(left, above[i], corner)
			}
		}
		out, above = out[:len(out)+row], now
	}
	return out
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	da, db, dc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case da <= db && da <= dc:
		return a
	case db <= dc:
		return b
	}
	return c
}

func abs(n int) int { return max(n, -n) }

// lexer takes a PDF apart into objects.
type lexer struct {
	r io.ByteScanner
	// read is how many bytes were taken.
	read int64
	// kept are tokens that were looked at and not used.
	kept []any
	deep int
	over bool
	// many is how many things were in arrays and dictionaries since whoever reads began to count.
	many int
}

func lex(r io.ByteScanner) *lexer { return &lexer{r: r} }

func (l *lexer) byte() (byte, bool) {
	c, err := l.r.ReadByte()
	if err != nil {
		l.over = true
		return 0, false
	}
	l.read++
	return c, true
}

func (l *lexer) back() {
	if l.r.UnreadByte() == nil {
		l.read--
	}
}

func space(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func delimiter(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' || c == '{' || c == '}' || c == '/' || c == '%'
}

// afterStream passes over the end of the line behind the word stream.
func (l *lexer) afterStream() {
	if c, ok := l.byte(); ok && c == '\r' {
		if c, ok := l.byte(); ok && c != '\n' {
			l.back()
		}
	} else if ok && c != '\n' {
		l.back()
	}
}

// next returns the next token: a number, a string, a name or a word. At the end it is the word "".
func (l *lexer) next() any {
	if n := len(l.kept); n > 0 {
		t := l.kept[n-1]
		l.kept = l.kept[:n-1]
		return t
	}
	c, ok := l.byte()
	for ok && (space(c) || c == '%') {
		if c == '%' {
			for ok && c != '\n' && c != '\r' {
				c, ok = l.byte()
			}
			continue
		}
		c, ok = l.byte()
	}
	if !ok {
		return token("")
	}
	switch c {
	case '/':
		return l.name()
	case '(':
		return l.text()
	case '<':
		if c, ok := l.byte(); ok && c == '<' {
			return token("<<")
		} else if ok {
			l.back()
		}
		var raw []byte
		for {
			c, ok := l.byte()
			if !ok || c == '>' {
				return string(unhex(raw))
			}
			raw = append(raw, c)
		}
	case '>':
		if c, ok := l.byte(); ok && c != '>' {
			l.back()
		}
		return token(">>")
	case '[', ']', '{', '}', ')':
		return token([]byte{c})
	}
	var b [64]byte
	some := append(b[:0], c)
	for {
		c, ok := l.byte()
		if !ok {
			break
		}
		if space(c) || delimiter(c) {
			l.back()
			break
		}
		if some = append(some, c); len(some) > 1000 {
			break
		}
	}
	if first := some[0]; first >= '0' && first <= '9' || first == '-' || first == '+' || first == '.' {
		if n, ok := asFloat(some); ok {
			return n
		}
	}
	return token(some)
}

// asFloat reads a number, and also those that some programs write, such as --5 and 1.2.3.
func asFloat(s []byte) (float64, bool) {
	sign, whole, part, digits := 1.0, 0.0, 0.0, 0
	for len(s) > 0 && (s[0] == '-' || s[0] == '+') {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	for i, c := range s {
		switch {
		case c >= '0' && c <= '9' && part == 0:
			whole = whole*10 + float64(c-'0')
			digits++
		case c >= '0' && c <= '9':
			whole += float64(c-'0') * part
			part /= 10
			digits++
		case c == '.' && part == 0:
			part = 0.1
		case digits > 0 && i > 0 && (c == '.' || c == '-'):
			return sign * whole, true
		default:
			return 0, false
		}
	}
	return sign * whole, digits > 0
}

func (l *lexer) name() name {
	var some []byte
	for {
		c, ok := l.byte()
		if !ok {
			break
		}
		if space(c) || delimiter(c) {
			l.back()
			break
		}
		if c == '#' {
			a, _ := l.byte()
			b, _ := l.byte()
			if n, err := strconv.ParseUint(string([]byte{a, b}), 16, 8); err == nil {
				c = byte(n)
			}
		}
		if some = append(some, c); len(some) > 1000 {
			break
		}
	}
	return name(some)
}

// text reads a string in round brackets.
func (l *lexer) text() string {
	var some []byte
	for deep := 1; len(some) < mostStream; {
		c, ok := l.byte()
		if !ok {
			break
		}
		switch c {
		case '(':
			deep++
		case ')':
			if deep--; deep == 0 {
				return string(some)
			}
		case '\r':
			if c, ok := l.byte(); ok && c != '\n' {
				l.back()
			}
			c = '\n'
		case '\\':
			if c, ok = l.byte(); !ok {
				return string(some)
			}
			switch c {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r':
				if c, ok := l.byte(); ok && c != '\n' {
					l.back()
				}
				continue
			case '\n':
				continue
			case '0', '1', '2', '3', '4', '5', '6', '7':
				n := int(c - '0')
				for range 2 {
					c, ok := l.byte()
					if !ok {
						break
					}
					if c < '0' || c > '7' {
						l.back()
						break
					}
					n = n*8 + int(c-'0')
				}
				c = byte(n)
			}
		}
		some = append(some, c)
	}
	return string(some)
}

// object reads an object with all that is in it. Three tokens such as 12 0 R are one.
func (l *lexer) object() any {
	t := l.next()
	n, is := t.(float64)
	if !is || n < 0 || n != float64(int(n)) {
		return l.rest(t)
	}
	second := l.next()
	g, is := second.(float64)
	if !is || g < 0 || g != float64(int(g)) {
		l.kept = append(l.kept, second)
		return n
	}
	third := l.next()
	if third == token("R") {
		return ref{int(n), int(g)}
	}
	l.kept = append(l.kept, third, second)
	return n
}

// rest reads the rest of an object that begins with a token.
func (l *lexer) rest(t any) any {
	if l.deep > mostNested {
		return nil
	}
	l.deep++
	defer func() { l.deep-- }()
	switch t {
	case token("<<"):
		d := dict{}
		for !l.over && l.many < mostMany {
			l.many++
			k := l.next()
			if k == token(">>") {
				break
			}
			key, is := k.(name)
			if !is {
				// Something is wrong here. It goes on at the next name.
				if k == token("endobj") || k == token("stream") {
					l.kept = append(l.kept, k)
					break
				}
				continue
			}
			v := l.object()
			if v == token(">>") {
				break
			}
			d[key] = v
		}
		return d
	case token("["):
		all := []any{}
		for !l.over && l.many < mostMany {
			l.many++
			v := l.object()
			if v == token("]") {
				break
			}
			if v == token("endobj") || v == token(">>") {
				l.kept = append(l.kept, v)
				break
			}
			all = append(all, v)
		}
		return all
	case token("true"):
		return true
	case token("false"):
		return false
	case token("null"):
		return nil
	}
	return t
}

func (r ref) String() string { return fmt.Sprintf("%d %d R", r.number, r.generation) }
