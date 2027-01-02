package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
)

const (
	// current is how old the list of libraries may be before SharePoint is asked again. Nobody waits for a new one more than once a
	// day, and a name that is not in it is looked for in a new one.
	current = 24 * time.Hour
	// fresh is how old it may be to say that there is no library of some name.
	fresh = time.Minute
)

// known returns the libraries of all accounts. An old list is asked for again, or any with again.
func (a *app) known(again bool) ([]config.Known, error) {
	c, err := config.Load(a.places)
	if err != nil {
		return nil, err
	}
	if len(c.Accounts) == 0 {
		return nil, &problem{code: needLogin, text: "nobody is signed in", try: "spoondrive login"}
	}
	have := config.LoadFound(a.places)
	// Somebody who signed in through an address of a library has not been asked for the others yet.
	unasked := slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return !slices.Contains(have.Asked, one.Host) })
	if !again && len(have.Libraries) > 0 && !unasked && a.now().Sub(have.At) < current {
		return asInFolder(have.Libraries, c.On), nil
	}
	a.wait("Libraries", "asking SharePoint")
	var problems []error
	for _, one := range c.Accounts {
		if _, err := a.search(one.Host); err != nil {
			problems = append(problems, err)
		}
	}
	a.erase()
	have = config.LoadFound(a.places)
	have.Libraries = asInFolder(have.Libraries, c.On)
	if len(problems) == 0 {
		return have.Libraries, nil
	}
	if len(have.Libraries) == 0 {
		return nil, problems[0]
	}
	// An old list is better than none, as long as it says that it is old.
	why := upper(oneLine(problems[0]))
	if errors.Is(problems[0], drive.ErrOffline) {
		why = upper(away("", problems[0]))
	}
	a.note("%s. This is the list from %s.", why, a.day(have.At))
	var p *problem
	if errors.As(problems[0], &p) && p.try != "" && !a.has("json") {
		a.try("Try:", p.try)
		fmt.Fprintln(a.err)
	}
	return have.Libraries, nil
}

// asInFolder gives the libraries that are on the names that they have in the folder. The site can have another one since.
func asInFolder(all []config.Known, on []config.Library) []config.Known {
	for i, k := range all {
		if at := slices.IndexFunc(on, func(o config.Library) bool { return o.ID() == k.ID() }); at >= 0 {
			all[i].Name = on[at].Name
		}
	}
	return all
}

// oneLine is the first line of an error.
func oneLine(err error) string {
	line, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	return clean(line)
}

// because is why a file or a folder cannot be used, without the names that say it once more.
func because(err error) string {
	var at *os.PathError
	if errors.As(err, &at) {
		return at.Err.Error()
	}
	return oneLine(err)
}

// erase takes away the line about what is going on.
func (a *app) erase() {
	if a.ui.open {
		fmt.Fprint(a.out, "\r\x1b[K")
		a.ui.open = false
	}
}

// note writes something beside the answer, where a program that reads the answer does not see it. With
// --json it comes at the end.
func (a *app) note(format string, args ...any) {
	a.finish()
	text := fmt.Sprintf(format, args...)
	if a.has("json") {
		if !slices.Contains(a.notes, text) {
			a.notes = append(a.notes, text)
		}
		return
	}
	fmt.Fprintf(a.err, "%s\n", a.mark(yellow, a.fit(text, 0, 0)))
}

// placed is a library with its path on this computer.
type placed struct {
	config.Library
	Folder string `json:"folder"`
}

func inFolder(folder string, all []config.Library) []placed {
	out := make([]placed, 0, len(all))
	for _, l := range all {
		out = append(out, placed{l, filepath.Join(folder, l.Name)})
	}
	return out
}

func (a *app) ls(words []string) error {
	all, err := a.known(a.has("refresh"))
	if err != nil {
		return err
	}
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	// The search brings no folder that is on by its own address. A library that it does not bring can be one that only somebody else may open.
	withAll := func(all []config.Known) []config.Known {
		for _, l := range c.On {
			if l.Single() && !slices.ContainsFunc(all, func(k config.Known) bool { return k.ID() == l.ID() }) {
				all = append(all, config.Known{Library: l})
			}
		}
		return all
	}
	all = withAll(all)
	total := len(all)
	if len(words) > 0 {
		some := containing(all, words)
		if len(some) == 0 && !a.has("refresh") && a.now().Sub(config.LoadFound(a.places).At) > fresh {
			// It may be new.
			if all, err = a.known(true); err != nil {
				return err
			}
			all = withAll(all)
			total, some = len(all), containing(all, words)
		}
		all = some
	}
	type one struct {
		config.Known
		On bool `json:"on"`
	}
	out := make([]one, 0, len(all))
	for _, k := range all {
		out = append(out, one{k, isOn(c, k.Library)})
	}
	a.answer = out
	// For a program, no library is an answer as well.
	if len(all) == 0 && a.has("json") {
		return nil
	}
	if len(all) == 0 {
		if total == 0 {
			return wrong("spoondrive on 'https://...'", "the search found no library. Any works by its address from the browser")
		}
		return wrong("spoondrive on 'https://...'", "no library has %q in its name. Any works by its address from the browser", strings.Join(words, " "))
	}
	if st, err := a.client.Status(); len(c.On) > 0 && err == nil {
		a.barred = map[string]string{}
		for _, l := range c.On {
			for _, one := range st.Libraries {
				if one.Name == l.Name && (one.State == service.NoAccess || one.State == service.NotThere) {
					a.barred[l.ID()] = one.State
				}
			}
		}
	}
	a.list(all, c)
	if at := config.LoadFound(a.places).At; a.live && a.now().Sub(at) > time.Hour {
		a.say("\n%s", a.typed(dim, a.fit("This is the list from "+a.day(at)+". spoondrive ls --refresh gets a new one.", 0, 0)))
	}
	switch {
	case !a.live:
	case len(words) == 0 && len(all) > few:
		a.findNext()
	case len(c.On) == 0:
		a.next("spoondrive on NAME")
	}
	return nil
}

// containing returns the libraries that have all words in their names.
func containing(all []config.Known, words []string) (some []config.Known) {
	for _, k := range all {
		if !slices.ContainsFunc(strings.Fields(strings.Join(words, " ")), func(w string) bool {
			return !strings.Contains(strings.ToLower(k.Name), strings.ToLower(w))
		}) {
			some = append(some, k)
		}
	}
	return some
}

func isOn(c config.Config, l config.Library) bool {
	return slices.ContainsFunc(c.On, func(o config.Library) bool { return o.ID() == l.ID() })
}

// list writes libraries as a table.
func (a *app) list(all []config.Known, c config.Config) { a.table(a.rows(all, c)) }

// rows are libraries as a table has them.
func (a *app) rows(all []config.Known, c config.Config) (columns []column, rows [][]cell) {
	for _, k := range all {
		state := cell{}
		if isOn(c, k.Library) {
			state = cell{"on", green}
			if why := a.barred[k.ID()]; why != "" {
				state = cell{why, colours[why]}
			}
		}
		rows = append(rows, []cell{{k.Name, plain}, {a.day(k.Changed), plain}, state})
	}
	return []column{{title: "LIBRARY", shrink: true}, {title: "CHANGED", drop: 1}, {title: "STATE"}}, rows
}

func (u *ui) json(v any) error {
	var text strings.Builder
	e := json.NewEncoder(&text)
	e.SetIndent("", "  ")
	// Names have '&' in them, and this is not for a web page.
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return err
	}
	// JSON allows these as they are, and a terminal can take them for commands.
	safe := strings.Builder{}
	for _, r := range text.String() {
		if r >= 0x7f && r < 0xa0 {
			fmt.Fprintf(&safe, "\\u%04x", r)
		} else {
			safe.WriteRune(r)
		}
	}
	_, err := io.WriteString(u.out, safe.String())
	return err
}

// filled makes sure that every name has something in it. An empty one is mostly a variable that
// a script did not set, and it must not be taken for all of them.
func filled(command string, words []string) error {
	// Where the names are that this command takes.
	try := "spoondrive ls"
	if command == "off" {
		try = "spoondrive status"
	}
	if len(words) == 0 {
		return &problem{code: misused, text: command + " needs the name of a library", try: try}
	}
	for _, w := range words {
		if strings.Trim(w, " /\t\n") == "" {
			return &problem{code: misused, text: "a library name is empty", try: try}
		}
	}
	return nil
}

// asOne puts words together that are one name without its quotes, as in: on Human Resources. By
// themselves, such words could also fit libraries that nobody meant.
func (a *app) asOne(all []config.Known, words []string) []string {
	joined := strings.Join(words, " ")
	// A program has a list, and no spaces to forget the quotes for.
	if a.alone || len(words) < 2 || slices.ContainsFunc(words, sharepoint.IsAddress) {
		return words
	}
	switch found := len(config.Match(all, joined)); {
	case found == 0:
		return words
	case found > 1 && !slices.ContainsFunc(words, func(w string) bool { return len(config.Match(all, w)) != 1 }):
		return words
	}
	return []string{joined}
}

func (a *app) on(words []string) error {
	if len(words) == 0 && a.asks() {
		all, err := a.known(false)
		if err != nil {
			return err
		}
		return a.choose(all)
	}
	if err := filled("on", words); err != nil {
		return err
	}
	if len(words) > 1 {
		words = a.asOne(config.LoadFound(a.places).Libraries, words)
	}
	// All names first: one that is wrong then leaves everything as it was.
	var want []config.Library
	for _, w := range words {
		l, err := a.resolve(w)
		if err != nil {
			return err
		}
		if !slices.Contains(want, l) {
			want = append(want, l)
		}
	}
	c, err := a.show(want)
	if err != nil {
		return err
	}
	// The first time, this is the last step.
	if a.live && len(c.On) == len(want) && (signin.OnWindows() || screen()) {
		a.next("spoondrive open")
	}
	return nil
}

// show turns libraries on, and says where they are.
func (a *app) show(want []config.Library) (config.Config, error) {
	c, err := a.put(want, false)
	if err != nil {
		return c, err
	}
	st, err := a.client.Wanted()
	if err == nil {
		st, err = a.client.Reload()
	}
	if errors.Is(err, service.ErrDown) {
		if st, err = a.start(); err == nil {
			// The start can choose another letter, when somebody else has this one.
			if now, err := config.Load(a.places); err == nil {
				c = now
			}
		}
	}
	if err != nil {
		// It is noted, and only the drive is missing.
		p := &problem{code: failed, text: err.Error(), try: "spoondrive doctor"}
		errors.As(err, &p)
		p.text = want[0].Name + " is on, but " + p.text
		return c, p
	}
	a.answer = inFolder(c.Folder, want)
	var names, at []string
	for _, l := range want {
		names, at = append(names, l.Name), append(at, a.places.Short(filepath.Join(c.Folder, l.Name)))
	}
	if a.choosing {
		a.added(names, at)
	} else {
		for i := range names {
			a.isOn(names[i], at[i])
		}
	}
	for _, l := range want {
		if also := twice(c, l); also != "" {
			a.say("  %s", a.paint(dim, a.fit(also, 2, 0)))
		}
	}
	for _, one := range st.Accounts {
		if one.State == service.SignedOut && slices.ContainsFunc(want, func(l config.Library) bool { return l.Host == one.Host }) {
			return c, a.signedOut(one.Host)
		}
	}
	return c, nil
}

// twice says that a library or folder is a part of another one that is on, or has one in it. Each has settings of its own, and find has
// the files of both.
func twice(c config.Config, l config.Library) string {
	in := func(a, b config.Library) bool {
		return strings.HasPrefix(strings.ToLower(a.Root)+"/", strings.ToLower(b.Root)+"/")
	}
	for _, o := range c.On {
		switch {
		case o.Host != l.Host || o.ID() == l.ID():
		case in(l, o):
			return l.Name + " is also in " + o.Name + ", which is on."
		case in(o, l):
			return o.Name + ", which is on, is also in " + l.Name + "."
		}
	}
	return ""
}

// put notes libraries as on, and with only also all others as off. Those that were on already keep
// the names that they have in the folder, and want has these after it.
func (a *app) put(want []config.Library, only bool) (config.Config, error) {
	return config.Change(a.places, func(c *config.Config) error {
		if only {
			c.On = slices.DeleteFunc(c.On, func(o config.Library) bool {
				return !slices.ContainsFunc(want, func(l config.Library) bool { return l.ID() == o.ID() })
			})
		}
		for i, l := range want {
			if at := slices.IndexFunc(c.On, func(o config.Library) bool { return o.ID() == l.ID() }); at >= 0 {
				want[i] = c.On[at]
				continue
			}
			// The folder can have a name only once.
			for n := 2; slices.ContainsFunc(c.On, func(o config.Library) bool { return strings.EqualFold(o.Name, l.Name) }); n++ {
				l.Name = fmt.Sprintf("%s (%d)", want[i].Name, n)
			}
			want[i] = l
			c.On = append(c.On, l)
		}
		slices.SortFunc(c.On, func(x, y config.Library) int {
			return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
		})
		return nil
	})
}

// possible finds what is most often in the way of the drive before it starts, and says what helps.
func (a *app) possible() error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	return a.vacant(c.Folder)
}

// start brings the drive up.
func (a *app) start() (service.Status, error) {
	if err := seen(); err != nil {
		return service.Status{}, err
	}
	if err := a.possible(); err != nil {
		return service.Status{}, err
	}
	a.wait("Drive", "starting")
	defer a.erase()
	st, err := service.Start(a.places)
	if err != nil {
		return st, wrong("spoondrive doctor", "the drive did not start: %v", oneLine(err))
	}
	return st, nil
}

// resolve finds the one library that a name or an address means.
func (a *app) resolve(word string) (config.Library, error) {
	if sharepoint.IsAddress(word) {
		return a.address(sharepoint.Full(word))
	}
	// The list on this disk will do when it has the answer, however old it is.
	if found := config.Match(config.LoadFound(a.places).Libraries, word); len(found) == 1 {
		return found[0].Library, nil
	}
	all, err := a.known(false)
	if err != nil {
		return config.Library{}, err
	}
	found := config.Match(all, word)
	if len(found) == 0 && a.now().Sub(config.LoadFound(a.places).At) > fresh {
		// It may be new.
		if all, err = a.known(true); err != nil {
			return config.Library{}, err
		}
		found = config.Match(all, word)
	}
	return one(word, found, "on")
}

// one returns the only library of some, or says which there are.
func one(word string, found []config.Known, command string) (config.Library, error) {
	switch len(found) {
	case 0:
		p := &problem{code: failed, text: fmt.Sprintf("no library is called %q", word), try: "spoondrive ls"}
		if command == "on" {
			p.more = []string{"Its address from the browser works too: spoondrive on 'https://...'"}
		}
		return config.Library{}, p
	case 1:
		return found[0].Library, nil
	}
	p := &problem{code: failed, text: fmt.Sprintf("%d libraries match %q", len(found), word), try: "spoondrive " + command + " " + quoted(found[0].Name)}
	for i, k := range found {
		if i == 10 {
			p.more = append(p.more, fmt.Sprintf("and %d more", len(found)-i))
			// One of so many would be a guess.
			if command == "on" {
				p.try = "spoondrive ls " + quoted(word)
			}
			break
		}
		p.more = append(p.more, k.Name)
	}
	return config.Library{}, p
}

// address finds the library that an address from the browser leads to. When nobody is signed in
// to its server, this is the moment for it.
func (a *app) address(raw string) (config.Library, error) {
	none := config.Library{}
	bad := func(err error) (config.Library, error) {
		return none, &problem{code: misused, text: err.Error(), try: "spoondrive ls"}
	}
	host, err := sharepoint.ParseHost(raw)
	if err != nil {
		return bad(err)
	}
	s := a.server(host)
	if s.SignedOut() {
		if a.nowhere(host) {
			return none, wrong("spoondrive ls", "there is no SharePoint at %s", bare(host))
		}
		if a.alone {
			return none, &problem{code: needLogin, text: "nobody is signed in to " + bare(host), try: "spoondrive login " + quoted(short(host))}
		}
		if _, _, err := a.signIn(host); err != nil {
			return none, err
		}
		s = a.server(host)
	}
	a.wait("Address", "looking it up")
	defer a.erase()
	if link := sharepoint.SharedLink(raw); link != nil {
		to, err := s.Resolve(a.ctx, link)
		if err != nil {
			return none, wrong("spoondrive ls", "the link leads to nothing that you can open: %v", oneLine(err))
		}
		raw = to
	}
	l, err := sharepoint.ParseLibrary(raw)
	if err != nil {
		return bad(err)
	}
	web, err := s.Web(a.ctx, l.Root)
	if errors.Is(err, drive.ErrSignedOut) {
		return none, a.signedOut(host)
	}
	if err != nil {
		return none, err
	}
	// Everybody's own OneDrive is a site with one library, which the search leaves out.
	if own := strings.HasPrefix(strings.ToLower(web), "/personal/"); own && (strings.EqualFold(web, l.Root) || strings.HasSuffix(strings.ToLower(l.Root), ".aspx")) {
		l.Root = web + "/Documents"
	}
	// The address of a site, or of a page in it, means its libraries.
	if web != "" && (strings.EqualFold(web, l.Root) || strings.HasSuffix(strings.ToLower(l.Root), ".aspx")) {
		found, err := s.In(a.ctx, web)
		if errors.Is(err, drive.ErrSignedOut) {
			return none, a.signedOut(host)
		}
		if err != nil && !errors.Is(err, drive.ErrNotFound) && !errors.Is(err, drive.ErrDenied) {
			return none, err
		}
		in := a.listed(host, found)
		if len(in) == 0 {
			return none, wrong("spoondrive ls", "there is no site that you can open at %s, or it has no libraries", web)
		}
		if len(in) != 1 {
			p := &problem{code: failed, text: fmt.Sprintf("that is a site, and it has %s", plural(len(in), "library", "libraries")), try: "spoondrive ls", found: in}
			for _, k := range in {
				p.more = append(p.more, k.Name)
				p.try = "spoondrive on " + quoted(in[0].Name)
			}
			return none, p
		}
		return in[0].Library, nil
	}
	if a.has("whole") {
		if k := a.holding(host, web, l.Root); k != nil {
			return *k, nil
		}
		// Somebody can be allowed to open a folder and not the library around it. Then it is the folder.
	}
	for {
		// The list has the name that people see on the web, which the address does not.
		for _, k := range config.LoadFound(a.places).Libraries {
			if k.Host == host && strings.EqualFold(k.Root, l.Root) {
				return k.Library, nil
			}
		}
		found, err := s.Look(a.ctx, l)
		if above := path.Dir(l.Root); errors.Is(err, drive.ErrNotFolder) && above != "/" && above != l.Root {
			// The address of a page with a file open in it has the file. Its folder is what was seen.
			l.Root = above
			continue
		}
		if errors.Is(err, drive.ErrSignedOut) {
			return none, a.signedOut(host)
		}
		if errors.Is(err, drive.ErrNotFound) || errors.Is(err, drive.ErrDenied) {
			return none, wrong("spoondrive ls", "there is no folder that you can open at %s", l.Root)
		}
		if err != nil {
			return none, err
		}
		return a.listed(host, []sharepoint.Found{found})[0].Library, nil
	}
}

// holding returns the library that something is in: from the list if that has it, else from its site. It is nil if there is none that can be opened.
func (a *app) holding(host, web, p string) *config.Library {
	in := func(all []config.Known) (k *config.Library) {
		for _, one := range all {
			n := len(one.Root)
			if one.Host == host && len(p) >= n && strings.EqualFold(p[:n], one.Root) && (len(p) == n || p[n] == '/') && (k == nil || n > len(k.Root)) {
				k = &one.Library
			}
		}
		return k
	}
	if k := in(config.LoadFound(a.places).Libraries); k != nil || web == "" {
		return k
	}
	found, err := a.server(host).In(a.ctx, web)
	if err != nil {
		return nil
	}
	return in(a.listed(host, found))
}

// listed gives libraries that a site has told about the names that they have in the list, if they are in there.
func (a *app) listed(host string, found []sharepoint.Found) []config.Known {
	all, have := config.Named(host, found), config.LoadFound(a.places).Libraries
	for i, l := range all {
		if at := slices.IndexFunc(have, func(k config.Known) bool { return k.Host == host && strings.EqualFold(k.Root, l.Root) }); at >= 0 {
			all[i].Name = have[at].Name
		}
	}
	return all
}

// amongOn finds the libraries that are on and that a name or an address means.
func amongOn(on []config.Library, word string) []config.Known {
	if !sharepoint.IsAddress(word) {
		return config.Match(asKnown(on), word)
	}
	l, err := sharepoint.ParseLibrary(sharepoint.Full(word))
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(asKnown(on), func(k config.Known) bool { return k.Host != l.Host || !strings.EqualFold(k.Root, l.Root) })
}

func (a *app) off(words []string) error {
	if err := filled("off", words); err != nil {
		return err
	}
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	var gone []config.Library
	for _, w := range a.asOne(asKnown(c.On), words) {
		found := amongOn(c.On, w)
		if len(found) == 0 {
			// Taking out what is not in there is done already.
			if m := config.Match(config.LoadFound(a.places).Libraries, w); len(m) == 1 {
				a.say("%s was not on.", m[0].Name)
				continue
			}
			return wrong("spoondrive status", "nothing that is on is called %q", w)
		}
		l, err := one(w, found, "off")
		if err != nil {
			return err
		}
		if !slices.Contains(gone, l) {
			gone = append(gone, l)
		}
	}
	if len(gone) == 0 {
		a.answer = inFolder(c.Folder, nil)
		return nil
	}
	err = a.settled(func(p string) bool {
		return slices.ContainsFunc(gone, func(l config.Library) bool { return strings.HasPrefix(p, l.Name+"/") })
	})
	if err != nil {
		return err
	}
	if err := a.close(c, func(c *config.Config) error {
		c.On = slices.DeleteFunc(c.On, func(o config.Library) bool { return slices.Contains(gone, o) })
		return nil
	}); err != nil {
		return err
	}
	a.answer = inFolder(c.Folder, gone)
	for _, l := range gone {
		a.say("%s is off.", a.paint(bold, l.Name))
	}
	a.kept()
	return nil
}

func asKnown(all []config.Library) (known []config.Known) {
	for _, l := range all {
		known = append(known, config.Known{Library: l})
	}
	return known
}

func (a *app) open(words []string) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	folder := c.Folder
	if len(words) > 0 {
		if err := filled("open", words); err != nil {
			return err
		}
		word := strings.Join(words, " ")
		if sharepoint.IsAddress(word) {
			return a.openAddress(c, word)
		}
		at := a.inside(c, word)
		if _, rest, in := inLibrary(c.On, at); at != word || in && rest != "" {
			// A file or a folder of the drive, by its path, by the one that find prints, or from the one that the shell is in.
			if err := a.running(); err != nil {
				return err
			}
			switch is, err := os.Stat(filepath.Join(folder, at)); {
			case err == nil && is.IsDir():
				return a.opens(c, filepath.Join(folder, at))
			case err == nil && in:
				return a.shows(filepath.Join(folder, at))
			case errors.Is(err, os.ErrNotExist) && in:
				if moved := a.elsewhere("spoondrive open ", at, true, ""); moved != nil {
					return moved
				}
				// Somebody may have made it a moment ago. For one answer to a person the service has SharePoint say what is there now.
				missing := a.patiently("Folder", "looking for it", func() error {
					return a.client.Ask(a.ctx, "address", url.Values{"path": {at}}, new(service.Address))
				})
				a.arrived()
				if is, err := os.Stat(filepath.Join(folder, at)); missing == nil && err == nil && is.IsDir() {
					return a.opens(c, filepath.Join(folder, at))
				}
				return wrong("spoondrive find "+quoted(path.Base(at)), "there is no folder %s", at)
			}
		}
		if at, err := filepath.Abs(word); err == nil && at == filepath.Clean(c.Folder) {
			return a.opens(c, folder)
		}
		found := amongOn(c.On, word)
		if len(found) == 0 && len(config.Match(config.LoadFound(a.places).Libraries, word)) > 0 {
			return wrong("spoondrive on "+quoted(word), "%q is not on", word)
		}
		l, err := one(word, found, "open")
		if err != nil {
			return err
		}
		folder = filepath.Join(folder, l.Name)
	}
	return a.opens(c, folder)
}

// openAddress shows what an address of SharePoint leads to, in the folder of the libraries.
func (a *app) openAddress(c config.Config, address string) error {
	if err := a.running(); err != nil {
		return err
	}
	var to service.Spot
	err := a.patiently("Link", "looking it up", func() error { return a.client.Ask(a.ctx, "path", url.Values{"address": {address}}, &to) })
	a.arrived()
	if r := (*service.Refusal)(nil); errors.As(err, &r) && strings.HasPrefix(r.Try, "spoondrive on ") {
		// As the person has typed it: a link can have become something much longer.
		return wrong("spoondrive on "+quoted(address), "%s", r.Text)
	}
	if err != nil {
		return a.answered("open", err)
	}
	at := filepath.Join(c.Folder, filepath.FromSlash(to.Path))
	if !signin.OnWindows() && !screen() {
		// Where it is helps here too, as over SSH.
		one := shown{where: where{Folder: at}}
		if !to.Folder {
			one.where = where{Folder: filepath.Dir(at), File: at}
		}
		a.answer = one
		a.say("%s", a.places.Seen(at))
		return nil
	}
	if to.Folder {
		return a.opens(c, at)
	}
	return a.shows(at)
}

// shows opens the folder that a file is in, and picks the file there. What the file is for is up to the person.
func (a *app) shows(file string) error {
	if err := a.pick(file); err != nil {
		return err
	}
	a.answer = shown{where{Folder: filepath.Dir(file), File: file}, true}
	a.say("Opened the folder of %s", a.places.Short(file))
	return nil
}

// pick shows a file in the file manager.
func (a *app) pick(file string) error {
	if signin.OnWindows() {
		at, err := signin.ToWindows(file)
		if err != nil {
			return err
		}
		x := picks(at)
		// Explorer always ends with 1.
		if err := a.launch(x); err != nil && x.ProcessState == nil {
			return err
		}
		// Nobody waits for that, and the window is there without it too.
		again := picksAgain(at)
		outlive(again)
		if again.Start() == nil {
			go again.Wait()
		}
		return nil
	}
	if screen() {
		// Most file managers on Linux answer to this. A comma would end the address here.
		address := strings.ReplaceAll((&url.URL{Scheme: "file", Path: file}).String(), ",", "%2C")
		if a.launch(exec.Command("dbus-send", "--session", "--print-reply", "--reply-timeout=4000", "--dest=org.freedesktop.FileManager1",
			"/org/freedesktop/FileManager1", "org.freedesktop.FileManager1.ShowItems", "array:string:"+address, "string:")) == nil {
			return nil
		}
	}
	return a.reveal(filepath.Dir(file))
}

// running starts the drive if there is none.
func (a *app) running() error {
	_, err := a.client.Wanted()
	if errors.Is(err, service.ErrDown) {
		_, err = a.start()
	}
	return err
}

// opens shows the folder of the libraries, or one in it.
func (a *app) opens(c config.Config, folder string) error {
	if err := a.running(); err != nil {
		return err
	}
	if err := a.reveal(folder); err != nil {
		return err
	}
	a.answer = shown{where{Folder: folder}, true}
	if len(c.On) == 0 {
		a.say("Opened %s. Nothing is on, so it is empty.", a.places.Short(folder))
		if len(c.Accounts) == 0 {
			a.next("spoondrive login")
			return nil
		}
		a.next("spoondrive on")
		return nil
	}
	if a.guided {
		a.say("")
		a.did("Opened " + a.places.Short(folder))
		if about := a.aboutIcon(); about != "" {
			a.did(about)
		}
		return nil
	}
	a.say("Opened %s", a.places.Short(folder))
	return nil
}

// reveal shows a folder in the file manager.
func (a *app) reveal(folder string) error {
	if signin.OnWindows() {
		// The Explorer of Windows wants the path as Windows sees it, and always ends with 1.
		at, err := signin.ToWindows(folder)
		if err != nil {
			return err
		}
		x := unfolds(at)
		if err := a.launch(x); err != nil && x.ProcessState == nil {
			return err
		}
	} else {
		if !screen() {
			return wrong("cd "+quoted(a.places.Seen(folder)), "this computer has no screen for a file manager")
		}
		// What it writes when there is none is about the programs that it tried, and helps nobody.
		if err := a.launch(exec.Command("xdg-open", folder)); err != nil {
			return wrong("cd "+quoted(a.places.Seen(folder)), "no file manager opened on this computer")
		}
	}
	return nil
}

// launch starts a program that shows a window. Some end at once and leave it open, and others stay for
// as long as it is there: one that is still running after a while is taken for open.
func (a *app) launch(c *exec.Cmd) error {
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(5 * time.Second):
	case <-a.ctx.Done():
	}
	return nil
}

// where is a folder, for a program.
type where struct {
	Folder string `json:"folder"`
	// File is the one in it that was asked for, or "".
	File string `json:"file,omitempty"`
}

// shown is a folder that somebody wants to see.
type shown struct {
	where
	// Opened is whether a file manager shows it. Without a screen there is none.
	Opened bool `json:"opened"`
}

// folder shows where the libraries are, or moves them.
func (a *app) folder(words []string) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		a.answer = where{Folder: c.Folder}
		a.say("%s", a.places.Seen(c.Folder))
		return nil
	}
	if len(words) > 1 || strings.TrimSpace(words[0]) == "" {
		return &problem{code: misused, text: "folder takes one path", try: "spoondrive help folder"}
	}
	to, err := a.typedFolder(words[0])
	if err != nil {
		return err
	}
	if to == c.Folder {
		a.answer = where{Folder: to}
		a.say("The folder is %s already.", a.places.Short(to))
		return nil
	}
	if err := mount.Usable(to); err != nil {
		if errors.Is(err, mount.ErrFiles) {
			return wrong("spoondrive folder "+quoted(filepath.Join(to, "Online")), "%s has files in it, and the libraries need an empty folder", a.places.Short(to))
		}
		return wrong("spoondrive help folder", "the libraries cannot be in %s: %s", a.places.Short(to), because(err))
	}
	was, err := a.client.Status()
	up := err == nil
	if up {
		if err := seen(); err != nil {
			return err
		}
		if err := a.takeDown(false, "folder "+quoted(to)); err != nil {
			return err
		}
	}
	if _, err := config.Change(a.places, func(c *config.Config) error { c.Folder = to; return nil }); err != nil {
		return err
	}
	if up {
		st, err := service.Start(a.places)
		if err == nil && st.Folder == was.Folder && st.Folder != to {
			// Another command wanted the drive too, and was faster than the settings above. That one is still in the old folder.
			if err = a.takeDown(false, "up"); err == nil {
				_, err = service.Start(a.places)
			}
		}
		if err != nil {
			return wrong("spoondrive doctor", "the drive did not start again: %v", err)
		}
	}
	leave(c.Folder)
	a.answer = where{Folder: to}
	a.say("The folder is now %s", a.places.Short(to))
	if !up && len(c.On) > 0 {
		a.next("spoondrive up")
	}
	return nil
}
