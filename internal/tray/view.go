// Package tray shows how the drive is doing in the corner of the taskbar of Windows, and in a small window that opens from there.
package tray

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
)

// Mark is what the icon says at a glance.
type Mark int

// The marks, in the order in which the pictures have them.
const (
	Fine Mark = iota
	Busy
	Needed
	Off
)

// mostRows is how many files the window names. It stays small, and the command line has all of them.
const mostRows = 5

// View is what there is to see.
type View struct {
	Mark Mark
	// Title says how things stand, and Detail what follows from that.
	Title, Detail string
	// Rows are the files that are on their way or wait, and More is how many others there are.
	Rows []Row
	More int
	// Do is what a person can do about it, if there is something.
	Do *Act
	// Down is whether there is no drive, and so no folder to open.
	Down bool
}

// Row is a file in the window.
type Row struct {
	Name, State string
	// Part is how much of it has gone out, from 0 to 1.
	Part float64
	// Bad is whether it does not get there by itself.
	Bad bool
}

// Act is a button, and the command that it runs.
type Act struct {
	Label string
	Words []string
}

// Of turns the status of the drive into what the window shows. down is whether nobody answered.
func Of(st service.Status, down bool) View {
	if down {
		return View{Mark: Off, Down: true, Title: "The drive has stopped", Detail: "Your files are on SharePoint, and what was not sent yet is on this computer.", Do: &Act{"Start", []string{"up"}}}
	}
	v := View{Title: "All files are on SharePoint", Detail: count(len(st.Libraries), "library", "libraries") + " in " + st.Folder}
	if len(st.Libraries) == 0 {
		v.Title, v.Detail = "No library is on", "spoondrive on adds one."
	}
	sending, refused := 0, 0
	unsent := st.Unsent()
	// Those that need somebody come first, and then those that are on their way.
	for _, state := range []string{drive.Refused, drive.Sending, drive.Waiting} {
		for _, c := range unsent {
			if c.State != state {
				continue
			}
			r := Row{Name: path.Base(c.Path), State: "waiting"}
			switch {
			case state == drive.Refused:
				refused++
				r.State, r.Bad = "not sent", true
			case state == drive.Sending:
				sending++
				r.State = "sending"
				if c.Size > 0 && c.Sent > 0 {
					r.Part = min(1, float64(c.Sent)/float64(c.Size))
					r.State = fmt.Sprintf("%d%%", int(r.Part*100))
				}
			case c.Open:
				r.State = "open in a program"
			}
			if len(v.Rows) < mostRows {
				v.Rows = append(v.Rows, r)
			} else {
				v.More++
			}
		}
	}
	switch {
	case sending > 0:
		v.Mark, v.Title = Busy, "Sending "+count(len(unsent)-refused, "file", "files")
	case len(unsent) > refused:
		v.Mark, v.Title = Busy, count(len(unsent)-refused, "file waits", "files wait")
	}
	// From here on, what comes later matters more.
	for _, a := range st.Accounts {
		switch a.State {
		case service.Resting:
			v.Mark, v.Title, v.Detail = Busy, "SharePoint asked for a break", "It goes on in "+wait(a.Wait)+"."
		case service.Offline:
			v.Mark, v.Title, v.Detail = Off, "No connection to SharePoint", "What you have read before still opens, and what you save is sent later."
		}
	}
	if refused > 0 {
		v.Mark, v.Title, v.Do = Needed, count(refused, "file is", "files are")+" not on SharePoint", &Act{"Try again", []string{"send"}}
		for _, c := range unsent {
			if c.State == drive.Refused && c.Why != "" {
				v.Detail = sentence(c.Why)
				break
			}
		}
	}
	if !st.Braked.IsZero() {
		v.Mark, v.Title, v.Do = Needed, "Deleting was stopped", nil
		v.Detail = "Much was deleted at once in " + st.BrakedIn + "."
	}
	for _, a := range st.Accounts {
		if a.State == service.SignedOut {
			v.Mark, v.Title, v.Do = Needed, "Signed out of "+bare(a.Host), &Act{"Sign in", []string{"login", "--", a.Host}}
			v.Detail = "What you save stays on this computer until then."
		}
	}
	return v
}

// Tip is the text beside the icon when the pointer is on it. Windows shows at most 127 letters of it.
func (v View) Tip() string { return "spoondrive: " + strings.ToLower(v.Title[:1]) + v.Title[1:] }

// count is a number with its word.
func count(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

// wait is a time in seconds, as people say it.
func wait(seconds int) string {
	if seconds < 90 {
		return count(max(1, seconds), "second", "seconds")
	}
	return count((seconds+30)/60, "minute", "minutes")
}

// sentence begins with a capital letter and ends with a stop.
func sentence(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), ".")
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// bare is a server without the https://.
func bare(host string) string {
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		return u.Host
	}
	return host
}
