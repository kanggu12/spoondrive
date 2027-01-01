package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// What the keeper goes by. They are the ones that systemd has on Linux.
var (
	// pause is how long it waits before it starts a service again that failed.
	pause = 2 * time.Second
	// often is how many times in a while it does so. What fails that often will go on doing so.
	often, while = 5, time.Minute
	// silent is how long a service may say nothing. It hangs then, and a new one takes its place.
	silent = 60 * time.Second
	// look is how often it is asked.
	look = 15 * time.Second
)

const (
	// list is where Windows has the programs that it starts when this person signs in.
	list = `Software\Microsoft\Windows\CurrentVersion\Run`
	name = "spoondrive"
)

// Kept says what starts the drive, and keeps it up.
func Kept() string { return "Windows starts the drive when you sign in" }

// Environment returns nothing: a program of Windows has all that there is.
func Environment() map[string]string { return nil }

// windowless returns the program that runs this one and shows no window of a terminal.
func windowless(self string) string {
	w := filepath.Join(filepath.Dir(self), "spoondrivew.exe")
	if _, err := os.Stat(w); err != nil {
		return self
	}
	return w
}

// Installed says whether the drive comes up with every sign-in to the computer.
func Installed(place.Places) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, list, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(name)
	return err == nil
}

// bring starts the keeper, and has Windows do so from now on.
func bring(_ place.Places, self string) (<-chan error, error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, list, registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	if err := k.SetStringValue(name, `"`+windowless(self)+`" keep`); err != nil {
		return nil, err
	}
	return background(self, "keep")
}

// Uninstall has Windows start the drive no more. The keeper ends when the service does.
func Uninstall(p place.Places) error { return forget(p) }

func forget(place.Places) error {
	gone := withdraw()
	k, err := registry.OpenKey(registry.CURRENT_USER, list, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return gone
	}
	if err != nil {
		return errors.Join(gone, err)
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return errors.Join(gone, err)
	}
	return gone
}

// tell is for systemd.
func tell(string) {}

// Keep starts the service, and starts it again when it fails or hangs. It returns when the service ended in order, when
// another one runs, and when ctx ends. beside goes on next to that, until its own ctx ends.
func Keep(ctx context.Context, p place.Places, beside func(context.Context)) error {
	along, stop := context.WithCancel(ctx)
	defer stop()
	go beside(along)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	log := OpenLog(p.Log())
	var starts []time.Time
	for {
		at := time.Now()
		for len(starts) > 0 && at.Sub(starts[0]) > while {
			starts = starts[1:]
		}
		if len(starts) >= often {
			log.Say("The drive failed %d times in a minute, and is not started again", often)
			return errors.New("the drive fails over and over")
		}
		starts = append(starts, at)
		c := exec.CommandContext(ctx, self, "serve")
		system.Apart(c)
		if err := c.Start(); err != nil {
			return err
		}
		over := make(chan error, 1)
		go func() { over <- c.Wait() }()
		err := watch(ctx, p, c.Process, over, log)
		left := new(exec.ExitError)
		switch {
		case err == nil || ctx.Err() != nil:
			return nil
		case errors.As(err, &left) && left.ExitCode() == RunningCode:
			return ErrRunning
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		// Somebody took it down meanwhile, or the command that wanted it saw that it cannot start.
		if !Installed(p) {
			return err
		}
	}
}

// watch waits for the end of a service, and ends one that hangs.
func watch(ctx context.Context, p place.Places, of *os.Process, over <-chan error, log *Log) error {
	c, heard, asked := Dial(p), time.Now(), time.Now()
	ask := time.NewTicker(look)
	defer ask.Stop()
	for {
		select {
		case err := <-over:
			return err
		case <-ctx.Done():
			return <-over
		case <-ask.C:
			// The computer slept, and what it slept is no silence. Right after that, everything is slow.
			if time.Since(asked) > 2*look+answers {
				heard = time.Now()
			}
			asked = time.Now()
			// One that is not up yet is no other than one that hangs. Both have the same time.
			if _, err := c.Status(); err == nil {
				heard = time.Now()
			} else if time.Since(heard) > silent {
				log.Say("The drive said nothing for %s, and is started again", strings.TrimSuffix(silent.String(), "0s"))
				_ = of.Kill()
				return <-over
			}
		}
	}
}
