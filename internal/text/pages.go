package text

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode"
)

// ErrPictures means that the pages of a document are pictures, as a scanner makes them.
var ErrPictures = errors.New("its pages are pictures without text")

const (
	// mostPages ends a document that goes round in circles.
	mostPages = 20_000
	// mostLetters is how many letters of a line, and of a page, are kept in memory at a time.
	mostLetters, mostDrawn = 10_000, 1 << 18
)

// pages writes the words on all pages.
func (d *pdf) pages(w *writer) error {
	n, bare, said := 0, 0, false
	seen := map[ref]bool{}
	// Many programs have one list for all pages, with what each of them needs in it. It is read once.
	var last ref
	var same dict
	var walk func(v any, resources any, deep int) error
	walk = func(v any, resources any, deep int) error {
		if r, is := v.(ref); is {
			if seen[r] {
				return nil
			}
			seen[r] = true
		}
		page := d.dict(v)
		if d.tired() || n >= mostPages {
			return errFull
		}
		if page == nil || deep > mostNested {
			return nil
		}
		if r := page["Resources"]; r != nil {
			resources = r
			if to, is := r.(ref); is {
				if to != last || same == nil {
					last, same = to, d.dict(r)
				}
				resources = same
			}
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
		if d.r.went != nil {
			return d.r.went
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
	case d.short:
		return errFull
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

// spot is a letter at a place, in steps. There are five of them in the height of a letter.
type spot struct {
	said string
	x, y int
}

const steps = 5

// room is the least between two words.
const room = 0.13

// flush writes the line down.
func (p *painter) flush() {
	var pieces []piece
	put := func(said string, back bool) { pieces = append(pieces, piece{said, back}) }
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
				put("\t", false)
			case before.said == " " || d.said == " ":
			case d.gap > apart || i == from && min(d.size, before.size) < 0.5*max(d.size, before.size):
				// A small letter behind a large one belongs to it. One that is much smaller is something else.
				put(" ", false)
			}
			put(d.said, d.gap < -0.5)
		}
		from = to
	}
	for _, one := range inOrder(pieces) {
		p.out.WriteString(one.said)
	}
	p.out.WriteByte('\n')
	p.line = p.line[:0]
}

// piece is a letter of a line, or the room before one. back is whether it was drawn to the left of the last one.
type piece struct {
	said string
	back bool
}

// Which way a piece is read.
const (
	neither = iota
	leftward
	rightward
)

func (p piece) way() int {
	for _, r := range p.said {
		switch {
		case unicode.In(r, unicode.Hebrew, unicode.Arabic, unicode.Syriac, unicode.Thaana) && unicode.IsLetter(r):
			return leftward
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return rightward
		}
	}
	return neither
}

var brackets = map[string]string{"(": ")", ")": "(", "[": "]", "]": "[", "{": "}", "}": "{"}

// inOrder puts a line with Hebrew or Arabic into the order in which it is read. Most programs draw it from the
// left to the right all the same.
func inOrder(line []piece) []piece {
	var left, right, back int
	for _, p := range line {
		switch p.way() {
		case leftward:
			left++
			if p.back {
				back++
			}
		case rightward:
			// Numbers go this way in both.
			if strings.ContainsFunc(p.said, unicode.IsLetter) {
				right++
			}
		}
	}
	if left == 0 || back > left/2 {
		return line
	}
	// turn reverses those parts of a line that go one way from their first letter to their last.
	turn := func(line []piece, way int) {
		for i := 0; i < len(line); i++ {
			if line[i].way() != way {
				continue
			}
			// A bracket belongs to it together with the other one only.
			end, alone := i, false
			for j := i; j < len(line) && (line[j].way() == way || line[j].way() == neither); j++ {
				if brackets[line[j].said] != "" {
					alone = !alone
				}
				if line[j].way() == way && !alone {
					end = j
				}
			}
			slices.Reverse(line[i : end+1])
			i = end
		}
	}
	if left > right {
		// The whole line goes to the left, and the numbers and names in it do not.
		slices.Reverse(line)
		turn(line, rightward)
		// A bracket is drawn the other way round. Some programs say what it means, and others what it looks like.
		if i := slices.IndexFunc(line, func(p piece) bool { return brackets[p.said] != "" }); i >= 0 && strings.Contains(")]}", line[i].said) {
			for i := range line {
				if other := brackets[line[i].said]; other != "" {
					line[i].said = other
				}
			}
		}
	} else {
		turn(line, leftward)
	}
	return line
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
		if p.out.Len() >= Most {
			break
		}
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
	// What a page has is asked for again and again under the same names.
	parts, fonts := map[name]dict{}, map[name]*font{}
	among := func(kind name) dict {
		all, there := parts[kind]
		if !there {
			all = p.dict(resources[kind])
			parts[kind] = all
		}
		return all
	}
	for !l.over && p.out.Len() < Most && !p.tired() {
		t := l.object()
		op, is := t.(token)
		if !is {
			if args = append(args, t); len(args) > 1000 || l.many > mostMany {
				args, l.many = nil, 0
			}
			continue
		}
		l.many = 0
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
				which, _ := args[0].(name)
				f, there := fonts[which]
				if !there {
					f = p.font(among("Font")[which])
					fonts[which] = f
				}
				s.font, s.size = f, number(1)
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
				from, _ := among("XObject")[which].(ref)
				if p.silent[from] {
					break
				}
				if x, is := p.get(among("XObject")[which]).(*streamed); is && p.get(x.dict["Subtype"]) == name("Form") {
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
					about = p.dict(among("Properties")[n])
				}
				if s, is := p.get(about["ActualText"]).(string); is {
					// It is a word or a line, and the same one can stand on a page very often.
					p.short = p.short || len(s) > 4096
					s = readable(beside(s[:min(len(s), 4096)]))
					p.work += len(s)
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
			l.picture(data)
		}
		args = args[:0]
	}
}

// picture passes over a small picture that stands in the middle of the drawing. all is what the lexer reads.
func (l *lexer) picture(all []byte) {
	about := dict{}
	for !l.over {
		t := l.next()
		if t == token("ID") {
			break
		}
		if k, is := t.(name); is {
			about[k] = l.object()
		}
	}
	l.kept = nil
	either := func(short, long name) any {
		if v := about[short]; v != nil {
			return v
		}
		return about[long]
	}
	rest := all[min(int(l.read), len(all)):]
	from := 0
	how := either("F", "Filter")
	if many, is := how.([]any); is && len(many) > 0 {
		how = many[0]
	}
	switch how {
	case name("A85"), name("ASCII85Decode"):
		if from = bytes.Index(rest, []byte("~>")); from < 0 {
			l.over = true
			return
		}
	case nil:
		// It is as it is, and its size says how long.
		colours := map[any]float64{name("G"): 1, name("DeviceGray"): 1, name("RGB"): 3, name("DeviceRGB"): 3, name("CMYK"): 4, name("DeviceCMYK"): 4}[plainly(either("CS", "ColorSpace"))]
		w, _ := either("W", "Width").(float64)
		h, _ := either("H", "Height").(float64)
		bits, _ := either("BPC", "BitsPerComponent").(float64)
		if size := math.Ceil(w*colours*bits/8) * h; size > 0 && size < float64(len(rest)) {
			from = int(size)
		}
	}
	// The word behind it can come about in a picture too, but not with something to read after it.
	for i := from; ; i += 2 {
		n := bytes.Index(rest[i:], []byte("EI"))
		if n < 0 {
			l.over = true
			return
		}
		i += n
		after := rest[i+2 : min(i+18, len(rest))]
		if len(after) == 0 || space(after[0]) && !bytes.ContainsFunc(after, func(r rune) bool { return r > '~' || r < ' ' && !space(byte(r)) }) {
			for range i + 2 {
				l.byte()
			}
			return
		}
	}
}

// plainly is an object that can be compared with others, or nil.
func plainly(v any) any {
	if n, is := v.(name); is {
		return n
	}
	return nil
}

// show writes a text, and returns where the next one goes. Many programs draw no spaces but leave room, and no
// ends of lines but go to another place.
func (p *painter) show(text string, s *state, now matrix) matrix {
	s.font.each(text, func(code int, bytes int, said string) bool {
		// A letter costs more than the byte that it is.
		p.work += 20
		if p.instead != nil {
			// The first letter stands for all of them.
			said, *p.instead = *p.instead, ""
		}
		at := now.times(s.at)
		size := math.Abs(s.size) * math.Hypot(at[2], at[3])
		if size == 0 {
			size = math.Abs(s.size)
		}
		// Along the line and away from it, however the page is turned.
		length := math.Hypot(at[0], at[1])
		cos, sin := 1.0, 0.0
		if length > 0 {
			cos, sin = at[0]/length, at[1]/length
		}
		if s.size*s.scale < 0 {
			// Letters of a size below zero go the other way.
			cos, sin = -cos, -sin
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
				if math.Abs(y-p.y) > 0.6*large || gap < -1.5 || len(p.line) >= mostLetters {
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
		if said != "" || p.instead != nil && p.began {
			p.began, p.size = true, size
			p.x, p.y = x+math.Abs(wide*s.size*s.scale)*length, y
			if s.font.down {
				p.x = x + size
			}
		}
		return p.out.Len() < Most && !p.tired()
	})
	return now
}

// twice says whether the same letter was drawn at the same place before.
func (p *painter) twice(said string, x, y, size float64) bool {
	if size <= 0 || math.Abs(x) > 1e6*size || math.Abs(y) > 1e6*size {
		return false
	}
	// It counts as the same place up to a part of a step to each side.
	const near = 0.4
	a, b := steps*x/size, steps*y/size
	for i := int(math.Floor(a - near)); i <= int(math.Floor(a+near)); i++ {
		for j := int(math.Floor(b - near)); j <= int(math.Floor(b+near)); j++ {
			if o, there := p.drawn[spot{said, i, j}]; there && math.Hypot(o[0]-x, o[1]-y) < near/steps*size {
				return true
			}
		}
	}
	if len(p.drawn) >= mostDrawn {
		clear(p.drawn)
	}
	p.drawn[spot{said, int(math.Floor(a)), int(math.Floor(b))}] = [2]float64{x, y}
	return false
}
