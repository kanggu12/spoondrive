//go:build !windows

package place

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// usual returns the places for somebody with this home folder.
func usual(home string) Places {
	// or takes a folder from the environment. The standard says that a relative one is no answer.
	or := func(name, fallback string) string {
		if v := os.Getenv(name); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, fallback)
	}
	state := filepath.Join(or("XDG_STATE_HOME", ".local/state"), "spoondrive")
	p := Places{
		Home:   home,
		Config: filepath.Join(or("XDG_CONFIG_HOME", ".config"), "spoondrive", "config.json"),
		State:  state,
		Copies: filepath.Join(or("XDG_CACHE_HOME", ".cache"), "spoondrive", "copies"),
		Socket: filepath.Join(state, "socket"),
		Units:  filepath.Join(or("XDG_CONFIG_HOME", ".config"), "systemd", "user"),
	}
	if run := Runtime(); run != "" {
		p.Socket = filepath.Join(run, "spoondrive", "socket")
	}
	return p
}

// Runtime returns the folder for sockets of this person, or "" when the system made none. su and
// sudo drop the variable that names it, and the folder is there all the same.
func Runtime() string {
	for _, run := range []string{os.Getenv("XDG_RUNTIME_DIR"), fmt.Sprintf("/run/user/%d", os.Getuid())} {
		// The standard wants it to be this person's and closed to all others. In a shared one, such
		// as /tmp, somebody else could put a socket where the service has its own.
		if i, err := os.Stat(run); err == nil && filepath.IsAbs(run) && i.IsDir() && i.Mode().Perm()&0o077 == 0 && i.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid()) {
			return run
		}
	}
	return ""
}

// Folder is where the libraries are until somebody wants them elsewhere.
func (p Places) Folder() string { return filepath.Join(p.Home, "SharePoint") }

// browser is the folder of the profile.
const browser = "browser"
