package text

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Passage is a part of a text.
type Passage struct {
	// Offset is where in the text it begins, in bytes.
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

// passage is how long one is, more or less. It ends with a line.
const passage = 1200

// Passages returns the parts of a text that say the most about some words, of at most so many bytes together
// and in the order of the text. It weighs words as search engines do (BM25): one that is rare in the text counts
// more than one that is everywhere, and the tenth time adds little to the ninth.
func Passages(text string, words string, most int) []Passage {
	wanted := map[string]bool{}
	// alone are words of one letter in Korean, Chinese or Japanese. In the text they have others around them.
	var alone []string
	Terms(norm.NFC.String(words), func(t string) {
		if r, n := utf8.DecodeRuneInString(t); n == len(t) && paired(r) {
			if !slices.Contains(alone, t) {
				alone = append(alone, t)
			}
			return
		}
		wanted[t] = true
	})
	if len(wanted) == 0 && len(alone) == 0 || most <= 0 {
		return nil
	}
	type part struct {
		from, to int
		length   float64
		has      map[string]float64
		score    float64
		// rare is how rare the rarest of its words is.
		rare float64
	}
	var parts []*part
	in, all := map[string]float64{}, 0.0
	for from := 0; from < len(text); {
		to := Break(text, from, min(passage, most))
		p := &part{from: from, to: to, has: map[string]float64{}}
		// A Mac writes a letter and its accent, or the parts of a Korean one, behind each other.
		said := norm.NFC.String(text[from:to])
		Terms(said, func(t string) {
			p.length++
			if wanted[t] {
				p.has[t]++
			}
		})
		for _, t := range alone {
			if n := strings.Count(said, t); n > 0 {
				p.has[t] = float64(n)
			}
		}
		for t := range p.has {
			in[t]++
		}
		all += p.length
		parts = append(parts, p)
		from = to
	}
	const k, b = 1.2, 0.75
	n, rarest := float64(len(parts)), 0.0
	for _, p := range parts {
		for t, times := range p.has {
			rare := math.Log(1 + (n-in[t]+0.5)/(in[t]+0.5))
			p.score += rare * times * (k + 1) / (times + k*(1-b+b*p.length/(all/n)))
			p.rare = max(p.rare, rare)
		}
	}
	for _, p := range parts {
		rarest = max(rarest, p.rare)
	}
	best := slices.Clone(parts)
	slices.SortStableFunc(best, func(a, b *part) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
	var chosen []*part
	for _, p := range best {
		// One that has only the words of the question that are everywhere, such as "and", is about something else.
		if p.score > 0 && p.rare < rarest/4 {
			continue
		}
		if p.score == 0 || len(chosen) > 0 && most < p.to-p.from {
			break
		}
		most -= p.to - p.from
		chosen = append(chosen, p)
	}
	slices.SortFunc(chosen, func(a, b *part) int { return a.from - b.from })
	var found []Passage
	for i, p := range chosen {
		// Two that follow each other are one.
		if i > 0 && chosen[i-1].to == p.from {
			found[len(found)-1].Text += text[p.from:p.to]
			continue
		}
		found = append(found, Passage{p.from, text[p.from:p.to]})
	}
	return found
}

// Break returns where a part of a text ends that begins at from and has at most so many bytes: after a line if
// one ends in its second half, or else after a word, and never inside of a letter.
func Break(text string, from, most int) int {
	end := from + most
	if end >= len(text) {
		return len(text)
	}
	for end > from && !utf8.RuneStart(text[end]) {
		end--
	}
	if end == from {
		// Not even one letter fits, and without one there would be no end.
		_, n := utf8.DecodeRuneInString(text[from:])
		return from + n
	}
	if at := strings.LastIndexByte(text[from:end], '\n'); at >= most/2 {
		return from + at + 1
	}
	if at := strings.LastIndexAny(text[from:end], " \t"); at >= most/2 {
		return from + at + 1
	}
	return end
}

// Terms calls f for what a text is compared by: its words in small letters. Korean, Chinese and Japanese put
// endings on words, or no space between them, so of those it is every two letters that follow each other.
func Terms(text string, f func(string)) {
	var word []rune
	var pairs bool
	end := func() {
		switch {
		case len(word) == 0:
		case !pairs || len(word) == 1:
			f(string(word))
		default:
			for i := range len(word) - 1 {
				f(string(word[i : i+2]))
			}
		}
		word = word[:0]
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
			end()
			continue
		}
		if two := paired(r); two != pairs {
			end()
			pairs = two
		}
		word = append(word, unicode.ToLower(r))
	}
	end()
}

// paired says whether a letter is of a writing that is compared by two letters at a time.
func paired(r rune) bool {
	return unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana)
}
