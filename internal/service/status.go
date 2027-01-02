package service

import (
	"path"
	"path/filepath"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/version"
)

// States of an account and of a library. A library has the state of its account, unless that is
// Good, and then it is On or Reading.
const (
	Good      = "ok"
	SignedOut = "signed out"
	Offline   = "offline"
	Resting   = "waiting"
	Checking  = "checking"
	On        = "on"
	Reading   = "reading"
	NoAccess  = "no access"
	NotThere  = "not there"
	Down      = "down"
)

// Status is everything there is to say about the drive.
type Status struct {
	Version string `json:"version"`
	// Commit tells two builds of one version apart.
	Commit  string    `json:"commit,omitempty"`
	Running bool      `json:"running"`
	Since   time.Time `json:"since,omitzero"`
	Folder  string    `json:"folder"`
	// Socket is where the service answers programs, while it runs.
	Socket    string    `json:"socket,omitempty"`
	Accounts  []Account `json:"accounts"`
	Libraries []Library `json:"libraries"`
	Copies    Copies    `json:"copies"`
	// Renew is what happens when a sign-in ends: auto, ask or off.
	Renew string `json:"renew"`
	// Foreground is whether it runs under whatever started it, as in a container.
	Foreground bool `json:"foreground,omitempty"`
	// Ending is whether somebody takes it down at this moment. It still answers, and its folder can be off already.
	Ending bool `json:"ending,omitempty"`
	// NeverDelete is whether it was started so that nobody can turn deleting on.
	NeverDelete bool `json:"never_delete,omitempty"`
	// Braked is when so much was deleted that it was stopped. Nothing can be deleted until a person turns it on again.
	Braked time.Time `json:"braked,omitzero"`
	// BrakedIn is the folder in which that was, as a path that begins with the name of the library.
	BrakedIn string `json:"braked_in,omitempty"`
	// Missing are the names that the service was started with and that are not on yet.
	Missing []string `json:"missing,omitempty"`
	// Stuck are files that could not be taken out of libraries when these were turned off, with paths as in Unsent.
	Stuck []drive.Change `json:"stuck,omitempty"`
	// Conflicts are the files that somebody else changed at the same time, as long as both versions are there.
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// Moved is only in the answer to a reload that closed folders in which something waited.
	Moved *Moved `json:"moved,omitempty"`
}

// Moved is what became of files that SharePoint does not have, and cannot get any more because their folder was closed.
type Moved struct {
	// Files are the paths where they are now.
	Files []string `json:"files"`
	// Failed says why others are still where they were, or is "".
	Failed string `json:"failed,omitempty"`
}

// Older says whether the service runs another build than this program is.
func (st Status) Older() bool {
	return st.Version != version.Version || st.Commit != version.Commit
}

// Account is a server and who is signed in to it.
type Account struct {
	Host  string `json:"host"`
	Name  string `json:"name"`
	Email string `json:"email"`
	State string `json:"state"`
	// Wait is how many seconds the server wants no requests, when the state is Resting.
	Wait int `json:"wait,omitempty"`
	// Requests is how many went to the server in the last 5 minutes, and Allowed how many Microsoft takes from
	// one person in that time.
	Requests int `json:"requests"`
	Allowed  int `json:"requests_allowed"`
}

// Library is a library in the folder.
type Library struct {
	Name   string          `json:"name"`
	Folder string          `json:"folder"`
	Host   string          `json:"host"`
	State  string          `json:"state"`
	Pace   drive.Pace      `json:"pace"`
	Files  []drive.Reading `json:"files"`
	// Write are the folders that are open for changes, as paths that begin with the name of the library. One that is the
	// library itself stands for all of it.
	Write []string `json:"write"`
	// Delete are those in which programs can also delete, move and rename, in the same way. One can be a part of a folder that is
	// open for saving only.
	Delete []string `json:"delete"`
	// Moved are those of them that somebody else has moved to where nothing can be saved from here, with the paths that they have now.
	Moved map[string]string `json:"moved,omitempty"`
	// Taken are those of them whose name another folder has by now. That one is open too.
	Taken []string `json:"taken,omitempty"`
	// Looking are those of them of which the drive is still finding out whether they are where they were.
	Looking []string `json:"looking,omitempty"`
	// Changes is what SharePoint does not have yet.
	Changes []drive.Change `json:"changes"`
	// Offline are the folders that are on this computer as a whole, as paths that begin with the name of the library, and how far each is.
	Offline []drive.Stock `json:"offline"`
}

// NewLibrary is one of the settings, before anything is known of what goes on in it.
func NewLibrary(c config.Config, l config.Library, folder, state string) Library {
	one := Library{Name: l.Name, Folder: filepath.Join(folder, l.Name), Host: l.Host, State: state, Files: []drive.Reading{}, Write: []string{}, Delete: []string{}, Changes: []drive.Change{}, Offline: []drive.Stock{}}
	// A name that nothing has any more is not among them: somebody else has given that folder another one, and it is open under that.
	paths := func(folders []string) []string {
		all := []string{}
		for _, p := range folders {
			if !c.Hidden(l, p) {
				all = append(all, path.Join(l.Name, p))
			}
		}
		return all
	}
	one.Write, one.Delete = paths(c.Open(l)), paths(c.Deletes(l))
	for _, f := range c.Kept(l) {
		one.Offline = append(one.Offline, drive.Stock{Path: path.Join(l.Name, f.Path), Stage: drive.Waits, Why: "the drive is down"})
	}
	return one
}

// Unsent is what SharePoint does not have yet of all libraries, with paths that begin with the name of the library.
func (st Status) Unsent() []drive.Change {
	all := []drive.Change{}
	for _, l := range st.Libraries {
		for _, c := range l.Changes {
			c.Path = path.Join(l.Name, c.Path)
			all = append(all, c)
		}
	}
	return append(all, st.Stuck...)
}

// Sent is the answer after changes were sent.
type Sent struct {
	Unsent []drive.Change `json:"unsent"`
	// Moved is what became of files that waited in a folder which is closed.
	Moved *Moved `json:"moved,omitempty"`
}

// Stopped is the answer of a drive that ends.
type Stopped struct {
	Running bool `json:"running"`
	// Unsent is how much stays on this disk until the drive is up again.
	Unsent int `json:"unsent"`
}

// Copies are the parts of files on the disk.
type Copies struct {
	Folder string `json:"folder"`
	Bytes  int64  `json:"bytes"`
	Limit  int64  `json:"limit"`
}
