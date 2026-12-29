package drive

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// When many new files of a program are on their way, a file that it deletes is hidden at once and goes after them. These tests are about all
// that can happen in between.

// packed has a program read a file, copy many others, and make something out of the first one in the end.
func (p *played) packed(from, to string) {
	p.Helper()
	f, _ := p.opens(saver, from)
	p.reads(f)
	f.Done()
	p.copies(60)
	time.Sleep(50 * time.Millisecond)
	p.writes(saver, to, "made of it")
}

// waitsStill starts the drive with a file and with the folders that the tests need.
func waitsStill(t *testing.T) *played {
	p := play(t, t.TempDir())
	p.c.with(func() { p.c.folders["open/in"], p.c.folders["open/out"] = true, true })
	p.c.save("open/in/old.txt", "old")
	p.c.save("open/in/next.txt", "next")
	looks(t, p.d)
	return p
}

// over ends such a test. What is on its way gets there.
func (p *played) over() {
	p.Helper()
	p.c.with(func() { p.c.fail = nil })
	stops(p.T, p.d)
	time.Sleep(time.Hour)
}

// back says whether a person has heard that a file was not deleted.
func (p *played) back(at string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.heard, func(h Trouble) bool { return h.Path == at && h.Stays != "" })
}

// TestSavedInWhatIsDeleted has another program save something in a file that it has open, after the first one has deleted that. If the file
// stays after all, that counts, also when nobody has the file open any more.
func TestSavedInWhatIsDeleted(t *testing.T) {
	const at = "open/in/old.txt"
	for _, same := range []bool{false, true} {
		for _, closed := range []bool{false, true} {
			for _, stays := range []bool{false, true} {
				t.Run(fmt.Sprintf("a new file in the same folder %v, closed %v, it stays %v", same, closed, stays), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := waitsStill(t)
						p.copies(60)
						if same {
							p.writes(saver, "open/in/new.txt", "new")
						}
						f, _ := p.opens(another, at)
						p.removes(saver, at)
						if stays {
							p.c.with(func() {
								p.c.fail = func(what, _ string) error {
									if what == "recycle" {
										return ErrLocked
									}
									return nil
								}
							})
						}
						p.overwrites(f, "the work of a day")
						if closed {
							f.Done()
						}
						time.Sleep(20 * time.Minute)
						if stays {
							if !p.back(at) {
								t.Errorf("nobody has heard that it stays: %+v", p.heard)
							}
							expect(t, "here", p.d.has(t, at), "the work of a day")
							expect(t, "the server", p.c.has(at), "the work of a day")
						} else {
							expect(t, "the server", p.c.has(at), "nothing")
						}
						if !closed {
							f.Done()
						}
						p.over()
					})
				})
			}
		}
	}
}
