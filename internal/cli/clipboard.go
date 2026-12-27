package cli

import (
	"os"
	"os/exec"
	"strings"

	"github.com/kanggu12/spoondrive/internal/signin"
)

// clipboard returns the program that puts what it reads on the clipboard of this computer.
func clipboard() (*exec.Cmd, error) {
	// Whoever came over the network has another clipboard in front of them.
	if signin.OnWindows() && os.Getenv("SSH_CONNECTION") == "" {
		return signin.WindowsClipboard(), nil
	}
	wayland, x := os.Getenv("WAYLAND_DISPLAY") != "", os.Getenv("DISPLAY") != ""
	for _, one := range []struct {
		there bool
		words []string
	}{
		{wayland, []string{"wl-copy"}},
		{x, []string{"xclip", "-selection", "clipboard"}},
		{x, []string{"xsel", "--clipboard", "--input"}},
	} {
		if !one.there {
			continue
		}
		if at, err := exec.LookPath(one.words[0]); err == nil {
			return exec.Command(at, one.words[1:]...), nil
		}
	}
	p := &problem{code: failed, more: []string{"To another computer without it: spoondrive login --print | ssh SERVER spoondrive login --stdin"}}
	switch {
	case wayland:
		p.text, p.try = "the clipboard needs the package wl-clipboard", install("wl-clipboard")
	case x:
		p.text, p.try = "the clipboard needs the package xclip", install("xclip")
	default:
		p.text, p.more, p.try = "this computer has no screen, and so no clipboard", nil, "spoondrive help login"
	}
	return nil, p
}

// toClipboard gives a text to the program of clipboard.
func toClipboard(c *exec.Cmd, text string) error {
	// It goes in here and not into the arguments, which everybody on this computer can read. The
	// output stays closed: on Linux such a program stays behind to hand the text out, and would
	// hold on to it.
	c.Stdin = strings.NewReader(text)
	if err := c.Run(); err != nil {
		return wrong("spoondrive login --print | ssh SERVER spoondrive login --stdin", "the clipboard did not take the code: %v", err)
	}
	return nil
}
