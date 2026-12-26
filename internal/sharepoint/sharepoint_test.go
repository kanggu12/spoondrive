package sharepoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

const docs = "/sites/finance/Shared Documents"

// start runs a fake server and signs in to it.
func start(t *testing.T) (*fakepoint.Server, *Server, *Sessions) {
	t.Helper()
	fake := fakepoint.New().Sample().Abroad()
	web := httptest.NewServer(fake)
	t.Cleanup(web.Close)
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	if err := s.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	return fake, NewServer(web.URL, s, "test"), s
}

// hurry makes reads give up soon, for tests in which nobody comes to help.
func hurry(t *testing.T, d time.Duration) {
	was := Patience
	Patience = d
	t.Cleanup(func() { Patience = was })
}

func TestListKeepsOddNames(t *testing.T) {
	_, c, _ := start(t)
	entries, err := c.Files(docs, "/sites/finance").List(context.Background(), "Quarter 3")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
		if e.Size == 0 || e.ETag == "" || e.Modified.IsZero() || e.Folder {
			t.Errorf("%s has holes: %+v", e.Name, e)
		}
	}
	slices.Sort(names)
	if want := []string{"[draft] plan #2 100%.docx", "보고서 최종.pdf"}; !slices.Equal(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}

func TestReadGivesTheRightPart(t *testing.T) {
	fake, c, _ := start(t)
	const name = "Quarter 3/[draft] plan #2 100%.docx"
	for _, f := range []fakepoint.Faults{{}, {WholeFile: true}, {Drop: 2}, {Busy: 2, RetryAfter: "0"}} {
		fake.Break(f)
		got, v, err := c.Files(docs, "/sites/finance").Read(context.Background(), name, 1<<20+3, 1<<20)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		if !bytes.Equal(got, fake.Bytes(docs+"/"+name, 1<<20+3, 1<<20)) {
			t.Errorf("%+v: other bytes than the file has", f)
		}
		if v.Size != 3<<20+17 {
			t.Errorf("%+v: size %d", f, v.Size)
		}
	}
}

func TestSignInPageIsNoFile(t *testing.T) {
	hurry(t, 0)
	fake, c, _ := start(t)
	fake.SignOut()
	fake.Break(fakepoint.Faults{PageForAll: true})
	files := c.Files(docs, "/sites/finance")
	if data, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); !errors.Is(err, drive.ErrSignedOut) {
		t.Errorf("read %q, %v", data, err)
	}
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrSignedOut) {
		t.Errorf("list: %v", err)
	}
}

func TestExpiredSignInAsksOnceAndGoesOnAfterTheNext(t *testing.T) {
	fake, c, s := start(t)
	files := c.Files(docs, "/sites/finance")
	fake.SignOut()
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrSignedOut) {
		t.Fatalf("list: %v", err)
	}
	if !c.SignedOut() {
		t.Error("nobody notices that the sign-in is over")
	}
	before := fake.Refused()
	// A program in the middle of a file, while its person signs in again.
	done := make(chan error)
	go func() {
		_, _, err := files.Read(context.Background(), "Notes.txt", 0, 28)
		done <- err
	}()
	time.Sleep(1500 * time.Millisecond)
	if n := fake.Refused(); n != before {
		t.Errorf("%d more requests with a sign-in that was refused", n-before)
	}
	if err := s.Save(c.Host, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the read did not go on: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the read still waits")
	}
	if c.SignedOut() {
		t.Error("still signed out")
	}
}

func TestClosedFolderIsNoSignOut(t *testing.T) {
	fake, c, _ := start(t)
	fake.Close(docs+"/Quarter 3", true)
	files := c.Files(docs, "/sites/finance")
	if _, err := files.List(context.Background(), "Quarter 3"); !errors.Is(err, drive.ErrDenied) {
		t.Errorf("folder: %v", err)
	}
	// The whole site closed: only the search can tell that the sign-in works.
	fake.Close("/sites/finance", true)
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrDenied) {
		t.Errorf("site: %v", err)
	}
	if c.SignedOut() {
		t.Error("a closed site counts as signed out")
	}
}

func TestPauseCountsForAll(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	fake.Break(fakepoint.Faults{Busy: 1, RetryAfter: "2"})
	begin := time.Now()
	go files.List(context.Background(), "")
	time.Sleep(300 * time.Millisecond)
	if c.Resting() == 0 {
		t.Error("the pause does not show")
	}
	// A request that comes during the pause waits as well.
	if _, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d < 2*time.Second {
		t.Errorf("a request went out after %s", d)
	}
}

func TestFewRequestsAtOnce(t *testing.T) {
	fake, c, _ := start(t)
	fake.Break(fakepoint.Faults{Slow: 30 * time.Millisecond})
	fake.Counts()
	files := c.Files("/sites/design/Assets", "/sites/design")
	done := make(chan error)
	for i := range 40 {
		go func() {
			_, _, err := files.Read(context.Background(), "film.mp4", int64(i)*1000, 1000)
			done <- err
		}()
	}
	for range 40 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if n := fake.Counts()["most"]; n > atOnce {
		t.Errorf("%d requests at once", n)
	}
}

func TestDiscover(t *testing.T) {
	fake, c, _ := start(t)
	fake.Close("/sites/hr", true)
	last := 0
	all, err := c.Discover(context.Background(), func(done, of int) {
		if done != last+1 || of != 4 {
			t.Errorf("%d of %d after %d", done, of, last)
		}
		last = done
	})
	// The closed site is told about, and does not hide the others.
	if !errors.Is(err, drive.ErrDenied) {
		t.Errorf("the closed site: %v", err)
	}
	var names []string
	for _, l := range all {
		names = append(names, l.Site+"/"+l.Title)
	}
	if want := []string{"Design/Assets", "Design/Documents", "Finance/Documents", "Finance/Reports", "서울 사무소/문서"}; !slices.Equal(names, want) {
		t.Errorf("got %q", names)
	}
	me, err := c.Me(context.Background(), "")
	if err != nil || me.Name != fakepoint.Person || me.Email != fakepoint.Email {
		t.Errorf("%+v %v", me, err)
	}
}

func TestALargeCompany(t *testing.T) {
	fake, c, _ := start(t)
	for i := range 2*page + 7 {
		web := fmt.Sprintf("/sites/s%04d", i)
		fake.Library(web, web, web+"/Shared Documents", "Documents")
	}
	sites, err := c.Sites(context.Background())
	if err != nil || len(sites) != 2*page+7+4 {
		t.Errorf("%d sites, %v", len(sites), err)
	}
}

func TestFormsStaysHidden(t *testing.T) {
	fake, c, _ := start(t)
	// Somebody's own folder of that name is not marked, but the fake marks by name. So only the
	// one that every library has is looked at here.
	fake.Put(docs+"/Formsheet/a.txt", fakepoint.File{Data: []byte("a")})
	entries, err := c.Files(docs, "/sites/finance").List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if slices.Contains(names, "Forms") || !slices.Contains(names, "Formsheet") {
		t.Errorf("got %q", names)
	}
}

func TestNothingIsEverChanged(t *testing.T) {
	fake, c, _ := start(t)
	for _, method := range []string{"PUT", "DELETE", "MOVE", "POST", "MKCOL", "PROPPATCH", "LOCK"} {
		if _, err := c.ask(context.Background(), method, escape(docs+"/Notes.txt"), nil, "", nil); err == nil {
			t.Errorf("%s went out", method)
		}
	}
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests that change something", n)
	}
}

func TestAServerThatLies(t *testing.T) {
	// Only a hostile or a broken server does these.
	var answer func(w http.ResponseWriter)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w) }))
	defer web.Close()
	s := &Sessions{}
	if err := s.Save(web.URL, "FedAuth=x"); err != nil {
		t.Fatal(err)
	}
	files := NewServer(web.URL, s, "test").Files("/sites/a/Docs", "/sites/a")

	answer = func(w http.ResponseWriter) {
		w.Header().Set("Content-Range", "bytes 0-99/1000")
		w.Header().Set("ETag", `"1"`)
		w.WriteHeader(http.StatusPartialContent)
		w.Write(make([]byte, 100))
	}
	if _, _, err := files.Read(t.Context(), "a", 100, 100); err == nil {
		t.Error("another part of the file was taken")
	}

	listing := func(size string) string {
		return `<D:multistatus xmlns:D="DAV:"><D:response><D:href>/sites/a/Docs/x</D:href><D:propstat><D:prop><D:resourcetype/><D:getcontentlength>` +
			size + `</D:getcontentlength></D:prop></D:propstat></D:response></D:multistatus>`
	}
	for size, want := range map[string]int{"1000": 1, "4611686018427387904": 0} {
		answer = func(w http.ResponseWriter) { w.WriteHeader(http.StatusMultiStatus); io.WriteString(w, listing(size)) }
		if got, err := files.List(t.Context(), ""); err != nil || len(got) != want {
			t.Errorf("a size of %s: %+v %v", size, got, err)
		}
	}

	asked := 0
	answer = func(w http.ResponseWriter) {
		asked++
		w.WriteHeader(http.StatusMultiStatus)
		for piece := make([]byte, 1<<20); ; {
			if _, err := w.Write(piece); err != nil {
				return
			}
		}
	}
	if _, err := files.List(t.Context(), ""); !errors.Is(err, errTooLong) || asked != 1 {
		t.Errorf("an endless listing: %v after %d requests", err, asked)
	}

	answer = func(w http.ResponseWriter) { io.WriteString(w, "{\"Title\":\"Mal\\u001b]0;x\\u0007lory\\u009b31m\"}") }
	if me, err := NewServer(web.URL, s, "test").Me(t.Context(), ""); err != nil || me.Name != "Mal]0;xlory31m" {
		t.Errorf("a name with codes for the terminal: %q %v", me.Name, err)
	}
}

func TestTry(t *testing.T) {
	fake, c, _ := start(t)
	good := "FedAuth=" + fake.SignIn()
	if p, err := Try(context.Background(), c.Host, good, "test"); err != nil || p.Email != fakepoint.Email {
		t.Errorf("%+v %v", p, err)
	}
	if _, err := Try(context.Background(), c.Host, "FedAuth=77u/old", "test"); !errors.Is(err, drive.ErrSignedOut) {
		t.Errorf("an old cookie: %v", err)
	}
	// The first site of a company is often closed.
	fake.Close("/", true)
	if _, err := Try(context.Background(), c.Host, good, "test"); err != nil {
		t.Errorf("a closed first site: %v", err)
	}
}

func TestSharedLink(t *testing.T) {
	_, c, _ := start(t)
	link := SharedLink(c.Host + "/:f:/s/finance/EhT0c?e=abc")
	if link == nil {
		t.Fatal("not taken for a link")
	}
	to, err := c.Resolve(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	l, err := ParseLibrary(to)
	if err != nil || l.Root != docs {
		t.Fatalf("%+v %v", l, err)
	}
	found, err := c.Look(context.Background(), l)
	if err != nil || found.Site != "Finance" || found.Web != "/sites/finance" {
		t.Errorf("%+v %v", found, err)
	}
}

func TestAddresses(t *testing.T) {
	for raw, want := range map[string]string{
		"contoso":                              "https://contoso.sharepoint.com",
		"contoso.sharepoint.com":               "https://contoso.sharepoint.com",
		"https://Contoso.sharepoint.com/sites": "https://contoso.sharepoint.com",
		"http://127.0.0.1:8080/x":              "http://127.0.0.1:8080",
		"http://contoso.sharepoint.com":        "",
		"https://[::1]:8443/x":                 "https://[::1]:8443",
		// Nothing that means something to a shell. PowerShell ends a text at typographic quotes too.
		"https://contoso.sharepoint.com’;calc;’/sites": "",
		"https://contoso$(id).sharepoint.com":          "",
		"https://contoso;id":                           "",
		"minji@contoso.com":                            "",
		"finance/doc":                                  "",
		"contoso.sharepoint.com/sites/finance":         "https://contoso.sharepoint.com",
		"--help":                                       "",
		"":                                             "",
	} {
		if got, err := ParseHost(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", raw, got, err)
		}
	}
	id := url.QueryEscape("/sites/finance/Shared Documents/Quarter 3")
	for raw, want := range map[string]string{
		"https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=" + id:         "/sites/finance/Shared Documents/Quarter 3",
		"https://contoso.sharepoint.com/sites/finance/Shared%20Documents/":                                     "/sites/finance/Shared Documents",
		"https://contoso.sharepoint.com/sites/finance/shared%20documents/forms/allitems.aspx?ID=" + id:         "/sites/finance/Shared Documents/Quarter 3",
		"https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Forms/AllItems.aspx?RootFolder=" + id: "/sites/finance/Shared Documents/Quarter 3",
		"https://contoso-my.sharepoint.com/my?id=" + id:                                                        "/sites/finance/Shared Documents/Quarter 3",
		"https://contoso-my.sharepoint.com/personal/minji/_layouts/15/onedrive.aspx?id=" + id:                  "/sites/finance/Shared Documents/Quarter 3",
		"https://contoso.sharepoint.com/sites/a/../b/Docs":                                                     "/sites/b/Docs",
		"https://contoso.sharepoint.com/":                                                                      "",
		"https://contoso.sharepoint.com’;calc;’/sites/a/Docs":                                                  "",
	} {
		l, err := ParseLibrary(raw)
		if l.Root != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", raw, l.Root, err)
		}
	}
}

func TestSessionsAreOnlyForTheirOwner(t *testing.T) {
	_, c, s := start(t)
	assertMode(t, s.Path, 0o600)
	sent, _ := s.Cookie(c.Host)
	// A renewal that comes after a new sign-in must not undo it.
	if err := s.Save(c.Host, "FedAuth=new"); err != nil {
		t.Fatal(err)
	}
	if err := s.renew(c.Host, sent, map[string]string{"FedAuth": "late"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Cookie(c.Host); got != "FedAuth=new" {
		t.Errorf("got %q", got)
	}
}

func TestShortFaultsPass(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	for _, status := range []int{408, 500, 502, 503, 504} {
		fake.Break(fakepoint.Faults{Fail: 1, With: status, RetryAfter: "0"})
		if _, err := files.List(context.Background(), ""); err != nil {
			t.Errorf("%d, and then a listing: %v", status, err)
		}
		fake.Break(fakepoint.Faults{Fail: 1, With: status, RetryAfter: "0"})
		if data, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); err != nil || len(data) != 28 {
			t.Errorf("%d, and then a read: %v", status, err)
		}
	}
	// One that stays is about this file. Nobody waits two minutes for it.
	fake.Break(fakepoint.Faults{Fail: 100, With: 500})
	began := time.Now()
	if _, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); err == nil || errors.Is(err, drive.ErrOffline) || time.Since(began) > 10*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

func TestSilentServer(t *testing.T) {
	fake, c, _ := start(t)
	c.silence = 300 * time.Millisecond
	files := c.Files(docs, "/sites/finance")
	fake.Break(fakepoint.Faults{Mute: 1})
	began := time.Now()
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrOffline) || time.Since(began) > 2*time.Second {
		t.Errorf("a listing: %v after %s", err, time.Since(began))
	}
	fake.Break(fakepoint.Faults{Mute: 1})
	if data, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); err != nil || len(data) != 28 {
		t.Errorf("a read: %v", err)
	}
	// Slow is not silent: 2 MB in 8 parts take four times as long as nothing may come.
	fake.Break(fakepoint.Faults{Crawl: 150 * time.Millisecond})
	if data, _, err := files.Read(context.Background(), "2026 budget.xlsx", 0, 2<<20); err != nil || len(data) != 2<<20 {
		t.Errorf("a slow read: %v", err)
	}
	if n := fake.Counts()["read"]; n != 3 {
		t.Errorf("%d requests, where 3 are enough", n)
	}
}

func TestLooksDoNotWaitForReaders(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	fake.Break(fakepoint.Faults{Mute: 10})
	for range 10 {
		go files.Read(ctx, "2026 budget.xlsx", 0, 2<<20)
	}
	time.Sleep(200 * time.Millisecond)
	fake.Break(fakepoint.Faults{})
	began := time.Now()
	if _, err := files.List(context.Background(), ""); err != nil || time.Since(began) > time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

func TestRefusalThatPasses(t *testing.T) {
	fake, c, s := start(t)
	c.anew = 200 * time.Millisecond
	files := c.Files(docs, "/sites/finance")
	cookie, err := s.Cookie(c.Host)
	if err != nil {
		t.Fatal(err)
	}
	// As when somebody leaves the network of the company, and comes back with the same sign-in.
	fake.SignOut()
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrSignedOut) {
		t.Fatal(err)
	}
	fake.Allow(cookie)
	time.Sleep(c.anew)
	if _, err := files.List(context.Background(), ""); err != nil || c.SignedOut() {
		t.Errorf("the same sign-in works again, and still: %v, signed out %v", err, c.SignedOut())
	}
}

func TestOnePatienceForAll(t *testing.T) {
	fake, c, _ := start(t)
	hurry(t, 1500*time.Millisecond)
	files := c.Files(docs, "/sites/finance")
	fake.SignOut()
	began := time.Now()
	if _, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); !errors.Is(err, drive.ErrSignedOut) || time.Since(began) < Patience {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	// The second time the kernel asks, and every other file: it has been long enough.
	began = time.Now()
	for range 10 {
		if _, _, err := files.Read(context.Background(), "2026 budget.xlsx", 0, 28); !errors.Is(err, drive.ErrSignedOut) {
			t.Error(err)
		}
	}
	if d := time.Since(began); d > 500*time.Millisecond {
		t.Errorf("10 more files took %s", d)
	}
}

func TestNoWordAboutTheSignIn(t *testing.T) {
	fake, c, _ := start(t)
	fake.Break(fakepoint.Faults{NoWord: true})
	fake.SignOut()
	_, err := c.Files(docs, "/sites/finance").List(context.Background(), "")
	if errors.Is(err, drive.ErrDenied) || !errors.Is(err, drive.ErrOffline) || c.SignedOut() {
		t.Errorf("%v, signed out %v", err, c.SignedOut())
	}
}

func TestPauseUntilATime(t *testing.T) {
	_, c, _ := start(t)
	c.beQuiet(time.Now().Add(20*time.Second).UTC().Format(http.TimeFormat), 0)
	if d := c.Resting(); d < 15*time.Second || d > 21*time.Second {
		t.Errorf("a pause of %s", d)
	}
}
