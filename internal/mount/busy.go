package mount

import (
	"errors"
	"fmt"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// inUse says of what cannot be deleted or moved now that it is in use, when somebody else has it open or has just changed it. Programs
// know that answer from any other disk, and people can try again.
func inUse(err error) error {
	if errors.Is(err, drive.ErrLocked) || errors.Is(err, drive.ErrConflict) || errors.Is(err, drive.ErrChanged) {
		return fmt.Errorf("%w: %w", drive.ErrBusy, err)
	}
	return err
}
