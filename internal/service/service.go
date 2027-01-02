// Package service is the part that stays: it keeps the folder on the system and answers the
// commands. It reads the settings and never writes them.
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// memory is how much of what was read last is kept at hand. The rest is on the disk.
const memory = 64 << 20

// ErrRunning means that another service of the same person runs.
var ErrRunning = errors.New("the drive is up already")

// RunningCode is what the program ends with then, so that the one who started it can tell.
const RunningCode = 4

// service is the running one.
type service struct {
	places   place.Places
	log      *Log
	since    time.Time
	sessions *sharepoint.Sessions
	copies   *drive.Copies
	memory   *drive.Memory
	folder   *mount.Mount
	missing  func() []string
	routes   func(*http.ServeMux)
	settings func(*config.Config) error
	// brake is asked before something is deleted.
	brake *brake
	// pairs are the files with two versions.
	pairs *pairs
	// neverDelete takes all folders for deleting out of the settings that are read.
	neverDelete bool

	ask   time.Duration
	again *Again
	// ctx ends with the service.
	ctx context.Context
	// stop ends the service, and stopping is set when a command wants that.
	stop     context.CancelFunc
	stopping atomic.Bool
	// ending is set when the folder is off for good, and only the rest is still to be done.
	ending atomic.Bool
	// stocking lets one at a time change which folders are kept on this computer. mu is not held for that.
	stocking sync.Mutex
	// stocked is closed when what is kept is as the settings say. Deleting a large folder takes a while. mu guards it.
	stocked chan struct{}
	// unkept says of a library why nothing can be kept of it, and tried is when somebody tried that again last. mu guards both.
	unkept map[string]error
	tried  time.Time
	// offered are the folders that Explorer offers to keep no more, as they were written last. Before the first time it is nil.
	offered []string
	// applying lets one change of the settings in at a time, so that the last one read is also the
	// last one that counts.
	applying sync.Mutex

	// mu guards the fields below.
	mu      sync.Mutex
	config  config.Config
	up      bool // after the settings were read for the first time
	servers map[string]*sharepoint.Server
	// left is what the file says about how many requests may go out, or nil before it was read.
	left map[string]sharepoint.Allowance
	// writing is held while that file is written, and is taken after mu.
	writing sync.Mutex
	// drives has those that were on since the start. The ones that are off are closed.
	drives map[string]*drive.Drive
	// shelves are the libraries that are on, for the drives, which ask about each other.
	shelves atomic.Pointer[[]shelf]
	// gone are the libraries of drives that are not in the folder any more. Something can still wait in them.
	gone map[string]config.Library
	// states are those that the log has already told about.
	states map[string]string
	// probed is when a server that was away was asked last.
	probed map[string]time.Time
	// waking counts those who ask a server since the computer woke up.
	waking map[string]int
	// agains are the new sign-ins, by server.
	agains map[string]*again
	// troubles are for a notification, or nil where nobody would see one.
	troubles *troubles
	// keeping is held by whoever writes down what is to outlive the service about them.
	keeping sync.Mutex
}

// Options are what a service in a container has, and one of a person mostly not.
type Options struct {
	// Log is where to say what happens, or nil for the usual file.
	Log *Log
	// Who gets at the folder beside the person who runs the service.
	Who mount.Who
	// Missing returns the names that should be on and are not.
	Missing func() []string
	// Routes adds what programs can ask for on the socket beside what the service answers by itself.
	Routes func(*http.ServeMux)
	// Settings changes the settings before anything starts, once it is sure that no other service runs,
	// and again when somebody starts over while it runs.
	Settings func(*config.Config) error
	// NeverDelete means that no folder is open for deleting, whatever the settings say.
	NeverDelete bool
	// Ask is how often a server is asked whether the sign-in still holds, or 0 for not at all. A
	// person finds out by reading, and what looks after a container cannot.
	Ask time.Duration
	// Warn tells a person about changes that SharePoint did not take, or that met those of somebody else, until ctx ends.
	// It is nil where nobody sits in front of the computer.
	Warn func(ctx context.Context, all []drive.Trouble) error
	// Again gets a new sign-in when one has ended, or is nil where nobody sits in front of the computer.
	Again *Again
	// Last is what takes a while at the end and has nothing to do with the folder, or nil.
	Last func()
}

// Run keeps the drive up until ctx ends or a command stops it.
func Run(ctx context.Context, p place.Places, o Options) error {
	if err := os.MkdirAll(p.State, 0o700); err != nil {
		return err
	}
	// The lock is gone with the process that has it, however that ends.
	lock, err := os.OpenFile(p.Lock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if mount.Lingers() {
			// The next service would find the letter taken. Both go with this process, which ends now.
			held.Store(lock)
			return
		}
		lock.Close()
	}()
	if err := system.TryLock(lock, false); err != nil {
		if errors.Is(err, system.ErrLocked) {
			return ErrRunning
		}
		return err
	}
	log := o.Log
	if log == nil {
		log = OpenLog(p.Log())
	}
	defer log.end()
	// Two shells can have different runtime folders in their environment. This tells all of them
	// where the socket is, and means nothing once the service is gone.
	if err := errors.Join(lock.Truncate(0), writeAt(lock, p.Socket)); err != nil {
		return err
	}
	// Libraries that are taken out of the settings here have their names in those from before.
	before, _ := config.Load(p)
	if o.Settings != nil {
		if _, err := config.Change(p, o.Settings); err != nil {
			return err
		}
	}
	err = run(ctx, p, log, before, o)
	if o.Last != nil {
		// Before the lock goes: whoever wants the next service starts it at that moment, and systemd starts none while this process is there.
		o.Last()
	}
	if err != nil {
		log.Say("The drive did not start: %v", err)
		return err
	}
	return nil
}

// held keeps the lock to the very end of the process. A file that nobody has any more is closed.
var held atomic.Pointer[os.File]

// Gone says whether no service runs any more. One that ends takes no more questions some moments before that.
func Gone(p place.Places) bool {
	lock, err := os.Open(p.Lock())
	if err != nil {
		return true
	}
	// The lock goes again with the file.
	defer lock.Close()
	return !errors.Is(system.TryLock(lock, true), system.ErrLocked)
}

func writeAt(f *os.File, text string) error {
	_, err := f.WriteAt([]byte(text), 0)
	return err
}

// keepWithin tells Go how much memory a container has, so that it collects before the system ends the
// service. By itself Go looks at the processors of a container only.
func keepWithin() {
	data, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil || os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	// Without a limit there is a word in the file.
	if most, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
		debug.SetMemoryLimit(most / 4 * 3)
	}
}

func run(ctx context.Context, p place.Places, log *Log, before config.Config, o Options) error {
	keepWithin()
	c, err := config.Load(p)
	if err != nil {
		return err
	}
	copies, err := drive.OpenCopies(p.Copies, c.Copies)
	if err != nil {
		// Without copies everything works, and only more slowly the second time.
		log.Say("No copies are kept: %v", err)
		copies = nil
	}
	ctx, stop := context.WithCancel(ctx)
	s := &service{places: p, log: log, missing: o.Missing, routes: o.Routes, settings: o.Settings, neverDelete: o.NeverDelete, ask: o.Ask, since: time.Now(), sessions: &sharepoint.Sessions{Path: p.Sessions()}, copies: copies, memory: drive.NewMemory(memory), stop: stop,
		servers: map[string]*sharepoint.Server{}, drives: map[string]*drive.Drive{}, gone: map[string]config.Library{}, states: map[string]string{}, probed: map[string]time.Time{},
		again: o.Again, agains: map[string]*again{}, ctx: ctx}
	s.brake, s.pairs = newBrake(p.Deleted(), time.Now, s.braked), openPairs(p.Conflicts())
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.note(true)
	}()
	// A browser that is signing in ends in order, and a notification does not stay behind.
	defer s.settled()
	if o.Warn != nil {
		s.troubles = newTroubles()
		warned := make(chan struct{})
		go func() { defer close(warned); s.warn(ctx, o.Warn) }()
		defer func() { <-warned }()
	}
	defer stop()
	if err := s.sessions.LockUp(); err != nil {
		log.Say("%v", err)
	}
	s.folder, err = mount.New(c.Folder, o.Who, s.trouble)
	if err != nil {
		return err
	}
	s.offers(c)
	defer func() {
		if !Installed(p) {
			// Nobody starts it again. With that, what Explorer offers would only say that there is no drive.
			if err := withdraw(); err != nil {
				log.Say("Explorer still has the entries of spoondrive in its menu: %v", err)
			}
		}
	}()
	if s.again != nil {
		s.recall()
	}
	// What libraries left that are not here any more, as when a container is started with others.
	saved, err := Rescue(p, before, c)
	for _, at := range saved {
		log.Say("A file that was not on SharePoint yet is now %s", p.Short(at))
	}
	if err != nil {
		log.Say("Not everything that is not on SharePoint yet could be put into %s: %v", p.Short(p.Unsent()), err)
	}
	s.apply(c)

	// The folder first and then the socket: a command that finds the socket finds the folder too.
	if err := os.MkdirAll(filepath.Dir(p.Socket), 0o700); err != nil {
		return errors.Join(err, s.folder.Close(true))
	}
	// What the last service left. This one has the lock, so nobody listens there.
	os.Remove(p.Socket)
	l, err := net.Listen("unix", p.Socket)
	if errors.Is(err, syscall.EINVAL) {
		// The system takes 107 letters, and only a home folder deep down gets there.
		err = fmt.Errorf("the path of %s is too long for the system. XDG_STATE_HOME can name a shorter place", p.Socket)
	}
	if err != nil {
		return errors.Join(err, s.folder.Close(true))
	}
	// The folder keeps others out already. This says so on the socket too.
	if err := os.Chmod(p.Socket, 0o600); err != nil {
		return errors.Join(err, l.Close(), s.folder.Close(true))
	}
	// What a command noted since the settings were read above found nobody to tell. From here on it
	// does, and waits until this is through.
	if _, err := s.reload(); err != nil {
		return errors.Join(err, l.Close(), s.folder.Close(true))
	}
	answers := s.handler()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if why := recover(); why != nil {
				s.trouble("", "", system.Caught(why))
				// The command hears that the connection broke off, and nothing is written twice.
				panic(http.ErrAbortHandler)
			}
		}()
		answers.ServeHTTP(w, r)
	})}
	go server.Serve(l)
	defer server.Close()
	log.Say("Up: %s with %d on, version %s", p.Short(c.Folder), len(c.On), version.Version)
	tell("READY=1")

	gone := make(chan struct{})
	go func() { s.folder.Wait(); close(gone) }()
	s.watch(ctx)
	watch := time.NewTicker(2 * time.Second)
	defer watch.Stop()
	var rounds atomic.Int64
	leaving := make(chan struct{})
	go guard(&rounds, leaving, s.give)
	looked, still := time.Now(), system.Stood()
	for {
		select {
		case <-ctx.Done():
			s.ending.Store(true)
			close(leaving)
			// The system shuts down or a command asked for it, and the programs were told before.
			if mount.On(c.Folder) != "" {
				if err := s.folder.Close(false); err != nil {
					err = s.folder.Close(true)
					if err != nil {
						log.Say("The folder stays: %v", err)
					}
				}
			}
			if !s.stopping.Load() {
				s.last()
			}
			s.remember()
			log.Say("Down")
			return nil
		case <-gone:
			if s.stopping.Load() {
				// The command still gets its answer, and then ctx ends.
				gone = nil
				continue
			}
			s.ending.Store(true)
			close(leaving)
			// Somebody took it off with another tool. The service has nothing left to do.
			s.remember()
			log.Say("Down: the folder was taken off the system")
			return nil
		case <-watch.C:
			at, stood := time.Now(), system.Stood()
			if gap := slept(looked, at); gap > 0 {
				s.woke(ctx, gap, stood-still)
			}
			looked, still = at, stood
			s.watch(ctx)
			s.folder.Rest()
			// systemd starts the service anew when it hears nothing for a minute. This is said here,
			// after the locks were taken, because a service that hangs hangs there.
			tell("WATCHDOG=1")
			rounds.Add(1)
		}
	}
}

// trouble writes a read that failed into the log.
func (s *service) trouble(library, file string, err error) {
	if library == "" {
		s.log.Again("%v", err)
		return
	}
	// Then no file can be read. A line for each would push out what the log says about the reason.
	if file == "" || errors.Is(err, drive.ErrSignedOut) || errors.Is(err, drive.ErrOffline) {
		s.log.Again("%s: %v", library, err)
		return
	}
	s.log.Again("%s/%s: %v", library, file, err)
}

// reload makes the folder what the settings say now.
func (s *service) reload() (Moved, error) {
	s.applying.Lock()
	defer s.applying.Unlock()
	s.mu.Lock()
	was := s.config
	s.mu.Unlock()
	c, err := config.Load(s.places)
	if _, gone := os.Stat(s.places.Config); err == nil && s.settings != nil && errors.Is(gone, os.ErrNotExist) {
		c, err = config.Change(s.places, func(c *config.Config) error {
			// It is mounted there, whatever is usual.
			c.Folder = s.folder.Folder()
			// An agent can start over too, and only a person lets programs delete again.
			c.Braked, c.BrakedIn, c.SaveOnly = was.Braked, was.BrakedIn, was.SaveOnly
			return s.settings(c)
		})
	}
	if err != nil {
		return Moved{}, err
	}
	return s.apply(c), nil
}

// signedInto says whether there is a sign-in for a server, also one that has ended meanwhile.
func (s *service) signedInto(host string) bool {
	_, err := s.sessions.Cookie(host)
	return !errors.Is(err, sharepoint.ErrNoSession) || errors.Is(err, sharepoint.ErrLocked)
}

// apply makes the folder what the settings say. It returns what was in folders that are closed now.
func (s *service) apply(c config.Config) (moved Moved) {
	if s.neverDelete {
		c.Delete = nil
	}
	s.unbrake(c)
	s.mu.Lock()
	before := s.config
	was := before.On
	s.config = c
	// after is what can take long, and nobody has to wait for that.
	var after []func() ([]string, error)
	first := false
	defer func() {
		// Nobody waits for that here: others change their settings meanwhile.
		done := make(chan struct{})
		s.stocked = done
		s.mu.Unlock()
		go func() {
			defer close(done)
			s.stock(first)
		}()
		var errs []error
		for _, f := range after {
			saved, err := f()
			moved.Files, errs = append(moved.Files, saved...), append(errs, err)
		}
		if err := errors.Join(errs...); err != nil {
			moved.Failed = strings.ReplaceAll(err.Error(), "\n", ". ")
		}
	}()
	if s.copies != nil {
		s.copies.Limit(c.Copies)
	}
	var all []mount.Library
	var on []shelf
	keep := map[string]bool{}
	for _, l := range c.On {
		id := l.ID()
		// Somebody signed out on purpose. An expired sign-in is another thing: it leaves the folder
		// as it is, for programs in the middle of a file.
		if !s.signedInto(l.Host) {
			continue
		}
		keep[id] = true
		if d := s.drives[id]; d != nil {
			d.Reopen()
		} else {
			d := drive.New(s.server(l.Host).Files(l.Root, l.Web), s.memory, s.copies, id)
			d.Name = l.Name
			d.Trouble = func(t drive.Trouble) {
				if t.Kept != "" {
					s.pairs.add(pair{id, t.Path, t.Kept, time.Now()})
				}
				if s.troubles != nil {
					s.troubles.add(d, l.Name, t)
				}
			}
			d.Brake, d.Others = brakes{s.brake, l.Name}, s.others
			d.Elsewhere = func(p string) string { return s.elsewhere(l, p) }
			d.Browses, d.Vague, d.Went = mount.Browses, mount.Vague, func(from, to string) { s.folder.Went(d, from, to) }
			d.Stands = func(p string) []string { return s.folder.Stands(d, p) }
			d.Renames = func(was []string, now string, open bool) { s.follow(l, was, now, open) }
			d.Another, d.Unused = func(p string, ours []string) { s.another(l, p, ours) }, func(p string) { s.outgrow(l, p) }
			d.Traded = func(one, other string) { s.trade(l, one, other) }
			s.drives[id] = d
			if kept := c.Kept(l); !s.up && len(kept) > 0 {
				// Before anybody sees the folder. A program that starts with the computer opens its files at once, and without a connection what is kept
				// here is all that there is. If that goes wrong, stock finds the same after this, and says it.
				_ = s.keeps(l, d, kept)
			}
		}
		after = append(after, s.open(l, s.drives[id], c.Open(l), c.Deletes(l)))
		on = append(on, shelf{l, s.drives[id]})
		all = append(all, mount.Library{Name: l.Name, Drive: s.drives[id]})
		// At the start all of them are new, and one line for the drive is enough.
		if s.up && !slices.Contains(was, l) {
			s.log.Say("%s: on", l.Name)
		}
		if s.up && !(slices.Equal(before.Open(l), c.Open(l)) && slices.Equal(before.Deletes(l), c.Deletes(l))) {
			// With the names that the commands show. One that nothing has any more would only make people wonder.
			gone := func(p string) bool { return c.Hidden(l, p) }
			s.log.Say("%s: %s", l.Name, openFor(slices.DeleteFunc(slices.Clone(c.Open(l)), gone), slices.DeleteFunc(slices.Clone(c.Deletes(l)), gone)))
		}
	}
	for _, l := range was {
		if !slices.Contains(c.On, l) {
			s.log.Say("%s: off", l.Name)
		}
		if s.drives[l.ID()] != nil && !keep[l.ID()] {
			s.gone[l.ID()] = l
		}
	}
	for id, l := range s.gone {
		if keep[id] {
			delete(s.gone, id)
			continue
		}
		// Each time, because it may not have worked before: a disk can be full.
		after = append(after, s.open(l, s.drives[id], nil, nil))
	}
	for id, d := range s.drives {
		if !keep[id] {
			// What is still on its way for it is not written to the disk any more. The drive stays for
			// the case that the library is switched on again.
			d.Close()
		}
	}
	first = !s.up
	s.shelves.Store(&on)
	s.folder.Set(all)
	s.signedOut()
	s.up = true
	return moved
}

// offers has the menu of Explorer fit to which folders are kept on this computer. Nobody else may be at it.
func (s *service) offers(c config.Config) {
	kept := []string{}
	for _, l := range c.On {
		for _, f := range c.Kept(l) {
			kept = append(kept, filepath.Join(c.Folder, filepath.FromSlash(path.Join(l.Name, f.Path))))
		}
	}
	if s.offered != nil && slices.Equal(s.offered, kept) {
		return
	}
	s.offered = kept
	if err := offer(c.Folder, kept); err != nil {
		// The policy of a company can be in the way, and the drive works without.
		s.log.Again("Explorer does not have all entries of spoondrive in its menu: %v", err)
	}
}

// settle waits until what is kept on this computer is as the settings say, so that the answer to a command has it too. Who is not patient goes on
// when that takes long.
func (s *service) settle(ctx context.Context, patient bool) {
	s.mu.Lock()
	done := s.stocked
	s.mu.Unlock()
	if done == nil {
		return
	}
	if !patient {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, moment)
		defer stop()
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// stock has the drives keep the folders on this computer that the settings say, and deletes what was kept of others. first is whether the drive has just
// started. mu is not held, because what goes on in a drive may need it.
func (s *service) stock(first bool) {
	// The last one of several sees the newest settings.
	s.stocking.Lock()
	defer s.stocking.Unlock()
	s.mu.Lock()
	c, drives := s.config, maps.Clone(s.drives)
	here := map[string]bool{}
	for _, l := range c.On {
		here[l.ID()] = s.signedInto(l.Host)
	}
	s.mu.Unlock()
	s.offers(c)
	failed := func(name string, err error) {
		if err != nil {
			s.log.Again("%s: nothing is kept on this computer: %v", name, err)
		}
	}
	s.mu.Lock()
	before, unkept := s.unkept, map[string]error{}
	s.mu.Unlock()
	for _, l := range c.On {
		// Whoever signs out deletes what was kept, and says how much it was.
		if d := drives[l.ID()]; d != nil && here[l.ID()] {
			err := s.keeps(l, d, c.Kept(l))
			if err == nil {
				continue
			}
			if unkept[l.ID()] = err; before[l.ID()] == nil || before[l.ID()].Error() != err.Error() {
				// The log has it once, and not each time that somebody tries again.
				failed(l.Name, err)
			}
		}
	}
	s.mu.Lock()
	s.unkept = unkept
	s.mu.Unlock()
	for id, d := range drives {
		if _, on := here[id]; !on {
			failed(d.Name, d.Keeps(s.places.Kept(id), nil, nil, nil))
		}
	}
	if first {
		// The drive can have been down when somebody turned a library off.
		var wanted []string
		for _, l := range c.On {
			if len(c.Kept(l)) > 0 {
				wanted = append(wanted, l.ID())
			}
		}
		_, err := EmptyKept(s.places, wanted)
		failed("The start", err)
	}
}

// Unusable is how the reason begins when a library cannot keep anything because of the disk of this computer.
const Unusable = "the folder for it on this disk cannot be used: "

// keeps has the drive of a library keep these folders on this computer.
func (s *service) keeps(l config.Library, d *drive.Drive, folders []drive.Stocked) error {
	// Somebody can have turned it off at the moment when this is found out, and then it is no news.
	note := func(f func(c *config.Config) bool) {
		if err := s.names(f); err != nil {
			s.log.Again("%s: what is known of the folders that stay on this computer could not be noted in the settings: %v", l.Name, err)
		}
	}
	return d.Keeps(s.places.Kept(l.ID()), folders, func(id, now string) {
		note(func(c *config.Config) bool { return c.KeepMoved(l, id, now) })
		s.log.Say("%s: a folder that stays on this computer is %s now", l.Name, now)
	}, func(p, id string) { note(func(c *config.Config) bool { return c.KeepNumbered(l, p, id) }) })
}

// dropKept deletes what was kept on this computer of the libraries that are off or in which nobody is signed in, and returns how many bytes that were.
func (s *service) dropKept() (int64, error) {
	s.stocking.Lock()
	defer s.stocking.Unlock()
	s.mu.Lock()
	var stays []string
	drives := maps.Clone(s.drives)
	for _, l := range s.config.On {
		if s.signedInto(l.Host) {
			stays = append(stays, l.ID())
		}
	}
	s.mu.Unlock()
	var errs []error
	had := int64(0)
	for id, d := range drives {
		if !slices.Contains(stays, id) {
			bytes, err := d.KeepsNoMore(s.places.Kept(id))
			had, errs = had+bytes, append(errs, err)
		}
	}
	bytes, err := EmptyKept(s.places, stays)
	return had + bytes, errors.Join(append(errs, err)...)
}

// EmptyKept deletes what was kept on this computer of all libraries but those with these IDs, and returns how many bytes that were. No drive may have the
// others open. It does not look into the settings: if these cannot be read at this moment, nothing would be wanted.
func EmptyKept(p place.Places, wanted []string) (bytes int64, err error) {
	dirs, err := os.ReadDir(p.AllKept())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return 0, err
	}
	stays := map[string]bool{}
	for _, id := range wanted {
		stays[filepath.Base(p.Kept(id))] = true
	}
	var errs []error
	for _, d := range dirs {
		// Only what looks like ours.
		if stays[d.Name()] || !d.IsDir() || len(d.Name()) != 16 {
			continue
		}
		had, err := drive.EmptyStock(filepath.Join(p.AllKept(), d.Name()))
		bytes, errs = bytes+had, append(errs, err)
	}
	_ = os.Remove(p.AllKept())
	return bytes, errors.Join(errs...)
}

// errAsItIs means that there is nothing to change in the settings.
var errAsItIs = errors.New("it is as it was")

// follow keeps a folder open that somebody else has given another name, or one above it. A person has opened it, and it is the same one in the
// same place. If it is where something is open already, only its names are noted.
func (s *service) follow(l config.Library, was []string, now string, open bool) {
	said := false
	if err := s.names(func(c *config.Config) (news bool) {
		if !open {
			// Somebody can have closed it a moment ago.
			news = c.Follow(l, was[0], now)
			said = news
		}
		for _, one := range was {
			news = c.Meet(l, one, now) || news
		}
		return news
	}); err != nil {
		s.log.Again("%s: %s is %s now, and that could not be noted in the settings: %v", l.Name, was[0], now, err)
		return
	}
	for _, one := range was {
		s.pairs.follow(l.ID(), one, now)
	}
	if said {
		s.log.Say("%s: %s has another name on SharePoint, and is open for changes as %s now", l.Name, was[0], now)
	}
}

// trade notes that two folders which are open have got the names of each other.
func (s *service) trade(l config.Library, one, other string) {
	if err := s.names(func(c *config.Config) bool { c.Trade(l, one, other); return true }); err != nil {
		s.log.Again("%s: %s and %s have got the names of each other, and that could not be noted in the settings: %v", l.Name, one, other, err)
	}
}

// another notes that another folder has the name of one that is open. If a person has given that name, both are open from now on. With ours, the other
// one is open too, under these paths, and nothing is closed because of that.
func (s *service) another(l config.Library, p string, ours []string) {
	if err := s.names(func(c *config.Config) bool {
		if len(ours) > 0 {
			return c.Hand(l, p, ours)
		}
		return c.Outgrow(l, p) || c.Part(l, p)
	}); err != nil {
		s.log.Again("%s: another folder is called %s now, and that could not be noted in the settings: %v", l.Name, p, err)
	}
}

// outgrow closes a folder that is open only because one that a person has opened was called like that for some time. The name that they gave stays
// open, for a folder that is called so some day.
func (s *service) outgrow(l config.Library, p string) {
	if err := s.names(func(c *config.Config) bool { return c.Outgrow(l, p) }); err != nil {
		s.log.Again("%s: %s is not called that any more, and could not be closed: %v", l.Name, p, err)
	}
}

// names changes under which names the folders are open that a person has opened. change says whether there is anything to change.
func (s *service) names(change func(*config.Config) bool) error {
	s.mu.Lock()
	was := s.config
	s.mu.Unlock()
	if !change(&was) {
		// The drive asks often, and nobody has to read or write the settings for that.
		return nil
	}
	_, err := config.Change(s.places, func(c *config.Config) error {
		if !change(c) {
			return errAsItIs
		}
		return nil
	})
	if errors.Is(err, errAsItIs) {
		return nil
	}
	if err == nil {
		_, err = s.reload()
	}
	return err
}

// openFor says for the log what can be changed in a library.
func openFor(folders, deletes []string) string {
	in := func(folders []string) string {
		if slices.Contains(folders, "") {
			return ""
		}
		return " in " + strings.Join(folders, ", ")
	}
	switch {
	case len(folders) == 0:
		return "for reading only"
	case len(deletes) == 0:
		return "open for changes" + in(folders)
	case slices.Equal(folders, deletes):
		return "open for changes and for deleting" + in(folders)
	}
	return "open for changes" + in(folders) + ", and for deleting" + in(deletes)
}

// shelf is a library that is on.
type shelf struct {
	config.Library
	drive *drive.Drive
}

// others are the drives of all libraries that are on.
func (s *service) others() (all []*drive.Drive) {
	if on := s.shelves.Load(); on != nil {
		for _, one := range *on {
			all = append(all, one.drive)
		}
	}
	return all
}

// elsewhere returns where a place in a library also shows up, because another one that is on is a folder of the same library, or
// has it in it. Who deletes there would delete it in both. Drives ask with a lock of their own, and so this takes none.
func (s *service) elsewhere(l config.Library, p string) string {
	on := s.shelves.Load()
	if on == nil {
		return ""
	}
	at := strings.ToLower(path.Join(l.Root, p))
	for _, one := range *on {
		if one.ID() == l.ID() || !strings.EqualFold(one.Host, l.Host) {
			continue
		}
		root := strings.ToLower(one.Root)
		switch {
		case at == root || strings.HasPrefix(root, at+"/"):
			return one.Name
		case strings.HasPrefix(at, root+"/"):
			// The letters may have other lengths in lower case, and the path is only for people to read.
			return path.Join(one.Name, strings.TrimPrefix(at, root+"/"))
		}
	}
	return ""
}

// open opens folders of a library for changes, some of them for deleting too, and closes all others. It returns what is left to do after that, without the lock:
// what waits in those that are closed now goes to a place where people find it. mu is held.
func (s *service) open(l config.Library, d *drive.Drive, folders, deletes []string) (after func() ([]string, error)) {
	tell := func(format string, args ...any) { s.log.Say(l.Name+": "+format, args...) }
	if err := d.Allow(folders, s.places.Outbox(l.ID()), func(format string, args ...any) { tell("%s", fmt.Sprintf(format, args...)) }); err != nil {
		tell("nothing can be changed: %v", err)
		return func() ([]string, error) { return nil, nil }
	}
	d.AllowDeleting(deletes)
	return func() ([]string, error) {
		saved, err := d.Rescue(filepath.Join(s.places.Unsent(), filepath.FromSlash(l.Name)))
		for _, at := range saved {
			tell("a file that was not on SharePoint yet is now %s", s.places.Short(at))
		}
		if err != nil {
			tell("not everything that is not on SharePoint yet could be put into %s: %v", s.places.Short(s.places.Unsent()), err)
		}
		return saved, err
	}
}

// retry has all drives of a server go on at once, now that it is there again. mu is held.
func (s *service) retry(host string) {
	for _, l := range s.config.On {
		if d := s.drives[l.ID()]; d != nil && l.Host == host {
			d.Awake()
		}
	}
}

// send sends all that is whole, and returns what SharePoint does not have when ctx ends or nothing more can go.
func (s *service) send(ctx context.Context) []drive.Change {
	s.mu.Lock()
	all := slices.Collect(maps.Values(s.drives))
	s.mu.Unlock()
	var wait sync.WaitGroup
	for _, d := range all {
		wait.Go(func() { d.Settle(ctx) })
	}
	wait.Wait()
	return s.status().Unsent()
}

// mayClose is how long somebody who wants everything sent waits for programs to close what they have written. Windows can take a moment to
// say that a program has done so.
const mayClose = 15 * time.Second

// sendAll is send for somebody who waits for that, and may have saved a file just now.
func (s *service) sendAll(ctx context.Context) []drive.Change {
	left := s.send(ctx)
	open := func(c drive.Change) bool { return c.Open }
	if !slices.ContainsFunc(left, open) {
		return left
	}
	soon, cancel := context.WithTimeout(ctx, mayClose)
	defer cancel()
	for slices.ContainsFunc(left, open) {
		select {
		case <-soon.Done():
			if ctx.Err() != nil {
				// Another try would only take away why the others are here still.
				return s.status().Unsent()
			}
			// That one takes longer, and others may have been closed meanwhile.
			return s.send(ctx)
		case <-time.After(100 * time.Millisecond):
		}
		left = s.status().Unsent()
	}
	return s.send(ctx)
}

// atTheEnd is how long the service goes on sending when it is told to end. The rest stays on the disk for the next time.
const atTheEnd = 5 * time.Second

// mostKeeping is how long it waits for the disk after that.
const mostKeeping = 3 * time.Second

// last sends what can go before the end, and says for the log what stays.
func (s *service) last() (left int) {
	ctx, cancel := context.WithTimeout(context.Background(), atTheEnd)
	defer cancel()
	if left = len(s.send(ctx)); left > 0 {
		s.log.Say("%d not on SharePoint yet. This goes on when the drive is up again", left)
	}
	return left
}

// remember has each library put on the disk what the next start has to know. A disk that hangs does not keep the service from its end.
func (s *service) remember() {
	s.mu.Lock()
	var all []func()
	for _, d := range s.drives {
		all = append(all, d.Keep)
	}
	s.mu.Unlock()
	within(mostKeeping, all)
}

// within does several things at the same time and returns when all are done, or when that takes too long.
func within(most time.Duration, all []func()) {
	var wait sync.WaitGroup
	for _, do := range all {
		wait.Go(do)
	}
	done := make(chan struct{})
	go func() {
		wait.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(most):
	}
}

// server returns the way to a server. All libraries on it share one. mu is held.
func (s *service) server(host string) *sharepoint.Server {
	if s.servers[host] == nil {
		c := sharepoint.NewServer(host, s.sessions, version.Version)
		c.Help = func() <-chan struct{} { return s.help(host) }
		c.Alone = func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.config.Again() == config.AgainOff
		}
		s.resume(host, c)
		s.servers[host] = c
	}
	return s.servers[host]
}

// nap is what counts as sleep between two looks at the clock that are 2 seconds apart.
const nap = 30 * time.Second

// slept says for how long the computer slept between two looks at the clock on the wall. A virtual machine that was stopped has no other
// one that shows it. That somebody has set the clock ahead looks the same, and to ask the servers once more does no harm.
func slept(before, now time.Time) time.Duration {
	if gap := now.Round(0).Sub(before.Round(0)); gap >= nap {
		return gap
	}
	return 0
}

// waits are the pauses between the tries to reach a server after the computer slept. A wireless network takes some seconds to come back.
// After the last one the usual pace is good enough.
var waits = []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second, 10 * time.Second}

// woke goes on after the computer slept. It does not wait for a server. stood is for how long the clock of this program stood still, which
// is less than gap when somebody has set the other one.
func (s *service) woke(ctx context.Context, gap, stood time.Duration) {
	s.log.Say("Awake again after %s", gap.Round(time.Second))
	s.mu.Lock()
	defer s.mu.Unlock()
	for host, c := range s.servers {
		c.Awake(stood)
		// This does the asking for now, and until it has an answer nobody says that the server is back.
		if s.waking == nil {
			s.waking = map[string]int{}
		}
		s.waking[host]++
		go func() {
			back := s.reach(ctx, c)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.waking[host]--
			s.probed[host] = time.Now()
			if back {
				s.retry(host)
			}
		}()
	}
}

// reach asks a server until it answers, or until the usual pace is good enough, and says whether it did.
func (s *service) reach(ctx context.Context, c *sharepoint.Server) bool {
	for _, wait := range waits {
		if !linger(ctx, wait) {
			return false
		}
		if _, _ = c.Me(ctx, ""); !c.Offline() {
			return true
		}
	}
	return false
}

// state says how it stands with a server. mu is held.
func (s *service) state(host string) (string, time.Duration) {
	switch c := s.server(host); {
	case c.SignedOut():
		return SignedOut, 0
	case c.Resting() > 0:
		return Resting, c.Resting()
	case c.Offline():
		return Offline, 0
	case s.ask > 0 && !c.Asked():
		return Checking, 0
	}
	return Good, 0
}

// watch tells the log when a server comes or goes.
func (s *service) watch(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.drives {
		d.Rest()
	}
	s.memory.Rest()
	s.note(false)
	if len(s.unkept) > 0 && time.Since(s.tried) > retry {
		// The disk can be right again by now, and nobody changes the settings for that.
		s.tried = time.Now()
		go s.stock(false)
	}
	for host, c := range s.servers {
		if s.waking[host] > 0 {
			continue
		}
		state, wait := s.state(host)
		// Nobody may be reading, and then nothing else would find out that it is back, or that a sign-in
		// was refused for a moment only.
		if ago := time.Since(s.probed[host]); state == Offline && ago > 15*time.Second || s.ask > 0 && ago > s.ask {
			s.probed[host] = time.Now()
			go c.Me(ctx, "")
		}
		was, known := s.states[host]
		if was == state || state == Checking || !known && state == Good {
			continue
		}
		s.states[host] = state
		switch state {
		case SignedOut:
			s.log.Say("Signed out of %s", bare(host))
		case Offline:
			s.log.Say("No answer from %s", bare(host))
		case Resting:
			// It can have asked for it before this start.
			s.log.Say("%s asked for a pause, which ends in %d s", bare(host), int(wait.Seconds())+1)
		case Good:
			s.log.Say("%s is back", bare(host))
			s.retry(host)
		}
	}
}

// bare is a server without the https://.
func bare(host string) string { return host[strings.LastIndexByte(host, '/')+1:] }

// status says how everything stands.
func (s *service) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	has, limit := s.copies.Size()
	// Where it is, also when the settings name another one since.
	folder := s.config.Folder
	if s.folder != nil {
		folder = s.folder.Folder()
	}
	st := Status{Version: version.Version, Commit: version.Commit, Running: true, Since: seconds(s.since), Folder: folder,
		Socket: s.places.Socket, Renew: s.config.Again(),
		Copies: Copies{Folder: s.places.Copies, Bytes: has, Limit: limit}, Accounts: []Account{}, Libraries: []Library{}}
	st.Ending = s.stopping.Load() || s.ending.Load()
	st.NeverDelete, st.Braked, st.BrakedIn = s.neverDelete, s.config.Braked, s.config.BrakedIn
	if s.missing != nil {
		st.Foreground, st.Missing = true, s.missing()
	}
	states := map[string]string{}
	for _, a := range s.config.Accounts {
		state, wait := s.state(a.Host)
		states[a.Host] = state
		lately, most := s.server(a.Host).Requests()
		st.Accounts = append(st.Accounts, Account{Host: a.Host, Name: a.Name, Email: a.Email, State: state, Wait: int(wait.Seconds()), Requests: lately, Allowed: most})
	}
	for _, l := range s.config.On {
		// Programs that read this want a list of files, also an empty one.
		one := NewLibrary(s.config, l, folder, states[l.Host])
		if d := s.drives[l.ID()]; d != nil {
			one.Changes = append(one.Changes, d.Changes()...)
			for i := range one.Changes {
				one.Changes[i].Since = seconds(one.Changes[i].Since)
			}
			have := d.Stocks()
			for i, f := range s.config.Kept(l) {
				// The settings say which there are, and the drive how far each is. It can be a moment behind.
				k, why := &one.Offline[i], s.unkept[l.ID()]
				switch j := slices.IndexFunc(have, func(one drive.Stock) bool { return one.Path == f.Path }); {
				case j >= 0:
					*k = have[j]
					// Two can have the same name for a while, when one of them has taken it over. Each is told once.
					have = slices.Delete(have, j, j+1)
					k.Path, k.Checked = path.Join(l.Name, k.Path), seconds(k.Checked)
				case !s.signedInto(l.Host):
					k.Why = "nobody is signed in"
				case why != nil:
					k.Why = Unusable + why.Error()
				default:
					// It is about to begin.
					k.Stage, k.Why = drive.Counting, ""
				}
			}
			one.Pace, one.Files = d.Pace(), append(one.Files, d.Readings()...)
			one.Pace.Last = seconds(one.Pace.Last)
			for i := range one.Files {
				one.Files[i].Last = seconds(one.Files[i].Last)
			}
			for f, now := range d.MovedAway() {
				p := path.Join(l.Name, f)
				if !slices.Contains(one.Write, p) && !slices.Contains(one.Delete, p) {
					continue
				}
				if one.Moved == nil {
					one.Moved = map[string]string{}
				}
				if one.Moved[p] = path.Join(l.Name, now); d.Taken(f) {
					one.Taken = append(one.Taken, p)
				}
			}
			slices.Sort(one.Taken)
			for _, p := range d.Looking() {
				if p = path.Join(l.Name, p); slices.Contains(one.Write, p) || slices.Contains(one.Delete, p) {
					one.Looking = append(one.Looking, p)
				}
			}
		} else {
			for i := range one.Offline {
				one.Offline[i].Why = "nobody is signed in"
			}
		}
		if s.drives[l.ID()] != nil {
			// That one has said it.
		} else if waits, err := drive.Unsent(s.places.Outbox(l.ID()), s.config.Open(l)); err == nil {
			// Nobody is signed in there.
			one.Changes = append(one.Changes, waits...)
		}
		if one.State == Good || one.State == "" {
			one.State = On
			if one.Pace.Speed > 0 {
				one.State = Reading
			}
			if d := s.drives[l.ID()]; d != nil && d.Barred() {
				if one.State = NoAccess; l.Single() && d.Missing() {
					// Somebody can have given it another name, and then the way on is its new address.
					one.State = NotThere
				}
				// Whoever asks once more hears whether that has changed.
				go d.Knock(s.ctx)
			}
		}
		st.Libraries = append(st.Libraries, one)
	}
	st.Conflicts = s.conflicts()
	for id, l := range s.gone {
		if d := s.drives[id]; d != nil {
			st.Stuck = append(st.Stuck, stuck(l.Name, d.Changes())...)
		}
	}
	st.Stuck = append(st.Stuck, Stuck(s.places, s.config, s.outboxes())...)
	return st
}

// look finds out whether folders are still there that are on by their own address, for somebody who asks how things are. No listing above them says that
// one has gone, and a program may not have looked into it for long.
func (s *service) look(ctx context.Context) {
	s.mu.Lock()
	var all []*drive.Drive
	for _, l := range s.config.On {
		if d := s.drives[l.ID()]; d != nil && l.Single() && !d.Barred() {
			all = append(all, d)
		}
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wait sync.WaitGroup
		for _, d := range all {
			// It goes on when nobody waits any more, and the next one who asks hears of it.
			wait.Go(func() { d.Check(drive.Unattended(s.ctx)) })
		}
		wait.Wait()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
	case <-ctx.Done():
	}
}

// outboxes are those that a drive has open. mu is held.
func (s *service) outboxes() (all []string) {
	for id := range s.drives {
		all = append(all, s.places.Outbox(id))
	}
	return all
}

// clear tries once more to take out what earlier runs left of libraries that have no drive now.
func (s *service) clear() (moved Moved) {
	s.applying.Lock()
	defer s.applying.Unlock()
	s.mu.Lock()
	c, but := s.config, s.outboxes()
	s.mu.Unlock()
	saved, err := rescue(s.places, c, c, but)
	for _, at := range saved {
		s.log.Say("A file that was not on SharePoint yet is now %s", s.places.Short(at))
	}
	if moved.Files = saved; err != nil {
		moved.Failed = strings.ReplaceAll(err.Error(), "\n", ". ")
	}
	return moved
}

// seconds is a time as the answers have it.
func seconds(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// Send answers a request with JSON.
func Send(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	e := json.NewEncoder(w)
	// Names have '&' in them, and this is not for a web page.
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
}

// Form reads the parameters of a request into r.Form. What is in another body would be passed over,
// and without it a request can mean everything.
func Form(r *http.Request) error {
	form := strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded")
	if r.ContentLength != 0 && (r.Method != http.MethodPost && r.Method != http.MethodPut || !form) {
		return errors.New("the parameters go into the query, or for POST and PUT into a form")
	}
	return r.ParseForm()
}

// yes says whether a parameter of a request is true. Any other parameter, or one that is neither true
// nor false, is refused. Without a name, all are.
func yes(w http.ResponseWriter, r *http.Request, name string) (is, ok bool) {
	if !only(w, r, name) {
		return false, false
	}
	if text, there := r.Form[name]; there {
		var err error
		if is, err = strconv.ParseBool(text[0]); err != nil {
			refuse(w, name+" has to be true or false")
			return false, false
		}
	}
	return is, true
}

// only reads what came with a request, and refuses it when there is more than these parameters.
func only(w http.ResponseWriter, r *http.Request, names ...string) bool {
	if err := Form(r); err != nil {
		refuse(w, err.Error())
		return false
	}
	for given := range r.Form {
		if !slices.Contains(names, given) {
			refuse(w, fmt.Sprintf("%s %s has no parameter %q", r.Method, r.URL.Path, given))
			return false
		}
	}
	return true
}

func refuse(w http.ResponseWriter, why string) {
	Send(w, http.StatusBadRequest, map[string]string{"error": why, "kind": "usage", "try": "GET /api"})
}

// handler answers the commands and other programs. The socket stands in a folder that only its owner
// can enter.
func (s *service) handler() http.Handler {
	m := http.NewServeMux()
	send := Send
	fault := func(w http.ResponseWriter, err error) {
		send(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error(), "kind": "failed"})
	}
	if s.routes != nil {
		s.routes(m)
	}
	s.answering(m)
	m.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := yes(w, r, ""); ok {
			s.look(r.Context())
			send(w, http.StatusOK, s.status())
		}
	})
	// The settings changed, or with ?signed-in=SERVER somebody signed in there.
	// With ?kept=true the answer comes when nothing is left on the disk of folders that nobody keeps any more.
	m.HandleFunc("POST /api/reload", func(w http.ResponseWriter, r *http.Request) {
		if !only(w, r, "signed-in", "kept") {
			return
		}
		patient := false
		if text := r.Form.Get("kept"); text != "" {
			var err error
			if patient, err = strconv.ParseBool(text); err != nil {
				refuse(w, "kept has to be true or false")
				return
			}
		}
		s.mu.Lock()
		at := r.Form.Get("signed-in")
		for host, server := range s.servers {
			// "1" is what commands before 0.4.0 say, and means all.
			if at == host || at == "1" {
				server.SignedIn()
				s.retry(host)
			}
		}
		s.mu.Unlock()
		moved, err := s.reload()
		if err != nil {
			fault(w, err)
			return
		}
		s.settle(r.Context(), patient)
		s.signedIn()
		// Somebody can have signed out, and then nothing is remembered.
		s.keep()
		st := s.status()
		if len(moved.Files) > 0 || moved.Failed != "" {
			st.Moved = &moved
		}
		send(w, http.StatusOK, st)
	})
	m.HandleFunc("DELETE /api/copies", func(w http.ResponseWriter, r *http.Request) {
		if !only(w, r) {
			return
		}
		had := int64(0)
		if s.copies != nil {
			had = s.copies.Clear()
		}
		// What is kept of folders is not among them, as long as somebody is signed in there.
		kept, err := s.dropKept()
		if err != nil {
			s.log.Again("What was kept on this computer could not be deleted: %v", err)
		}
		had += kept
		send(w, http.StatusOK, map[string]int64{"bytes": had})
	})
	// Sends what was changed at once, and waits until SharePoint has it.
	m.HandleFunc("POST /api/send", func(w http.ResponseWriter, r *http.Request) {
		if !only(w, r, "wait_seconds") {
			return
		}
		wait := usualWait
		if text := r.Form.Get("wait_seconds"); text != "" {
			n, err := strconv.ParseUint(text, 10, 16)
			if err != nil {
				refuse(w, "wait_seconds has to be a whole number from 0")
				return
			}
			wait = min(time.Duration(n)*time.Second, longest)
		}
		ctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()
		var said Sent
		if slices.ContainsFunc(s.status().Unsent(), func(c drive.Change) bool { return c.Why == drive.ErrClosed.Error() }) {
			// It cannot go to SharePoint any more, and it may find its way out of there now.
			moved, err := s.reload()
			if err != nil {
				moved.Failed = err.Error()
			}
			left := s.clear()
			moved.Files = append(append([]string{}, moved.Files...), left.Files...)
			if moved.Failed = cmp.Or(moved.Failed, left.Failed); len(moved.Files) > 0 || moved.Failed != "" {
				said.Moved = &moved
			}
		}
		said.Unsent = s.sendAll(ctx)
		send(w, http.StatusOK, said)
	})
	// Takes the folder off. With ?now=1 also under programs that use it.
	m.HandleFunc("POST /api/stop", func(w http.ResponseWriter, r *http.Request) {
		now, ok := yes(w, r, "now")
		if !ok {
			return
		}
		s.stopping.Store(true)
		// Another command can have taken it off already, and a second try would find nothing and call that a fault.
		if err := s.off(now); err != nil {
			s.stopping.Store(false)
			if errors.Is(err, mount.ErrBusy) {
				send(w, http.StatusConflict, map[string]any{"error": err.Error(), "kind": "failed", "programs": mount.Users(s.folder.Folder())})
			} else {
				fault(w, err)
			}
			return
		}
		s.ending.Store(true)
		left := s.last()
		// Stopped by somebody, it does not come up again by itself.
		if err := forget(s.places); err != nil {
			s.log.Say("systemd still has the drive: %v", err)
		}
		send(w, http.StatusOK, Stopped{Unsent: left})
		// The answer has to be out before this process goes.
		go func() { time.Sleep(50 * time.Millisecond); s.stop() }()
	})
	return m
}

// off takes the folder off, unless that is done.
func (s *service) off(now bool) error {
	if s.ending.Load() {
		return nil
	}
	if !now {
		s.folder.Settle()
	}
	return s.folder.Close(now)
}

// Client talks to the running service.
type Client struct {
	places place.Places
	http   *http.Client
}

// answers is how long the service has for an answer. All of them come out of memory, apart from
// deleting the copies, for which a slow disk with 100,000 of them takes a while, and moving what was not sent.
const answers, deletes, moves = 10 * time.Second, 5 * time.Minute, 30 * time.Minute

// retry is how long after the last time the service tries again to keep something on a disk that did not take it.
const retry = time.Minute

// moment is how long the service itself waits for what nobody needs for an answer. It is less than answers, by enough for the rest.
const moment = 3 * time.Second

// Dial makes the way to the service of a person.
func Dial(p place.Places) *Client {
	return &Client{places: p, http: &http.Client{Timeout: answers, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket(p))
		}}}}
}

// socket returns where the service of a person listens, as the service itself noted it.
func socket(p place.Places) string {
	if at, err := os.ReadFile(p.Lock()); err == nil && filepath.IsAbs(string(at)) {
		return string(at)
	}
	return p.Socket
}

// ErrDown means that no service runs.
var ErrDown = errors.New("the drive is down")

// ErrSilent means that a service runs and does not answer.
var ErrSilent = errors.New("the drive does not answer")

// errLeft means that the service ended before it answered.
var errLeft = errors.New("the drive went down meanwhile")

// BusyError says which programs keep the folder from being taken off.
type BusyError struct{ Programs []string }

func (e *BusyError) Error() string { return "the folder is in use" }

func (c *Client) ask(method, path string, into any) error {
	return c.wait(context.Background(), method, path, into)
}

// wait is ask for somebody who can change their mind.
func (c *Client) wait(ctx context.Context, method, path string, into any) error {
	err := c.once(ctx, method, path, into)
	if errors.Is(err, errLeft) && method == http.MethodGet {
		// It ended at this moment. A question can be asked again, and now it is down or up again.
		select {
		case <-time.After(200 * time.Millisecond):
			err = c.once(ctx, method, path, into)
		case <-ctx.Done():
		}
	}
	return err
}

func (c *Client) once(ctx context.Context, method, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://spoondrive"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The last is a path that is too long for the system, and no service can be there.
		if system.Nobody(err) {
			return ErrDown
		}
		var slow net.Error
		if errors.As(err, &slow) && slow.Timeout() {
			return ErrSilent
		}
		if errors.Is(err, io.EOF) || system.Left(err) {
			return errLeft
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var said struct {
			Refusal
			Programs []string
		}
		if json.NewDecoder(resp.Body).Decode(&said) != nil || said.Text == "" {
			return fmt.Errorf("the drive answered HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode == http.StatusConflict {
			return &BusyError{said.Programs}
		}
		// What it could not get from the server is the same here as there.
		for _, known := range []error{drive.ErrSignedOut, drive.ErrOffline, drive.ErrDenied} {
			if said.Text == known.Error() {
				said.err = known
			}
		}
		return &said.Refusal
	}
	// What the new answer leaves out was not there, whatever the last one said.
	reflect.ValueOf(into).Elem().SetZero()
	return json.NewDecoder(resp.Body).Decode(into)
}

// Status asks how everything stands.
func (c *Client) Status() (Status, error) {
	var s Status
	return s, c.ask(http.MethodGet, "/api/status", &s)
}

// Wanted is Status for a command that needs the drive. A service that somebody stops still answers until its end, and a command that took
// this for a drive would leave nothing behind. So this waits for that end, and then the answer is ErrDown.
func (c *Client) Wanted() (Status, error) {
	for end := time.Now().Add(untilItEnds); ; time.Sleep(50 * time.Millisecond) {
		st, err := c.Status()
		switch {
		case err == nil && !st.Ending:
			// Also when it could not be stopped, because a program uses the folder.
			return st, nil
		case err != nil && !errors.Is(err, ErrDown):
			return st, err
		case err != nil && Gone(c.places):
			return Status{}, ErrDown
		case time.Now().Before(end):
			// It is ending, or another command has just started it.
			continue
		case err != nil:
			return Status{}, ErrDown
		}
		// Its folder is off, and whoever wants a drive does not want one that hangs at its end.
		if err := c.Finish(); err != nil {
			return Status{}, err
		}
		if _, err := mount.Clean(st.Folder); err != nil {
			return Status{}, err
		}
		return Status{}, ErrDown
	}
}

// untilItEnds is how long a service has for its end, when somebody wants the next one. It sends for atTheEnd and writes for mostKeeping.
const untilItEnds = 20 * time.Second

// Reload tells the service that the settings changed.
func (c *Client) Reload() (Status, error) {
	var s Status
	return s, c.ask(http.MethodPost, "/api/reload", &s)
}

// Closed is Reload after folders were closed. What waited in them goes to another place first, which can be another disk.
func (c *Client) Closed() (Moved, error) {
	// Only a service that answers gets so much time.
	if _, err := c.Status(); err != nil {
		return Moved{}, err
	}
	patient := &Client{places: c.places, http: &http.Client{Timeout: moves, Transport: c.http.Transport}}
	st, err := patient.Reload()
	if st.Moved == nil {
		return Moved{}, err
	}
	return *st.Moved, err
}

// LetGo is Reload after folders are no longer kept on this computer. Deleting what was there can take a while.
func (c *Client) LetGo() error {
	// Only a service that answers gets so much time.
	if _, err := c.Status(); err != nil {
		return err
	}
	patient := &Client{places: c.places, http: &http.Client{Timeout: deletes, Transport: c.http.Transport}}
	return patient.ask(http.MethodPost, "/api/reload?kept=true", new(Status))
}

// SignedIn tells the service that somebody signed in to a server.
func (c *Client) SignedIn(host string) (Status, error) {
	var s Status
	err := c.ask(http.MethodPost, "/api/reload?signed-in="+url.QueryEscape(host), &s)
	if err != nil && !errors.Is(err, ErrDown) {
		// A drive from before 0.4.0 that is still up knows no names there.
		err = c.ask(http.MethodPost, "/api/reload?signed-in=1", &s)
	}
	return s, err
}

// ClearCopies deletes the copies and returns how many bytes they had. What is kept of folders is among them only where nobody is signed in any more.
func (c *Client) ClearCopies() (int64, error) {
	// Only a service that answers gets so much time.
	if _, err := c.Status(); err != nil {
		return 0, err
	}
	patient := &Client{places: c.places, http: &http.Client{Timeout: deletes, Transport: c.http.Transport}}
	var had struct{ Bytes int64 }
	err := patient.ask(http.MethodDelete, "/api/copies", &had)
	return had.Bytes, err
}

// Ask asks about files: at is files, folder, count, text or search. SharePoint is asked for some of it, and
// somebody may have to sign in first, so it can take a while.
func (c *Client) Ask(ctx context.Context, at string, q url.Values, into any) error {
	patient := &Client{places: c.places, http: &http.Client{Timeout: longest + time.Minute, Transport: c.http.Transport}}
	return c.heard(ctx, func(ctx context.Context) error {
		return patient.wait(ctx, http.MethodGet, "/api/"+at+"?"+q.Encode(), into)
	})
}

// heard does something that can take minutes, and ends it when the drive does not answer at all any more: nobody can tell the one from
// the other by waiting.
func (c *Client) heard(ctx context.Context, do func(context.Context) error) error {
	during, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		// Once can be a computer that has too much to do.
		for silent := 0; silent < 2; {
			if !linger(during, 5*time.Second) {
				return
			}
			if _, err := c.Status(); errors.Is(err, ErrSilent) {
				silent++
			} else {
				silent = 0
			}
		}
		stop(ErrSilent)
	}()
	err := do(during)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && errors.Is(context.Cause(during), ErrSilent) {
		return ErrSilent
	}
	return err
}

// Stop takes the folder off the system and ends the service. It returns how much is not on SharePoint yet.
func (c *Client) Stop(now bool) (int, error) {
	path := "/api/stop"
	if now {
		path += "?now=1"
	}
	// It takes the folder off, sends what was changed last and writes down the rest, and each of them can take some seconds.
	patient := &Client{places: c.places, http: &http.Client{Timeout: 2 * answers, Transport: c.http.Transport}}
	var said Stopped
	// Another command took it down at the same time, which is what was wanted.
	if err := patient.ask(http.MethodPost, path, &said); !errors.Is(err, errLeft) {
		return said.Unsent, err
	}
	return 0, nil
}

// Send sends what was changed at once, and returns what SharePoint does not have after the wait.
func (c *Client) Send(ctx context.Context, wait time.Duration) (Sent, error) {
	patient := &Client{places: c.places, http: &http.Client{Timeout: longest + time.Minute, Transport: c.http.Transport}}
	var said Sent
	err := c.heard(ctx, func(ctx context.Context) error {
		return patient.wait(ctx, http.MethodPost, "/api/send?wait_seconds="+strconv.Itoa(int(wait.Seconds())), &said)
	})
	if ctx.Err() != nil {
		return Sent{}, ctx.Err()
	}
	return said, err
}

// Kill ends a service that does not answer, and takes its folder off the system.
func (c *Client) Kill(folder string) error {
	pid, err := c.process()
	if err != nil {
		return err
	}
	if err := system.Kill(pid); err != nil {
		return err
	}
	_, err = mount.Clean(folder)
	return err
}

// Finish ends a service that took its folder off the system and did not come to its end after that. It is asked to end first,
// because it still has to write down what the next one should know.
func (c *Client) Finish() error {
	pid, err := c.process()
	if err != nil {
		if system.Nobody(err) {
			return nil
		}
		return err
	}
	if p, err := os.FindProcess(pid); err == nil {
		system.Interrupt(p)
		if system.Ended(p, atTheEnd+mostKeeping) {
			return nil
		}
	}
	return system.Kill(pid)
}

// Process returns the service that answers now, for somebody who waits until it is gone altogether. Without one it is nil.
func (c *Client) Process() *os.Process {
	pid, err := c.process()
	if err != nil {
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	return p
}

// process returns the number of the process that listens on the socket. The system knows it, also
// when that process does nothing any more.
func (c *Client) process() (int, error) {
	conn, err := net.DialTimeout("unix", socket(c.places), time.Second)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	who, err := system.Peer(conn.(*net.UnixConn))
	if err != nil {
		return 0, err
	}
	// 0 is a process that cannot be seen from here, such as one in a container. As a number for a
	// signal it would mean the caller and all beside it.
	if who <= 0 {
		return 0, errors.New("the drive runs in another container and does not answer")
	}
	return who, nil
}
