package drive

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
)

// spot is where an open file is, and which version it is. moves is how many moves that takes account of.
type spot struct {
	path  string
	entry Entry
	moves int
}

// relocation is a move that was made. was and now are the version of a file before and after it, if they are the same but for the
// tag, and otherwise nothing.
type relocation struct {
	from, to string
	was, now Entry
}

// trail are all moves since the start, in their order. Whoever has a file open finds by them where it is now.
type trail struct {
	n atomic.Int64

	mu  sync.RWMutex
	all []relocation
}

func (t *trail) length() int { return int(t.n.Load()) }

func (t *trail) add(r relocation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.all = append(t.all, r)
	t.n.Store(int64(len(t.all)))
}

// here returns where the file is now, and which version it is.
func (f *File) here() *spot {
	s := f.at.Load()
	t := &f.drive.trail
	if s.moves == t.length() {
		return s
	}
	t.mu.RLock()
	next := *s
	for _, r := range t.all[s.moves:] {
		if !below(r.from, next.path) {
			continue
		}
		next.path = r.to + strings.TrimPrefix(next.path, r.from)
		if r.was.ETag != "" && next.entry.draft == nil && alike(r.was, next.entry) && (next.entry.ETag == "" || next.entry.ETag == r.was.ETag) {
			f.seen.moved(r.was.ETag, r.now.ETag)
			next.entry = r.now
		}
	}
	next.moves = len(t.all)
	t.mu.RUnlock()
	// If this fails, another one has done the same.
	f.at.CompareAndSwap(s, &next)
	return f.at.Load()
}

// elsewhere says whether a part of the file could not be read only because the file is somewhere else than at was, and waits for it
// to arrive there.
func (f *File) elsewhere(ctx context.Context, was *spot, why error) bool {
	if !errors.Is(why, ErrNotFound) && !errors.Is(why, ErrChanged) {
		return false
	}
	if o := f.drive.out.Load(); o != nil {
		o.mu.Lock()
		h := o.movingAt(was.path)
		o.mu.Unlock()
		if h != nil {
			select {
			case <-h.over:
			case <-ctx.Done():
				return false
			}
		}
	}
	return f.here() != was
}
