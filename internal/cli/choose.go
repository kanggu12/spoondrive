package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/version"
)

// newest is how many libraries are offered when there are too many to show them all.
const newest = 10

// welcome takes somebody through everything that is needed before the first file opens. It begins
// where they left off, so it can be stopped and started again at any point.
func (a *app) welcome(c config.Config) error {
	where := "in a browser window"
	if !signin.OnWSL() && !screen() {
		where = "with a browser on another computer"
	}
	a.say("%s  SharePoint as a folder, signed in through your browser", a.paint(bold, "spoondrive "+version.Version))
	a.say("")
	for i, step := range [][2]string{{"Sign in", where}, {"Choose", "which libraries you want"}, {"Open them", "in " + a.places.Short(c.Folder)}} {
		a.say("  %s  %-11s%s", a.paint(dim, fmt.Sprint(i+1)), step[0], a.paint(dim, step[1]))
	}
	a.say("")
	if _, ok := a.ask("Press Enter to begin."); !ok {
		a.next("spoondrive")
		return nil
	}
	a.say("")
	return a.login(nil)
}

// prepare sees to what the drive needs before anybody signs in for nothing.
func (a *app) prepare() error {
	if !a.asks() || a.abroad() || fusermount() != "" || os.Geteuid() == 0 {
		return nil
	}
	how := install("fuse3")
	missing := wrong(how, "the drive needs the package fuse3")
	if _, err := exec.LookPath("sudo"); err != nil || !strings.HasPrefix(how, "sudo ") {
		return missing
	}
	a.say("The drive needs one more package:\n\n  %s\n", how)
	if !a.agree("Install it now?", true) {
		return missing
	}
	c := exec.CommandContext(a.ctx, "sh", "-c", how)
	c.Stdin, c.Stdout, c.Stderr = a.stdin, a.out, a.err
	if err := c.Run(); err != nil || fusermount() == "" {
		return missing
	}
	a.say("")
	return nil
}

// choose lets somebody pick libraries until they have what they want: by their number in a list, by a
// part of the name, or by an address.
func (a *app) choose(all []config.Known) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	first, shown := len(c.On) == 0, slices.Clone(all)
	a.say("")
	if len(shown) > few {
		// What people work with now is most likely what they want here.
		slices.SortStableFunc(shown, func(x, y config.Known) int { return y.Changed.Compare(x.Changed) })
		shown = shown[:newest]
		a.say("  %s", a.paint(dim, fmt.Sprintf("The %d that changed last. A word finds the others.", newest)))
		a.say("")
	}
	question := fmt.Sprintf("\nWhat do you want in %s? Type numbers, or part of a name.", a.places.Short(c.Folder))
	if len(all) == 0 {
		// The search of SharePoint leaves some out, and there it is all that is known.
		a.say("  The search of SharePoint found no library. Any works by its address.")
		question = fmt.Sprintf("\nWhat do you want in %s? Paste its address from the browser.", a.places.Short(c.Folder))
	} else {
		a.offer(shown, c)
	}
	for {
		if question != "" {
			a.say("%s", question)
		}
		question = ""
		line, ok := a.ask(">")
		if !ok || line == "" || slices.Contains(enough, strings.ToLower(line)) {
			switch {
			case len(c.On) == 0:
				a.next("spoondrive")
			case !ok || !signin.OnWSL() && !screen():
			case first && a.agree("\nOpen the folder now?", true):
				err := a.open(nil)
				var p *problem
				if errors.As(err, &p) && strings.HasPrefix(p.try, "cd ") {
					// Everything is set up all the same. It only takes another way to look at it.
					a.say("There is no file manager on this computer.")
					a.next(p.try)
					return nil
				}
				return err
			default:
				a.next("spoondrive open")
			}
			return nil
		}
		want, found, err := a.meant(line, all, shown)
		if a.stopped() {
			return nil
		}
		var p *problem
		if errors.As(err, &p) && p.code != needLogin {
			a.report(&problem{text: p.text, more: p.more})
			continue
		}
		if err != nil {
			return a.expired(err)
		}
		if len(found) > 0 {
			shown = found[:min(len(found), few)]
			a.say("")
			a.offer(shown, c)
			if more := len(found) - len(shown); more > 0 {
				a.say("  %s", a.paint(dim, fmt.Sprintf("and %s more. Another word narrows it down.", count(more))))
			}
			a.say("")
			continue
		}
		if c, err = a.show(want); err != nil {
			return a.expired(err)
		}
		question = "\nMore? Press Enter when you are done."
	}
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
		rows[i] = append([]cell{{fmt.Sprint(i + 1), dim}}, rows[i]...)
	}
	a.table(append([]column{{right: true}}, columns...), rows)
}

// meant finds what somebody typed: libraries to turn on, or some to choose from.
func (a *app) meant(line string, all, shown []config.Known) (want []config.Library, found []config.Known, err error) {
	if sharepoint.IsAddress(line) {
		l, err := a.resolve(line)
		return []config.Library{l}, nil, err
	}
	picked, numbers := numbered(line, len(shown))
	if len(picked) > 0 {
		for _, i := range picked {
			want = append(want, shown[i].Library)
		}
		return want, nil, nil
	}
	if len(all) == 0 {
		return nil, nil, &problem{text: fmt.Sprintf("%q is not an address of SharePoint", line)}
	}
	switch found = config.Match(all, line); {
	case len(found) == 1:
		return []config.Library{found[0].Library}, nil, nil
	case len(found) > 1:
		return nil, found, nil
	case numbers:
		return nil, nil, &problem{text: fmt.Sprintf("the list goes from 1 to %d", len(shown))}
	}
	return nil, nil, &problem{text: fmt.Sprintf("no library has %q in its name. Its address from the browser works too", line)}
}

// numbered reads 2, or 1 3, or 1-3,5. It returns places in a list of so many, and nothing if one of them
// is not in it. numbers is whether it was all numbers.
func numbered(line string, many int) (picked []int, numbers bool) {
	for _, part := range strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == ',' }) {
		first, last, ranged := strings.Cut(part, "-")
		from, err := strconv.Atoi(first)
		if err != nil {
			return nil, false
		}
		to := from
		if ranged {
			if to, err = strconv.Atoi(last); err != nil {
				return nil, false
			}
		}
		if from < 1 || to > many || from > to {
			return nil, true
		}
		for i := from - 1; i < to; i++ {
			if !slices.Contains(picked, i) {
				picked = append(picked, i)
			}
		}
	}
	return picked, true
}
