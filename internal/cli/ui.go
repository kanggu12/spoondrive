package cli

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

// Colours say how something stands and nothing else. Without them every state is still a word.
const (
	plain  = ""
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
	// bar is for the band of a file: what is not here steps back.
	bar = "bar"
)

// ui writes to a terminal, or plainly to a file or another program.
type ui struct {
	out, err io.Writer
	// live is whether somebody watches, so that a line can be written over.
	live bool
	// colour is whether colours are wanted, and errColour the same for errors, which can go elsewhere.
	colour, errColour bool
	// blocks is whether the terminal can show more than ASCII.
	blocks bool
	// width is how many columns there are, or 0 for no limit.
	width int
	now   func() time.Time
	// open is whether a line stands there that will be written over.
	open bool
}

// newUI looks at where the output goes.
func newUI(stdout, stderr *os.File) *ui {
	u := &ui{out: stdout, err: stderr, now: time.Now}
	if size, err := unix.IoctlGetWinsize(int(stdout.Fd()), unix.TIOCGWINSZ); err == nil {
		u.live = os.Getenv("TERM") != "dumb"
		u.width = int(size.Col)
	}
	wanted := os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""
	u.colour = u.live && wanted
	if _, err := unix.IoctlGetWinsize(int(stderr.Fd()), unix.TIOCGWINSZ); err == nil {
		u.errColour = wanted
	}
	// The first of these that is set decides, as in the C library.
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.ToLower(os.Getenv(name)); v != "" {
			u.blocks = strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
			break
		}
	}
	return u
}

// paint colours a text.
func (u *ui) paint(colour, text string) string {
	if !u.colour || colour == plain || text == "" {
		return text
	}
	if colour == bar {
		return unread.ReplaceAllString(text, "\x1b["+dim+"m$0\x1b[0m")
	}
	return "\x1b[" + colour + "m" + text + "\x1b[0m"
}

// unread finds the empty stretches of a band.
var unread = regexp.MustCompile("[░.]+")

// mark colours a text among the errors.
func (u *ui) mark(colour, text string) string {
	if !u.errColour {
		return text
	}
	return "\x1b[" + colour + "m" + text + "\x1b[0m"
}

func (u *ui) say(format string, args ...any) {
	u.finish()
	fmt.Fprintf(u.out, format+"\n", args...)
}

// finish leaves a line that would have been written over.
func (u *ui) finish() {
	if u.open {
		fmt.Fprintln(u.out)
		u.open = false
	}
}

// labels is how wide the names of lines are, so that all of them stand in one column.
const labels = 11

// line writes a fact: its name, and what it is.
func (u *ui) line(name, colour, text string) {
	if u.open {
		fmt.Fprint(u.out, "\r\x1b[K")
		u.open = false
	}
	fmt.Fprintf(u.out, "  %s%s%s\n", u.paint(dim, name), strings.Repeat(" ", max(1, labels-width(name))), u.paint(colour, u.fit(text, labels+2, 0)))
}

// wait writes what is going on. The next line takes its place. Where nobody watches there is
// nothing to write, because it would stay.
func (u *ui) wait(name, text string) {
	if !u.live {
		return
	}
	if u.open {
		fmt.Fprint(u.out, "\r\x1b[K")
	}
	// A line longer than the terminal would break in two, and only one of them would go away.
	if u.width > 0 {
		text = u.shorten(text, u.width-labels-3)
	}
	fmt.Fprintf(u.out, "  %s%s%s", u.paint(dim, name), strings.Repeat(" ", max(1, labels-width(name))), u.paint(yellow, text))
	u.open = true
}

// wrap breaks a text into lines that fit the terminal, or a usual one when there is none.
func (u *ui) wrap(text string, indent int) string {
	room := 80
	if u.width > 0 {
		room = min(u.width, 100)
	}
	room = max(20, room-indent)
	var lines []string
	for paragraph := range strings.SplitSeq(text, "\n") {
		line := ""
		for _, word := range strings.Fields(paragraph) {
			if line != "" && width(line)+1+width(word) > room {
				lines = append(lines, line)
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += word
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", indent))
}

// fit breaks a text at the width of the terminal, and leaves it as it is where there is none. first is
// how much of the first line is taken already, beside the indent.
func (u *ui) fit(text string, indent, first int) string {
	if u.width == 0 || first+indent+width(text) <= u.width || strings.Contains(text, "\x1b") {
		return text
	}
	broken := u.wrap(strings.Repeat("x", max(0, first-1))+" "+text, indent)
	if first == 0 {
		return broken
	}
	return strings.TrimPrefix(broken, strings.Repeat("x", first-1)+" ")
}

// isOn says where a library is. A path that does not fit beside the name gets a line of its own, so that
// the terminal does not break it in the middle.
func (u *ui) isOn(name, at string) {
	between := " "
	if u.width > 0 && width(name+" is on: "+at) > u.width {
		between = "\n  "
	}
	u.say("%s is %s:%s%s", u.paint(bold, name), u.paint(green, "on"), between, at)
}

// next says what to type now.
func (u *ui) next(command string) { u.say("\n%s %s", u.paint(dim, "Next:"), command) }

// column is one column of a table.
type column struct {
	title string
	right bool
	// drop is how early the column leaves when the terminal is narrow: the largest first, and
	// those with 0 never.
	drop int
	// shrink lets the middle of long texts go.
	shrink bool
}

// cell is a text and its colour.
type cell struct{ text, colour string }

// clean takes out what a terminal would read as an order. Names of files come from other people.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// table writes rows under titles. Columns with nothing in them are left out.
func (u *ui) table(columns []column, rows [][]cell) {
	u.finish()
	for _, r := range rows {
		for i := range r {
			r[i].text = clean(r[i].text)
		}
	}
	widths := make([]int, len(columns))
	for i, c := range columns {
		for _, r := range rows {
			widths[i] = max(widths[i], width(r[i].text))
		}
		if widths[i] > 0 {
			widths[i] = max(widths[i], width(c.title))
		}
	}
	// total is how wide the table gets, with the long texts at least down to this.
	const least = 20
	total := func(shrunk bool) int {
		n := 0
		for i, w := range widths {
			if w > 0 && shrunk && columns[i].shrink {
				w = min(w, least)
			}
			if w > 0 {
				n += w + 2
			}
		}
		return n
	}
	// Names give way first. When that is not enough, the columns do that matter least.
	for u.width > 0 && total(true) > u.width {
		worst := -1
		for i, c := range columns {
			if widths[i] > 0 && c.drop > 0 && (worst < 0 || c.drop > columns[worst].drop) {
				worst = i
			}
		}
		if worst < 0 {
			break
		}
		widths[worst] = 0
	}
	if over := total(false) - u.width; u.width > 0 && over > 0 {
		for i, c := range columns {
			if c.shrink {
				widths[i] = max(8, widths[i]-over)
			}
		}
	}
	write := func(row []cell) {
		var b strings.Builder
		for i, c := range columns {
			if widths[i] == 0 {
				continue
			}
			text := u.shorten(row[i].text, widths[i])
			gap := strings.Repeat(" ", widths[i]-width(text))
			b.WriteString("  ")
			if c.right {
				b.WriteString(gap + u.paint(row[i].colour, text))
			} else {
				b.WriteString(u.paint(row[i].colour, text) + gap)
			}
		}
		fmt.Fprintln(u.out, strings.TrimRight(b.String(), " "))
	}
	head := make([]cell, len(columns))
	for i, c := range columns {
		head[i] = cell{c.title, dim}
	}
	write(head)
	for _, r := range rows {
		write(r)
	}
}

// width is how many columns a text takes. Letters of Korean, Chinese and Japanese take two.
func width(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

func runeWidth(r rune) int {
	switch {
	// Accents, and the inner parts of Korean letters that come one by one, stand on the one before.
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || r >= 0x1160 && r <= 0x11ff:
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

// shorten takes the middle out of a text, because names mostly differ at their ends.
func (u *ui) shorten(s string, room int) string {
	if width(s) <= room {
		return s
	}
	if room < 3 {
		return strings.Repeat(".", max(0, room))
	}
	runes := []rune(s)
	gap := "…"
	if !u.blocks {
		gap = "~"
	}
	head, tail, used := 0, len(runes), 1
	// One from the end, one from the start, until there is no more room.
	for {
		if w := runeWidth(runes[tail-1]); used+w <= room {
			used += w
			tail--
		} else {
			break
		}
		if w := runeWidth(runes[head]); used+w <= room {
			used += w
			head++
		} else {
			break
		}
	}
	return string(runes[:head]) + gap + string(runes[tail:])
}

// units are the sizes that people know.
var units = []struct {
	name string
	size int64
}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}}

// split writes a size as a number and its unit. A decimal is there only where it says something.
func split(n int64) (number, unit string) {
	for _, u := range units {
		if n < u.size {
			continue
		}
		v := float64(n) / float64(u.size)
		if v >= 99.95 || u.size == 1<<10 {
			return fmt.Sprintf("%.0f", v), u.name
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0"), u.name
	}
	return fmt.Sprint(n), "B"
}

// bytes writes a size the way people read it.
func bytes(n int64) string {
	number, unit := split(n)
	return number + " " + unit
}

// of writes a part of a size, with the unit once when it is the same: 41 of 88 MB, 300 KB of 5 GB.
func of(part, whole int64) string {
	number, unit := split(part)
	if _, same := split(whole); same == unit || part == 0 {
		return number + " of " + bytes(whole)
	}
	return number + " " + unit + " of " + bytes(whole)
}

// day writes when something was, more exactly the closer it is.
func (u *ui) day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := u.now()
	t = t.In(now.Location())
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(start) && t.Before(start.AddDate(0, 0, 1)):
		return "today " + t.Format("15:04")
	case !t.Before(start.AddDate(0, 0, -1)) && t.Before(start):
		return "yesterday"
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	}
	return t.Format("2006-01-02")
}

// count writes a number with commas, so that thousands can be told apart.
func count(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// plural writes a number and its word.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return count(n) + " " + many
}

// band draws which parts of a file are here, from its start to its end.
func (u *ui) band(parts []bool, cells int) string {
	full, some, none := "█", "▒", "░"
	if !u.blocks {
		full, some, none = "#", "+", "."
	}
	var b strings.Builder
	for i := range cells {
		// A small file has fewer parts than cells, and then one part fills several.
		from := i * len(parts) / cells
		to := max(from+1, (i+1)*len(parts)/cells)
		here := 0
		for _, p := range parts[from:min(to, len(parts))] {
			if p {
				here++
			}
		}
		switch {
		case here == 0:
			b.WriteString(none)
		case here == to-from:
			b.WriteString(full)
		default:
			b.WriteString(some)
		}
	}
	return b.String()
}

// quoted writes a name the way it can be typed into a shell.
func quoted(name string) string {
	safe := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/._-+,:@%=", r)
	}
	if name != "" && strings.IndexFunc(name, func(r rune) bool { return !safe(r) }) < 0 {
		return name
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(name) + `"`
}
