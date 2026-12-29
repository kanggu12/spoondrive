package drive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// ghost is a new file that went out from here without an answer, and that a program deleted here, or gave another name, before anybody
// knew whether the server has it. No program waits for that, because the network can be away for long. But if the server has it, it goes
// from there too. Otherwise it would come back.
//
// The same can be in a file that a person has put there by hand, after waiting for the drive in vain, and that one is never touched.
type ghost struct {
	Path string
	// Tried are the sums of what went out. The server may have one of them.
	Tried []string
	// Unheard are the moments at which it went out.
	Unheard []time.Time `json:",omitempty"`
	At      time.Time

	key string
	// watched is whether somebody looks after it. The lock of the outbox guards this.
	watched bool
}

const (
	// gone is the end of the names of their notes on the disk.
	gone = ".gone"
	// mostOdd is how often the server may give an answer that nothing follows from.
	mostOdd = 10
	// giveUp is how long nobody has begun to help themselves when a file does not go out. After that, the same file on the server can be
	// from a person as well as from here. A program that deletes what it has just written is much faster.
	giveUp = 10 * time.Second
	// early and late are how far the time of a file on the server may be from the moment at which it went out from here. Both clocks
	// are known to a second or so, and the server takes a moment.
	early, late = 3 * time.Second, 5 * time.Second
)

// haunts notes what may be on the server in a place that a new file leaves here. mu is held.
func (o *outbox) haunts(p string, to *target) {
	if to == nil || to.now() != "" || o.remover == nil {
		return
	}
	tried := to.unanswered()
	if len(tried) == 0 {
		return
	}
	now := time.Now()
	g := &ghost{Path: p, Tried: tried, Unheard: to.silences(), At: now, key: o.noteKey()}
	if len(g.Unheard) > 0 && now.Sub(g.Unheard[0]) > giveUp {
		g.Unheard = nil
	}
	if old := o.ghosts[p]; old != nil {
		// Whoever looks after that one finds this in its place, and goes away.
		g.Tried, g.Unheard = append(old.Tried, tried...), append(old.Unheard, g.Unheard...)
	}
	o.ghosts[p] = g
	o.follows(g, true)
}

// noteKey is a name for the note about one. mu is held.
func (o *outbox) noteKey() string {
	o.last++
	return strconv.FormatInt(time.Now().UnixNano(), 16) + "-" + strconv.Itoa(o.last) + gone
}

// wanders has a ghost go along with the folder that it is in. mu is held.
func (o *outbox) wanders(old *ghost, to string) {
	delete(o.ghosts, old.Path)
	if o.ghosts[to] != nil {
		return
	}
	// Whoever looks after the old one finds that it is not there any more, and goes away.
	g := &ghost{Path: to, Tried: old.Tried, Unheard: old.Unheard, At: old.At, key: o.noteKey()}
	o.ghosts[to] = g
	o.follows(g, true)
}

// followAll has somebody look after all of them again. mu is held.
func (o *outbox) followAll() {
	for _, g := range o.ghosts {
		o.follows(g, false)
	}
}

// follows has somebody look after a ghost. anew is whether the disk does not have it yet. mu is held.
func (o *outbox) follows(g *ghost, anew bool) {
	if g.watched {
		return
	}
	g.watched = true
	go func() {
		if anew {
			// If this fails, it is looked after until the program ends.
			if data, err := json.Marshal(g); err == nil && os.MkdirAll(o.dir, 0o700) == nil {
				_ = place.Write(o.file(g.key), data)
			}
		} else {
			// Whoever opens folders says right after that in which of them something may be deleted.
			time.Sleep(time.Second)
		}
		o.layToRest(g)
	}()
}

// since says whether a version came to the server right after something went out from here, and whether it is so much younger that it
// cannot be from here.
func (g *ghost) since(at time.Time, ahead time.Duration) (then, after bool) {
	at = at.Add(-ahead)
	then = slices.ContainsFunc(g.Unheard, func(out time.Time) bool { return at.After(out.Add(-early)) && at.Before(out.Add(late)) })
	return then, at.After(g.At.Add(arrives))
}

// layToRest asks the server again and again whether it has the file, until that is known and the file is gone from there.
func (o *outbox) layToRest(g *ghost) {
	odd := 0
	for wait := time.Second; ; wait = min(2*wait, rarely) {
		over, answered := o.laid(g)
		if answered && !over {
			odd++
		}
		o.mu.Lock()
		if over || odd >= mostOdd && time.Since(g.At) > arrives || o.ghosts[g.Path] != g {
			if o.ghosts[g.Path] == g {
				delete(o.ghosts, g.Path)
			}
			o.stir()
			o.mu.Unlock()
			_ = system.Remove(o.file(g.key))
			// What is there from now on is somebody's.
			o.drive.forget(g.Path)
			return
		}
		for next := time.Now().Add(wait); len(o.open) > 0 && time.Now().Before(next); {
			_ = o.pause(context.Background(), next, o.moved, nil)
		}
		if len(o.open) == 0 {
			// Whoever opens the folder again goes on with this.
			g.watched = false
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()
	}
}

// laid looks once. over is whether there is nothing left to do, and answered whether the server said anything.
func (o *outbox) laid(g *ghost) (over, answered bool) {
	o.mu.Lock()
	taken := o.ghosts[g.Path] != g
	for name := range o.in[parent(g.Path)] {
		// The new one goes out as the next version of it, or beside it if somebody else has saved it since.
		taken = taken || strings.EqualFold(name, path.Base(g.Path))
	}
	may := o.mayTake(g.Path)
	o.mu.Unlock()
	if taken {
		return true, false
	}
	silent := func(err error) bool { return errors.Is(err, ErrOffline) || errors.Is(err, ErrSignedOut) }
	ctx, stop := context.WithTimeout(context.Background(), awaited)
	defer stop()
	now, err := o.remote.Stat(ctx, g.Path)
	switch {
	case errors.Is(err, ErrNotFound):
		// It can still be on its way for a while.
		return time.Since(g.At) > arrives, false
	case err != nil:
		return false, !silent(err)
	case now.Folder:
		return true, true
	}
	was, err := o.fromHere(ctx, g.Path, now, g.Tried...)
	switch {
	case err != nil:
		return false, !silent(err)
	case was == "":
		// It is what somebody else has saved.
		return true, true
	}
	// What is in it does not say who has put it there.
	ahead, known := o.remover.Ahead()
	then, after := g.since(now.Modified, ahead)
	switch {
	case known && after:
		return true, true
	case !known || !then:
		const why = "the same file is on SharePoint, from here or from somebody else"
		// On a computer without a desktop nobody gets the notification.
		o.tell("%s was deleted or renamed here, and stays: %s", g.Path, why)
		o.trouble(Trouble{Path: g.Path, Stays: why})
		return true, true
	}
	if err = may; err == nil {
		_, err = o.recycle(ctx, time.Now().Add(awaited), g.Path, now, now.ETag, nil)
	}
	switch {
	case err == nil, errors.Is(err, ErrNotFound):
		return true, true
	case silent(err), errors.Is(err, ErrUnsure), errors.Is(err, errNewer), errors.Is(err, errAgain), errors.Is(err, context.DeadlineExceeded):
		return false, !silent(err)
	}
	// The program is long done with it, and so a person has to hear that it is there.
	const why = "SharePoint had it already when it was deleted or renamed here"
	o.tell("%s stays: %s", g.Path, why)
	o.trouble(Trouble{Path: g.Path, Stays: why})
	return true, true
}

// revisit takes up what the last run has noted about a file. mu is held.
func (o *outbox) revisit(name string) {
	// It only helps to clean up. Without it the file is there again, and somebody can delete it once more.
	data, err := system.ReadFile(o.file(name))
	if err != nil {
		o.tell("a note about a file that was deleted here cannot be read: %v", err)
		return
	}
	g := &ghost{key: name}
	if json.Unmarshal(data, g) != nil || g.Path == "" || len(g.Tried) == 0 {
		_ = system.Remove(o.file(name))
		return
	}
	// The request can have gone out right before the end, and the clock may have been wrong.
	g.At = time.Now()
	if old := o.ghosts[g.Path]; old != nil {
		// The last run ended while one took the place of the other.
		g.Tried, g.Unheard = append(old.Tried, g.Tried...), append(old.Unheard, g.Unheard...)
		_ = system.Remove(o.file(old.key))
	}
	o.ghosts[g.Path] = g
}
