package drive

import (
	"context"
	"errors"
	"path"
	"time"
)

// behind is after how long without a use a file of a program counts as left behind.
const behind = 7 * 24 * time.Hour

// leftBehind says whether a draft is a file that a program made for itself and has not used for long. mu is held.
func (o *outbox) leftBehind(d *draft) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	last := d.touched
	if d.left.After(last) {
		last = d.left
	}
	_, a := o.backupOf(d)
	// One with a place on the server, or in the way to one, is no such file.
	// Nor is one with something of a person in it, which can be the only place where that is.
	return !d.folder && d.to == nil && !d.dead && d.users == 0 && a == nil && scratch(path.Base(d.path)) && !theirs(d.path, d.origin) && time.Since(last) > behind
}

// sweep deletes what programs have left behind in folders that are gone, such as a download that broke off. Such a file is only on this
// computer, and without its folder nobody can see it or delete it any more. In a folder that is there it stays, since a person can.
func (o *outbox) sweep() {
	in := map[string][]*draft{}
	o.mu.Lock()
	for folder, some := range o.in {
		for _, d := range some {
			// The library itself is always there.
			if folder != "" && o.leftBehind(d) {
				in[folder] = append(in[folder], d)
			}
		}
	}
	before := o.lost
	o.lost = map[string]bool{}
	o.mu.Unlock()
	for folder, some := range in {
		ctx, stop := context.WithTimeout(Unattended(context.Background()), time.Minute)
		_, err := o.drive.Lookup(ctx, folder)
		stop()
		if !errors.Is(err, ErrNotFound) {
			// It is there, or nobody knows.
			continue
		}
		o.mu.Lock()
		if o.lost[folder] = true; !before[folder] {
			// Once can be a mistake of the server, and nothing brings these files back. The next look is in an hour.
			some = nil
		}
		for _, d := range some {
			if parent(d.path) == folder && o.movingAt(folder) == nil && o.leftBehind(d) {
				o.tell("%s is deleted from this computer. A program had left it behind, and its folder is gone", d.path)
				o.drop(d)
			}
		}
		o.mu.Unlock()
	}
}
