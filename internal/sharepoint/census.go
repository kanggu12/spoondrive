package sharepoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

var _ drive.Census = (*Files)(nil)

// rows is how many items one answer has, which is the most that the server sends.
const rows = 5000

// ofItems are the fields of an item that cost the server little. The size that is beside the file itself,
// with $expand=File, takes it ten times as long.
const ofItems = "Id,FileRef,FSObjType,FileSizeDisplay,Last_x0020_Modified,owshiddenversion"

// about asks for something of the list that the library is, or that the folder is in. It returns what the
// clock of the server says too.
func (l *Files) about(ctx context.Context, what string, into any) (time.Time, error) {
	list := "@l=" + url.QueryEscape("'"+strings.ReplaceAll(l.root, "'", "''")+"'")
	ask := func() (time.Time, error) {
		got, err := l.server.ask(ctx, request{method: http.MethodGet, target: l.web + "/_api/web/GetList(@l)" + what + "&" + list, header: map[string]string{"Accept": asJSON}})
		if err != nil {
			return time.Time{}, err
		}
		if got.status != http.StatusOK {
			return time.Time{}, l.server.failure(ctx, got, l.web)
		}
		if err := json.Unmarshal(got.body, into); err != nil {
			return time.Time{}, fmt.Errorf("the answer cannot be read: %w", err)
		}
		at, err := http.ParseTime(got.header.Get("Date"))
		if err != nil {
			at = time.Now()
		}
		return at, nil
	}
	at, err := ask()
	if err != nil && errors.Is(err, drive.ErrSignedOut) && l.server.helped(ctx) {
		return ask()
	}
	return at, err
}

// Ample says whether there is room for requests that nobody waits for.
func (l *Files) Ample() bool { return l.server.pace.ample() }

// Mark says how the library stands.
func (l *Files) Mark(ctx context.Context) (drive.Mark, error) {
	var is struct {
		ItemCount                                 int
		LastItemModifiedDate, LastItemDeletedDate time.Time
	}
	at, err := l.about(ctx, "?$select=ItemCount,LastItemModifiedDate,LastItemDeletedDate", &is)
	return drive.Mark{Items: is.ItemCount, Changed: is.LastItemModifiedDate, Deleted: is.LastItemDeletedDate, At: at}, err
}

// item is what the server says of a file or a folder in a list.
type item struct {
	ID       int64  `json:"Id"`
	Path     string `json:"FileRef"`
	Kind     number `json:"FSObjType"`
	Size     number `json:"FileSizeDisplay"`
	Modified string `json:"Last_x0020_Modified"`
	Revision number `json:"owshiddenversion"`
	File     struct{ ETag string }
}

// entry is the item as an index has it, with its path in the library.
func (i item) entry(p string) drive.Item {
	one := drive.Item{ID: i.ID, Path: p, Folder: i.Kind == 1, Size: int64(i.Size), Revision: int64(i.Revision)}
	// The same second as in a WebDAV listing. The field Modified is another one, which people can set.
	if t, err := time.Parse(time.RFC3339, i.Modified); err == nil {
		one.Modified = t
	}
	return one
}

// number is one that the server writes with quotes or without, depending on the field, and as null where
// there is none.
type number int64

func (n *number) UnmarshalJSON(text []byte) error {
	s := strings.Trim(string(text), `"`)
	if s == "" || s == "null" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	*n = number(v)
	return err
}

// portion is a part of a list, and where the next one is.
type portion struct {
	Value []item
	Next  string `json:"odata.nextLink"`
}

// items asks for items, and hands on one part of the answer after the other.
func (l *Files) items(ctx context.Context, what string, part func([]item)) error {
	after := ""
	for {
		var got portion
		if err := l.portion(ctx, fmt.Sprintf("/items?%s&$top=%d%s", what, rows, after), &got); err != nil {
			return err
		}
		part(got.Value)
		next, err := goesOn(got.Next)
		if err != nil || next == "" {
			return err
		}
		if next == after {
			return errors.New("the server sends the same part of the list again")
		}
		after = next
	}
}

// portion asks for one part, once there is a place for it.
func (l *Files) portion(ctx context.Context, what string, got *portion) error {
	for _, door := range []chan struct{}{l.server.lists, l.server.reads} {
		select {
		case door <- struct{}{}:
			defer func() { <-door }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	_, err := l.about(ctx, what, got)
	return err
}

// All hands on every file and folder of the library, 5,000 at a time.
func (l *Files) All(ctx context.Context, part func([]drive.Item)) error {
	return l.items(ctx, "$select="+ofItems, func(got []item) {
		some := make([]drive.Item, 0, len(got))
		for _, i := range got {
			p, inside := l.below(i.Path)
			if !inside || i.Size > largestFile {
				continue
			}
			some = append(some, i.entry(p))
		}
		part(some)
	})
}

// goesOn takes out of the address of the next part where that begins. The rest is the same as before, and
// an address that the server makes up is not followed.
func goesOn(next string) (string, error) {
	if next == "" {
		return "", nil
	}
	u, err := url.Parse(next)
	if err != nil {
		return "", fmt.Errorf("the next part of the list cannot be found: %w", err)
	}
	token := u.Query().Get("$skiptoken")
	if token == "" {
		return "", fmt.Errorf("the next part of the list cannot be found")
	}
	return "&$skiptoken=" + url.QueryEscape(token), nil
}

// below returns the path of something in the library. A folder can be on by itself, and then the list has
// more in it than that.
func (l *Files) below(ref string) (string, bool) {
	ref = path.Clean(ref)
	if len(ref) <= len(l.root)+1 || ref[len(l.root)] != '/' || !strings.EqualFold(ref[:len(l.root)], l.root) {
		return "", false
	}
	return ref[len(l.root)+1:], true
}

// Tags returns the files with numbers from first to last, with their ETags. This is what the server has to look into each file for. The
// rest is what a census says of them, and tells whether the tag is that of the version in the census.
func (l *Files) Tags(ctx context.Context, first, last int64) (map[int64]drive.Item, error) {
	tags := map[int64]drive.Item{}
	filter := url.QueryEscape(fmt.Sprintf("Id ge %d and Id le %d", first, last))
	err := l.items(ctx, "$select=Id,FSObjType,FileSizeDisplay,Last_x0020_Modified,owshiddenversion,File/ETag&$expand=File&$filter="+filter, func(got []item) {
		for _, i := range got {
			if i.Kind != 1 {
				one := i.entry("")
				one.Tag = i.File.ETag
				tags[i.ID] = one
			}
		}
	})
	return tags, err
}
