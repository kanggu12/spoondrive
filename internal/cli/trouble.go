package cli

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/service"
)

// warn tells somebody with a notification about files that are not on SharePoint as they were saved. A press opens the
// folder of the first one.
func (a *app) warn(ctx context.Context, all []drive.Trouble) error {
	findScreen(service.Environment)
	pressed, err := notice.Show(ctx, worry(all))
	if err != nil || !pressed {
		return err
	}
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	q := *a
	q.ctx = ctx
	return q.reveal(filepath.Join(c.Folder, filepath.FromSlash(path.Dir(all[0].Path))))
}

// worry puts trouble with saving into the words of a notification.
func worry(all []drive.Trouble) notice.Notice {
	n := notice.Notice{Button: "Open folder", Tag: "saving", Command: "spoondrive"}
	if all[0].Braked || all[0].Off || all[0].Stays != "" {
		return stays(n, all)
	}
	if all[0].By != "" {
		return held(n, all)
	}
	// The same file can have been in trouble twice while nobody was told.
	var paths, names, kept []string
	conflicts, hole := 0, false
	for _, t := range all {
		hole = hole || t.Hole
		// Two folders can have files of one name.
		if !slices.Contains(paths, t.Path) {
			paths, names = append(paths, t.Path), append(names, path.Base(t.Path))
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
		n.Title = "Somebody else changed " + names[0] + " too"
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
		n.Title = fmt.Sprintf("Somebody else changed %d of your files too", len(names))
		n.Text = "Both versions of each are there: " + which + "."
	case conflicts == 0:
		n.Title = fmt.Sprintf("%d files are not on SharePoint", len(names))
		n.Text = which + ". They are safe on this computer, and are tried again."
	default:
		n.Title = fmt.Sprintf("%d files need a look", len(names))
		n.Text = fmt.Sprintf("SharePoint did not take %d, and somebody else changed %d too: %s.", len(names)-conflicts, conflicts, which)
	}
	return n
}

// held says who else works on the documents that somebody has just opened here.
func held(n notice.Notice, all []drive.Trouble) notice.Notice {
	n.Tag = "open"
	names := make([]string, len(all))
	for i, t := range all {
		names[i] = path.Base(t.Path)
	}
	if len(all) == 1 {
		n.Title = all[0].By + " has " + names[0] + " open"
		n.Text = "What you save waits on this computer until they close it. If both of you change it, both versions are kept."
		return n
	}
	n.Title = fmt.Sprintf("%d of your files are open elsewhere too", len(all))
	n.Text = listed(names) + ". What you save waits on this computer until they are closed there."
	return n
}

// listed names the first two of some files.
func listed(names []string) string {
	switch more := len(names) - 2; {
	case more == 0:
		return names[0] + " and " + names[1]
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
	var names []string
	for _, t := range all {
		if name := path.Base(t.Path); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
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
