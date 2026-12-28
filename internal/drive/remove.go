package drive

import (
	"context"
	"errors"
)

// Remover is a remote in which something can be deleted and moved as well. All that it deletes can be brought back by a person.
type Remover interface {
	Taker
	// AllowDeleting says in which folders something may be deleted, moved and renamed. It counts only where Allow does.
	AllowDeleting(folders []string)
	// Facts says what is there at this moment, or ErrNotFound.
	Facts(ctx context.Context, p string, folder bool) (Facts, error)
	// ItemCount says how much is in a folder, with what this person cannot see.
	ItemCount(ctx context.Context, p string) (int, error)
	// Recycle deletes a file that is still in the version etag, and returns the number that it has in the recycle bin, if that is
	// known. With another version there it fails with ErrConflict.
	Recycle(ctx context.Context, p, etag string) (bin string, err error)
	// RecycleFolder fails with ErrNotEmpty when something is in it.
	RecycleFolder(ctx context.Context, p string) (bin string, err error)
	// MoveFile and MoveFolder fail with ErrExists when something has that name.
	MoveFile(ctx context.Context, from, to string) error
	MoveFolder(ctx context.Context, from, to string) error
	// Threw names something that an earlier run of the program put into the recycle bin, and Restore takes out only what was put there
	// from here.
	Threw(bin, p string)
	Restore(ctx context.Context, bin string) error
}

// Facts are what the server says of one file or folder.
type Facts struct {
	// ID is its number, which it keeps wherever it goes, and Name how it is written there.
	ID, Name string
	// Tag is the ETag of a file, and Label its version as people see it: 3.0. The first also changes when nobody has saved it.
	Tag, Label string
	Size       int64
}

// ErrBusy means that something cannot be deleted or moved at this moment. Nothing has happened, and it can be tried again.
var ErrBusy = errors.New("it is in use")
