package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/version"
)

const (
	// look is how often the file with the sign-in and the settings are looked at. Neither asks a server.
	look = 5 * time.Second
	// soonest and latest are how long it takes until something that failed is tried again. It is
	// twice as long after each time.
	soonest, latest = 15 * time.Second, 10 * time.Minute
	// ask is how often the server is asked whether the sign-in still holds.
	ask = 10 * time.Minute
)

// foreground keeps the drive up until it is told to stop, and sees to what it was started with. It
// is what a container runs, and all other commands work beside it.
func (a *app) foreground(words []string) error {
	k := &keeper{names: words, file: a.flags["cookie"]}
	if len(words) > 0 {
		if err := filled("run", words); err != nil {
			return err
		}
	}
	if a.has("server") {
		host, err := sharepoint.ParseHost(a.flags["server"])
		if err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive help run"}
		}
		k.host = host
	}
	if a.has("server") != a.has("cookie") {
		return &problem{code: misused, text: "--server and --cookie go together", try: "spoondrive help run"}
	}
	if a.has("cache") {
		size, err := parseSize(a.flags["cache"])
		if err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive help run"}
		}
		if _, err := config.Change(a.places, func(c *config.Config) error { c.Copies = size; return nil }); err != nil {
			return err
		}
	}
	if err := a.possible(); err != nil {
		return err
	}
	k.log = service.OpenLog(a.places.Log())
	k.log.Out = a.out
	// What the commands say to a person has nobody to read it here.
	quiet := *a
	quiet.ui = &ui{out: io.Discard, err: io.Discard, now: time.Now}
	quiet.flags = map[string]string{}
	ctx, stop := context.WithCancel(a.ctx)
	quiet.ctx = ctx
	k.app = &quiet
	k.missing = words

	var done sync.WaitGroup
	done.Go(k.keep)
	err := service.Run(ctx, a.places, service.Options{Log: k.log, Others: a.has("others"), Missing: k.stillMissing, Ask: ask})
	stop()
	done.Wait()
	if errors.Is(err, service.ErrRunning) {
		return &problem{code: service.RunningCode, text: err.Error(), try: "spoondrive down"}
	}
	return err
}

// keeper signs in with a file and switches libraries on, for as long as the drive runs.
type keeper struct {
	*app
	log *service.Log
	// host and file are the server and the file with its Cookie header, or "".
	host, file string
	// names are the libraries that shall be on, or none when that is left to the commands.
	names []string

	signIn, libraries attempt

	mu      sync.Mutex
	missing []string
}

// attempt is something that is tried until it works.
type attempt struct {
	// for what it was tried last. Another file or another sign-in is tried at once.
	of   string
	wait time.Duration
	next time.Time
	// said is the last failure that the log has.
	said string
}

// due says whether it is time to try.
func (t *attempt) due(of string, now time.Time) bool {
	if t.of != of {
		*t = attempt{of: of}
	}
	return !now.Before(t.next)
}

// failed notes a failure, and returns whether it is another one than before.
func (t *attempt) failed(why string, now time.Time) bool {
	t.wait = min(max(2*t.wait, soonest), latest)
	t.next = now.Add(t.wait)
	news := why != t.said
	t.said = why
	return news
}

func (k *keeper) stillMissing() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.missing)
}

func (k *keeper) keep() {
	// The commands below tell the service what they did, so it has to be there.
	for tick := time.NewTicker(50 * time.Millisecond); ; {
		if _, err := k.client.Status(); err == nil {
			tick.Stop()
			break
		}
		select {
		case <-tick.C:
		case <-k.ctx.Done():
			return
		}
	}
	for tick := time.NewTicker(look); ; {
		k.enter()
		k.show()
		select {
		case <-tick.C:
		case <-k.ctx.Done():
			return
		}
	}
}

// given is the file that says which sign-in was taken from outside. SharePoint renews a sign-in
// that is in use, and after a new start the renewed one goes on, not the one that was given.
func (k *keeper) given() string { return filepath.Join(k.places.State, "given") }

// enter signs in with the file, whenever there is something new in it.
func (k *keeper) enter() {
	if k.file == "" {
		return
	}
	text, err := read(k.file)
	if err != nil {
		if k.signIn.due("", k.now()) && k.signIn.failed(err.Error(), k.now()) {
			k.log.Say("No sign-in: %v", err)
		}
		return
	}
	sum := sha256.Sum256([]byte(k.host + "\n" + text))
	name := hex.EncodeToString(sum[:])
	if was, err := os.ReadFile(k.given()); err == nil && string(was) == name {
		if _, err := k.sessions().Cookie(k.host); !errors.Is(err, sharepoint.ErrNoSession) {
			return
		}
	}
	if !k.signIn.due(name, k.now()) {
		return
	}
	who, err := k.take(text)
	if err == nil {
		err = place.Write(k.given(), []byte(name))
	}
	if k.ctx.Err() != nil {
		return
	}
	if err != nil {
		if k.signIn.failed(err.Error(), k.now()) {
			k.log.Say("No sign-in: %v", err)
		}
		return
	}
	k.signIn = attempt{}
	k.log.Say("Signed in: %s", person(who.Name, who.Email, k.host))
}

// take signs in with a Cookie header.
func (k *keeper) take(text string) (sharepoint.Person, error) {
	cookie, err := sharepoint.CookieFrom(text)
	if err != nil {
		return sharepoint.Person{}, fmt.Errorf("%s: %w", k.file, err)
	}
	who, err := sharepoint.Try(k.ctx, k.host, cookie, version.Version)
	if errors.Is(err, drive.ErrSignedOut) {
		return who, fmt.Errorf("%s does not accept the one in %s. It may have expired", bare(k.host), k.file)
	}
	if err != nil {
		return who, fmt.Errorf("%s does not answer", bare(k.host))
	}
	return who, k.settle(k.host, cookie, who)
}

// read returns a small file. A cookie is a few kilobytes, and more is a mistake.
func read(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return string(data), err
}

// show switches the libraries on that the drive was started with.
func (k *keeper) show() {
	if len(k.stillMissing()) == 0 {
		return
	}
	c, err := config.Load(k.places)
	if err != nil {
		return
	}
	// Without a sign-in no name can be looked up, and a new one is a reason to try at once.
	of := ""
	for _, one := range c.Accounts {
		if cookie, err := k.sessions().Cookie(one.Host); err == nil && !k.server(one.Host).SignedOut() {
			of += cookie
		}
	}
	if of == "" || !k.libraries.due(of, k.now()) {
		return
	}
	var want []config.Library
	var missing, why []string
	for _, name := range k.names {
		l, err := k.resolve(name)
		if k.ctx.Err() != nil {
			return
		}
		if err != nil {
			missing, why = append(missing, name), append(why, oneLine(err))
		} else if !slices.Contains(want, l) {
			want = append(want, l)
		}
	}
	// What was on before stays until all are known: one that cannot be looked up now may be among it.
	if _, err := k.put(want, len(missing) == 0); err != nil {
		missing, why = k.names, append(why, oneLine(err))
	} else if _, err := k.client.Reload(); err != nil {
		missing, why = k.names, append(why, oneLine(err))
	}
	k.mu.Lock()
	k.missing = missing
	k.mu.Unlock()
	if len(missing) == 0 {
		k.libraries = attempt{}
		return
	}
	if text := strings.Join(slices.Compact(why), ". "); k.libraries.failed(text, k.now()) {
		k.log.Say("Not on yet: %s", text)
	}
}
