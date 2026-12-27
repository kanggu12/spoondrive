package service

import (
	"time"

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
	// Missing are the names that the service was started with and that are not on yet.
	Missing []string `json:"missing,omitempty"`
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
}

// Copies are the parts of files on the disk.
type Copies struct {
	Folder string `json:"folder"`
	Bytes  int64  `json:"bytes"`
	Limit  int64  `json:"limit"`
}
