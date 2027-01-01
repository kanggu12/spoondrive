package drive

import (
	"context"
	"errors"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// A document that somebody has open here is minded: the drive looks at its folder as it does for a window, and when somebody else saves it, the
// person here hears that and from whom. There is time then to talk to each other, or to open the new version, and nobody is surprised by two of
// them later.

// Saving is a remote that can say who has saved a file last.
type Saving interface {
	Saver(ctx context.Context, p string) (Holder, error)
}

// mostMinded is how many documents are minded at the same time.
const mostMinded = 20

// minded is a document that somebody has open.
type minded struct {
	// lock is the file that the program has put beside it. For as long as that is there the document is open.
	lock *draft
	// turn is held by whoever looks after it, and guards what follows. due is whether somebody is about to.
	turn sync.Mutex
	due  atomic.Bool
	// p is where the document is, id its number, and was the version of it that the person here knows of.
	p, id string
	was   Entry
	// watched is what looks for changes in its folder.
	watched *Watched
	// told is when the person has heard of a new version last, and lost when they have heard that it was deleted. gone is whether it is.
	told, lost time.Time
	gone       bool
	over       bool
}

// mind begins to look after a document, because a program has put a file beside it.
func (o *outbox) mind(ctx context.Context, beside, p string, now Entry) {
	if _, can := o.remote.(Saving); !can {
		return
	}
	if now.ETag == "" {
		// Not every listing has them, and without its number nobody finds it again when it is moved.
		var err error
		if now, err = o.remote.Stat(ctx, p); err != nil {
			return
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lock := o.at(beside)
	if lock == nil || len(o.minds) >= mostMinded || slices.ContainsFunc(o.minds, func(m *minded) bool { return m.lock == lock }) {
		return
	}
	m := &minded{lock: lock, p: p, id: guid(now.ETag), was: now}
	o.minds = append(o.minds, m)
	m.watched = o.drive.Watch(parent(p), func(bool) { o.soonLook(m) })
}

// knows notes the version that the person here has heard of. It can be of another file, which has the name now.
func (m *minded) knows(now Entry) {
	m.was = now
	if id := guid(now.ETag); id != "" {
		m.id = id
	}
}

// soonLook has somebody look after a document. It does not wait.
func (o *outbox) soonLook(m *minded) {
	if !m.due.CompareAndSwap(false, true) {
		return
	}
	go func() {
		m.turn.Lock()
		defer m.turn.Unlock()
		m.due.Store(false)
		if !m.over {
			o.lookAfter(m)
		}
	}()
}

// lookAfter compares what the server has with what the person here knows of. The turn of the document is held.
func (o *outbox) lookAfter(m *minded) {
	ctx, stop := context.WithTimeout(context.Background(), asking)
	defer stop()
	d := o.drive
	d.mu.Lock()
	f := d.last(parent(m.p))
	var now Entry
	if f != nil {
		now = f.byName[path.Base(m.p)]
	}
	d.mu.Unlock()
	if now.Name == "" || now.Folder {
		o.lookFor(ctx, m)
		return
	}
	m.gone = false
	if alike(m.was, now) {
		return
	}
	o.mu.Lock()
	one := o.at(m.p)
	own := one != nil && one.to != nil && now.ETag != "" && one.to.now() == now.ETag
	// What waits here is beside the other version soon, and that is news of its own.
	waits := one != nil && !one.rested()
	o.mu.Unlock()
	if own || waits {
		m.knows(now)
		return
	}
	by, err := o.remote.(Saving).Saver(ctx, m.p)
	if err != nil {
		// The next listing is another chance.
		return
	}
	m.knows(now)
	if by.Me || by.Name == "" || !m.told.IsZero() && time.Since(m.told) < saidFor {
		// Somebody who works on it in the browser saves it every few seconds.
		return
	}
	m.told = time.Now()
	o.tell("%s: %s has saved it, and somebody here has it open", m.p, by.Name)
	o.trouble(Trouble{Path: m.p, By: by.Name, Saved: true})
}

// lookFor finds out where a document is that is not in its folder any more. The turn of the document is held.
func (o *outbox) lookFor(ctx context.Context, m *minded) {
	finder, can := o.remote.(Finder)
	if !can || m.id == "" || m.gone {
		return
	}
	now, err := o.drive.whereabouts(ctx, finder, m.id, false)
	// Of a folder that is gone with all that is in it somebody hears once.
	kept := func() bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.keepsNow(parent(m.p)) != nil
	}
	if err == nil && now != m.p {
		if from, to, _ := o.drive.highest(ctx, m.p, now, m.id); !o.drive.fits(ctx, from, to) {
			// What is saved here does not follow it there, and is something new under the old name.
			if m.gone = true; !kept() {
				o.tell("%s is now %s, where nothing can be saved from here, and somebody here has it open", m.p, now)
				o.trouble(Trouble{Path: m.p, To: now, Closed: true})
			}
			return
		}
	}
	switch {
	case err == nil && now != m.p:
		m.watched.Stop()
		m.p = now
		m.watched = o.drive.Watch(parent(now), func(bool) { o.soonLook(m) })
	case errors.Is(err, ErrNotFound):
		m.gone = true
		o.mu.Lock()
		// Nobody has to be told what they did themselves.
		own := o.ourselves(m.p, m.id)
		o.mu.Unlock()
		// Some programs delete a file and make it anew each time that they save.
		again := !m.lost.IsZero() && time.Since(m.lost) < saidFor
		if !own && !kept() && !again {
			m.lost = time.Now()
			o.tell("%s was deleted on SharePoint, and somebody here has it open", m.p)
			o.trouble(Trouble{Path: m.p, Gone: true})
		}
	}
}

// restMinds ends that for documents that nobody has open any more. mu is held.
func (o *outbox) restMinds(all bool) {
	o.minds = slices.DeleteFunc(o.minds, func(m *minded) bool {
		is := !all && m.lock.here && o.at(m.lock.path) == m.lock && o.anyRuns(m.lock)
		if !is {
			go func() {
				m.turn.Lock()
				defer m.turn.Unlock()
				m.over = true
				m.watched.Stop()
			}()
		}
		return !is
	})
}

// anyRuns says whether one of the programs that have written a file still runs, or nobody knows which those are. mu is held.
func (o *outbox) anyRuns(d *draft) bool {
	for program := range d.programs {
		if o.runs(program) {
			return true
		}
	}
	return len(d.programs) == 0
}

// SavedBy returns the name of somebody else who has saved a file last, or "".
func (d *Drive) SavedBy(ctx context.Context, p string) string {
	remote, can := d.remote.(Saving)
	if !can {
		return ""
	}
	ctx, stop := context.WithTimeout(ctx, asking)
	defer stop()
	if by, err := remote.Saver(ctx, p); err == nil && !by.Me {
		return by.Name
	}
	return ""
}
