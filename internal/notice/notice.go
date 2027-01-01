// Package notice shows a notification of the desktop and hears whether somebody pressed its button. On
// WSL it is one of Windows, and elsewhere one of the Linux desktop.
package notice

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
)

// Notice is what a notification says.
type Notice struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	// Button is "" for one that only says something, which is for Windows alone.
	Button string `json:"button"`
	// Tag tells two of them apart. One with the same takes the place of the one before.
	Tag string `json:"tag"`
	// Command is what to type instead, for a desktop whose notifications have no buttons.
	Command string `json:"-"`
}

// ErrNowhere means that there is no desktop here that could show something.
var ErrNowhere = errors.New("there is no desktop to show a notification on")

// Show shows a notification until ctx ends or somebody reacts, and says whether that was a press.
func Show(ctx context.Context, n Notice) (bool, error) {
	if signin.OnWindows() {
		return onWindows(ctx, n)
	}
	return onLinux(ctx, n)
}

func onLinux(ctx context.Context, n Notice) (bool, error) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false, ErrNowhere
	}
	program, err := exec.LookPath("notify-send")
	if err != nil {
		return false, errors.New("the program notify-send is not installed")
	}
	// A press on the notification itself is one on the button too. With an action it waits for that.
	args := []string{"--app-name=spoondrive", "--icon=folder-remote", "--action=default=" + n.Button, "--action=yes=" + n.Button, "--wait"}
	if until, has := ctx.Deadline(); has {
		// By themselves many desktops take it away after some seconds, and the button with it.
		args = append(args, fmt.Sprintf("--expire-time=%d", time.Until(until).Milliseconds()))
	}
	// A title can begin with the name of a file, and that one with a dash.
	c := exec.Command(program, append(args, "--", n.Title, n.Text)...)
	said, err := heard(ctx, c)
	if err != nil && ctx.Err() == nil {
		// Before 0.8 it knows no buttons. Then it says at least what there is to do.
		_, err := heard(ctx, exec.Command(program, "--app-name=spoondrive", "--icon=folder-remote", "--", n.Title, n.Text+" Type: "+n.Command))
		if err != nil {
			return false, err
		}
		// Somebody may be typing that now.
		<-ctx.Done()
		return false, ctx.Err()
	}
	return said == "default" || said == "yes", nil
}

//go:embed windows.ps1
var script string

//go:embed icon.png
var icon []byte

func onWindows(ctx context.Context, n Notice) (bool, error) {
	data, err := json.Marshal(struct {
		Notice
		Icon []byte `json:"icon"`
		// Quiet is for tests: the notification goes to the list of Windows without showing up.
		Quiet bool `json:"quiet"`
	}{n, icon, os.Getenv("SPOONDRIVE_QUIET_NOTICE") != ""})
	if err != nil {
		return false, err
	}
	said, err := heard(ctx, signin.PowerShell(strings.Replace(script, "%NOTICE%", base64.StdEncoding.EncodeToString(data), 1)))
	return said == "pressed", err
}

// heard runs a program that shows a notification and returns what it wrote. The end of its input tells
// the one on Windows that nobody has to press any more, which no signal does.
func heard(ctx context.Context, c *exec.Cmd) (string, error) {
	var out, said bytes.Buffer
	c.Stdout, c.Stderr = &out, &said
	system.Apart(c)
	c.WaitDelay = 2 * time.Second
	in, err := c.StdinPipe()
	if err != nil {
		return "", err
	}
	if err := c.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		in.Close()
		if !signin.OnWindows() {
			// At this one it takes the notification away, and at others it only ends.
			system.Interrupt(c.Process)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.Process.Kill()
			<-done
		}
		return "", ctx.Err()
	}
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(said.String()), "\n"); line != "" {
			err = errors.New(strings.TrimSpace(line))
		}
	}
	return strings.TrimSpace(out.String()), err
}

//go:embed forget.ps1
var forget string

// Forget takes away what Windows was told about the notifications.
func Forget() error {
	if !signin.OnWindows() {
		return nil
	}
	return signin.PowerShell(forget).Run()
}
