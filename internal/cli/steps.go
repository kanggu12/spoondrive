package cli

import (
	"slices"
	"strings"
	"unicode"

	"github.com/kanggu12/spoondrive/internal/config"
)

// stages are what leads from nothing to files, in the words of the first screen.
var stages = []string{"Sign in", "Choose", "Open"}

// stage says how far somebody is on the way through the first steps: what is done, what comes now, and what is left.
func (a *app) stage(now int) {
	if !a.guided {
		return
	}
	a.say("\n  %s\n", a.way(now))
}

// way is the line for a stage.
func (u *ui) way(now int) string {
	parts := make([]string, len(stages))
	for i, name := range stages {
		switch {
		case i < now:
			parts[i] = u.paint(green, u.tick()) + " " + name
		case i == now:
			parts[i] = u.paint(copper, u.either("●", ">")) + " " + u.paint(bold, name)
		default:
			parts[i] = u.paint(dim, u.either("○", "-")+" "+name)
		}
	}
	return strings.Join(parts, u.paint(dim, u.either(" ─── ", "   ")))
}

// either is a sign, or what stands for it where the terminal has only ASCII.
func (u *ui) either(sign, ascii string) string {
	if u.blocks {
		return sign
	}
	return ascii
}

// tick stands before what is done, and cross before what cannot be.
func (u *ui) tick() string {
	if u.old {
		return "√"
	}
	return u.either("✓", "+")
}

func (u *ui) cross() string { return u.either("×", "!") }

// did says that something is done.
func (u *ui) did(text string) {
	if !u.live {
		u.say("%s.", text)
		return
	}
	u.say("  %s %s", u.paint(green, u.tick()), u.fit(text, 4, 0))
}

// not says why something cannot be, where somebody can try again at once.
func (u *ui) not(text string) {
	text = clean(text)
	// An address stays as it was typed.
	if first, _, _ := strings.Cut(text, " "); !strings.ContainsAny(first, ".:/") {
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	u.say("\n  %s %s", u.paint(red, u.cross()), u.fit(text, 4, 0))
}

// prompt is what stands before the place to type.
func (u *ui) prompt(words string) string {
	return "\n  " + u.paint(bold, words) + " " + u.paint(copper, u.either("›", ">"))
}

// examples shows what can be typed, with numbers and a word that lead to something in this list.
func (a *app) examples(shown, all []config.Known) {
	type example struct{ typed, does string }
	var some []example
	switch n := len(shown); {
	case n > 2:
		some = []example{{"2", "one of them"}, {"1 3", "several, with a space or a comma between"}, {"1-3", "all from 1 to 3"}}
	case n == 2:
		some = []example{{"2", "one of them"}, {"1 2", "both"}}
	default:
		some = []example{{"1", "this one"}}
	}
	if word := telling(shown, all); word != "" && len(all) > 1 {
		some = append(some, example{word, "those with this word in their name"})
	}
	some = append(some, example{"https://" + a.either("…", "..."), "any other, by its address from the browser"})
	wide := 0
	for _, e := range some {
		wide = max(wide, width(e.typed))
	}
	for _, e := range some {
		a.say("    %s%s%s", a.paint(copper, e.typed), strings.Repeat(" ", wide-width(e.typed)+3), a.paint(dim, a.fit(e.does, 4+wide+3, 0)))
	}
}

// telling is a word that finds few of all libraries, and at least one of those that are shown.
func telling(shown, all []config.Known) (best string) {
	least := len(all) + 1
	for _, k := range shown {
		for _, word := range strings.FieldsFunc(k.Name, func(r rune) bool { return !unicode.IsLetter(r) }) {
			word = strings.ToLower(word)
			// A longer one says more about what it is, and one that does not fit into the column says less. Some words end all this.
			if n := width(word); n < 4 || n > 12 || slices.Contains(enough, word) {
				continue
			}
			if n := len(config.Match(all, word)); n > 0 && n < least {
				best, least = word, n
			}
		}
	}
	return best
}

// added says which libraries are on now, and where each is if there is room for that beside the names.
func (a *app) added(names, at []string) {
	wide, room := 0, a.width > 0
	for _, name := range names {
		wide = max(wide, width(name))
	}
	for _, path := range at {
		room = room && 4+wide+len(" is on")+3+width(path) <= a.width
	}
	a.say("")
	for i, name := range names {
		line := a.fit(a.paint(bold, name)+" is "+a.paint(green, "on"), 4, 0)
		if room {
			line += strings.Repeat(" ", wide-width(name)+3) + a.paint(dim, at[i])
		}
		a.say("  %s %s", a.paint(green, a.tick()), line)
	}
}

// outlook ends the first steps with what there is to do from now on.
func (a *app) outlook(opened bool) {
	rows := [][2]string{{"spoondrive", "what is on, and what is being read"}, {"spoondrive on", "add more libraries"},
		{"spoondrive write on FOLDER", "let programs save in a folder"}, {"spoondrive help", "all commands"}}
	if !opened {
		rows = append([][2]string{{"spoondrive open", "open the folder"}}, rows...)
	}
	a.say("\n  %s\n", a.paint(bold, "All set. From now on:"))
	const column = 29
	wide := 0
	for _, r := range rows {
		wide = max(wide, 4+column+len(r[1]))
	}
	for _, r := range rows {
		between := strings.Repeat(" ", column-len(r[0]))
		if a.width > 0 && a.width < wide {
			// There is no room beside it.
			between = "\n      "
		}
		a.say("    %s%s%s", a.paint(copper, r[0]), between, a.paint(dim, r[1]))
	}
}
