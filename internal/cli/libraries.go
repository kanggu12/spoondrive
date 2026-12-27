package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// current is how old the list of libraries may be before SharePoint is asked again.
const current = 10 * time.Minute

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
		return have.Libraries, nil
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
		fmt.Fprintf(a.err, "%s %s\n\n", a.mark(dim, "Try:"), p.try)
	}
	return have.Libraries, nil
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
	fmt.Fprintf(a.err, "%s\n", a.mark(yellow, text))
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
	total := len(all)
	if len(words) > 0 {
		all = containing(all, words)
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
		return wrong("spoondrive ls", "no library has %q in its name", strings.Join(words, " "))
	}
	a.list(all, c)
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
		}
		rows = append(rows, []cell{{k.Name, plain}, {count(k.Items), plain}, {a.day(k.Changed), plain}, state})
	}
	return []column{{title: "LIBRARY", shrink: true}, {title: "ITEMS", right: true, drop: 1}, {title: "CHANGED", drop: 2}, {title: "STATE"}}, rows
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
	if a.live && len(c.On) == len(want) && (signin.OnWSL() || screen()) {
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
	st, err := a.client.Reload()
	if errors.Is(err, service.ErrDown) {
		st, err = a.start()
	}
	if err != nil {
		// It is noted, and only the drive is missing.
		p := &problem{code: failed, text: err.Error(), try: "spoondrive doctor"}
		errors.As(err, &p)
		p.text = want[0].Name + " is on, but " + p.text
		return c, p
	}
	a.answer = inFolder(c.Folder, want)
	for _, l := range want {
		a.say("%s is %s: %s", a.paint(bold, l.Name), a.paint(green, "on"), a.places.Short(filepath.Join(c.Folder, l.Name)))
	}
	for _, one := range st.Accounts {
		if one.State == service.SignedOut && slices.ContainsFunc(want, func(l config.Library) bool { return l.Host == one.Host }) {
			return c, a.signedOut(one.Host)
		}
	}
	return c, nil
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

// screen says whether this computer can show windows.
func screen() bool { return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" }

// possible finds what is most often in the way of the drive before it starts, and says what helps.
func (a *app) possible() error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if err := mount.Usable(c.Folder); errors.Is(err, mount.ErrFiles) {
		// One inside of it would be a surprise to nobody.
		to := filepath.Join(c.Folder, "Online")
		for n := 2; mount.Usable(to) != nil; n++ {
			to = filepath.Join(c.Folder, fmt.Sprintf("Online %d", n))
		}
		return wrong("spoondrive folder "+quoted(to), "%s has files in it, and the libraries need an empty folder", a.places.Short(c.Folder))
	}
	if fusermount() == "" && os.Geteuid() != 0 {
		return wrong(install("fuse3"), "the drive needs the package fuse3")
	}
	return nil
}

// start brings the drive up.
func (a *app) start() (service.Status, error) {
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
	if len(found) == 0 && a.now().Sub(config.LoadFound(a.places).At) > time.Minute {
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
		return config.Library{}, &problem{code: failed, text: fmt.Sprintf("no library is called %q", word), try: "spoondrive ls",
			more: []string{"Its address from the browser works too: spoondrive " + command + " 'https://...'"}}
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
	web := sharepoint.WebOf(l.Root)
	// Everybody's own OneDrive is a site with one library, which the search leaves out.
	if own := strings.HasPrefix(strings.ToLower(web), "/personal/"); own && (strings.EqualFold(web, l.Root) || strings.HasSuffix(strings.ToLower(l.Root), ".aspx")) {
		l.Root = web + "/Documents"
	}
	// The address of a site, or of a page in it, means its libraries.
	if web != "" && (strings.EqualFold(web, l.Root) || strings.HasSuffix(strings.ToLower(l.Root), ".aspx")) {
		all, err := a.known(true)
		if err != nil {
			return none, err
		}
		in := slices.DeleteFunc(slices.Clone(all), func(k config.Known) bool { return k.Host != host || !strings.EqualFold(k.Web, web) })
		if len(in) == 0 {
			return none, wrong("spoondrive ls", "there is no site that you can open at %s, or it has no libraries", web)
		}
		if len(in) != 1 {
			p := &problem{code: failed, text: fmt.Sprintf("that is a site, and it has %s", plural(len(in), "library", "libraries")), try: "spoondrive ls"}
			for _, k := range in {
				p.more = append(p.more, k.Name)
				p.try = "spoondrive on " + quoted(in[0].Name)
			}
			return none, p
		}
		return in[0].Library, nil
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
		return config.Named(host, []sharepoint.Found{found})[0].Library, nil
	}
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
	if _, err = config.Change(a.places, func(c *config.Config) error {
		c.On = slices.DeleteFunc(c.On, func(o config.Library) bool { return slices.Contains(gone, o) })
		return nil
	}); err != nil {
		return err
	}
	if _, err := a.client.Reload(); err != nil && !errors.Is(err, service.ErrDown) {
		return err
	}
	a.answer = inFolder(c.Folder, gone)
	for _, l := range gone {
		a.say("%s is off.", a.paint(bold, l.Name))
	}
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
		found := amongOn(c.On, word)
		if len(found) == 0 && len(config.Match(config.LoadFound(a.places).Libraries, word)) > 0 {
			return wrong("spoondrive on "+quoted(word), "%q is not on", word)
		}
		if len(found) == 0 && sharepoint.IsAddress(word) {
			return wrong("spoondrive on "+quoted(word), "that library is not on")
		}
		l, err := one(word, found, "open")
		if err != nil {
			return err
		}
		folder = filepath.Join(folder, l.Name)
	}
	if _, err := a.client.Status(); errors.Is(err, service.ErrDown) {
		if _, err := a.start(); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if signin.OnWSL() {
		// The Explorer of Windows wants the path as Windows sees it, and always ends with 1.
		at, err := exec.Command("wslpath", "-w", folder).Output()
		if err != nil {
			return err
		}
		x := exec.Command("/mnt/c/Windows/explorer.exe", strings.TrimSpace(string(at)))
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
	a.answer = where{folder}
	a.say("Opened %s", a.places.Short(folder))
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
}

// folder shows where the libraries are, or moves them.
func (a *app) folder(words []string) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		a.answer = where{c.Folder}
		a.say("%s", a.places.Seen(c.Folder))
		return nil
	}
	if len(words) > 1 || strings.TrimSpace(words[0]) == "" {
		return &problem{code: misused, text: "folder takes one path", try: "spoondrive help folder"}
	}
	// The shell leaves a ~ in quotes as it is.
	if below, home := strings.CutPrefix(words[0], "~/"); home {
		words[0] = filepath.Join(a.places.Home, below)
	}
	if a.alone && !filepath.IsAbs(words[0]) {
		// Nobody knows which folder a program means that is asked from somewhere else.
		return &problem{code: misused, text: "the path has to begin with / or ~/"}
	}
	to, err := filepath.Abs(words[0])
	if err != nil {
		return err
	}
	if to == c.Folder {
		a.answer = where{to}
		a.say("The folder is %s already.", a.places.Short(to))
		return nil
	}
	if err := mount.Usable(to); err != nil {
		if errors.Is(err, mount.ErrFiles) {
			return wrong("spoondrive folder "+quoted(path.Join(to, "Online")), "%s has files in it, and the libraries need an empty folder", a.places.Short(to))
		}
		return wrong("spoondrive help folder", "the libraries cannot be in %s: %s", a.places.Short(to), because(err))
	}
	_, err = a.client.Status()
	up := err == nil
	if up {
		if err := a.takeDown(false); err != nil {
			return err
		}
	}
	if _, err := config.Change(a.places, func(c *config.Config) error { c.Folder = to; return nil }); err != nil {
		return err
	}
	if up {
		if _, err := service.Start(a.places); err != nil {
			return wrong("spoondrive doctor", "the drive did not start again: %v", err)
		}
	}
	// The old folder was made here and is empty now. With anything in it, this does nothing.
	_ = os.Remove(c.Folder)
	a.answer = where{to}
	a.say("The folder is now %s", a.places.Short(to))
	if !up && len(c.On) > 0 {
		a.next("spoondrive up")
	}
	return nil
}
