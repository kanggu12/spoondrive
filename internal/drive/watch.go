package drive

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	// often is the pause between two questions whether anything has changed while somebody has a folder in view.
	often = 10 * time.Second
	// unheard is how long nobody asks after the server gave no answer.
	unheard = 30 * time.Second
	// mostWatched is how many folders of a library are listed again in one round.
	mostWatched = 8
	// share is how many times as long as a listing took nobody asks for the same one again. A long one then costs the server no more
	// than a short one does.
	share = 10
	// inVain is how many times the pause doubles when the changes were always in other folders.
	inVain = 3
)

// calm says how often the server is asked when nobody has touched a folder for so long. A window that somebody has forgotten costs
// a few requests in an hour.
var calm = []struct{ after, every time.Duration }{{3 * time.Hour, 5 * time.Minute}, {time.Hour, time.Minute}, {10 * time.Minute, 30 * time.Second}, {0, often}}

type unattended struct{}

// Unattended returns a context for requests that nobody waits for. A sign-in that has ended stays so: nobody is asked for a new one.
func Unattended(ctx context.Context) context.Context {
	return context.WithValue(ctx, unattended{}, true)
}

// IsUnattended says whether nobody waits for a request.
func IsUnattended(ctx context.Context) bool {
	alone, _ := ctx.Value(unattended{}).(bool)
	return alone
}

type yields struct{}

// Yielding returns a context for requests that let others go first for as long as nobody waits for them. That can change on the way. It is not
// as Unattended: a person who has saved a file is asked to sign in for it.
func Yielding(ctx context.Context, nobody func() bool) context.Context {
	return context.WithValue(ctx, yields{}, nobody)
}

// Yields says whether nobody waits for a request at this moment.
func Yields(ctx context.Context) bool {
	if nobody, _ := ctx.Value(yields{}).(func() bool); nobody != nil {
		return nobody()
	}
	return IsUnattended(ctx)
}

// lookout asks the server about the folders that somebody has in view.
type lookout struct {
	// mu guards what is below and the fields of all that is watched. No other lock is taken while it is held.
	mu      sync.Mutex
	watched map[*Watched]bool
	// asks is whether somebody goes round, and wake calls that one early.
	asks bool
	wake chan struct{}
	// asked is when the server was asked last, and failed is whether it gave no answer.
	asked  time.Time
	failed bool
	// going are both paths of the folders that somebody else has moved, for as long as the windows are being taken along.
	going map[string]int
	// goingTo is where those are that were at a path before.
	goingTo map[string]string
}

// Watched is a folder that somebody has in view.
type Watched struct {
	drive *Drive
	p     string
	heard func(gone bool)
	// touched is when somebody did something in it.
	touched time.Time
	// mark is how the library stood when the folder was listed, as far as known says that.
	mark  Mark
	known bool
	// listed is when it was listed again last, took is how long that took, and vain how many times in a row there was nothing new.
	listed time.Time
	took   time.Duration
	vain   int
	// missing is how many times in a row the server did not know the folder.
	missing int
}

// Watch looks for changes in a folder until Stop. heard is told that the folder may have another content than a moment ago, or that it
// is gone. It is called with no lock held, and must not wait.
func (d *Drive) Watch(p string, heard func(gone bool)) *Watched {
	l := &d.lookout
	w := &Watched{drive: d, p: p, heard: heard, touched: time.Now()}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.watched == nil {
		l.watched, l.wake = map[*Watched]bool{}, make(chan struct{}, 1)
	}
	l.watched[w] = true
	if !l.asks {
		// The folder was listed a moment ago, and the first question can wait.
		l.asks, l.asked, l.failed = true, time.Now(), false
		go d.lookRound()
	}
	return w
}

// Touch says that somebody does something in the folder, and wants to see soon what is new.
func (w *Watched) Touch() {
	l := &w.drive.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	w.vain = 0
	if time.Since(w.touched) > often {
		// The one who goes round may have a long pause before it.
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
	w.touched = time.Now()
}

// Stop ends it. heard can be under way at this moment still.
func (w *Watched) Stop() {
	l := &w.drive.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.watched, w)
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Awake is told that the server can be reached again, after the computer slept or the network was away. Whoever has a folder in view sees
// what is new in it at once, and what waits to be sent goes out.
func (d *Drive) Awake() {
	d.mu.Lock()
	d.slow = time.Time{}
	for _, f := range d.folders {
		f.missed = time.Time{}
	}
	d.mu.Unlock()
	l := &d.lookout
	l.mu.Lock()
	l.asked, l.failed = time.Time{}, false
	if l.asks {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
	l.mu.Unlock()
	d.Retry()
}

// Shown returns what is in a folder as far as that is known here, without a question to the server.
func (d *Drive) Shown(p string) ([]Entry, bool) {
	o := d.out.Load()
	if o.stays(p) {
		return o.over(p, &folder{byName: map[string]Entry{}, asked: time.Now()}), true
	}
	d.mu.Lock()
	f := d.folders[p]
	d.mu.Unlock()
	if f == nil {
		if o == nil || !o.unborn(p) {
			return nil, false
		}
		// Made here, and all that is in it is from here too.
		f = &folder{byName: map[string]Entry{}, asked: time.Now()}
	}
	if o == nil {
		return f.entries, true
	}
	return o.over(p, f), true
}

// goes says whether windows are being taken along to or from a path, or with above also to or from one above it. Until that is done nobody says
// that the one is gone and the other has come.
func (d *Drive) goes(p string, above bool) bool {
	l := &d.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	for at := range l.going {
		if at == p || above && below(at, p) {
			return true
		}
	}
	return false
}

// Goes returns where a folder is by now, while those who are in it are being taken along from this path.
func (d *Drive) Goes(p string) (now string, goes bool) {
	l := &d.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	for from, to := range l.goingTo {
		if below(from, p) {
			return to + p[len(from):], true
		}
	}
	return "", false
}

// setOff notes how many more folders are on their way from one path to another.
func (d *Drive) setOff(more int, from, to string) {
	l := &d.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.going == nil {
		l.going, l.goingTo = map[string]int{}, map[string]string{}
	}
	for _, p := range []string{from, to} {
		if l.going[p] += more; l.going[p] <= 0 {
			delete(l.going, p)
			delete(l.goingTo, p)
		}
	}
	if more > 0 {
		l.goingTo[from] = to
	}
}

// tell passes on that there is something new to know about a folder. No lock is held.
func (d *Drive) tell(p string, gone bool) {
	l := &d.lookout
	l.mu.Lock()
	var all []func(bool)
	for w := range l.watched {
		if w.p == p {
			all = append(all, w.heard)
			if !gone {
				// Whoever listed it has found it. When it goes once more, that is news again.
				w.missing = 0
			}
		}
	}
	l.mu.Unlock()
	for _, heard := range all {
		heard(gone)
	}
}

// pause is how long it is until the next question. mu is held.
func (l *lookout) pause() time.Duration {
	every := calm[0].every
	for w := range l.watched {
		quiet := time.Since(w.touched)
		at := slices.IndexFunc(calm, func(c struct{ after, every time.Duration }) bool { return quiet >= c.after })
		every = min(every, calm[at].every)
	}
	if l.failed {
		every = max(every, unheard)
	}
	return every - time.Since(l.asked)
}

// lookRound asks the server now and then, for as long as somebody has a folder in view.
func (d *Drive) lookRound() {
	l := &d.lookout
	for {
		l.mu.Lock()
		if len(l.watched) == 0 {
			l.asks = false
			l.mu.Unlock()
			return
		}
		pause := l.pause()
		l.mu.Unlock()
		if pause > 0 {
			t := time.NewTimer(pause)
			select {
			case <-t.C:
			case <-l.wake:
				// Somebody came or went, and the pause may be another one now.
				t.Stop()
				continue
			}
		}
		err := error(nil)
		if !d.blocks.closed.Load() {
			// A library that was closed has nobody to ask for. The windows on it may still be there.
			err = d.look()
		}
		l.mu.Lock()
		l.asked, l.failed = time.Now(), err != nil
		l.mu.Unlock()
	}
}

// look asks whether the library has changed, and if so lists the folders again that somebody has in view.
func (d *Drive) look() error {
	ctx := Unattended(context.Background())
	var mark Mark
	can := d.index != nil
	if can {
		// One small answer for the whole library, however many folders are in view. The index is left alone: it would read all names.
		var err error
		if mark, err = d.index.census.Mark(ctx); err != nil {
			return err
		}
	}
	l := &d.lookout
	l.mu.Lock()
	var due []*Watched
	// front is the one that somebody touched last.
	var front *Watched
	for w := range l.watched {
		if front == nil || w.touched.After(front.touched) {
			front = w
		}
		if can && w.known && w.mark.same(mark) && w.mark.settled() {
			continue
		}
		// Until then the mark stays as it is, and the next round finds the same.
		if time.Since(w.listed) >= max(share*w.took, often<<min(w.vain, inVain)-time.Second) {
			due = append(due, w)
		}
	}
	// The one that somebody touched last is probably in front. The others take turns.
	slices.SortFunc(due, func(a, b *Watched) int { return b.touched.Compare(a.touched) })
	if len(due) > 1 {
		slices.SortFunc(due[1:], func(a, b *Watched) int { return a.listed.Compare(b.listed) })
	}
	l.mu.Unlock()
	var folders []string
	for _, w := range due {
		if !slices.Contains(folders, w.p) {
			folders = append(folders, w.p)
		}
	}
	if len(folders) > mostWatched && can {
		folders = d.differing(folders, front.p, mark)
	}
	for _, p := range folders[:min(len(folders), mostWatched)] {
		began := time.Now()
		changed, err := d.renew(p)
		took := time.Since(began)
		if errors.Is(err, ErrSignedOut) || errors.Is(err, ErrOffline) {
			return err
		}
		gone := false
		l.mu.Lock()
		for w := range l.watched {
			if w.p != p {
				continue
			}
			w.listed, w.took = time.Now(), took
			// The first time is only to know how the library stands with this listing. A folder that is gone, or closed to the account,
			// stays like that for a while.
			if w.known || err != nil {
				w.vain++
			}
			if changed {
				w.vain = 0
			}
			w.mark, w.known = mark, err == nil
			if w.missing++; !errors.Is(err, ErrNotFound) {
				w.missing = 0
			}
			// Once can be a mistake of the server, and whoever looks at the folder would be sent away from it.
			gone = gone || w.missing == 2
		}
		l.mu.Unlock()
		if gone && !d.out.Load().stays(p) && !d.goes(p, true) {
			if p != "" {
				// The listing of the folder above can be from before that, and then this one would look as if it was there.
				_, _ = d.renew(parent(p))
			}
			d.tell(p, true)
		}
	}
	return nil
}

// differing returns those of many folders in which something is new, by the names, sizes and times of everything in the library. That is one
// request or two in a small one, where the folders one by one would be as many as there are of them, and take many rounds.
func (d *Drive) differing(folders []string, front string, mark Mark) (some []string) {
	x, later := d.index.upTo(mark)
	if x == nil && !later {
		return folders
	}
	alike := map[string]bool{}
	for _, p := range folders {
		if x == nil {
			break
		}
		d.mu.Lock()
		have := d.remembered(p)
		d.mu.Unlock()
		if now, _, there := x.list(p, x.tags); there && have != nil {
			gone, came, changed := Difference(have.entries, now)
			// Whoever has listed it since knows better.
			alike[p] = len(gone)+len(came)+len(changed) == 0 || later && !have.asked.Before(x.swept)
		}
		if !alike[p] {
			some = append(some, p)
		}
	}
	if later {
		// One of the next rounds has a new one. Until then the folder in front is worth a listing of its own, and so are those in which the
		// last one found something that nobody has listed since.
		if slices.Contains(folders, front) && !slices.Contains(some, front) {
			some = slices.Insert(some, 0, front)
		}
		return some
	}
	l := &d.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	for w := range l.watched {
		if alike[w.p] {
			w.mark, w.known, w.missing = x.mark, true, 0
		}
	}
	return some
}

// renew asks the server for a folder, whatever is known of it, and says whether there is something else in it than before.
func (d *Drive) renew(p string) (changed bool, err error) {
	if o := d.out.Load(); o != nil && o.unborn(p) {
		// The server knows nothing of it yet, and that does not mean that it is gone.
		return false, nil
	}
	began := time.Now()
	d.mu.Lock()
	// Also the one on the disk. After a restart, or when the library was off, the next one is held against that.
	before := d.remembered(p)
	next := d.coming[p]
	if d.blocks.closed.Load() {
		// Close forgets what it knows after this lock, and nothing may come after that.
		d.mu.Unlock()
		return false, nil
	}
	if next == nil {
		next = d.expect(p)
		next.direct = true
		go d.fetch(p, next)
	}
	d.mu.Unlock()
	<-next.done
	if next.err == nil && next.asked.Before(began) {
		// That one was on its way before the change, or came out of the index.
		d.mu.Lock()
		if next.missed.After(began) {
			// The index had to do, because the server gave no answer. It would give none now either.
			defer d.mu.Unlock()
			return false, next.why
		}
		if next = d.coming[p]; next == nil && d.blocks.closed.Load() {
			d.mu.Unlock()
			return false, nil
		} else if next == nil {
			next = d.expect(p)
			next.direct = true
			go d.fetch(p, next)
		}
		d.mu.Unlock()
		<-next.done
	}
	if next.err != nil {
		return false, next.err
	}
	return before == nil || !slices.EqualFunc(before.entries, next.entries, same), nil
}

// Difference says what somebody who has seen one listing does not know yet of another: what is gone, what came, and which files have
// another size or time. What only the server can tell apart is no difference to a person.
func Difference(was, now []Entry) (gone, came, changed []Entry) {
	before := make(map[string]Entry, len(was))
	for _, e := range was {
		before[e.Name] = e
	}
	for _, e := range now {
		o, there := before[e.Name]
		delete(before, e.Name)
		switch {
		case !there:
			came = append(came, e)
		case o.Folder != e.Folder:
			// Another thing with the same name.
			gone, came = append(gone, o), append(came, e)
		case !e.Folder && (o.Size != e.Size || !o.Modified.Equal(e.Modified)):
			changed = append(changed, e)
		}
	}
	for _, e := range was {
		if _, left := before[e.Name]; left {
			gone = append(gone, e)
		}
	}
	return gone, came, changed
}
