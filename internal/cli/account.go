package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/version"
)

// signInTime is how long a window waits for somebody. A second factor can take a while.
const signInTime = 10 * time.Minute

// few is how many libraries fit under the lines of a sign-in.
const few = 20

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
			} else if strings.Contains(words[0], "/") {
				p.try = "spoondrive on " + quoted(words[0])
			}
			return p
		}
	} else if c, err := config.Load(a.places); err != nil {
		return err
	} else if len(c.Accounts) > 0 {
		// Signing in again means the one that needs it.
		host = c.Accounts[0].Host
		for _, one := range c.Accounts {
			if a.server(one.Host).SignedOut() {
				host = one.Host
				break
			}
		}
	}
	switch {
	case a.has("print") && a.has("copy"):
		return &problem{code: misused, text: "the sign-in goes to one place: --print or --copy", try: "spoondrive help login"}
	case a.has("print"):
		return a.handOver(host)
	case a.has("copy"):
		return a.copyOver(host)
	}
	host, err = a.signIn(host)
	if err != nil {
		return err
	}
	a.wait("Libraries", "looking for them")
	found, err := a.search(host)
	if err != nil && len(found) == 0 {
		return err
	}
	sites := map[string]bool{}
	for _, k := range found {
		sites[k.Web] = true
	}
	if len(found) == 0 {
		// The search of SharePoint leaves some out, and there it is all that is known.
		a.line("Libraries", yellow, "none found")
		a.next("spoondrive on 'ADDRESS'      with the address of a library, copied from the browser")
		return nil
	}
	a.line("Libraries", plain, count(len(found))+" in "+plural(len(sites), "site", "sites"))
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(c.On, func(l config.Library) bool { return l.Host == host }) {
		// Signed in again: what was on goes on.
		if _, err := a.client.Status(); errors.Is(err, service.ErrDown) {
			a.next("spoondrive up")
		}
		return nil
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

// findNext says how to get from many libraries to one.
func (a *app) findNext() {
	a.next("spoondrive ls WORD      find libraries by a word in their names")
	a.say("      spoondrive on NAME      show one of them in your folder")
}

// signIn signs somebody in to a server, or to the one that the sign-in leads to when it is "",
// and returns the server.
func (a *app) signIn(host string) (string, error) {
	host, cookie, who, err := a.obtain(host)
	if err != nil {
		return "", err
	}
	if err := a.settle(host, cookie, who); err != nil {
		return "", err
	}
	a.line("Sign-in", plain, person(who.Name, who.Email, host))
	return host, nil
}

// handOver signs in for another computer: the sign-in goes to the standard output, and all else that
// there is to say to the errors.
func (a *app) handOver(host string) error {
	to := a.out
	if f, ok := to.(*os.File); ok && isTerminal(f) {
		return &problem{code: misused, text: "the sign-in is as good as a password, and it would show here. Send it to a program or a file",
			try: "spoondrive login --copy"}
	}
	a.out = a.err
	host, cookie, who, err := a.obtain(host)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(to, sharepoint.Written(host, cookie)); err != nil {
		return err
	}
	a.line("Handed on", plain, person(who.Name, who.Email, host))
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
	a.line("Copied", plain, person(who.Name, who.Email, host))
	a.next("paste it where spoondrive login waits")
	return nil
}

// obtain gets a sign-in out of a window, or from whoever pastes one where no window can be shown.
func (a *app) obtain(host string) (at, cookie string, who sharepoint.Person, err error) {
	if a.has("stdin") {
		return a.byHand(host)
	}
	again := strings.TrimSpace("spoondrive login " + strings.TrimSuffix(bare(host), ".sharepoint.com"))
	b, err := signin.Find(a.flags["browser"])
	if errors.Is(err, signin.ErrNoScreen) {
		return a.noScreen(host)
	}
	if errors.Is(err, signin.ErrNoBrowser) || errors.Is(err, signin.ErrBarred) {
		p := &problem{code: failed, text: err.Error(), more: []string{withoutWindow}, try: "spoondrive help login"}
		if errors.Is(err, signin.ErrNoBrowser) {
			p.try = installBrowser()
		}
		return a.noWindow(host, p)
	}
	if err != nil {
		return "", "", who, err
	}
	profiles, err := signin.Profiles(b, a.places.Browser())
	if err != nil {
		return "", "", who, err
	}
	a.wait("Window", "opening "+b.Name)
	w, err := signin.Open(b, profiles, signin.Start(host))
	if errors.Is(err, signin.ErrNoScreen) {
		return a.noScreen(host)
	}
	if errors.Is(err, signin.ErrBarred) {
		return a.noWindow(host, &problem{code: failed, text: err.Error(), more: []string{withoutWindow}, try: "spoondrive help login"})
	}
	if none := (*signin.NotStarted)(nil); errors.As(err, &none) {
		// Started by hand it says all of it.
		p := &problem{code: failed, text: b.Name + " did not start", more: []string{withoutWindow}, try: quoted(b.Path)}
		if none.Said != "" {
			p.more = []string{"It says: " + none.Said, withoutWindow}
		}
		return a.noWindow(host, p)
	}
	if err != nil {
		return "", "", who, err
	}
	defer w.Close()
	a.line("Window", plain, "opened "+b.Name)
	a.wait("Sign-in", "waiting for you in the window")
	ctx, cancel := context.WithTimeout(a.ctx, signInTime)
	defer cancel()
	// silent is a server that the browser reaches and this program does not.
	silent := ""
	at, cookie, err = w.SignIn(ctx, host, func(at, k string) (bool, error) {
		p, err := sharepoint.Try(a.ctx, at, k, version.Version)
		if errors.Is(err, drive.ErrSignedOut) {
			return false, nil
		}
		if err != nil {
			silent = bare(at)
			a.wait("Sign-in", "you are in, but "+silent+" does not answer this program. Trying again")
			return false, err
		}
		who = p
		return true, nil
	})
	switch {
	case errors.Is(err, context.DeadlineExceeded) && silent != "":
		err = wrong("spoondrive doctor", "the browser reaches %s and spoondrive does not", silent)
	case errors.Is(err, context.DeadlineExceeded):
		err = &problem{code: failed, text: fmt.Sprintf("nobody signed in for %d minutes", int(signInTime.Minutes())), more: []string{withoutWindow}, try: again}
	case errors.Is(err, signin.ErrClosed):
		err = wrong(again, "%v", err)
	}
	return at, cookie, who, err
}

// settle keeps a sign-in that works.
func (a *app) settle(host, cookie string, who sharepoint.Person) error {
	if err := a.sessions().Save(host, cookie); err != nil {
		return err
	}
	if err := a.remember(host, who); err != nil {
		return err
	}
	// A drive that is up goes on with the new sign-in at once.
	if _, err := a.client.SignedIn(); err != nil && !errors.Is(err, service.ErrDown) {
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

// bare is a server without the https://.
func bare(host string) string { return host[strings.LastIndexByte(host, '/')+1:] }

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
		c.Accounts = append(c.Accounts, one)
		return nil
	})
	return err
}

// logout forgets the sign-ins and all that came with them.
func (a *app) logout(words []string) error {
	c, err := config.Load(a.places)
	// Damaged settings name nobody, and everything goes all the same.
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
	}
	if len(words) > 0 {
		host, err := sharepoint.ParseHost(strings.Join(words, " "))
		if err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive logout"}
		}
		if !slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return one.Host == host }) {
			return wrong("spoondrive status", "nobody is signed in to %s", bare(host))
		}
		if len(c.Accounts) > 1 {
			return a.leave(host)
		}
	}
	// All of it goes, whatever the settings say: a window that was closed too early or settings that
	// were deleted leave a sign-in without an account.
	errs := []error{a.sessions().Clear(), place.Sweep(a.places.State)}
	// The libraries leave the folder at once, and nothing new is copied.
	if _, err := a.client.Reload(); err != nil && !errors.Is(err, service.ErrDown) {
		errs = append(errs, err)
	}
	errs = append(errs, signin.ForgetAll(a.places.Browser()))
	// The list names all sites that this account can open.
	errs = append(errs, config.ChangeFound(a.places, func(f *config.Found) { *f = config.Found{} }), a.leftOnPurpose())
	// Other people's documents do not stay on the disk of somebody who left.
	had, err := a.clearCopies()
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		return err
	}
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
	return nil
}

// leave signs out of one server of several. The browser profile belongs to all of them and stays.
func (a *app) leave(host string) error {
	errs := []error{a.sessions().Save(host, "")}
	_, err := config.Change(a.places, func(c *config.Config) error {
		c.Accounts = slices.DeleteFunc(c.Accounts, func(one config.Account) bool { return one.Host == host })
		c.On = slices.DeleteFunc(c.On, func(l config.Library) bool { return l.Host == host })
		return nil
	})
	errs = append(errs, err)
	if _, err := a.client.Reload(); err != nil && !errors.Is(err, service.ErrDown) {
		errs = append(errs, err)
	}
	errs = append(errs, a.leftOnPurpose(), config.ChangeFound(a.places, func(f *config.Found) {
		f.Libraries = slices.DeleteFunc(f.Libraries, func(k config.Known) bool { return k.Host == host })
	}))
	// Nothing on a copy says which server it came from, so all of them go.
	_, err = a.clearCopies()
	if err := errors.Join(append(errs, err)...); err != nil {
		return err
	}
	a.say("Signed out of %s.", bare(host))
	return nil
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
		a.wait("Libraries", fmt.Sprintf("looking in site %d of %d", done, of))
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

// signedOut is the error for a server that wants a new sign-in.
func (a *app) signedOut(host string) error {
	try := "spoondrive login"
	if c, err := config.Load(a.places); err == nil && len(c.Accounts) > 1 {
		try += " " + strings.TrimSuffix(bare(host), ".sharepoint.com")
	}
	return &problem{code: needLogin, text: "signed out of " + bare(host), try: try}
}
