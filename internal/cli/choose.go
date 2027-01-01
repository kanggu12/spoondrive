package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// newest is how many libraries are offered when there are too many to show them all.
const newest = 10

// welcome takes somebody through everything that is needed before the first file opens. It begins
// where they left off, so it can be stopped and started again at any point.
func (a *app) welcome(c config.Config) error {
	// On Windows another program can have the letter, and then all that follows names the one that takes its place.
	taken := a.vacant(c.Folder)
	if taken == nil {
		if now, err := config.Load(a.places); err == nil {
			c = now
		}
	}
	where := "in a browser window"
	if !signin.OnWindows() && !screen() {
		where = "with a browser on another computer"
	}
	a.banner()
	// Before anybody reads what the steps are.
	if err := a.prepare(); err != nil {
		if p := (*problem)(nil); errors.As(err, &p) && strings.HasPrefix(p.try, "sudo ") {
			// That is not the end of it.
			p.try += " && spoondrive"
		}
		return err
	}
	if p := (*problem)(nil); errors.As(taken, &p) {
		// Somebody who signs in and chooses first would hear only after that that nothing of it can be shown.
		if !signin.OnWindows() {
			p.try += " && spoondrive"
		}
		return p
	}
	a.say("")
	for i, what := range []string{where, "the libraries that you want", a.places.Short(c.Folder)} {
		sign, name := a.paint(dim, a.either("○", "-")), stages[i]
		if i == 0 {
			sign, name = a.paint(copper, a.either("●", ">")), a.paint(bold, name)
		}
		a.say("  %s %s%s%s", sign, name, strings.Repeat(" ", 10-len(stages[i])), a.paint(dim, a.fit(what, 14, 0)))
	}
	if _, ok := a.ask("\n  Press " + a.paint(copper, "Enter") + " to begin."); !ok {
		a.next("spoondrive")
		return nil
	}
	if err := a.login(nil); !errors.Is(err, context.Canceled) {
		return err
	}
	return &problem{code: failed, text: "stopped", try: "spoondrive"}
}

// choose lets somebody pick libraries until they have what they want: by their number in a list, by a
// part of the name, or by an address.
func (a *app) choose(all []config.Known) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	first, shown := len(c.On) == 0, slices.Clone(all)
	a.choosing, a.guided = true, first
	if a.stage(1); !first {
		a.say("")
	}
	if len(shown) > few {
		byUse(shown)
		shown = shown[:newest]
		which := "The %d that changed last, of %s."
		if !shown[0].Edited.IsZero() {
			which = "The %d that changed last, of %s. Those where you worked come first."
		}
		a.say("  %s", a.paint(dim, fmt.Sprintf(which+" A word finds the others.", newest, count(len(all)))))
		a.say("")
	}
	wanted := fmt.Sprintf("Which ones do you want in %s?", a.places.Short(c.Folder))
	enter := "press " + a.paint(copper, "Enter")
	if len(all) == 0 {
		// The search of SharePoint leaves some out, and there it is all that is known.
		a.say("  The search of SharePoint found no library. Any works by its address.")
		a.say("\n  %s", a.fit(a.paint(bold, wanted)+" Paste its address from the browser, and "+enter+".", 2, 0))
	} else {
		a.offer(shown, c)
		a.say("\n  %s\n", a.fit(a.paint(bold, wanted)+" Type it like this, and "+enter+":", 2, 0))
		a.examples(shown, all)
	}
	for {
		line, ok := a.ask(a.prompt("Your choice"))
		if !ok || line == "" || slices.Contains(enough, strings.ToLower(line)) {
			switch {
			case len(c.On) == 0:
				a.next("spoondrive")
			case !ok:
			case !first:
				if signin.OnWindows() || screen() {
					a.next("spoondrive open")
				}
			case !signin.OnWindows() && !screen():
				a.outlook(true)
			default:
				return a.finale(c)
			}
			return nil
		}
		want, found, err := a.meant(line, all, shown)
		if a.stopped() {
			return nil
		}
		var p *problem
		if errors.As(err, &p) && p.code != needLogin {
			a.not(p.text)
			continue
		}
		if err != nil {
			return a.expired(err)
		}
		if len(found) > 0 {
			if len(found) > few {
				byUse(found)
			}
			shown = found[:min(len(found), few)]
			these := fmt.Sprintf("%s have %q in their name.", count(len(found)), clean(line))
			if sharepoint.IsAddress(line) {
				these = fmt.Sprintf("That site has %s.", plural(len(found), "library", "libraries"))
			}
			a.say("\n  %s\n", a.fit(these+" Choose by these numbers now:", 2, 0))
			a.offer(shown, c)
			if more := len(found) - len(shown); more > 0 {
				a.say("  %s", a.paint(dim, a.fit(fmt.Sprintf("and %s more. Another word narrows it down.", count(more)), 2, 0)))
			}
			continue
		}
		if c, err = a.show(want); err != nil {
			return a.expired(err)
		}
		are := fmt.Sprintf("%s in %s now.", plural(len(c.On), "library is", "libraries are"), a.places.Short(c.Folder))
		a.say("\n  %s", a.fit(are+" Type more, or "+enter+" when you are done.", 2, 0))
	}
}

// byUse puts first what people work with now, and above all what they have changed themselves: most likely they want that here.
func byUse(all []config.Known) {
	slices.SortStableFunc(all, func(x, y config.Known) int {
		return cmp.Or(y.Edited.Compare(x.Edited), y.Changed.Compare(x.Changed))
	})
}

// finale is the last of the first steps.
func (a *app) finale(c config.Config) error {
	a.stage(2)
	if !a.agree(a.fit("  "+a.paint(bold, "Open "+a.places.Short(c.Folder)+" now?"), 2, 0), true) {
		if !a.stopped() {
			a.outlook(false)
		}
		return nil
	}
	err := a.open(nil)
	var p *problem
	if errors.As(err, &p) && strings.HasPrefix(p.try, "cd ") {
		// Everything is set up all the same. It only takes another way to look at it.
		a.say("\n  There is no file manager on this computer.")
		a.next(p.try)
		return nil
	}
	if err == nil {
		a.outlook(true)
	}
	return err
}

// enough are words for being done. A library that is called one of them has its number.
var enough = []string{"n", "no", "q", "quit", "exit", "done"}

// expired goes on with another sign-in if that is what an error asks for.
func (a *app) expired(err error) error {
	var p *problem
	if !errors.As(err, &p) || p.code != needLogin {
		return err
	}
	a.report(&problem{text: p.text})
	return a.again(strings.Fields(strings.TrimPrefix(p.try, "spoondrive login")))
}

// offer writes libraries with a number to choose them by.
func (a *app) offer(shown []config.Known, c config.Config) {
	columns, rows := a.rows(shown, c)
	for i := range rows {
		rows[i] = append([]cell{{fmt.Sprint(i + 1), copper}}, rows[i]...)
	}
	a.table(append([]column{{right: true}}, columns...), rows)
}

// meant finds what somebody typed: libraries to turn on, or some to choose from.
func (a *app) meant(line string, all, shown []config.Known) (want []config.Library, found []config.Known, err error) {
	if sharepoint.IsAddress(line) {
		l, err := a.resolve(line)
		if p := (*problem)(nil); errors.As(err, &p) && len(p.found) > 0 {
			return nil, p.found, nil
		}
		return []config.Library{l}, nil, err
	}
	picked, wrong := numbered(line, len(shown))
	if len(picked) > 0 {
		for _, i := range picked {
			want = append(want, shown[i].Library)
		}
		return want, nil, nil
	}
	if len(all) == 0 {
		return nil, nil, &problem{text: fmt.Sprintf("%q is not an address of SharePoint", line)}
	}
	// Digits are in many names, and nobody who types 9 at a list of 7 means one of those. A long number, such as a year, is
	// none of a list.
	missing := &problem{text: fmt.Sprintf("%s is not in the list, which goes from 1 to %d", wrong, len(shown))}
	if wrong != "" && !inNames.MatchString(line) {
		return nil, nil, missing
	}
	found = config.Match(all, line)
	if len(found) == 0 && wrong == "" && a.now().Sub(config.LoadFound(a.places).At) > fresh {
		// It may be new.
		now, err := a.known(true)
		if err != nil {
			return nil, nil, err
		}
		found = config.Match(now, line)
	}
	switch {
	case len(found) == 1:
		return []config.Library{found[0].Library}, nil, nil
	case len(found) > 1:
		return nil, found, nil
	case wrong != "":
		return nil, nil, missing
	}
	return nil, nil, &problem{text: fmt.Sprintf("no library has %q in its name. Its address from the browser works too", line)}
}

// numbered reads 2, or 1 3, or 1-3,5, and what people write in place of that. It returns places in a list of so many, and
// nothing if one of them is not in it. wrong is that one. Both are empty if it is not all numbers.
func numbered(line string, many int) (picked []int, wrong string) {
	line = unusual.Replace(line)
	if line = strings.Join(strings.Fields(line), " "); !onlyNumbers.MatchString(line) {
		return nil, ""
	}
	for _, m := range aNumber.FindAllStringSubmatch(line, -1) {
		// One with too many digits is too large in any case.
		from, err := strconv.Atoi(m[1])
		to := from
		if m[2] != "" && err == nil {
			to, err = strconv.Atoi(m[2])
		}
		if err != nil || from < 1 || to > many || from > to {
			return nil, strings.ReplaceAll(m[0], " ", "")
		}
		for i := from - 1; i < to; i++ {
			if !slices.Contains(picked, i) {
				picked = append(picked, i)
			}
		}
	}
	return picked, ""
}

var (
	// unusual are signs that a keyboard for Korean, Chinese or Japanese gives, and others with the same meaning.
	unusual = strings.NewReplacer("，", ",", "、", ",", ";", ",", "；", ",", "–", "-", "~", "-", "～", "-", "－", "-", "\u3000", " ",
		"０", "0", "１", "1", "２", "2", "３", "3", "４", "4", "５", "5", "６", "6", "７", "7", "８", "8", "９", "9")
	onlyNumbers = regexp.MustCompile(`^[0-9]+( ?- ?[0-9]+)?([ ,]+[0-9]+( ?- ?[0-9]+)?)*[ ,]*$`)
	inNames     = regexp.MustCompile(`^[0-9]{4,}$`)
	aNumber     = regexp.MustCompile(`([0-9]+)(?: ?- ?([0-9]+))?`)
)
