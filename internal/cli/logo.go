package cli

import (
	"strings"

	"github.com/kanggu12/spoondrive/internal/version"
)

// slogan is what the program is, in one line.
const slogan = "SharePoint as a folder, signed in through your browser"

// picture is the logo as a terminal can draw it: the folder with the spoon cut out of it, and the name. A
// letter is one square, two of them make one cell, i is in the colour of the text and c in copper.
var picture = []string{
	"..........cc...................................................",
	"iiii.....cc..................................i.....i...........",
	"iiiiiii.cc.i.................................i.................",
	"iiiiiii...ii....ccc.cccc...ccc...ii..iii...iii.i.i.i.i...i..ii.",
	"iiii.....iii...cc...cc.cc.cc.cc.i..i.i..i.i..i.ii..i.i...i.i..i",
	"iii.....iiii....cc..cc.cc.cc.cc.i..i.i..i.i..i.i...i..i.i..iiii",
	"iii.....iiii.....cc.cc.cc.cc.cc.i..i.i..i.i..i.i...i..i.i..i...",
	"iii....iiiii...ccc..cccc...ccc...ii..i..i..iii.i...i...i....iii",
	"iiii..iiiiii........cc.........................................",
	"iiiiiiiiiiii........cc.........................................",
}

// folderWide is how many columns the folder takes without the name.
const folderWide = 12

// drawn makes lines of a terminal from the picture, up to a column.
func (u *ui) drawn(columns int) []string {
	lines := make([]string, len(picture)/2)
	for i := range lines {
		var b strings.Builder
		run, last := "", byte('.')
		flush := func() {
			colour := plain
			if last == 'c' {
				colour = copper
			}
			b.WriteString(u.paint(colour, run))
			run = ""
		}
		for x := range columns {
			// No cell has both colours in it.
			top, low := picture[2*i][x], picture[2*i+1][x]
			is, block := max(top, low), " "
			switch {
			case top != '.' && low != '.':
				block = "█"
			case top != '.':
				block = "▀"
			case low != '.':
				block = "▄"
			}
			if is != last && is != '.' {
				flush()
				last = is
			}
			run += block
		}
		flush()
		lines[i] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// banner begins the first screen and the help: the logo where somebody looks at it and there is room, and
// one line everywhere else.
func (u *ui) banner() {
	if !u.live || !u.blocks || u.width < 2+folderWide+3+30 {
		between := "  "
		if name := "spoondrive " + version.Version; u.width > 0 && width(name+between+slogan) > u.width {
			between = "\n"
		}
		u.say("%s%s%s", u.paint(bold, "spoondrive "+version.Version), between, u.fit(slogan, 0, 0))
		return
	}
	u.say("")
	if wide := len(picture[0]); u.width >= wide+4 {
		for _, l := range u.drawn(wide) {
			u.say("  %s", l)
		}
		u.say("\n  %s  %s", slogan, u.paint(dim, version.Version))
		return
	}
	// The folder alone, with the words beside it.
	beside := append([]string{"", u.paint(bold, "spoondrive") + " " + u.paint(dim, version.Version)}, strings.Split(u.wrapTo(slogan, u.width-2-folderWide-3), "\n")...)
	for i, l := range u.drawn(folderWide) {
		if i < len(beside) && beside[i] != "" {
			l += strings.Repeat(" ", folderWide-width(l)+3) + beside[i]
		}
		u.say("  %s", l)
	}
}
