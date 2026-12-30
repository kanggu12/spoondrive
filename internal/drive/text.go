package drive

import (
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/kanggu12/spoondrive/internal/text"
)

// takingApart is how many documents may give their words at the same time, of all libraries together. One can
// take 100 MB of memory while it does.
var takingApart = make(chan struct{}, 4)

// cut is what stands beside words in the copies when the document has more of them.
const cut = "cut"

// Text returns the words of a document and whether it has more than these. They are kept on the disk: the
// second time nothing is asked for, and nothing taken apart.
func (d *Drive) Text(ctx context.Context, p string) (e Entry, words string, more bool, err error) {
	for range 2 {
		// As new as for a program that opens the file.
		if e, err = d.entry(ctx, p, fresh); err != nil {
			return e, "", false, err
		}
		if e.Folder {
			return e, "", false, ErrNotFile
		}
		words, more, err = d.words(ctx, p, e)
		// Somebody saved it just now. The listing is a new one the second time.
		if !errors.Is(err, ErrChanged) {
			break
		}
	}
	return e, words, more, err
}

func (d *Drive) words(ctx context.Context, p string, e Entry) (string, bool, error) {
	// The 2 is for the way in which they are taken out. With a better one, those from before do not count.
	name := ""
	if e.ETag != "" {
		name = strings.Join([]string{d.blocks.id, p, e.ETag, strconv.FormatInt(e.Size, 10), strconv.FormatInt(e.Modified.UnixNano(), 10), "words 2"}, "\x00")
	}
	if data, how, found := d.blocks.copies.Get(name); found {
		return string(data), how == cut, nil
	}
	select {
	case takingApart <- struct{}{}:
		defer func() { <-takingApart }()
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	f := d.openAt(p, e, new(Seen))
	f.quiet = true
	defer f.Done()
	soon, why := d.inTime(ctx, p)
	words, more, err := text.Of(e.Name, within{soon, f}, e.Size)
	if err = why(err); err != nil {
		return "", false, err
	}
	how := ""
	if more {
		how = cut
	}
	d.blocks.copies.Put(name, how, []byte(words), func() bool { return !d.blocks.closed.Load() })
	return words, more, nil
}

// within is a file for those who know no context.
type within struct {
	ctx context.Context
	f   *File
}

func (w within) ReadAt(buf []byte, off int64) (int, error) { return w.f.ReadAt(w.ctx, buf, off) }

// Outside is for what asks from outside of the folder. A program that works in a folder still finds it under the path that it had when the program
// began, and nobody else does.
func Outside(ctx context.Context) context.Context { return By(ctx, nobody) }

// NowAt is where something is that programs here still find under a path from before.
func (d *Drive) NowAt(p string) string { return d.leadsFor(0, p) }

// Named returns what somebody means with a path, and the path as the server has it. Large and small letters do
// not have to fit, nor how an accent or a Korean syllable is put together: a Mac does that in another way than a
// keyboard, and nobody sees a difference.
func (d *Drive) Named(ctx context.Context, p string) (string, Entry, error) {
	if p == "" {
		return "", Entry{Folder: true}, nil
	}
	e, err := d.Lookup(ctx, p)
	if err == nil || !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNotFolder) {
		return p, e, err
	}
	at := ""
	for _, name := range strings.Split(p, "/") {
		// Whoever asks for a name does not get to see the others.
		all, _, err := d.shown(ctx, at, recent)
		if err != nil {
			return "", Entry{}, err
		}
		i := slices.IndexFunc(all, func(e Entry) bool { return e.Name == name })
		if i < 0 {
			want := Fold(name)
			alike := func(e Entry) bool { return Fold(e.Name) == want }
			i = slices.IndexFunc(all, alike)
			// Two that differ in this only are two files, and which one is meant nobody knows.
			if i < 0 || slices.ContainsFunc(all[i+1:], alike) {
				return "", Entry{}, ErrNotFound
			}
		}
		e = all[i]
		at = path.Join(at, e.Name)
	}
	return at, e, nil
}
