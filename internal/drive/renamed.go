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
	// follows is how many are at taking along what waits in it, and seeks whether somebody is finding out where it is.
	follows int
	seeks   bool
	// times is how often that was. Two can come at the same moment, and the clock does not say then which of them was first.
	times int
	// since is when somebody began to find out whether it is still where it was, and unsure is whether that is not over. What waits in it goes nowhere
	// before that.
	since  time.Time
	unsure bool
	// apart is a path where it was found and that is another place: nobody has to look at the folders above that once more.
	apart string
	// other is the number of another folder that a listing had in its place, or in that of one above it.
	other string
	// early is whether somebody has just found it under this name, and it is not open there yet. That says nothing about what a person has closed.
	early bool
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
	// mostInARing is how many folders can have got the names of each other at the same time. More than that are put right by the next look.
	mostInARing = 16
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
		g.doubt()
	}
}

// doubt has what waits in a folder wait until somebody knows whether it is still where it was.
func (g *ground) doubt() { g.asked, g.since, g.unsure = time.Time{}, time.Now(), true }

// doubts does that with all of them, after a time in which nobody could ask. mu is held.
func (o *outbox) doubts() {
	o.movedOff = nil
	for _, g := range o.grounds {
		g.doubt()
	}
	o.surveys()
}

// unasked says whether something is in a folder of which nobody knows yet whether it has another name. Another one can have the old one by now, and
// what was saved here does not belong there. mu is held.
func (o *outbox) unasked(p string) bool {
	return slices.ContainsFunc(o.granted(), func(f string) bool {
		g := o.grounds[f]
		return g != nil && (g.follows > 0 || g.unsure) && below(f, p)
	})
}

// granted are the folders that a person has opened, for changes or for deleting too. mu is held.
func (o *outbox) granted() []string {
	all := slices.Clone(o.open)
	for _, f := range o.deleting {
		if !slices.Contains(all, f) {
			all = append(all, f)
		}
	}
	return all
}

// opensAt says whether one of them is at a path. A part of an open folder that is open for deleting too is about that. mu is held.
func (o *outbox) opensAt(f, now string) bool {
	list := o.open
	if !slices.Contains(o.open, f) {
		list = o.deleting
	}
	return now != "" && (slices.Contains(list, now) || Inside(list, now))
}

// forgets drops the numbers of folders that a person has closed. mu is held.
func (o *outbox) forgets() {
	all, before := o.granted(), len(o.grounds)
	for _, f := range all {
		if g := o.grounds[f]; g != nil {
			g.early = false
		}
	}
	maps.DeleteFunc(o.grounds, func(f string, g *ground) bool {
		// A person has closed the folder under the name that it has now. An older one of its names can still be open, and is not about this folder any more:
		// it would be followed there, and be open again.
		now := o.grounds[g.now]
		return g.now != f && now != nil && !now.early && !slices.Contains(all, g.now) && strings.EqualFold(now.number(), g.number())
	})
	maps.DeleteFunc(o.namesakes, func(f string, _ bool) bool { return !slices.Contains(all, f) })
	maps.DeleteFunc(o.grounds, func(f string, _ *ground) bool { return !slices.Contains(all, f) })
	if len(o.grounds) < before && len(all) > 0 {
		go func() {
			o.tracing.Lock()
			defer o.tracing.Unlock()
			o.writeDown()
		}()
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
		for _, g := range o.grounds {
			// Then all goes by the names.
			g.unsure = false
		}
		return
	}
	for _, f := range o.granted() {
		if f == "" {
			// A library has no name that somebody could change there.
			continue
		}
		o.until(groundOf(f), func() error {
			ctx, stop := context.WithTimeout(Unattended(context.Background()), awaited)
			defer stop()
			err := o.survey(ctx, f)
			o.mu.Lock()
			defer o.mu.Unlock()
			// If the server says nothing about that for so long, what waits goes by the name. Without a network nothing goes anywhere, and the first
			// question after that is this one.
			if g := o.grounds[f]; g != nil && g.unsure && (err == nil || refused(err) || time.Since(g.since) >= latest && !errors.Is(err, ErrOffline)) {
				g.unsure = false
			}
			// Also when there is another ground now, which nobody has ever doubted.
			o.stir()
			return err
		})
	}
}

// survey does that for one.
func (o *outbox) survey(ctx context.Context, f string) error {
	o.tracing.Lock()
	defer o.tracing.Unlock()
	o.mu.Lock()
	g, open := o.grounds[f], slices.Contains(o.granted(), f)
	asked := g != nil && !g.asked.IsZero()
	o.mu.Unlock()
	switch {
	case !open:
		return nil
	case g == nil:
		return o.learns(ctx, f)
	case !asked:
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
	open := slices.Contains(o.granted(), f)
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
	// As it is written there: with other capital letters it is another name for programs.
	now, err := finder.Whereabouts(ctx, g.number(), true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	// ours are the paths under which the other folder is open that has the name now, if there is one and it is open.
	another, ours := false, []string(nil)
	if now != f {
		is, err := o.remote.(facts).Facts(ctx, f, true)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		another = err == nil && !strings.EqualFold(is.ID, g.number())
		o.mu.Lock()
		for at, one := range o.grounds {
			if another && at != f && strings.EqualFold(one.number(), is.ID) {
				ours = append(ours, at)
			}
		}
		had := o.grounds[now]
		o.mu.Unlock()
		// Several can have got their names in a ring. Each trade puts one of them right, and the next one has the name then.
		for n := 0; n < mostInARing && had != nil && !strings.EqualFold(had.number(), g.number()); n++ {
			// It has got the name of another one that is open, and that one comes first.
			if had.seeks {
				return o.trades(f, now)
			}
			g.seeks = true
			err := o.traces(ctx, now, had)
			g.seeks = false
			o.mu.Lock()
			over, next := o.grounds[f] != g, o.grounds[now]
			o.mu.Unlock()
			if err != nil || over {
				return err
			}
			if next == had {
				// That one is elsewhere, and this one has its name.
				break
			}
			had = next
		}
	}
	o.mu.Lock()
	open := o.opensAt(f, now)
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
	news := g.now != now || g.asked.IsZero() || open && g.apart == now
	if open {
		// A person has opened that place too. Up to then it was another one.
		g.apart = ""
	}
	if g.now, g.asked = now, time.Now(); now != f && !open && !only {
		g.apart = now
	}
	if has := o.grounds[now]; has != nil && strings.EqualFold(has.number(), g.number()) {
		// It has a name again that it had before, and that one is still open.
		has.now = now
	}
	if only {
		for at, other := range o.grounds {
			if at != f && strings.EqualFold(other.number(), g.number()) {
				was = append(was, at)
			}
		}
		o.grounds[now] = &ground{IDs: slices.Clone(g.IDs), now: now, asked: g.asked, early: true}
	}
	o.mu.Unlock()
	if another && len(ours) > 0 && now != "" && (only || open) && o.drive.Another != nil {
		// Nothing is closed because of that, and until then the name would still say what programs can do in the folder that had it.
		defer o.outside(func() { o.drive.Another(f, ours) })
	}
	switch {
	case only:
		g.numbered(o.drive, now)
		o.outside(func() { o.drive.Renames(was, now, false) })
		o.writeDown()
		o.takesAlong(f, g, another, ours)
		// Whoever looks there next sees the new name and not the old one.
		old, new, same := strings.Split(f, "/"), strings.Split(now, "/"), 0
		for same < len(old)-1 && old[same] == new[same] {
			same++
		}
		go o.drive.afresh(Unattended(context.Background()), strings.Join(old[:same+1], "/"))
	case open && now != f:
		if news && !another {
			o.outside(func() { o.drive.Renames([]string{f}, now, true) })
		}
		if news || another {
			o.takesAlong(f, g, another, ours)
		}
	case another:
		if now != "" {
			// From here on the numbers are about the other one, and what waits belongs to where this one is.
			o.isAt(f, g.number(), now, now)
		}
		return o.givesName(ctx, f, ours)
	}
	return nil
}

// number is that of the folder itself.
func (g *ground) number() string { return g.IDs[len(g.IDs)-1] }

// trades is about two folders that are open and have got the names of each other. Both stay open, and only what is known of them changes places.
// tracing is held.
func (o *outbox) trades(one, other string) error {
	o.mu.Lock()
	a, b := o.grounds[one], o.grounds[other]
	o.grounds[one], o.grounds[other] = &ground{IDs: b.IDs, now: one, asked: time.Now(), times: a.times + 1}, &ground{IDs: a.IDs, now: other, asked: time.Now(), times: b.times + 1}
	numbers := map[string]*ground{one: o.grounds[one], other: o.grounds[other]}
	// Both names are those of open folders, and neither is that of somebody else's.
	delete(o.namesakes, one)
	delete(o.namesakes, other)
	o.mu.Unlock()
	for f, g := range numbers {
		g.numbered(o.drive, f)
	}
	if o.drive.Traded != nil {
		o.outside(func() { o.drive.Traded(one, other) })
	}
	o.writeDown()
	return nil
}

// takesAlong takes what waits in a folder to where that is now, before any of it goes out. another is whether another folder has its name
// already. Whoever does that asks for listings, and those can need tracing. So it goes on when that is free.
func (o *outbox) takesAlong(f string, g *ground, another bool, ours []string) {
	o.mu.Lock()
	g.follows++
	o.mu.Unlock()
	go func() {
		ctx, stop := context.WithTimeout(Unattended(context.Background()), awaited)
		defer stop()
		o.drive.replaced(ctx, f, g.number())
		if another {
			o.tracing.Lock()
			// If that does not go well, the next listing is a reason to look again.
			_ = o.givesName(ctx, f, ours)
			o.tracing.Unlock()
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		g.follows--
		o.stir()
	}()
}

// givesName is about another folder that has the name now of one that is open. If a person has given that name, it is open too, and from now on the name
// is about that one. tracing is held.
func (o *outbox) givesName(ctx context.Context, f string, ours []string) error {
	if o.drive.Another != nil {
		o.outside(func() { o.drive.Another(f, ours) })
	}
	return o.learns(ctx, f)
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
	still, taken := slices.Contains(o.outgrown(), f), o.namesakes[f]
	if still {
		delete(o.namesakes, f)
	}
	// The one that has the name now can be open too, under the one that it had before. What is known here can also still be about the one that had the name
	// first, and what waits for that one has to have an open folder.
	var ours []string
	if g := o.grounds[f]; g != nil {
		for at, one := range o.grounds {
			if at != f && strings.EqualFold(one.number(), g.number()) {
				ours = append(ours, at)
			}
		}
	}
	o.mu.Unlock()
	switch {
	case still && taken && o.drive.Another != nil:
		// If a person has given this name, it stays open for the folder that has it now.
		o.outside(func() { o.drive.Another(f, ours) })
	case still:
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
	for _, f := range o.granted() {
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
	defer func() {
		// What waits in one of them can go now.
		o.mu.Lock()
		defer o.mu.Unlock()
		o.stir()
	}()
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
	for _, f := range o.granted() {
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
		case there && e.Name != name && !known && (id == "" || strings.EqualFold(id, g.IDs[depth])):
			// Only small letters have become capital ones, or the other way round. SharePoint takes them as the same, and programs do not.
			some = append(some, f)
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

// MovedAway returns the folders that a person has opened, and that somebody else has moved to where nothing can be saved from here. With each comes the
// path that it has now. What waits in it stays here until that place is open too.
func (d *Drive) MovedAway() map[string]string {
	o, all := d.out.Load(), map[string]string{}
	if o == nil {
		return all
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, f := range o.granted() {
		if a, is := o.movedOff[f]; is && o.left(f) && !o.opensAt(f, a.to) {
			// Something waits that is from a folder which had the name before. Where the next one is would not help with that.
			all[f] = a.to
		} else if g := o.grounds[f]; g != nil && g.now != "" && g.now != f && g.now == g.apart && !o.opensAt(f, g.now) {
			// apart is set once the numbers of the folders above have been compared. Before that it can have only another name.
			all[f] = g.now
		}
	}
	return all
}

// Taken says whether another folder has the name by now of one of those.
func (d *Drive) Taken(f string) bool {
	o := d.out.Load()
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	a, g := o.movedOff[f], o.grounds[f]
	return a.id != "" && g != nil && !strings.EqualFold(a.id, g.number())
}

// OnlyWaits says whether something is in view here only for what waits in it: somebody else has moved the open folder, and SharePoint has nothing at
// this path any more.
func (d *Drive) OnlyWaits(p string) bool {
	for f := range d.MovedAway() {
		if !under(f, p) {
			continue
		}
		// Another folder can have the name by now, and that one has a page. The last listing can also be from before the move.
		d.mu.Lock()
		has := ""
		if l := d.last(parent(f)); l != nil {
			has = guid(l.byName[path.Base(f)].ETag)
		}
		d.mu.Unlock()
		o := d.out.Load()
		o.mu.Lock()
		defer o.mu.Unlock()
		g := o.grounds[f]
		return has == "" || g != nil && g.now != f && strings.EqualFold(has, g.number())
	}
	return false
}

// Looking returns the folders that a person has opened, and of which nobody knows yet whether they are where they were. After a start that takes a moment.
func (d *Drive) Looking() (all []string) {
	o := d.out.Load()
	if o == nil {
		return nil
	}
	if _, can := o.remote.(facts); !can || d.Renames == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, f := range o.granted() {
		if _, known := o.movedOff[f]; known || f == "" {
			continue
		}
		if g := o.grounds[f]; g == nil || g.unsure || g.asked.IsZero() {
			all = append(all, f)
		}
	}
	return all
}

// outgrown returns the open folders that have another name now, and to whose old one nothing from here belongs any more. mu is held.
func (o *outbox) outgrown() (all []string) {
	for f, g := range o.grounds {
		if g.now != f && g.follows == 0 && o.opensAt(f, g.now) && o.idle(f) || o.namesakes[f] && !o.left(f) {
			all = append(all, f)
		}
	}
	return all
}

// left says whether something waits in an open folder that was saved in the one that had this name before. mu is held.
func (o *outbox) left(f string) bool {
	// Nobody knows a number when there was nothing with that name yet.
	number := ""
	if g := o.grounds[f]; g != nil {
		number = g.number()
	}
	for in, some := range o.in {
		if !below(f, in) {
			continue
		}
		for _, d := range some {
			if id := d.insideOf(f); id != "" && !strings.EqualFold(id, number) {
				return true
			}
		}
	}
	return false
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
