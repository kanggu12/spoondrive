package sharepoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// deletable is the library of the tests with one folder that is open for deleting too, one that is open for saving only, and files in
// both and beside them.
func deletable(t *testing.T) (*fakepoint.Server, *Files) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	files.Allow([]string{"Open", "Saving"})
	files.AllowDeleting([]string{"Open"})
	for _, folder := range []string{"Open", "Saving", "Closed", "Open/Empty", "Saving/Empty", "Closed/Empty", "Open/Full"} {
		fake.Folder(docs + "/" + folder)
	}
	for _, file := range []string{"Open/a.txt", "Open/b.txt", "Open/Full/c.txt", "Saving/a.txt", "Closed/a.txt"} {
		fake.Put(docs+"/"+file, fakepoint.File{Data: []byte(file)})
	}
	return fake, files
}

// soon is a context for a test that must not wait for ever.
func soon(t *testing.T) context.Context {
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(stop)
	return ctx
}

// numberOf is what a file or folder keeps wherever it goes, and its name.
func numberOf(ctx context.Context, files *Files, p string, folder bool) (id, name string, err error) {
	is, err := files.Facts(ctx, p, folder)
	return is.ID, is.Name, err
}

// version is the ETag of a file as a listing says it.
func version(t *testing.T, files *Files, p string) string {
	t.Helper()
	e, err := files.Stat(soon(t), p)
	if err != nil || e.ETag == "" {
		t.Fatalf("%s: %+v, %v", p, e, err)
	}
	return e.ETag
}

// quiet makes sure that nothing went to the server that it does not know, and how much was changed there since the last time.
func quiet(t *testing.T, fake *fakepoint.Server, deleted, moved, restored int) {
	t.Helper()
	if odd := fake.Strange(); len(odd) != 0 {
		t.Errorf("the server does not know %q", odd)
	}
	c := fake.Counts()
	if c["delete"] != deleted || c["move"] != moved || c["restore"] != restored {
		t.Errorf("%d went out that delete, %d that move, %d that restore, want %d, %d, %d", c["delete"], c["move"], c["restore"], deleted, moved, restored)
	}
}

func TestHolder(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	is := func(want drive.Holder) {
		t.Helper()
		if by, err := files.Holder(ctx, "Open/a.txt"); err != nil || by != want {
			t.Errorf("%+v, %v, want %+v", by, err, want)
		}
	}
	is(drive.Holder{})
	fake.Open(docs+"/Open/a.txt", true)
	is(drive.Holder{Name: "Sora Lee"})
	fake.Holder("이소라\x1b[31m\n", false)
	is(drive.Holder{Name: "이소라[31m"})
	fake.Holder(strings.Repeat("가", 200), false)
	is(drive.Holder{Name: strings.Repeat("가", 60)})
	fake.Holder("", true)
	is(drive.Holder{Name: fakepoint.Person, Me: true})
	if by, err := files.Holder(ctx, "Open/none.txt"); err == nil || by != (drive.Holder{}) {
		t.Errorf("%+v, %v", by, err)
	}
	quiet(t, fake, 0, 0, 0)
}

// TestWhereabouts looks for things by their numbers after somebody has moved them.
func TestWhereabouts(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	fake.Folder(docs + "/Open/Empty")
	fake.Folder(docs + "/Open/It's 100% [new]")
	fake.Put(docs+"/Open/Deep/er/c.txt", fakepoint.File{Data: []byte("c")})
	all, err := files.List(ctx, "Open")
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]string{"c": fake.ID(docs + "/Open/Deep/er/c.txt"), "deeper": fake.ID(docs + "/Open/Deep/er")}
	for _, e := range all {
		// A listing has the numbers of the folders in it too.
		_, rest, _ := strings.Cut(e.ETag, "{")
		id[e.Name], _, _ = strings.Cut(rest, "}")
	}
	is := func(what string, folder bool, want string) {
		t.Helper()
		got, err := files.Whereabouts(ctx, id[what], folder)
		if want == "" && !errors.Is(err, drive.ErrNotFound) || want != "" && err != nil || got != want {
			t.Errorf("%s is at %q, %v, want %q", what, got, err, want)
		}
	}
	is("a.txt", false, "Open/a.txt")
	is("Empty", true, "Open/Empty")
	is("Deep", true, "Open/Deep")
	is("deeper", true, "Open/Deep/er")
	for from, to := range map[string]string{"/Open/a.txt": "/Open/Empty/new.txt", "/Open/Deep": "/Open/It's 100% [new]/Deep"} {
		if !fake.Move(docs+from, docs+to) {
			t.Fatalf("%s did not move", from)
		}
	}
	is("a.txt", false, "Open/Empty/new.txt")
	is("Deep", true, "Open/It's 100% [new]/Deep")
	is("deeper", true, "Open/It's 100% [new]/Deep/er")
	is("c", false, "Open/It's 100% [new]/Deep/er/c.txt")
	// A file is no folder, and the other way round.
	is("a.txt", true, "")
	is("Deep", false, "")
	// In another library, nobody here can go on with it.
	fake.Library("/sites/finance", "Finance", "/sites/finance/Other", "Other")
	if !fake.Move(docs+"/Open/Empty", "/sites/finance/Other/Empty") {
		t.Fatal("it did not move")
	}
	is("Empty", true, "")
	fake.Recycle(docs + "/Open/It's 100% [new]")
	is("Deep", true, "")
	is("c", false, "")
	for _, odd := range []string{"", "x", "')/x", strings.Repeat("0", 36)} {
		if _, err := files.Whereabouts(ctx, odd, false); err == nil {
			t.Errorf("%q is a number", odd)
		}
	}
	quiet(t, fake, 0, 0, 0)
}

// TestSaver asks who saved a file last.
func TestSaver(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	if by, err := files.Saver(ctx, "Open/a.txt"); err != nil || by != (drive.Holder{Name: "Sora Lee"}) {
		t.Errorf("%+v, %v", by, err)
	}
	if _, err := files.Put(ctx, "Open/a.txt", strings.NewReader("mine"), 4, version(t, files, "Open/a.txt"), &drive.Part{}, func() {}); err != nil {
		t.Fatal(err)
	}
	if by, err := files.Saver(ctx, "Open/a.txt"); err != nil || by != (drive.Holder{Name: fakepoint.Person, Me: true}) {
		t.Errorf("%+v, %v", by, err)
	}
	if by, err := files.Saver(ctx, "Open/none.txt"); err == nil || by != (drive.Holder{}) {
		t.Errorf("%+v, %v", by, err)
	}
	quiet(t, fake, 0, 0, 0)
}

func TestRecycle(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	old := version(t, files, "Open/a.txt")
	fake.Put(docs+"/Open/a.txt", fakepoint.File{Data: []byte("somebody was faster")})
	if bin, err := files.Recycle(ctx, "Open/a.txt", old); !errors.Is(err, drive.ErrConflict) || bin != "" {
		t.Errorf("another version: %q, %v", bin, err)
	}
	if got, _ := fake.Has(docs + "/Open/a.txt"); string(got) != "somebody was faster" {
		t.Errorf("now it is %q", got)
	}
	now := version(t, files, "Open/a.txt")
	fake.Lock(docs+"/Open/a.txt", true)
	if _, err := files.Recycle(ctx, "Open/a.txt", now); !errors.Is(err, drive.ErrLocked) {
		t.Errorf("somebody has it open: %v", err)
	}
	fake.Lock(docs+"/Open/a.txt", false)
	// The server deletes this one all the same, and so nobody may ask it to.
	fake.Open(docs+"/Open/a.txt", true)
	if _, err := files.Recycle(ctx, "Open/a.txt", now); !errors.Is(err, drive.ErrLocked) {
		t.Errorf("the same person has it open: %v", err)
	}
	if err := files.MoveFile(ctx, "Open/a.txt", "Open/new.txt"); !errors.Is(err, drive.ErrLocked) {
		t.Errorf("the same person has it open: %v", err)
	}
	fake.Open(docs+"/Open/a.txt", false)
	bin, err := files.Recycle(ctx, "Open/a.txt", now)
	if in := fake.Bin(); err != nil || len(in) != 1 || in[0].ID != bin || in[0].Path != docs+"/Open/a.txt" {
		t.Errorf("%q, %v, and in the bin is %+v", bin, err, in)
	}
	if _, err := files.Recycle(ctx, "Open/a.txt", now); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("it is gone: %v", err)
	}
	quiet(t, fake, 2, 0, 0)
	// Without a version it would be whatever is there.
	for _, etag := range []string{"", "*", `""`, `"*"`, "W/" + now, strings.Trim(now, `"`), now + ",*", `*, ` + now} {
		if _, err := files.Recycle(ctx, "Open/b.txt", etag); !errors.Is(err, drive.ErrConflict) {
			t.Errorf("the version %q: %v", etag, err)
		}
	}
	quiet(t, fake, 0, 0, 0)
	if _, there := fake.Has(docs + "/Open/b.txt"); !there {
		t.Error("it is gone")
	}
}

// outside are paths at which nothing may be deleted or moved from.
var outside = []string{"", "Open", "Saving", "Closed", "Saving/a.txt", "Closed/a.txt", "Openx/a.txt", "open/a.txt", "Open/../Closed/a.txt", "Open/..", "Open/.", "Open/", "/Open/a.txt", "Open//a.txt", "./Open/a.txt",
	"Open/Full/../../Closed/a.txt"}

func TestRecycleOnlyWhatIsMeant(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	refused := func(what, p string, err error) {
		t.Helper()
		if !errors.Is(err, drive.ErrClosed) && !errors.Is(err, drive.ErrStays) {
			t.Errorf("%s %q: %v", what, p, err)
		}
	}
	tag := version(t, files, "Open/a.txt")
	try := func() {
		t.Helper()
		for _, p := range outside {
			_, err := files.Recycle(ctx, p, tag)
			refused("the file", p, err)
			_, err = files.RecycleFolder(ctx, p)
			refused("the folder", p, err)
			refused("the file", p, files.MoveFile(ctx, p, "Open/new.txt"))
			refused("the folder", p, files.MoveFolder(ctx, p, "Open/new"))
		}
	}
	try()
	// It takes both lists, whatever somebody forgot to tell this.
	files.Allow([]string{"Saving"})
	outside := append(slices.Clone(outside), "Open/a.txt")
	for _, p := range outside {
		_, err := files.Recycle(ctx, p, tag)
		refused("no more saving in", p, err)
	}
	files.Allow([]string{""})
	files.AllowDeleting(nil)
	for _, p := range outside {
		_, err := files.Recycle(ctx, p, tag)
		refused("no deleting in", p, err)
	}
	quiet(t, fake, 0, 0, 0)
	if touched := fake.Changed(); len(touched) != 0 {
		t.Errorf("%q", touched)
	}
}

func TestRecycleFolder(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	if _, err := files.RecycleFolder(ctx, "Open/Full"); !errors.Is(err, drive.ErrNotEmpty) {
		t.Errorf("something is in it: %v", err)
	}
	// This person does not see it, and it is there.
	fake.Hide(docs+"/Open/Full/c.txt", true)
	if n, _, err := files.ItemCount(ctx, "Open/Full"); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}
	if _, err := files.RecycleFolder(ctx, "Open/Full"); !errors.Is(err, drive.ErrNotEmpty) {
		t.Errorf("something is in it that nobody here sees: %v", err)
	}
	if n, _, err := files.ItemCount(ctx, "Open/Empty"); err != nil || n != 0 {
		t.Errorf("%d, %v", n, err)
	}
	if _, _, err := files.ItemCount(ctx, "Open/Nowhere"); !errors.Is(err, drive.ErrNotFound) {
		t.Error(err)
	}
	bin, err := files.RecycleFolder(ctx, "Open/Empty")
	if in := fake.Bin(); err != nil || len(in) != 1 || in[0].ID != bin || !in[0].Folder {
		t.Errorf("%q, %v, %+v", bin, err, in)
	}
	if _, err := files.RecycleFolder(ctx, "Open/Empty"); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("it is gone: %v", err)
	}
	// A file is no folder, and the other way round.
	if _, err := files.RecycleFolder(ctx, "Open/a.txt"); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("a file: %v", err)
	}
	if _, err := files.Recycle(ctx, "Open/Full", version(t, files, "Open/a.txt")); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("a folder: %v", err)
	}
	quiet(t, fake, 5, 0, 0)
}

func TestMoves(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	id, name, err := numberOf(ctx, files, "Open/a.txt", false)
	if err != nil || name != "a.txt" || id != fake.ID(docs+"/Open/a.txt") {
		t.Errorf("%q, %q, %v", id, name, err)
	}
	if _, _, err := numberOf(ctx, files, "Open/nothing.txt", false); !errors.Is(err, drive.ErrNotFound) {
		t.Error(err)
	}
	if _, _, err := numberOf(ctx, files, "Open/Nowhere", true); !errors.Is(err, drive.ErrNotFound) {
		t.Error(err)
	}
	for _, one := range []struct {
		what, from, to string
		want           error
	}{
		{"over another", "Open/a.txt", "Open/b.txt", drive.ErrExists},
		{"over one with other letters", "Open/a.txt", "Open/B.TXT", drive.ErrExists},
		{"into a folder that is not there", "Open/a.txt", "Open/Nowhere/a.txt", drive.ErrNotFound},
		{"to where nothing can be saved", "Open/a.txt", "Closed/new.txt", drive.ErrClosed},
		{"out of its folder", "Open/a.txt", "Open/../Closed/new.txt", drive.ErrClosed},
		{"to a name that nobody can have", "Open/a.txt", "Open/what?.txt", drive.ErrName},
		{"one that is not there", "Open/nothing.txt", "Open/new.txt", drive.ErrNotFound},
		{"to another name", "Open/a.txt", "Open/new.txt", nil},
		{"to other letters", "Open/new.txt", "Open/NEW.txt", nil},
		// Whoever can save there can put a file there.
		{"to where it can only be saved", "Open/NEW.txt", "Saving/new.txt", nil},
		{"and back", "Saving/new.txt", "Open/new.txt", drive.ErrStays},
	} {
		if err := files.MoveFile(ctx, one.from, one.to); !errors.Is(err, one.want) || one.want == nil && err != nil {
			t.Errorf("%s: %v", one.what, err)
		}
	}
	if now, _, err := numberOf(ctx, files, "Saving/new.txt", false); err != nil || now != id {
		t.Errorf("it was %s and is %s, %v", id, now, err)
	}
	if err := files.MoveFolder(ctx, "Open/Full", "Open/Empty"); !errors.Is(err, drive.ErrExists) {
		t.Error(err)
	}
	if err := files.MoveFolder(ctx, "Open/Full", "Open/Full/Deeper"); err == nil {
		t.Error("a folder is in itself")
	}
	id, _, err = numberOf(ctx, files, "Open/Full", true)
	if err != nil || id != fake.ID(docs+"/Open/Full") {
		t.Errorf("%q, %v", id, err)
	}
	if err := files.MoveFolder(ctx, "Open/Full", "Open/Empty/Moved"); err != nil {
		t.Error(err)
	}
	if now, _, err := numberOf(ctx, files, "Open/Empty/Moved", true); err != nil || now != id {
		t.Errorf("it was %s and is %s, %v", id, now, err)
	}
	if got, _ := fake.Has(docs + "/Open/Empty/Moved/c.txt"); string(got) != "Open/Full/c.txt" {
		t.Errorf("%q", got)
	}
	quiet(t, fake, 0, 9, 0)
}

func TestFacts(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	fake.Put(docs+"/Open/a.txt", fakepoint.File{Data: []byte("the second")})
	e, err := files.Stat(ctx, "Open/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	// What a listing says and this have to be the same, down to the letter: one is held against the other.
	want := drive.Facts{ID: fake.ID(docs + "/Open/a.txt"), Name: "a.txt", Tag: e.ETag, Label: "2.0", Size: e.Size}
	if is, err := files.Facts(ctx, "Open/A.TXT", false); err != nil || is != want {
		t.Errorf("%+v %v, want %+v", is, err, want)
	}
	if is, err := files.Facts(ctx, "Open/Full", true); err != nil || is != (drive.Facts{ID: fake.ID(docs + "/Open/Full"), Name: "Full"}) {
		t.Errorf("%+v %v", is, err)
	}
	// The kind of a thing is a part of the question.
	for p, folder := range map[string]bool{"Open/nothing.txt": false, "Open/Nowhere": true, "Open/Full": false, "Open/a.txt": true} {
		if is, err := files.Facts(ctx, p, folder); !errors.Is(err, drive.ErrNotFound) {
			t.Errorf("%s: %+v %v", p, is, err)
		}
	}
	quiet(t, fake, 0, 0, 0)
}

func TestThrew(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	bin, err := files.Recycle(ctx, "Open/a.txt", version(t, files, "Open/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The program starts again, and knows the number from its disk.
	next := files.server.Files(docs, "/sites/finance")
	next.Allow([]string{"Open"})
	next.AllowDeleting([]string{"Open"})
	if err := next.Restore(ctx, bin); !errors.Is(err, drive.ErrClosed) {
		t.Errorf("without the number: %v", err)
	}
	next.Threw("*", "Open/a.txt")
	if err := next.Restore(ctx, "*"); !errors.Is(err, drive.ErrClosed) {
		t.Errorf("what is no number: %v", err)
	}
	next.Threw(bin, "Open/a.txt")
	if err := next.Restore(ctx, bin); err != nil {
		t.Error(err)
	}
	quiet(t, fake, 1, 0, 1)
}

func TestRestoreOnlyWhatWentFromHere(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	bin, err := files.Recycle(ctx, "Open/a.txt", version(t, files, "Open/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Another one, that somebody else deleted from another place.
	other := files.server.Files(docs, "/sites/finance")
	other.Allow([]string{""})
	other.AllowDeleting([]string{""})
	theirs, err := other.Recycle(ctx, "Closed/a.txt", version(t, other, "Closed/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", theirs, strings.ToUpper(theirs), "*", bin + "')/deleteObject()?('"} {
		if err := files.Restore(ctx, id); !errors.Is(err, drive.ErrClosed) {
			t.Errorf("%q: %v", id, err)
		}
	}
	files.AllowDeleting(nil)
	if err := files.Restore(ctx, bin); !errors.Is(err, drive.ErrStays) {
		t.Errorf("its folder was closed: %v", err)
	}
	quiet(t, fake, 2, 0, 0)
	files.AllowDeleting([]string{"Open"})
	if err := files.Restore(ctx, bin); err != nil {
		t.Error(err)
	}
	if got, _ := fake.Has(docs + "/Open/a.txt"); string(got) != "Open/a.txt" {
		t.Errorf("%q is back", got)
	}
	if err := files.Restore(ctx, bin); !errors.Is(err, drive.ErrClosed) {
		t.Errorf("twice: %v", err)
	}
	quiet(t, fake, 0, 0, 1)
}

// TestDeedsDoNotMix takes each permit to all the other requests.
func TestDeedsDoNotMix(t *testing.T) {
	fake, files := deletable(t)
	files.Allow([]string{""})
	files.AllowDeleting([]string{""})
	ctx := soon(t)
	rest := files.web + "/_api/web/"
	short, long := escape(docs+"/Open/a.txt"), "GetFileByServerRelativePath(decodedurl=@f)"
	file := "GetFileByServerRelativePath(decodedurl='" + strings.ReplaceAll(short, "/", "%2F") + "')"
	q := "?@f=" + files.quoted("Open/a.txt")
	of := func(folder bool, call string, to ...string) string {
		return rest + files.thing("Open/a.txt", folder, call, to...)
	}
	all := map[deed][][2]string{
		saves: {{http.MethodPut, escape(docs + "/Open/a.txt")}, {"MKCOL", escape(docs + "/Open/New")}, {http.MethodPost, files.web + "/_api/contextinfo"},
			{http.MethodPost, rest + file + "/StartUpload(uploadId=guid'1')"}, {http.MethodPost, rest + file + "/FinishUpload(uploadId=guid'1',fileOffset=1)?$select=ETag"},
			{http.MethodPost, rest + long + "/ContinueUpload(uploadId=guid'1',fileOffset=1)" + q + "&$select=ETag"}},
		deletes:  {{http.MethodPost, of(false, "/RecycleWithParameters")}, {http.MethodPost, of(true, "/RecycleWithParameters")}},
		moves:    {{http.MethodPost, of(false, "/MoveToUsingPath(DecodedUrl=@t,moveOperations=0)", "x")}, {http.MethodPost, of(true, "/MoveToUsingPath(DecodedUrl=@t)", "x")}},
		restores: {{http.MethodPost, rest + "RecycleBin('" + strings.Repeat("0", 8) + "-0000-0000-0000-" + strings.Repeat("0", 12) + "')/restore()"}},
		// These are for nobody.
		0: {{http.MethodDelete, short}, {"MOVE", short}, {"COPY", short}, {"PROPPATCH", short}, {http.MethodPost, short}, {http.MethodPost, rest + "lists"},
			{http.MethodPost, of(false, "")}, {http.MethodPost, of(false, "/recycle()")}, {http.MethodPost, of(false, "/deleteObject")}, {http.MethodPost, of(false, "/DeleteWithParameters")},
			{http.MethodPost, of(false, "/RecycleWithParameters()")}, {http.MethodPost, of(false, "/RecycleWithParameters", "x")}, {http.MethodPost, of(false, "/RecycleWithParameters") + "&@f='x'"},
			{http.MethodPost, of(false, "/MoveToUsingPath(DecodedUrl=@t,moveOperations=1)", "x")}, {http.MethodPost, of(false, "/MoveToUsingPath(DecodedUrl=@t)", "x")},
			{http.MethodPost, of(false, "/MoveToUsingPath(DecodedUrl=@t,moveOperations=0)")}, {http.MethodPost, of(false, "/MoveToUsingPath(DecodedUrl=@t,moveOperations=0)", "x", "y")},
			{http.MethodPost, rest + "RecycleBin/deleteAll()"}, {http.MethodPost, rest + "RecycleBin('1')/deleteObject()"}},
	}
	for made, of := range all {
		for _, r := range of {
			if is := deedOf(r[0], r[1]); is != made {
				t.Errorf("%s %s does %d, want %d", r[0], r[1], is, made)
			}
			for does := range deed(5) {
				if does == made && does != 0 {
					continue
				}
				may, err := files.permit(does, r[0], r[1], "Open/a.txt")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := files.server.ask(ctx, request{method: r[0], target: r[1], may: may}); err == nil {
					t.Errorf("%s %s went out with a permit for %d", r[0], r[1], does)
				}
			}
		}
	}
	// A folder for saving only makes no permit for more.
	files.Allow([]string{"Saving"})
	files.AllowDeleting([]string{"Open"})
	for does := range deed(5) {
		_, err := files.permit(does, http.MethodPost, "", "Saving/a.txt")
		if (err == nil) != (does == saves) {
			t.Errorf("a permit for %d where something can be saved: %v", does, err)
		}
	}
	quiet(t, fake, 0, 0, 0)
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d went out that change something", n)
	}
}

func TestOnlyOnce(t *testing.T) {
	hurry(t, 0)
	do := map[string]func(ctx context.Context, files *Files, tag string) error{
		"delete": func(ctx context.Context, files *Files, tag string) error {
			_, err := files.Recycle(ctx, "Open/a.txt", tag)
			return err
		},
		"move": func(ctx context.Context, files *Files, _ string) error {
			return files.MoveFile(ctx, "Open/a.txt", "Open/new.txt")
		},
		"folder": func(ctx context.Context, files *Files, _ string) error {
			_, err := files.RecycleFolder(ctx, "Open/Empty")
			return err
		},
	}
	for what, f := range do {
		for _, one := range []struct {
			how    string
			with   fakepoint.Faults
			unsure bool
			// done is whether it happens all the same.
			done bool
		}{
			{"it is done and nobody hears of it", fakepoint.Faults{Lost: 1}, true, true},
			{"the connection breaks before", fakepoint.Faults{Unheard: 1}, true, false},
			{"it is done later", fakepoint.Faults{Late: 1, LateBy: 100 * time.Millisecond}, true, true},
			{"something broke", fakepoint.Faults{Fail: 1, With: 500}, true, false},
			{"no answer from behind the door", fakepoint.Faults{Fail: 1, With: 504}, true, false},
			{"too much to do", fakepoint.Faults{Busy: 1, RetryAfter: "0"}, false, false},
			{"not now", fakepoint.Faults{Fail: 1, With: 503, RetryAfter: "0"}, false, false},
		} {
			fake, files := deletable(t)
			ctx := soon(t)
			tag := version(t, files, "Open/a.txt")
			// The question for the token is not what is broken here.
			if _, err := files.token(ctx, "Open/a.txt", false); err != nil {
				t.Fatal(err)
			}
			sent := &counting{RoundTripper: files.server.http.Transport}
			files.server.http.Transport = sent
			one.with.Changing = true
			fake.Break(one.with)
			err := f(ctx, files, tag)
			if err == nil || errors.Is(err, drive.ErrUnsure) != one.unsure {
				t.Errorf("%s, %s: %v", what, one.how, err)
			}
			if one.unsure == errors.Is(err, drive.ErrOffline) {
				t.Errorf("%s, %s: whoever hears this takes it for something that did not happen: %v", what, one.how, err)
			}
			if sent.n != 1 {
				t.Errorf("%s, %s: it went out %d times", what, one.how, sent.n)
			}
			time.Sleep(one.with.LateBy * 2)
			if done := len(fake.Changed()) > 0; done != one.done {
				t.Errorf("%s, %s: it happened: %v", what, one.how, done)
			}
			if c := fake.Counts(); c["delete"]+c["move"] > 1 {
				t.Errorf("%s, %s: %v", what, one.how, c)
			}
		}
	}
}

// counting counts what goes out that changes something.
type counting struct {
	http.RoundTripper
	n    int
	then func()
}

func (c *counting) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet && r.Method != "PROPFIND" {
		if c.n++; c.then != nil {
			c.then()
		}
	}
	return c.RoundTripper.RoundTrip(r)
}

// TestNothingGoesOutThatNobodyWaitsFor has all places for changes taken by uploads, or a server that wants a pause.
func TestNothingGoesOutThatNobodyWaitsFor(t *testing.T) {
	was := mayWait
	mayWait = 300 * time.Millisecond
	t.Cleanup(func() { mayWait = was })
	for _, how := range []string{"no place", "a pause", "the token of another"} {
		for _, ends := range []string{"too late", "somebody gives up", "its folder is closed"} {
			fake, files := deletable(t)
			tag := version(t, files, "Open/a.txt")
			if how != "the token of another" {
				if _, err := files.token(soon(t), "Open/a.txt", false); err != nil {
					t.Fatal(err)
				}
			}
			free := func() {}
			switch how {
			case "no place":
				free = files.server.fill()
			case "a pause":
				files.server.beQuiet("30", 0)
				free = func() {
					files.server.mu.Lock()
					files.server.quietUntil = time.Time{}
					files.server.mu.Unlock()
				}
			case "the token of another":
				files.tokens <- struct{}{}
				free = func() { <-files.tokens }
			}
			ctx, stop := context.WithCancel(soon(t))
			want := drive.ErrOffline
			switch ends {
			case "somebody gives up":
				want = context.Canceled
				time.AfterFunc(50*time.Millisecond, stop)
			case "its folder is closed":
				if how == "a pause" {
					// It looks again only when the pause is over.
					stop()
					continue
				}
				want = drive.ErrStays
				time.AfterFunc(50*time.Millisecond, func() { files.AllowDeleting(nil); free() })
			}
			began := time.Now()
			_, err := files.Recycle(ctx, "Open/a.txt", tag)
			if !errors.Is(err, want) || errors.Is(err, drive.ErrUnsure) || time.Since(began) > 5*time.Second {
				t.Errorf("%s, %s: %v after %s", how, ends, err, time.Since(began))
			}
			stop()
			if ends != "its folder is closed" {
				free()
			}
			quiet(t, fake, 0, 0, 0)
		}
	}
}

// TestItGoesToItsEnd has somebody give up when it is under way. What becomes of it is what counts then.
func TestItGoesToItsEnd(t *testing.T) {
	fake, files := deletable(t)
	tag := version(t, files, "Open/a.txt")
	if _, err := files.token(soon(t), "Open/a.txt", false); err != nil {
		t.Fatal(err)
	}
	fake.Break(fakepoint.Faults{Slow: 300 * time.Millisecond})
	ctx, stop := context.WithCancel(soon(t))
	files.server.http.Transport = &counting{RoundTripper: files.server.http.Transport, then: func() { time.AfterFunc(100*time.Millisecond, stop) }}
	if bin, err := files.Recycle(ctx, "Open/a.txt", tag); err != nil || bin == "" {
		t.Errorf("%q, %v", bin, err)
	}
	quiet(t, fake, 1, 0, 0)
}

// TestATokenThatHasEnded is refused before anything is done, and so the request goes out again with another one.
func TestATokenThatHasEnded(t *testing.T) {
	fake, files := deletable(t)
	tag := version(t, files, "Open/a.txt")
	files.digest, files.digestAt = "0x00,long ago", time.Now()
	if _, err := files.Recycle(soon(t), "Open/a.txt", tag); err != nil {
		t.Error(err)
	}
	quiet(t, fake, 2, 0, 0)
	if n := len(fake.Bin()); n != 1 {
		t.Errorf("%d are in the bin", n)
	}
}

func TestDeletingWithoutASignIn(t *testing.T) {
	hurry(t, 0)
	fake, files := deletable(t)
	tag := version(t, files, "Open/a.txt")
	if _, err := files.token(soon(t), "Open/a.txt", false); err != nil {
		t.Fatal(err)
	}
	// Somebody signs in while this waits. It does not go out again by itself after that.
	files.server.Help = func() <-chan struct{} { t.Error("it asks for a sign-in"); return nil }
	fake.SignOut()
	if _, err := files.Recycle(soon(t), "Open/a.txt", tag); !errors.Is(err, drive.ErrSignedOut) {
		t.Error(err)
	}
	if _, there := fake.Has(docs + "/Open/a.txt"); !there {
		t.Error("it is gone")
	}
}

// says answers every question with the same text, but for those about a token and about who has a file open.
type says struct {
	http.RoundTripper
	text string
}

func (s says) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/contextinfo") || strings.HasSuffix(r.URL.Path, "/LockedByUser") {
		return s.RoundTripper.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(s.text)), Request: r}, nil
}

// TestAnAnswerWithoutTheAnswer leaves out what was asked for. That a folder is empty is not to be read out of it.
func TestAnAnswerWithoutTheAnswer(t *testing.T) {
	_, files := deletable(t)
	ctx := soon(t)
	tag := version(t, files, "Open/a.txt")
	real := files.server.http.Transport
	for _, text := range []string{`{}`, `{"Exists":true}`, `{"Exists":true,"ItemCount":null,"UniqueId":null}`, `[]`, `null`, ``, `<html>`} {
		files.server.http.Transport = says{real, text}
		if n, _, err := files.ItemCount(ctx, "Open/Full"); err == nil {
			t.Errorf("%q: %d are in it", text, n)
		}
		if id, _, err := numberOf(ctx, files, "Open/a.txt", false); err == nil {
			t.Errorf("%q: its number is %q", text, id)
		}
		// This is done, and only the way back is missing.
		if bin, err := files.Recycle(ctx, "Open/a.txt", tag); err != nil || bin != "" {
			t.Errorf("%q: %q, %v", text, bin, err)
		}
	}
}

// TestDoneAndThenAnError has the server do what it is asked, and something answer with an error after that: a gateway that gave up
// waiting, or the server itself that ran out of time at the end.
func TestDoneAndThenAnError(t *testing.T) {
	hurry(t, 0)
	for name, one := range map[string]struct {
		status int
		text   string
	}{
		"a gateway":   {503, "upstream request timeout"},
		"out of time": {500, `{"odata.error":{"code":"-2146233083, System.TimeoutException","message":{"lang":"en-US","value":"The operation has timed out."}}}`},
	} {
		fake, files := deletable(t)
		tag := version(t, files, "Open/a.txt")
		real := files.server.http.Transport
		files.server.http.Transport = answers(func(r *http.Request) (*http.Response, error) {
			got, err := real.RoundTrip(r)
			if err != nil || !strings.Contains(r.URL.Path, "MoveToUsingPath") && !strings.Contains(r.URL.Path, "RecycleWithParameters") {
				return got, err
			}
			got.Body.Close()
			return &http.Response{StatusCode: one.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(one.text)), Request: r}, nil
		})
		if err := files.MoveFolder(soon(t), "Open/Full", "Open/Other"); !errors.Is(err, drive.ErrUnsure) {
			t.Errorf("%s: it moved, and this sounds as if it had not: %v", name, err)
		}
		if _, err := files.Recycle(soon(t), "Open/a.txt", tag); !errors.Is(err, drive.ErrUnsure) {
			t.Errorf("%s: it was deleted, and this sounds as if it had not: %v", name, err)
		}
		if _, there := fake.Has(docs + "/Open/Other/c.txt"); !there || len(fake.Bin()) != 1 {
			t.Errorf("%s: it was not done", name)
		}
	}
}

// TestNobodyKnowsWhoHasItOpen has the question for that go wrong. Then nothing is deleted or moved.
func TestNobodyKnowsWhoHasItOpen(t *testing.T) {
	hurry(t, 0)
	fake, files := deletable(t)
	tag := version(t, files, "Open/a.txt")
	real := files.server.http.Transport
	for _, one := range []struct {
		status int
		text   string
	}{{200, "{}"}, {200, "null"}, {200, `{"d":{"Id":11}}`}, {200, `{"odata.null":false}`}, {200, "[]"}, {200, ""}, {200, "<html>Sign in</html>"}, {200, `{"Id":"x"}`}, {200, `{"Id":0}`}, {200, `{"Id":11,"Title":"Minji Kim"}`}, {403, "{}"}, {404, "{}"}, {500, "{}"}} {
		files.server.http.Transport = answers(func(r *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(r.URL.Path, "/LockedByUser") {
				return real.RoundTrip(r)
			}
			return &http.Response{StatusCode: one.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(one.text)), Request: r}, nil
		})
		if bin, err := files.Recycle(soon(t), "Open/a.txt", tag); err == nil {
			t.Errorf("%d %q: it is in the bin as %q", one.status, one.text, bin)
		}
		if err := files.MoveFile(soon(t), "Open/a.txt", "Open/new.txt"); err == nil {
			t.Errorf("%d %q: it moved", one.status, one.text)
		}
	}
	quiet(t, fake, 0, 0, 0)
}

type answers func(*http.Request) (*http.Response, error)

func (f answers) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestDeepFolders has paths that do not fit into an address, and least of all two of them.
func TestDeepFolders(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	deep := "Open/" + strings.Repeat("deep ", 20) + "down/" + strings.Repeat("회의록 ", 30) + "#1"
	fake.Folder(docs + "/" + deep)
	fake.Folder(docs + "/" + deep + "/Sub")
	from, to := deep+"/"+strings.Repeat("a", 80)+".txt", deep+"/Sub/"+strings.Repeat("b", 80)+".txt"
	fake.Put(docs+"/"+from, fakepoint.File{Data: []byte("deep")})
	if err := files.MoveFile(ctx, from, to); err != nil {
		t.Error(err)
	}
	bin, err := files.Recycle(ctx, to, version(t, files, to))
	if err != nil || bin == "" {
		t.Error(bin, err)
	}
	if err := files.MoveFolder(ctx, deep+"/Sub", deep+"/Another"); err != nil {
		t.Error(err)
	}
	if n, _, err := files.ItemCount(ctx, deep+"/Another"); n != 0 || err != nil {
		t.Error(n, err)
	}
	if _, err := files.RecycleFolder(ctx, deep+"/Another"); err != nil {
		t.Error(err)
	}
	quiet(t, fake, 2, 2, 0)
}

func TestOddNames(t *testing.T) {
	fake, files := deletable(t)
	ctx := soon(t)
	names := []string{"it's.txt", "''.txt", "#1 100%.txt", "100%25.txt", "[draft] (1).txt", "a')+recycle().txt", "회의록 #2 100%.txt", "a&b=c+d.txt", "RecycleWithParameters", "MoveToUsingPath(DecodedUrl='x')", "über, naïve;.txt"}
	for _, name := range names {
		fake.Put(docs+"/Open/"+name, fakepoint.File{Data: []byte(name)})
	}
	// What a name becomes when somebody reads its escapes once too often.
	fake.Put(docs+"/Open/100%.txt", fakepoint.File{Data: []byte("another")})
	for i, name := range names {
		p, there := "Open/"+name, fmt.Sprintf("Open/Empty/%d %s", i, name)
		id, is, err := numberOf(ctx, files, p, false)
		if err != nil || is != name || id != fake.ID(docs+"/"+p) {
			t.Errorf("%s: %q, %q, %v", name, id, is, err)
		}
		if err := files.MoveFile(ctx, p, there); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got, _ := fake.Has(docs + "/" + there); !bytes.Equal(got, []byte(name)) {
			t.Errorf("%s has %q", there, got)
		}
		before := len(fake.Bin())
		bin, err := files.Recycle(ctx, there, version(t, files, there))
		if in := fake.Bin(); err != nil || len(in) != before+1 || in[before].Path != docs+"/"+there {
			t.Errorf("%s: %v, %+v", there, err, in)
		}
		if err := files.Restore(ctx, bin); err != nil {
			t.Errorf("%s: %v", there, err)
		}
		folder := "Open/" + strings.TrimSuffix(name, ".txt") + " folder"
		fake.Folder(docs + "/" + folder)
		if n, _, err := files.ItemCount(ctx, folder); err != nil || n != 0 {
			t.Errorf("%s: %d, %v", folder, n, err)
		}
		if err := files.MoveFolder(ctx, folder, folder+" 2"); err != nil {
			t.Errorf("%s: %v", folder, err)
		}
		if _, err := files.RecycleFolder(ctx, folder+" 2"); err != nil {
			t.Errorf("%s: %v", folder, err)
		}
	}
	if got, _ := fake.Has(docs + "/Open/100%.txt"); string(got) != "another" {
		t.Errorf("another file is %q", got)
	}
	quiet(t, fake, 2*len(names), 2*len(names), len(names))
}

// TestForbiddenWords reads the program itself. These requests delete for good, or without looking, and nothing here has a use for them.
func TestForbiddenWords(t *testing.T) {
	words := regexp.MustCompile(`(?i)deleteobject|deletewithparameters|startdelete|deleteall|/recycle\(|"bypass`)
	methods := regexp.MustCompile(`"DELETE"|MethodDelete|"MOVE"|"COPY"|"PROPPATCH"`)
	read := 0
	for _, top := range []string{"../../internal", "../../cmd"} {
		if err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			// The fake one knows them, so that it can refuse them.
			if err == nil && d.IsDir() && d.Name() == "fakepoint" {
				return fs.SkipDir
			}
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			text, err := os.ReadFile(p)
			read++
			for i, line := range strings.Split(string(text), "\n") {
				if strings.Contains(filepath.ToSlash(p), "internal/tray/") {
					// Windows calls it so when a program lets go of a brush or a font. That is the one line with the name.
					line = strings.Replace(line, `gdi.NewProc("DeleteObject")`, "", 1)
				}
				if words.MatchString(line) || strings.Contains(filepath.ToSlash(p), "internal/sharepoint/") && methods.MatchString(line) {
					t.Errorf("%s:%d: %s", p, i+1, strings.TrimSpace(line))
				}
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
	if read < 50 {
		t.Errorf("only %d files were read", read)
	}
}
