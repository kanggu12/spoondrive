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
	which := names[0]
	switch more := len(names) - 2; {
	case more == 0:
		which += " and " + names[1]
	case more > 0:
		which += fmt.Sprintf(", %s and %d more", names[1], more)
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
