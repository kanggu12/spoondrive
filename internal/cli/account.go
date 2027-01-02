package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// signInTime is how long a window waits for somebody. A second factor can take a while.
const signInTime = 10 * time.Minute

// alone is how long a sign-in without a window may take, from when its browser starts.
const alone = 40 * time.Second

// few is how many libraries fit under the lines of a sign-in.
const few = 20

// signedIn says who signed in where, for a program.
type signedIn struct {
	Host  string `json:"host"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// Libraries is how many the search found, the last time if it did not look now, or nothing.
	Libraries *int `json:"libraries,omitempty"`
}

// login signs in and shows what can be opened.
func (a *app) login(words []string) error {
	if len(words) > 1 {
		return &problem{code: misused, text: "login takes one address", try: "spoondrive help login"}
	}
	// This is also the way out when the settings are damaged, which every other command points to.
	aside, err := config.SetAside(a.places)
	if err != nil {
		return err
	}
	if aside != "" {
		a.line("Settings", yellow, "damaged, and now in "+a.places.Short(aside))
	}
	host := ""
	if len(words) == 1 {
		var err error
		if host, err = sharepoint.ParseHost(words[0]); err != nil {
			p := &problem{code: misused, text: err.Error(), try: "spoondrive login contoso.sharepoint.com"}
			if strings.Contains(words[0], "@") {
				p.try = "spoondrive login"
			} else if below, plain := strings.CutPrefix(words[0], "http://"); plain {
				p.try = "spoondrive login " + quoted(below)
			} else if errors.Is(err, sharepoint.ErrElsewhere) {
				p.try = "spoondrive login"
			} else if strings.Contains(words[0], "/") {
				p.try = "spoondrive on " + quoted(words[0])
			}
			return p
		}
	} else if c, err := config.Load(a.places); err != nil {
		return err
	} else if len(c.Accounts) > 0 {
		// Signing in again means the one that needs it. What somebody pastes can be for another one.
		host, a.guessed = c.Accounts[0].Host, true
		if ended := a.signedOutOf(c); ended != "" {
			host = ended
		}
	}
	if len(words) == 1 && a.nowhere(host) {
		return wrong("spoondrive login", "there is no SharePoint at %s", bare(host))
	}
	switch {
	case a.has("print") && a.has("json"):
		return &problem{code: misused, text: "--print writes the sign-in itself, and --json something else", try: "spoondrive help login"}
	case a.has("print") && a.has("copy"):
		return &problem{code: misused, text: "the sign-in goes to one place: --print or --copy", try: "spoondrive help login"}
	case a.has("print"):
		return a.handOver(host)
	case a.has("copy"):
		return a.copyOver(host)
	}
	if err := a.prepare(); err != nil {
		return err
	}
	a.chooses = true
	// Who has something on already gets that back, and has no steps to go.
	before, err := config.Load(a.places)
	a.guided = err == nil && len(before.On) == 0 && a.asks()
	a.stage(0)
	host, who, err := a.signIn(host)
	if err != nil {
		return err
	}
	in := &signedIn{Host: host, Name: who.Name, Email: who.Email}
	a.answer = in
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if n := len(slices.DeleteFunc(slices.Clone(c.On), func(l config.Library) bool { return l.Host != host })); n > 0 {
		if all := slices.DeleteFunc(config.LoadFound(a.places).Libraries, func(k config.Known) bool { return k.Host != host }); len(all) > 0 {
			in.Libraries = new(len(all))
		}
		// Signed in again. What was on goes on, and nobody waits for the list of all that there is.
		if _, err := a.client.Wanted(); errors.Is(err, service.ErrDown) {
			a.next("spoondrive up")
		} else {
			a.line("Folder", plain, a.places.Short(c.Folder)+", and "+plural(n, "library is", "libraries are")+" back")
		}
		return nil
	}
	a.wait("Libraries", "looking for them")
	found, err := a.search(host)
	if err != nil && len(found) == 0 {
		return err
	}
	in.Libraries = new(len(found))
	sites := map[string]bool{}
	for _, k := range found {
		sites[k.Web] = true
	}
	if len(found) == 0 {
		if a.asks() {
			return a.choose(nil)
		}
		// The search of SharePoint leaves some out, and there it is all that is known.
		a.line("Libraries", yellow, "the search found none. Any works by its address from the browser")
		a.next("spoondrive on 'https://...'")
		return nil
	}
	a.line("Libraries", plain, count(len(found))+" in "+plural(len(sites), "site", "sites"))
	if a.asks() {
		return a.choose(found)
	}
	if len(found) > few {
		// Hundreds of lines would push everything above out of sight.
		a.findNext()
	} else {
		a.say("")
		a.list(found, c)
		a.next("spoondrive on NAME")
	}
	return nil
}

// signedOutOf returns the first server that somebody has to sign in to, or "".
func (a *app) signedOutOf(c config.Config) string {
	// The drive knows more: a sign-in can have ended that is still on this disk.
	if st, err := a.client.Status(); err == nil {
		for _, one := range st.Accounts {
			if one.State == service.SignedOut {
				return one.Host
			}
		}
	}
	for _, one := range c.Accounts {
		if a.server(one.Host).SignedOut() {
			return one.Host
		}
	}
	return ""
}

// address asks the network for the address of a name. Tests have one of their own.
var address = net.DefaultResolver.LookupHost

// nowhere says whether there is surely no server of this name. The page for the sign-in would open all the same, and somebody would
// sign in there for nothing. Behind a proxy a computer may know no names at all, and so the one of the page itself has to be known.
func (a *app) nowhere(host string) bool {
	if sharepoint.Proxy(host) != nil {
		return false
	}
	ctx, stop := context.WithTimeout(a.ctx, 3*time.Second)
	defer stop()
	known, ask := make(chan bool, 1), address
	go func() {
		// Nobody waits for this one if the server is there.
		_, err := ask(ctx, "login.microsoftonline.com")
		known <- err == nil
	}()
	name := bare(host)
	if at, _, err := net.SplitHostPort(name); err == nil {
		name = at
	}
	_, err := ask(ctx, name)
	var lookup *net.DNSError
	return errors.As(err, &lookup) && lookup.IsNotFound && <-known
}

// findNext says how to get from many libraries to one.
func (a *app) findNext() {
	a.next("spoondrive ls WORD      find libraries by a word in their names")
	if a.width == 0 || a.width >= 57 {
		a.say("%s", a.typed(plain, "      spoondrive on NAME      show one of them in your folder"))
		return
	}
	a.say("      %s\n      show one of them in your folder", a.typed(plain, "spoondrive on NAME"))
}

// signIn signs somebody in to a server, or to the one that the sign-in leads to when it is "",
// and returns the server and who it is.
func (a *app) signIn(host string) (string, sharepoint.Person, error) {
	settled := false
	a.done = func(host, cookie string, who sharepoint.Person) error {
		settled = true
		err := a.settle(host, cookie, who)
		if err == nil {
			a.line("Sign-in", plain, a.who(who.Name, who.Email, host))
		}
		return err
	}
	defer func() { a.done = nil }()
	host, cookie, who, err := a.obtain(host)
	if err == nil && !settled {
		// It was pasted, and there was no window.
		err = a.done(host, cookie, who)
	}
	if err != nil {
		return "", who, err
	}
	return host, who, nil
}

// anew signs in again for the drive, while nobody looks at a terminal.
func (a *app) anew(ctx context.Context, host string, hidden bool) error {
	findScreen(service.Environment)
	ended, err := a.sessions().Cookie(host)
	if err != nil {
		return err
	}
	if !hidden {
		a.showed.Store(true)
	}
	q := &app{ui: &ui{out: io.Discard, err: io.Discard, now: time.Now}, ctx: ctx, places: a.places, client: a.client, alone: true, hidden: hidden, ended: ended, flags: map[string]string{}}
	if _, _, err = q.signIn(host); errors.Is(err, signin.ErrPerson) {
		return service.ErrPerson
	}
	if err != nil {
		return explain(err)
	}
	return nil
}

// notify asks somebody with a notification to sign in again.
func (a *app) notify(ctx context.Context, host string) (bool, error) {
	findScreen(service.Environment)
	return notice.Show(ctx, notice.Notice{Title: "Sign in to SharePoint again",
		Text: "Your sign-in to " + bare(host) + " has ended. Sign in to go on reading.", Button: "Sign in", Tag: bare(host), Command: "spoondrive login"})
}

// able says whether a window for a sign-in can be shown here.
func (a *app) able() bool {
	findScreen(service.Environment)
	_, err := signin.Find("")
	return err == nil
}

// handOver signs in for another computer: the sign-in goes to the standard output, and all else that
// there is to say to the errors.
func (a *app) handOver(host string) error {
	to := a.out
	if f, ok := to.(*os.File); ok && isTerminal(f) {
		p := &problem{code: misused, text: "the sign-in is as good as a password, and it would show here. Send it to a program or a file",
			try: "spoondrive login --copy"}
		if _, err := clipboard(); err != nil {
			p.try = "spoondrive login --print | ssh SERVER spoondrive login --stdin"
		}
		return p
	}
	a.out = a.err
	host, cookie, who, err := a.obtain(host)
	if err != nil {
		return err
	}
	// A file made by the shell is open to everybody, and this is as good as a password.
	if f, is := to.(*os.File); is {
		if i, err := f.Stat(); err == nil && i.Mode().IsRegular() {
			_ = f.Chmod(0o600)
		}
	}
	if _, err := io.WriteString(to, sharepoint.Written(host, cookie)); err != nil {
		return err
	}
	a.line("Handed on", plain, a.who(who.Name, who.Email, host))
	return nil
}

// copyOver signs in for another computer: the sign-in goes to the clipboard, as a code to paste there.
func (a *app) copyOver(host string) error {
	// First, so that nobody signs in for nothing.
	to, err := clipboard()
	if err != nil {
		return err
	}
	host, cookie, who, err := a.obtain(host)
	if err != nil {
		return err
	}
	// Without the end of the line: pasted at a shell by mistake, it does not run.
	if err := toClipboard(to, strings.TrimSpace(sharepoint.Written(host, cookie))); err != nil {
		return err
	}
	a.answer = signedIn{Host: host, Name: who.Name, Email: who.Email}
	a.line("Copied", plain, a.who(who.Name, who.Email, host))
	a.next("paste it where spoondrive login waits")
	return nil
}

// obtain gets a sign-in out of a window, or from whoever pastes one where no window can be shown.
func (a *app) obtain(host string) (at, cookie string, who sharepoint.Person, err error) {
	if a.has("stdin") {
		return a.byHand(host)
	}
	again := strings.TrimSpace("spoondrive login " + short(host))
	b, err := signin.Find(a.flags["browser"])
	if errors.Is(err, signin.ErrNoScreen) {
		return a.noScreen(host)
	}
	if errors.Is(err, signin.ErrNoBrowser) || errors.Is(err, signin.ErrBarred) {
		p, helps := &problem{code: failed, text: err.Error(), more: []string{withoutWindow}, try: "spoondrive help login"}, ""
		if errors.Is(err, signin.ErrNoBrowser) {
			p.try, helps = installBrowser(), "To install one:"
		}
		return a.noWindow(host, helps, p)
	}
	if err != nil {
		return "", "", who, err
	}
	profiles, err := signin.Profiles(b, a.places.Browser())
	if err != nil {
		return "", "", who, err
	}
	before, _ := a.sessions().Cookie(host)
	leave, waited, err := a.onlyWindow()
	if err != nil {
		return "", "", who, err
	}
	defer leave()
	// The other one can have been the drive, which signed in to the same server.
	if now, err := a.sessions().Cookie(host); waited && err == nil && now != before {
		if who, err := sharepoint.Try(a.ctx, host, now, version.Version, a.webs(host)...); err == nil {
			return host, now, who, nil
		}
	}
	signin.Dismiss(a.places.Left())
	most := signInTime
	if a.hidden {
		most = alone
	}
	ctx, cancel := context.WithTimeout(a.ctx, most)
	defer cancel()
	a.wait("Window", "opening "+b.Name)
	w, err := signin.Open(ctx, b, profiles, signin.Start(host, a.email(host)), a.hidden)
	if errors.Is(err, signin.ErrNoScreen) {
		return a.noScreen(host)
	}
	if errors.Is(err, signin.ErrBarred) {
		return a.noWindow(host, "", &problem{code: failed, text: err.Error(), more: []string{withoutWindow}, try: "spoondrive help login"})
	}
	if none := (*signin.NotStarted)(nil); errors.As(err, &none) {
		// Started by hand it says all of it.
		p := &problem{code: failed, text: b.Name + " did not start", more: []string{withoutWindow}, try: called(b.Path)}
		if none.Said != "" {
			p.more = []string{"It says: " + none.Said, withoutWindow}
		}
		return a.noWindow(host, "To see why:", p)
	}
	if err != nil {
		return "", "", who, err
	}
	defer w.Close()
	a.line("Window", plain, "opened "+b.Name)
	a.wait("Sign-in", "waiting for you in the window")
	// silent is a server that the browser reaches and this program does not, and why is the reason.
	silent, why := "", error(nil)
	at, cookie, err = w.SignIn(ctx, host, func(at, k string) (bool, error) {
		p, err := sharepoint.Try(ctx, at, k, version.Version, a.webs(at)...)
		if errors.Is(err, drive.ErrSignedOut) {
			return false, nil
		}
		if err != nil {
			silent, why = at, err
			a.wait("Sign-in", "you are in, but "+bare(at)+" does not answer this program. Trying again")
			return false, err
		}
		who = p
		return true, nil
	})
	switch {
	case errors.Is(err, context.DeadlineExceeded) && silent != "":
		err = wrong(curl+" -I "+silent, "the browser reaches %s and spoondrive does not: %s", bare(silent), away(silent, why))
	case errors.Is(err, context.DeadlineExceeded) && a.hidden:
		err = fmt.Errorf("the sign-in page took longer than %d s", int(alone.Seconds()))
	case errors.Is(err, context.DeadlineExceeded):
		err = &problem{code: failed, text: fmt.Sprintf("nobody signed in for %d minutes", int(signInTime.Minutes())), more: []string{withoutWindow}, try: again}
	case errors.Is(err, signin.ErrClosed):
		err = wrong(again, "%v", err)
	case err == nil:
		if err := a.samePerson(at, who); err != nil {
			return "", "", who, err
		}
		if a.done != nil {
			// The programs that wait go on now, and not when the window is gone.
			if err := a.done(at, cookie, who); err != nil {
				return "", "", who, err
			}
		}
		w.Leave(a.places.Left(), signin.Done{Name: who.Name, Email: who.Email, Next: a.after(at)})
	}
	return at, cookie, who, err
}

// back says where the libraries are again.
func back(libraries int, folder string) string {
	if libraries == 1 {
		return "Your library is back in " + folder
	}
	return "Your libraries are back in " + folder
}

// after says in the window what there is for the person once the sign-in is done, or "".
func (a *app) after(host string) string {
	c, err := config.Load(a.places)
	if err != nil {
		return ""
	}
	if a.done != nil && slices.ContainsFunc(c.On, func(l config.Library) bool { return l.Host == host }) {
		if _, err := a.client.Status(); err == nil {
			return back(len(c.On), a.places.Short(c.Folder))
		}
	}
	switch {
	case !a.asks():
		return ""
	case a.chooses && len(c.On) == 0:
		return "Choose your libraries in the terminal"
	}
	return "Go on in the terminal"
}

// hold keeps the window of a sign-in open for a command that has ended, or for the drive.
func (a *app) hold(words []string) error {
	return signin.Hold(a.ctx, words, a.stdin, os.Stdout)
}

// onlyWindow waits until no other command, and not the drive, has the browser of the sign-in open. The
// function that it returns lets the next one in.
func (a *app) onlyWindow() (leave func(), waited bool, err error) {
	if err := os.MkdirAll(a.places.State, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(a.places.Window(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	for began := time.Now(); ; waited = true {
		err := system.TryLock(f, false)
		if err == nil {
			_ = f.Truncate(0)
			if a.hidden {
				_, _ = f.WriteAt([]byte(withoutOne), 0)
			}
			// The lock goes with the file. A browser that was started meanwhile does not have it.
			return func() { f.Close() }, waited, nil
		}
		// One that shows no window ends soon by itself, and nobody could go on in it.
		said := make([]byte, len(withoutOne))
		n, _ := f.ReadAt(said, 0)
		most, what := otherWindow, "another one is about to close"
		if string(said[:n]) == withoutOne {
			most, what = otherHidden, "the drive tries it without one"
		}
		if a.ended != "" {
			// The drive has all the time that somebody needs for another server. After that this one often
			// goes by itself.
			most = signInTime
		}
		if !errors.Is(err, system.ErrLocked) || time.Since(began) > most || a.ctx.Err() != nil {
			f.Close()
			return nil, false, &problem{code: failed, text: "a sign-in window is open already. Go on in that one, or close it"}
		}
		a.wait("Window", what)
		select {
		case <-a.ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

const (
	// withoutOne is in the lock while its owner shows no window.
	withoutOne = "hidden"
	// otherWindow is how long a sign-in waits for another one to end, and otherHidden the same for one
	// that shows no window.
	otherWindow = 5 * time.Second
	otherHidden = time.Minute
)

// webs are sites of a server that this person could open, for when its first one is closed to them.
func (a *app) webs(host string) (all []string) {
	c, err := config.Load(a.places)
	if err != nil {
		return nil
	}
	for _, l := range c.On {
		if l.Host == host && len(all) < 3 && !slices.Contains(all, l.Web) {
			all = append(all, l.Web)
		}
	}
	return all
}

// email is who was signed in to a server last, or "".
func (a *app) email(host string) string {
	c, err := config.Load(a.places)
	if err != nil {
		return ""
	}
	for _, one := range c.Accounts {
		if one.Host == host {
			return one.Email
		}
	}
	return ""
}

// others says whether somebody else was signed in to a server before. Where nobody knows, it is somebody else: the copies
// can be fetched again, and what the wrong person has read cannot be taken back.
func (a *app) others(host string, who sharepoint.Person) bool {
	c, err := config.Load(a.places)
	if err != nil {
		return false
	}
	i := slices.IndexFunc(c.Accounts, func(one config.Account) bool { return one.Host == host })
	if i < 0 {
		return false
	}
	was := c.Accounts[i]
	if was.Email == "" || who.Email == "" {
		// Not every account has an address.
		return who.Name == "" || was.Name != who.Name
	}
	return !strings.EqualFold(was.Email, who.Email)
}

// samePerson keeps a sign-in without a window from changing who is signed in. Nobody would see it.
func (a *app) samePerson(host string, who sharepoint.Person) error {
	switch was := a.email(host); {
	case !a.hidden || was == "" || strings.EqualFold(was, who.Email):
		return nil
	case who.Email == "":
		return errors.New("the server does not say who the browser is signed in as")
	}
	return errors.New("the browser is signed in as somebody else")
}

// settle keeps a sign-in that works.
func (a *app) settle(host, cookie string, who sharepoint.Person) error {
	ended := a.ended
	save := func(cookie string) error {
		if a.ended == "" {
			return a.sessions().Save(host, cookie)
		}
		// Whoever signed out or in again meanwhile does not want this one.
		done, err := a.sessions().Replace(host, ended, cookie)
		if err == nil && !done {
			err = errors.New("somebody signed in or out in the meantime")
		}
		ended = cookie
		return err
	}
	if a.others(host, who) {
		// What the one before could see is not for this one: it goes as with a sign-out, out of the drive too.
		if err := save(""); err != nil {
			return err
		}
		was, err := config.Load(a.places)
		if err != nil {
			return err
		}
		// What that one saved does not go to SharePoint in the name of this one.
		err = a.close(was, func(c *config.Config) error {
			before := *c
			for _, l := range c.On {
				if l.Host == host {
					c.Refuse(l, c.Open(l)...)
				}
			}
			c.Left(before)
			return nil
		})
		// Nobody is signed in there now, and with the copies goes what was kept of its libraries. The drive gets that again, as far as the new one can
		// read it. What is kept of other companies stays.
		_, cleared := a.clearCopies()
		if err := errors.Join(err, cleared, a.unlist(host)); err != nil {
			return err
		}
		a.kept()
	}
	if err := save(cookie); err != nil {
		return err
	}
	if err := a.remember(host, who); err != nil {
		return err
	}
	// A drive that is up goes on with the new sign-in at once.
	if _, err := a.client.SignedIn(host); err != nil && !errors.Is(err, service.ErrDown) {
		return err
	}
	return nil
}

// person writes who somebody is, with what is known.
func person(name, email, host string) string {
	var parts []string
	for _, p := range []string{name, email} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(append(parts, bare(host)), ", ")
}

// who is a person for a terminal, where the server steps back. The names come from the server, and what a
// terminal would read as an order goes.
func (u *ui) who(name, email, host string) string {
	all := clean(person(name, email, host))
	at := clean(bare(host))
	return strings.TrimSuffix(all, at) + u.paint(dim, at)
}

// bare is a server without the https://.
func bare(host string) string { return host[strings.LastIndexByte(host, '/')+1:] }

// short is a server as people call it: contoso for contoso.sharepoint.com.
func short(host string) string { return strings.TrimSuffix(bare(host), ".sharepoint.com") }

// remember puts an account into the settings.
func (a *app) remember(host string, who sharepoint.Person) error {
	_, err := config.Change(a.places, func(c *config.Config) error {
		one := config.Account{Host: host, Name: who.Name, Email: who.Email}
		if i := slices.IndexFunc(c.Accounts, func(x config.Account) bool { return x.Host == host }); i >= 0 {
			// A name that is not known this time stays away: it can be somebody else now. The search
			// asks for it again.
			c.Accounts[i] = one
			return nil
		}
		if a.ended != "" {
			// Somebody signed out at this very moment.
			return nil
		}
		c.Accounts = append(c.Accounts, one)
		return nil
	})
	return err
}

// gone says what a sign-out took away, for a program.
type gone struct {
	Hosts []string `json:"hosts"`
	// Bytes is how much the copies had.
	Bytes int64 `json:"bytes"`
}

// logout forgets the sign-ins and all that came with them.
func (a *app) logout(words []string) error {
	c, err := config.Load(a.places)
	// Damaged settings name nobody, and everything goes all the same.
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
	}
	// Not the command without an address: that one signs out of everything.
	if len(words) > 1 {
		return &problem{code: misused, text: "logout takes one address", try: "spoondrive status"}
	}
	if len(words) > 0 {
		host, err := sharepoint.ParseHost(words[0])
		if err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive status"}
		}
		if !slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return one.Host == host }) {
			return wrong("spoondrive status", "nobody is signed in to %s", bare(host))
		}
		if len(c.Accounts) > 1 {
			return a.leave(c, host)
		}
	}
	err = a.settled(func(string) bool { return true })
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
	}
	// All of it goes, whatever the settings say: a window that was closed too early or settings that
	// were deleted leave a sign-in without an account.
	errs := []error{a.sessions().Clear(), place.Sweep(a.places.State)}
	// The libraries leave the folder at once, and nothing new is copied. They come back with the next sign-in, and for reading only.
	if len(c.Write) > 0 && err == nil {
		errs = append(errs, a.close(c, func(now *config.Config) error { was := *now; now.CloseAll(); now.Left(was); return nil }))
	} else if _, err := a.client.Reload(); err != nil && !errors.Is(err, service.ErrDown) {
		errs = append(errs, err)
	}
	// The drive has just been told to stop signing in again, and its browser needs a moment to close.
	if leave, _, err := a.onlyWindow(); err == nil {
		defer leave()
	}
	signin.Dismiss(a.places.Left())
	errs = append(errs, signin.ForgetAll(a.places.Browser()), notice.Forget())
	// The list names all sites that this account can open.
	errs = append(errs, config.ChangeFound(a.places, func(f *config.Found) { *f = config.Found{} }), a.leftOnPurpose())
	// Other people's documents do not stay on the disk of somebody who left.
	had, err := a.clearCopies()
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		return err
	}
	away := gone{Hosts: []string{}, Bytes: had}
	for _, one := range c.Accounts {
		away.Hosts = append(away.Hosts, one.Host)
	}
	a.answer = away
	if len(c.Accounts) == 0 && had == 0 {
		a.say("Nobody is signed in.")
		return nil
	}
	var hosts []string
	for _, one := range c.Accounts {
		hosts = append(hosts, bare(one.Host))
	}
	if len(hosts) > 0 {
		a.say("Signed out of %s.", strings.Join(hosts, " and "))
	}
	if had > 0 {
		a.say("Deleted %s of copies from this disk.", bytes(had))
	}
	a.kept()
	return nil
}

// leave signs out of one server of several. The browser profile belongs to all of them and stays.
func (a *app) leave(was config.Config, host string) error {
	err := a.settled(func(p string) bool {
		l, _, found := inLibrary(was.On, p)
		return found && l.Host == host
	})
	if err != nil {
		return err
	}
	// A window that is still open says that somebody is signed in.
	signin.Dismiss(a.places.Left())
	errs := []error{a.sessions().Save(host, "")}
	errs = append(errs, a.close(was, func(c *config.Config) error {
		c.Accounts = slices.DeleteFunc(c.Accounts, func(one config.Account) bool { return one.Host == host })
		before := *c
		c.On = slices.DeleteFunc(slices.Clone(c.On), func(l config.Library) bool { return l.Host == host })
		c.Left(before)
		return nil
	}))
	errs = append(errs, a.leftOnPurpose(), a.unlist(host))
	// Nothing on a copy says which server it came from, so all of them go.
	had, err := a.clearCopies()
	if err := errors.Join(append(errs, err)...); err != nil {
		return err
	}
	a.answer = gone{Hosts: []string{host}, Bytes: had}
	a.say("Signed out of %s.", bare(host))
	a.kept()
	return nil
}

// unlist forgets which libraries a server has. The list names all sites that one person can open.
func (a *app) unlist(host string) error {
	return config.ChangeFound(a.places, func(f *config.Found) {
		f.Libraries = slices.DeleteFunc(f.Libraries, func(k config.Known) bool { return k.Host == host })
		f.Asked = slices.DeleteFunc(f.Asked, func(one string) bool { return one == host })
	})
}

func (a *app) sessions() *sharepoint.Sessions {
	return &sharepoint.Sessions{Path: a.places.Sessions()}
}

func (a *app) server(host string) *sharepoint.Server {
	return sharepoint.NewServer(host, a.sessions(), version.Version)
}

// search asks a server for its libraries and keeps the answer for the next command. When some
// sites did not answer it returns the others with the error.
func (a *app) search(host string) ([]config.Known, error) {
	s := a.server(host)
	all, err := s.Discover(a.ctx, func(done, of int) {
		a.wait("Libraries", fmt.Sprintf("looking, %s of %s", count(done), count(of)))
	})
	if errors.Is(err, drive.ErrSignedOut) {
		return nil, a.signedOut(host)
	}
	if err != nil && len(all) == 0 {
		return nil, err
	}
	found := config.Named(host, all)
	if err := config.ChangeFound(a.places, func(f *config.Found) {
		// The libraries of the other servers stay as they were.
		f.Libraries = append(slices.DeleteFunc(f.Libraries, func(k config.Known) bool { return k.Host == host }), found...)
		if !slices.Contains(f.Asked, host) {
			f.Asked = append(f.Asked, host)
		}
		f.At = a.now()
	}); err != nil {
		return found, err
	}
	// The name was not known at the sign-in when the first site is closed to this person.
	if c, err := config.Load(a.places); err == nil && len(found) > 0 {
		if i := slices.IndexFunc(c.Accounts, func(x config.Account) bool { return x.Host == host }); i >= 0 && c.Accounts[i].Email == "" {
			if who, err := s.Me(a.ctx, found[0].Web); err == nil {
				_ = a.remember(host, who)
			}
		}
	}
	return found, err
}

// renewal is what happens when a sign-in ends, for a program.
type renewal struct {
	Renew string `json:"renew"`
}

// renewals says each in a few words.
var renewals = map[string]string{
	config.AgainAuto: "sign in again without a window, and ask when Microsoft wants to see you",
	config.AgainAsk:  "ask with a notification",
	config.AgainOff:  "do nothing",
}

// renew shows or changes what happens when a sign-in ends.
func (a *app) renew(words []string) error {
	if len(words) > 1 || len(words) == 1 && renewals[words[0]] == "" {
		return &problem{code: misused, text: "renew takes auto, ask or off", try: "spoondrive help renew"}
	}
	c, err := config.Load(a.places)
	if len(words) == 1 {
		c, err = config.Change(a.places, func(c *config.Config) error { c.Renew = words[0]; return nil })
		if err == nil {
			if _, err = a.client.Reload(); errors.Is(err, service.ErrDown) {
				err = nil
			}
		}
	}
	if err != nil {
		return err
	}
	a.answer = renewal{c.Again()}
	for _, one := range []string{config.AgainAuto, config.AgainAsk, config.AgainOff} {
		mark, colour := " ", dim
		if one == c.Again() {
			mark, colour = "*", plain
		}
		a.say("%s %s  %s", a.paint(green, mark), a.paint(copper, fmt.Sprintf("%-4s", one)), a.paint(colour, a.wrap(renewals[one], 8)))
	}
	return nil
}

// signedOut is the error for a server that wants a new sign-in.
func (a *app) signedOut(host string) error {
	try := "spoondrive login"
	if c, err := config.Load(a.places); err == nil && len(c.Accounts) > 1 {
		try += " " + short(host)
	}
	return &problem{code: needLogin, text: "signed out of " + bare(host), try: try}
}
