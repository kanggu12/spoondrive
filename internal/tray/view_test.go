package tray

import (
	"slices"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
)

// TestOf goes through what can be going on, and looks at the one thing that the window then says first.
func TestOf(t *testing.T) {
	good := []service.Account{{Host: "https://contoso.sharepoint.com", State: service.Good}}
	with := func(changes ...drive.Change) service.Status {
		return service.Status{Folder: `S:\`, Accounts: good, Libraries: []service.Library{{Name: "Finance/Documents", Changes: changes}, {Name: "Design/Assets"}}}
	}
	file := func(name, state string) drive.Change { return drive.Change{Path: name, State: state, Size: 100} }
	half := file("May/Plan.docx", drive.Sending)
	half.Sent = 40
	open := file("Budget.xlsx", drive.Waiting)
	open.Open = true
	bad := file("Locked.docx", drive.Refused)
	bad.Why = "somebody has it checked out"
	out, away, rests, braked := with(bad), with(half), with(half), with()
	out.Accounts = []service.Account{{Host: "https://contoso.sharepoint.com", State: service.SignedOut}}
	away.Accounts = []service.Account{{State: service.Offline}}
	rests.Accounts = []service.Account{{State: service.Resting, Wait: 130}}
	braked.Braked, braked.BrakedIn = time.Now(), "Finance/Documents/May"
	long := with(bad)
	long.Braked = time.Now()
	ago := with()
	ago.Braked = time.Now().Add(-25 * time.Hour)
	gone, denied, two, both := with(), with(), with(), with()
	gone.Libraries[1].State, denied.Libraries[0].State = service.NotThere, service.NoAccess
	two.Accounts = append(slices.Clone(good), service.Account{Host: "https://contoso-my.sharepoint.com", State: service.Offline})
	both.Conflicts = []service.Conflict{{}}
	small := file("May/notes.txt", drive.Waiting)
	small.Why = "somebody else has it open"
	nameless := with()
	nameless.Braked = time.Now()
	held := file("May/Plan.docx", drive.Waiting)
	held.Why = "somebody else has it open"
	korean := file("보고서.docx", drive.Refused)
	korean.Why = "보고서.docx is checked out"
	for name, c := range map[string]struct {
		st            service.Status
		down          bool
		mark          Mark
		title, detail string
		do            string
	}{
		"nothing goes on":   {with(), false, Fine, "All files are on SharePoint", `2 libraries in S:\`, ""},
		"nothing is on":     {service.Status{Folder: `S:\`, Accounts: good}, false, Fine, "No library is on", "spoondrive on adds one.", ""},
		"one goes out":      {with(half, open), false, Busy, "Sending 2 files", `2 libraries in S:\`, ""},
		"one is open":       {with(open), false, Busy, "1 file waits", `2 libraries in S:\`, ""},
		"one is refused":    {with(half, bad), false, Needed, "1 file is not on SharePoint", "Somebody has it checked out.", "send"},
		"signed out":        {out, false, Needed, "Signed out of contoso.sharepoint.com", "What you save stays on this computer until then.", "login -- https://contoso.sharepoint.com"},
		"no network":        {away, false, Off, "No connection to SharePoint", "What you have read before still opens, and what you save is sent later.", ""},
		"a break":           {rests, false, Busy, "SharePoint asked for a break", "It goes on in 2 minutes.", ""},
		"deleting stopped":  {braked, false, Needed, "Deleting was stopped", "Much was deleted at once in Finance/Documents/May. It is in the recycle bin of SharePoint. To go on: spoondrive write on --delete Finance/Documents/May", ""},
		"stopped for long":  {ago, false, Fine, "All files are on SharePoint", `2 libraries in S:\`, ""},
		"both":              {long, false, Needed, "1 file is not on SharePoint", "Somebody has it checked out.", "send"},
		"a library is gone": {gone, false, Needed, "You cannot open Design/Assets", "Somebody has renamed, moved or deleted it, or you have no right to it any more.", ""},
		"no right to it":    {denied, false, Needed, "You cannot open Finance/Documents", "It was deleted, or you have no right to it any more.", ""},
		"one of two":        {two, false, Off, "No connection to contoso-my.sharepoint.com", "What you have read before still opens, and what you save is sent later.", ""},
		"two versions":      {both, false, Fine, "All files are on SharePoint", "1 file has a second version beside it. spoondrive status names them.", ""},
		"it waits for them": {with(held), false, Busy, "1 file waits", "Plan.docx waits: somebody else has it open.", ""},
		"a small letter":    {with(small), false, Busy, "1 file waits", "notes.txt waits: somebody else has it open.", ""},
		"stopped somewhere": {nameless, false, Needed, "Deleting was stopped", "Much was deleted at once. It is in the recycle bin of SharePoint. To go on: spoondrive write on --delete FOLDER", ""},
		"another alphabet":  {with(korean), false, Needed, "1 file is not on SharePoint", "보고서.docx is checked out.", "send"},
		"nobody at all":     {service.Status{Folder: `S:\`}, false, Needed, "Nobody is signed in", "", "login"},
		"nobody has answer": {with(), true, Off, "The drive has stopped", "Your files are on SharePoint, and what was not sent yet is on this computer.", "up"},
	} {
		v := Of(c.st, c.down)
		do := ""
		if v.Do != nil {
			for i, w := range v.Do.Words {
				if i > 0 {
					do += " "
				}
				do += w
			}
		}
		if v.Mark != c.mark || v.Title != c.title || v.Detail != c.detail || do != c.do {
			t.Errorf("%s: %+v, and it does %q", name, v, do)
		}
		if tip := v.Tip(); len(tip) > 127 {
			t.Errorf("%s: %q is too long", name, tip)
		}
	}
	// The one that needs somebody is first, then what goes out, and the rest is only counted.
	v := Of(with(open, file("1", drive.Waiting), half, file("2", drive.Waiting), bad, file("3", drive.Waiting), file("4", drive.Waiting)), false)
	var rows []string
	for _, r := range v.Rows {
		rows = append(rows, r.Name+": "+r.State)
	}
	if want := []string{"Locked.docx: not sent", "Plan.docx: 40%", "Budget.xlsx: open in a program", "1: waiting", "2: waiting"}; !slices.Equal(rows, want) || v.More != 2 || !v.Rows[0].Bad || v.Rows[1].Part != 0.4 {
		t.Errorf("%q and %d more", rows, v.More)
	}
}
