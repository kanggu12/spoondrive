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
	// the library, it has the path of each with the one that the person gave. That one stays in Write, for a folder that gets this name some day.
	Called map[string]map[string]string `json:"called,omitempty"`
	// Past are those of them that somebody has given another name again. They are closed as soon as nothing from here belongs there any more.
	Past map[string][]string `json:"past,omitempty"`
	// Delete are those of them in which programs may also delete, move and rename what is on SharePoint, in the same way. Deletes
	// says which of them count.
	Delete map[string][]string `json:"delete,omitempty"`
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
	set(&c.Write, l, with(c.Open(l), folder))
	c.Link = ""
}

// Follow lets a folder that is open for changes stay so under the path that it has now, and with it all that can be deleted there. from can also be
// a folder above it. It says whether there was one.
func (c *Config) Follow(l Library, from, to string) (found bool) {
	now := func(f string) string { return to + strings.TrimPrefix(f, from) }
	in := func(f string) bool { return f == from || drive.Inside([]string{from}, f) }
	for _, f := range c.Open(l) {
		if from == "" || !in(f) {
			continue
		}
		found = true
		named := cmp.Or(c.Called[l.ID()][f], f)
		if set(&c.Write, l, with(c.Open(l), now(f))); named != now(f) {
			c.call(l, now(f), named)
		}
		set(&c.Past, l, slices.DeleteFunc(slices.Clone(c.Past[l.ID()]), func(p string) bool { return p == now(f) }))
		if now(f) != f {
			c.Outlive(l, f)
		}
	}
	for _, f := range c.Delete[l.ID()] {
		if found && in(f) {
			// Also after the brake: these do not count then, whatever they are called.
			set(&c.Delete, l, with(c.Delete[l.ID()], now(f)))
		}
	}
	return found
}

// Outlive notes that a folder is not called like that any more, if nobody has named it so.
func (c *Config) Outlive(l Library, folder string) {
	if past := c.Past[l.ID()]; c.Called[l.ID()][folder] != "" && !slices.Contains(past, folder) {
		set(&c.Past, l, append(slices.Clone(past), folder))
	}
}

// Outgrow closes such a folder. It says whether it was one.
func (c *Config) Outgrow(l Library, folder string) bool {
	if !slices.Contains(c.Past[l.ID()], folder) {
		return false
	}
	c.Refuse(l, folder)
	return true
}

// Hidden says whether a folder that is open is only a name that one of them had: nobody has to see it as long as nothing is called that.
func (c Config) Hidden(l Library, folder string) bool {
	return slices.Contains(c.Past[l.ID()], folder) || len(c.Followed(l, folder)) > 0
}

// Followed are the paths under which a folder is open now that a person has opened under this one.
func (c Config) Followed(l Library, named string) (all []string) {
	for now, before := range c.Called[l.ID()] {
		if before == named {
			all = append(all, now)
		}
	}
	slices.Sort(all)
	return all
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
	named := cmp.Or(c.Called[l.ID()][folder], folder)
	below := func(f string) bool {
		return f == folder || f == named || drive.Inside([]string{folder}, f) || drive.Inside([]string{named}, f)
	}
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
	all := slices.Clone(folders)
	for _, f := range folders {
		named := cmp.Or(c.Called[l.ID()][f], f)
		all = append(append(all, named), c.Followed(l, named)...)
	}
	folders = all
	c.Refuse(l, folders...)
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
		maps.DeleteFunc(of, func(now, named string) bool { return named == "" || named == now || !slices.Contains(c.Write[id], now) })
		return len(of) == 0
	})
	maps.DeleteFunc(c.Past, func(id string, past []string) bool {
		c.Past[id] = slices.DeleteFunc(past, func(p string) bool { return c.Called[id][p] == "" })
		return len(c.Past[id]) == 0
	})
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
