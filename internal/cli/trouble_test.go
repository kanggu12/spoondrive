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
		{[]drive.Trouble{both("Finance/Documents/Plan.docx")}, "Plan.docx was changed on SharePoint too",
			"Both versions are there. Yours is now Yours (conflict PC 2027-01-02 10.30).docx."},
		// The same one twice is one file.
		{[]drive.Trouble{full("a/x.txt"), full("a/y.txt"), full("a/x.txt")}, "2 files are not on SharePoint",
			"x.txt and y.txt: there is no room left for it on SharePoint. They are safe on this computer, and are tried again."},
		{[]drive.Trouble{{Path: "a/x.txt", Why: "one"}, {Path: "a/y.txt", Why: "another"}}, "2 files are not on SharePoint", "x.txt and y.txt. They are safe on this computer, and are tried again."},
		// What is only here in part is not tried again.
		{[]drive.Trouble{hole("a/x.txt")}, "x.txt is not on SharePoint",
			"Not all of it could be saved on this computer: signed out. Save it once more."},
		{[]drive.Trouble{full("a/x.txt"), hole("a/y.txt")}, "2 files are not on SharePoint",
			"x.txt and y.txt. Some have to be saved once more: spoondrive status says which."},
		{[]drive.Trouble{both("a/x.txt"), both("a/y.txt"), both("a/z.txt")}, "3 of your files were changed on SharePoint too",
			"Both versions of each are there: x.txt, y.txt and 1 more."},
		{[]drive.Trouble{both("a/x.txt"), full("a/y.txt"), full("a/z.txt"), full("a/ä.txt")}, "4 files need a look",
			"SharePoint did not take 3, and has another version of 1: x.txt, y.txt and 2 more."},
		// Two folders have one of that name each.
		{[]drive.Trouble{both("a/x.txt"), full("b/x.txt")}, "2 files need a look",
			"SharePoint did not take 1, and has another version of 1: a/x.txt and b/x.txt."},
		{[]drive.Trouble{{Path: "Finance/Documents/Plan.docx", Stays: "it is in use: somebody else has just saved it"}}, "Plan.docx was not deleted",
			"It is in use: somebody else has just saved it. It is still there."},
		{[]drive.Trouble{{Path: "a/x.txt", Stays: "x"}, {Path: "a/y.txt", Stays: "y"}}, "2 files were not deleted", "x.txt and y.txt. They are still there. The log says why: spoondrive log"},
		{[]drive.Trouble{{Path: "a/x.txt", Stays: "the server did not say whether it was done", Unsure: true}}, "Nobody knows yet whether x.txt was deleted",
			"The server did not say whether it was done. The folder shows it again if it is still there."},
		{[]drive.Trouble{{Path: "a/x.txt", Stays: "x", Unsure: true}, {Path: "a/y.txt", Stays: "y", Unsure: true}}, "Nobody knows yet whether 2 files were deleted",
			"x.txt and y.txt. The folder shows them again if they are still there."},
		{[]drive.Trouble{{Path: "a/x.txt", Stays: "it is there already", Move: true}}, "x.txt was not moved", "It is there already. It has its old name again."},
		{[]drive.Trouble{{Path: "a/x.txt", Stays: "x", Move: true}, {Path: "a/y.txt", Stays: "y", Move: true}, {Path: "a/z.txt", Stays: "y", Move: true}}, "3 files were not moved",
			"x.txt, y.txt and 1 more. They have their old names again. The log says why: spoondrive log"},
		{[]drive.Trouble{{Path: "a/May", Stays: "SharePoint has not said yet whether it was moved to b/May", Move: true, Open: true}}, "Nobody knows yet where May is",
			"SharePoint has not said yet whether it was moved to b/May."},
		{[]drive.Trouble{{Path: "Finance/Documents/My plans", Off: true}}, "Deleting is not on in My plans",
			"Files there can be saved, and not deleted, moved or renamed. To turn that on: spoondrive write on --delete \"Finance/Documents/My plans\""},
		{[]drive.Trouble{{Path: "Finance/Documents/Plans", Braked: true}}, "100 files were deleted in 10 minutes",
			"Deleting is off now. The recycle bin of SharePoint has them. To go on: spoondrive write on --delete Finance/Documents/Plans"},
		{[]drive.Trouble{{Path: "a/Plan.docx", By: "Sora Lee"}}, "Sora Lee has Plan.docx open",
			"What you save here waits until they close it. In the browser you can both write at the same time."},
		{[]drive.Trouble{{Path: "a/Plan.docx", By: "Sora Lee"}, {Path: "a/x.xlsx", By: "이소라"}}, "2 of your files are open elsewhere too",
			"Plan.docx and x.xlsx. What you save here waits until they are closed there. In the browser several people can write at the same time."},
		{[]drive.Trouble{{Path: "a/Plan.docx", Kept: "Mine.docx", By: "Sora Lee"}}, "Sora Lee changed Plan.docx too", "Both versions are there. Yours is now Mine.docx."},
		{[]drive.Trouble{{Path: "a/Plan.docx", By: "Sora Lee", Saved: true}}, "Sora Lee has saved Plan.docx",
			"You have the version before that open. If you save yours too, both are kept."},
		{[]drive.Trouble{{Path: "a/Plan.docx", By: "Sora Lee", Saved: true}, {Path: "a/x.xlsx", By: "이소라", Saved: true}}, "2 files that you have open were saved by others",
			"Plan.docx and x.xlsx. You have the versions before that. If you save yours too, both are kept."},
		{[]drive.Trouble{{Path: "a/b/May", To: "a/b/June"}}, "May is called June now", "It was renamed on SharePoint. What you have open goes on there."},
		{[]drive.Trouble{{Path: "a/b/May", To: "a/b/old/May"}}, "May is in another folder now", "On SharePoint it was moved to a/b/old/May. What you have open goes on there."},
		{[]drive.Trouble{{Path: "a/b/x.txt", To: "a/c/x.txt", Closed: true}}, "x.txt is in another folder now",
			"On SharePoint it was moved to a/c/x.txt. Saving is not on there, so what you save is a new one under the old name."},
		{[]drive.Trouble{{Path: "a/b", To: "a/my c", Closed: true, Stuck: true}}, "b is called my c now",
			"It was renamed on SharePoint. What you save stays on this computer until you let it go there."},
		{[]drive.Trouble{{Path: "a/b", To: "c/b", Closed: true, Stuck: true}}, "b is in another folder now",
			"On SharePoint it was moved to c/b. Others may see it there. What you save stays on this computer until you let it go there."},
		{[]drive.Trouble{{Path: "a/b", Gone: true, Stuck: true}}, "b was deleted on SharePoint", "What you save stays on this computer. To have it there again: spoondrive write on a"},
		{[]drive.Trouble{{Path: "a/x", To: "a/y"}, {Path: "a/z", To: "b/z", Closed: true}}, "2 files and folders have moved",
			"x and z. Not all of them are where you can save now. The log says more: spoondrive log"},
		{[]drive.Trouble{{Path: "a/x", To: "a/y"}, {Path: "a/z", To: "a/b/z"}}, "2 files and folders have moved", "x and z. What you have open goes on there."},
		{[]drive.Trouble{{Path: "a/Plan.docx", Gone: true}}, "Plan.docx was deleted on SharePoint", "You can go on with what you have open of it. When you save, it is there again."},
		{[]drive.Trouble{{Path: "a/x", Gone: true}, {Path: "a/y", Gone: true}}, "2 files and folders were deleted on SharePoint",
			"x and y. You can go on with what you have open of them. When you save, they are there again."},
		{[]drive.Trouble{{Path: "a/x", Gone: true}, {Path: "a/y", Gone: true, Stuck: true}}, "2 files and folders were deleted on SharePoint", "x and y. You can go on with what you have open of them."},
		// Two folders can have files of one name.
		{[]drive.Trouble{{Path: "a/Q1/Plan.odt", Gone: true}, {Path: "a/Q2/Plan.odt", Gone: true}}, "2 files and folders were deleted on SharePoint",
			"Q1/Plan.odt and Q2/Plan.odt. You can go on with what you have open of them. When you save, they are there again."},
		// Only in documents of Office several people can write in the browser.
		{[]drive.Trouble{{Path: "a/data.csv", By: "Sora Lee"}}, "Sora Lee has data.csv open", "What you save here waits until they close it."},
		{[]drive.Trouble{{Path: "a/Plan.docx", Sent: true}}, "Plan.docx is on SharePoint now", "It does not wait for anybody any more. Others see what you have saved."},
		{[]drive.Trouble{{Path: "a/x.txt", Sent: true}, {Path: "a/y.txt", Sent: true}}, "2 files are on SharePoint now", "x.txt and y.txt. They do not wait for anybody any more."},
	} {
		if n := worry(c.all); n.Title != c.title || n.Text != c.text || n.Button == "" || n.Tag == "" || n.Command == "" {
			t.Errorf("%+v\nwant %s\n     %s", n, c.title, c.text)
		}
	}
}

// TestNoticesBesideEachOther has all kinds of them in one moment. On Windows, one with the tag of another would take its place.
func TestNoticesBesideEachOther(t *testing.T) {
	seen := map[string]int{}
	for i, one := range []drive.Trouble{
		{Why: "x"}, {Braked: true}, {Off: true}, {Stays: "x"}, {Stays: "x", Unsure: true}, {Stays: "x", Move: true}, {Stays: "x", Move: true, Open: true}, {By: "Sora Lee"},
		{Kept: "y.txt"}, {By: "Sora Lee", Saved: true}, {To: "a/y.txt"}, {Gone: true}, {Sent: true},
	} {
		one.Path = "a/x.txt"
		tag := worry([]drive.Trouble{one}).Tag
		if was, there := seen[tag]; there {
			t.Errorf("%d and %d are both %q", was, i, tag)
		}
		seen[tag] = i
	}
}
