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

// These are the kinds of trouble. Each has notifications of its own, so that one says one thing, and none waits for another.
const (
	// aBrake is that deleting stopped, and notOn that it is not on in a folder.
	aBrake = iota
	notOn
	// nowhere is about files that were moved and that nobody finds, notMoved about those that stayed where they were, notSure about
	// those that may be deleted, and notDeleted about those that are not.
	nowhere
	notMoved
	notSure
	notDeleted
	// notSent is about files that SharePoint does not take, and twoVersions about those that somebody else changed too.
	notSent
	twoVersions
	// inUse is about documents that somebody opens here and others have open.
	inUse
	kinds
)

// kind says which one something is.
func kind(t drive.Trouble) int {
	switch {
	case t.By != "":
		return inUse
	case t.Braked:
		return aBrake
	case t.Off:
		return notOn
	case t.Stays != "" && t.Open:
		return nowhere
	case t.Stays != "" && t.Move:
		return notMoved
	case t.Stays != "" && t.Unsure:
		return notSure
	case t.Stays != "":
		return notDeleted
	case t.Kept != "":
		return twoVersions
	}
	return notSent
}

// troubles are the changes that a person should hear about and has not yet.
type troubles struct {
	mu sync.Mutex
	// all has them by their kinds, and wake is for who tells of each kind.
	all  [kinds][]trouble
	wake [kinds]chan struct{}
	// said is why the last notification was not shown, as the log has it.
	said string
}

func newTroubles() *troubles {
	t := new(troubles)
	for i := range t.wake {
		t.wake[i] = make(chan struct{}, 1)
	}
	return t
}

// trouble is one of them, with the library that it is in.
type trouble struct {
	drive.Trouble
	in      interface{ Changes() []drive.Change }
	library string
}

// add notes trouble in a library. The engine calls it with a lock, so it does not wait for anything.
func (t *troubles) add(in *drive.Drive, library string, one drive.Trouble) {
	of := kind(one)
	t.mu.Lock()
	t.all[of] = append(t.all[of], trouble{one, in, library})
	t.mu.Unlock()
	select {
	case t.wake[of] <- struct{}{}:
	default:
	}
}

// take returns what there is of one kind, and forgets it.
func (t *troubles) take(of int) []trouble {
	t.mu.Lock()
	defer t.mu.Unlock()
	all := t.all[of]
	t.all[of] = nil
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

// warn shows the troubles until ctx ends.
func (s *service) warn(ctx context.Context, show func(context.Context, []drive.Trouble) error) {
	var all sync.WaitGroup
	defer all.Wait()
	for of := range kinds {
		all.Go(func() { s.warnOf(ctx, of, show) })
	}
}

// warnOf shows those of one kind, and at most one notification in the time that is called apart.
func (s *service) warnOf(ctx context.Context, of int, show func(context.Context, []drive.Trouble) error) {
	var shown sync.WaitGroup
	defer shown.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.troubles.wake[of]:
		}
		// There can be more of it in a moment.
		if !linger(ctx, together) {
			return
		}
		all := s.still(s.troubles.take(of))
		if len(all) == 0 {
			continue
		}
		next := time.Now().Add(apart)
		shown.Go(func() {
			c, stop := context.WithDeadline(ctx, next)
			defer stop()
			if err := show(c, all); c.Err() == nil {
				s.unshown(err)
			}
		})
		// Who has a document open is of use at once or not at all. The engine tells of each only now and then.
		if of != inUse && !linger(ctx, time.Until(next)) {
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
