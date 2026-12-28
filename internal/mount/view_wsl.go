//go:build !windows

package mount

import (
	"slices"
	"time"

	"github.com/kanggu12/spoondrive/internal/explorer"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// On WSL people open the folder in the Explorer of Windows too, as \\wsl.localhost\Ubuntu\home\... Windows hears nothing of what changes
// there, and tells nobody. So a helper on Windows says which folders Explorer shows, and has it read them again when something is another.

const (
	// around is how long after Explorer has listed a folder the helper runs at least. To start it takes Windows a second.
	around = 2 * time.Minute
	// soon is how long nobody starts another helper after one that did not answer, and notNow after one that did not start, or when the
	// one before did not answer either.
	soon, notNow = 20 * time.Second, 10 * time.Minute
	// settled is how long after a program here has done something Explorer is told. Most do more than one thing.
	settled = 300 * time.Millisecond
)

// windowsSide is what the drive has of Windows.
type windowsSide struct {
	// The lock of the lookers guards all of it.
	//
	// listed is when a program of Windows listed a folder last. never is set when there is no Windows here, and later is until when
	// nobody tries.
	listed time.Time
	never  bool
	later  time.Time
	// lost is when a helper did not answer last, and losses how often that was so in a row. why is what the log says of that or of one that
	// did not start.
	lost   time.Time
	losses int
	why    string
	// starts is whether the helper is on its way. When it is there, root is what Windows calls the folder of the drive.
	starts bool
	helper talker
	root   string
}

// talker is the helper, or one of a test.
type talker interface {
	Windows() ([]string, error)
	Again(at string) error
	Close()
}

// helperOf starts the helper. It also returns what Windows calls the folder of the drive.
var helperOf = func(folder string) (talker, string, error) {
	root, err := signin.ToWindows(folder)
	if err != nil {
		return nil, "", err
	}
	e, err := explorer.Start()
	return e, root, err
}

// fromWindows says whether the helper has something to do. mu is held.
func (l *lookers) fromWindows() bool {
	w := &l.windows
	if w.never || time.Now().Before(w.later) {
		return false
	}
	return time.Since(w.listed) < around || slices.ContainsFunc(l.shown(), func(one *looked) bool { return len(one.windows) > 0 })
}

// shown are all that programs have listed. mu is held.
func (l *lookers) shown() (all []*looked) {
	for _, one := range l.all {
		all = append(all, one)
	}
	return all
}

// inExplorer returns the folders that Explorer shows, by their paths with the name of the library before them. For each it has what the
// windows say for it.
func (t *tree) inExplorer() map[string][]string {
	l := &t.lookers
	w := &l.windows
	l.mu.Lock()
	wanted := l.fromWindows() && !t.ending.Load()
	helper, root := w.helper, w.root
	switch {
	case !wanted:
		w.helper = nil
	case helper == nil && !w.starts:
		// It takes a while, and nobody on Linux waits for that.
		w.starts = true
		go t.startHelper()
	}
	l.mu.Unlock()
	if helper == nil {
		return nil
	}
	if !wanted {
		helper.Close()
		return nil
	}
	all, err := helper.Windows()
	if err != nil {
		helper.Close()
		l.mu.Lock()
		defer l.mu.Unlock()
		if time.Since(w.lost) > 2*notNow {
			w.losses = 0
		}
		// One that hangs with Explorer stays there for as long as that one does. So there are fewer and fewer of them.
		pause := soon
		if w.losses++; w.losses > 1 {
			pause = notNow << min(w.losses-2, 7)
		}
		w.helper, w.lost, w.later = nil, time.Now(), time.Now().Add(pause)
		t.without(err)
		return nil
	}
	shown := map[string][]string{}
	for _, window := range all {
		if rest, is := explorer.Inside(root, window); is {
			shown[rest] = append(shown[rest], window)
		}
	}
	return shown
}

// without has the log say why Explorer hears nothing for now, and the same thing once. mu is held.
func (t *tree) without(err error) {
	if w := &t.lookers.windows; w.why != err.Error() {
		w.why = err.Error()
		t.trouble("Explorer does not hear of what changes", "", err)
	}
}

// startHelper starts the helper, and has the one who goes round ask it.
func (t *tree) startHelper() {
	helper, root, err := helperOf(t.herald.folder)
	l := &t.lookers
	w := &l.windows
	l.mu.Lock()
	defer l.mu.Unlock()
	w.starts = false
	switch {
	case err != nil:
		w.later = time.Now().Add(notNow)
		t.without(err)
		return
	case w.never:
		// The drive has ended in the meantime.
		helper.Close()
		return
	}
	w.helper, w.root = helper, root
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// mine notes that a program here has done something in a folder, for the windows of Explorer. The kernel tells only Linux of that. mu is
// held.
func (t *tree) mine(one *looked) {
	if len(one.windows) == 0 || one.mine {
		return
	}
	one.mine = true
	time.AfterFunc(settled, func() {
		t.lookers.mu.Lock()
		one.mine = false
		t.lookers.mu.Unlock()
		t.tellExplorer(one)
	})
}

// tellExplorer has the windows of Explorer that show a folder read it again, which the drive answers without the server. The herald comes
// before that, and with it what the kernel had of the names is gone.
func (t *tree) tellExplorer(one *looked) {
	l := &t.lookers
	l.mu.Lock()
	helper, windows := l.windows.helper, one.windows
	l.mu.Unlock()
	if helper == nil {
		return
	}
	for _, at := range windows {
		// When it fails, the next look finds out what is the matter.
		_ = helper.Again(at)
	}
}
