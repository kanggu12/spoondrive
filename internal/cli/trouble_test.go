package cli

import (
	"testing"

	"github.com/kanggu12/spoondrive/internal/drive"
)

func TestWhatANotificationSays(t *testing.T) {
	full := func(p string) drive.Trouble { return drive.Trouble{Path: p, Why: drive.ErrFull.Error()} }
	both := func(p string) drive.Trouble {
		return drive.Trouble{Path: p, Kept: "Yours (conflict PC 2027-01-02 10.30).docx"}
	}
	hole := func(p string) drive.Trouble {
		return drive.Trouble{Path: p, Why: "not all of it could be saved on this computer: signed out", Hole: true}
	}
	for _, c := range []struct {
		all         []drive.Trouble
		title, text string
	}{
		{[]drive.Trouble{full("Finance/Documents/Plan.docx")}, "Plan.docx is not on SharePoint",
			"There is no room left for it on SharePoint. The file is safe on this computer, and is tried again."},
		{[]drive.Trouble{both("Finance/Documents/Plan.docx")}, "Somebody else changed Plan.docx too",
			"Both versions are there. Yours is now Yours (conflict PC 2027-01-02 10.30).docx."},
		// The same one twice is one file.
		{[]drive.Trouble{full("a/x.txt"), full("a/y.txt"), full("a/x.txt")}, "2 files are not on SharePoint",
			"x.txt and y.txt. They are safe on this computer, and are tried again."},
		// What is only here in part is not tried again.
		{[]drive.Trouble{hole("a/x.txt")}, "x.txt is not on SharePoint",
			"Not all of it could be saved on this computer: signed out. Save it once more."},
		{[]drive.Trouble{full("a/x.txt"), hole("a/y.txt")}, "2 files are not on SharePoint",
			"x.txt and y.txt. Some have to be saved once more: spoondrive status says which."},
		{[]drive.Trouble{both("a/x.txt"), both("a/y.txt"), both("a/z.txt")}, "Somebody else changed 3 of your files too",
			"Both versions of each are there: x.txt, y.txt and 1 more."},
		{[]drive.Trouble{both("a/x.txt"), full("a/y.txt"), full("a/z.txt"), full("a/ä.txt")}, "4 files need a look",
			"SharePoint did not take 3, and somebody else changed 1 too: x.txt, y.txt and 2 more."},
		// Two folders have one of that name each.
		{[]drive.Trouble{both("a/x.txt"), full("b/x.txt")}, "2 files need a look",
			"SharePoint did not take 1, and somebody else changed 1 too: x.txt and x.txt."},
	} {
		if n := worry(c.all); n.Title != c.title || n.Text != c.text || n.Button == "" || n.Tag == "" || n.Command == "" {
			t.Errorf("%+v\nwant %s\n     %s", n, c.title, c.text)
		}
	}
}
