package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// warn tells somebody with a notification what others do with their files, and about those that are not on SharePoint as they were saved. A press
// opens the folder of the first one, or the file itself in the browser.
func (a *app) warn(ctx context.Context, all []drive.Trouble) error {
	findScreen(service.Environment)
	said := worry(all)
	pressed, err := notice.Show(ctx, said)
	if err != nil || !pressed {
		return err
	}
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	q := *a
	q.ctx = ctx
	first := all[0]
	if l, rest, in := inLibrary(c.On, first.Path); in && said.Button == inBrowser {
		return q.browse(sharepoint.Page(l.Host, l.Root, rest, false))
	} else if in && said.Button == saveThere {
		// One press is for all that it names.
		if err := q.goAlong(all); err != nil {
			return &service.PressedError{Err: err}
		}
		return nil
	}
	at := cmp.Or(first.To, first.Path)
	return q.reveal(filepath.Join(c.Folder, filepath.FromSlash(path.Dir(at))))
}

// inBrowser is the button for what can be done best in the browser.
const inBrowser = "Open in browser"

// saveThere is the button for a folder that a person has opened for changes, and that somebody else has moved to where other people may see it.
const saveThere = "Save there"

// goAlong has folders open for changes where they are now, for saving and for deleting as before.
func (a *app) goAlong(all []drive.Trouble) error {
	// What has happened since the notification came counts too.
	st, _ := a.client.Status()
	taken := map[string]bool{}
	for _, one := range writables(st) {
		taken[one.Path] = one.taken
	}
	var closed []error
	if _, err := config.Change(a.places, func(c *config.Config) error {
		closed = nil
		for _, t := range all {
			l, from, in := inLibrary(c.On, t.Path)
			goes := c.Follow
			if taken[t.Path] {
				goes = c.Beside
			}
			if !in || !goes(l, from, strings.TrimPrefix(t.To, l.Name+"/")) {
				closed = append(closed, errors.New(t.Path+" is not open for changes any more"))
			}
		}
		if len(closed) == len(all) {
			// Nothing has changed, and nobody has to read that again.
			return errors.Join(closed...)
		}
		return nil
	}); err != nil {
		return err
	}
	_, err := a.client.Reload()
	return errors.Join(append(closed, err)...)
}

// worry puts trouble with saving into the words of a notification.
func worry(all []drive.Trouble) notice.Notice {
	n := notice.Notice{Button: "Open folder", Tag: "saving", Command: "spoondrive"}
	if all[0].Braked || all[0].Off || all[0].Stays != "" {
		return stays(n, all)
	}
	if all[0].Kept == "" && (all[0].By != "" || all[0].To != "" || all[0].Gone || all[0].Sent) {
		return theirs(n, all)
	}
	// The same file can have been in trouble twice while nobody was told.
	names := namesOf(all)
	var paths, kept []string
	conflicts, hole := 0, false
	for _, t := range all {
		hole = hole || t.Hole
		if !slices.Contains(paths, t.Path) {
			paths = append(paths, t.Path)
			if kept = append(kept, t.Kept); t.Kept != "" {
				conflicts++
			}
		}
	}
	which := listed(names)
	if conflicts > 0 {
		// It can come at the same moment as one about files that wait, and must not take its place.
		n.Tag = "changed"
	}
	switch {
	case len(names) == 1 && conflicts == 1:
		// Without a name it can have been the same person, in the browser.
		if n.Title = names[0] + " was changed on SharePoint too"; all[0].By != "" {
			n.Title = all[0].By + " changed " + names[0] + " too"
		}
		n.Text = "Both versions are there. Yours is now " + kept[0] + "."
	case len(names) == 1 && hole:
		n.Title = names[0] + " is not on SharePoint"
		n.Text = upper(all[0].Why) + ". Save it once more."
	case conflicts == 0 && hole:
		n.Title = fmt.Sprintf("%d files are not on SharePoint", len(names))
		n.Text = which + ". Some have to be saved once more: spoondrive status says which."
	case len(names) == 1:
		n.Title = names[0] + " is not on SharePoint"
		n.Text = upper(all[0].Why) + ". The file is safe on this computer, and is tried again."
	case conflicts == len(names):
		n.Title = fmt.Sprintf("%d of your files were changed on SharePoint too", len(names))
		n.Text = "Both versions of each are there: " + which + "."
	case conflicts == 0:
		n.Title = fmt.Sprintf("%d files are not on SharePoint", len(names))
		n.Text = which + ". They are safe on this computer, and are tried again."
		if why := all[0].Why; !slices.ContainsFunc(all, func(t drive.Trouble) bool { return t.Why != why }) {
			n.Text = which + ": " + strings.TrimPrefix(why, drive.ErrRefused.Error()+": ") + ". They are safe on this computer, and are tried again."
		}
	default:
		n.Title = fmt.Sprintf("%d files need a look", len(names))
		n.Text = fmt.Sprintf("SharePoint did not take %d, and has another version of %d: %s.", len(names)-conflicts, conflicts, which)
	}
	return n
}

// namesOf returns the name of each of them once. Two folders can have files of one name, and those come with their folders.
func namesOf(all []drive.Trouble) (names []string) {
	var paths []string
	many := map[string]int{}
	for _, t := range all {
		if !slices.Contains(paths, t.Path) {
			paths = append(paths, t.Path)
			many[path.Base(t.Path)]++
		}
	}
	for _, p := range paths {
		name := path.Base(p)
		if many[name] > 1 {
			name = path.Join(path.Base(path.Dir(p)), name)
		}
		names = append(names, name)
	}
	return names
}

// together says whether several people can write in a file at the same time in the browser.
func together(p string) bool {
	return slices.Contains([]string{".docx", ".docm", ".xlsx", ".xlsm", ".xlsb", ".pptx", ".pptm"}, strings.ToLower(path.Ext(p)))
}

// theirs says what happens elsewhere to what is open here. All of it is of one kind. Only of what was saved or is open the server says who it
// was: all else can have been done by the same person, in the browser.
func theirs(n notice.Notice, all []drive.Trouble) notice.Notice {
	first := all[0]
	names := namesOf(all)
	one := len(names) == 1
	any := func(is func(t drive.Trouble) bool) bool { return slices.ContainsFunc(all, is) }
	switch {
	case first.Saved:
		n.Tag, n.Button, n.Command = "newer", inBrowser, "spoondrive web "+quoted(first.Path)
		n.Title = first.By + " has saved " + names[0]
		n.Text = "You have the version before that open. If you save yours too, both are kept."
		if !one {
			n.Title = fmt.Sprintf("%d files that you have open were saved by others", len(names))
			n.Text = listed(names) + ". You have the versions before that. If you save yours too, both are kept."
		}
	case first.By != "":
		n.Tag, n.Button, n.Command = "open", inBrowser, "spoondrive web "+quoted(first.Path)
		n.Title = first.By + " has " + names[0] + " open"
		n.Text = "What you save here waits until they close it."
		if !one {
			n.Title = fmt.Sprintf("%d of your files are open elsewhere too", len(names))
			n.Text = listed(names) + ". What you save here waits until they are closed there."
		}
		switch {
		case any(func(t drive.Trouble) bool { return !together(t.Path) }):
		case one:
			n.Text += " In the browser you can both write at the same time."
		default:
			n.Text += " In the browser several people can write at the same time."
		}
	case first.To != "":
		n.Tag, n.Command = "elsewhere", "spoondrive open "+quoted(path.Dir(first.To))
		if first.Stuck {
			// It asks something, and stays when one comes that only tells.
			n.Tag = "asks"
		}
		to, in := path.Base(first.To), path.Dir(first.To)
		if in == path.Dir(first.Path) {
			n.Title = names[0] + " is called " + to + " now"
			n.Text = "It was renamed on SharePoint."
		} else {
			n.Title = names[0] + " is in another folder now"
			n.Text = "On SharePoint it was moved to " + first.To + "."
		}
		switch closed := any(func(t drive.Trouble) bool { return t.Closed }); {
		case !one && first.Stuck:
			n.Button, n.Command = saveThere, "spoondrive write"
			n.Title = fmt.Sprintf("%d folders are in other places now", len(names))
			n.Text = listed(names) + ". Others may see them there. What you save stays on this computer until you let it go there."
		case !one && closed:
			n.Title = fmt.Sprintf("%d files and folders have moved", len(names))
			n.Text = listed(names) + ". Not all of them are where you can save now. The log says more: spoondrive log"
		case !one:
			n.Title = fmt.Sprintf("%d files and folders have moved", len(names))
			n.Text = listed(names) + ". What you have open goes on there."
		case first.Stuck:
			n.Button, n.Command = saveThere, "spoondrive write on "+quoted(cmp.Or(first.Opened, first.To))
			if in != path.Dir(first.Path) {
				n.Text += " Others may see it there."
			}
			n.Text += " What you save stays on this computer until you let it go there."
		case first.Closed:
			n.Text += " Saving is not on there, so what you save is a new one under the old name."
		default:
			n.Text += " What you have open goes on there."
		}
	case first.Gone:
		n.Tag = "gone"
		n.Title = names[0] + " was deleted on SharePoint"
		n.Text = "You can go on with what you have open of it. When you save, it is there again."
		if first.Stuck {
			n.Text = "What you save stays on this computer. To have it there again: spoondrive write on " + quoted(path.Dir(first.Path))
		}
		if !one {
			n.Title = fmt.Sprintf("%d files and folders were deleted on SharePoint", len(names))
			n.Text = listed(names) + ". You can go on with what you have open of them."
			if !any(func(t drive.Trouble) bool { return t.Stuck }) {
				n.Text += " When you save, they are there again."
			}
		}
	default:
		// Others can still be in trouble, and what says so stays.
		n.Tag, n.Button, n.Command = "sent", inBrowser, "spoondrive web "+quoted(first.Path)
		n.Title = names[0] + " is on SharePoint now"
		n.Text = "It does not wait for anybody any more. Others see what you have saved."
		if !one {
			n.Title = fmt.Sprintf("%d files are on SharePoint now", len(names))
			n.Text = listed(names) + ". They do not wait for anybody any more."
		}
	}
	return n
}

// listed names the first two of some files.
func listed(names []string) string {
	switch more := len(names) - 2; {
	case more == 0:
		return names[0] + " and " + names[1]
	case more == 1:
		// Its name says more, and is not much longer.
		return fmt.Sprintf("%s, %s and %s", names[0], names[1], names[2])
	case more > 0:
		return fmt.Sprintf("%s, %s and %d more", names[0], names[1], more)
	}
	return names[0]
}

// stays does the same for what was not deleted or moved. All of them are of one kind.
func stays(n notice.Notice, all []drive.Trouble) notice.Notice {
	first := all[0]
	// On Windows, one with the same tag takes the place of the one before it, and these can come at the same moment.
	switch n.Tag = "deleting"; {
	case first.Braked:
		n.Tag = "brake"
	case first.Off:
		n.Tag = "deleting-off"
	case first.Open:
		n.Tag = "moving"
	case first.Move:
		n.Tag = "moved"
	case first.Unsure:
		n.Tag = "deleting-unsure"
	}
	names := namesOf(all)
	switch {
	case first.Braked:
		n.Title = fmt.Sprintf("%d files were deleted in %d minutes", service.MostDeleted, int(service.DeletedIn.Minutes()))
		n.Text = "Deleting is off now. The recycle bin of SharePoint has them. To go on: spoondrive write on --delete " + quoted(first.Path)
	case first.Off:
		n.Title = "Deleting is not on in " + names[0]
		n.Text = "Files there can be saved, and not deleted, moved or renamed. To turn that on: spoondrive write on --delete " + quoted(first.Path)
	case len(names) > 1 && first.Open:
		n.Title = fmt.Sprintf("SharePoint has not said yet where %d folders and files are", len(names))
		n.Text = listed(names) + ". What was saved in them waits on this computer."
	case len(names) > 1 && first.Move:
		n.Title = fmt.Sprintf("%d files were not moved", len(names))
		n.Text = listed(names) + ". They have their old names again. The log says why: spoondrive log"
	case len(names) > 1 && first.Unsure:
		n.Title = fmt.Sprintf("Nobody knows yet whether %d files were deleted", len(names))
		n.Text = listed(names) + ". The folder shows them again if they are still there."
	case len(names) > 1:
		n.Title = fmt.Sprintf("%d files were not deleted", len(names))
		n.Text = listed(names) + ". They are still there. The log says why: spoondrive log"
	case first.Open:
		n.Title = "Nobody knows yet where " + names[0] + " is"
		n.Text = upper(first.Stays) + "."
	case first.Move:
		n.Title = names[0] + " was not moved"
		n.Text = upper(first.Stays) + ". It has its old name again."
	case first.Unsure:
		n.Title = "Nobody knows yet whether " + names[0] + " was deleted"
		n.Text = upper(first.Stays) + ". The folder shows it again if it is still there."
	default:
		n.Title = names[0] + " was not deleted"
		n.Text = upper(first.Stays) + ". It is still there."
	}
	return n
}
