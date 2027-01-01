// Package config keeps the settings, and the libraries that were found last. The commands write
// them and the service reads them.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/system"
)

// Account is a server that somebody signed in to.
type Account struct {
	Host  string `json:"host"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Library is a document library under the name it has in the folder.
type Library struct {
	// Name is Site/Library, and also the path in the folder.
	Name string `json:"name"`
	Host string `json:"host"`
	// Web and Root are the decoded paths of the site and of the library on the server.
	Web  string `json:"web"`
	Root string `json:"root"`
}

// ID tells a library from all others, also after its name changed.
func (l Library) ID() string { return l.Host + l.Root }

// Place is a folder in a library, which has this ID.
type Place struct {
	Library string `json:"library"`
	Path    string `json:"path"`
}

// Config is what a person set.
type Config struct {
	// Folder is where the libraries show up.
	Folder string `json:"folder"`
	// Copies is how many bytes the copies on the disk may have.
	Copies   int64     `json:"copies"`
	Accounts []Account `json:"accounts"`
	// On are the libraries in the folder.
	On []Library `json:"on"`
	// Write are the folders that are open for changes: paths in a library, by its ID. "" is all of it, and a library that is
	// not here can only be read.
	Write map[string][]string `json:"write,omitempty"`
	// Called are those of them that nobody has named: a person opened them under another name, and somebody else has changed that since. By the ID of
	// the library, it has the path of each with the one that the person gave. That one stays in Write, for a folder that gets this name some day. Once
	// there is one, the two have nothing to do with each other any more, and what the person gave begins with a slash here.
	Called map[string]map[string]string `json:"called,omitempty"`
	// Past are the folders that are open under a name that nothing has now, because somebody has given what had it another one. A name that a person
	// gave stays open like that. The others are closed as soon as nothing from here belongs there any more.
	Past map[string][]string `json:"past,omitempty"`
	// Delete are those of them in which programs may also delete, move and rename what is on SharePoint, in the same way. Deletes
	// says which of them count.
	Delete map[string][]string `json:"delete,omitempty"`
	// Offline are the folders that are on this computer as a whole, by the ID of their library.
	Offline map[string][]drive.Stocked `json:"offline,omitempty"`
	// OfflineBy is the one that run was started with the last time, as somebody typed it.
	OfflineBy string `json:"offline_by,omitempty"`
	// Braked is when so much was deleted that it was stopped. Nothing can be deleted then until a person opens a folder for it again.
	Braked time.Time `json:"braked,omitzero"`
	// BrakedIn is the folder in which that was, as a path that begins with the name of its library.
	BrakedIn string `json:"braked_in,omitempty"`
	// SaveOnly is whether a person took deleting away from a folder. A drive that was started with --delete leaves it like that then,
	// also after a restart, until a person opens the folder that the drive was started with for it again.
	SaveOnly bool `json:"save_only,omitempty"`
	// ByHand is whether somebody chose them after the drive was started with a folder of its own. It does not open that one again then.
	ByHand bool `json:"by_hand,omitempty"`
	// Own is the folder that the drive was started with, once it has been found.
	Own *Place `json:"own,omitempty"`
	// Link is the sharing link that the drive was started with when it opened its folder. Where one leads is not in it.
	Link string `json:"link,omitempty"`
	// Renew is what happens when a sign-in ends, and "" is the usual.
	Renew string `json:"renew,omitempty"`
	// NoTray is whether the person wants no icon in the taskbar of Windows.
	NoTray bool `json:"no_tray,omitempty"`
}

// Open are the folders of a library in which something may be changed.
func (c Config) Open(l Library) []string { return c.Write[l.ID()] }

// Deletes are the folders of a library in which something may be deleted, moved and renamed. Each of them is open for changes: this
// looks, since somebody can have written the settings by hand.
func (c Config) Deletes(l Library) []string {
	if !c.Braked.IsZero() {
		return nil
	}
	return within(c.Delete[l.ID()], c.Open(l))
}

// within are those of some folders that are among others or below one of them.
func within(some, others []string) []string {
	return slices.DeleteFunc(slices.Clone(some), func(f string) bool { return !slices.Contains(others, f) && !drive.Inside(others, f) })
}

// with adds a folder to others. It takes the place of those below it.
func with(open []string, folder string) []string {
	open = slices.DeleteFunc(slices.Clone(open), func(f string) bool { return f == folder || drive.Inside([]string{folder}, f) })
	if !drive.Inside(open, folder) {
		open = append(open, folder)
	}
	slices.Sort(open)
	return open
}

// set gives a library other folders in one of the two lists. Whoever has a copy of the settings keeps what is in there.
func set(list *map[string][]string, l Library, open []string) {
	now := maps.Clone(*list)
	if now == nil {
		now = map[string][]string{}
	}
	if now[l.ID()] = open; len(open) == 0 {
		delete(now, l.ID())
	}
	*list = now
}

// Allow opens a folder of a library for changes. It takes the place of those below it, and says nothing about deleting: where that is
// on it stays on.
func (c *Config) Allow(l Library, folder string) {
	if c.Hidden(l, folder) {
		// Somebody has seen that there is one with this name again, and now it is a person who has opened that.
		c.call(l, folder, "")
		c.Part(l, folder)
	}
	set(&c.Write, l, with(c.Open(l), folder))
	c.Link = ""
}

// Kept are the folders of a library that are on this computer as a whole.
func (c Config) Kept(l Library) []drive.Stocked { return c.Offline[l.ID()] }

// setKept gives a library other folders to keep. Whoever has a copy of the settings keeps what is in there.
func (c *Config) setKept(l Library, folders []drive.Stocked) {
	now := maps.Clone(c.Offline)
	if now == nil {
		now = map[string][]drive.Stocked{}
	}
	slices.SortFunc(folders, func(a, b drive.Stocked) int { return strings.Compare(a.Path, b.Path) })
	if now[l.ID()] = folders; len(folders) == 0 {
		delete(now, l.ID())
	}
	c.Offline = now
}

// KeepHere keeps a folder on this computer. It takes the place of those below it, and in says which one it is a part of already, if there is one.
func (c *Config) KeepHere(l Library, folder string) (in string, twice bool) {
	all := c.Kept(l)
	for _, f := range all {
		if f.Path == folder || drive.Inside([]string{f.Path}, folder) {
			return f.Path, true
		}
	}
	all = slices.DeleteFunc(slices.Clone(all), func(f drive.Stocked) bool { return drive.Inside([]string{folder}, f.Path) })
	c.setKept(l, append(all, drive.Stocked{Path: folder}))
	return "", false
}

// KeepBy is KeepHere for the folder that run was started with. by is how somebody typed it there.
func (c *Config) KeepBy(l Library, folder, by string) {
	in, twice := c.KeepHere(l, folder)
	if !twice {
		in = folder
	}
	all := slices.Clone(c.Kept(l))
	for i := range all {
		if all[i].Path == in {
			all[i].By = by
		}
	}
	c.setKept(l, all)
	c.OfflineBy = by
}

// KeptBy says whether the folder that run was started with is still kept, whatever its name is now.
func (c Config) KeptBy(by string) bool {
	return c.OfflineBy == by && slices.ContainsFunc(c.On, func(l Library) bool {
		return slices.ContainsFunc(c.Kept(l), func(f drive.Stocked) bool { return f.By == by })
	})
}

// KeepNoMore takes that back, and says whether the folder was one of them.
func (c *Config) KeepNoMore(l Library, folder string) bool {
	all := slices.DeleteFunc(slices.Clone(c.Kept(l)), func(f drive.Stocked) bool { return f.Path == folder })
	if len(all) == len(c.Kept(l)) {
		return false
	}
	c.setKept(l, all)
	return true
}

// KeepOnly takes it back for all folders of all libraries but these.
func (c *Config) KeepOnly(stays func(l Library, folder string) bool) {
	c.OfflineBy = ""
	for _, l := range c.On {
		c.setKept(l, slices.DeleteFunc(slices.Clone(c.Kept(l)), func(f drive.Stocked) bool { return !stays(l, f.Path) }))
	}
}

// KeepNumbered notes the number of a folder that is kept, and KeepMoved where one with a number is now. Both say whether that is news.
func (c *Config) KeepNumbered(l Library, folder, id string) bool {
	return c.changeKept(l, func(f *drive.Stocked) bool { return f.Path == folder && f.ID == "" }, drive.Stocked{Path: folder, ID: id})
}

func (c *Config) KeepMoved(l Library, id, now string) bool {
	return c.changeKept(l, func(f *drive.Stocked) bool { return f.ID == id && f.Path != now }, drive.Stocked{Path: now, ID: id})
}

func (c *Config) changeKept(l Library, which func(*drive.Stocked) bool, to drive.Stocked) bool {
	all := slices.Clone(c.Kept(l))
	i := slices.IndexFunc(all, func(f drive.Stocked) bool { return which(&f) })
	if i < 0 {
		return false
	}
	// It can be in another one now that is kept too, and is there twice otherwise.
	to.By = all[i].By
	rest := slices.Delete(all, i, i+1)
	// One with this name and another number has moved too, and nobody has told that yet. It stays until then.
	same := func(f drive.Stocked) bool { return f.Path == to.Path && (f.ID == "" || to.ID == "" || f.ID == to.ID) }
	if in := slices.IndexFunc(rest, func(f drive.Stocked) bool { return same(f) || drive.Inside([]string{f.Path}, to.Path) }); in >= 0 {
		rest[in].By = cmp.Or(rest[in].By, to.By)
	} else {
		// So can one with a number that seems to be in this one: the folder above it had this name until now. Where it is instead is told in a moment.
		rest = append(slices.DeleteFunc(rest, func(f drive.Stocked) bool {
			return drive.Inside([]string{to.Path}, f.Path) && (f.ID == "" || to.ID == "")
		}), to)
	}
	c.setKept(l, rest)
	return true
}

// opened are the folders of a library that a person has opened, for changes or for deleting too, by all of their names.
func (c Config) opened(l Library) []string {
	all := slices.Concat(c.Open(l), c.Delete[l.ID()])
	slices.Sort(all)
	return slices.Compact(all)
}

// Follow lets a folder that is open for changes stay so under the path that it has now, and with it all that can be deleted there. from can also be
// a folder above it. It says whether there was one.
func (c *Config) Follow(l Library, from, to string) (found bool) { return c.follow(l, from, to, true) }

// Beside is Follow for one whose name another folder has by now. Both are open then, and have nothing to do with each other: each is closed by itself.
func (c *Config) Beside(l Library, from, to string) (found bool) { return c.follow(l, from, to, false) }

func (c *Config) follow(l Library, from, to string, same bool) (found bool) {
	for _, f := range c.opened(l) {
		if from == "" || f != from && !drive.Inside([]string{from}, f) {
			continue
		}
		if found = true; f != from && c.Hidden(l, f) {
			// Nothing in there is called that any more, and it does not begin again under the new name.
			continue
		}
		now, deletes := to+strings.TrimPrefix(f, from), slices.Contains(c.Delete[l.ID()], f)
		// Under a name that nobody has given programs can do what they can in the folder that has it now. That says nothing about the one before.
		deletes = deletes && (same || c.Called[l.ID()][f] == "")
		if slices.Contains(c.Open(l), f) {
			// A person can have opened that one themselves meanwhile, and says then what programs can do there.
			deletes = deletes && !slices.Contains(c.Open(l), now)
			set(&c.Write, l, with(c.Open(l), now))
		}
		if deletes {
			// Also after the brake: these do not count then, whatever they are called.
			set(&c.Delete, l, with(c.Delete[l.ID()], now))
		}
		if same {
			c.Meet(l, f, now)
		}
	}
	if rest, in := strings.CutPrefix(c.BrakedIn+"/", l.Name+"/"+from+"/"); found && in {
		// This is where a person is told to turn it on again.
		c.BrakedIn = strings.TrimSuffix(l.Name+"/"+to+"/"+rest, "/")
	}
	return found
}

// Meet notes that a folder which is open is called something else now, and is open under that name too. It says whether that is news.
func (c *Config) Meet(l Library, was, now string) (news bool) {
	past, all := c.Past[l.ID()], c.opened(l)
	if was == now || !slices.Contains(all, was) || !slices.Contains(all, now) {
		// In another folder that is open it has no name of its own.
		return false
	}
	// It can have the name again that a person gave it, and there is nothing to note about that one.
	if c.Given(l, was) != now && c.Called[l.ID()][now] == "" {
		c.call(l, now, cmp.Or(c.Called[l.ID()][was], was))
		news = true
	}
	if named := c.Called[l.ID()][now]; named != "" && named != cmp.Or(c.Called[l.ID()][was], was) && c.Given(l, was) != now && c.deletesIn(l, now) && !c.deletesIn(l, was) {
		// It was a name of another folder, in which something could be deleted. Nobody has allowed that in this one.
		c.lets(l, now, false)
		news = true
	}
	if !slices.Contains(past, was) || slices.Contains(past, now) {
		set(&c.Past, l, append(slices.DeleteFunc(slices.Clone(past), func(f string) bool { return f == was || f == now }), was))
		news = true
	}
	return news
}

// Part notes that another folder has the name now under which one is open. A person has opened that name, and so both are open, but they have
// nothing to do with each other any more: each is closed by itself. It says whether that is news.
func (c *Config) Part(l Library, folder string) bool {
	past, all := c.Past[l.ID()], c.Followed(l, folder)
	if !slices.Contains(past, folder) && len(all) == 0 {
		return false
	}
	set(&c.Past, l, slices.DeleteFunc(slices.Clone(past), func(f string) bool { return f == folder }))
	was := c.alone(l, folder)
	for _, now := range all {
		c.call(l, now, was)
	}
	return true
}

// Hand notes that a name under which one folder is open is that of another one now, which is open too, under these paths. If nobody has given that name, it
// has nothing to do with the first one any more, and programs can do there what they can do in the other one. Only deleting does not begin because of that:
// names can change again before somebody looks, and then the one that has this name is not the one for which a person has allowed it. It says whether that
// is news.
func (c *Config) Hand(l Library, folder string, others []string) bool {
	news := c.Part(l, folder)
	if c.Called[l.ID()][folder] == "" {
		return news
	}
	named, deletes := "", false
	for _, other := range others {
		if slices.Contains(c.opened(l), other) {
			named = cmp.Or(named, c.Called[l.ID()][other], other)
			deletes = deletes || c.deletesIn(l, other)
		}
	}
	deletes = deletes && c.deletesIn(l, folder)
	if named == "" || c.Called[l.ID()][folder] == named && c.deletesIn(l, folder) == deletes {
		return news
	}
	c.call(l, folder, named)
	c.lets(l, folder, deletes)
	return true
}

// Single says whether this is a folder that was turned on by its own address, and no whole library.
func (l Library) Single() bool { return strings.Contains(strings.TrimPrefix(l.Root, l.Web+"/"), "/") }

// deletesIn says whether something can be deleted in a folder, once the brake is off.
func (c Config) deletesIn(l Library, folder string) bool {
	return slices.Contains(c.Delete[l.ID()], folder) || drive.Inside(c.Delete[l.ID()], folder)
}

// lets says for one folder that is open whether something can be deleted there too.
func (c *Config) lets(l Library, folder string, deletes bool) {
	if deletes {
		set(&c.Delete, l, with(c.Delete[l.ID()], folder))
		return
	}
	set(&c.Delete, l, slices.DeleteFunc(slices.Clone(c.Delete[l.ID()]), func(f string) bool { return f == folder }))
}

// alone is a name for a folder that a person has opened under one that belongs to another folder now. Two of them can have had it one after the other.
func (c Config) alone(l Library, folder string) string {
	was := "/" + strings.TrimLeft(folder, "/")
	for len(c.Followed(l, was)) > 0 {
		was = "/" + was
	}
	return was
}

// Trade notes that two folders which are both open have got the names of each other.
func (c *Config) Trade(l Library, one, other string) {
	a, b := c.Called[l.ID()][one], c.Called[l.ID()][other]
	// A name that a person gave says itself what programs can do there. Under one that nobody gave they can do what they could in the folder that has
	// it now.
	first, second := c.deletesIn(l, one), c.deletesIn(l, other)
	if a != "" {
		c.lets(l, one, second)
	}
	if b != "" {
		c.lets(l, other, first)
	}
	if a == "" || b == "" {
		// A person has given one of the names, and it is that of the other folder now. From now on each is what it is called.
		for _, f := range []string{one, other} {
			c.Part(l, f)
			if named := c.Called[l.ID()][f]; named != "" {
				c.call(l, f, c.alone(l, named))
			}
		}
		return
	}
	c.call(l, one, b)
	c.call(l, other, a)
}

// Renamed opens a folder under the names that it had in other settings too, after somebody has opened it once more under the name that a person has
// given it. there is whether a folder has that name now.
func (c *Config) Renamed(was Config, l Library, named string, there bool) {
	if !slices.Contains(c.opened(l), named) {
		// All above it is open.
		return
	}
	var now, past []string
	for _, f := range was.opened(l) {
		switch {
		case f == named || was.Given(l, f) != named:
		case was.Hidden(l, f):
			past = append(past, f)
		default:
			now = append(now, f)
		}
	}
	for _, f := range slices.Concat(past, now) {
		c.Follow(l, named, f)
	}
	if len(now) > 0 {
		for _, f := range past {
			c.Meet(l, f, now[0])
		}
	}
	if there {
		c.Part(l, named)
	}
}

// Outgrow closes a folder that is open only because one that a person has opened was called like that for some time. It says whether it was one.
func (c *Config) Outgrow(l Library, folder string) bool {
	if c.Called[l.ID()][folder] == "" {
		return false
	}
	c.Refuse(l, folder)
	// It can be a part of one that stays open for saving.
	c.lets(l, folder, false)
	return true
}

// Hidden says whether a folder that is open is only a name that one of them had: nobody has to see it as long as nothing is called that.
func (c Config) Hidden(l Library, folder string) bool {
	return slices.Contains(c.Past[l.ID()], folder)
}

// Followed are the paths under which a folder is open too that a person has opened under this one.
func (c Config) Followed(l Library, named string) (all []string) {
	for now, before := range c.Called[l.ID()] {
		if before == named {
			all = append(all, now)
		}
	}
	slices.Sort(all)
	return all
}

// Given is the name that a person gave a folder that is open. Another one can have it by now.
func (c Config) Given(l Library, folder string) string {
	return cmp.Or(strings.TrimLeft(c.Called[l.ID()][folder], "/"), folder)
}

// Same are all paths under which a folder is open, with this one.
func (c Config) Same(l Library, folder string) []string {
	named := cmp.Or(c.Called[l.ID()][folder], folder)
	all := append(c.Followed(l, named), folder)
	if slices.Contains(c.opened(l), named) {
		all = append(all, named)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// call notes how a person has called a folder that is open under another path, or forgets that. Whoever has a copy of the settings keeps what is
// in there.
func (c *Config) call(l Library, now, named string) {
	if named == "" && c.Called[l.ID()][now] == "" {
		return
	}
	all, of := maps.Clone(c.Called), maps.Clone(c.Called[l.ID()])
	if all == nil {
		all = map[string]map[string]string{}
	}
	if of == nil {
		of = map[string]string{}
	}
	if of[now] = named; named == "" {
		delete(of, now)
	}
	if all[l.ID()] = of; len(of) == 0 {
		delete(all, l.ID())
	}
	c.Called = all
}

// AllowDeleting opens a folder of a library for changes, and for deleting, moving and renaming. After the brake it is open there and
// nowhere else: a person names each folder again.
func (c *Config) AllowDeleting(l Library, folder string) {
	braked := !c.Braked.IsZero()
	if braked {
		c.Delete, c.Braked, c.BrakedIn = nil, time.Time{}, ""
	}
	c.Allow(l, folder)
	set(&c.Delete, l, with(c.Deletes(l), folder))
	switch own := c.Own; {
	case own != nil && own.Library == l.ID() && (own.Path == folder || drive.Inside([]string{folder}, own.Path)):
		c.SaveOnly = false
	case own != nil && braked:
		// It is off in the folder that the drive was started with, and this says nothing about that one.
		c.SaveOnly = true
	}
}

// AboveError means that a folder cannot be for saving only, because it is in one that is open for deleting too.
type AboveError struct {
	// Folder is that one, and "" is all of the library.
	Folder string
}

func (e *AboveError) Error() string {
	if e.Folder == "" {
		return "all of its library is open for deleting too"
	}
	return "it is in " + e.Folder + ", which is open for deleting too"
}

// OnlySave opens a folder of a library for changes, and closes it and all below it for deleting. It returns the folders that were
// open for that. In a folder that stays open for deleting it changes nothing and returns an *AboveError.
func (c *Config) OnlySave(l Library, folder string) (lowered []string, err error) {
	deletes := c.Deletes(l)
	for _, f := range deletes {
		if drive.Inside([]string{f}, folder) {
			return nil, &AboveError{f}
		}
	}
	c.Allow(l, folder)
	// What a folder that has another name now was called may be one some day, and it is not open for more than this one.
	names := c.Same(l, folder)
	below := func(f string) bool { return slices.Contains(names, f) || drive.Inside(names, f) }
	// After the brake these are in the settings too, and none of them counts.
	set(&c.Delete, l, slices.DeleteFunc(slices.Clone(c.Delete[l.ID()]), below))
	lowered = slices.DeleteFunc(deletes, func(f string) bool { return !below(f) })
	c.SaveOnly = c.SaveOnly || len(lowered) > 0
	return lowered, nil
}

// CloseAll closes all folders of all libraries, for changes and for deleting. Nothing else may empty Write, which would leave Delete behind.
func (c *Config) CloseAll() { c.Write, c.Delete, c.Called, c.Past = nil, nil, nil, nil }

// Refuse closes folders of a library again. Where nothing can be saved any more nothing can be deleted either.
func (c *Config) Refuse(l Library, folders ...string) {
	if len(c.Open(l)) == 0 {
		return
	}
	set(&c.Write, l, slices.DeleteFunc(slices.Clone(c.Open(l)), func(f string) bool { return slices.Contains(folders, f) }))
	set(&c.Delete, l, within(c.Delete[l.ID()], c.Open(l)))
	for _, f := range folders {
		c.call(l, f, "")
	}
	set(&c.Past, l, slices.DeleteFunc(slices.Clone(c.Past[l.ID()]), func(f string) bool { return slices.Contains(folders, f) }))
}

// Close closes folders of a library because a person says so. A drive that was started with --delete then does not let programs delete
// in them again by itself. A folder that is open under two names is one, and whoever closes it by one of them is done with it.
func (c *Config) Close(l Library, folders ...string) {
	could := len(c.Deletes(l))
	var all []string
	for _, f := range folders {
		all = append(all, c.Same(l, f)...)
	}
	c.Refuse(l, all...)
	c.SaveOnly = c.SaveOnly || len(c.Deletes(l)) < could
}

// Left notes that folders were closed because their sign-in went, and was is how it was before. If the folder that the drive was started
// with is one of them, the drive opens it again after the next sign-in. One that somebody had closed stays closed.
func (c *Config) Left(was Config) {
	if was.ownIsOpen() && !c.ownIsOpen() {
		c.ByHand = false
	}
}

func (c Config) ownIsOpen() bool {
	return c.Own != nil && slices.ContainsFunc(c.On, func(l Library) bool {
		return l.ID() == c.Own.Library && (slices.Contains(c.Open(l), c.Own.Path) || drive.Inside(c.Open(l), c.Own.Path))
	})
}

// What happens when a sign-in ends while programs read.
const (
	// AgainAuto signs in without a window as long as Microsoft knows the person, and asks after that.
	AgainAuto = "auto"
	// AgainAsk asks each time.
	AgainAsk = "ask"
	// AgainOff does nothing. The person finds out from the programs.
	AgainOff = "off"
)

// Again is what happens when a sign-in ends.
func (c Config) Again() string {
	if c.Renew == AgainAsk || c.Renew == AgainOff {
		return c.Renew
	}
	return AgainAuto
}

// Known is a library as the last search described it.
type Known struct {
	Library
	// Changed is when anybody changed something there last, and Edited when this person did, if that is not long ago.
	Changed time.Time `json:"changed,omitzero"`
	Edited  time.Time `json:"edited,omitzero"`
}

// Found is what the last search brought.
type Found struct {
	At        time.Time `json:"at"`
	Libraries []Known   `json:"libraries"`
	// Asked are the servers whose libraries these are, also when one of them has none.
	Asked []string `json:"asked"`
}

// Load reads the settings. Without a file they are what a new installation has.
func Load(p place.Places) (Config, error) {
	c := Config{Folder: p.Folder(), Copies: 5 << 30}
	// The image of the container has another place. As a setting it holds until somebody changes it.
	if f := os.Getenv("SPOONDRIVE_FOLDER"); filepath.IsAbs(f) {
		c.Folder = filepath.Clean(f)
	}
	data, err := system.ReadFile(p.Config)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		// Starting over would lose what is on, so a person decides: a sign-in starts over.
		return c, fmt.Errorf("%w: %s", ErrDamaged, p.Short(p.Config))
	}
	c.trim()
	return c, nil
}

// trim takes out of the folders for deleting what is not open for changes. Otherwise it would count from the day on which it is.
func (c *Config) trim() {
	maps.DeleteFunc(c.Delete, func(id string, open []string) bool {
		c.Delete[id] = within(open, c.Write[id])
		return len(c.Delete[id]) == 0
	})
	maps.DeleteFunc(c.Called, func(id string, of map[string]string) bool {
		maps.DeleteFunc(of, func(now, named string) bool {
			return named == "" || named == now || !slices.Contains(c.Write[id], now) && !slices.Contains(c.Delete[id], now)
		})
		return len(of) == 0
	})
	for _, l := range c.On {
		// A person closes what they see, and so there is always one that they see for each that they do not.
		set(&c.Past, l, slices.DeleteFunc(slices.Clone(c.Past[l.ID()]), func(p string) bool {
			return !slices.Contains(c.opened(l), p) || !slices.ContainsFunc(c.Same(l, p), func(f string) bool { return !c.Hidden(l, f) })
		}))
	}
}

// ErrDamaged means that the settings cannot be read.
var ErrDamaged = errors.New("the settings are damaged")

// SetAside puts damaged settings out of the way and returns where they are now. Settings that can
// be read stay, and then it returns "".
func SetAside(p place.Places) (string, error) {
	if _, err := Load(p); !errors.Is(err, ErrDamaged) {
		return "", err
	}
	to := p.Config + ".damaged"
	return to, os.Rename(p.Config, to)
}

// Change reads the settings, lets f change them, and writes them. Two commands at the same time
// wait for each other, so that neither undoes the other.
func Change(p place.Places, f func(*Config) error) (Config, error) {
	var c Config
	err := place.Locked(filepath.Join(p.State, "config.lock"), func() (err error) {
		if c, err = Load(p); err != nil {
			return err
		}
		if err := f(&c); err != nil {
			return err
		}
		// A library that comes back some day comes back for reading.
		maps.DeleteFunc(c.Write, func(id string, open []string) bool {
			return len(open) == 0 || !slices.ContainsFunc(c.On, func(l Library) bool { return l.ID() == id })
		})
		// And nobody waits for gigabytes then that they have not asked for.
		maps.DeleteFunc(c.Offline, func(id string, _ []drive.Stocked) bool {
			return !slices.ContainsFunc(c.On, func(l Library) bool { return l.ID() == id })
		})
		c.trim()
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		return place.Write(p.Config, append(data, '\n'))
	})
	return c, err
}

// LoadFound reads what the last search brought. A file that cannot be read counts as none,
// because the next search writes another.
func LoadFound(p place.Places) Found {
	var f Found
	if data, err := system.ReadFile(p.Libraries()); err != nil || json.Unmarshal(data, &f) != nil {
		return Found{}
	}
	return f
}

// ChangeFound lets f change what the last search brought. Two searches at the same time wait for each
// other, so that neither undoes the other.
func ChangeFound(p place.Places, f func(*Found)) error {
	return place.Locked(filepath.Join(p.State, "libraries.lock"), func() error {
		found := LoadFound(p)
		f(&found)
		data, err := json.Marshal(found)
		if err != nil {
			return err
		}
		return place.Write(p.Libraries(), data)
	})
}

// Named gives the libraries of one server the names that they have in the folder. Two of the same
// name are told apart by their address, except that the only one that is not in a site of a site keeps its name: a site that somebody
// makes in another one then changes no name that a script has.
func Named(host string, all []sharepoint.Found) []Known {
	count := map[string]int{}
	name := func(l sharepoint.Found) string {
		site := folderName(l.Site)
		if site == "" {
			site = folderName(path.Base(l.Web))
		}
		title := folderName(l.Title)
		if title == "" {
			title = folderName(path.Base(l.Root))
		}
		return site + "/" + title
	}
	outer := map[string]int{}
	for _, l := range all {
		// Two names that differ only in case are two folders on Linux, and one to people.
		n := strings.ToLower(name(l))
		count[n]++
		if !inner(l.Web) {
			outer[n]++
		}
	}
	taken := map[string]bool{}
	known := make([]Known, 0, len(all))
	for _, l := range all {
		n := name(l)
		if same := strings.ToLower(n); count[same] > 1 && (outer[same] != 1 || inner(l.Web)) {
			site, title, _ := strings.Cut(n, "/")
			if address := addressOf(l.Web); !strings.EqualFold(address, site) && address != "" {
				n = site + " (" + address + ")/" + title
			} else {
				n = site + "/" + title + " (" + path.Base(l.Root) + ")"
			}
		}
		// What is left has the same names all the way up.
		for plain, i := n, 2; taken[strings.ToLower(n)]; i++ {
			n = fmt.Sprintf("%s (%d)", plain, i)
		}
		taken[strings.ToLower(n)] = true
		known = append(known, Known{Library: Library{Name: n, Host: host, Web: l.Web, Root: l.Root}, Changed: l.Changed, Edited: l.Edited})
	}
	slices.SortFunc(known, func(a, b Known) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return known
}

// below are the parts of the address of a site under /sites or /teams, or under the server's first site.
func below(web string) []string {
	parts := strings.Split(strings.Trim(web, "/"), "/")
	if len(parts) > 1 && slices.Contains([]string{"sites", "teams", "personal"}, strings.ToLower(parts[0])) {
		parts = parts[1:]
	}
	return parts
}

// inner is whether a site is in another one.
func inner(web string) bool { return len(below(web)) > 1 }

// addressOf is the address of a site as a part of a name, where it cannot have a slash.
func addressOf(web string) string { return folderName(strings.Join(below(web), "-")) }

// folderName makes a title from the web into the name of a folder.
func folderName(title string) string {
	title = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '-'
		case unicode.IsControl(r):
			// Line breaks and terminal codes have no place in a name.
			return -1
		}
		return r
	}, title)
	title = strings.TrimSpace(title)
	if title == "." || title == ".." {
		return ""
	}
	return title
}

// Match returns the libraries that a person can mean with a text. One that has exactly this name
// is the only answer, also when others contain it.
func Match(all []Known, text string) []Known {
	want := strings.ToLower(strings.Trim(strings.TrimSpace(text), "/"))
	// An empty text is in every name, and a script with an empty variable would mean all of them.
	if want == "" {
		return nil
	}
	pick := func(fits func(name, site, title string) bool) (found []Known) {
		for _, k := range all {
			name := strings.ToLower(k.Name)
			site, title, _ := strings.Cut(name, "/")
			if fits(name, site, title) {
				found = append(found, k)
			}
		}
		return found
	}
	// From the strictest reading to the loosest. The first that finds something counts.
	for _, fits := range []func(name, site, title string) bool{
		func(name, _, _ string) bool { return name == want },
		func(_, site, title string) bool { return site == want || title == want },
		func(name, _, _ string) bool { return strings.HasPrefix(name, want) },
		func(name, _, _ string) bool {
			for _, word := range strings.FieldsFunc(want, func(r rune) bool { return r == ' ' || r == '/' }) {
				if !strings.Contains(name, word) {
					return false
				}
			}
			return true
		},
	} {
		if found := pick(fits); len(found) > 0 {
			return found
		}
	}
	return nil
}
