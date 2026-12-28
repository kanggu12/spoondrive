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
	// open are the documents that somebody opens here and others have open, and opens wakes who tells of them.
	open  []trouble
	opens chan struct{}
	// said is why the last notification was not shown, as the log has it.
	said string
}

func newTroubles() *troubles {
	return &troubles{wake: make(chan struct{}, 1), opens: make(chan struct{}, 1)}
}

// trouble is one of them, with the library that it is in.
type trouble struct {
	drive.Trouble
	in      interface{ Changes() []drive.Change }
	library string
}

// add notes trouble in a library. The engine calls it with a lock, so it does not wait for anything.
func (t *troubles) add(in *drive.Drive, library string, one drive.Trouble) {
	all, wake := &t.all, t.wake
	if one.By != "" {
		all, wake = &t.open, t.opens
	}
	t.mu.Lock()
	*all = append(*all, trouble{one, in, library})
	t.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// take returns what there is of one kind, and forgets it.
func (t *troubles) take(of *[]trouble) []trouble {
	t.mu.Lock()
	defer t.mu.Unlock()
	all := *of
	*of = nil
	return all
}

// unshown writes into the log why nobody was told, and that once. The trouble itself is there already.
func (s *service) unshown(err error) {
	s.troubles.mu.Lock()
	defer s.troubles.mu.Unlock()
	if err == nil || errors.Is(err, notice.ErrNowhere) || err.Error() == s.troubles.said {
		return
	}
	s.troubles.said = err.Error()
	s.log.Say("No notification about files: %v", err)
}

// inUse shows until ctx ends who has the documents open that somebody opens here. That is of use at once or not at all. So it does not
// wait for other trouble, and that does not wait for this. The engine tells of each document only now and then.
func (s *service) inUse(ctx context.Context, show func(context.Context, []drive.Trouble) error) {
	var shown sync.WaitGroup
	defer shown.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.troubles.opens:
		}
		// Somebody can open some of them together.
		if !linger(ctx, together) {
			return
		}
		all := s.still(s.troubles.take(&s.troubles.open))
		if len(all) == 0 {
			continue
		}
		shown.Go(func() {
			c, stop := context.WithTimeout(ctx, apart)
			defer stop()
			if err := show(c, all); c.Err() == nil {
				s.unshown(err)
			}
		})
	}
}

// warn shows the troubles until ctx ends, and at most one notification in the time that is called apart.
func (s *service) warn(ctx context.Context, show func(context.Context, []drive.Trouble) error) {
	var open sync.WaitGroup
	open.Go(func() { s.inUse(ctx, show) })
	defer open.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.troubles.wake:
		}
		if !linger(ctx, together) {
			return
		}
		all := s.still(s.troubles.take(&s.troubles.all))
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
		for _, err := range errs {
			if !late {
				s.unshown(err)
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
		if t.Kept != "" || t.By != "" || t.Stays != "" || t.Off || t.Braked || slices.ContainsFunc(t.in.Changes(), func(c drive.Change) bool { return c.Path == t.Path && c.Why != "" }) {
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
