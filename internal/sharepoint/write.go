package sharepoint

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/kanggu12/spoondrive/internal/drive"
)

var _ drive.Taker = (*Files)(nil)

var (
	// whole is how large a file may be to go out in one request. The server takes the place of the old version in one
	// step then, and only if that is still there. Tests make both small.
	whole int64 = 64 << 20
	// piece is how much of a larger one goes into each request.
	piece int64 = 16 << 20
	// tail is how much of it is left for the last one. The server takes the place of the old version when that is there, and does
	// not compare then. What this one looked at before it must not be long ago.
	tail int64 = 64 << 10
)

const (
	// longestName is how long a name may be, and longestPath a path with the site and the library before it.
	longestName, longestPath = 255, 400
	// tokenFor is how long a token for the REST interface is used. The server takes it for half an hour.
	tokenFor = 20 * time.Minute
)

// Allow says in which folders something may be changed: in what is below them, and not the folders themselves. Without
// any the library is there for reading only, and "" is all of it.
func (l *Files) Allow(folders []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = slices.Clone(folders)
}

// allowed says whether something may be done with a path in the library now, and with others that something goes to.
func (l *Files) allowed(does deed, p string, to ...string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, at := range append([]string{p}, to...) {
		if !drive.Inside(l.open, at) {
			return fmt.Errorf("%w: %s", drive.ErrClosed, at)
		}
	}
	if does != saves && !drive.Inside(l.deleting, p) {
		return fmt.Errorf("%w: %s", drive.ErrStays, p)
	}
	return nil
}

// permit makes the permit for one request about a path in the library, and about others that something goes to. This is the only place
// that does.
func (l *Files) permit(does deed, method, target, p string, to ...string) (*permit, error) {
	open := func() error { return l.allowed(does, p, to...) }
	if err := open(); err != nil {
		return nil, err
	}
	return &permit{does, method, target, open}, nil
}

// Fits says whether SharePoint takes a path, and why not.
func (l *Files) Fits(p string) error {
	if top, _, _ := strings.Cut(p, "/"); strings.EqualFold(top, "Forms") {
		// It is there, holds the pages of the library, and no listing shows it.
		return fmt.Errorf("%w: SharePoint keeps this name for itself at the top of a library", drive.ErrName)
	}
	for name := range strings.SplitSeq(p, "/") {
		bare, _, _ := strings.Cut(strings.ToUpper(name), ".")
		switch {
		case name == "" || name == "." || name == "..":
			return fmt.Errorf("%w: it is empty or has only dots", drive.ErrName)
		case !utf8.ValidString(name) || strings.ContainsAny(name, "\"*:<>?\\|") || strings.ContainsFunc(name, unicode.IsControl):
			return fmt.Errorf("%w: a name cannot have any of \" * : < > ? \\ | in it", drive.ErrName)
		case strings.TrimSpace(name) != name || strings.HasSuffix(name, "."):
			return fmt.Errorf("%w: a name cannot begin or end with a space, or end with a dot", drive.ErrName)
		case slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, bare) || len(bare) == 4 && (bare[:3] == "COM" || bare[:3] == "LPT") && bare[3] >= '0' && bare[3] <= '9',
			strings.Contains(strings.ToLower(name), "_vti_"), strings.EqualFold(name, ".lock"):
			return fmt.Errorf("%w: SharePoint keeps this name for itself", drive.ErrName)
		case utf8.RuneCountInString(name) > longestName:
			return fmt.Errorf("%w: a name can have %d letters", drive.ErrLong, longestName)
		}
	}
	if utf8.RuneCountInString(strings.TrimPrefix(l.root, "/"))+1+utf8.RuneCountInString(p) > longestPath {
		return fmt.Errorf("%w: a path can have %d letters, with the site and the library", drive.ErrLong, longestPath)
	}
	return nil
}

// change sends something that changes the library, at the address of a path in it.
func (l *Files) change(ctx context.Context, method, p string, header map[string]string, body io.ReaderAt, size int64) (*answer, error) {
	target := escape(path.Join(l.root, p))
	may, err := l.permit(saves, method, target, p)
	if err != nil {
		return nil, err
	}
	// went is whether the server can have heard of it, in any of the tries, and out is when it had all of it at the earliest.
	var went atomic.Bool
	var mu sync.Mutex
	var out []time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { went.Store(true) },
		WroteRequest: func(is httptrace.WroteRequestInfo) {
			if is.Err == nil {
				mu.Lock()
				defer mu.Unlock()
				out = append(out, time.Now())
			}
		},
	})
	got, err := l.server.ask(ctx, request{method: method, target: target, header: header, body: body, size: size, may: may})
	if err != nil && !went.Load() {
		return nil, notOut{err}
	}
	mu.Lock()
	defer mu.Unlock()
	return got, drive.Unanswered(err, slices.Clone(out))
}

// notOut is an error from before anything went out. It says the same as the one inside.
type notOut struct{ error }

func (e notOut) Is(other error) bool { return other == drive.ErrNotOut }

func (e notOut) Unwrap() error { return e.error }

// turned makes an error out of an answer to a change.
func (l *Files) turned(ctx context.Context, got *answer) error {
	switch got.status {
	case http.StatusPreconditionFailed:
		return drive.ErrConflict
	case http.StatusLocked:
		return drive.ErrLocked
	case http.StatusInsufficientStorage:
		return drive.ErrFull
	case http.StatusRequestEntityTooLarge:
		return fmt.Errorf("%w: the file is too large for it", drive.ErrRefused)
	case http.StatusBadRequest, http.StatusConflict, http.StatusInternalServerError, http.StatusUnsupportedMediaType:
		if code, why := said(got); code != "" {
			switch code {
			case "-2130575257":
				return drive.ErrConflict
			case "-2147018894", "-2147018887":
				// It is locked, or checked out by somebody.
				return drive.ErrLocked
			}
			return fmt.Errorf("%w: %s", drive.ErrRefused, why)
		}
		return fmt.Errorf("%w (HTTP %d)", drive.ErrRefused, got.status)
	}
	return l.server.failure(ctx, got, l.web)
}

// said is what the REST interface says about an error: its number, and a sentence.
func said(got *answer) (code, why string) {
	var is struct {
		Error struct {
			Code    string
			Message struct{ Value string }
		} `json:"odata.error"`
	}
	if json.Unmarshal(got.body, &is) != nil {
		return "", ""
	}
	code, _, _ = strings.Cut(is.Error.Code, ",")
	return code, plain(is.Error.Message.Value)
}

// lostUpload says whether the server knows nothing of an upload in pieces. It forgets those that nobody went on with.
func lostUpload(got *answer) bool {
	return got.status == http.StatusInternalServerError && bytes.Contains(got.body, []byte("SessionNotFound"))
}

// signed does something, and once more after a new sign-in when the one before has ended.
func (l *Files) signed(ctx context.Context, do func() error) error {
	err := do()
	if errors.Is(err, drive.ErrSignedOut) && l.server.helped(ctx) {
		return do()
	}
	return err
}

// Stat asks how one file or folder is now.
func (l *Files) Stat(ctx context.Context, p string) (e drive.Entry, err error) {
	return e, l.signed(ctx, func() error {
		at := path.Join(l.root, p)
		list, err := l.propfind(ctx, at, "0")
		if err != nil {
			return err
		}
		if len(list.Responses) == 0 {
			// For what is not there the server has another answer.
			return errOdd
		}
		e, _ = list.Responses[0].entry(hrefPath(list.Responses[0].Href))
		return nil
	})
}

// MakeFolder makes a folder. The one that it is in has to be there.
func (l *Files) MakeFolder(ctx context.Context, p string) error {
	return l.signed(ctx, func() error {
		got, err := l.change(ctx, "MKCOL", p, nil, nil, 0)
		if err != nil {
			return err
		}
		switch got.status {
		case http.StatusCreated:
			return nil
		case http.StatusOK:
			// SharePoint does not say this. Something on the way may have, and then there is no folder.
			return l.arrived(ctx, p, "", nil)
		case http.StatusMethodNotAllowed:
			return drive.ErrExists
		case http.StatusConflict:
			return drive.ErrNotFound
		}
		return l.turned(ctx, got)
	})
}

// Put sends a file, and returns the ETag of the version that it is now. base is that of the version which it takes the
// place of, or "" for a file that must not be there yet. With another one there it fails with ErrConflict, and changes
// nothing.
//
// A large file goes out in pieces. part says how far that is, and keep is called when it changed: with the same one, a later
// call goes on from there.
func (l *Files) Put(ctx context.Context, file string, content io.ReaderAt, size int64, base string, part *drive.Part, keep func()) (tag string, err error) {
	return tag, l.signed(ctx, func() error {
		if size > whole {
			tag, err = l.inPieces(ctx, file, content, size, base, part, keep)
		} else {
			tag, err = l.put(ctx, file, content, size, base)
		}
		return err
	})
}

func (l *Files) put(ctx context.Context, file string, content io.ReaderAt, size int64, base string) (string, error) {
	// The server compares, in the same step in which it writes. Its REST interface takes this header too, and does not
	// heed it.
	header := map[string]string{"If-None-Match": "*"}
	if base != "" {
		header = map[string]string{"If-Match": base}
	}
	got, err := l.change(ctx, http.MethodPut, file, header, content, size)
	if err != nil {
		return "", err
	}
	if got.status == http.StatusInternalServerError && base != "" {
		// This is what it says when the version is one of another file: somebody has put a new file there under the name of the old one. Nothing in
		// the answer says so, and trying again would change nothing.
		switch now, err := l.Stat(ctx, file); {
		case errors.Is(err, drive.ErrNotFound) || err == nil && now.ETag != base:
			return "", drive.ErrConflict
		case errors.Is(err, drive.ErrSignedOut):
			return "", err
		case err != nil:
			// It has refused nothing. This is a server in trouble, and the next try is soon.
			return "", errors.Join(drive.ErrOffline, err)
		}
	}
	if got.status != http.StatusOK && got.status != http.StatusCreated && got.status != http.StatusNoContent {
		return "", l.turned(ctx, got)
	}
	// Those of SharePoint begin with the number of the file. A page that something on the way has made can have one too.
	if tag := got.header.Get("ETag"); strings.HasPrefix(tag, `"{`) {
		return tag, nil
	}
	// Without it the next version could not say which one it takes the place of.
	var tag string
	err = l.arrived(ctx, file, base, &tag)
	return tag, err
}

// arrived looks whether a change is on the server that somebody said yes to. If nothing is there, or still the version before,
// something on the way said so.
func (l *Files) arrived(ctx context.Context, p, before string, tag *string) error {
	e, err := l.Stat(ctx, p)
	if errors.Is(err, drive.ErrNotFound) || err == nil && before != "" && e.ETag == before {
		return errOdd
	}
	if tag != nil && err == nil {
		*tag = e.ETag
	}
	return err
}

// inPieces sends a file with several requests. Until the last one everybody else sees what was there before.
func (l *Files) inPieces(ctx context.Context, file string, content io.ReaderAt, size int64, base string, part *drive.Part, keep func()) (string, error) {
	if part.Tag == "" {
		if part.Tag = base; base == "" {
			// An empty file takes the name first, because this is the only way to be sure that nobody has it.
			tag, err := l.put(ctx, file, nil, 0, "")
			if err != nil {
				return "", err
			}
			part.Tag = tag
		}
		keep()
	}
	// The pieces do not say which version they are for, so this asks before the first one, for nothing goes out in vain
	// then, and before the last one, which is the one that counts.
	unchanged := func() error {
		now, err := l.Stat(ctx, file)
		if errors.Is(err, drive.ErrNotFound) || err == nil && now.ETag != part.Tag {
			return drive.ErrConflict
		}
		return err
	}
	if err := unchanged(); err != nil {
		return "", err
	}
	again, busy := false, 0
	for {
		step, n := "ContinueUpload", min(piece, size-part.Sent-tail)
		if n <= 0 {
			step, n = "FinishUpload", size-part.Sent
		}
		switch {
		case part.ID == "":
			var id [16]byte
			rand.Read(id[:])
			part.ID, part.Sent = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), 0
			step, n = "StartUpload", piece
		case part.Sent == 0:
			step = "StartUpload"
		}
		var first func() error
		if step == "FinishUpload" {
			first = unchanged
		}
		got, err := l.piece(ctx, file, step, part, io.NewSectionReader(content, part.Sent, n), n, first)
		if busy++; errors.Is(err, errBusy) && step == "FinishUpload" && busy < tries {
			// Somebody else can save while this waits, and so it looks again.
			continue
		}
		if err != nil {
			return "", err
		}
		if muddled := got.status == http.StatusBadRequest || got.status == http.StatusConflict || got.status == http.StatusInternalServerError; muddled && !again {
			// The server knows nothing of this upload any more, or stands at another place in it. That is no reason to give up,
			// and another one begins at the start.
			again = true
			part.ID, part.Sent = "", 0
			keep()
			continue
		}
		if got.status != http.StatusOK {
			return "", l.turned(ctx, got)
		}
		part.Sent += n
		if busy = 0; step != "FinishUpload" {
			keep()
			continue
		}
		var is struct{ ETag string }
		if json.Unmarshal(got.body, &is) == nil && is.ETag != "" {
			return is.ETag, nil
		}
		e, err := l.Stat(ctx, file)
		return e.ETag, err
	}
}

// piece sends one piece of a file, after first if that is there.
func (l *Files) piece(ctx context.Context, file, step string, part *drive.Part, content io.ReaderAt, n int64, first func() error) (*answer, error) {
	call := fmt.Sprintf("%s(uploadId=guid'%s'", step, part.ID)
	if step != "StartUpload" {
		call += fmt.Sprintf(",fileOffset=%d", part.Sent)
	}
	at := l.call(file, call+")", "$select=ETag")
	for again := false; ; again = true {
		token, err := l.token(ctx, file, again)
		if err != nil {
			return nil, err
		}
		may, err := l.permit(saves, http.MethodPost, at, file)
		if err != nil {
			return nil, err
		}
		got, err := l.server.ask(ctx, request{method: http.MethodPost, target: at, may: may, body: content, size: n, first: first,
			header: map[string]string{"Accept": asJSON, "X-RequestDigest": token, "Content-Type": "application/octet-stream"}})
		if err != nil {
			return nil, err
		}
		if endedToken(got) && !again {
			continue
		}
		return got, nil
	}
}

// longest is how long an address of the REST interface may be up to its question mark, as the server reads it.
const longest = 400

// call is the address at which something is asked of a file. Its path stands in it as long as that fits, and after the question
// mark otherwise, where the server does not count.
func (l *Files) call(file, what, query string) string {
	p := strings.ReplaceAll(path.Join(l.root, file), "'", "''")
	const of = "/_api/web/GetFileByServerRelativePath(decodedurl="
	at := l.web + of + "'" + url.PathEscape(p) + "')/" + what
	if read, err := url.PathUnescape(at); err == nil && len(utf16.Encode([]rune(read))) <= longest {
		return at + "?" + query
	}
	return l.web + of + "@f)/" + what + "?@f='" + strings.ReplaceAll(url.QueryEscape(p), "+", "%20") + "'&" + query
}

// token returns what the REST interface wants to see with everything that changes something, so that no page in the browser
// can send that in somebody's name.
func (l *Files) token(ctx context.Context, file string, anew bool) (string, error) {
	// One at a time asks for it. A lock of its own: reads take the other one, and must not wait for this request.
	select {
	case l.tokens <- struct{}{}:
		defer func() { <-l.tokens }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if !anew && l.digest != "" && time.Since(l.digestAt) < tokenFor {
		return l.digest, nil
	}
	at := l.web + "/_api/contextinfo"
	may, err := l.permit(saves, http.MethodPost, at, file)
	if err != nil {
		return "", err
	}
	got, err := l.server.ask(ctx, request{method: http.MethodPost, target: at, header: map[string]string{"Accept": asJSON}, may: may})
	if err != nil {
		return "", err
	}
	if got.status != http.StatusOK {
		return "", l.server.failure(ctx, got, l.web)
	}
	var is struct{ FormDigestValue string }
	if json.Unmarshal(got.body, &is) != nil || is.FormDigestValue == "" {
		return "", errors.New("the server gave no token for the upload")
	}
	l.digest, l.digestAt = is.FormDigestValue, time.Now()
	return l.digest, nil
}
