package place

import (
	"os"
	"path/filepath"
)

// usual returns the places for somebody with this home folder. Windows has one folder for what programs keep on
// this computer, and nobody but the person and the administrators can read it.
func usual(home string) Places {
	local := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		local = filepath.Join(home, "AppData", "Local")
	}
	dir := filepath.Join(local, "spoondrive")
	return Places{
		Home:   home,
		Config: filepath.Join(dir, "config.json"),
		State:  dir,
		Copies: filepath.Join(dir, "copies"),
		Socket: filepath.Join(dir, "socket"),
	}
}

// Runtime returns "": Windows has no folder of its own for sockets.
func Runtime() string { return "" }

// Folder is the letter of the drive until somebody wants another one.
func (p Places) Folder() string { return `S:\` }

// browser is the folder of the profile. A spoondrive on WSL has its own beside it, under the usual name.
const browser = "profile"
