package cli

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/text"
	"github.com/kanggu12/spoondrive/internal/version"
)

// asking puts the words and options of a command into a question to the drive. names are its options and what the
// drive calls them.
func (a *app) asking(command string, words []string, names map[string]string) (url.Values, error) {
	q := url.Values{}
	if len(words) > 0 {
		q.Set("words", strings.Join(words, " "))
	}
	for option, name := range names {
		if !a.has(option) {
			continue
		}
		// An empty one is a variable that nobody set, and without it the answer is about something else.
		if strings.TrimSpace(a.flags[option]) == "" {
			return nil, &problem{code: misused, text: dashed(flag{name: option}) + " is empty", try: "spoondrive help " + command}
		}
		if name == "limit" || name == "offset" || name == "wait_seconds" {
			if _, err := strconv.ParseUint(a.flags[option], 10, 31); err != nil {
				return nil, &problem{code: misused, text: fmt.Sprintf("%q is not a number", a.flags[option]), try: "spoondrive help " + command}
			}
		}
		q.Set(name, a.flags[option])
		if name == "in" {
			q.Set(name, a.place(a.flags[option]))
		}
	}
	return q, nil
}

// place is what somebody calls a folder or a file, for the drive. It does not know in which folder the shell is.
func (a *app) place(name string) string {
	c, err := config.Load(a.places)
	if err != nil || sharepoint.IsAddress(name) {
		return name
	}
	return a.inside(c, name)
}

// answered turns what the drive said into a problem that says what helps.
func (a *app) answered(command string, err error) error {
	var r *service.Refusal
	switch {
	case err == nil:
		return nil
	case errors.Is(err, service.ErrDown):
		if c, err := config.Load(a.places); err == nil && len(c.Accounts) == 0 {
			return &problem{code: needLogin, text: "nobody is signed in", try: "spoondrive login"}
		}
		return wrong("spoondrive up", "the drive is down")
	case errors.Is(err, drive.ErrSignedOut):
		if c, err := config.Load(a.places); err == nil {
			if len(c.Accounts) == 0 {
				return &problem{code: needLogin, text: "nobody is signed in", try: "spoondrive login"}
			}
			if host := a.signedOutOf(c); host != "" {
				return a.signedOut(host)
			}
		}
		return &problem{code: needLogin, text: "signed out", try: "spoondrive login"}
	case errors.Is(err, drive.ErrOffline):
		if st, no := a.client.Status(); no == nil {
			for _, one := range st.Accounts {
				if one.State == service.Resting {
					// There is nothing wrong with the server, and it says itself when it can be asked again.
					return errors.Join(err, &sharepoint.Pause{For: time.Duration(one.Wait) * time.Second})
				}
			}
		}
		return err
	case errors.As(err, &r):
		p := &problem{code: failed, text: r.Text, more: r.More, try: r.Try}
		if st, err := a.client.Status(); r.Kind == "usage" && strings.HasPrefix(r.Text, "there is no ") && strings.Contains(r.Text, " /api/") && err == nil && st.Older() {
			// An update was installed, and what runs knows nothing of this command yet.
			return wrong("spoondrive up", "version %s of the drive still runs, and %s is installed", st.Version, version.Version)
		}
		switch r.Kind {
		case "usage":
			p.code, p.try = misused, "spoondrive help "+command
		case "sign-in":
			p.code = needLogin
		}
		return p
	}
	return err
}

// patience is how long somebody at a terminal waits to hear whether a library changed. After that they get what was
// there before, and the time when it was.
const patience = 20 * time.Second

// askDrive asks the drive about files. While it is still reading the names in a library, somebody at a terminal sees how
// far it is.
func (a *app) askDrive(at string, q url.Values, into any, gaps func() []service.Gap) error {
	if !a.live || a.alone || at == "folder" {
		return a.answered("find", a.client.Ask(a.ctx, at, q, into))
	}
	defer a.arrived()
	began, most := time.Now(), 10*time.Minute
	if n, err := strconv.Atoi(q.Get("wait_seconds")); err == nil {
		most = min(most, time.Duration(n)*time.Second)
	}
	for {
		left := most - time.Since(began)
		q.Set("wait_seconds", strconv.Itoa(int(min(max(left, 0)+time.Second-1, time.Second)/time.Second)))
		if err := a.client.Ask(a.ctx, at, q, into); err != nil {
			return a.answered("find", err)
		}
		done, of, first, pending := 0, 0, false, false
		for _, g := range gaps() {
			pending = pending || g.Pending()
			if g.Why == service.Unfinished {
				done, of, first = done+g.Done, of+g.Of, true
			}
		}
		if took := time.Since(began); !pending || took >= most || !first && took >= patience {
			return nil
		}
		said := "looking whether they changed"
		switch {
		case of > 0:
			said = fmt.Sprintf("%s of %s, for the first time", count(done), count(of))
		case first:
			said = "reading them for the first time"
		}
		a.wait("Names", said)
	}
}

// missing says which libraries an answer does not have everything of.
func (a *app) missing(gaps []service.Gap) {
	for _, g := range gaps {
		text := g.Library + ": " + g.Why
		if g.Of > 0 {
			text += fmt.Sprintf(", %s of %s", count(g.Done), count(g.Of))
		}
		if !g.AsOf.IsZero() {
			text += ". This is how it was " + a.when(g.AsOf)
		}
		if a.live {
			a.say("%s", a.paint(yellow, a.fit(clean(text), 0, 0)))
		} else if !a.has("json") {
			// Not among the files: a program reads those.
			fmt.Fprintln(a.err, clean(text))
		}
	}
}

// when is a day as it stands in a sentence.
func (a *app) when(t time.Time) string {
	if day := a.day(t); strings.HasPrefix(day, "today ") {
		return "at " + strings.TrimPrefix(day, "today ")
	} else if day == "yesterday" {
		return day
	} else {
		return "on " + day
	}
}

func (a *app) find(words []string) error {
	names := map[string]string{"in": "in", "type": "types", "newer": "newer", "older": "older", "larger": "larger", "smaller": "smaller", "wait": "wait_seconds"}
	switch {
	case a.has("here"):
		for _, f := range []string{"type", "newer", "older", "larger", "smaller", "sort", "count-by", "wait"} {
			if a.has(f) {
				return &problem{code: misused, text: "--here lists a folder, and --" + f + " does not go with it", try: "spoondrive help find"}
			}
		}
		if len(words) > 0 {
			return &problem{code: misused, text: "--here lists a folder, and words do not go with it", try: "spoondrive find --here --in " + quoted(cmp.Or(a.flags["in"], strings.Join(words, " ")))}
		}
		names = map[string]string{"in": "in", "n": "limit", "offset": "offset"}
		if c, err := config.Load(a.places); err == nil && !a.has("in") {
			if at := a.below(c); at != "" {
				a.flags["in"] = at
			}
		}
	case a.has("count-by"):
		for _, f := range []string{"sort", "n", "offset"} {
			if a.has(f) {
				return &problem{code: misused, text: dashed(flag{name: f}) + " does not go with --count-by", try: "spoondrive help find"}
			}
		}
		return a.counted(words, names)
	default:
		names["sort"], names["n"], names["offset"] = "sort", "limit", "offset"
	}
	q, err := a.asking("find", words, names)
	if err != nil {
		return err
	}
	at := "files"
	if a.has("here") {
		at = "folder"
	}
	var got service.Files
	if err := a.askDrive(at, q, &got, func() []service.Gap { return got.Gaps }); err != nil {
		return err
	}
	a.answer = got
	var rows [][]cell
	// Most files are only on SharePoint, and that is nothing to say of each.
	some := slices.ContainsFunc(got.Files, func(f service.File) bool { return f.State != "" && f.State != drive.Online })
	for _, f := range got.Files {
		size := ""
		if f.Type == "folder" {
			f.Path += "/"
		} else {
			size = bytes(f.Size)
		}
		row := []cell{{size, plain}, {a.day(f.Modified), plain}, {f.Path, plain}}
		if some {
			row = slices.Insert(row, 2, stands(f.State))
		}
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		columns := []column{{title: "SIZE", right: true}, {title: "CHANGED"}, {title: "FILE"}}
		if some {
			columns = slices.Insert(columns, 2, column{title: "STATE"})
		}
		a.table(columns, rows)
	}
	a.ending(got, 5000)
	return nil
}

// ending says how much of an answer is not there. most is how many files one can have.
func (a *app) ending(got service.Files, most int) {
	a.missing(got.Gaps)
	switch {
	case got.Total == 0 && !slices.ContainsFunc(got.Gaps, func(g service.Gap) bool { return g.AsOf.IsZero() }):
		// Also when the names are old ones, but not when there are none.
		a.say("Nothing fits.")
	case got.Total > 0 && got.Offset >= got.Total:
		a.say("Only %s fit.", count(got.Total))
	case got.Next > 0:
		more := fmt.Sprintf("--offset %d", got.Next)
		if n := len(got.Files); got.Offset == 0 && n < most {
			more = fmt.Sprintf("-n %d", min(most, max(500, 2*n)))
		}
		said := fmt.Sprintf("%s of %s. More with %s", count(got.Next), count(got.Total), more)
		if a.live {
			a.say("\n%s", a.paint(dim, said))
		} else if !a.has("json") {
			// Not among the files: a program reads those.
			fmt.Fprintln(a.err, said)
		}
	}
}

// patiently does something that waits for SharePoint as long as it takes, and says so at a terminal when that is the reason.
func (a *app) patiently(what, doing string, do func() error) error {
	a.wait(what, doing)
	if !a.live || a.alone {
		return do()
	}
	stop, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Second):
			}
			now := doing
			if st, err := a.client.Status(); err == nil {
				for _, one := range st.Accounts {
					switch one.State {
					case service.Resting:
						now = fmt.Sprintf("%s asked for a pause. This goes on in %d s", bare(one.Host), one.Wait)
					case service.Offline:
						now = bare(one.Host) + " does not answer. This goes on when it does"
					}
				}
			}
			a.wait(what, now)
		}
	}()
	err := do()
	close(stop)
	// Nobody else writes to the terminal from here on.
	<-over
	return err
}

// arrived takes away the line that somebody saw while they waited.
func (a *app) arrived() {
	if a.ui.open {
		fmt.Fprint(a.ui.out, "\r\x1b[K")
		a.ui.open = false
	}
}

// counted answers how many files there are.
func (a *app) counted(words []string, names map[string]string) error {
	names["count-by"] = "by"
	q, err := a.asking("find", words, names)
	if err != nil {
		return err
	}
	var got service.Counts
	if err := a.askDrive("count", q, &got, func() []service.Gap { return got.Gaps }); err != nil {
		return err
	}
	a.answer = got
	var rows [][]cell
	for _, g := range got.Groups {
		rows = append(rows, []cell{{cmp.Or(g.Name, "none"), plain}, {count(g.Files), plain}, {bytes(g.Bytes), plain}})
	}
	if len(rows) > 0 {
		a.table([]column{{title: strings.ToUpper(a.flags["count-by"]), shrink: true}, {title: "FILES", right: true}, {title: "SIZE", right: true}}, rows)
	}
	if got.More > 0 {
		a.say("%s", a.paint(dim, "and "+count(got.More)+" more"))
	}
	a.missing(got.Gaps)
	if a.flags["count-by"] == "folder" {
		// The rows are folders too, and these would be all that are in them.
		a.say("%s, %s", plural(got.Files, "file", "files"), bytes(got.Bytes))
		return nil
	}
	a.say("%s, %s, in %s", plural(got.Files, "file", "files"), bytes(got.Bytes), plural(got.Folders, "folder", "folders"))
	return nil
}

// contents finds files by what is in them.
func (a *app) contents(words []string) error {
	if strings.TrimSpace(strings.Join(words, " ")) == "" {
		return &problem{code: misused, text: "search needs words", try: "spoondrive help search"}
	}
	q, err := a.asking("search", words, map[string]string{"in": "in", "type": "types", "n": "limit", "offset": "offset"})
	if err != nil {
		return err
	}
	var got service.Files
	a.wait("Search", "asking SharePoint")
	err = a.answered("search", a.client.Ask(a.ctx, "search", q, &got))
	a.arrived()
	if err != nil {
		return err
	}
	a.answer = got
	for i, f := range got.Files {
		if i > 0 {
			a.say("")
		}
		a.say("%s  %s", a.paint(bold, clean(f.Path)), a.paint(dim, bytes(f.Size)+", "+a.day(f.Modified)))
		if f.Summary != "" {
			// SharePoint leaves something out at both ends, and a terminal with ASCII alone shows that sign as three wrong ones.
			some := strings.ReplaceAll(clean(f.Summary), "…", a.either("…", "..."))
			a.say("  %s", a.marked(a.wrap(some, 2), words))
		}
	}
	a.ending(got, 500)
	return nil
}

// marked colours the words in a text.
func (a *app) marked(text string, words []string) string {
	var all []string
	for _, w := range strings.FieldsFunc(strings.Join(words, " "), func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"()*:`, r) }) {
		// These three stand between words, and are not looked for.
		if w != "OR" && w != "AND" && w != "NOT" {
			all = append(all, regexp.QuoteMeta(w))
		}
	}
	if !a.colour || len(all) == 0 {
		return text
	}
	return regexp.MustCompile("(?i)"+strings.Join(all, "|")).ReplaceAllStringFunc(text, func(w string) string { return a.paint(copper, w) })
}

// part is what there is to say of a document that was not read whole.
const part = "This is not all of the text in the document. It is too long, or a part of it could not be read."

func (a *app) read(words []string) error {
	path := strings.Join(words, " ")
	if strings.TrimSpace(path) == "" {
		return &problem{code: misused, text: "read needs a file", try: "spoondrive find"}
	}
	q, err := a.asking("read", nil, map[string]string{"about": "about", "n": "limit", "offset": "offset"})
	if err != nil {
		return err
	}
	q.Set("path", a.place(path))
	if !q.Has("limit") && !a.has("about") {
		q.Set("limit", strconv.Itoa(text.Most+1<<20))
	}
	var got service.Text
	err = a.answered("read", a.patiently("Text", "taking it out of the document", func() error { return a.client.Ask(a.ctx, "text", q, &got) }))
	a.arrived()
	if err != nil {
		return err
	}
	a.answer = got
	show := func(s string) {
		if a.live {
			// A document comes from other people, and could give orders to the terminal.
			s = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\n' && r != '\t' || turns(r) {
					return -1
				}
				return r
			}, s)
		}
		fmt.Fprint(a.out, s)
		if !strings.HasSuffix(s, "\n") {
			fmt.Fprintln(a.out)
		}
	}
	if a.has("about") {
		for i, p := range got.Passages {
			if i > 0 {
				a.say("")
			}
			a.say("%s", a.paint(dim, fmt.Sprintf("--- from byte %s of %s ---", count(p.Offset), count(got.Length))))
			show(p.Text)
		}
		if got.Cut {
			a.note("%s", part)
		}
		if len(got.Passages) == 0 && !a.has("json") {
			return wrong("spoondrive read "+quoted(path), "nothing in it is about %q", a.flags["about"])
		}
		return nil
	}
	if got.Text != "" {
		show(got.Text)
	}
	switch {
	case got.Next > 0 && !a.has("json"):
		a.note("%s of %s bytes. More with --offset %d", count(got.Next), count(got.Length), got.Next)
	case got.Cut && got.Next == 0:
		a.note("%s", part)
	}
	return nil
}

// stands is the state of a file in a list.
func stands(state string) cell {
	switch state {
	case drive.Online:
		return cell{}
	case drive.Waiting:
		return cell{"waits", plain}
	case drive.Sending:
		return cell{state, green}
	case drive.Refused:
		return cell{"not sent", red}
	}
	return cell{state, plain}
}
