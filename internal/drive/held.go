package drive

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// Holder is who has a file open on SharePoint. Me is the person who is signed in here, somewhere else. Without either, nobody has.
type Holder struct {
	Name string
	Me   bool
}

// Holding is a remote that can say who has a file open.
type Holding interface {
	Holder(ctx context.Context, p string) (Holder, error)
}

const (
	// asking is how long the question about that may take. Nothing depends on the answer but the words that a person reads.
	asking = 10 * time.Second
	// askAgain is after how many tries to send a file somebody asks again who has it open.
	askAgain = 10
	// soonOccupied is after how long a person hears that a file waits for somebody else with a name, and longOccupied after how long when
	// nobody knows for whom. Mostly it is closed before that.
	soonOccupied, longOccupied = 2 * time.Minute, 10 * time.Minute
	// saidFor is how long after a person has heard that somebody has a file open nobody says it once more.
	saidFor = 30 * time.Minute
)

// told is what a person has heard of a file that somebody has open.
type told struct {
	// at is when that was.
	at time.Time
	// began is when a file from here began to wait for that, and last when it was tried last. waits is whether the person has heard of the
	// waiting too. A file that is saved again meanwhile waits on.
	began, last time.Time
	waits       bool
	// open is whether they have heard who has it open, and that it would wait.
	open bool
}

// openBy is ErrLocked with somebody to talk to.
type openBy struct{ by Holder }

func (h openBy) Error() string {
	if h.by.Me {
		return "you have it open somewhere else"
	}
	return h.by.Name + " has it open"
}

func (h openBy) Unwrap() error { return ErrLocked }

// whose finds out who has a file open that the server did not take, delete or move for that reason. was is what is known from the try before.
func (o *outbox) whose(ctx context.Context, p string, was error, tries int) error {
	var known openBy
	if errors.As(was, &known) && tries%askAgain != 0 {
		return known
	}
	remote, can := o.remote.(Holding)
	if !can {
		return ErrLocked
	}
	ctx, stop := context.WithTimeout(ctx, asking)
	defer stop()
	by, err := remote.Holder(ctx, p)
	if err != nil || !by.Me && by.Name == "" {
		// It can be closed by now, and the next try finds that out.
		return ErrLocked
	}
	return openBy{by}
}

// overdue says whether a person should hear now that a file waits because it is open elsewhere. They hear it once for as long as that goes
// on, however often it is saved or tried meanwhile. mu is held.
func (o *outbox) overdue(p string, err error) bool {
	now, w := time.Now(), o.said[p]
	if w.began.IsZero() || now.Sub(w.last) > longOccupied {
		// The last one that waited here went out, or there is none any more.
		w.began, w.waits = now, false
	}
	w.last = now
	var by openBy
	most := longOccupied
	if errors.As(err, &by) && !by.by.Me {
		most = soonOccupied
	}
	due := !w.waits && now.Sub(w.at) >= saidFor && now.Sub(w.began) >= most
	if due {
		w.at, w.waits = now, true
	}
	o.say(p, w)
	return due
}

// say notes what a person has heard of a file. mu is held.
func (o *outbox) say(p string, w told) {
	maps.DeleteFunc(o.said, func(_ string, w told) bool {
		return time.Since(w.at) > saidFor && time.Since(w.last) > longOccupied
	})
	if o.said == nil {
		o.said = map[string]told{}
	}
	o.said[p] = w
}

// arrived notes that a file waits for nobody any more. mu is held.
func (o *outbox) arrived(p string) {
	if w, some := o.said[p]; some {
		if w.waits || w.open && !w.began.IsZero() {
			o.tell("%s is on SharePoint now", p)
			o.trouble(Trouble{Path: p, Sent: true})
			w.open = false
		}
		w.began, w.waits = time.Time{}, false
		o.said[p] = w
	}
}

// beside is called when a program has made a file at p. The one that Office and LibreOffice put beside a document says that somebody here
// begins to work on that, and is early enough to hear that somebody else does so already.
func (o *outbox) beside(p string) {
	remote, can := o.remote.(Holding)
	lock, dir, name := p, parent(p), path.Base(p)
	if !can || !besides(name) {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), asking)
	defer stop()
	// Nobody sees this listing. With List all that is new in the folder would count as seen, and programs could write over it.
	all, _, err := o.drive.shown(ctx, dir, recent)
	if err != nil {
		return
	}
	of := documentIn(name, all)
	if of == "" {
		return
	}
	p = path.Join(dir, of)
	o.mind(ctx, lock, p, all[slices.IndexFunc(all, func(e Entry) bool { return e.Name == of })])
	o.mu.Lock()
	again := time.Since(o.said[p].at) < saidFor
	o.mu.Unlock()
	if again {
		return
	}
	by, err := remote.Holder(ctx, p)
	if err != nil || by.Me || by.Name == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if time.Since(o.said[p].at) < saidFor {
		return
	}
	w := o.said[p]
	w.at, w.open = time.Now(), true
	o.say(p, w)
	o.tell("%s: %v, and somebody here opens it too", p, openBy{by})
	o.trouble(Trouble{Path: p, By: by.Name})
}

// documentIn returns the document in a folder that such a file belongs to, or "" when nobody knows.
func documentIn(beside string, all []Entry) string {
	var of []string
	for _, e := range all {
		// The one beside it is in that folder too, and only two letters are before the rest of its name.
		if e.Folder || besides(e.Name) || !documentOf(beside, e.Name) {
			continue
		}
		if whole(beside, e.Name) {
			return e.Name
		}
		of = append(of, e.Name)
	}
	if len(of) != 1 {
		// Word leaves out two letters of the name, and with two such documents it can be either.
		return ""
	}
	return of[0]
}

// whole says whether such a file has all of the name of a document in its own.
func whole(beside, document string) bool {
	if of, is := strings.CutPrefix(beside, ".~lock."); is {
		return strings.EqualFold(strings.TrimSuffix(of, "#"), document)
	}
	return strings.EqualFold(strings.TrimPrefix(beside, "~$"), document)
}

// besides says whether a file has a name that a program gives to the one beside a document that is open.
func besides(name string) bool {
	return strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".~lock.") && strings.HasSuffix(name, "#")
}

// ofWord are the ends of the names of documents that Word opens.
var ofWord = []string{".doc", ".docx", ".docm", ".dot", ".dotx", ".dotm", ".rtf", ".odt"}

// documentOf says whether a file with such a name belongs to a document. Excel and PowerPoint write ~$ before the name. Word does so with
// short names, and with longer ones it takes the place of the first letter or of two.
func documentOf(beside, document string) bool {
	if whole(beside, document) {
		return true
	}
	of, office := strings.CutPrefix(beside, "~$")
	letters := []rune(document)
	if !office || len(letters) < 3 || !slices.Contains(ofWord, strings.ToLower(path.Ext(document))) {
		return false
	}
	return strings.EqualFold(of, string(letters[1:])) || strings.EqualFold(of, string(letters[2:]))
}
