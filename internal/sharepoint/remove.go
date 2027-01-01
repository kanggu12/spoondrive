package sharepoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// deed is what a request does to the library.
type deed int

const (
	// saves is all that writes files and makes folders. It takes nothing away but the version before, which the server keeps.
	saves deed = iota + 1
	deletes
	moves
	restores
)

// The addresses of the REST interface that change something. A path in them has neither quotes nor brackets, and behind the
// question mark no & either, because they are written in another way there. So nobody can bring one of these about with the name
// of a file.
var deeds = []struct {
	at   *regexp.Regexp
	does deed
}{
	{regexp.MustCompile(`^contextinfo$`), saves},
	{regexp.MustCompile(`^web/GetFileByServerRelativePath\(decodedurl=('[^'()]*'|@f)\)/(Start|Continue|Finish)Upload\(`), saves},
	{regexp.MustCompile(`^web/Get(File|Folder)ByServerRelativePath\(decodedurl=@f\)/RecycleWithParameters\?@f='[^'()&]*'$`), deletes},
	{regexp.MustCompile(`^web/GetFileByServerRelativePath\(decodedurl=@f\)/MoveToUsingPath\(DecodedUrl=@t,moveOperations=0\)\?@f='[^'()&]*'&@t='[^'()&]*'$`), moves},
	{regexp.MustCompile(`^web/GetFolderByServerRelativePath\(decodedurl=@f\)/MoveToUsingPath\(DecodedUrl=@t\)\?@f='[^'()&]*'&@t='[^'()&]*'$`), moves},
	{regexp.MustCompile(`^web/RecycleBin\('[0-9a-f-]{36}'\)/restore\(\)$`), restores},
}

// deedOf says what a request does by looking at it, or 0 for one that has no business here.
func deedOf(method, target string) deed {
	switch method {
	case http.MethodPut, "MKCOL":
		return saves
	case http.MethodPost:
		_, at, _ := strings.Cut(target, "/_api/")
		for _, one := range deeds {
			if one.at.MatchString(at) {
				return one.does
			}
		}
	}
	return 0
}

// mayWait is how long something that deletes or moves waits until it can go out. A program is waiting for it, and later it may
// not be meant any more.
var mayWait = 20 * time.Second

var errLate = fmt.Errorf("%w in time for it to go out", drive.ErrOffline)

// AllowDeleting says in which folders something may be deleted, moved and renamed: in what is below them, and not the folders
// themselves. It counts only where something may be changed too.
func (l *Files) AllowDeleting(folders []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deleting = slices.Clone(folders)
}

// act sends a request that deletes, moves or restores, before until is over. It goes out once at most. If it went out and no answer
// says what became of it, the error is ErrUnsure, and for every other error nothing has happened. Somebody who gives up before it goes
// out keeps it from doing so, and after that it goes to its end. p and to are the paths that it is about.
func (l *Files) act(ctx context.Context, until time.Time, does deed, call string, body any, p string, to ...string) (*answer, error) {
	content, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if body == nil {
		content = nil
	}
	target := l.web + "/_api/web/" + call
	may, err := l.permit(does, http.MethodPost, target, p, to...)
	if err != nil {
		return nil, err
	}
	for again := false; ; again = true {
		got, err := l.try(ctx, until, may, content, p, again)
		if err != nil {
			return nil, err
		}
		if endedToken(got) && !again {
			// The server has looked at the token first and done nothing.
			continue
		}
		return got, nil
	}
}

// try is one try of act. anew asks for another token first.
func (l *Files) try(ctx context.Context, until time.Time, may *permit, content []byte, p string, anew bool) (*answer, error) {
	// Until it goes out, two things can end the waiting.
	waiting, end := context.WithCancelCause(context.WithoutCancel(ctx))
	defer end(nil)
	wanted := context.AfterFunc(ctx, func() { end(ctx.Err()) })
	defer wanted()
	late := time.AfterFunc(time.Until(until), func() { end(errLate) })
	defer late.Stop()
	// went is whether the server can have heard of it.
	var went atomic.Bool
	out := httptrace.WithClientTrace(waiting, &httptrace.ClientTrace{WroteHeaders: func() { went.Store(true) }})

	token, err := l.token(waiting, p, anew)
	var got *answer
	if err == nil {
		body, size := text(string(content))
		got, err = l.server.ask(out, request{method: may.method, target: may.target, may: may, body: body, size: size,
			header: map[string]string{"Accept": asJSON, "Content-Type": asJSON, "X-RequestDigest": token},
			first: func() error {
				// All waiting is over, and from here on nothing ends it but the server.
				if !wanted() {
					return ctx.Err()
				}
				if !late.Stop() {
					return errLate
				}
				return nil
			}})
	}
	switch {
	case err == nil:
		return got, nil
	case went.Load() && (!errors.Is(err, errBusy) || errors.Is(err, errDoubt)):
		return nil, fmt.Errorf("%w: %v", drive.ErrUnsure, err)
	case context.Cause(waiting) != nil:
		return nil, context.Cause(waiting)
	}
	return nil, err
}

// endedToken says whether a request was refused because of its token. That says nothing about the sign-in.
func endedToken(got *answer) bool {
	code, _ := said(got)
	return got.status == http.StatusForbidden && (code == "-2130575251" || code == "-2130575252")
}

// undone makes an error out of an answer that is not the wanted one.
func (l *Files) undone(ctx context.Context, got *answer) error {
	code, why := said(got)
	switch code {
	case "-2130246326", "-2130575305":
		return drive.ErrConflict
	case "-2147018894", "-2147018887":
		return drive.ErrLocked
	case "-2130575223", "-2147024751":
		return drive.ErrNotEmpty
	case "-2130575257", "-2147024713":
		return drive.ErrExists
	case "-2130575338", "-2130247142", "-2147024894", "-2147024893":
		return drive.ErrNotFound
	}
	switch {
	case got.status == http.StatusPreconditionFailed:
		return drive.ErrConflict
	case got.status == http.StatusLocked:
		return drive.ErrLocked
	case got.status == http.StatusNotFound || refusal(got):
		return l.server.failure(ctx, got, l.web)
	case got.status >= http.StatusInternalServerError:
		// It broke somewhere on the way, or the server took too long, and nobody says whether it was done by then.
		return fmt.Errorf("%w (HTTP %d): %s", drive.ErrUnsure, got.status, why)
	case code != "":
		return fmt.Errorf("%w: %s", drive.ErrRefused, why)
	}
	return fmt.Errorf("%w (HTTP %d)", drive.ErrRefused, got.status)
}

// thing is an address of the REST interface that asks something of a file or a folder. Where that goes is to, if it goes. The
// paths stand behind the question mark: the server refuses an address with more than 400 characters before it, and two paths
// are soon as long as that.
func (l *Files) thing(p string, folder bool, call string, to ...string) string {
	kind := "File"
	if folder {
		kind = "Folder"
	}
	at := "Get" + kind + "ByServerRelativePath(decodedurl=@f)" + call + "?@f=" + l.quoted(p)
	for _, p := range to {
		at += "&@t=" + l.quoted(p)
	}
	return at
}

// quoted is the path of something in the library as it stands behind a question mark.
func (l *Files) quoted(p string) string {
	return "'" + strings.ReplaceAll(url.QueryEscape(strings.ReplaceAll(path.Join(l.root, p), "'", "''")), "+", "%20") + "'"
}

// facts asks the REST interface for some of what it knows of a file or a folder. It does not wait for a sign-in, because what
// deletes and moves does not either.
func (l *Files) facts(ctx context.Context, p string, folder bool, what string, into any) error {
	return l.server.get(ctx, l.web, "/_api/web/"+l.thing(p, folder, "")+"&$select=Exists,"+what, into)
}

// Holder says who has a file open.
func (l *Files) Holder(ctx context.Context, p string) (drive.Holder, error) {
	return l.person(ctx, p, "/LockedByUser")
}

// Saver says who has saved a file last.
func (l *Files) Saver(ctx context.Context, p string) (drive.Holder, error) {
	return l.person(ctx, p, "/ModifiedBy")
}

// person asks for somebody whom the server names in connection with a file.
func (l *Files) person(ctx context.Context, p, what string) (drive.Holder, error) {
	var by, me struct {
		ID    int
		Title string
	}
	if err := l.server.get(ctx, l.web, "/_api/web/"+l.thing(p, false, what)+"&$select=Id,Title", &by); err != nil || by.ID == 0 {
		return drive.Holder{}, err
	}
	// Whoever is signed in has another number in each site.
	if err := l.server.get(ctx, l.web, "/_api/web/currentuser?$select=Id", &me); err != nil {
		return drive.Holder{}, err
	}
	name := []rune(plain(by.Title))
	return drive.Holder{Name: string(name[:min(len(name), longestPerson)]), Me: by.ID == me.ID}, nil
}

// longestPerson is how much of the name of a person is shown.
const longestPerson = 60

// closed returns ErrLocked if somebody has a file open. The server itself looks at that only for other people, and what one has
// open in Word is not to go away either. It waits until until for the answer, and without one nothing happens.
func (l *Files) closed(ctx context.Context, until time.Time, p string) error {
	ctx, stop := context.WithDeadlineCause(ctx, until, errLate)
	defer stop()
	var by struct {
		ID *int
		// Nobody is how the server says that there is no such person.
		Nobody bool `json:"odata.null"`
	}
	if err := l.server.get(ctx, l.web, "/_api/web/"+l.thing(p, false, "/LockedByUser")+"&$select=Id", &by); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	switch {
	case by.ID != nil:
		return drive.ErrLocked
	case !by.Nobody:
		return errors.New("the server does not say whether somebody has it open")
	}
	return nil
}

// Facts returns what the server says of a file or a folder at this moment. Of a folder that is its number and its name.
func (l *Files) Facts(ctx context.Context, p string, folder bool) (drive.Facts, error) {
	var is struct {
		Exists                               bool
		Name, UniqueId, ETag, UIVersionLabel string
		Length                               json.RawMessage
	}
	what := "Name,UniqueId"
	if !folder {
		what += ",ETag,UIVersionLabel,Length"
	}
	if err := l.facts(ctx, p, folder, what, &is); err != nil {
		return drive.Facts{}, err
	}
	if !is.Exists {
		return drive.Facts{}, drive.ErrNotFound
	}
	f := drive.Facts{ID: strings.ToLower(is.UniqueId), Name: is.Name, Tag: is.ETag, Label: is.UIVersionLabel}
	if !aNumber.MatchString(f.ID) {
		return drive.Facts{}, errors.New("the server gave no number")
	}
	if !folder {
		// It comes as a text, because JavaScript has no numbers that are so long.
		size, err := strconv.ParseInt(strings.Trim(string(is.Length), `"`), 10, 64)
		if err != nil || f.Tag == "" {
			return drive.Facts{}, errors.New("the server does not say which version it has")
		}
		f.Size = size
	}
	return f, nil
}

// Whereabouts returns the path of the file or the folder that has a number, wherever somebody has moved it. What is not in this library any
// more is not found.
func (l *Files) Whereabouts(ctx context.Context, id string, folder bool) (string, error) {
	id = strings.ToLower(id)
	if !aNumber.MatchString(id) {
		return "", errors.New("that is no number of a file or a folder")
	}
	kind := "File"
	if folder {
		kind = "Folder"
	}
	var is struct {
		Exists            bool
		ServerRelativeUrl string
	}
	if err := l.server.get(ctx, l.web, "/_api/web/Get"+kind+"ById('"+id+"')?$select=Exists,ServerRelativeUrl", &is); err != nil {
		return "", err
	}
	p, inside := l.below(is.ServerRelativeUrl)
	if !is.Exists || !inside {
		return "", drive.ErrNotFound
	}
	return p, nil
}

// ItemCount returns how much is in a folder, also what this person does not see, and the number of the folder.
func (l *Files) ItemCount(ctx context.Context, p string) (n int, id string, err error) {
	var is struct {
		Exists    bool
		ItemCount *int
		UniqueId  string
	}
	if err := l.facts(ctx, p, true, "ItemCount,UniqueId", &is); err != nil {
		return 0, "", err
	}
	if !is.Exists {
		return 0, "", drive.ErrNotFound
	}
	if is.ItemCount == nil {
		// Nothing is no number, and least of all 0.
		return 0, "", errors.New("the server does not say how much is in the folder")
	}
	return *is.ItemCount, strings.ToLower(is.UniqueId), nil
}

// aVersion is an ETag that names one version of one file.
var aVersion = regexp.MustCompile(`^"\{[0-9A-Fa-f-]{36}\},[0-9]+"$`)

// conditions are what the server is to look at in the same step in which it deletes. What is left out it does not look at, so
// nothing is.
type conditions struct {
	ETagMatch     string `json:",omitempty"`
	DeleteIfEmpty bool   `json:",omitempty"`
	// BypassSharedLock would delete what somebody has open. It is always false, and it is said.
	BypassSharedLock bool
}

// Recycle puts a file into the recycle bin, if it is still in that version and nobody has it open, and returns its number there.
// With another version there the error is ErrConflict.
func (l *Files) Recycle(ctx context.Context, p, etag string) (bin string, err error) {
	if !aVersion.MatchString(etag) {
		// The server would take that for no condition at all.
		return "", fmt.Errorf("%w: nobody knows the version of the file that is meant", drive.ErrConflict)
	}
	return l.recycle(ctx, p, false, conditions{ETagMatch: etag})
}

// RecycleFolder puts a folder into the recycle bin, if nothing is in it.
func (l *Files) RecycleFolder(ctx context.Context, p string) (bin string, err error) {
	return l.recycle(ctx, p, true, conditions{DeleteIfEmpty: true})
}

func (l *Files) recycle(ctx context.Context, p string, folder bool, only conditions) (string, error) {
	until := time.Now().Add(mayWait)
	if err := l.allowed(deletes, p); err != nil {
		return "", err
	}
	if !folder {
		if err := l.closed(ctx, until, p); err != nil {
			return "", err
		}
	}
	got, err := l.act(ctx, until, deletes, l.thing(p, folder, "/RecycleWithParameters"), map[string]any{"parameters": only}, p)
	if err != nil {
		return "", err
	}
	if got.status != http.StatusOK {
		return "", l.undone(ctx, got)
	}
	var is struct{ Value string }
	if json.Unmarshal(got.body, &is) != nil || !aNumber.MatchString(strings.ToLower(is.Value)) {
		// It is in there all the same, and only a person finds it.
		return "", nil
	}
	bin := strings.ToLower(is.Value)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.throw(bin, p)
	return bin, nil
}

var aNumber = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Threw says that something went into the recycle bin from here in an earlier run of the program, under this number.
func (l *Files) Threw(bin, p string) {
	if !aNumber.MatchString(bin) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.throw(bin, p)
}

// throw notes what went into the recycle bin. mu is held.
func (l *Files) throw(bin, p string) {
	if l.thrown == nil {
		l.thrown = map[string]string{}
	}
	l.thrown[bin] = p
}

// Restore takes something out of the recycle bin again that went there from here.
func (l *Files) Restore(ctx context.Context, bin string) error {
	l.mu.Lock()
	p, ours := l.thrown[bin]
	l.mu.Unlock()
	if !ours {
		return fmt.Errorf("%w: it was not deleted from here", drive.ErrClosed)
	}
	got, err := l.act(ctx, time.Now().Add(mayWait), restores, "RecycleBin('"+bin+"')/restore()", nil, p)
	if err != nil {
		return err
	}
	if got.status != http.StatusOK {
		return l.undone(ctx, got)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.thrown, bin)
	return nil
}

// MoveFile gives a file another name or another folder in the library, if nothing has that name and nobody has the file open. In
// another folder it gets another version and time, and stays the same file with the same contents.
func (l *Files) MoveFile(ctx context.Context, from, to string) error {
	return l.move(ctx, from, to, false, "/MoveToUsingPath(DecodedUrl=@t,moveOperations=0)")
}

// MoveFolder does the same with a folder and all that is in it. What is in it keeps its version and time.
func (l *Files) MoveFolder(ctx context.Context, from, to string) error {
	return l.move(ctx, from, to, true, "/MoveToUsingPath(DecodedUrl=@t)")
}

func (l *Files) move(ctx context.Context, from, to string, folder bool, call string) error {
	until := time.Now().Add(mayWait)
	if err := l.allowed(moves, from, to); err != nil {
		return err
	}
	if err := l.Fits(to); err != nil {
		return err
	}
	if !folder {
		if err := l.closed(ctx, until, from); err != nil {
			return err
		}
	}
	got, err := l.act(ctx, until, moves, l.thing(from, folder, call, to), nil, from, to)
	if err != nil {
		return err
	}
	if got.status != http.StatusOK {
		return l.undone(ctx, got)
	}
	return nil
}
