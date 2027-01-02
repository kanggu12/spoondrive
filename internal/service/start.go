package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// Start brings the drive up and waits until it is. Where the system can do so, it also comes back after a crash and
// after the computer was started again.
func Start(p place.Places) (Status, error) {
	c := Dial(p)
	// Whoever calls this has waited for the end of the last one.
	if st, err := c.Status(); err == nil && !st.Ending {
		return st, nil
	}
	self, err := os.Executable()
	if err != nil {
		return Status{}, err
	}
	before := size(p.Log())
	ended, err := bring(p, self)
	if err != nil {
		return Status{}, err
	}
	for end := time.Now().Add(toStart); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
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
			return Status{}, fmt.Errorf("the drive ended at once: %w", err)
		default:
		}
	}
	return Status{}, errors.New("the drive does not answer")
}

// toStart is how long a start can take on a computer that is busy with other things.
const toStart = 30 * time.Second

// background starts the service as a process of its own, which outlives the terminal.
func background(self, command string) (<-chan error, error) {
	c := exec.Command(self, command)
	system.Outlive(c)
	// The log has the reason for an end, unless it is the log that cannot be written. A file without
	// a name takes it then. A pipe would end the service with its first word after this command.
	said, err := system.Unnamed()
	if err != nil {
		return nil, err
	}
	c.Stderr = said
	if err := c.Start(); err != nil {
		said.Close()
		return nil, err
	}
	ended := make(chan error, 1)
	go func() {
		defer said.Close()
		err := c.Wait()
		text := make([]byte, 1000)
		if n, _ := said.ReadAt(text, 0); n > 0 && c.ProcessState.ExitCode() != RunningCode {
			first, _, _ := strings.Cut(string(text[:n]), "\n")
			err = errors.New(strings.TrimPrefix(first, "spoondrive: "))
		}
		ended <- err
	}()
	return ended, nil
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
