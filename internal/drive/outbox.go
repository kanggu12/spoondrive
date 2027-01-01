package drive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// What can go wrong with a change.
var (
	// ErrClosed means that a place is there for reading only.
	ErrClosed = errors.New("this folder is not open for changes")
	// ErrConflict means that something else is there now than what the change began with.
	ErrConflict = errors.New("somebody else changed it")
	ErrLocked   = errors.New("somebody else has it open")
	ErrFull     = errors.New("there is no room left for it on SharePoint")
	ErrRefused  = errors.New("SharePoint does not take it")
	ErrExists   = errors.New("it is there already")
	ErrNotEmpty = errors.New("the folder is not empty")
	ErrName     = errors.New("SharePoint does not take this name")
	ErrLong     = errors.New("the name is too long for SharePoint")
	// ErrNotOut comes with ErrOffline when nothing of a file has left this computer. Otherwise the server may have all of it.
	ErrNotOut = errors.New("it did not go out")
	// ErrUnsure means that a request to delete or move something went out, and nobody knows what became of it. All other errors
	// say that nothing happened.
	ErrUnsure = errors.New("the server did not say whether it was done")
	// ErrBraked means that so much was deleted that nothing is until a person turns it on again.
	ErrBraked = errors.New("too many files were deleted")
	// ErrStays is about what the server has already.
	ErrStays = errors.New("what is on SharePoint cannot be renamed or deleted here")
)

// Taker is a remote that takes changes as well.
type Taker interface {
	Remote
	// Allow says in which folders something may be changed.
	Allow(folders []string)
	// Fits says whether the remote takes a path, and why not.
	Fits(p string) error
	Stat(ctx context.Context, p string) (Entry, error)
	// Put sends a file and returns its new ETag. base is the ETag of the version that it takes the place of, or "" for a file
	// that must not be there yet. With another one there it fails with ErrConflict and changes nothing.
	Put(ctx context.Context, file string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error)
	// MakeFolder fails with ErrExists when it is there, and with ErrNotFound when the one that it goes into is not.
	MakeFolder(ctx context.Context, p string) error
}

// Unheard is the error of a request that nobody answered, and says the same as the one inside. At are the moments at which all of it was
// out, one for each try, by the clock of this computer. The server can have done what it says right after one of them.
type Unheard struct {
	error
	At []time.Time
}

func (e *Unheard) Unwrap() error { return e.error }

// Unanswered makes one.
func Unanswered(err error, at []time.Time) error {
	if err == nil || len(at) == 0 {
		return err
	}
	return &Unheard{err, at}
}

// Part is how far a large file has got. It outlives the program, so that the rest can follow later.
type Part struct {
	ID   string `json:",omitempty"`
	Sent int64  `json:",omitempty"`
	// Tag is the version whose place it takes.
	Tag string `json:",omitempty"`
}

// Inside says whether a path is below one of these folders. The folder itself is not, and "" stands for the whole library.
func Inside(folders []string, p string) bool {
	if p == "" || path.Clean("/"+p) != "/"+p {
		return false
	}
	return slices.ContainsFunc(folders, func(f string) bool { return f == "" || strings.HasPrefix(p, f+"/") })
}

const (
	// quiet is how long nobody may have touched a closed file before it goes out. Programs save in several steps.
	quiet = 2 * time.Second
	// naming is how long a new file without contents, or a new folder with nothing in it, stays here. File managers make them
	// with a name of their own, and a person types another one then.
	naming = 30 * time.Second
	// held is how long nobody may have written to a file that a program keeps open, and heldNew the same for one that is not on
	// the server yet: it may get another name at its end.
	held    = time.Minute
	heldNew = 5 * time.Minute
	// mine is how long a file is shown as it was written here after it went out and was closed. The server gives it another
	// time, and to documents another size, and editors would say that somebody changed it. For large ones, which no editor
	// has, it is mineLarge, since they take their room on this disk for so long.
	mine, mineLarge = 10 * time.Minute, time.Minute
	large           = 64 << 20
	// aside is how long a file may be out of the way while a program puts a new one in its place.
	aside = time.Minute
	// stays is how long a file may have a name like those of Excel until it is one of a person.
	stays = 10 * time.Minute
	// sendingAtOnce is how many files are on their way at the same time.
	sendingAtOnce = 3
	// soonest and latest are how long after a failure the next try is, and stubborn how long after a refusal.
	soonest, latest, stubborn = 5 * time.Second, time.Minute, 10 * time.Minute
	// occupied is how long after a try a file is tried again that somebody else has open.
	occupied = 30 * time.Second
	// mostAgain is how often a file follows at once after something was in its way. More than a few times mean that the answers of
	// the server do not fit together, and all of the file goes there each time.
	mostAgain = 10
)

// scratch says whether a file with this name is only for the program that made it. It stays on this computer.
func scratch(name string) bool {
	low := strings.ToLower(name)
	if doubtful(name) {
		return true
	}
	for _, start := range []string{"~$", ".~lock.", "._", ".#", ".trash-", ".goutputstream-", ".fuse_hidden", ".nfs", "~wr"} {
		if strings.HasPrefix(low, start) {
			return true
		}
	}
	for _, end := range []string{".tmp", "~", ".crdownload", ".part", ".partial", ".download", ".kate-swp"} {
		if strings.HasSuffix(low, end) {
			return true
		}
	}
	switch low {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true
	}
	// vim: .plan.txt.swp, and .swo and so on when there is one.
	if at := strings.LastIndexByte(low, '.'); at > 0 && low[0] == '.' && len(low)-at == 4 && low[at+1:at+3] == "sw" {
		return true
	}
	// Emacs: #plan.txt#
	return len(name) > 2 && name[0] == '#' && name[len(name)-1] == '#'
}

// ForPrograms says whether a program gives a file this name for itself, and not for a person.
func ForPrograms(name string) bool { return scratch(name) }

// doubtful says whether a name can be one that Excel gives a file while it saves: eight digits, some of which can be letters, and
// nothing else. People have such names too. Excel is done with its file in a moment, so one that stays is theirs, and one with
// a date is at once.
func doubtful(name string) bool {
	if len(name) != 8 || strings.Trim(name, "0123456789ABCDEF") != "" {
		return false
	}
	date, err := time.Parse("20060102", name)
	return err != nil || date.Year() < 1900 || date.Year() > 2099
}

// target is the place on the server that a file goes to. Files that take each other's place here share one.
type target struct {
	mu sync.Mutex
	// tag is the version there as far as is known, or "" while nothing is there.
	tag string
	// of is the sum of what is in that version, or "" when nobody has looked.
	of string
	// was is that version as a listing had it, while nothing went there yet.
	was Entry
	// blind is whether that goes for a program that has read none.
	blind bool
	// tried are the sums of what went out since then without an answer. The server may have one of them, and then it did not
	// take those after it.
	tried []string
	// unheard are the moments at which all of one of them was out and no answer followed.
	unheard []time.Time
	// back is what a program deleted there before it wrote this, or nil.
	back *recall
	// empty is whether that version is only the empty file that takes the name for a large one.
	empty bool
	// after is the version that the program had read which wrote a new file there, when nothing was there any more, and afterOf the sum of
	// what was in it. Somebody else can have given that one another name.
	after   Entry
	afterOf string
	// The lock of the outbox guards these.
	//
	// busy is whether something is on its way there. One goes out after the other.
	busy bool
	// made are the programs whose copy it is, for one beside a file that somebody else changed, and mixed is whether others have
	// written to it since, or somebody opened the copy itself to do so.
	made  []int
	mixed bool
	// copied is whether it is such a copy.
	copied bool
}

func (t *target) now() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tag
}

func (t *target) contents() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.of
}

func (t *target) set(tag, of string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tag, t.of, t.was, t.tried, t.unheard, t.empty, t.after, t.afterOf = tag, of, Entry{}, nil, nil, false, Entry{}, ""
}

// follows returns the version that a new file may be the next one of, wherever that is now.
func (t *target) follows() (Entry, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.after, t.afterOf
}

// named is set for the empty file that takes the name for a large one. Nothing of that has arrived with it.
func (t *target) named(tag string) {
	t.set(tag, "")
	t.mu.Lock()
	defer t.mu.Unlock()
	t.empty = true
}

// arrived says whether a version is there that has something in it.
func (t *target) arrived() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tag != "" && !t.empty
}

// renamed notes that the version there has another tag, and nothing else about it is new.
func (t *target) renamed(e Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tag, t.was, t.tried, t.unheard = e.ETag, e, nil, nil
}

// unanswered are the sums of what may be on the server too.
func (t *target) unanswered() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.tried)
}

// lost notes when something went out that nobody answered, if the error of a request says so. news is whether the disk should know that:
// once a file is given up, it makes no difference any more.
func (t *target) lost(err error) (news bool) {
	var one *Unheard
	if !errors.As(err, &one) || len(one.At) == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	news = t.tag == "" && (len(t.unheard) == 0 || t.unheard[len(t.unheard)-1].Sub(t.unheard[0]) <= giveUp)
	// The first ones say how long this has been going on, and so they stay.
	t.unheard = append(t.unheard, one.At[:min(len(one.At), max(0, mostTried-len(t.unheard)))]...)
	return news
}

// silences are the moments that lost has noted.
func (t *target) silences() []time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.unheard)
}

// try notes that a file with these contents is about to go out, and says whether that is new. Without a sum, the version is as
// one of somebody else, and both are kept.
func (t *target) try(of string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if of == "" || slices.Contains(t.tried, of) {
		return false
	}
	if t.tried = append(t.tried, of); len(t.tried) > mostTried {
		t.tried = t.tried[1:]
	}
	return true
}

// failed notes that the server did not take what try was about.
func (t *target) failed(of string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tried = slices.DeleteFunc(t.tried, func(one string) bool { return one == of })
}

// before is the version there as a listing had it, or nothing when there is a sum of it.
func (t *target) before() Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of != "" {
		return Entry{}
	}
	return t.was
}

// mostTried is how many versions without an answer are remembered. Each takes some 80 bytes of the record.
const mostTried = 100

// folderTag is the tag of a folder that is there.
const folderTag = "folder"

// draft is a file or a folder as it is here, and not yet or not quite so on the server.
//
// It has three locks, which are taken in this order: io for what takes as long as the disk does, that of the outbox, and mu,
// under which nothing waits. So nobody who looks at a folder ever waits for the disk.
type draft struct {
	out    *outbox
	folder bool
	// key is the name of its record on the disk. begun is whether there is only a quick note of it, or also one, that a power
	// cut may take away: nobody has heard yet that the file is saved. io guards that.
	key   string
	begun bool
	// written is what that record says.
	written []byte
	// gone counts the bytes that are on their way.
	gone atomic.Int64
	// going is whether it is being sent, also to a place that it had before. It does not go to another one until that is over: two
	// would read the same file, and the first to end would let programs write to it. The lock of the outbox guards it.
	going bool

	// These change under the lock of the outbox and mu together, and either is enough to read them.
	//
	// path is where it is in the library, and to is where it goes, or nil for one that stays here.
	path string
	to   *target
	made time.Time
	// number is the inode number. A file that was on the server has that of the version there, so that all who have it open are
	// at the same one, and ofServer says so.
	number   uint64
	ofServer bool
	// whose is the file on the server that has this number.
	whose string
	// dead is whether nobody can get at it any more. It leaves nothing on the disk then.
	dead bool
	// closed is whether its folder was closed, and what was in it went elsewhere.
	closed bool
	// origin is the path under which something was saved that the server does not have, after a program gave it a name for itself.
	origin string
	// inside are the numbers of the folders above that have one, the nearest first. When the drive starts again nobody has listed those folders,
	// and they can have another name by then, or not be there any more. insideFor is when a program had written to it last by then.
	inside    []numbered
	insideFor time.Time

	// The lock of the outbox guards these.
	//
	// brought is whether it came to its path from a folder that somebody else has moved.
	brought bool
	// was is where a file went before a program put it out of the way.
	was *target
	// home is the path that it gets back when the program is done, because the new version went elsewhere.
	home string
	// over are the drafts whose place it took. They are on the disk until it is there itself.
	over []*draft
	// here is whether it can be found under its path, and pledged whether a file that was deleted waits for what becomes of this one.
	here, pledged bool
	// users are the open files, and programs those that have read it or, if that is true, written it.
	users int
	// hands is how many of them can write to it.
	hands    int
	programs map[int]bool
	// when is when each of these programs did that last.
	when map[int]time.Time
	// wrote is when a program has written something in it last. One that only reads it changes nothing in that.
	wrote time.Time
	// beside is whether it went beside the file that it was to be. That stays so when another one has taken its place there.
	beside bool
	// left is when the last of them was closed.
	left time.Time
	// remade is whether it is a folder that is made again only because something belongs into it.
	remade bool
	// since is when the server got the version before this one, or when the first one was made here if it has none yet. It is zero if this
	// is that one.
	since time.Time
	// next is when to try again after fails failures in a row, and why what the last one was. again is how often in a row the way
	// seemed to be free after all. refused is whether it is one that time does not mend, and turned when that was said last.
	next    time.Time
	fails   int
	again   int
	why     error
	refused bool
	turned  time.Time
	// silent is since when there was no answer to it, alone how often in a row everything else got one at that time, and missed whether
	// that has not been looked at since the last try. stopped is when that was, once only this one gets none.
	silent  time.Time
	alone   int
	missed  bool
	stopped time.Time
	// urgent is set for a folder once something is in it, and rush while somebody waits for a draft to be on the server.
	urgent, rush atomic.Bool
	// calm is how many programs wait for the end of what is on its way. Each of them counts for itself, and takes nothing away from rush.
	calm atomic.Int32

	// io guards what it has in it: from is the version on the server whose contents it still has, and otherwise they are in
	// the file id. data is that file while somebody uses it. part is how far they are on their way to the place partTo, and says
	// nothing about any other. from changes under mu too.
	io     sync.RWMutex
	from   *File
	id     string
	data   *os.File
	part   Part
	partTo *target
	// untold is whether the disk still says that it is whole while somebody writes to it. summed is the sum of its contents, as
	// far as somebody looked.
	untold bool
	summed summed
	// sends is the file that is being sent, or "". spare is what was saved before, as long as a program writes over it.
	sends string
	spare *spare

	// mu guards the rest.
	mu   sync.Mutex
	size int64
	// modified is the time that programs see, and touched when something was written last. writes counts how often.
	modified, touched time.Time
	writes            int
	// ready is whether the contents are whole: whoever wrote them closed the file, or asked for them to be on the disk.
	ready bool
	// settled is whether the server has all of it, and settledAt since when.
	settled   bool
	settledAt time.Time
	// sealed is whether the file id is being sent. Nobody writes to it then.
	sealed bool
	// broken is why not all that a program wrote is here. A file with a hole does not go to the server.
	broken error
}

// spare is a version that a program has saved, and that the server does not have. While a program writes the next one over it, that goes
// into another file, and the record is about this one until the next one is whole: whatever ends in between, one of them is there. It stays
// until the program is done, since a shell can have closed the file after the first of its commands.
type spare struct {
	id                string
	size              int64
	modified, touched time.Time
	// over are the sums of newer versions that went out while this one was kept. The server may have one of them, and this one must not
	// take its place.
	over []string
}

// summed is the sum of what was in a file after so many writes.
type summed struct {
	id     string
	writes int
	of     string
}

// numbered is a folder with its number, and the path at which it is as far as anybody knows.
type numbered struct {
	Of string
	ID string
}

// record is a draft on the disk.
type record struct {
	Path   string
	Folder bool     `json:",omitempty"`
	Tag    string   `json:",omitempty"`
	Of     string   `json:",omitempty"`
	Tried  []string `json:",omitempty"`
	// Unheard are the moments at which that went out.
	Unheard []time.Time `json:",omitempty"`
	Blind   bool        `json:",omitempty"`
	Was     *version    `json:",omitempty"`
	// After is the version that a new file follows, and AfterOf the sum of what was in that.
	After   *version `json:",omitempty"`
	AfterOf string   `json:",omitempty"`
	Origin  string   `json:",omitempty"`
	// Inside are the numbers of the folders above, the nearest first.
	Inside []numbered `json:",omitempty"`
	Data   string     `json:",omitempty"`
	// Half is what there is of the next version, which a program is writing. All else is about the one before it.
	Half string `json:",omitempty"`
	// Before is the version before a whole one, as long as the program that wrote this has the file open.
	Before *past `json:",omitempty"`
	// next is set for a record that was made out of one of these two, and past if it was the second.
	next, past bool
	Size       int64
	Modified   time.Time
	Made       time.Time
	Touched    time.Time
	Ready      bool
	Part       Part
	Back       *recall `json:",omitempty"`
}

// past is a version that another one takes the place of.
type past struct {
	Data              string
	Modified, Touched time.Time
}

// version is what a listing said of the version that a file began with, as long as nobody has looked into that.
type version struct {
	Size     int64
	Modified time.Time
	// ETag is only there when nothing else in the record says it.
	ETag string `json:",omitempty"`
}

// starting is somebody who fetches a file to change it.
type starting struct {
	path string
	done chan struct{}
}

// absent is a file on the server that a program put out of the way here.
type absent struct {
	to *target
	at time.Time
	// d is what it is here now, under its other name.
	d *draft
	// there is the version on the server, or nothing if something from here goes there.
	there Entry
	// back is whether the file itself has its place again, and no new version.
	back bool
	// verdict is set when the program did not move it, but deleted it.
	verdict *verdict
	// backup is whether it has the name of a backup now, which people give files too, and grip keeps the new version from going out
	// until this one is here.
	backup bool
	grip   *grip
}

// outbox has the changes of a library that the server does not have yet. They are on the disk before a program hears that
// they are saved, and leave it when the server has them.
type outbox struct {
	drive  *Drive
	remote Taker
	// remover is the same when it can delete and move, or nil.
	remover Remover
	dir     string
	// tell writes a line into the log.
	tell func(format string, args ...any)
	// sync has the disk take what is in a file. Tests make it slow.
	sync func(f *os.File) error

	mu sync.Mutex
	// said is what a person has heard of files that somebody else has open.
	said map[string]told
	// open are the folders in which something may be changed, and deleting those in which that is also deleting and moving.
	open, deleting []string
	// in finds the drafts by their folder and their name.
	in map[string]map[string]*draft
	// numbers finds the files among them by their number, for those who opened one before it was changed.
	numbers map[uint64]*draft
	// loose are the drafts that programs have open and that no name leads to any more, as when somebody else saved the file.
	loose map[*draft]bool
	// files are the files that are open and not changed yet, by their number.
	files map[uint64]map[*File]bool
	// runs says whether a process has not ended yet.
	runs func(int) bool
	// views are the versions that programs here have seen, by the path of the file.
	views map[string][]*view
	// swept is when it was last looked for files that programs have left behind.
	swept time.Time
	// lost are the folders that were not there at that time.
	lost map[string]bool
	// tidied is when all of them were gone through last.
	tidied time.Time
	// probing is whether somebody finds out if the server has an answer to anything. wentOut is when the last file did.
	probing bool
	wentOut time.Time
	aways   map[string]*absent
	// starting are the files that are being fetched to be changed.
	starting map[uint64]*starting
	// holds are the places to which nothing goes for now, and tombs has what was deleted or moved from here.
	holds []*grip
	tombs map[string]tomb
	// fromUs has what went to the server from here, so that nobody takes it for what somebody else saved.
	fromUs map[string]ours
	// minds are the documents that somebody has open here.
	minds []*minded
	// ways are the old paths that programs still have of what somebody else has moved or deleted, and onWays is how many there are.
	ways   []*way
	waysAt time.Time
	onWays atomic.Int32
	// shut are the documents that programs have closed, with the numbers of those.
	shut map[string]map[int]bool
	// offs is when a person heard last that nothing can be deleted in a folder.
	offs map[string]time.Time
	// voyages are the moves whose end is not known yet.
	voyages map[*voyage]bool
	// ghosts are the files that went away here before anybody knew whether the server has them.
	ghosts map[string]*ghost
	// thrown has what programs have just deleted.
	thrown map[string]thrown
	// busy counts what is on its way, and moved is closed whenever something was sent or failed.
	busy  int
	moved chan struct{}
	// lately is closed whenever a person has opened or closed a folder, or has the drive send what waits, and regaining has what somebody looks for
	// since then.
	lately    chan struct{}
	regaining map[any]bool
	// grounds are the folders that are open for changes, by the numbers that they keep under any name. Whoever finds out something about them has
	// tracing, and takes it before mu.
	grounds map[string]*ground
	tracing sync.Mutex
	// toldAway has where such a folder is now of which a person has heard that nothing can be saved there. movedOff has what the server has said of one,
	// and when.
	toldAway map[string]string
	movedOff map[string]movedTo
	// namesakes are open folders whose name another one has got, while something waited that was saved in the one before.
	namesakes map[string]bool
	// behindOf are the folders that could not go along yet.
	behindOf map[string]laggard
	// found is when a folder was last seen to be the one in which something was saved, by its path and its number.
	found map[string]time.Time
	// seeking are the paths for which somebody asks at this moment which folder has them.
	seeking map[string]*question
	// full is whether something that somebody waits for has no place to go out, because others are on their way.
	full atomic.Bool
	// hurry counts those who want what is whole to go out at once.
	hurry int
	last  int

	// running is whether the sender is there, and wake calls it. Neither needs a lock.
	running atomic.Bool
	wake    chan struct{}
}

// computer is the name of this one, for the names of copies.
var computer = sync.OnceValue(func() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`"*:<>?/\|()`, r) || r < ' ' {
			return -1
		}
		return r
	}, name)
	if name = strings.TrimSpace(name); name == "" {
		return "this computer"
	}
	return name[:min(len(name), 40)]
})

// Trouble is a change that did not get to the server as it was made here.
type Trouble struct {
	// Path is the file in the library.
	Path string
	// Kept is the name of what was saved here, after somebody else changed the file too. It is empty for a file that is
	// still waiting, and Why then says what for.
	Kept, Why string
	// Stays is why a file was not deleted after all, when a program has heard that it was. With Move, the same for one that was moved,
	// and with Open too, nobody knows yet where it is.
	// With Unsure, nobody knows yet whether it was deleted.
	Stays              string
	Move, Open, Unsure bool
	// Off is set when a program wanted to delete or move something in the folder Path, which is open for saving only, and Braked when
	// so much was deleted that all of it was stopped.
	Off, Braked bool
	// Hole is whether only a part of the file is here. It goes out when somebody saves it once more, and not by itself.
	Hole bool
	// By is who has the file open on SharePoint, when somebody here begins to work on it too. Nothing has gone wrong then. With Saved, they have
	// saved it while it is open here, and with Kept it is who has changed the file too, as far as somebody has found that out.
	By    string
	Saved bool
	// To is where the file or the folder is now that somebody here works with, after somebody else has moved it. With Gone they have deleted it.
	To   string
	Gone bool
	// Closed is whether that is where nothing can be saved from here. What is saved goes to the old path then, as something new. With Stuck it
	// does not go out at all: it is the folder itself that is not there any more in which a person has allowed saving.
	Closed, Stuck bool
	// Opened is that folder where it is now, with Stuck and To. It can be a part of To.
	Opened string
	// Sent is set when a file has gone out of which a person has heard that it waits.
	Sent bool
}

// trouble hands on what a person should know about.
func (o *outbox) trouble(t Trouble) {
	if o.drive.Trouble != nil {
		o.drive.Trouble(t)
	}
}

// Allow opens folders for changes, and closes all others. dir is where the changes are kept until the server has them. Without
// folders the library is for reading only, and what was not sent yet stays where it is.
func (d *Drive) Allow(folders []string, dir string, tell func(format string, args ...any)) error {
	remote, can := d.remote.(Taker)
	if !can {
		return nil
	}
	remote.Allow(folders)
	o := d.out.Load()
	begins := o == nil
	if begins {
		// Also when nothing is open. An editor can have a file on the screen before somebody opens its folder, and saves it after that.
		o = &outbox{drive: d, remote: remote, dir: dir, tell: tell, sync: (*os.File).Sync, runs: d.runs, in: map[string]map[string]*draft{}, numbers: map[uint64]*draft{}, loose: map[*draft]bool{},
			files: map[uint64]map[*File]bool{}, views: map[string][]*view{}, aways: map[string]*absent{}, starting: map[uint64]*starting{}, tombs: map[string]tomb{}, shut: map[string]map[int]bool{}, fromUs: map[string]ours{}, thrown: map[string]thrown{}, voyages: map[*voyage]bool{}, ghosts: map[string]*ghost{}, offs: map[string]time.Time{}, wake: make(chan struct{}, 1), moved: make(chan struct{}), lately: make(chan struct{}), regaining: map[any]bool{}}
		o.remover, _ = remote.(Remover)
		if err := o.load(); err != nil {
			return err
		}
		o.readGrounds()
		o.readersBefore()
		o.mu.Lock()
		err := o.resume()
		o.mu.Unlock()
		if err != nil {
			return err
		}
		d.out.Store(o)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if begins || !slices.Equal(o.open, folders) {
		// Otherwise nothing has changed for what waits, and somebody would hear of the same refusal once more.
		was := o.movedOff
		o.open, o.movedOff = slices.Clone(folders), nil
		// Whoever has opened the place where it is now does not have to hear of that again, and neither does somebody who has closed or opened something
		// else. It begins anew for a folder that was closed.
		maps.DeleteFunc(o.toldAway, func(from, to string) bool {
			return !slices.ContainsFunc(folders, func(f string) bool { return below(from, f) || below(f, to) })
		})
		o.calledOff()
		if !begins {
			o.forgets()
			for f, g := range o.grounds {
				switch a, away := was[f]; {
				case g.apart != "" && o.opensAt(f, g.apart), away && o.opensAt(f, a.to) && strings.EqualFold(a.id, g.number()):
					// A person has opened the place where that one is. From now on the two are one, and somebody has to look once more to say so.
					g.doubt()
				case away && o.opensAt(f, a.to) && a.id != "" && g.now == f:
					// The name is that of another folder already, and once nothing waits in it that is from this one, somebody has to say so.
					o.isTaken(f)
				}
			}
		}
		o.surveys()
		o.again()
		o.regains()
		if len(folders) > 0 {
			for v := range o.voyages {
				o.watch(v)
			}
			if !begins {
				// At the start, nobody has said yet where something may be deleted.
				o.followAll()
			}
		}
		// What waits for something else has to look whether it still may.
		o.stir()
	}
	return nil
}

// again tries everything that waits once more, now. mu is held.
func (o *outbox) again() {
	for _, all := range o.in {
		for _, d := range all {
			if !d.echoes() {
				d.anew()
			}
		}
	}
	o.kick()
}

// Retry sends what waits without waiting for longer, as after a sign-in.
func (d *Drive) Retry() {
	if o := d.out.Load(); o != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		// Somebody can have given the folders other names while nobody here could ask.
		o.doubts()
		o.again()
		o.regains()
	}
}

// May says whether something may be changed at a path.
func (d *Drive) May(p string) bool {
	p = d.leadsFor(0, p)
	o := d.out.Load()
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return Inside(o.open, p)
}

// Holds says whether something may be changed in a folder, which can be one that is open itself.
func (d *Drive) Holds(p string) bool {
	p = d.leadsFor(0, p)
	o := d.out.Load()
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Contains(o.open, p) || slices.Contains(o.open, "") || Inside(o.open, p)
}

// Room says how much fits on this disk, where every change is first, and whether anything may be changed in this library.
func (d *Drive) Room() (free int64, may bool) {
	o := d.out.Load()
	if o == nil {
		return 0, false
	}
	o.mu.Lock()
	may = len(o.open) > 0
	o.mu.Unlock()
	if !may {
		return 0, false
	}
	// It is not there before the first change.
	for dir := o.dir; ; dir = filepath.Dir(dir) {
		free, err := system.Space(dir)
		if err == nil || dir == filepath.Dir(dir) {
			return max(free, 0), true
		}
	}
}

// may is May with the reason. mu is held.
func (o *outbox) may(p string) error {
	if !Inside(o.open, p) {
		return ErrClosed
	}
	return nil
}

// at returns what is found under a path, or nil. mu is held.
func (o *outbox) at(p string) *draft { return o.in[parent(p)][path.Base(p)] }

// put makes a draft be found under its path. mu is held.
func (o *outbox) put(d *draft) {
	above := parent(d.path)
	if o.in[above] == nil {
		o.in[above] = map[string]*draft{}
	}
	o.in[above][path.Base(d.path)], d.here = d, true
	o.newAt(d.path)
	delete(o.loose, d)
	if !d.folder {
		o.numbers[d.number] = d
	}
	// A folder that has something in it has its name.
	for up := o.at(above); up != nil; up = o.at(parent(up.path)) {
		up.urgent.Store(true)
	}
	o.kick()
}

// move gives a draft another path, and another place to go to. mu is held.
func (o *outbox) move(d *draft, p string, to *target) {
	o.take(d)
	d.mu.Lock()
	if d.ofServer {
		// Its number belongs to what is on the server under the old path, which can come to light again.
		d.number, d.ofServer = o.unused(p), false
	}
	d.path, d.to, d.touched = p, to, time.Now()
	d.mu.Unlock()
	d.anew()
	o.put(d)
}

// savedAt notes the path under which something was saved that the server does not have, or that there is no such thing any more. The
// lock of the outbox is held, and mu is not.
func (d *draft) savedAt(p string) {
	d.mu.Lock()
	d.origin = p
	d.mu.Unlock()
}

// rested says whether the server has all of it.
func (d *draft) rested() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settled
}

// asThere says whether nobody has written to it here, and its contents are those on the server.
func (d *draft) asThere() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.from != nil || d.settled && d.writes == 0
}

// first is since when a version of it waits here. The lock of the outbox is held.
func (d *draft) first() time.Time {
	if d.since.IsZero() {
		return d.made
	}
	return d.since
}

// anew forgets what went wrong until now. The lock of the outbox is held.
func (d *draft) anew() { d.next, d.fails, d.again, d.why, d.refused = time.Time{}, 0, 0, nil, false }

// take makes that it is not found there any more. Whoever has it open keeps it. mu is held.
func (o *outbox) take(d *draft) {
	above := parent(d.path)
	if o.in[above][path.Base(d.path)] == d {
		delete(o.in[above], path.Base(d.path))
		if len(o.in[above]) == 0 {
			delete(o.in, above)
		}
	}
	d.here = false
	if len(o.minds) > 0 && besides(path.Base(d.path)) {
		// The program has closed the document, or the file goes to another place with its folder. Whoever has this lock knows which.
		go func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.restMinds(false)
		}()
	}
	if d.users > 0 {
		o.loose[d] = true
	}
	if o.numbers[d.number] == d {
		delete(o.numbers, d.number)
	}
}

// bury ends a draft that is not to be found any more. Whoever has it open can use it until then. mu is held.
func (o *outbox) bury(d *draft) {
	d.mu.Lock()
	d.dead = true
	d.mu.Unlock()
	// The disk can be slow, and whoever holds this lock keeps everybody waiting.
	go d.clear(d.users == 0)
}

// drop takes a draft out for good. mu is held.
func (o *outbox) drop(d *draft) {
	o.take(d)
	d.mu.Lock()
	d.to = nil
	d.mu.Unlock()
	d.was = nil
	o.bury(d)
	o.stir()
}

// gives has a draft give its name to another one. It stays on the disk until that is written down: if this program ended in
// between, neither would be there. mu is held.
func (o *outbox) gives(old, to *draft) {
	o.take(old)
	old.mu.Lock()
	old.to, old.dead = nil, true
	old.mu.Unlock()
	old.was = nil
	to.over = append(to.over, old)
	if first := old.first(); first.Before(to.first()) {
		// It is the next version of the same file, and whoever waits for that one waits for this one now.
		to.since = first
	}
	for _, a := range o.aways {
		if a.verdict != nil && a.verdict.next == old {
			a.verdict.next = to
		}
	}
}

// took deletes the drafts whose place this one took.
func (d *draft) took() {
	d.out.mu.Lock()
	defer d.out.mu.Unlock()
	for _, old := range d.over {
		go old.clear(old.users == 0)
	}
	d.over = nil
}

// file is where something of the outbox is on the disk.
func (o *outbox) file(name string) string { return filepath.Join(o.dir, name) }

// clear deletes the record of a draft, and with all also what is in it. What is being sent goes when that is over.
func (d *draft) clear(all bool) {
	d.took()
	d.io.Lock()
	defer d.io.Unlock()
	d.erase()
	d.mu.Lock()
	sealed := d.sealed
	d.mu.Unlock()
	if all && !sealed {
		d.empty()
	}
}

// erase deletes the record. io is held.
func (d *draft) erase() {
	d.written = nil
	_ = system.Remove(d.out.file(d.key))
	d.finished()
	// Without the record nobody would find it.
	d.spent()
}

// quick is the name of the note for a file that somebody has only begun to write.
func quick(key string) string { return strings.TrimSuffix(key, ".json") + ".begun" }

// finished deletes the quick note, which means nothing beside the record. io is held.
func (d *draft) finished() {
	if d.begun {
		d.begun = false
		_ = system.Remove(d.out.file(quick(d.key)))
	}
}

// spent deletes the version before this one, when it is of no use any more. io is held.
func (d *draft) spent() {
	d.mu.Lock()
	old := d.spare
	d.spare = nil
	d.mu.Unlock()
	if old != nil && old.id != d.sends {
		// Whoever sends it deletes it after that.
		_ = system.Remove(d.out.file(old.id))
	}
}

// empty deletes the contents. io is held.
func (d *draft) empty() {
	d.spent()
	d.shut()
	if d.id != "" {
		_ = system.Remove(d.out.file(d.id))
		d.id = ""
	}
}

// shut closes the file with the contents, since a program can put thousands of them here. io is held.
func (d *draft) shut() {
	if d.data != nil {
		d.data.Close()
		d.data = nil
	}
}

// opened makes sure that the file with the contents is open. io is held.
func (d *draft) opened() (err error) {
	switch {
	case d.data != nil:
		return nil
	case d.id == "":
		// It was let go since somebody looked at it. An empty file would be a lie.
		return ErrChanged
	}
	d.data, err = os.OpenFile(d.out.file(d.id), os.O_RDWR, 0)
	return err
}

// record is what the disk has to know about a draft, or nothing for one that goes when the program ends, or that the server has. With a
// record of that one, as after it got another name, the next start would send it once more. io is held.
func (d *draft) record() (r record, needed bool) {
	d.mu.Lock()
	ready := d.ready
	d.mu.Unlock()
	return d.recordAs(ready)
}

// recordAs is record for the moment at which the contents are whole, or are not.
func (d *draft) recordAs(ready bool) (r record, needed bool) {
	d.mu.Lock()
	in := parent(d.path)
	was, again := slices.Clone(d.inside), !d.touched.Equal(d.insideFor)
	d.mu.Unlock()
	var above []string
	for of := in; of != ""; of = parent(of) {
		above = append(above, of)
	}
	known := map[string]string{}
	// From the uppermost one down.
	for _, of := range slices.Backward(above) {
		i := slices.IndexFunc(was, func(n numbered) bool { return n.Of == of })
		switch up := parent(of); {
		case i >= 0 && !again:
			// It counts too when another one has the name by now, and no program has written to this since.
			known[of] = was[i].ID
		case again || len(was) == 0 || up == "":
			if known[of] = d.out.drive.numberBefore(of); known[of] == "" && i >= 0 {
				// Nobody can list one that is gone, and what was known of it before still counts.
				known[of] = was[i].ID
			}
		default:
			// It had none when this was saved, because it was made here. Somebody can have listed the one of another folder at this path since. Only the
			// listing of the very folder above it says which one this is in, and both numbers are from one answer there.
			known[of] = d.out.drive.numberIn(of, known[up])
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if in == parent(d.path) && slices.Equal(d.inside, was) {
		d.inside, d.insideFor = nil, d.touched
		for _, of := range above {
			if known[of] != "" {
				d.inside = append(d.inside, numbered{of, known[of]})
			}
		}
	}
	r = record{Path: d.path, Folder: d.folder, Data: d.id, Size: d.size, Modified: d.modified, Made: d.made, Touched: d.touched, Ready: ready || d.folder}
	switch old := d.spare; {
	case old == nil:
	case ready:
		r.Before = &past{old.id, old.modified, old.touched}
	default:
		r.Data, r.Half, r.Size, r.Modified, r.Touched, r.Ready = old.id, d.id, old.size, old.modified, old.touched, true
	}
	if d.partTo == d.to {
		r.Part = d.part
	}
	if d.to != nil {
		r.Tag, r.Of, r.Tried, r.Unheard, r.Blind = d.to.now(), d.to.contents(), d.to.unanswered(), d.to.silences(), d.to.blind
		if was := d.to.before(); was.ETag != "" && was.ETag == r.Tag {
			r.Was = &version{was.Size, was.Modified, ""}
		}
		if after, of := d.to.follows(); after.ETag != "" {
			r.After, r.AfterOf = &version{after.Size, after.Modified, after.ETag}, of
		}
		if old := d.spare; old != nil && r.Data == old.id {
			// If one of these is there after a crash, both are kept, as when somebody else had saved it.
			r.Tried = slices.DeleteFunc(r.Tried, func(of string) bool { return slices.Contains(old.over, of) })
		}
		r.Back = d.to.recalls()
	}
	r.Origin = d.origin
	r.Inside = slices.DeleteFunc(slices.Clone(d.inside), func(n numbered) bool { return !below(n.Of, in) })
	// One with a name that a program gave it for itself is only here under that, although the server had it under the one before.
	return r, !d.dead && d.from == nil && !(d.settled && (d.to != nil || d.folder))
}

// begin notes that somebody has begun to write a file, so that what there is of it is not lost when this program ends in the
// middle. It costs no time: the disk is asked only once the file is whole. io is held.
func (d *draft) begin() error {
	r, needed := d.record()
	if !needed {
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	d.begun = true
	return place.Jot(d.out.file(quick(d.key)), data)
}

// note writes down what a draft is, and returns when neither a crash nor a power cut takes that away. io is held.
func (d *draft) note() error {
	r, needed := d.record()
	if !needed {
		if d.written != nil {
			// It has the name back under which the server has it.
			d.erase()
		}
		d.took()
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if !d.begun && bytes.Equal(data, d.written) {
		// The disk has it. A file can wait for days, and is tried every minute.
		d.took()
		return nil
	}
	p, err := place.Prepare(d.out.file(d.key), data)
	if err != nil {
		return err
	}
	return d.noted(p, data)
}

// noted puts a record in its place that is on the disk already. io is held.
func (d *draft) noted(p *place.Pending, data []byte) error {
	d.written = nil
	if err := p.Commit(); err != nil {
		return err
	}
	if err := system.Settle(d.out.file(d.key)); err != nil {
		return err
	}
	d.written = data
	d.finished()
	d.took()
	d.mu.Lock()
	dead := d.dead
	d.mu.Unlock()
	if dead {
		d.erase()
	}
	return nil
}

// fresh makes a file for contents.
func (o *outbox) fresh() (*os.File, string, error) {
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return nil, "", err
	}
	f, err := os.CreateTemp(o.dir, "*.data")
	if err != nil {
		return nil, "", err
	}
	return f, filepath.Base(f.Name()), nil
}

// newDraft makes one that nobody finds yet. mu is held.
func (o *outbox) newDraft(p string) *draft {
	now := time.Now()
	number := o.unused(p)
	return &draft{out: o, key: fmt.Sprintf("%016x.json", number), path: p, number: number, made: now, modified: now, touched: now}
}

// unused makes a number that nothing has. mu is held.
func (o *outbox) unused(p string) uint64 {
	o.last++
	return Number("new", o.drive.blocks.id, p, time.Now().String(), strconv.Itoa(o.last))
}

// load takes up what the last run left.
func (o *outbox) load() error {
	records, contents, bad, err := recorded(o.dir)
	if err != nil {
		return err
	}
	for _, key := range bad {
		o.tell("%s is damaged. It describes a file that is not on SharePoint yet", o.file(key))
	}
	_ = place.Sweep(o.dir)
	var useless []string
	var changed []*draft
	defer func() {
		// What there is of a next version gets a record of its own before that of the one before it forgets about it.
		for _, d := range slices.Backward(changed) {
			d.io.Lock()
			if err := d.note(); err != nil {
				// The disk may be full. What it says leads to the same the next time, and what is there can go out until then.
				o.tell("%s could not be written down again: %v", d.entry().Name, err)
			}
			d.io.Unlock()
		}
		// Without the lock: on Windows this waits for whoever has such a file open.
		for _, name := range useless {
			_ = system.Remove(o.file(name))
		}
	}()
	o.mu.Lock()
	defer o.mu.Unlock()
	// The one that was touched last comes first and keeps its name, if the program ended while one took the place of another.
	kept := map[string]bool{}
	for _, key := range slices.SortedFunc(maps.Keys(records), func(a, b string) int {
		return cmp.Or(records[b].Touched.Compare(records[a].Touched), strings.Compare(a, b))
	}) {
		d, anew, err := o.revive(key, records[key])
		if err != nil {
			return err
		}
		if d == nil {
			useless = append(useless, key)
			continue
		}
		kept[d.id] = true
		if o.put(d); anew {
			changed = append(changed, d)
		}
	}
	// Contents without a record are on the server, or nobody ever finished them. But a damaged record may have been about any of them,
	// and Rescue brings them to a person at the next start.
	for _, name := range contents {
		if !kept[name] && len(bad) == 0 {
			useless = append(useless, name)
		}
	}
	return nil
}

// damaged is the ending that a record gets which nobody can read. It stays for a person to look at, and nothing here takes it up again.
const damaged = ".damaged"

// recorded reads the records in the folder of an outbox, and returns them by the names of their files. contents are the names of
// all other files, and most of them belong to a record. bad are the records that say nothing. The others are as good as ever.
func recorded(dir string) (records map[string]record, contents, bad []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	records = map[string]record{}
	for _, e := range entries {
		begun := strings.HasSuffix(e.Name(), ".begun")
		if strings.HasSuffix(e.Name(), ".data") {
			contents = append(contents, e.Name())
		}
		if !begun && !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		at := filepath.Join(dir, e.Name())
		data, err := system.ReadFile(at)
		var r record
		if err == nil {
			err = json.Unmarshal(data, &r)
		}
		if full := strings.TrimSuffix(e.Name(), ".begun") + ".json"; begun {
			// Next to a record it says nothing, and after a power cut there may be nothing in it.
			if _, has := slices.BinarySearchFunc(entries, full, func(e os.DirEntry, name string) int { return strings.Compare(e.Name(), name) }); has || err != nil || r.Path == "" {
				contents = append(contents, e.Name())
				continue
			}
		}
		if err != nil || r.Path == "" {
			// It is written in one step, so this is a fault of the disk.
			bad = append(bad, e.Name())
			continue
		}
		records[e.Name()] = r
	}
	named := map[string]bool{}
	for _, r := range records {
		named[r.Data] = true
	}
	for _, key := range slices.Collect(maps.Keys(records)) {
		r := records[key]
		was := r.Before
		r.Before = nil
		switch {
		case r.Half != "" && !named[r.Half]:
			// It is there under a name of its own, next to the version before it. That one comes first, for being touched later.
			r.Data, r.Half, r.Touched, r.next = r.Half, "", r.Touched.Add(-1), true
		case was != nil && !named[was.Data]:
			// Nobody knows whether the program was done with the new one, so both are there.
			if r.Touched = r.Touched.Add(-1); was.Touched.Before(r.Touched) {
				r.Touched = was.Touched
			}
			r.Data, r.Modified, r.next, r.past = was.Data, was.Modified, true, true
		default:
			// The last run can have ended after it had written down what there is of it.
			continue
		}
		r.Ready, r.Part, r.Back = false, Part{}, nil
		if i, err := os.Stat(filepath.Join(dir, r.Data)); err == nil && i.Size() > 0 {
			r.Size = i.Size()
			records[strings.TrimSuffix(r.Data, ".data")+".json"] = r
		}
	}
	return records, contents, bad, nil
}

// revive makes a draft out of its record, or returns nil when there is no use in it. changed is whether the record is not right
// for it any more. mu is held.
func (o *outbox) revive(key string, r record) (d *draft, changed bool, err error) {
	name := path.Base(r.Path)
	if low := strings.ToLower(name); strings.HasPrefix(low, "~$") || strings.HasPrefix(low, ".~lock.") {
		// It says that a program has a file open, and that program is gone.
		return nil, false, nil
	}
	d = o.newDraft(r.Path)
	d.key, d.folder, d.id, d.part = strings.TrimSuffix(key, ".begun"), r.Folder, r.Data, r.Part
	if d.key != key {
		d.key, d.begun = d.key+".json", true
	}
	d.made, d.modified, d.touched, d.size, d.ready, d.origin = r.Made, r.Modified, r.Touched, r.Size, r.Ready, r.Origin
	for _, at := range []*time.Time{&d.made, &d.touched} {
		// The clock may have been wrong, and this would wait until it is that late.
		if now := time.Now(); at.After(now) {
			*at = now
		}
	}
	d.inside, d.insideFor = r.Inside, d.touched
	changed = d.begun || r.Half != "" || r.Before != nil
	if r.Tag == "" {
		// An empty file has taken the name for a large one.
		r.Tag, r.Of = r.Part.Tag, ""
	}
	// Something on the server can have a name that programs use too.
	ours := !scratch(name) || r.Tag != "" || len(r.Tried) > 0
	twice := o.at(r.Path) != nil
	if !d.folder {
		has, err := os.Stat(o.file(r.Data))
		if errors.Is(err, os.ErrNotExist) {
			// The program ended while it deleted this.
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		// Somebody wrote to it when everything ended. Half a file must not take the place of a whole one.
		half := !r.Ready || has.Size() != r.Size
		if half && has.Size() == 0 {
			if r.Ready && r.Size > 0 {
				// The disk had all of it once, so this is a fault of the disk.
				o.tell("%s was not on SharePoint yet, and its contents are gone from this disk", r.Path)
			}
			return nil, false, nil
		}
		if half {
			d.size, d.ready, changed = has.Size(), true, true
		}
		if (half || twice) && ours {
			d.path, d.part, r.Tag, r.Of, r.Tried, r.Unheard, changed = o.free(r.Path, "recovered", r.Touched), Part{}, "", "", nil, nil, true
			if r.past {
				o.tell("%s was being written when the drive ended. The version before that is now %s", r.Path, path.Base(d.path))
			} else {
				o.tell("%s was being written when the drive ended. What there is of it is now %s", r.Path, path.Base(d.path))
			}
		}
	}
	if twice && o.at(d.path) != nil {
		return nil, false, nil
	}
	if d.folder || ours {
		d.to = &target{tag: r.Tag, of: r.Of, tried: r.Tried, unheard: r.Unheard, blind: r.Blind}
		// The version there is only the empty file that went before a large one, which broke off. That one has not arrived with it.
		d.to.empty = r.Tag != "" && r.Tag == r.Part.Tag && r.Of == "" && r.Was == nil
		if r.Was != nil && r.Tag != "" {
			d.to.was = Entry{Name: name, Size: r.Was.Size, Modified: r.Was.Modified, ETag: r.Tag}
		}
		if r.After != nil && r.Tag == "" && d.path == r.Path {
			d.to.after, d.to.afterOf = Entry{Name: name, Size: r.After.Size, Modified: r.After.Modified, ETag: r.After.ETag}, r.AfterOf
		}
		d.partTo = d.to
		if r.Back != nil && d.path == r.Path && o.remover != nil {
			d.to.back = r.Back
			o.remover.Threw(r.Back.Bin, r.Path)
		}
	}
	return d, changed, nil
}

// beside is a name for a copy next to a file: Plan (conflict DESKTOP 2026-12-28 14.31).docx
func beside(p, what string, at time.Time) string {
	name := path.Base(p)
	end := path.Ext(name)
	if end == name {
		end = ""
	}
	return path.Join(parent(p), fmt.Sprintf("%s (%s %s %s)%s", strings.TrimSuffix(name, end), what, computer(), at.Local().Format("2006-01-02 15.04.05"), end))
}

// free is such a name that nothing here has. Two copies can be made in one second. mu is held.
func (o *outbox) free(p, what string, at time.Time) string {
	for ; ; at = at.Add(time.Second) {
		if name := beside(p, what, at); o.at(name) == nil {
			return name
		}
	}
}

// entry is a draft as a listing has it.
func (d *draft) entry() Entry {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := Entry{Name: path.Base(d.path), Folder: d.folder, draft: d}
	if !d.folder {
		e.Size, e.Modified = d.size, d.modified
	}
	return e
}

// quick returns what can be said about a path without looking at the server.
func (o *outbox) quick(p string) (e Entry, err error, known bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.expire()
	d := o.at(p)
	if d == nil {
		if o.aways[p] != nil {
			return e, ErrNotFound, true
		}
		return e, nil, false
	}
	d.mu.Lock()
	// What the server has just got it has still.
	known = !d.settled || d.to == nil || time.Since(d.settledAt) < fresh
	d.mu.Unlock()
	return d.entry(), nil, known
}

// unborn says whether a folder is not on the server yet, so that nobody need ask what is in it there.
func (o *outbox) unborn(p string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for ; p != ""; p = parent(p) {
		if d := o.at(p); d != nil && d.folder && d.to != nil && d.to.now() == "" {
			return true
		}
	}
	return false
}

// OnlyHere says whether a file or a folder was made here and is not on the server yet.
func (d *Drive) OnlyHere(p string) bool {
	o := d.out.Load()
	if o == nil {
		return false
	}
	if o.unborn(p) {
		return true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	one := o.at(p)
	return one != nil && !one.folder && (one.to == nil || one.to.now() == "")
}

// yields lets go of a draft when the server has something newer, and says whether it did. mu is held.
func (o *outbox) yields(d *draft, f *folder) bool {
	d.mu.Lock()
	settled, at := d.settled, d.settledAt
	d.mu.Unlock()
	// A listing that was asked for before the file was there says nothing.
	if !settled || d.to == nil || d.to.busy || !f.asked.After(at) {
		return false
	}
	if e, there := f.byName[path.Base(d.path)]; !d.folder && there && (e.ETag == "" || e.ETag == d.to.now()) {
		return false
	}
	o.take(d)
	if d.users == 0 {
		// Otherwise a program can go on writing to it.
		o.bury(d)
	}
	return true
}

// find returns one entry of a listing with what is here put over it.
func (o *outbox) find(p string, f *folder) (Entry, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if d := o.at(p); d != nil && !o.yields(d, f) {
		return d.entry(), true
	}
	if o.aways[p] != nil {
		return Entry{}, false
	}
	e, there := f.byName[path.Base(p)]
	return e, there && !o.hidden(p, e, f.asked)
}

// over puts what is here over all of a listing.
func (o *outbox) over(p string, f *folder) []Entry {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.expire()
	for _, d := range o.in[p] {
		o.yields(d, f)
	}
	here, hides := o.in[p], false
	for at := range o.aways {
		hides = hides || parent(at) == p
	}
	for at := range o.tombs {
		hides = hides || parent(at) == p
	}
	for at := range o.ghosts {
		hides = hides || parent(at) == p
	}
	if len(here) == 0 && !hides {
		return f.entries
	}
	all := make([]Entry, 0, len(f.entries)+len(here))
	for _, e := range f.entries {
		if at := path.Join(p, e.Name); here[e.Name] == nil && o.aways[at] == nil && !o.hidden(at, e, f.asked) {
			all = append(all, e)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(here)) {
		all = append(all, here[name].entry())
	}
	return all
}

// expire puts back what a program moved out of the way and did not replace. mu is held.
func (o *outbox) expire() {
	for p, a := range o.aways {
		if a.verdict == nil && !a.backup && time.Since(a.at) > aside {
			delete(o.aways, p)
		}
	}
}

// rest lets go of what the server has had for a while.
func (o *outbox) rest() {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.expire()
	maps.DeleteFunc(o.tombs, func(_ string, t tomb) bool { return time.Since(t.at) > entombed })
	maps.DeleteFunc(o.thrown, func(_ string, t thrown) bool { return time.Since(t.at) > aside })
	maps.DeleteFunc(o.shut, func(p string, _ map[int]bool) bool { return len(o.views[p]) == 0 })
	maps.DeleteFunc(o.fromUs, func(_ string, v ours) bool { return time.Since(v.at) > oursFor })
	if len(o.fromUs) > mostViews {
		all := slices.SortedFunc(maps.Values(o.fromUs), func(a, b ours) int { return a.at.Compare(b.at) })
		// The older half goes, so that this is not done each time.
		maps.DeleteFunc(o.fromUs, func(_ string, v ours) bool { return v.at.Before(all[len(all)/2].at) })
	}
	o.restWays()
	o.restMinds(false)
	if now := time.Now(); now.Sub(o.tidied) > time.Minute {
		o.tidied = now
		o.tidyAll()
		if o.drive.Unused != nil {
			for _, f := range o.outgrown() {
				go o.closesOld(f)
			}
		}
	} else if len(o.namesakes) > 0 && o.drive.Another != nil {
		// That one is somebody else's, and nobody waits a minute with it.
		for f := range o.namesakes {
			if !o.left(f) {
				go o.closesOld(f)
			}
		}
	}
	if now := time.Now(); now.Sub(o.swept) > time.Hour {
		o.swept = now
		go o.sweep()
	}
	for _, all := range o.in {
		for _, d := range all {
			d.mu.Lock()
			settled, last, long := d.settled, d.settledAt, mine
			if d.size > large {
				long = mineLarge
			}
			d.mu.Unlock()
			if d.left.After(last) {
				last = d.left
			}
			if settled && d.to != nil && d.users == 0 && time.Since(last) > long {
				o.drop(d)
			}
		}
	}
}

// Change is something that the server does not have yet, as it is told to others.
type Change struct {
	Path   string `json:"path"`
	Folder bool   `json:"folder,omitempty"`
	Size   int64  `json:"size"`
	// Sent is how much of it went out already.
	Sent int64 `json:"sent"`
	// State is waiting, sending or refused.
	State string `json:"state"`
	// Open is whether it waits for a program that still writes to it.
	Open bool `json:"open,omitempty"`
	// Why says what went wrong at the last try.
	Why   string    `json:"why,omitempty"`
	Since time.Time `json:"since"`
}

// States of a change.
const (
	Waiting = "waiting"
	Sending = "sending"
	Refused = "refused"
)

var (
	errOwn      = errors.New("stays here, because programs use such names")
	errMayBeOwn = errors.New("waits 10 minutes, because programs use such names")
)

// Changes returns what the server does not have yet, the oldest first.
func (d *Drive) Changes() []Change {
	o := d.out.Load()
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var all []Change
	stuck := o.stuckBehind()
	for _, some := range o.in {
		for _, d := range some {
			if d.remade {
				// Nobody here has made it. What belongs into it is in this list, and says what is the matter.
				continue
			}
			d.mu.Lock()
			// One with the name of a backup has no place on the server until the old version is there under that name.
			own := d.to == nil && scratch(path.Base(d.path))
			if own && !theirs(d.path, d.origin) {
				d.mu.Unlock()
				continue
			}
			c := Change{Path: d.path, Folder: d.folder, Size: d.size, State: Waiting, Since: d.touched}
			settled, sealed := d.settled, d.sealed
			c.Open = !d.folder && !d.ready && d.users > 0
			d.mu.Unlock()
			if settled {
				continue
			}
			if d.why != nil {
				// The log has the rest, such as the address that did not answer.
				c.Why, _, _ = strings.Cut(d.why.Error(), "\n")
			}
			err := o.may(d.path)
			switch {
			case err != nil && !sealed:
				// It could not be taken out of its folder when that was closed.
				c.State, c.Why = Refused, err.Error()
			case d.to == nil && doubtful(path.Base(d.path)):
				c.Why = cmp.Or(c.Why, errMayBeOwn.Error())
			case own:
				c.State, c.Why = Refused, errOwn.Error()
			case sealed:
				c.State, c.Sent = Sending, min(c.Size, d.gone.Load())
			case d.refused:
				c.State = Refused
			case c.Why == "":
				// It can wait for a folder above it, and what is the matter with that is what a person has to know.
				for up := parent(d.path); up != ""; up = parent(up) {
					if above := o.at(up); above != nil && above.refused && above.why != nil {
						c.State = Refused
						c.Why, _, _ = strings.Cut(above.why.Error(), "\n")
						break
					}
				}
				c.Why = cmp.Or(c.Why, o.behindWhat(stuck, d, c.Path))
			}
			all = append(all, c)
		}
	}
	return sorted(all)
}

func sorted(all []Change) []Change {
	slices.SortFunc(all, func(a, b Change) int { return cmp.Or(a.Since.Compare(b.Since), strings.Compare(a.Path, b.Path)) })
	return all
}
