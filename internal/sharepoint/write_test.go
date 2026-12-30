package sharepoint

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// opened is the library of the tests with one folder that is open for changes.
func opened(t *testing.T) (*fakepoint.Server, *Files) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	files.Allow([]string{"Quarter 4"})
	return fake, files
}

// small has files go out in pieces that are large only in the real world.
func small(t *testing.T) {
	a, b, c := whole, piece, tail
	whole, piece, tail = 2000, 1000, 100
	t.Cleanup(func() { whole, piece, tail = a, b, c })
}

// put sends a file and forgets how far it got.
func put(l *Files, p, content, base string) (string, error) {
	// A server that never answers is a fault of the test.
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	return l.Put(ctx, p, strings.NewReader(content), int64(len(content)), base, new(drive.Part), func() {})
}

func TestNothingOutsideTheOpenFolderIsChanged(t *testing.T) {
	fake, files := opened(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	outside := []string{"", "Quarter 4", "x.txt", "Notes.txt", "Quarter 3/x.txt", "Quarter 4x/x.txt", "quarter 4/x.txt", "Quarter 4/../x.txt", "Quarter 4/../../x", "/Quarter 4/x",
		"Quarter 4//x", "./Quarter 4/x", "Quarter 4/", "Quarter 4/.", "Quarter 4/..", "Quarter 4/a/../../x"}
	for _, p := range outside {
		if _, err := put(files, p, "x", ""); !errors.Is(err, drive.ErrClosed) {
			t.Errorf("a file at %q: %v", p, err)
		}
		if _, err := put(files, p, "x", `"{0},1"`); !errors.Is(err, drive.ErrClosed) {
			t.Errorf("a version of %q: %v", p, err)
		}
		if err := files.MakeFolder(ctx, p); !errors.Is(err, drive.ErrClosed) {
			t.Errorf("a folder at %q: %v", p, err)
		}
		if _, err := files.piece(ctx, p, "StartUpload", new(drive.Part), strings.NewReader("x"), 1, nil); !errors.Is(err, drive.ErrClosed) {
			t.Errorf("a piece of %q: %v", p, err)
		}
	}
	// A permit is good for what it was made for, and for nothing else.
	may, err := files.permit(saves, http.MethodPut, escape(docs+"/Quarter 4/x.txt"), "Quarter 4/x.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []request{
		{method: http.MethodPut, target: escape(docs + "/x.txt"), may: may},
		{method: http.MethodDelete, target: may.target, may: may},
		{method: "MOVE", target: may.target, may: may},
	} {
		if _, err := files.server.ask(ctx, r); err == nil {
			t.Errorf("%s %s went out", r.method, r.target)
		}
	}
	files.Allow(nil)
	if _, err := put(files, "Quarter 4/x.txt", "x", ""); !errors.Is(err, drive.ErrClosed) {
		t.Errorf("a folder that was closed again: %v", err)
	}
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests went out that change something", n)
	}
	files.Allow([]string{""})
	if _, err := put(files, "x.txt", "x", ""); err != nil {
		t.Errorf("the whole library is open: %v", err)
	}
}

func TestAFileOnlyTakesThePlaceOfTheVersionItBeganWith(t *testing.T) {
	fake, files := opened(t)
	const p = "Quarter 4/Plan #1 100% [new] & 'a' 회의.txt"
	first, err := put(files, p, "one", "")
	if err != nil || first == "" {
		t.Fatal(first, err)
	}
	if _, err := put(files, p, "other", ""); !errors.Is(err, drive.ErrConflict) {
		t.Errorf("a new file over one that is there: %v", err)
	}
	if _, err := put(files, strings.ToUpper(p[:len("Quarter 4/")+4])[len("Quarter 4/"):], "x", ""); !errors.Is(err, drive.ErrClosed) {
		t.Errorf("%v", err)
	}
	second, err := put(files, p, "two", first)
	if err != nil || second == first {
		t.Fatal(second, err)
	}
	if _, err := put(files, p, "three", first); !errors.Is(err, drive.ErrConflict) {
		t.Errorf("an old version: %v", err)
	}
	if got, _ := fake.Has(docs + "/" + p); string(got) != "two" {
		t.Errorf("it has %q", got)
	}
	if e, err := files.Stat(t.Context(), p); err != nil || e.ETag != second || e.Size != 3 || e.Name != "Plan #1 100% [new] & 'a' 회의.txt" {
		t.Errorf("%+v %v", e, err)
	}
	if _, err := files.Stat(t.Context(), "Quarter 4/none"); !errors.Is(err, drive.ErrNotFound) {
		t.Errorf("a file that is not there: %v", err)
	}
	if _, err := put(files, "Quarter 4/none", "x", second); err == nil {
		t.Error("a version of a file that is not there")
	}
	if _, err := put(files, "Quarter 4/no folder/x", "x", ""); !errors.Is(err, drive.ErrConflict) {
		t.Errorf("a file in a folder that is not there: %v", err)
	}
	if tag, err := put(files, "Quarter 4/nothing", "", ""); err != nil || tag == "" {
		t.Errorf("an empty file: %v", err)
	}
}

// TestAnotherFileHasTheName: somebody deletes a file, or gives it another name, and puts a new one there. The server has no words for that, and answers
// as if it was broken.
func TestAnotherFileHasTheName(t *testing.T) {
	const p = "Quarter 4/Plan.txt"
	for _, renamed := range []bool{true, false} {
		fake, files := opened(t)
		tag, err := put(files, p, "one", "")
		if err != nil {
			t.Fatal(err)
		}
		if renamed && !fake.Move(docs+"/"+p, docs+"/Quarter 4/Old.txt") || !renamed && !fake.Recycle(docs+"/"+p) {
			t.Fatal("it is not there")
		}
		fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("hers")})
		if _, err := put(files, p, "two", tag); !errors.Is(err, drive.ErrConflict) {
			t.Errorf("renamed %v: %v", renamed, err)
		}
		if got, _ := fake.Has(docs + "/" + p); string(got) != "hers" {
			t.Errorf("renamed %v: it has %q", renamed, got)
		}
	}
	// When it is the same file, the server has a trouble of its own.
	fake, files := opened(t)
	tag, err := put(files, p, "one", "")
	if err != nil {
		t.Fatal(err)
	}
	fake.Break(fakepoint.Faults{Fail: 100, With: http.StatusInternalServerError, Changing: true})
	if _, err := put(files, p, "two", tag); err == nil || errors.Is(err, drive.ErrConflict) {
		t.Errorf("the server is broken: %v", err)
	}
}

// TestAServerInTrouble has one that fails, and does not say either what is there. It has not refused anything then, and what waits is tried again
// soon.
func TestAServerInTrouble(t *testing.T) {
	t.Parallel()
	const p = "Quarter 4/Plan.txt"
	fake, files := opened(t)
	tag, err := put(files, p, "one", "")
	if err != nil {
		t.Fatal(err)
	}
	fake.Break(fakepoint.Faults{Fail: 100, With: http.StatusInternalServerError})
	if _, err := put(files, p, "two", tag); !errors.Is(err, drive.ErrOffline) || errors.Is(err, drive.ErrRefused) {
		t.Errorf("the server answers nothing: %v", err)
	}
}

func TestAFolderIsMadeOnce(t *testing.T) {
	_, files := opened(t)
	ctx := context.Background()
	for p, want := range map[string]error{"Quarter 4/a": nil, "Quarter 4/empty.csv": drive.ErrExists, "Quarter 4/x/y": drive.ErrNotFound} {
		if err := files.MakeFolder(ctx, p); !errors.Is(err, want) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := files.MakeFolder(ctx, "Quarter 4/a"); !errors.Is(err, drive.ErrExists) {
		t.Errorf("a second time: %v", err)
	}
	if e, err := files.Stat(ctx, "Quarter 4/a"); err != nil || !e.Folder {
		t.Errorf("%+v %v", e, err)
	}
}

// text of many letters, no two parts of which are the same.
func long(n int) string {
	r, b := rand.New(rand.NewPCG(1, uint64(n))), make([]byte, n)
	for i := range b {
		b[i] = byte('a' + r.IntN(26))
	}
	return string(b)
}

func TestALargeFileGoesOutInPieces(t *testing.T) {
	small(t)
	fake, files := opened(t)
	const p = "Quarter 4/it's large.bin"
	first := ""
	for _, n := range []int{2001, 3000, 3100, 3101, 4500, 10_000} {
		content := long(n)
		tag, err := put(files, p, content, first)
		if err != nil {
			t.Fatal(n, err)
		}
		if got, _ := fake.Has(docs + "/" + p); string(got) != content {
			t.Errorf("%d: other bytes than were sent", n)
		}
		if e, _ := files.Stat(t.Context(), p); e.ETag != tag {
			t.Errorf("%d: the tag is %s, and it said %s", n, e.ETag, tag)
		}
		first = tag
	}
	if _, err := put(files, p, long(5000), `"{0},1"`); !errors.Is(err, drive.ErrConflict) {
		t.Errorf("over another version: %v", err)
	}
	if _, err := put(files, p, long(5000), ""); !errors.Is(err, drive.ErrConflict) {
		t.Errorf("a new one over it: %v", err)
	}
	if got, _ := fake.Has(docs + "/" + p); string(got) != long(10_000) {
		t.Error("it changed all the same")
	}
}

// TestALargeFileFarDown has files in folders so deep that the path does not fit into the address of a piece any more.
func TestALargeFileFarDown(t *testing.T) {
	small(t)
	fake, files := opened(t)
	odd := "it's 100% & more + =@f, #1 [회의록] 😀 "
	for _, name := range []string{"x", odd} {
		// 400 is all that SharePoint takes. The last ones that fit into the address, and the first that do not, are among these.
		for n := 180; n <= 400; n += 11 {
			folder := docs + "/Quarter 4/" + strings.Repeat("deep ", 20) + "down"
			fake.Folder(folder)
			p := folder + "/" + name
			p += strings.Repeat("y", max(n-len(utf16.Encode([]rune(p)))-3, 0)) + ".bin"
			at, content := strings.TrimPrefix(p, docs+"/"), long(4000+n)
			tag, err := put(files, at, content, "")
			if err != nil {
				t.Errorf("a path with %d characters: %v", n, err)
				continue
			}
			if got, _ := fake.Has(p); string(got) != content {
				t.Errorf("a path with %d characters: other bytes than were sent", n)
			}
			if _, err := put(files, at, long(5000), tag); err != nil {
				t.Errorf("the next version at a path with %d characters: %v", n, err)
			}
		}
	}
}

func TestALargeFileGoesOnWhereItWas(t *testing.T) {
	small(t)
	fake, files := opened(t)
	const p = "Quarter 4/large.bin"
	content, part, kept := long(9500), new(drive.Part), drive.Part{}
	send := func(ctx context.Context) error {
		_, err := files.Put(ctx, p, strings.NewReader(content), int64(len(content)), "", part, func() { kept = *part })
		return err
	}
	// The program ends in the middle.
	ctx, end := context.WithCancel(t.Context())
	_, err := files.Put(ctx, p, strings.NewReader(content), int64(len(content)), "", part, func() {
		if kept = *part; part.Sent == 4000 {
			end()
		}
	})
	if err == nil || kept.Sent != 4000 {
		t.Fatal(err, kept)
	}
	if got, there := fake.Has(docs + "/" + p); !there || len(got) != 0 {
		t.Errorf("somebody could see %d bytes of it", len(got))
	}
	fake.Counts()
	part = &kept
	part = &drive.Part{ID: kept.ID, Sent: kept.Sent, Tag: kept.Tag}
	if err := send(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := fake.Counts()["piece"]; n != 7 {
		t.Errorf("%d pieces, where 7 were left", n)
	}
	if got, _ := fake.Has(docs + "/" + p); string(got) != content {
		t.Error("other bytes than were sent")
	}
}

func TestALargeFileBeginsAnewWhenTheServerForgotIt(t *testing.T) {
	small(t)
	fake, files := opened(t)
	const p = "Quarter 4/large.bin"
	content, part, forgot := long(9500), new(drive.Part), 0
	tag, err := files.Put(t.Context(), p, strings.NewReader(content), int64(len(content)), "", part, func() {
		if part.Sent == 4000 && forgot == 0 {
			forgot++
			fake.ForgetUploads()
			fake.EndTokens()
		}
	})
	if err != nil || tag == "" || forgot != 1 {
		t.Fatal(tag, err, forgot)
	}
	if got, _ := fake.Has(docs + "/" + p); string(got) != content {
		t.Error("other bytes than were sent")
	}
}

func TestALargeFileDoesNotTakeThePlaceOfWhatSomebodySavedMeanwhile(t *testing.T) {
	small(t)
	fake, files := opened(t)
	const p = "Quarter 4/large.bin"
	tag, err := put(files, p, "short", "")
	if err != nil {
		t.Fatal(err)
	}
	part, content := new(drive.Part), long(9500)
	_, err = files.Put(t.Context(), p, strings.NewReader(content), int64(len(content)), tag, part, func() {
		if part.Sent == 4000 {
			fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
		}
	})
	if !errors.Is(err, drive.ErrConflict) {
		t.Error(err)
	}
	if got, _ := fake.Has(docs + "/" + p); string(got) != "theirs" {
		t.Errorf("it has %q", got)
	}
}

// busy answers the first request that has these words in it with 429, and does something meanwhile.
type busy struct {
	http.RoundTripper
	words string
	then  func()
}

func (b *busy) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.then == nil || !strings.Contains(r.Method+" "+r.URL.String(), b.words) {
		return b.RoundTripper.RoundTrip(r)
	}
	if r.Body != nil {
		r.Body.Close()
	}
	b.then()
	b.then = nil
	return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"0"}}, Body: http.NoBody, Request: r}, nil
}

// TestSomebodySavesWhileTheLastPieceWaits has the server too busy for the piece that makes the version, which does not say what
// it takes the place of.
func TestSomebodySavesWhileTheLastPieceWaits(t *testing.T) {
	hurry(t, 0)
	small(t)
	for _, others := range []bool{true, false} {
		fake, files := opened(t)
		const p = "Quarter 4/large.bin"
		tag, err := put(files, p, "short", "")
		if err != nil {
			t.Fatal(err)
		}
		files.server.http.Transport = &busy{files.server.http.Transport, "FinishUpload", func() {
			if others {
				fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
			}
		}}
		content := long(9500)
		_, err = put(files, p, content, tag)
		got, _ := fake.Has(docs + "/" + p)
		if others && (!errors.Is(err, drive.ErrConflict) || string(got) != "theirs") {
			t.Errorf("%v, and it has %.20q", err, got)
		}
		if !others && (err != nil || string(got) != content) {
			t.Errorf("%v, and it has %.20q", err, got)
		}
	}
}

// fill takes all places for changes. The function that it returns gives them back.
func (c *Server) fill() (free func()) {
	doors := []chan struct{}{c.writes, c.hurried}
	for _, door := range doors {
		for range cap(door) {
			door <- struct{}{}
		}
	}
	return func() {
		for _, door := range doors {
			for range cap(door) {
				<-door
			}
		}
	}
}

// TestAChangeThatSomebodyWaitsFor has uploads take their places, and wait there for their turn. A change that somebody waits for has another
// one, and one that nobody waits for does not take that.
func TestAChangeThatSomebodyWaitsFor(t *testing.T) {
	_, files := opened(t)
	for range cap(files.server.writes) {
		files.server.writes <- struct{}{}
	}
	ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stop()
	if err := files.MakeFolder(drive.Yielding(ctx, func() bool { return true }), "Quarter 4/later"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("nobody waits for it: %v", err)
	}
	if err := files.MakeFolder(t.Context(), "Quarter 4/now"); err != nil {
		t.Errorf("somebody waits for it: %v", err)
	}
}

// TestSomebodySavesWhileTheLastPieceHasNoPlace has other uploads take all places before the last piece.
func TestSomebodySavesWhileTheLastPieceHasNoPlace(t *testing.T) {
	small(t)
	fake, files := opened(t)
	const p = "Quarter 4/large.bin"
	tag, err := put(files, p, "short", "")
	if err != nil {
		t.Fatal(err)
	}
	part, content := new(drive.Part), long(9500)
	_, err = files.Put(t.Context(), p, strings.NewReader(content), int64(len(content)), tag, part, func() {
		if part.Sent < int64(len(content))-tail {
			return
		}
		free := files.server.fill()
		go func() {
			time.Sleep(200 * time.Millisecond)
			fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
			free()
		}()
	})
	if got, _ := fake.Has(docs + "/" + p); !errors.Is(err, drive.ErrConflict) || string(got) != "theirs" {
		t.Errorf("%v, and it has %.20q", err, got)
	}
}

// TestAFolderIsClosedWhileAChangeWaits has the server too busy for a file, and somebody closes its folder before the next try.
func TestAFolderIsClosedWhileAChangeWaits(t *testing.T) {
	hurry(t, 0)
	fake, files := opened(t)
	files.server.http.Transport = &busy{files.server.http.Transport, "PUT ", func() { files.Allow(nil) }}
	if _, err := put(files, "Quarter 4/x.txt", "x", ""); !errors.Is(err, drive.ErrClosed) {
		t.Error(err)
	}
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests went out that change something", n)
	}
}

func TestWhatTheServerSaysAboutAChange(t *testing.T) {
	hurry(t, 0)
	small(t)
	fake, files := opened(t)
	tag, err := put(files, "Quarter 4/a.txt", "a", "")
	if err != nil {
		t.Fatal(err)
	}
	fake.Lock(docs+"/Quarter 4/a.txt", true)
	for _, content := range []string{"b", long(3000)} {
		if _, err := put(files, "Quarter 4/a.txt", content, tag); !errors.Is(err, drive.ErrLocked) {
			t.Errorf("somebody has it open: %v", err)
		}
	}
	fake.Break(fakepoint.Faults{Full: true})
	if _, err := put(files, "Quarter 4/b.txt", "b", ""); !errors.Is(err, drive.ErrFull) {
		t.Errorf("no room: %v", err)
	}
	fake.Break(fakepoint.Faults{Busy: 2, RetryAfter: "0"})
	if _, err := put(files, "Quarter 4/c.txt", "ccc", ""); err != nil {
		t.Errorf("a server that is busy for a moment: %v", err)
	}
	if got, _ := fake.Has(docs + "/Quarter 4/c.txt"); string(got) != "ccc" {
		t.Errorf("the second try sent %q", got)
	}
	fake.Close(docs+"/Quarter 4", true)
	if _, err := put(files, "Quarter 4/d.txt", "d", ""); !errors.Is(err, drive.ErrDenied) {
		t.Errorf("no right to: %v", err)
	}
	fake.Close(docs+"/Quarter 4", false)
	fake.SignOut()
	for _, content := range []string{"b", long(3000)} {
		if _, err := put(files, "Quarter 4/e.txt", content, ""); !errors.Is(err, drive.ErrSignedOut) {
			t.Errorf("signed out: %v", err)
		}
	}
}

func TestAChangeGoesOnAfterASignIn(t *testing.T) {
	small(t)
	fake, c, s := start(t)
	files := c.Files(docs, "/sites/finance")
	files.Allow([]string{"Quarter 4"})
	c.Help = func() <-chan struct{} {
		over := make(chan struct{})
		if err := s.Save(c.Host, "FedAuth="+fake.SignIn()); err != nil {
			t.Error(err)
		}
		close(over)
		return over
	}
	for i, content := range []string{"b", long(3000)} {
		fake.SignOut()
		if _, err := put(files, fmt.Sprintf("Quarter 4/%d.txt", i), content, ""); err != nil {
			t.Error(err)
		}
	}
}

func TestNamesThatSharePointDoesNotTake(t *testing.T) {
	_, files := opened(t)
	for _, p := range []string{"Plan.docx", "a/b/c", "한글 #1 100% [x] & + ~ 'a'.txt", ".profile", "~x", "COM.txt", "COM10", "console", "a/Forms", "forms.txt", "a.lock", ".locks", strings.Repeat("가", 255)} {
		if err := files.Fits(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"a:b", "a*", "a?", "a|b", "a<b", `a"b`, `a\b`, " a", "a ", "a.", "a/ b/c", "CON", "nul.txt", "Com1", "LPT9.x", "x_vti_y", "Forms", "forms/a.txt", ".lock", "a/.LOCK", "a\x01", "a\xff", "", "a//b", ".."} {
		if err := files.Fits(p); !errors.Is(err, drive.ErrName) {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{strings.Repeat("a", 256), strings.Repeat("abcdefghi/", 40) + "a"} {
		if err := files.Fits(p); !errors.Is(err, drive.ErrLong) {
			t.Errorf("%d letters: %v", len(p), err)
		}
	}
}

func TestTheStandInWritesIntoDocuments(t *testing.T) {
	// The real one does, and what is built on this has to get along with it.
	fake, files := opened(t)
	var doc bytes.Buffer
	z := zip.NewWriter(&doc)
	w, _ := z.Create("word/document.xml")
	fmt.Fprint(w, "<w/>")
	z.Close()
	if _, err := put(files, "Quarter 4/a.docx", doc.String(), ""); err != nil {
		t.Fatal(err)
	}
	got, _ := fake.Has(docs + "/Quarter 4/a.docx")
	r, err := zip.NewReader(bytes.NewReader(got), int64(len(got)))
	if err != nil || len(got) <= doc.Len() || !slices.ContainsFunc(r.File, func(f *zip.File) bool { return f.Name == "word/document.xml" }) {
		t.Errorf("%d bytes became %d: %v", doc.Len(), len(got), err)
	}
}

// between puts something between the program and the server, as the proxy of a company is that looks into everything.
func between(t *testing.T, does func(w http.ResponseWriter, r *http.Request, next http.Handler)) (*fakepoint.Server, *Server, *Files) {
	t.Helper()
	fake := fakepoint.New().Sample().Abroad()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { does(w, r, fake) }))
	t.Cleanup(web.Close)
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	if err := s.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	c := NewServer(web.URL, s, "test")
	files := c.Files(docs, "/sites/finance")
	files.Allow([]string{"Quarter 4"})
	return fake, c, files
}

// TestSomethingElseSaysYes has something on the way answer changes, which SharePoint never gets then.
func TestSomethingElseSaysYes(t *testing.T) {
	for _, kind := range []string{"text/html", "text/plain", "application/json", "", "a page with an ETag"} {
		fake, _, files := between(t, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			if r.Method != http.MethodPut && r.Method != "MKCOL" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header()["Content-Type"] = nil
			switch kind {
			case "":
			case "a page with an ETag":
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("ETag", `"5f3c-61a8b2"`)
			default:
				w.Header().Set("Content-Type", kind)
			}
			fmt.Fprint(w, "Your company has looked at this.")
		})
		before, err := files.Stat(t.Context(), "Quarter 4/empty.csv")
		if err != nil {
			t.Fatal(err)
		}
		if tag, err := put(files, "Quarter 4/empty.csv", "what a person saved", before.ETag); err == nil {
			t.Errorf("%q: a new version counts as sent, as %s", kind, tag)
		}
		if tag, err := put(files, "Quarter 4/new.txt", "what a person saved", ""); err == nil || errors.Is(err, drive.ErrNotFound) {
			t.Errorf("%q: a new file counts as sent, as %s: %v", kind, tag, err)
		}
		if err := files.MakeFolder(t.Context(), "Quarter 4/x"); err == nil || errors.Is(err, drive.ErrNotFound) {
			t.Errorf("%q: a folder counts as made: %v", kind, err)
		}
		if data, _ := fake.Has(docs + "/Quarter 4/empty.csv"); len(data) != 0 {
			t.Errorf("%q: the server has it after all: %q", kind, data)
		}
	}
}

// TestAListingOfNothing has answers in the right form that are not about the folder. An empty folder would be a lie, and so would a
// file that is not there.
func TestAListingOfNothing(t *testing.T) {
	for name, inside := range map[string]string{"empty": "", "another folder": `<D:response><D:href>/sites/other</D:href></D:response>`} {
		_, _, files := between(t, func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
			w.Header().Set("Content-Type", "text/xml")
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprintf(w, `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:">%s</D:multistatus>`, inside)
		})
		if all, err := files.List(t.Context(), "Quarter 4"); err == nil || errors.Is(err, drive.ErrNotFound) {
			t.Errorf("%s: the folder looks as if it had %d files in it: %v", name, len(all), err)
		}
		if _, err := files.Stat(t.Context(), "Notes.txt"); name == "empty" && (err == nil || errors.Is(err, drive.ErrNotFound)) {
			t.Errorf("%s: a file: %v", name, err)
		}
	}
}

// TestAPauseEnds has the server name pauses that nobody would wait for.
func TestAPauseEnds(t *testing.T) {
	for says, most := range map[string]time.Duration{"120": 2 * time.Minute, "4000000000": time.Hour, "9223372037": time.Hour, "9223372036854775807": time.Hour, "Fri, 31 Dec 2099 23:59:59 GMT": time.Hour} {
		c := NewServer("https://contoso.sharepoint.com", &Sessions{}, "test")
		c.beQuiet(says, 0)
		if rests := c.Resting(); rests > most || rests < most-time.Minute {
			t.Errorf("%s: nothing goes out for %s", says, rests)
		}
	}
}
