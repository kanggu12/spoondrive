package service

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// So many files and folders can be deleted in that time, in all libraries together. More is mostly a slip: rm in the wrong folder, a
// program that cleans up, or one that makes two folders the same. Nobody can set it, because whoever would raise it has no need of it.
const (
	MostDeleted = 100
	DeletedIn   = 10 * time.Minute
)

// brake counts what is deleted, and stops all of it when that is too much.
type brake struct {
	// path is the file with the times, so that a restart is no way around it.
	path string
	now  func() time.Time
	// tripped is called without the lock when it stops, with the place of what was to be deleted next. If it fails, it is called again
	// the next time that something is to be deleted.
	tripped func(at string) error

	mu sync.Mutex
	// at are the times that count, once the file was read.
	at   []time.Time
	read bool
	// held is whether it has stopped, and noted whether tripped knows. Time does not end that, and only release does.
	held, noted bool
}

func newBrake(path string, now func() time.Time, tripped func(at string) error) *brake {
	return &brake{path: path, now: now, tripped: tripped}
}

// take is asked before each request that deletes something, and an error means that it must not go out. at is where, with the name of
// the library. It counts until somebody knows that nothing came of the request, because an answer can get lost.
func (b *brake) take(at string) error {
	b.mu.Lock()
	if !b.held {
		now := b.now()
		b.at = b.lately(now)
		if len(b.at) < MostDeleted {
			defer b.mu.Unlock()
			at := append(slices.Clone(b.at), now)
			// What cannot be counted is not deleted.
			if err := b.write(at); err != nil {
				return err
			}
			b.at = at
			return nil
		}
		b.held = true
	}
	tell := !b.noted
	b.noted = true
	b.mu.Unlock()
	if tell && b.tripped(at) != nil {
		b.mu.Lock()
		b.noted = false
		b.mu.Unlock()
	}
	return drive.ErrBraked
}

// give takes one back that is there again, out of the recycle bin, or that never went.
func (b *brake) give() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if at := b.lately(b.now()); !b.held && len(at) > 0 {
		at = at[:len(at)-1]
		// If this fails, one counts that need not.
		if b.write(at) == nil {
			b.at = at
		}
	}
}

// brakes is the brake as a drive has it, which knows places in its library.
type brakes struct {
	*brake
	library string
}

func (b brakes) Take(p string) error { return b.take(path.Join(b.library, p)) }
func (b brakes) Give()               { b.give() }

// release lets go after a person turned deleting on again, and counts from 0.
func (b *brake) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at, b.read, b.held, b.noted = nil, true, false, false
	// If this fails, the next take fails too.
	_ = b.write(nil)
}

// lately returns the times that still count. mu is held.
func (b *brake) lately(now time.Time) (at []time.Time) {
	if !b.read {
		b.read = true
		data, err := system.ReadFile(b.path)
		if err == nil {
			err = json.Unmarshal(data, &b.at)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Nobody knows how many there were.
			b.at = slices.Repeat([]time.Time{now}, MostDeleted)
		}
	}
	for _, t := range b.at {
		// The clock went back. It counts as now, or it would count until the clock is there again.
		if t.After(now) {
			t = now
		}
		if now.Sub(t) < DeletedIn {
			at = append(at, t)
		}
	}
	return at
}

// write puts the times on the disk. mu is held.
func (b *brake) write(at []time.Time) error {
	data, err := json.Marshal(at)
	if err != nil {
		return err
	}
	return place.Write(b.path, data)
}

// braked turns deleting off in the settings, where a restart and a sign-in leave it.
func (s *service) braked(at string) error {
	now := seconds(time.Now())
	// folder is the one in which it happened, for the command that turns it on again.
	folder := "FOLDER"
	if _, err := config.Change(s.places, func(c *config.Config) error {
		for _, l := range c.On {
			for _, in := range NewLibrary(*c, l, "", "").Delete {
				if drive.Inside([]string{in}, at) {
					folder = in
				}
			}
		}
		if c.Braked = now; folder != "FOLDER" {
			c.BrakedIn = folder
		}
		return nil
	}); err != nil {
		s.log.Again("Deleting is off until the next start, and the settings cannot say so: %v", err)
		return err
	}
	s.mu.Lock()
	// What is read next is held against this, also when a person has turned it on again by then.
	s.config.Braked = now
	s.mu.Unlock()
	s.log.Say("%d files were deleted in %d minutes, so deleting is off now. The recycle bin of SharePoint has them. To go on: spoondrive write on --delete %s",
		MostDeleted, int(DeletedIn.Minutes()), folder)
	if s.troubles != nil {
		s.troubles.add(nil, "", drive.Trouble{Path: folder, Braked: true})
	}
	// Whoever asked is in the middle of deleting, and the drive waits for that before it closes a folder.
	go func() {
		if s.ctx.Err() == nil {
			_, _ = s.reload()
		}
	}()
	return nil
}

// unbrake lets go of the brake when the settings say that a person has turned deleting on again. They are read already, and do not
// count yet.
func (s *service) unbrake(now config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.config.Braked.IsZero() && now.Braked.IsZero() {
		s.brake.release()
	}
}
