package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

const (
	// look is how often the file with the sign-in and the settings are looked at. Neither asks a server.
	look = 5 * time.Second
	// soonest and latest are how long it takes until something that failed is tried again. It is
	// twice as long after each time.
	soonest, latest = 15 * time.Second, 10 * time.Minute
	// rare is that for a name which SharePoint does not know. Looking for it takes a request for every
	// site, thousands in a large company.
	rare = 6 * time.Hour
	// ask is how often the server is asked whether the sign-in still holds.
	ask = 10 * time.Minute
)

// foreground keeps the drive up until it is told to stop, and sees to what it was started with. It
// is what a container runs, and all other commands work beside it.
func (a *app) foreground(words []string) error {
	k := &keeper{names: words, file: a.flags["sign-in"], write: a.flags["write"], deletes: a.has("delete"), whole: a.flags["offline"]}
	who := mount.Who{Others: a.has("others")}
	if a.has("write") && strings.Trim(k.write, " /") == "" {
		return &problem{code: misused, text: "--write is empty", try: "spoondrive help run"}
	}
	if a.has("offline") && strings.Trim(k.whole, " /") == "" {
		return &problem{code: misused, text: "--offline is empty", try: "spoondrive help run"}
	}
	if k.deletes && k.write == "" {
		return &problem{code: misused, text: "--delete needs --write with the folder", try: "spoondrive help run"}
	}
	if k.deletes && a.has("never-delete") {
		return &problem{code: misused, text: "--delete and --never-delete do not go together", try: "spoondrive help run"}
	}
	if a.has("owner") {
		var err error
		if who.Owner, err = ownerOf(a.flags["owner"]); err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive help run"}
		}
	}
	if a.has("none") && len(words) > 0 {
		return &problem{code: misused, text: "--none and names do not go together", try: "spoondrive help run"}
	}
	if a.has("none") && k.write != "" {
		return &problem{code: misused, text: "--write needs the library of the folder, and --none leaves all out", try: "spoondrive help run"}
	}
	if a.has("none") && k.whole != "" {
		return &problem{code: misused, text: "--offline needs the library of the folder, and --none leaves all out", try: "spoondrive help run"}
	}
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
	if a.has("server") != a.has("sign-in") {
		return &problem{code: misused, text: "--server and --sign-in go together", try: "spoondrive help run"}
	}
	size := int64(0)
	if a.has("cache") {
		var err error
		if size, err = service.Size(a.flags["cache"]); err != nil {
			return &problem{code: misused, text: err.Error(), try: "spoondrive help run"}
		}
	}
	// This waits until no other drive runs, which would go by it.
	settings := func(c *config.Config) error {
		k.mu.Lock()
		k.missing, k.closed, k.away = words, k.write != "", k.whole != ""
		k.mu.Unlock()
		if size > 0 {
			c.Copies = size
		}
		if a.has("none") || len(words) > 0 {
			// What was taken out of the list goes at once, also while others in it cannot be looked up.
			c.On = slices.DeleteFunc(c.On, func(l config.Library) bool {
				return !slices.ContainsFunc(words, func(name string) bool { return mayMean(name, l) })
			})
			if k.write == "" {
				// This line says all that is on, and so also that nothing is open for changes.
				c.CloseAll()
			}
		}
		if c.OfflineBy != k.whole && (k.whole != "" || a.has("none") || len(words) > 0) {
			// The line names another folder than the last time. With the same one, what was kept stays, whatever its name is now. It can also be one that
			// somebody has chosen with offline on before, or the same with other letters, and that does not have to come again.
			c.KeepOnly(func(l config.Library, folder string) bool {
				return k.whole != "" && mayOpen(a.inside(*c, k.whole), l, folder)
			})
		}
		if k.write != "" {
			for _, l := range c.On {
				// If that cannot be read, nobody can say either what waits there.
				waits, _ := drive.Unsent(a.places.Outbox(l.ID()), c.Open(l))
				c.Refuse(l, slices.DeleteFunc(slices.Clone(c.Open(l)), func(p string) bool {
					return a.canMean(*c, k.write, l, p) ||
						// The command can have the place that this one has now. Nobody knows that before the server has said so, and what waits in it goes
						// there then.
						slices.ContainsFunc(waits, func(w drive.Change) bool { return drive.Inside([]string{p}, w.Path) })
				})...)
			}
			// What stays open until its folder has been found is for saving only.
			c.ByHand, c.Own, c.Delete = false, nil, nil
		}
		if a.has("never-delete") {
			c.Delete = nil
		}
		return nil
	}
	if err := a.possible(); err != nil {
		return err
	}
	if a.has("others") {
		if err := mount.ForOthers(); err != nil {
			return wrong(allowOthers, "%v", err)
		}
	}
	k.log = service.OpenLog(a.places.Log())
	out := newLines(a.out)
	defer out.end()
	k.log.Out = out
	// The terminal is closed, or whoever read the output is gone. The folder comes off in order all the
	// same. nohup has the first of the two ignored already.
	signal.Ignore(syscall.SIGPIPE)
	if !signal.Ignored(syscall.SIGHUP) {
		var release func()
		a.ctx, release = signal.NotifyContext(a.ctx, syscall.SIGHUP)
		defer release()
	}
	// What the commands say to a person has nobody to read it here.
	quiet := *a
	quiet.ui = &ui{out: io.Discard, err: io.Discard, now: time.Now}
	quiet.flags = map[string]string{}
	quiet.alone = true
	ctx, stop := context.WithCancel(a.ctx)
	quiet.ctx = ctx
	k.app = &quiet
	if c, err := config.Load(a.places); err == nil && len(c.Accounts) == 0 && k.file == "" {
		k.log.Say("Nobody is signed in yet. Next: %s", beside())
	}

	var done sync.WaitGroup
	done.Go(k.keep)
	err := service.Run(ctx, a.places, service.Options{Log: k.log, Routes: a.routes, Who: who, Missing: k.stillMissing, Settings: settings, NeverDelete: a.has("never-delete"), Ask: ask})
	stop()
	done.Wait()
	if errors.Is(err, service.ErrRunning) {
		return &problem{code: service.RunningCode, text: err.Error(), try: "spoondrive down"}
	}
	return err
}

// canMean says whether --write can mean a folder that is open. Somebody else can have given that another name since the last start, and it is the same
// folder. A link that is the same as the last time leads to the same one.
func (a *app) canMean(c config.Config, write string, l config.Library, p string) bool {
	in := a.inside(c, write)
	return write == c.Link || mayOpen(in, l, p) || mayOpen(in, l, c.Given(l, p))
}

// mayOpen says whether --write can mean a folder that was open before. What waits in it is sent as soon as the drive is up.
func mayOpen(write string, l config.Library, p string) bool {
	if !sharepoint.IsAddress(write) {
		return strings.EqualFold(strings.Trim(path.Clean("/"+write), "/"), path.Join(l.Name, p))
	}
	if sharepoint.SharedLink(sharepoint.Full(write)) != nil {
		// Where such a link leads is known only later, except for the one of the last time.
		return false
	}
	at, err := sharepoint.ParseLibrary(sharepoint.Full(write))
	return err == nil && at.Host == l.Host && strings.EqualFold(at.Root, path.Join(l.Root, p))
}

// ownerOf reads 1000 or 1000:100.
func ownerOf(text string) (*mount.Owner, error) {
	uid, gid, two := strings.Cut(text, ":")
	if !two {
		gid = uid
	}
	u, uerr := strconv.ParseUint(uid, 10, 32)
	g, gerr := strconv.ParseUint(gid, 10, 32)
	if uerr != nil || gerr != nil {
		return nil, fmt.Errorf("%q is not a user by number, such as 1000 or 1000:100", text)
	}
	return &mount.Owner{UID: uint32(u), GID: uint32(g)}, nil
}

// beside is how to run the commands while the drive runs in the foreground.
func beside() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		// Docker names the host after the container, but not one that is in the network of the host.
		name, err := os.Hostname()
		if mounts, _ := os.ReadFile("/proc/self/mountinfo"); containerIn(string(mounts)) != "" {
			name, err = containerIn(string(mounts)), nil
		}
		if err == nil {
			return "docker exec -it " + name + " spoondrive"
		}
	}
	return "spoondrive, in another terminal"
}

// ownFile is a file that Docker makes for each container, in a folder with the name of it.
var ownFile = regexp.MustCompile(`/containers/([0-9a-f]{12})[0-9a-f]{52}/hostname `)

// containerIn finds the name of the container that has these mounts, or "".
func containerIn(mounts string) string {
	if found := ownFile.FindStringSubmatch(mounts); found != nil {
		return found[1]
	}
	return ""
}

// mayMean says whether a name can be that of a library, as far as that is known without looking it up.
func mayMean(name string, l config.Library) bool {
	if !sharepoint.IsAddress(name) {
		return len(config.Match([]config.Known{{Library: l}}, name)) > 0
	}
	host, err := sharepoint.ParseHost(sharepoint.Full(name))
	return err == nil && host == l.Host
}

// lines writes to an output that may stop to take anything, as a terminal does after Ctrl-S. The
// drive goes on meanwhile, and what does not fit any more is in the log only.
type lines struct {
	waiting chan string
	last    chan struct{}
	written chan struct{}
}

func newLines(to io.Writer) *lines {
	l := &lines{waiting: make(chan string, 256), last: make(chan struct{}), written: make(chan struct{})}
	go func() {
		defer close(l.written)
		for {
			select {
			case text := <-l.waiting:
				_, _ = io.WriteString(to, text)
				continue
			default:
			}
			// Nothing waits now. A read that ends late may still have something to say after the end.
			select {
			case text := <-l.waiting:
				_, _ = io.WriteString(to, text)
			case <-l.last:
				return
			}
		}
	}()
	return l
}

func (l *lines) Write(p []byte) (int, error) {
	select {
	case l.waiting <- string(p):
	default:
	}
	return len(p), nil
}

// end waits for the last lines, unless nobody takes them.
func (l *lines) end() {
	close(l.last)
	select {
	case <-l.written:
	case <-time.After(time.Second):
	}
}

// keeper signs in with a file and switches libraries on, for as long as the drive runs.
type keeper struct {
	*app
	log *service.Log
	// host and file are the server and the file with its Cookie header, or "".
	host, file string
	// names are the libraries that shall be on, or none when that is left to the commands.
	names []string
	// write is the folder that shall be open for changes, or "" when that is left to the commands.
	write string
	// deletes is whether programs can also delete, move and rename in it.
	deletes bool
	// whole is the folder that shall be on this computer as a whole, or "" when that is left to the commands.
	whole string

	signIn, libraries, opening, staying attempt
	// noFolder is since when the server says that there is no folder with the name that the command line has.
	noFolder time.Time

	// in is the library with the folder that was opened, and at the path there. A logout closes it, and then it is opened again for
	// whoever signs in.
	in config.Library
	at string

	mu      sync.Mutex
	missing []string
	// closed is whether the folder has still to be opened. After "write on" or "write off" it has not: what somebody chose there
	// counts, until this starts anew.
	closed bool
	// away is whether whole has still to be looked up. What somebody chooses with offline on and offline off after that counts too, until this starts anew.
	away bool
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

// failed notes a failure, and returns whether it is another one than before. It is tried again after
// most at the latest.
func (t *attempt) failed(why string, now time.Time, most time.Duration) bool {
	t.wait = min(max(2*t.wait, soonest), most)
	t.next = now.Add(t.wait)
	news := why != t.said
	t.said = why
	return news
}

// stillMissing returns what is not as the command line says, with the folder that is not open.
func (k *keeper) stillMissing() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	all := slices.Clone(k.missing)
	if k.closed {
		all = append(all, k.write+" for changes")
	}
	if k.away {
		all = append(all, k.whole+" offline")
	}
	return all
}

// notOpen says whether the folder has to be opened.
func (k *keeper) notOpen(c config.Config) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case c.ByHand:
		k.closed = false
	case k.in != config.Library{}:
		// A library that somebody turned off is not missed.
		k.closed = slices.Contains(c.On, k.in) && !slices.Contains(c.Open(k.in), k.at)
	}
	return k.closed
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
		k.open()
		k.stay()
		select {
		case <-tick.C:
		case <-k.ctx.Done():
			return
		}
	}
}

// given is the file that says which sign-in was taken from outside. SharePoint renews a sign-in
// that is in use, and after a new start the renewed one goes on, not the one that was given.
//
// It has a sum of what was taken in one line, and the server in the next. After a logout there is
// "left" in front.
func (a *app) given() string { return filepath.Join(a.places.State, "given") }

const left = "left "

// leftOnPurpose keeps a file that was taken from being taken again. Only something new in it signs in
// after a logout.
func (a *app) leftOnPurpose() error {
	was, err := system.ReadFile(a.given())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || strings.HasPrefix(string(was), left) {
		return err
	}
	return place.Write(a.given(), []byte(left+string(was)))
}

// enter signs in with the file, whenever there is something new in it.
func (k *keeper) enter() {
	if k.file == "" {
		return
	}
	text, err := read(k.file)
	if err != nil {
		if k.signIn.due("", k.now()) && k.signIn.failed(err.Error(), k.now(), latest) {
			k.log.Say("No sign-in: %v", err)
		}
		return
	}
	sum := sha256.Sum256([]byte(text))
	name := hex.EncodeToString(sum[:]) + "\n" + k.host
	was, err := system.ReadFile(k.given())
	if _, before, _ := strings.Cut(string(was), "\n"); before != "" && before != k.host {
		// It was started for another server until now, and what came from that one goes.
		c, err := config.Load(k.places)
		if err := errors.Join(err, k.leave(c, before), os.Remove(k.given())); err != nil {
			k.log.Say("Not signed out of %s: %v", bare(before), err)
			return
		}
		k.log.Say("Signed out of %s", bare(before))
	}
	if err == nil && string(was) == left+name {
		return
	}
	if err == nil && string(was) == name {
		// It was taken, and what became of it since is newer. When that is gone or damaged, the file
		// is good for it once more.
		_, err := k.sessions().Cookie(k.host)
		c, cerr := config.Load(k.places)
		if err == nil && cerr == nil && slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return one.Host == k.host }) {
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
		if k.signIn.failed(err.Error(), k.now(), latest) {
			k.log.Say("No sign-in: %v", err)
		}
		return
	}
	k.signIn = attempt{}
	k.log.Say("Signed in: %s", person(who.Name, who.Email, k.host))
}

// take signs in with a Cookie header.
func (k *keeper) take(text string) (sharepoint.Person, error) {
	cookie, host, err := sharepoint.CookieFrom(text)
	if err != nil {
		return sharepoint.Person{}, fmt.Errorf("%s: %w", k.file, err)
	}
	if host != "" && host != k.host {
		return sharepoint.Person{}, fmt.Errorf("the sign-in in %s is for %s, and not for %s", k.file, bare(host), bare(k.host))
	}
	who, err := sharepoint.Try(k.ctx, k.host, cookie, version.Version)
	if errors.Is(err, drive.ErrSignedOut) {
		return who, fmt.Errorf("%s does not accept the one in %s. It may have expired", bare(k.host), k.file)
	}
	if err != nil {
		return who, errors.New(away(k.host, err))
	}
	return who, k.settle(k.host, cookie, who)
}

// read returns a small file. A cookie is a few kilobytes, and more is a mistake.
func read(name string) (string, error) {
	f, err := system.OpenAtOnce(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil || !i.Mode().IsRegular() {
		return "", errors.Join(fmt.Errorf("%s is not a file", name), err)
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return string(data), err
}

// open opens the folder for changes that the drive was started with, once its library is there. That others are not there
// yet is no reason to wait.
func (k *keeper) open() {
	c, err := config.Load(k.places)
	if k.write == "" || err != nil {
		return
	}
	in := func(one config.Account) bool { _, err := k.sessions().Cookie(one.Host); return err == nil }
	if !k.notOpen(c) {
		return
	}
	// Without a sign-in nothing can be looked up, and each library that comes on is a reason to try at once.
	of := k.write
	for _, l := range c.On {
		of += "\n" + l.ID()
	}
	if !slices.ContainsFunc(c.Accounts, in) || !k.opening.due(of, k.now()) {
		return
	}
	at, err := k.oneFolder(k.write, "write")
	gone := false
	if err != nil {
		// Nothing is called that any more, and the folder is open under the name that it has now.
		for _, l := range c.On {
			for _, p := range c.Open(l) {
				if mayOpen(k.inside(c, k.write), l, p) && c.Hidden(l, p) {
					at, gone, err = path.Join(l.Name, p), true, nil
				}
			}
		}
	}
	var moved []string
	if err == nil && !gone {
		k.lastTry(at)
		moved = k.movedTo(at)
	}
	// not is why it is not open for deleting, although the command line says so. Only a person gives that back.
	not := ""
	var l config.Library
	var p string
	if err == nil {
		// All that was open before and is not named any more is closed.
		_, err = config.Change(k.places, func(c *config.Config) error {
			found := false
			if l, p, found = inLibrary(c.On, at); !found {
				return errors.New("its library is not on")
			}
			c.Own = &config.Place{Library: l.ID(), Path: p}
			if c.ByHand {
				// Somebody chose others a moment ago.
				return nil
			}
			was := *c
			c.CloseAll()
			switch {
			case !k.deletes:
				c.Allow(l, p)
			case !c.Braked.IsZero():
				c.Allow(l, p)
				not = "too much was deleted at once"
			case c.SaveOnly:
				c.Allow(l, p)
				not = "somebody took that away"
			default:
				c.AllowDeleting(l, p)
			}
			c.Renamed(was, l, p, !gone)
			if !gone {
				// What waits in it is still there under the path that it had, and goes out from there.
				for _, f := range slices.Concat(moved, was.Same(l, p)) {
					if f = strings.TrimPrefix(f, l.Name+"/"); f != p {
						c.Follow(l, p, f)
						c.Meet(l, f, p)
					}
				}
			}
			if sharepoint.SharedLink(sharepoint.Full(k.write)) != nil {
				c.Link = k.write
			}
			return nil
		})
	}
	if err == nil {
		_, err = k.client.Closed()
	}
	if k.ctx.Err() != nil {
		return
	}
	if err != nil {
		if k.opening.failed(oneLine(err), k.now(), latest) {
			k.log.Say("%s is not open for changes yet: %s", k.write, oneLine(err))
		}
		k.closeOthers(err)
		return
	}
	k.opening, k.noFolder = attempt{}, time.Time{}
	if not != "" {
		k.log.Say("Nothing can be deleted in %s: %s. To go on: spoondrive write on --delete %s", at, not, quoted(at))
	}
	k.mu.Lock()
	k.in, k.at, k.closed = l, p, false
	k.mu.Unlock()
}

// stay has the folder be on this computer as a whole that the drive was started with, once its library is there.
func (k *keeper) stay() {
	k.mu.Lock()
	away := k.away
	k.mu.Unlock()
	c, err := config.Load(k.places)
	if !away || err != nil {
		return
	}
	// After a restart it is there already, also when somebody has given it another name since.
	if !c.KeptBy(k.whole) {
		// Each library that comes on is a reason to try at once.
		of := k.whole
		for _, l := range c.On {
			of += "\n" + l.ID()
		}
		if !slices.ContainsFunc(c.Accounts, func(one config.Account) bool { _, err := k.sessions().Cookie(one.Host); return err == nil }) || !k.staying.due(of, k.now()) {
			return
		}
		at, err := k.oneFolder(k.whole, "offline")
		if err == nil {
			_, err = config.Change(k.places, func(c *config.Config) error {
				l, p, found := inLibrary(c.On, at)
				if !found {
					return errors.New("its library is not on")
				}
				c.KeepBy(l, p, k.whole)
				return nil
			})
		}
		if err == nil {
			_, err = k.client.Reload()
		}
		if k.ctx.Err() != nil {
			return
		}
		if err != nil {
			if k.staying.failed(oneLine(err), k.now(), latest) {
				k.log.Say("%s is not offline yet: %s", k.whole, oneLine(err))
			}
			return
		}
		k.log.Say("%s: offline", at)
	}
	// From now on it is for offline on and offline off, until the next start.
	k.mu.Lock()
	k.away, k.staying = false, attempt{}
	k.mu.Unlock()
}

// patient is how long a folder that the command line names may be missing before all others are closed. A listing can be from before somebody has
// moved it there.
const patient = 10 * time.Second

// closeOthers closes the folders from the last start in which something waits, once it is clear that the command line does not mean one of those. What
// waits goes to where people find it.
func (k *keeper) closeOthers(why error) {
	p := (*problem)(nil)
	if !errors.As(why, &p) || !p.final && !strings.HasPrefix(p.text, "there is no \"") {
		// The server did not say anything about the folder.
		k.noFolder = time.Time{}
		return
	}
	if k.noFolder.IsZero() {
		k.noFolder = k.now()
	}
	if !p.final && k.now().Sub(k.noFolder) < patient {
		return
	}
	// others are those of a library that the command line cannot mean. The one that it names stays as it is: if somebody has deleted that, it can come back.
	others := func(c config.Config, l config.Library) []string {
		return slices.DeleteFunc(slices.Clone(c.Open(l)), func(f string) bool { return k.canMean(c, k.write, l, f) })
	}
	c, err := config.Load(k.places)
	if err != nil || c.ByHand || !slices.ContainsFunc(c.On, func(l config.Library) bool { return len(others(c, l)) > 0 }) {
		return
	}
	k.lastTry("")
	_, err = config.Change(k.places, func(c *config.Config) error {
		// Somebody can have chosen others a moment ago.
		for _, l := range c.On {
			if !c.ByHand {
				c.Refuse(l, others(*c, l)...)
			}
		}
		return nil
	})
	if err == nil {
		_, err = k.client.Closed()
	}
	if err != nil {
		k.log.Say("What was open for changes before could not be closed: %s", oneLine(err))
	}
}

// lastTry sends once more what waits in other open folders than this one, before those are closed. The reason for which SharePoint did not take it before
// can be gone.
func (k *keeper) lastTry(at string) {
	st, err := k.client.Status()
	if err != nil || !slices.ContainsFunc(writables(st), func(one writable) bool { return one.Path != at && one.Unsent > 0 }) {
		return
	}
	// What is not there after this is put where people find it, and the log says so.
	_, _ = k.client.Send(k.ctx, 20*time.Second)
}

// movedTo returns the folders that were open at the last start and that somebody has moved to this path. They are open only as long as something waits in
// them, and the drive can still be asking where they are.
func (k *keeper) movedTo(at string) []string {
	late := time.NewTimer(20 * time.Second)
	defer late.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err := k.client.Status()
		if err != nil {
			return nil
		}
		var all []string
		asks := false
		for _, one := range writables(st) {
			switch {
			case one.Path == at:
			case one.Now == at:
				all = append(all, one.Path)
			default:
				asks = asks || one.Unsent > 0 && slices.ContainsFunc(st.Libraries, func(l service.Library) bool { return slices.Contains(l.Looking, one.Path) })
			}
		}
		if !asks {
			return all
		}
		select {
		case <-tick.C:
		case <-late.C:
			return all
		case <-k.ctx.Done():
			return nil
		}
	}
}

// show switches the libraries on that the drive was started with.
func (k *keeper) show() {
	k.mu.Lock()
	all := len(k.missing) == 0
	k.mu.Unlock()
	if all {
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
	most := latest
	if k.now().Sub(config.LoadFound(k.places).At) < time.Minute {
		// All of them were just looked at, and it is not among them.
		most = rare
	}
	if text := strings.Join(slices.Compact(why), ". "); k.libraries.failed(text, k.now(), most) {
		k.log.Say("Not on yet: %s", text)
	}
}
