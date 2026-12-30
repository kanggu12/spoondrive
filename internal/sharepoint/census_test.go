package sharepoint

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// listed goes through a library folder by folder, as programs do.
func listed(t *testing.T, l *Files, p string, into map[string]drive.Entry) {
	t.Helper()
	all, err := l.List(context.Background(), p)
	if err != nil {
		t.Fatalf("%q: %v", p, err)
	}
	for _, e := range all {
		if e.Name == "." {
			continue
		}
		into[path.Join(p, e.Name)] = e
		if e.Folder {
			listed(t, l, path.Join(p, e.Name), into)
		}
	}
}

// counted is the same out of a census.
func counted(t *testing.T, l *Files) map[string]drive.Entry {
	t.Helper()
	var all []drive.Item
	if err := l.All(context.Background(), func(some []drive.Item) { all = append(all, some...) }); err != nil {
		t.Fatal(err)
	}
	tags := map[int64]drive.Item{}
	for some := range slices.Chunk(all, 3) {
		got, err := l.Tags(context.Background(), some[0].ID, some[len(some)-1].ID)
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(tags, got)
	}
	into := map[string]drive.Entry{}
	for _, i := range all {
		e := drive.Entry{Name: path.Base(i.Path), Folder: i.Folder}
		if !i.Folder {
			e.Size, e.Modified, e.ETag = i.Size, i.Modified, tags[i.ID].Tag
			// Both say the same of a version, or its tag would not be taken for the one in the census.
			if is := tags[i.ID]; is.Size != i.Size || is.Revision != i.Revision || !is.Modified.Equal(i.Modified) {
				t.Errorf("%+v in the census, and %+v with the tags", i, is)
			}
		}
		into[i.Path] = e
	}
	return into
}

// TestACensusSaysTheSame holds what the lists of SharePoint say against what WebDAV says of every folder.
func TestACensusSaysTheSame(t *testing.T) {
	fake, server, _ := start(t)
	// Many parts, each of them small.
	fake.Page = 2
	fake.Abroad()
	day := time.Date(2026, 3, 1, 10, 0, 7, 0, time.UTC)
	fake.Library("/sites/legal", "Legal", "/sites/legal/Minji's papers", "Papers")
	for i := range 9 {
		fake.Put(fmt.Sprintf("/sites/legal/Minji's papers/50%% & more/#%d/a+b.txt", i%4), fakepoint.File{Size: int64(i), Modified: day})
	}
	fake.Put("/sites/finance/Shared Documents/Notes.txt", fakepoint.File{Size: 77, Modified: day})
	for _, at := range []string{"/sites/finance/Shared Documents", "/sites/seoul/Shared Documents", "/sites/legal/Minji's papers",
		// A folder that is on by itself has only its own.
		"/sites/finance/Shared Documents/Quarter 3", "/sites/legal/Minji's papers/50% & more"} {
		l := server.Files(at, WebOf(at))
		want := map[string]drive.Entry{}
		listed(t, l, "", want)
		got := counted(t, l)
		if len(want) == 0 || !maps.EqualFunc(got, want, func(a, b drive.Entry) bool {
			// Of a folder, only WebDAV says the number.
			return a.Name == b.Name && a.Folder == b.Folder && a.Size == b.Size && (a.ETag == b.ETag || a.Folder && a.ETag == "") && a.Modified.Equal(b.Modified)
		}) {
			t.Errorf("%s:\n got %v\nwant %v", at, got, want)
		}
	}
	// None of it would have changed anything.
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests that write", n)
	}
}

func TestMark(t *testing.T) {
	fake, server, _ := start(t)
	l := server.Files("/sites/finance/Shared Documents", "/sites/finance")
	fake.Age(time.Hour)
	mark := func() drive.Mark {
		t.Helper()
		m, err := l.Mark(context.Background())
		if err != nil || m.Items == 0 || time.Since(m.At).Abs() > 5*time.Second {
			t.Fatalf("%+v %v", m, err)
		}
		return m
	}
	first := mark()
	if again := mark(); again.Items != first.Items || !again.Changed.Equal(first.Changed) || !again.Deleted.Equal(first.Deleted) {
		t.Errorf("%+v and then %+v", first, again)
	}
	fake.Put("/sites/finance/Shared Documents/new.txt", fakepoint.File{Size: 1})
	second := mark()
	if second.Items != first.Items+1 || !second.Changed.After(first.Changed) {
		t.Errorf("a new file: %+v and then %+v", first, second)
	}
	fake.Remove("/sites/finance/Shared Documents/new.txt")
	if third := mark(); third.Items != first.Items || !third.Deleted.After(first.Deleted) {
		t.Errorf("a file less: %+v and then %+v", second, third)
	}
}

func TestNoCensus(t *testing.T) {
	hurry(t, 0)
	fake, server, _ := start(t)
	all := func(l *Files) error { return l.All(context.Background(), func([]drive.Item) {}) }
	if err := all(server.Files("/sites/finance/Nothing", "/sites/finance")); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("no such library: %v", err)
	}
	fake.Close("/sites/hr", true)
	if err := all(server.Files("/sites/hr/Shared Documents", "/sites/hr")); !errors.Is(err, drive.ErrDenied) {
		t.Errorf("a closed site: %v", err)
	}
	fake.SignOut()
	if err := all(server.Files("/sites/finance/Reports", "/sites/finance")); !errors.Is(err, drive.ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
}

// TestWhereAListGoesOn takes nothing but the place out of what the server says.
func TestWhereAListGoesOn(t *testing.T) {
	for next, want := range map[string]string{
		"": "",
		"https://contoso.sharepoint.com/_api/web/GetList(@l)/items?$top=5000&$skiptoken=Paged%3dTRUE%26p_ID%3d5000&@l='/a'": "&$skiptoken=Paged%3DTRUE%26p_ID%3D5000",
		"https://elsewhere.example/?$skiptoken=x%26$filter%3dy":                                                             "&$skiptoken=x%26%24filter%3Dy",
	} {
		if got, err := goesOn(next); got != want || err != nil {
			t.Errorf("%s: %q %v", next, got, err)
		}
	}
	if _, err := goesOn("https://contoso.sharepoint.com/"); err == nil || !strings.Contains(err.Error(), "next part") {
		t.Errorf("without a place: %v", err)
	}
}
