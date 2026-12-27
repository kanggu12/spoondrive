//go:build !windows

package service

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kanggu12/spoondrive/internal/place"
)

// unit is the name of the service for systemd.
const unit = "spoondrive.service"

// systemctl runs a command of systemd for the services of this person.
func systemctl(args ...string) error {
	c := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	// Set also when su or sudo dropped it. Without it systemd cannot be found.
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+place.Runtime())
	var said bytes.Buffer
	c.Stderr = &said
	if err := c.Run(); err != nil {
		if text := strings.TrimSpace(said.String()); text != "" {
			return errors.New(text)
		}
		return err
	}
	return nil
}

// Environment returns the variables that systemd has for this person. A desktop puts those of its
// screen there.
func Environment() map[string]string {
	c := exec.Command("systemctl", "--user", "show-environment")
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+place.Runtime())
	said, err := c.Output()
	if err != nil {
		return nil
	}
	all := map[string]string{}
	for line := range strings.Lines(string(said)) {
		// What has to be quoted for a shell is written another way, and none of these needs it.
		if name, value, is := strings.Cut(strings.TrimSpace(line), "="); is && !strings.HasPrefix(value, "$'") {
			all[name] = value
		}
	}
	return all
}

// Systemd says whether systemd can keep the drive up for this person.
func Systemd() bool {
	return place.Runtime() != "" && systemctl("show-environment") == nil
}

// Kept says what starts the drive with the computer and keeps it up, or "" where nothing does.
func Kept() string {
	if Systemd() {
		return "systemd keeps the drive up"
	}
	return ""
}

// files returns where the file for systemd can be. The first is where it belongs, and systemd does
// not look there when only the shell knows of XDG_CONFIG_HOME.
func files(p place.Places) []string {
	return []string{filepath.Join(p.Units, unit), filepath.Join(p.Home, ".config/systemd/user", unit)}
}

// Installed says whether the drive comes up with every sign-in to the computer.
func Installed(p place.Places) bool {
	return slices.ContainsFunc(files(p), func(f string) bool { _, err := os.Stat(f); return err == nil })
}

// install writes the file for systemd to where it looks.
func install(p place.Places, self string) error {
	at := files(p)
	c := exec.Command("systemctl", "--user", "show", "--property=UnitPath", "--value")
	c.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+place.Runtime())
	if said, err := c.Output(); err == nil && !slices.Contains(strings.Fields(string(said)), p.Units) {
		at = at[1:]
	}
	return place.Write(at[0], []byte(definition(self, os.Getenv)))
}

// bring starts the service, with systemd where it is. The channel says how a process ended that this one started.
func bring(p place.Places, self string) (<-chan error, error) {
	if Systemd() {
		if err := install(p, self); err != nil {
			return nil, err
		}
		// Started and not restarted: two commands at the same time would end each other's service.
		// A service that failed a few times in a row would not be started again without this. It
		// fails itself when there is nothing to forget.
		_ = systemctl("reset-failed", unit)
		if err := errors.Join(systemctl("daemon-reload"), systemctl("enable", unit), systemctl("start", "--no-block", unit)); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return background(self, "serve")
}

// definition is what systemd is told.
func definition(self string, env func(string) string) string {
	// systemd reads % and $ in its own way.
	self = strings.ReplaceAll(self, "%", "%%")
	// A shell can have other folders than systemd knows of, and the service has to look where the
	// commands do.
	given := ""
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		if v := env(name); filepath.IsAbs(v) && !strings.ContainsAny(v, "\"\\\n") {
			given += `Environment="` + name + "=" + strings.ReplaceAll(v, "%", "%%") + "\"\n"
		}
	}
	// Behind the proxy of a company, a sign-in from the shell works and the drive would reach
	// nothing. The same goes for the certificates of a proxy that looks into the traffic.
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v := env(name); v != "" && !strings.ContainsAny(v, "\"\\\n") {
			given += `Environment="` + name + "=" + strings.ReplaceAll(v, "%", "%%") + "\"\n"
		}
	}
	return `[Unit]
Description=SharePoint as a folder
# When the program was removed while the drive was up, nothing tries to start it again.
ConditionFileIsExecutable=` + self + `
# What fails five times in a minute will go on doing so.
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=notify
` + given + `ExecStart="` + strings.ReplaceAll(self, "$", "$$") + `" serve
Restart=on-failure
RestartSec=2
# A service that says nothing for this long hangs, and a new one takes its place.
WatchdogSec=60
# Programs may still use the folder at a shutdown, and it goes from under them.
TimeoutStopSec=15
# Only the service hears that it should stop. It closes its browser and takes its notification away itself.
KillMode=mixed
# A sign-in window can stay open here. When the system runs out of memory and ends a part of it, the drive goes on.
OOMPolicy=continue

[Install]
WantedBy=default.target
`
}

// tell says something to systemd, when that started the service. The kernel takes it at once.
func tell(what string) {
	to := os.Getenv("NOTIFY_SOCKET")
	if to == "" {
		return
	}
	conn, err := net.Dial("unixgram", to)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(what))
}

// Uninstall takes the service from systemd. It does not come up by itself any more.
func Uninstall(p place.Places) error {
	if !Installed(p) {
		return nil
	}
	_ = systemctl("stop", unit)
	return forget(p)
}

// forget is Uninstall while the service still runs. It is also for the service itself, which cannot
// wait for its own end.
func forget(p place.Places) error {
	if !Installed(p) {
		return nil
	}
	_ = systemctl("disable", unit)
	for _, f := range files(p) {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return systemctl("daemon-reload")
}
