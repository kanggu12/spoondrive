package cli

import (
	"context"
	"errors"
	"fmt"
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
			return &problem{code: misused, text: err.Error(), try: "spoondrive login contoso.sharepoint.com"}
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
	a.line("Libraries", plain, count(len(found))+" in "+plural(len(sites), "site", "sites"))
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	if len(c.On) > 0 {
		// Signed in again: what was on goes on.
		if _, err := a.client.Status(); errors.Is(err, service.ErrDown) {
			a.next("spoondrive up")
		}
		return nil
	}
	if len(found) > few {
		// Hundreds of lines would push everything above out of sight.
		a.next("spoondrive ls WORDS")
	} else if len(found) > 0 {
		a.say("")
		a.list(found, c)
		a.next("spoondrive on NAME")
	}
	return nil
}

// signIn signs somebody in to a server, or to the one that the sign-in leads to when it is "",
// and returns the server.
func (a *app) signIn(host string) (string, error) {
	var (
		cookie string
		who    sharepoint.Person
	)
	works := func(at, k string) bool {
		p, err := sharepoint.Try(a.ctx, at, k, version.Version)
		if err == nil {
			who = p
		}
		return err == nil
	}
	if a.has("stdin") {
		text, err := a.paste()
		if err != nil {
			return "", err
		}
		if host == "" {
			return "", &problem{code: misused, text: "with --stdin the address is needed", try: "spoondrive login contoso.sharepoint.com --stdin"}
		}
		if cookie, err = sharepoint.CookieFrom(text); err != nil {
			return "", err
		}
		if !works(host, cookie) {
			return "", &problem{code: needLogin, text: "the server does not take this cookie. It may be over already"}
		}
	} else {
		b, err := signin.Find(a.flags["browser"])
		if errors.Is(err, signin.ErrNoScreen) {
			return "", wrong("spoondrive help login", "%v", err)
		}
		if errors.Is(err, signin.ErrNoBrowser) {
			return "", wrong("spoondrive login --browser PATH", "%v", err)
		}
		if err != nil {
			return "", err
		}
		profiles, err := signin.Profiles(b, a.places.Browser())
		if err != nil {
			return "", err
		}
		a.wait("Window", "opening "+b.Name)
		w, err := signin.Open(b, profiles, signin.Start(host))
		if err != nil {
			return "", err
		}
		defer w.Close()
		a.line("Window", plain, "opened "+b.Name)
		a.wait("Sign-in", "waiting for you in the window")
		ctx, cancel := context.WithTimeout(a.ctx, signInTime)
		defer cancel()
		host, cookie, err = w.SignIn(ctx, host, works)
		if errors.Is(err, context.DeadlineExceeded) {
			return "", wrong("spoondrive login", "nobody signed in for %d minutes", int(signInTime.Minutes()))
		}
		if errors.Is(err, signin.ErrClosed) {
			return "", wrong("spoondrive login", "%v", err)
		}
		if err != nil {
			return "", err
		}
	}
	if err := a.sessions().Save(host, cookie); err != nil {
		return "", err
	}
	if err := a.remember(host, who); err != nil {
		return "", err
	}
	a.line("Sign-in", plain, person(who.Name, who.Email, host))
	// A drive that is up goes on with the new sign-in at once.
	if _, err := a.client.SignedIn(); err != nil && !errors.Is(err, service.ErrDown) {
		return "", err
	}
	return host, nil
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
			// The name may not be known this time, and it was the last.
			if one.Email == "" {
				one = c.Accounts[i]
			}
			c.Accounts[i] = one
			return nil
		}
		c.Accounts = append(c.Accounts, one)
		return nil
	})
	return err
}

// logout forgets the sign-ins and all that came with them.
func (a *app) logout([]string) error {
	c, err := config.Load(a.places)
	// Damaged settings name nobody, and everything goes all the same.
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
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
	errs = append(errs, config.SaveFound(a.places, config.Found{}))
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
		a.say("%s of copies are deleted from this disk.", bytes(had))
	}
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
	keep := config.LoadFound(a.places)
	// The libraries of the other servers stay as they were.
	keep.Libraries = slices.DeleteFunc(keep.Libraries, func(k config.Known) bool { return k.Host == host })
	keep.Libraries = append(keep.Libraries, found...)
	keep.At = a.now()
	if err := config.SaveFound(a.places, keep); err != nil {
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
