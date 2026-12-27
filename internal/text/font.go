package text

import (
	"bytes"
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/unicode/norm"
)

// font says which letters its codes stand for, and how wide they are.
type font struct {
	// two is one with codes of two bytes, or of one or two in decoder.
	two     bool
	decoder func(string) (rune string, n int)
	// down is one that writes from the top to the bottom.
	down bool
	// said is what each code means, and spans what those mean that follow each other.
	said   map[int]string
	spans  []span
	ranges []codes
	// fixed is one whose codes have two bytes, whatever its table says.
	fixed bool
	// widths are those of each code, and wide of many that are the same.
	widths map[int]float64
	wide   []span
	usual  float64
}

// span is a row of codes that mean letters in the same row, or that are of one width.
type span struct {
	from, to int
	first    []rune
	width    float64
}

// codes are the lengths that codes have, by their first bytes.
type codes struct {
	from, to uint32
	n        int
}

// in finds the span with a code in it. They are in order, and one can stand within another.
func in(all []span, code int) *span {
	i, there := slices.BinarySearchFunc(all, code, func(s span, code int) int { return cmp.Compare(s.from, code) })
	if !there {
		i--
	}
	for back := 0; i >= 0 && back < 8; i, back = i-1, back+1 {
		if code <= all[i].to {
			return &all[i]
		}
	}
	return nil
}

func (f *font) width(code int) float64 {
	if w, there := f.widths[code]; there {
		return w
	}
	if s := in(f.wide, code); s != nil {
		return s.width
	}
	return f.usual
}

// means is what a code stands for.
func (f *font) means(code int) (string, bool) {
	if said, there := f.said[code]; there {
		return said, true
	}
	if s := in(f.spans, code); s != nil {
		last := len(s.first) - 1
		return readable(string(s.first[:last]) + string(s.first[last]+rune(code-s.from))), true
	}
	return "", false
}

// each takes a text apart into its letters, until use has enough of them.
func (f *font) each(text string, use func(code, bytes int, said string) bool) {
	for len(text) > 0 {
		n, said := 1, ""
		if f.decoder != nil {
			said, n = f.decoder(text)
		} else if f.two {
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
		if own, there := f.means(code); there {
			said = own
		}
		if !use(code, n, said) {
			return
		}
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
	if d == nil || p.tired() {
		return nil
	}
	if !is {
		// One behind a reference was counted when it was read.
		p.work += 20_000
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
		p.unicode(f, p.data(s))
	}
	return f
}

// mostCodes is how many codes of all fonts together are kept one by one.
const mostCodes = 1 << 20

// more says whether one more code may be kept.
func (d *pdf) more() bool {
	if d.codes++; d.codes > mostCodes {
		d.short = true
		return false
	}
	return true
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
	if program, is := p.get(p.dict(d["FontDescriptor"])["FontFile"]).(*streamed); is && encoding == nil && d["ToUnicode"] == nil {
		// Nothing in the document says what the codes mean, as TeX leaves it, and so the font itself has to.
		f.builtIn(p.data(program))
	}
	if e != nil {
		at := 0
		all, _ := p.get(e["Differences"]).([]any)
		for _, v := range all {
			switch v := p.get(v).(type) {
			case float64:
				at = int(v)
			case name:
				if at < 0 || at > 255 {
					break
				}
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
	for i, w := range widths[:min(len(widths), 256)] {
		f.widths[first+i] = p.number(w, 0) * scale
	}
	if len(widths) == 0 {
		called, _ := p.get(d["BaseFont"]).(name)
		f.standard(string(called))
	} else {
		f.usual = p.number(p.dict(d["FontDescriptor"])["MissingWidth"], 0) * scale
	}
}

// builtIn reads the encoding in the program of a font, which stands in its first part as "dup 12 /fi put".
func (f *font) builtIn(program []byte) {
	_, all, there := bytes.Cut(program, []byte("/Encoding"))
	if !there {
		return
	}
	all, _, _ = bytes.Cut(all[:min(len(all), 16<<10)], []byte(" def"))
	// Some leave out the space before a name.
	words := bytes.Fields(bytes.ReplaceAll(all, []byte("/"), []byte(" /")))
	for i := 0; i+2 < len(words); i++ {
		if string(words[i]) != "dup" || words[i+2][0] != '/' {
			continue
		}
		code, err := strconv.Atoi(string(words[i+1]))
		if said := letter(string(words[i+2][1:])); err == nil && code >= 0 && code <= 255 && said != "" {
			f.said[code] = said
		}
	}
}

// composite is a font with thousands of letters.
func (p *painter) composite(f *font, d dict) {
	f.two = true
	f.usual = 1
	encoding, _ := p.get(d["Encoding"]).(name)
	f.down, f.fixed = strings.HasSuffix(string(encoding), "-V"), strings.HasPrefix(string(encoding), "Identity")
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
	if s, is := p.get(d["Encoding"]).(*streamed); is {
		// The font has a way of its own, and it says how long the codes are.
		p.unicode(f, p.data(s))
	}
	below, _ := p.get(d["DescendantFonts"]).([]any)
	if len(below) == 0 {
		return
	}
	c := p.dict(below[0])
	f.usual = p.number(c["DW"], 1000) / 1000
	defer func() {
		slices.SortStableFunc(f.wide, func(a, b span) int { return cmp.Compare(a.from, b.from) })
		if f.decoder == nil {
			return
		}
		// The widths go by the numbers of the letters, which are others than the codes. Those of English letters
		// begin at 1 in all the collections, and nearly all others are as wide as they are high.
		own := map[int]float64{}
		for code := ' '; code <= '~'; code++ {
			own[int(code)] = f.width(int(code) - 31)
			if strings.Contains(string(encoding), "-HW-") {
				own[int(code)] = 0.5
			}
		}
		f.widths, f.wide = own, nil
	}()
	all, _ := p.get(c["W"]).([]any)
	for i := 0; i+1 < len(all); {
		first := int(p.number(all[i], 0))
		if some, is := p.get(all[i+1]).([]any); is {
			for j, w := range some {
				if !p.more() {
					return
				}
				f.widths[first+j] = p.number(w, 0) / 1000
			}
			i += 2
			continue
		}
		if i+2 >= len(all) {
			break
		}
		if !p.more() {
			return
		}
		f.wide = append(f.wide, span{from: first, to: int(p.number(all[i+1], 0)), width: p.number(all[i+2], 0) / 1000})
		i += 3
	}
}

// unicode reads the table that says what the codes of a font mean.
func (p *painter) unicode(f *font, data []byte) {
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
			return string(rune(s[0]))
		}
		// One code stands for a few letters at most.
		return wide16(s[:min(len(s), 32)])
	}
	defer func() {
		slices.SortStableFunc(f.spans, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	}()
	for !l.over {
		switch l.next() {
		case token("begincodespacerange"):
			for !l.over {
				from, n, is := code(l.next())
				if !is {
					break
				}
				to, _, _ := code(l.next())
				if n >= 1 && n <= 4 && len(f.ranges) < 16 && !f.fixed {
					f.ranges = append(f.ranges, codes{uint32(from), uint32(to), n})
				}
			}
		case token("beginbfchar"):
			for !l.over {
				c, _, is := code(l.next())
				if !is {
					break
				}
				if !p.more() {
					return
				}
				f.said[c] = readable(wide(l.next()))
			}
		case token("beginbfrange"):
			for !l.over {
				from, _, is := code(l.next())
				if !is {
					break
				}
				to, _, _ := code(l.next())
				l.many = 0
				switch v := l.object().(type) {
				case []any:
					for i, one := range v {
						if from+i > to {
							break
						}
						if !p.more() {
							return
						}
						f.said[from+i] = readable(wide(one))
					}
				case string:
					first := []rune(wide(v))
					if len(first) == 0 {
						break
					}
					if f.two && to-from >= 16 {
						if !p.more() {
							return
						}
						f.spans = append(f.spans, span{from: from, to: to, first: first})
						break
					}
					// A font with codes of one byte has a meaning for each before this, and this one counts.
					for c := from; c <= min(to, from+255); c++ {
						if !p.more() {
							return
						}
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

// joined are letters that are drawn as one. Nobody looks for them that way.
var joined = strings.NewReplacer("\ufb00", "ff", "\ufb01", "fi", "\ufb02", "fl", "\ufb03", "ffi", "\ufb04", "ffl", "\ufb05", "st", "\ufb06", "st")

// readable leaves out what has no meaning as a letter.
func readable(s string) string {
	if strings.Contains(s, "\xef\xac") {
		s = joined.Replace(s)
	}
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
	if strings.Contains(n, "_") && len(n) < 100 {
		// "f_f_i" is three in one.
		all := ""
		for one := range strings.SplitSeq(n, "_") {
			all += letter(one)
		}
		return all
	}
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
	if h, is := strings.CutPrefix(n, "afii"); is {
		// The Russian letters have numbers.
		v, _ := strconv.Atoi(h)
		small := 0
		if v >= 10065 {
			v, small = v-48, 32
		}
		switch {
		case v >= 10017 && v <= 10022:
			return string(rune(0x410 + v - 10017 + small))
		case v == 10023:
			return string(rune(0x401 + small/32*0x50))
		case v >= 10024 && v <= 10049:
			return string(rune(0x410 + v - 10018 + small))
		}
	}
	// "Aacute" is an A with an accent, which stands behind it.
	for i := 1; i <= 2 && i < len(n); i++ {
		if mark := accents[n[i:]]; mark != "" {
			base := n[:i]
			if i == 2 {
				base = letters[base]
			}
			if base != "" {
				return norm.NFC.String(base + mark)
			}
		}
	}
	return ""
}

var accents = map[string]string{"grave": "\u0300", "acute": "\u0301", "circumflex": "\u0302", "tilde": "\u0303", "dieresis": "\u0308", "ring": "\u030a", "cedilla": "\u0327", "caron": "\u030c",
	"macron": "\u0304", "breve": "\u0306", "dotaccent": "\u0307", "dot": "\u0307", "hungarumlaut": "\u030b", "ogonek": "\u0328", "commaaccent": "\u0327"}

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
	"tau": "τ", "phi": "φ", "omega": "ω", "Delta": "Δ", "Sigma": "Σ", "Omega": "Ω", "summation": "∑", "radical": "√", "partialdiff": "∂", "approxequal": "≈",
	"lslash": "ł", "Lslash": "Ł", "eth": "ð", "Eth": "Ð", "thorn": "þ", "Thorn": "Þ", "dcroat": "đ", "Dcroat": "Đ", "hbar": "ħ", "Hbar": "Ħ", "exclamdown": "¡", "questiondown": "¿",
	"ordfeminine": "ª", "ordmasculine": "º", "onesuperior": "¹", "twosuperior": "²", "threesuperior": "³", "threequarters": "¾", "currency": "¤", "brokenbar": "¦", "logicalnot": "¬",
	"florin": "ƒ", "perthousand": "‰", "guilsinglleft": "‹", "guilsinglright": "›", "fraction": "⁄", "product": "∏", "integral": "∫", "element": "∈", "arrowup": "↑", "arrowdown": "↓",
	"arrowboth": "↔", "arrowdblright": "⇒", "lozenge": "◊", "middot": "·", "zeta": "ζ", "eta": "η", "iota": "ι", "kappa": "κ", "nu": "ν", "xi": "ξ", "rho": "ρ",
	"upsilon": "υ", "chi": "χ", "psi": "ψ", "Gamma": "Γ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ", "Pi": "Π", "Phi": "Φ", "Psi": "Ψ"}

// standard gives the widths of the letters of a font that every program has, and that are not in the document
// for that reason. The styles of a family differ too little to matter here, but for the bold one.
func (f *font) standard(called string) {
	if _, after, there := strings.Cut(called, "+"); there {
		called = after
	}
	called = strings.ToLower(called)
	bold := strings.Contains(called, "bold")
	widths := ""
	switch {
	case strings.HasPrefix(called, "courier"):
		f.usual = 0.6
		return
	case strings.HasPrefix(called, "times") && bold:
		widths = timesBoldWidths
	case strings.HasPrefix(called, "times"):
		widths = timesWidths
	case strings.HasPrefix(called, "helvetica") && bold, strings.HasPrefix(called, "arial") && bold:
		widths = helveticaBoldWidths
	case strings.HasPrefix(called, "helvetica"), strings.HasPrefix(called, "arial"):
		widths = helveticaWidths
	}
	f.usual = 0.55
	for code, said := range f.said {
		// An é is as wide as an e.
		base := norm.NFD.String(said)
		if said == "" || base[0] < ' ' || int(base[0]-' ')*4 >= len(widths) {
			continue
		}
		w, _ := strconv.Atoi(strings.TrimSpace(widths[int(base[0]-' ')*4:][:4]))
		f.widths[code] = float64(w) / 1000
	}
}

// The widths of the letters from the space to ~, in thousandths of the size, each in four places.
const (
	helveticaWidths = " 278 278 355 556 556 889 667 191 333 333 389 584 278 333 278 278 556 556 556 556 556 556 556 556 556 556 278 278 584 584 584 556" +
		"1015 667 667 722 722 667 611 778 722 278 500 667 556 833 722 778 667 778 722 667 611 722 667 944 667 667 611 278 278 278 469 556" +
		" 333 556 556 500 556 556 278 556 556 222 222 500 222 833 556 556 556 556 333 500 278 556 500 722 500 500 500 334 260 334 584"
	helveticaBoldWidths = " 278 333 474 556 556 889 722 238 333 333 389 584 278 333 278 278 556 556 556 556 556 556 556 556 556 556 333 333 584 584 584 611" +
		" 975 722 722 722 722 667 611 778 722 278 556 722 611 833 722 778 667 778 722 667 611 722 667 944 667 667 611 333 278 333 584 556" +
		" 333 556 611 556 611 556 333 611 611 278 278 556 278 889 611 611 611 611 389 556 333 611 556 778 556 556 500 389 280 389 584"
	timesWidths = " 250 333 408 500 500 833 778 180 333 333 500 564 250 333 250 278 500 500 500 500 500 500 500 500 500 500 278 278 564 564 564 444" +
		" 921 722 667 667 722 611 556 722 722 333 389 722 611 889 722 722 556 722 667 556 611 722 722 944 722 722 611 333 278 333 469 500" +
		" 333 444 500 444 500 444 333 500 500 278 278 500 278 778 500 500 500 500 333 389 278 500 500 722 500 500 444 480 200 480 541"
	timesBoldWidths = " 250 333 555 500 5001000 833 278 333 333 500 570 250 333 250 278 500 500 500 500 500 500 500 500 500 500 333 333 570 570 570 500" +
		" 930 722 667 722 722 667 611 778 778 389 500 778 667 944 722 778 611 778 722 556 667 722 7221000 722 722 667 333 278 333 581 500" +
		" 333 500 556 444 556 444 333 500 556 278 333 556 278 833 556 500 556 556 444 389 333 556 500 722 500 500 444 394 220 394 520"
)
