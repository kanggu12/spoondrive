// Package tray shows how the drive is doing in the corner of the taskbar of Windows, and in a small window that opens from there.
package tray

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/system"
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
	// Rows are the files and folders that are on their way or wait, and More is how many others there are.
	Rows []Row
	More int
	// Do is what a person can do about it, if there is something.
	Do *Act
	// Down is whether there is no drive, and so no folder to open.
	Down bool
}

// Row is a file in the window, or a folder that is kept on this computer.
type Row struct {
	Name, State string
	// Part is how much of it has gone out or come in, from 0 to 1.
	Part float64
	// Bad is whether it does not get there by itself.
	Bad bool
}

// Act is a button, and the command that it runs.
type Act struct {
	Label string
	Words []string
}

// Silent is what the window shows while the drive does not answer, and may come back by itself.
func Silent() View {
	return View{Mark: Off, Down: true, Title: "The drive does not answer", Detail: "It is started again if that goes on."}
}

// Of turns the status of the drive into what the window shows. down is whether nobody answered.
func Of(st service.Status, down bool) View {
	if down {
		return View{Mark: Off, Down: true, Title: "The drive has stopped", Detail: "Your files are on SharePoint, and what was not sent yet is on this computer.", Do: &Act{"Start", []string{"up"}}}
	}
	v := View{Title: "All files are on SharePoint", Detail: count(len(st.Libraries), "library", "libraries") + " in " + st.Folder}
	if len(st.Accounts) == 0 {
		v.Mark, v.Title, v.Detail, v.Do = Needed, "Nobody is signed in", "", &Act{"Sign in", []string{"login"}}
	} else if len(st.Libraries) == 0 {
		v.Title, v.Detail = "No library is on", "spoondrive on adds one."
	}
	// Somebody changed the same file at the same time, and a person has to put the two together.
	if n := len(st.Conflicts); n > 0 {
		v.Detail = count(n, "file has", "files have") + " a second version beside it. spoondrive status names them."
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
			case c.Why != "" && sending+refused == 0 && len(v.Rows) == 0:
				// There is no room for it beside the name.
				v.Detail = path.Base(c.Path) + " waits: " + strings.TrimRight(c.Why, ".") + "."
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
	v.coming(st, len(unsent) == 0)
	// From here on, what comes later matters more.
	for _, a := range st.Accounts {
		server := "SharePoint"
		if len(st.Accounts) > 1 {
			server = bare(a.Host)
		}
		switch a.State {
		case service.Resting:
			v.Mark, v.Title, v.Detail = Busy, server+" asked for a break", "It goes on in "+wait(a.Wait)+"."
		case service.Offline:
			v.Mark, v.Title, v.Detail = Off, "No connection to "+server, "What you have read before still opens, and what you save is sent later."
		}
	}
	for _, l := range st.Libraries {
		if l.State == service.NoAccess || l.State == service.NotThere {
			v.Mark, v.Title, v.Detail = Needed, "You cannot open "+l.Name, "It was deleted, or you have no right to it any more."
			if l.State == service.NotThere {
				// This one is on by its own address, and can also have another one now.
				v.Detail = "Somebody has renamed, moved or deleted it, or you have no right to it any more."
			}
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
	// It stays so until a person turns deleting on again, which may be never. So it is news for a day, and a file that waits for them comes first.
	if !st.Braked.IsZero() && time.Since(st.Braked) < 24*time.Hour && refused == 0 {
		v.Mark, v.Title, v.Do = Needed, "Deleting was stopped", nil
		// The service does not always know the folder.
		in, folder := "", "FOLDER"
		if st.BrakedIn != "" {
			in, folder = " in "+st.BrakedIn, system.Quoted(st.BrakedIn)
		}
		v.Detail = "Much was deleted at once" + in + ". It is in the recycle bin of SharePoint. To go on: spoondrive write on --delete " + folder
	}
	for _, a := range st.Accounts {
		if a.State == service.SignedOut {
			v.Mark, v.Title, v.Do = Needed, "Signed out of "+bare(a.Host), &Act{"Sign in", []string{"login", "--", a.Host}}
			v.Detail = "What you save stays on this computer until then."
		}
	}
	return v
}

// coming adds the folders that are kept on this computer and that are not here as a whole. They have the title only when nothing else has it: what is not on
// SharePoint yet matters more than what is there. One that waits for the server needs no words of its own, because those of the server say it.
func (v *View) coming(st service.Status, alone bool) {
	on, last, full, lost := 0, "", "", ""
	for _, l := range st.Libraries {
		for _, k := range l.Offline {
			r := Row{Name: path.Base(k.Path)}
			switch k.Stage {
			case drive.Counting:
				r.State = "counting"
			case drive.Coming:
				r.State = "coming"
				if k.Bytes > 0 && k.BytesHere > 0 {
					r.Part = min(1, float64(k.BytesHere)/float64(k.Bytes))
					r.State = fmt.Sprintf("%d%% here", int(r.Part*100))
				}
			case drive.Full:
				r.State, r.Bad = "no room", true
				full = r.Name + " does not fit: " + k.Why + "."
			case drive.Lost:
				r.State, r.Bad = "not there", true
				lost = r.Name + " is not on SharePoint any more, or you have no right to it. To take it from the list: spoondrive offline off " + system.Quoted(k.Path)
			default:
				continue
			}
			if !r.Bad {
				on, last = on+1, r.Name
			}
			if len(v.Rows) < mostRows {
				v.Rows = append(v.Rows, r)
			} else {
				v.More++
			}
		}
	}
	switch {
	case !alone:
	case full != "":
		v.Mark, v.Title, v.Detail = Needed, "No room on this computer", full
	case on == 1:
		v.Mark, v.Title = Busy, "Getting "+last
	case on > 1:
		v.Mark, v.Title = Busy, fmt.Sprintf("Getting %d folders", on)
	case lost != "":
		v.Detail = lost
	}
}

// Spoken is what a program that reads the screen aloud says when the window opens.
func (v View) Spoken() string {
	all := "spoondrive: " + v.Title + ". " + v.Detail
	for _, r := range v.Rows {
		all += " " + r.Name + ": " + r.State + "."
	}
	return all
}

// Tip is the text beside the icon when the pointer is on it. Windows shows at most 127 letters of it.
func (v View) Tip() string { return "spoondrive: " + v.Title }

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
	// A letter can take more than one byte.
	first, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(first)) + s[size:] + "."
}

// bare is a server without the https://.
func bare(host string) string {
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		return u.Host
	}
	return host
}
