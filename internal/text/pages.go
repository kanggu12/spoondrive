package text

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/unicode/norm"
)

// ErrPictures means that the pages of a document are pictures, as a scanner makes them.
var ErrPictures = errors.New("its pages are pictures without text")

// mostPages ends a document that goes round in circles.
const mostPages = 20_000

// pages writes the words on all pages.
func (d *pdf) pages(w *writer) error {
	n, bare, said := 0, 0, false
	seen := map[ref]bool{}
	var walk func(v any, resources any, deep int) error
	walk = func(v any, resources any, deep int) error {
		if r, is := v.(ref); is {
			if seen[r] {
				return nil
			}
			seen[r] = true
		}
		page := d.dict(v)
		if page == nil || deep > mostNested || n >= mostPages {
			return nil
		}
		if r := page["Resources"]; r != nil {
			resources = r
		}
		if kids, is := d.get(page["Kids"]).([]any); is {
			for _, k := range kids {
				if err := walk(k, resources, deep+1); err != nil {
					return err
				}
			}
			return nil
		}
		n++
		fonts := len(d.dict(d.dict(resources)["Font"])) > 0
		if !fonts && bare >= 20 {
			// The document is a scan. The pages stand far apart in it, with pictures between them.
			return nil
		}
		p := &painter{pdf: d, drawn: map[spot][2]float64{}}
		p.run(d.contents(page["Contents"]), d.dict(resources), identity, 0)
		p.notes(page)
		text := p.text()
		if d.went != nil {
			return d.went
		}
		if text == "" {
			if !fonts {
				bare++
			}
			return nil
		}
		if !fonts {
			// Here the words are in parts of the pages, and those have to be looked into.
			bare = math.MinInt32
		}
		said = true
		return errors.Join(w.title("Page %d", n), w.add(text))
	}
	if err := walk(d.catalog()["Pages"], nil, 0); err != nil {
		return err
	}
	switch {
	case n == 0:
		return ErrDamaged
	case !said:
		return ErrPictures
	}
	return nil
}

// contents returns what draws a page. It can be in several parts, which can break anywhere between two words.
func (d *pdf) contents(v any) []byte {
	switch v := d.get(v).(type) {
	case *streamed:
		return d.data(v)
	case []any:
		var all []byte
		for _, one := range v {
			if s, is := d.get(one).(*streamed); is && len(all) < mostStream {
				all = append(append(all, d.data(s)...), '\n')
			}
		}
		return all
	}
	return nil
}

// matrix is where something is drawn and how large.
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

// times is what comes out when a is done first and then b.
func (a matrix) times(b matrix) matrix {
	return matrix{a[0]*b[0] + a[1]*b[2], a[0]*b[1] + a[1]*b[3], a[2]*b[0] + a[3]*b[2], a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4], a[4]*b[1] + a[5]*b[3] + b[5]}
}

// painter follows what draws a page, and writes down the words in the order in which they are drawn.
type painter struct {
	*pdf
	out strings.Builder
	// line is what was drawn since the last end of a line. The room between its letters says where the words end.
	line []drawn
	// x and y are where the last letter ended, size how large it was, and began whether there was one.
	x, y, size float64
	began      bool
	// drawn are the letters of the page. Some programs draw one twice, for a shadow or to make it bold.
	drawn map[spot][2]float64
	// instead is what a part of the page says, whatever is drawn there.
	instead *string
	marks   []*string
}

// drawn is a letter with the room before it, as a share of its size.
type drawn struct {
	said      string
	gap, size float64
}

// spot is a letter at a place, in steps of a tenth of its size.
type spot struct {
	said string
	x, y int
}

// room is the least between two words.
const room = 0.13

// flush writes the line down.
func (p *painter) flush() {
	for from := 0; from < len(p.line); {
		// Letters of one size that all stand apart are words in a wide setting.
		least, pairs, to := math.Inf(1), 0, from+1
		for ; to < len(p.line) && math.Abs(p.line[to].size-p.line[from].size) < 0.05*p.line[from].size; to++ {
			if p.line[to-1].said != " " && p.line[to].said != " " {
				least, pairs = min(least, p.line[to].gap), pairs+1
			}
		}
		apart := room
		if pairs >= 3 && least > 0 && least < 0.7 {
			apart += least
		}
		for i := from; i < to; i++ {
			d, before := p.line[i], drawn{said: " "}
			if i > 0 {
				before = p.line[i-1]
			}
			switch {
			case i > 0 && d.gap > 2.5+apart:
				p.out.WriteByte('\t')
			case before.said == " " || d.said == " ":
			case d.gap > apart || i == from && min(d.size, before.size) < 0.5*max(d.size, before.size):
				// A small letter behind a large one belongs to it. One that is much smaller is something else.
				p.out.WriteByte(' ')
			}
			p.out.WriteString(d.said)
		}
		from = to
	}
	p.out.WriteByte('\n')
	p.line = p.line[:0]
}

func (p *painter) text() string {
	p.flush()
	var b strings.Builder
	for line := range strings.SplitSeq(p.out.String(), "\n") {
		if line = strings.TrimRight(line, " \t"); strings.TrimSpace(line) != "" {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// notes adds what was written into the fields of a form, and what people wrote on the page.
func (p *painter) notes(page dict) {
	all, _ := p.get(page["Annots"]).([]any)
	for _, a := range all[:min(len(all), 5000)] {
		note := p.dict(a)
		kind, _ := p.get(note["Subtype"]).(name)
		switch kind {
		case "Link", "Popup", "":
		case "Widget":
			look := p.get(p.dict(note["AP"])["N"])
			if some, is := look.(dict); is {
				// One for each state, such as that of a box with a tick.
				state, _ := p.get(note["AS"]).(name)
				look = p.get(some[state])
			}
			if s, is := look.(*streamed); is {
				at := identity
				if r, is := p.get(note["Rect"]).([]any); is && len(r) == 4 {
					at[4], at[5] = min(p.number(r[0], 0), p.number(r[2], 0)), min(p.number(r[1], 0), p.number(r[3], 0))
				}
				p.run(p.data(s), p.dict(s.dict["Resources"]), at, 1)
			}
		default:
			if s, is := p.get(note["Contents"]).(string); is {
				p.flush()
				p.out.WriteString(readable(beside(s)) + "\n")
				p.began = false
			}
		}
	}
}

// state is what q keeps and Q brings back.
type state struct {
	at                                matrix
	font                              *font
	size, spacing, words, scale, lead float64
	rise                              float64
}

func (p *painter) run(data []byte, resources dict, at matrix, deep int) {
	if deep > 8 {
		return
	}
	l := lex(bytes.NewReader(data))
	s := state{at: at, scale: 1}
	var kept []state
	line, now := identity, identity
	var args []any
	number := func(i int) float64 {
		if i < len(args) {
			n, _ := args[i].(float64)
			return n
		}
		return 0
	}
	move := func(x, y float64) {
		line = matrix{1, 0, 0, 1, x, y}.times(line)
		now = line
	}
	show := func(v any) {
		if text, is := v.(string); is && s.font != nil {
			now = p.show(text, &s, now)
		}
	}
	for !l.over && p.out.Len() < Most {
		t := l.object()
		op, is := t.(token)
		if !is {
			if args = append(args, t); len(args) > 1000 {
				args = args[:0]
			}
			continue
		}
		switch op {
		case "q":
			if len(kept) < 1000 {
				kept = append(kept, s)
			}
		case "Q":
			if n := len(kept); n > 0 {
				s, kept = kept[n-1], kept[:n-1]
			}
		case "cm":
			s.at = matrix{number(0), number(1), number(2), number(3), number(4), number(5)}.times(s.at)
		case "BT":
			line, now = identity, identity
		case "Tc":
			s.spacing = number(0)
		case "Tw":
			s.words = number(0)
		case "Tz":
			s.scale = number(0) / 100
		case "TL":
			s.lead = number(0)
		case "Ts":
			s.rise = number(0)
		case "Tf":
			if len(args) > 1 {
				f, _ := args[0].(name)
				s.font, s.size = p.font(p.dict(resources["Font"])[f]), number(1)
			}
		case "Td":
			move(number(0), number(1))
		case "TD":
			s.lead = -number(1)
			move(number(0), number(1))
		case "Tm":
			line = matrix{number(0), number(1), number(2), number(3), number(4), number(5)}
			now = line
		case "T*":
			move(0, -s.lead)
		case "Tj":
			if len(args) > 0 {
				show(args[0])
			}
		case "'":
			move(0, -s.lead)
			if len(args) > 0 {
				show(args[0])
			}
		case "\"":
			s.words, s.spacing = number(0), number(1)
			move(0, -s.lead)
			if len(args) > 2 {
				show(args[2])
			}
		case "TJ":
			if len(args) > 0 {
				all, _ := args[0].([]any)
				for _, v := range all {
					if n, is := v.(float64); is {
						by := -n / 1000 * s.size * s.scale
						if s.font != nil && s.font.down {
							now = matrix{1, 0, 0, 1, 0, -n / 1000 * s.size}.times(now)
						} else {
							now = matrix{1, 0, 0, 1, by, 0}.times(now)
						}
						continue
					}
					show(v)
				}
			}
		case "Do":
			if len(args) > 0 {
				which, _ := args[0].(name)
				from, _ := p.dict(resources["XObject"])[which].(ref)
				if p.silent[from] {
					break
				}
				if x, is := p.get(p.dict(resources["XObject"])[which]).(*streamed); is && p.get(x.dict["Subtype"]) == name("Form") {
					m := identity
					if all, is := p.get(x.dict["Matrix"]).([]any); is && len(all) == 6 {
						for i := range m {
							m[i] = p.number(all[i], 0)
						}
					}
					own := p.dict(x.dict["Resources"])
					if own == nil {
						own = resources
					}
					inside := p.data(x)
					if !bytes.Contains(inside, []byte("BT")) && !bytes.Contains(inside, []byte("Do")) {
						p.silent[from] = from != ref{}
						break
					}
					p.run(inside, own, m.times(s.at), deep+1)
				}
			}
		case "BMC", "BDC":
			var now *string
			if len(args) > 1 {
				about := p.dict(args[1])
				if n, is := args[1].(name); is {
					about = p.dict(p.dict(resources["Properties"])[n])
				}
				if s, is := p.get(about["ActualText"]).(string); is {
					s = readable(beside(s))
					now = &s
				}
			}
			if len(p.marks) < 1000 {
				p.marks = append(p.marks, p.instead)
				if now != nil {
					p.instead = now
				}
			}
		case "EMC":
			if n := len(p.marks); n > 0 {
				p.instead, p.marks = p.marks[n-1], p.marks[:n-1]
			}
		case "BI":
			l.picture()
		}
		args = args[:0]
	}
}

// picture passes over a small picture that stands in the middle of the drawing.
func (l *lexer) picture() {
	for !l.over {
		if l.next() == token("ID") {
			break
		}
	}
	l.kept = nil
	var a, b, c byte = ' ', ' ', ' '
	for {
		d, ok := l.byte()
		if !ok {
			return
		}
		if space(a) && b == 'E' && c == 'I' && space(d) {
			return
		}
		a, b, c = b, c, d
	}
}

// show writes a text, and returns where the next one goes. Many programs draw no spaces but leave room, and no
// ends of lines but go to another place.
func (p *painter) show(text string, s *state, now matrix) matrix {
	s.font.each(text, func(code int, bytes int, said string) {
		if p.instead != nil {
			// The first letter stands for all of them.
			said, *p.instead = *p.instead, ""
		}
		at := now.times(s.at)
		size := s.size * math.Hypot(at[2], at[3])
		if size == 0 {
			size = math.Abs(s.size)
		}
		// Along the line and away from it, however the page is turned.
		length := math.Hypot(at[0], at[1])
		cos, sin := 1.0, 0.0
		if length > 0 {
			cos, sin = at[0]/length, at[1]/length
		}
		x, y := at[4]*cos+at[5]*sin, -at[4]*sin+at[5]*cos
		if s.font.down {
			x, y = -y, x
		}
		if said != "" && strings.TrimSpace(said) == "" {
			said = " "
		}
		if said != "" && said != " " && p.twice(said, x, y, size) {
			said = ""
		}
		if said != "" {
			gap, large := 0.0, max(size, p.size)
			if p.began {
				gap = (x - p.x) / large
				if math.Abs(y-p.y) > 0.6*large || gap < -1.5 {
					p.flush()
				}
			}
			p.line = append(p.line, drawn{said, gap, size})
		}
		wide := s.font.width(code)
		step := (wide*s.size + s.spacing) * s.scale
		if bytes == 1 && code == ' ' {
			step += s.words * s.scale
		}
		if s.font.down {
			step = s.size + s.spacing
			now = matrix{1, 0, 0, 1, 0, -step}.times(now)
		} else {
			now = matrix{1, 0, 0, 1, step, 0}.times(now)
		}
		if said != "" {
			p.began, p.size = true, size
			p.x, p.y = x+wide*s.size*s.scale*length, y
			if s.font.down {
				p.x = x + size
			}
		}
	})
	return now
}

// twice says whether the same letter was drawn at the same place before.
func (p *painter) twice(said string, x, y, size float64) bool {
	if size <= 0 || math.Abs(x) > 1e6*size || math.Abs(y) > 1e6*size {
		return false
	}
	at := spot{said, int(math.Floor(10 * x / size)), int(math.Floor(10 * y / size))}
	for dx := -1; dx <= 1; dx++ {
		for dy := -1; dy <= 1; dy++ {
			if o, there := p.drawn[spot{said, at.x + dx, at.y + dy}]; there && math.Hypot(o[0]-x, o[1]-y) < 0.08*size {
				return true
			}
		}
	}
	p.drawn[at] = [2]float64{x, y}
	return false
}

// font says which letters its codes stand for, and how wide they are.
type font struct {
	// two is one with codes of two bytes, or of one or two in decoder.
	two     bool
	decoder func(string) (rune string, n int)
	// down is one that writes from the top to the bottom.
	down   bool
	said   map[int]string
	ranges []codes
	widths map[int]float64
	usual  float64
}

// codes are the lengths that codes have, by their first bytes.
type codes struct {
	from, to uint32
	n        int
}

func (f *font) width(code int) float64 {
	if w, there := f.widths[code]; there {
		return w
	}
	return f.usual
}

// each takes a text apart into its letters.
func (f *font) each(text string, use func(code, bytes int, said string)) {
	for len(text) > 0 {
		n := 1
		if f.decoder != nil {
			said, n := f.decoder(text)
			code := 0
			for i := range n {
				code = code<<8 | int(text[i])
			}
			if own, there := f.said[code]; there {
				said = own
			}
			use(code, n, said)
			text = text[n:]
			continue
		}
		if f.two {
			n = min(2, len(text))
			for _, r := range f.ranges {
				if len(text) >= r.n {
					var v uint32
					for i := range r.n {
						v = v<<8 | uint32(text[i])
					}
					if v >= r.from && v <= r.to {
						n = r.n
						break
					}
				}
			}
		}
		code := 0
		for i := range n {
			code = code<<8 | int(text[i])
		}
		use(code, n, f.said[code])
		text = text[n:]
	}
}

// font reads a font, once for a document.
func (p *painter) font(v any) *font {
	r, is := v.(ref)
	if is {
		if f, there := p.fonts[r]; there {
			return f
		}
	}
	d := p.dict(v)
	if d == nil {
		return nil
	}
	f := &font{said: map[int]string{}, widths: map[int]float64{}, usual: 0.5}
	if is && len(p.fonts) < 1000 {
		p.fonts[r] = f
	}
	if p.get(d["Subtype"]) == name("Type0") {
		p.composite(f, d)
	} else {
		p.simple(f, d)
	}
	if s, is := p.get(d["ToUnicode"]).(*streamed); is {
		f.unicode(p.data(s))
	}
	return f
}

// simple is a font with at most 256 letters.
func (p *painter) simple(f *font, d dict) {
	base := charmap.Windows1252
	encoding := p.get(d["Encoding"])
	e, _ := encoding.(dict)
	if e != nil {
		encoding = p.get(e["BaseEncoding"])
	}
	if encoding == name("MacRomanEncoding") {
		base = charmap.Macintosh
	}
	// The letters of a font with signs mean what the font says, and only it.
	flags := int(p.number(p.dict(d["FontDescriptor"])["Flags"], 0))
	if signs := flags&4 != 0 && flags&32 == 0; !signs || encoding != nil || e == nil && d["ToUnicode"] == nil {
		for i := 32; i < 256; i++ {
			if r := base.DecodeByte(byte(i)); r != utf8.RuneError && !unicode.IsControl(r) {
				f.said[i] = string(r)
			}
		}
	}
	if e != nil {
		at := 0
		all, _ := p.get(e["Differences"]).([]any)
		for _, v := range all {
			switch v := p.get(v).(type) {
			case float64:
				at = int(v)
			case name:
				if said := letter(string(v)); said != "" {
					f.said[at] = said
				} else {
					delete(f.said, at)
				}
				at++
			}
		}
	}
	scale := 0.001
	if m, is := p.get(d["FontMatrix"]).([]any); is && len(m) == 6 {
		// One that is drawn letter by letter has a scale of its own.
		scale = math.Abs(p.number(m[0], 0.001))
	}
	first := int(p.number(d["FirstChar"], 0))
	widths, _ := p.get(d["Widths"]).([]any)
	for i, w := range widths {
		f.widths[first+i] = p.number(w, 0) * scale
	}
	if len(widths) == 0 {
		f.usual = 0.55
	} else {
		f.usual = p.number(p.dict(d["FontDescriptor"])["MissingWidth"], 0) * scale
	}
}

// composite is a font with thousands of letters.
func (p *painter) composite(f *font, d dict) {
	f.two = true
	f.usual = 1
	encoding, _ := p.get(d["Encoding"]).(name)
	f.down = strings.HasSuffix(string(encoding), "-V")
	switch {
	case strings.HasPrefix(string(encoding), "KSC"):
		f.decoder = func(s string) (string, int) {
			n := 1
			if s[0] >= 0x81 && len(s) > 1 {
				n = 2
			}
			said, err := korean.EUCKR.NewDecoder().String(s[:n])
			if err != nil || strings.ContainsRune(said, utf8.RuneError) {
				said = ""
			}
			return said, n
		}
	case strings.HasPrefix(string(encoding), "Uni") && (strings.Contains(string(encoding), "UCS2") || strings.Contains(string(encoding), "UTF16")):
		f.decoder = func(s string) (string, int) {
			if len(s) < 2 {
				return "", 1
			}
			u, n := []uint16{uint16(s[0])<<8 | uint16(s[1])}, 2
			if utf16.IsSurrogate(rune(u[0])) && len(s) >= 4 {
				u, n = append(u, uint16(s[2])<<8|uint16(s[3])), 4
			}
			return string(utf16.Decode(u)), n
		}
	}
	below, _ := p.get(d["DescendantFonts"]).([]any)
	if len(below) == 0 {
		return
	}
	c := p.dict(below[0])
	f.usual = p.number(c["DW"], 1000) / 1000
	if f.decoder != nil {
		// The widths go by the numbers of the letters, which are others than the codes. Most are as wide as high.
		return
	}
	all, _ := p.get(c["W"]).([]any)
	steps := 0
	for i := 0; i+1 < len(all); {
		first := int(p.number(all[i], 0))
		if some, is := p.get(all[i+1]).([]any); is {
			for j, w := range some {
				f.widths[first+j] = p.number(w, 0) / 1000
			}
			i += 2
			continue
		}
		if i+2 >= len(all) {
			break
		}
		w, last := p.number(all[i+2], 0)/1000, min(int(p.number(all[i+1], 0)), 65535)
		if steps += max(0, last-first); steps > 1<<20 {
			break
		}
		for c := max(first, 0); c <= last; c++ {
			f.widths[c] = w
		}
		i += 3
	}
}

// unicode reads the table that says what the codes of a font mean.
func (f *font) unicode(data []byte) {
	l := lex(bytes.NewReader(data))
	code := func(v any) (int, int, bool) {
		s, is := v.(string)
		n := 0
		for i := range min(len(s), 4) {
			n = n<<8 | int(s[i])
		}
		return n, len(s), is
	}
	wide := func(v any) string {
		s, _ := v.(string)
		if len(s) == 1 {
			return readable(string(rune(s[0])))
		}
		return readable(wide16(s))
	}
	steps := 0
	for !l.over && steps < 1<<20 {
		switch l.next() {
		case token("begincodespacerange"):
			for !l.over {
				from, n, is := code(l.next())
				if !is {
					break
				}
				to, _, _ := code(l.next())
				if n >= 1 && n <= 4 && len(f.ranges) < 100 {
					f.ranges = append(f.ranges, codes{uint32(from), uint32(to), n})
				}
			}
		case token("beginbfchar"):
			for !l.over && steps < 1<<20 {
				c, _, is := code(l.next())
				if !is {
					break
				}
				f.said[c] = wide(l.next())
				steps++
			}
		case token("beginbfrange"):
			for !l.over {
				from, _, is := code(l.next())
				if !is {
					break
				}
				to, _, _ := code(l.next())
				to = min(to, from+65535)
				if steps += max(0, to-from) + 1; steps > 1<<20 {
					return
				}
				switch v := l.object().(type) {
				case []any:
					for i, one := range v {
						if from+i <= to {
							f.said[from+i] = wide(one)
						}
					}
				case string:
					first := []rune(wide(v))
					if len(first) == 0 {
						break
					}
					for c := from; c <= to; c++ {
						f.said[c] = readable(string(first))
						first[len(first)-1]++
					}
				}
			}
		}
	}
}

// wide16 reads UTF-16 with the high byte first.
func wide16(s string) string {
	u := make([]uint16, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
	}
	return string(utf16.Decode(u))
}

// beside reads a text that stands beside the drawing, in one of the three ways in which it can be written.
func beside(s string) string {
	if wide, is := strings.CutPrefix(s, "\xfe\xff"); is {
		return wide16(wide)
	}
	if plain, is := strings.CutPrefix(s, "\xef\xbb\xbf"); is {
		return plain
	}
	plain, _ := charmap.Windows1252.NewDecoder().String(s)
	return plain
}

// readable leaves out what has no meaning as a letter.
func readable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0 || r == utf8.RuneError || unicode.IsControl(r) && r != '\t' && r != '\n' || r == 0xad || r == 0xfeff {
			return -1
		}
		switch {
		case r == 0xa0 || r == '\n':
			return ' '
		case r == 0xf0b7 || r == 0xf0a7:
			// The dots before the points of a list, in a font with signs.
			return '•'
		case r >= 0xe000 && r <= 0xf8ff:
			// Each font has something else there.
			return -1
		}
		return r
	}, s)
}

// letter is what the name of a letter stands for, or "".
func letter(n string) string {
	n, _, _ = strings.Cut(n, ".")
	if s, there := letters[n]; there {
		return s
	}
	if len(n) == 1 {
		return n
	}
	for _, start := range []string{"uni", "u"} {
		if h, is := strings.CutPrefix(n, start); is && len(h) >= 4 {
			if v, err := strconv.ParseUint(h[:min(len(h), 6-2*(len(start)/3))], 16, 32); err == nil {
				return readable(string(rune(v)))
			}
		}
	}
	// "Aacute" is an A with an accent, which stands behind it.
	for i := 1; i <= 2 && i < len(n); i++ {
		if mark := accents[n[i:]]; mark != "" {
			return norm.NFC.String(n[:i] + mark)
		}
	}
	return ""
}

var accents = map[string]string{"grave": "\u0300", "acute": "\u0301", "circumflex": "\u0302", "tilde": "\u0303", "dieresis": "\u0308", "ring": "\u030a", "cedilla": "\u0327", "caron": "\u030c"}

var letters = map[string]string{"space": " ", "nbspace": " ", "exclam": "!", "quotedbl": `"`, "numbersign": "#", "dollar": "$", "percent": "%", "ampersand": "&", "quotesingle": "'",
	"parenleft": "(", "parenright": ")", "asterisk": "*", "plus": "+", "comma": ",", "hyphen": "-", "minus": "-", "sfthyphen": "-", "period": ".", "slash": "/",
	"zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9",
	"colon": ":", "semicolon": ";", "less": "<", "equal": "=", "greater": ">", "question": "?", "at": "@", "bracketleft": "[", "backslash": `\`, "bracketright": "]",
	"asciicircum": "^", "underscore": "_", "grave": "`", "braceleft": "{", "bar": "|", "braceright": "}", "asciitilde": "~", "bullet": "•", "endash": "–", "emdash": "—",
	"quoteleft": "‘", "quoteright": "’", "quotedblleft": "“", "quotedblright": "”", "quotesinglbase": "‚", "quotedblbase": "„", "ellipsis": "…", "dagger": "†", "daggerdbl": "‡",
	"fi": "fi", "fl": "fl", "ff": "ff", "ffi": "ffi", "ffl": "ffl", "Euro": "€", "sterling": "£", "yen": "¥", "cent": "¢", "won": "₩", "section": "§", "paragraph": "¶", "degree": "°",
	"copyright": "©", "registered": "®", "trademark": "™", "plusminus": "±", "multiply": "×", "divide": "÷", "mu": "µ", "germandbls": "ß", "ae": "æ", "AE": "Æ", "oe": "œ", "OE": "Œ",
	"oslash": "ø", "Oslash": "Ø", "dotlessi": "ı", "guillemotleft": "«", "guillemotright": "»", "periodcentered": "·", "onehalf": "½", "onequarter": "¼", "lessequal": "≤", "greaterequal": "≥",
	"notequal": "≠", "infinity": "∞", "arrowright": "→", "arrowleft": "←", "alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "theta": "θ", "lambda": "λ", "pi": "π", "sigma": "σ",
	"tau": "τ", "phi": "φ", "omega": "ω", "Delta": "Δ", "Sigma": "Σ", "Omega": "Ω", "summation": "∑", "radical": "√", "partialdiff": "∂", "approxequal": "≈"}

// lock opens a document that is locked without a password: anybody may read it, and a program only asks not to
// print or to change it.
type lock struct {
	key []byte
	// how is the way in which data and texts are locked: "", "V2", "AESV2" or "AESV3".
	ofData, ofText string
}

var filler = []byte("\x28\xBF\x4E\x5E\x4E\x75\x8A\x41\x64\x00\x4E\x56\xFF\xFA\x01\x08\x2E\x2E\x00\xB6\xD0\x68\x3E\x80\x2F\x0C\xA9\xFE\x64\x53\x69\x7A")

func (d *pdf) unlock() (err error) {
	if d.trailer["Encrypt"] != nil {
		d.lock, err = d.key()
	}
	return err
}

func (d *pdf) key() (*lock, error) {
	e := d.dict(d.trailer["Encrypt"])
	if e == nil || d.get(e["Filter"]) != name("Standard") {
		return nil, ErrLocked
	}
	text := func(k name) []byte { s, _ := d.get(e[k]).(string); return []byte(s) }
	v, r, bits := int(d.number(e["V"], 0)), int(d.number(e["R"], 0)), int(d.number(e["Length"], 40))
	k := &lock{ofData: "V2", ofText: "V2"}
	if v >= 4 {
		how := func(which name) string {
			f, _ := d.get(e[which]).(name)
			m, _ := d.get(d.dict(d.dict(e["CF"])[f])["CFM"]).(name)
			if f == "" || f == "Identity" || m == "None" {
				return ""
			}
			return string(m)
		}
		k.ofData, k.ofText = how("StmF"), how("StrF")
		bits = 128
	}
	if v == 1 {
		bits = 40
	}
	if bits < 40 || bits > 256 || bits%8 != 0 {
		return nil, ErrLocked
	}
	o, u := text("O"), text("U")
	if r >= 5 {
		if len(u) < 48 {
			return nil, ErrLocked
		}
		hash := hash5
		if r >= 6 {
			hash = hash6
		}
		if !bytes.Equal(hash(u[32:40]), u[:32]) {
			return nil, ErrLocked
		}
		block, err := aes.NewCipher(hash(u[40:48]))
		packed := text("UE")
		if err != nil || len(packed) < 32 {
			return nil, ErrLocked
		}
		k.key = make([]byte, 32)
		cipher.NewCBCDecrypter(block, make([]byte, 16)).CryptBlocks(k.key, packed[:32])
		return k, nil
	}
	if len(o) < 32 || len(u) < 32 {
		return nil, ErrLocked
	}
	ids, _ := d.get(d.trailer["ID"]).([]any)
	id := ""
	if len(ids) > 0 {
		id, _ = d.get(ids[0]).(string)
	}
	h := md5.New()
	h.Write(filler)
	h.Write(o[:32])
	_ = binary.Write(h, binary.LittleEndian, uint32(int64(d.number(e["P"], 0))))
	h.Write([]byte(id))
	if plain, is := d.get(e["EncryptMetadata"]).(bool); r >= 4 && is && !plain {
		h.Write([]byte{0xff, 0xff, 0xff, 0xff})
	}
	key := h.Sum(nil)
	n := 5
	if r >= 3 {
		n = min(bits/8, 16)
		for range 50 {
			sum := md5.Sum(key[:n])
			key = sum[:]
		}
	}
	k.key = key[:n]
	// The document says itself whether this is the right one.
	if r == 2 {
		got := make([]byte, 32)
		c, _ := rc4.NewCipher(k.key)
		c.XORKeyStream(got, filler)
		if !bytes.Equal(got, u[:32]) {
			return nil, ErrLocked
		}
		return k, nil
	}
	sum := md5.Sum(append(bytes.Clone(filler), id...))
	got := sum[:]
	for i := range 20 {
		mixed := bytes.Clone(k.key)
		for j := range mixed {
			mixed[j] ^= byte(i)
		}
		c, _ := rc4.NewCipher(mixed)
		c.XORKeyStream(got, got)
	}
	if !bytes.Equal(got, u[:16]) {
		return nil, ErrLocked
	}
	return k, nil
}

func hash5(salt []byte) []byte { sum := sha256.Sum256(salt); return sum[:] }

// hash6 is the one of PDF 2.0, for no password.
func hash6(salt []byte) []byte {
	k := hash5(salt)
	for i := 0; ; i++ {
		data := bytes.Repeat(k, 64)
		block, _ := aes.NewCipher(k[:16])
		cipher.NewCBCEncrypter(block, k[16:32]).CryptBlocks(data, data)
		sum := 0
		for _, c := range data[:16] {
			sum += int(c)
		}
		switch sum % 3 {
		case 0:
			s := sha256.Sum256(data)
			k = s[:]
		case 1:
			s := sha512.Sum384(data)
			k = s[:]
		case 2:
			s := sha512.Sum512(data)
			k = s[:]
		}
		if i >= 63 && int(data[len(data)-1]) <= i-31 {
			return k[:32]
		}
	}
}

func (k *lock) data(raw []byte, of ref, d dict) []byte {
	if d["Type"] == name("Metadata") {
		// It may be open to all, and nobody asks for it here.
		return raw
	}
	return k.with(k.ofData, raw, of)
}

// open unlocks the texts in an object.
func (k *lock) open(v any, of ref) any {
	switch v := v.(type) {
	case string:
		return string(k.with(k.ofText, []byte(v), of))
	case []any:
		for i := range v {
			v[i] = k.open(v[i], of)
		}
	case dict:
		for i := range v {
			v[i] = k.open(v[i], of)
		}
	}
	return v
}

func (k *lock) with(how string, raw []byte, of ref) []byte {
	if how == "" || len(raw) == 0 {
		return raw
	}
	key := k.key
	if how != "AESV3" {
		h := md5.New()
		h.Write(k.key)
		h.Write([]byte{byte(of.number), byte(of.number >> 8), byte(of.number >> 16), byte(of.generation), byte(of.generation >> 8)})
		if how == "AESV2" {
			h.Write([]byte("sAlT"))
		}
		key = h.Sum(nil)[:min(len(k.key)+5, 16)]
	}
	if how == "V2" {
		out := make([]byte, len(raw))
		if c, err := rc4.NewCipher(key); err == nil {
			c.XORKeyStream(out, raw)
		}
		return out
	}
	block, err := aes.NewCipher(key)
	if err != nil || len(raw) < 32 {
		return nil
	}
	start, body := raw[:16], raw[16:len(raw)-len(raw)%16]
	out := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, start).CryptBlocks(out, body)
	if n := int(out[len(out)-1]); n >= 1 && n <= 16 {
		out = out[:len(out)-n]
	}
	return out
}
