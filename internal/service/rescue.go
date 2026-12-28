package service

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
)

// Rescue puts what is not on SharePoint yet, and cannot go there any more with the new settings, into a place where people find it.
// A service that runs does this by itself. This is for the time while none does. It returns where the files are now.
func Rescue(p place.Places, was, now config.Config) (saved []string, err error) {
	return rescue(p, was, now, nil)
}

// rescue does that for all outboxes but some, which a drive has open.
func rescue(p place.Places, was, now config.Config, but []string) (saved []string, err error) {
	dirs, err := os.ReadDir(p.Outboxes())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	errs := []error{err}
	known := config.LoadFound(p)
	for _, d := range dirs {
		dir := filepath.Join(p.Outboxes(), d.Name())
		if slices.Contains(but, dir) {
			continue
		}
		name, open := owner(p, dir, known, was), []string(nil)
		for _, l := range now.On {
			if p.Outbox(l.ID()) == dir {
				open = now.Open(l)
			}
		}
		some, err := drive.Rescue(dir, open, filepath.Join(p.Unsent(), filepath.FromSlash(name)))
		saved, errs = append(saved, some...), append(errs, err)
		// This takes only an empty one.
		_ = os.Remove(dir)
	}
	_ = os.Remove(p.Outboxes())
	return saved, errors.Join(errs...)
}

// owner is the name of the library that an outbox belongs to. That may have been off for a while, and then the last search knows
// it, or nobody does.
func owner(p place.Places, dir string, known config.Found, c config.Config) string {
	for _, l := range c.On {
		if p.Outbox(l.ID()) == dir {
			return l.Name
		}
	}
	for _, l := range known.Libraries {
		if p.Outbox(l.ID()) == dir {
			return l.Name
		}
	}
	return filepath.Base(dir)
}

// Stuck is what could not be taken out of libraries when they were turned off. Some outboxes are left out, which a drive has open.
func Stuck(p place.Places, c config.Config, but []string) (all []drive.Change) {
	dirs, err := os.ReadDir(p.Outboxes())
	if err != nil {
		return nil
	}
next:
	for _, d := range dirs {
		dir := filepath.Join(p.Outboxes(), d.Name())
		if slices.Contains(but, dir) {
			continue
		}
		for _, l := range c.On {
			if p.Outbox(l.ID()) == dir {
				continue next
			}
		}
		// If they cannot be read, the next service says so.
		if some, _ := drive.Unsent(dir, nil); len(some) > 0 {
			all = append(all, stuck(owner(p, dir, config.LoadFound(p), c), some)...)
		}
	}
	return all
}

// stuck is what is left of a library that is off.
func stuck(library string, all []drive.Change) []drive.Change {
	for i := range all {
		all[i].Path, all[i].Since = path.Join(library, all[i].Path), seconds(all[i].Since)
		all[i].State, all[i].Why = drive.Refused, drive.ErrClosed.Error()
	}
	return all
}
