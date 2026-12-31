package drive

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// ground is a folder that a person has opened for changes, by its number and those of all above it. Somebody else can give each of them another
// name, and the numbers stay. So the drive can tell a folder that is only called something else from one that is somewhere else now, where other
// people may see what is in it.
type ground struct {
	// IDs are those numbers, one for each name in the path.
	IDs []string `json:"ids"`
	// now is where it was when the server was asked last, at asked. It is "" when it was nowhere.
	now   string
	asked time.Time
	// times is how often that was. Two can come at the same moment, and the clock does not say then which of them was first.
	times int
	// apart is a path where it was found and that is another place: nobody has to look at the folders above that once more.
	apart string
	// other is the number of another folder that a listing had in its place, or in that of one above it.
	other string
}

// groundOf is what somebody finds out about a folder that is open for changes.
type groundOf string

// grounds is the name of the file that has them. The drive can be down while somebody gives a folder another name.
const grounds = "folders.numbers"

const (
	// opens is how long whoever finds a new name waits until the folder is open under it.
	opens = 5 * time.Second
	// elsewhereFor is how long nobody asks again where a folder is that is known to be elsewhere, only because a listing does not have it.
	elsewhereFor = 10 * time.Minute
)

// facts is a remote that says which folder is at a path.
type facts interface {
	Facts(ctx context.Context, p string, folder bool) (Facts, error)
}

// readGrounds reads what the last run knew.
func (o *outbox) readGrounds() {
	data, err := os.ReadFile(o.file(grounds))
	if err != nil || json.Unmarshal(data, &o.grounds) != nil || o.grounds == nil {
		// Then they are found out once more.
		o.grounds = map[string]*ground{}
	}
	maps.DeleteFunc(o.grounds, func(f string, g *ground) bool { return g == nil || len(g.IDs) != len(strings.Split(f, "/")) })
	for f, g := range o.grounds {
		g.numbered(o.drive, f)
	}
}

// numbered has those who look for a folder that is gone know its number, also when nobody has listed it under this name.
func (g *ground) numbered(d *Drive, f string) {
	numbers, names := map[string]string{}, strings.Split(f, "/")
	for i, id := range g.IDs {
		numbers[strings.Join(names[:i+1], "/")] = id
	}
	d.wasAt(numbers)
}

// writeDown puts them on the disk. tracing is held.
func (o *outbox) writeDown() {
	o.mu.Lock()
	data, err := json.Marshal(o.grounds)
	o.mu.Unlock()
	if err == nil {
		err = place.Write(o.file(grounds), data)
	}
	if err != nil {
		// It matters only if somebody gives such a folder another name while the drive is down.
		o.tell("the numbers of the folders that are open for changes could not be written down: %v", err)
	}
}

// closed deletes them once a person has closed all folders. Whoever looks into the folder of the outbox finds nothing then.
func (o *outbox) closed() {
	none := func() bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		return len(o.open) == 0
	}
	if !none() {
		// This can be on behalf of somebody who has tracing, and waits until another folder is open.
		return
	}
	o.tracing.Lock()
	defer o.tracing.Unlock()
	if none() {
		_ = system.Remove(o.file(grounds))
	}
}

// surveys finds out the numbers of all folders that are open for changes. After a start it also looks whether they are where they were. mu is held.
func (o *outbox) surveys() {
	if _, can := o.remote.(facts); !can || o.drive.Renames == nil {
		return
	}
	maps.DeleteFunc(o.grounds, func(f string, _ *ground) bool { return !slices.Contains(o.open, f) })
	for _, f := range o.open {
		if f == "" {
			// A library has no name that somebody could change there.
			continue
		}
		o.until(groundOf(f), func() error {
			ctx, stop := context.WithTimeout(Unattended(context.Background()), awaited)
			defer stop()
			return o.survey(ctx, f)
		})
	}
}

// survey does that for one.
func (o *outbox) survey(ctx context.Context, f string) error {
	o.tracing.Lock()
	defer o.tracing.Unlock()
	o.mu.Lock()
	g, open := o.grounds[f], slices.Contains(o.open, f)
	o.mu.Unlock()
	switch {
	case !open:
		return nil
	case g == nil:
		return o.learns(ctx, f)
	case g.asked.IsZero():
		return o.traces(ctx, f, g)
	}
	return nil
}

// learns asks for the numbers of a folder that is open for changes, and of those above it. tracing is held.
func (o *outbox) learns(ctx context.Context, f string) error {
	names := strings.Split(f, "/")
	g := &ground{now: f, asked: time.Now()}
	for i := range names {
		is, err := o.remote.(facts).Facts(ctx, strings.Join(names[:i+1], "/"), true)
		if errors.Is(err, ErrNotFound) {
			// The first listing that has it is a reason to ask again.
			return nil
		} else if err != nil {
			return err
		}
		g.IDs = append(g.IDs, strings.ToLower(is.ID))
	}
	o.mu.Lock()
	open := slices.Contains(o.open, f)
	if open {
		o.grounds[f] = g
	}
	o.mu.Unlock()
	if open {
		g.numbered(o.drive, f)
		o.writeDown()
	}
	return nil
}

// traces asks where a folder that is open for changes is now. If only names have changed, of it or of folders above it, it stays open for changes
// there: it is the same folder in the same place, and the same people see it. tracing is held.
func (o *outbox) traces(ctx context.Context, f string, g *ground) error {
	finder, can := o.remote.(Finder)
	if !can {
		return nil
	}
	now, err := o.drive.whereabouts(ctx, finder, g.IDs[len(g.IDs)-1], true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	o.mu.Lock()
	open := now != "" && (slices.Contains(o.open, now) || Inside(o.open, now))
	o.mu.Unlock()
	only := false
	if now != "" && now != f && !open && now != g.apart {
		if only, err = o.onlyRenamed(ctx, now, g.IDs); err != nil {
			return err
		}
	}
	was := []string{f}
	o.mu.Lock()
	g.times++
	if g.now, g.asked = now, time.Now(); now != f && !open && !only {
		g.apart = now
	}
	if has := o.grounds[now]; has != nil && has.IDs[len(has.IDs)-1] == g.IDs[len(g.IDs)-1] {
		// It has a name again that it had before, and that one is still open.
		has.now = now
	}
	if only {
		for at, other := range o.grounds {
			if at != f && other.IDs[len(other.IDs)-1] == g.IDs[len(g.IDs)-1] {
				was = append(was, at)
			}
		}
		o.grounds[now] = &ground{IDs: slices.Clone(g.IDs), now: now, asked: g.asked}
	}
	o.mu.Unlock()
	switch {
	case only:
		g.numbered(o.drive, now)
		o.outside(func() { o.drive.Renames(was, now) })
		o.writeDown()
		// Whoever looks there next sees the new name and not the old one.
		old, new, same := strings.Split(f, "/"), strings.Split(now, "/"), 0
		for same < len(old)-1 && old[same] == new[same] {
			same++
		}
		go o.drive.afresh(Unattended(context.Background()), strings.Join(old[:same+1], "/"))
	case now != f:
		// Somebody can have made another folder with its name, which is open by that name. From now on it is about that one.
		if is, err := o.remote.(facts).Facts(ctx, f, true); err == nil && !strings.EqualFold(is.ID, g.IDs[len(g.IDs)-1]) {
			return o.learns(ctx, f)
		}
	}
	return nil
}

// outside does something outside of the drive that opens or closes a folder. Whoever does that wants to look at things here too, and nobody waits for
// them for ever. tracing is held, so that one of them comes after the other.
func (o *outbox) outside(f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	late := time.NewTimer(opens)
	defer late.Stop()
	select {
	case <-done:
	case <-late.C:
	}
}

// closesOld has a folder closed that has another name now, unless it has this one again since somebody looked.
func (o *outbox) closesOld(f string) {
	o.tracing.Lock()
	defer o.tracing.Unlock()
	o.mu.Lock()
	still := slices.Contains(o.outgrown(), f)
	o.mu.Unlock()
	if still {
		o.outside(func() { o.drive.Unused(f) })
	}
}

// onlyRenamed says whether all folders above a path are the ones with these numbers. Then the last one is where it was, whatever they are called.
func (o *outbox) onlyRenamed(ctx context.Context, now string, ids []string) (bool, error) {
	names := strings.Split(now, "/")
	if len(names) != len(ids) {
		return false, nil
	}
	for i := range names[:len(names)-1] {
		is, err := o.remote.(facts).Facts(ctx, strings.Join(names[:i+1], "/"), true)
		if err != nil {
			// Somebody moves things around at this moment, or the server cannot be asked.
			return false, err
		}
		if !strings.EqualFold(is.ID, ids[i]) {
			return false, nil
		}
	}
	return true, nil
}

// fits is that of the outbox, after a look whether the folders that are open for changes have other names by now.
func (d *Drive) fits(ctx context.Context, from, to string) bool {
	o := d.out.Load()
	if o.fits(from, to) {
		return true
	}
	o.mu.Lock()
	var inside []string
	for _, f := range o.open {
		if g := o.grounds[f]; g != nil && below(from, f) {
			inside = append(inside, f)
		}
	}
	o.mu.Unlock()
	return len(inside) > 0 && d.trace(ctx, inside) == nil && o.fits(from, to)
}

// trace finds out where some of the folders are now that are open for changes.
func (d *Drive) trace(ctx context.Context, some []string) error {
	o, before := d.out.Load(), map[*ground]int{}
	o.mu.Lock()
	for _, f := range some {
		if g := o.grounds[f]; g != nil {
			before[g] = g.times
		}
	}
	o.mu.Unlock()
	o.tracing.Lock()
	defer o.tracing.Unlock()
	for _, f := range some {
		o.mu.Lock()
		g := o.grounds[f]
		times, same := before[g]
		done := g == nil || !same || g.times != times
		o.mu.Unlock()
		if done {
			// Somebody else has just done that.
			continue
		}
		if err := o.traces(ctx, f, g); err != nil {
			return err
		}
	}
	return nil
}

// astray looks in a new listing for the folders that are open for changes, and finds out where those are that it does not have, or that have the
// place of another one. gone is whether the server does not have the folder at all that the listing is of.
func (d *Drive) astray(ctx context.Context, p string, entries []Entry, gone bool) {
	o := d.out.Load()
	if o == nil || d.Renames == nil {
		return
	}
	// By the names in small letters, as SharePoint takes them.
	has := make(map[string]Entry, len(entries))
	for _, e := range entries {
		has[strings.ToLower(e.Name)] = e
	}
	depth := 0
	if p != "" {
		depth = strings.Count(p, "/") + 1
	}
	var some []string
	o.mu.Lock()
	for _, f := range o.open {
		if f == "" || !below(p, f) {
			continue
		}
		g := o.grounds[f]
		if id := guid(has[itself].ETag); !gone && f == p {
			// Somebody can look into a new folder with its name before the one above is listed again.
			if g != nil && id != "" && !strings.EqualFold(id, g.IDs[depth-1]) && g.other != id {
				g.other, some = id, append(some, f)
			}
			continue
		}
		// That it is elsewhere is known then, and nobody asks again because of each listing.
		known := g != nil && g.now != f && time.Since(g.asked) < elsewhereFor
		if gone {
			if g != nil && !known {
				some = append(some, f)
			}
			continue
		}
		name := strings.Split(f, "/")[depth]
		e, there := has[strings.ToLower(name)]
		switch id := guid(e.ETag); {
		case g == nil:
			if there && path.Join(p, name) == f {
				// It was not there when somebody asked for its number.
				o.surveys()
			}
		case there && (id == "" || strings.EqualFold(id, g.IDs[depth])):
			// An index has no numbers of folders.
			if id != "" && path.Join(p, name) == f {
				// It can have been elsewhere for some time.
				g.now = f
			}
		case known && (!there || g.other == id):
		default:
			if some = append(some, f); there {
				// A listing below that one does not have it at all, and says nothing about which one has its place above.
				g.other = id
			}
		}
	}
	o.mu.Unlock()
	if len(some) > 0 {
		// What cannot be found out now is found out by the next listing.
		_ = d.trace(ctx, some)
	}
}

// There says whether a folder is at a path, as far as that is known here.
func (d *Drive) There(p string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	return f != nil && f.byName[path.Base(p)].Folder
}

// outgrown returns the open folders that have another name now, and to whose old one nothing from here belongs any more. mu is held.
func (o *outbox) outgrown() (all []string) {
	for f, g := range o.grounds {
		if g.now != "" && g.now != f && (slices.Contains(o.open, g.now) || Inside(o.open, g.now)) && o.idle(f) {
			all = append(all, f)
		}
	}
	return all
}

// idle says whether nothing from here is at a path or below it, on its way or in the hands of a program. mu is held.
func (o *outbox) idle(p string) bool {
	if o.waits(p) || o.at(p) != nil || o.inHands(p).some {
		return false
	}
	for in, some := range o.in {
		if below(p, in) && len(some) > 0 {
			return false
		}
	}
	for at := range o.aways {
		if below(p, at) {
			return false
		}
	}
	touches := func(at string) bool { return below(p, at) || below(at, p) }
	return !slices.ContainsFunc(o.ways, func(w *way) bool {
		if w.to == "" {
			return below(p, w.from)
		}
		// A program can know a path from before that leads on from here, or that led here when somebody looked last. The way ends as soon as there is
		// something with the old name again, and then it is this one that the program saves to.
		return (touches(w.from) || touches(w.to)) && (w.unknown || len(w.programs) > 0)
	})
}
