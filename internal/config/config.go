// Package config keeps the settings, and the libraries that were found last. The commands write
// them and the service reads them.
package config

import (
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

// Allow opens a folder of a library for changes. It takes the place of those below it.
func (c *Config) Allow(l Library, folder string) {
	if c.Write == nil {
		c.Write = map[string][]string{}
	}
	open := slices.DeleteFunc(slices.Clone(c.Open(l)), func(f string) bool { return f == folder || drive.Inside([]string{folder}, f) })
	if !drive.Inside(open, folder) {
		open = append(open, folder)
	}
	slices.Sort(open)
	c.Write[l.ID()], c.Link = open, ""
}

// Refuse closes folders of a library again.
func (c *Config) Refuse(l Library, folders ...string) {
	if len(c.Open(l)) == 0 {
		return
	}
	open := slices.DeleteFunc(slices.Clone(c.Open(l)), func(f string) bool { return slices.Contains(folders, f) })
	if c.Write = maps.Clone(c.Write); len(open) > 0 {
		c.Write[l.ID()] = open
	} else {
		delete(c.Write, l.ID())
	}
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
	// Items are its files and folders.
	Items   int       `json:"items"`
	Changed time.Time `json:"changed,omitzero"`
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
	data, err := os.ReadFile(p.Config)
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
	return c, nil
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
	if data, err := os.ReadFile(p.Libraries()); err != nil || json.Unmarshal(data, &f) != nil {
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
// name are told apart by the last part of their address.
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
	for _, l := range all {
		// Two names that differ only in case are two folders on Linux, and one to people.
		count[strings.ToLower(name(l))]++
	}
	known := make([]Known, 0, len(all))
	for _, l := range all {
		n := name(l)
		if count[strings.ToLower(n)] > 1 {
			site, title, _ := strings.Cut(n, "/")
			if address := path.Base(l.Web); !strings.EqualFold(address, site) && address != "." && address != "/" {
				n = site + " (" + address + ")/" + title
			} else {
				n = site + "/" + title + " (" + path.Base(l.Root) + ")"
			}
		}
		known = append(known, Known{Library: Library{Name: n, Host: host, Web: l.Web, Root: l.Root}, Items: l.Items, Changed: l.Changed})
	}
	slices.SortFunc(known, func(a, b Known) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return known
}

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
