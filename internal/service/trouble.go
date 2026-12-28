package service

import (
	"context"
	"errors"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
)

// together is how long trouble with saving is gathered before somebody hears of it. A folder that was copied into a site
// without room is one notification, and not a hundred.
var together = 3 * time.Second

// troubles are the changes that a person should hear about and has not yet.
type troubles struct {
	mu   sync.Mutex
	all  []trouble
	wake chan struct{}
}

// trouble is one of them, with the library that it is in.
type trouble struct {
	drive.Trouble
	in      interface{ Changes() []drive.Change }
	library string
}

// add notes trouble in a library. The engine calls it with a lock, so it does not wait for anything.
func (t *troubles) add(in *drive.Drive, library string, one drive.Trouble) {
	t.mu.Lock()
	t.all = append(t.all, trouble{one, in, library})
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// take returns what there is, and forgets it.
func (t *troubles) take() []trouble {
	t.mu.Lock()
	defer t.mu.Unlock()
	all := t.all
	t.all = nil
	return all
}

// warn shows the troubles until ctx ends, and at most one notification in the time that is called apart.
func (s *service) warn(ctx context.Context, show func(context.Context, []drive.Trouble) error) {
	said := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.troubles.wake:
		}
		if !linger(ctx, together) {
			return
		}
		all := s.still(s.troubles.take())
		if len(all) == 0 {
			continue
		}
		next := time.Now().Add(apart)
		c, stop := context.WithDeadline(ctx, next)
		// Each says one thing, and none waits until somebody has looked at another.
		kinds := apiece(all)
		errs := make([]error, len(kinds))
		var shown sync.WaitGroup
		for i, some := range kinds {
			shown.Go(func() { errs[i] = show(c, some) })
		}
		shown.Wait()
		late := c.Err() != nil
		stop()
		// The log has the trouble itself already, and says once why nobody was told.
		for _, err := range errs {
			if err != nil && !late && !errors.Is(err, notice.ErrNowhere) && err.Error() != said {
				said = err.Error()
				s.log.Say("No notification about files that are not on SharePoint: %v", err)
			}
		}
		if !linger(ctx, time.Until(next)) {
			return
		}
	}
}

// still leaves out what SharePoint has taken since. A person who hears of it would look for a fault that is gone.
func (s *service) still(all []trouble) (now []drive.Trouble) {
	s.mu.Lock()
	braked := !s.config.Braked.IsZero()
	s.mu.Unlock()
	for _, t := range all {
		if t.Off && braked {
			// Somebody hears why all of it is off.
			continue
		}
		// Two versions stay two, however long ago that was, and what was not deleted is there.
		if t.Kept != "" || t.Stays != "" || t.Off || t.Braked || slices.ContainsFunc(t.in.Changes(), func(c drive.Change) bool { return c.Path == t.Path && c.Why != "" }) {
			t.Path = path.Join(t.library, t.Path)
			now = append(now, t.Trouble)
		}
	}
	return now
}

// apiece sorts troubles into those that one notification is about.
func apiece(all []drive.Trouble) (kinds [][]drive.Trouble) {
	of := func(t drive.Trouble) int {
		switch {
		case t.Braked:
			return 0
		case t.Off:
			return 1
		case t.Stays != "" && t.Open:
			return 2
		case t.Stays != "" && t.Move:
			return 3
		case t.Stays != "" && t.Unsure:
			return 4
		case t.Stays != "":
			return 5
		}
		return 6
	}
	some := make([][]drive.Trouble, 7)
	for _, t := range all {
		some[of(t)] = append(some[of(t)], t)
	}
	return slices.DeleteFunc(some, func(one []drive.Trouble) bool { return len(one) == 0 })
}

// linger waits, and says whether that was to the end.
func linger(ctx context.Context, d time.Duration) bool {
	wait := time.NewTimer(d)
	defer wait.Stop()
	select {
	case <-wait.C:
		return true
	case <-ctx.Done():
		return false
	}
}
