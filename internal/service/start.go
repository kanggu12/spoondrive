package service

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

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

// Systemd says whether systemd can keep the drive up for this person.
func Systemd() bool {
	return place.Runtime() != "" && systemctl("show-environment") == nil
}

// Installed says whether the drive comes up with every sign-in to the computer.
func Installed(p place.Places) bool {
	_, err := os.Stat(filepath.Join(p.Units, unit))
	return err == nil
}

// Start brings the drive up and waits until it is. With systemd it also comes back after a crash
// and after the computer was started again.
func Start(p place.Places) (Status, error) {
	c := Dial(p)
	if st, err := c.Status(); err == nil {
		return st, nil
	}
	self, err := os.Executable()
	if err != nil {
		return Status{}, err
	}
	before := size(p.Log())
	var ended <-chan error
	if Systemd() {
		if err := place.Write(filepath.Join(p.Units, unit), []byte(definition(self))); err != nil {
			return Status{}, err
		}
		// Started and not restarted: two commands at the same time would end each other's service.
		// A service that failed a few times in a row would not be started again without this. It
		// fails itself when there is nothing to forget.
		_ = systemctl("reset-failed", unit)
		if err := errors.Join(systemctl("daemon-reload"), systemctl("enable", unit), systemctl("start", "--no-block", unit)); err != nil {
			return Status{}, err
		}
	} else if ended, err = background(self); err != nil {
		return Status{}, err
	}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if st, err := c.Status(); err == nil {
			return st, nil
		}
		// The log says why it did not start, and there is no use in waiting any longer.
		if why := failure(p.Log(), before); why != "" && why != ErrRunning.Error() {
			if Installed(p) {
				// It would try over and over.
				_ = Uninstall(p)
			}
			return Status{}, errors.New(why)
		}
		select {
		case err := <-ended:
			// Somebody else brings it up at this moment, and that one will answer.
			if left := new(exec.ExitError); errors.As(err, &left) && left.ExitCode() == RunningCode {
				ended = nil
				continue
			}
			return Status{}, fmt.Errorf("the drive ended at once: %v", err)
		default:
		}
	}
	return Status{}, errors.New("the drive does not answer")
}

// definition is what systemd is told.
func definition(self string) string {
	// systemd reads % and spaces in its own way.
	self = strings.ReplaceAll(self, "%", "%%")
	return `[Unit]
Description=SharePoint as a folder
# When the program was removed while the drive was up, nothing tries to start it again.
ConditionFileIsExecutable=` + self + `

[Service]
Type=notify
ExecStart="` + self + `" serve
Restart=on-failure
RestartSec=2
# A service that says nothing for this long hangs, and a new one takes its place.
WatchdogSec=60
# Programs may still use the folder at a shutdown, and it goes from under them.
TimeoutStopSec=15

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

// background starts the service as a process of its own, which outlives the terminal.
func background(self string) (<-chan error, error) {
	c := exec.Command(self, "serve")
	c.Dir = "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return nil, err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	return ended, nil
}

// Uninstall takes the service from systemd. It does not come up by itself any more.
func Uninstall(p place.Places) error {
	if !Installed(p) {
		return nil
	}
	_ = systemctl("disable", "--now", unit)
	if err := os.Remove(filepath.Join(p.Units, unit)); err != nil {
		return err
	}
	return systemctl("daemon-reload")
}

func size(path string) int64 {
	i, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return i.Size()
}

// failure returns why the service did not start, from what the log says since a place in it.
func failure(path string, since int64) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if since < int64(len(data)) {
		data = data[since:]
	} else if since == int64(len(data)) {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		if _, why, found := strings.Cut(line, "The drive did not start: "); found {
			return strings.TrimSpace(why)
		}
	}
	return ""
}
