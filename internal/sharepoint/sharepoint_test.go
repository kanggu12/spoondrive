package sharepoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	if self := entries[0]; self.Name != "." || !self.Folder || !strings.Contains(self.ETag, "{") {
		t.Errorf("the folder itself is %+v", self)
	}
	var names []string
	for _, e := range entries[1:] {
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
	// A site in a site, and a name that would be something else in an address.
	fake.Library("/sites/finance/audit", "Audit", "/sites/finance/audit/100% #1", "100% #1")
	day := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	fake.Put("/sites/finance/audit/100% #1/deep/in/it.txt", fakepoint.File{Data: []byte("x"), Modified: day.AddDate(0, 0, -3), Mine: true})
	fake.Put("/sites/design/Assets/new.txt", fakepoint.File{Data: []byte("x"), Modified: day.AddDate(0, 0, 3)})
	all, err := c.Discover(context.Background(), func(int, int) {})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range all {
		names = append(names, l.Site+"/"+l.Title)
		if l.Web != path.Dir(l.Root) {
			t.Errorf("%s is in %q", l.Root, l.Web)
		}
		if mine := l.Site == "Audit"; mine == l.Edited.IsZero() || mine && !l.Edited.Equal(l.Changed) {
			t.Errorf("%s was edited %v and changed %v", l.Root, l.Edited, l.Changed)
		}
		if l.Root == "/sites/design/Assets" && !l.Changed.Equal(day.AddDate(0, 0, 3)) {
			t.Errorf("%s changed %v", l.Root, l.Changed)
		}
	}
	// What is closed to this person is not in there, and neither is what belongs to the sites or to somebody else.
	if want := []string{"Audit/100% #1", "Design/Assets", "Design/Documents", "Finance/Documents", "Finance/Reports", "서울 사무소/문서"}; !slices.Equal(names, want) {
		t.Errorf("got %q", names)
	}
	if n := fake.Counts()["api"]; n > 3 {
		t.Errorf("%d requests", n)
	}
	me, err := c.Me(context.Background(), "")
	if err != nil || me.Name != fakepoint.Person || me.Email != fakepoint.Email {
		t.Errorf("%+v %v", me, err)
	}
}

// TestWithoutTheSearch is a company whose search leaves out all libraries: the sites say what they have.
func TestWithoutTheSearch(t *testing.T) {
	fake, c, _ := start(t)
	fake.Close("/sites/hr", true)
	fake.Unlisted(true)
	last := 0
	all, err := c.Discover(context.Background(), func(done, of int) {
		if done != last+1 || of != 4 {
			t.Errorf("%d of %d after %d", done, of, last)
		}
		last = done
	})
	// The closed site is told about, and does not hide the others.
	if !errors.Is(err, drive.ErrDenied) || len(all) != 5 {
		t.Errorf("%d libraries, and the closed site: %v", len(all), err)
	}
}

// TestTheSiteOfAnAddress is about sites in other sites, which an address does not tell from folders.
func TestTheSiteOfAnAddress(t *testing.T) {
	fake, c, _ := start(t)
	fake.Library("/sites/finance/audit", "Audit", "/sites/finance/audit/It's 100%", "It's 100%")
	fake.Put("/sites/finance/audit/It's 100%/a b/c.txt", fakepoint.File{Data: []byte("x")})
	for p, want := range map[string]string{
		"/sites/finance/audit/It's 100%/a b": "/sites/finance/audit",
		"/sites/finance/audit":               "/sites/finance/audit",
		"/sites/finance/Shared Documents":    "/sites/finance",
		"/sites/finance":                     "/sites/finance",
	} {
		if got, err := c.Web(t.Context(), p); err != nil || got != want {
			t.Errorf("%s: %q, %v", p, got, err)
		}
	}
	if l, err := c.Look(t.Context(), Library{Host: c.Host, Root: "/sites/finance/audit/It's 100%/a b"}); err != nil || l.Site != "Audit" || l.Web != "/sites/finance/audit" {
		t.Errorf("%+v, %v", l, err)
	}
	// The outer site is closed to a person who may open the inner one.
	fake.Close("/sites/finance", true)
	if got, err := c.Web(t.Context(), "/sites/finance/audit"); err != nil || got != "/sites/finance/audit" {
		t.Errorf("with the outer site closed: %q, %v", got, err)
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
	before, last := fake.Counts()["api"], 0
	all, err := c.Discover(context.Background(), func(done, of int) {
		if done <= last || done > of {
			t.Errorf("%d of %d after %d", done, of, last)
		}
		last = done
	})
	roots := map[string]bool{}
	for _, l := range all {
		roots[l.Root] = true
	}
	// Each site has two in the search. One of them belongs to the site.
	if err != nil || len(all) != 2*page+7+6 || len(roots) != len(all) {
		t.Errorf("%d libraries, %d of them different, %v", len(all), len(roots), err)
	}
	if n := fake.Counts()["api"] - before; n > 7 {
		t.Errorf("%d requests", n)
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
		if _, err := c.ask(context.Background(), request{method: method, target: escape(docs + "/Notes.txt")}); err == nil {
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
	// A site that this person can open says who it is.
	if p, err := Try(context.Background(), c.Host, good, "test", "/sites/none", "/sites/finance"); err != nil || p.Email != fakepoint.Email {
		t.Errorf("a closed first site and an open one: %+v %v", p, err)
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

// TestDocuments reads the addresses that say which document it is only by its number, and leaves those alone that say where it is, or that have a code.
func TestDocuments(t *testing.T) {
	const number = "0f8fad5b-d9cb-469f-a165-70867728950e"
	for raw, want := range map[string]string{
		"https://contoso.sharepoint.com/sites/a/_layouts/15/Doc.aspx?sourcedoc=%7B0F8FAD5B-D9CB-469F-A165-70867728950E%7D&file=Plan.docx&action=default": "/sites/a " + number,
		"https://contoso.sharepoint.com/:w:/r/sites/a/_layouts/15/Doc.aspx?sourcedoc=%7B" + number + "%7D&file=100%&mobileredirect=true":                 "/sites/a " + number,
		"https://contoso.sharepoint.com/_layouts/15/WopiFrame.aspx?SourceDoc=" + number:                                                                  " " + number,
		"https://contoso.sharepoint.com/sites/a/_layouts/15/Doc.aspx?sourcedoc=%2Fsites%2Fa%2FDocs%2FPlan.docx":                                          " ",
		"https://contoso.sharepoint.com/sites/a/_layouts/15/Doc.aspx?sourcedoc='or'":                                                                     " ",
		"https://contoso.sharepoint.com/sites/a/Docs/Plan.docx?sourcedoc=" + number:                                                                      " ",
		"https://contoso.sharepoint.com/:w:/s/a/EhT0c?e=abc":                                                                                             " ",
	} {
		if web, id := Document(raw); web+" "+id != want {
			t.Errorf("%s: %q %q", raw, web, id)
		}
	}
	for raw, want := range map[string]bool{
		"https://contoso.sharepoint.com/:w:/s/a/EhT0c?e=abc":                true,
		"https://contoso-my.sharepoint.com/:x:/g/personal/minji/EhT0c?e=ab": true,
		"https://contoso.sharepoint.com/:w:/r/sites/a/Docs/Plan.docx":       false,
		"https://contoso.sharepoint.com/sites/a/Docs/:w:/r/x":               false,
	} {
		if got := SharedLink(raw) != nil; got != want {
			t.Errorf("%s has a code: %v", raw, got)
		}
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
		"contoso.sharepoint.us":                        "https://contoso.sharepoint.us",
		"contoso-my.sharepoint.cn":                     "https://contoso-my.sharepoint.cn",
		"https://teams.microsoft.com/l/channel/x":      "",
		"https://sharepoint.com":                       "",
		"https://contoso.sharepoint.com.example.com":   "",
		"https://contososharepoint.com":                "",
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
		// What "Copy link" gives for those who can open it already.
		"https://contoso.sharepoint.com/:w:/r/sites/a/Docs/Plan.docx?d=w1f0&csf=1&web=1&e=x": "/sites/a/Docs/Plan.docx",
		"https://contoso.sharepoint.com/:f:/r/sites/a/Docs/Quarter%203?csf=1&web=1&e=x":      "/sites/a/Docs/Quarter 3",
		"https://contoso.sharepoint.com/":                                                    "",
		"https://contoso.sharepoint.com’;calc;’/sites/a/Docs":                                "",
		// Without its folder, this would mean the whole library.
		"https://contoso.sharepoint.com/sites/a/Docs/Forms/AllItems.aspx?id=/sites/a/Docs/100% done":   "",
		"https://contoso.sharepoint.com/sites/a/Docs/Forms/AllItems.aspx?id=/sites/a/Docs/old;%20new":  "",
		"https://contoso.sharepoint.com/sites/a/Docs/Forms/AllItems.aspx?view=100%&id=/sites/a/Docs/x": "/sites/a/Docs/x",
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
	// The drive replaces the sign-in that has ended, and no other one.
	if done, err := s.Replace(c.Host, sent, "FedAuth=late"); done || err != nil {
		t.Errorf("replaced a newer one: %v %v", done, err)
	}
	if done, err := s.Replace(c.Host, "FedAuth=new", "FedAuth=newer"); !done || err != nil {
		t.Errorf("%v %v", done, err)
	}
	if err := s.Save(c.Host, ""); err != nil {
		t.Fatal(err)
	}
	if done, err := s.Replace(c.Host, "FedAuth=newer", "FedAuth=late"); done || err != nil {
		t.Errorf("signed in after a logout: %v %v", done, err)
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
	c.silence = time.Second
	files := c.Files(docs, "/sites/finance")
	fake.Break(fakepoint.Faults{Mute: 1})
	began := time.Now()
	if _, err := files.List(context.Background(), ""); !errors.Is(err, drive.ErrOffline) || time.Since(began) > 2*c.silence {
		t.Errorf("a listing: %v after %s", err, time.Since(began))
	}
	fake.Break(fakepoint.Faults{Mute: 1})
	if data, _, err := files.Read(context.Background(), "Notes.txt", 0, 28); err != nil || len(data) != 28 {
		t.Errorf("a read: %v", err)
	}
	// Slow is not silent: 2 MB in 8 parts take more than twice as long as nothing may come. Each part has time to
	// spare, as a busy machine can stand still for a moment.
	fake.Break(fakepoint.Faults{Crawl: 300 * time.Millisecond})
	if data, _, err := files.Read(context.Background(), "2026 budget.xlsx", 0, 2<<20); err != nil || len(data) != 2<<20 {
		t.Errorf("a slow read: %v", err)
	}
	if n := fake.Counts()["read"]; n != 3 {
		t.Errorf("%d requests, where 3 are enough", n)
	}
}

// TestNobodyThere is a network that swallows what is sent. A look into a folder waits for it once.
func TestNobodyThere(t *testing.T) {
	_, c, _ := start(t)
	var tried atomic.Int32
	c.http.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
		tried.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	if _, err := c.Files(docs, "/sites/finance").List(context.Background(), ""); !errors.Is(err, drive.ErrOffline) || tried.Load() != 1 {
		t.Errorf("%v after %d tries", err, tried.Load())
	}
}

// atOnceOrNever tells a request that found a seat from one that waits for others. Those get no answer here, and
// it would wait for a minute. The first takes a moment, and seconds on a machine with much to do.
const atOnceOrNever = 10 * time.Second

func TestLooksDoNotWaitForReaders(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	var readers sync.WaitGroup
	defer readers.Wait()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	fake.Break(fakepoint.Faults{Mute: 10})
	for range 10 {
		readers.Go(func() { _, _, _ = files.Read(ctx, "2026 budget.xlsx", 0, 2<<20) })
	}
	time.Sleep(200 * time.Millisecond)
	fake.Break(fakepoint.Faults{})
	began := time.Now()
	if _, err := files.List(context.Background(), ""); err != nil || time.Since(began) > atOnceOrNever {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

// TestSmallFilesPassLongOnes reads a small file while several programs read long ones with long requests.
func TestSmallFilesPassLongOnes(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	var readers sync.WaitGroup
	defer readers.Wait()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	fake.Break(fakepoint.Faults{Mute: reading})
	for range 2 * reading {
		readers.Go(func() { _, _, _ = files.Read(ctx, "2026 budget.xlsx", 0, 8<<20) })
	}
	time.Sleep(200 * time.Millisecond)
	fake.Break(fakepoint.Faults{})
	began := time.Now()
	if _, _, err := files.Read(context.Background(), "2026 budget.xlsx", 0, 1000); err != nil || time.Since(began) > atOnceOrNever {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

// TestTroubleIsOfAFile has one file wait for the server, and says so of this one and for as long only.
func TestTroubleIsOfAFile(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	const one = "2026 budget.xlsx"
	fake.Break(fakepoint.Faults{Fail: 1000, With: http.StatusBadGateway})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var reads sync.WaitGroup
	for range 2 {
		reads.Go(func() { _, _, _ = files.Read(ctx, one, 0, 1000) })
	}
	for end := time.Now().Add(20 * time.Second); files.Trouble(one) == nil && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if err := files.Trouble(one); !errors.Is(err, drive.ErrOffline) {
		t.Errorf("while it waits: %v", err)
	}
	if err := files.Trouble("other.txt"); err != nil {
		t.Errorf("of another: %v", err)
	}
	stop()
	reads.Wait()
	if err := files.Trouble(one); err != nil {
		t.Errorf("after it has ended: %v", err)
	}
}

// TestFoldersPassLongLists opens a folder and a file while the names in many libraries are being read.
func TestFoldersPassLongLists(t *testing.T) {
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	var lists sync.WaitGroup
	defer lists.Wait()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	fake.Break(fakepoint.Faults{Mute: 20})
	for range 20 {
		lists.Go(func() { _ = files.All(ctx, func([]drive.Item) {}) })
	}
	time.Sleep(200 * time.Millisecond)
	fake.Break(fakepoint.Faults{})
	began := time.Now()
	_, err := files.List(context.Background(), "")
	_, _, other := files.Read(context.Background(), "2026 budget.xlsx", 0, 1000)
	if err != nil || other != nil || time.Since(began) > atOnceOrNever {
		t.Errorf("%v, %v after %s", err, other, time.Since(began))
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

// TestAWindowWhileSignedOut has the sign-in end while nothing but a window asks. Nobody is asked for a new one because of that, and the
// refused one is tried again more rarely than for somebody who waits.
func TestAWindowWhileSignedOut(t *testing.T) {
	fake, c, s := start(t)
	hurry(t, time.Second)
	c.anew = 200 * time.Millisecond
	c.Help = func() <-chan struct{} { t.Error("it asks for help"); return nil }
	files, ctx := c.Files(docs, "/sites/finance"), drive.Unattended(t.Context())
	cookie, err := s.Cookie(c.Host)
	if err != nil {
		t.Fatal(err)
	}
	fake.SignOut()
	asks := func() {
		t.Helper()
		if _, err := files.List(ctx, ""); !errors.Is(err, drive.ErrSignedOut) {
			t.Errorf("a listing: %v", err)
		}
		if _, err := files.Mark(ctx); !errors.Is(err, drive.ErrSignedOut) {
			t.Errorf("a mark: %v", err)
		}
	}
	asks()
	time.Sleep(2 * c.anew)
	fake.Counts()
	asks()
	if n := total(fake.Counts()); n != 0 {
		t.Errorf("%d requests went out with the sign-in that was refused", n)
	}
	// It can be good again, as in the network of the company, and a window is enough to find that out.
	fake.Allow(cookie)
	time.Sleep(alone * c.anew)
	if _, err := files.List(ctx, ""); err != nil {
		t.Error(err)
	}
}

func total(counts map[string]int) (n int) {
	for _, some := range counts {
		n += some
	}
	return n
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
	// Any of them that waited took that long by itself.
	if d := time.Since(began); d >= Patience {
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

// own starts a server that answers as a test wants, with somebody signed in.
func own(t *testing.T, h http.HandlerFunc) *Server {
	t.Helper()
	web := httptest.NewServer(h)
	t.Cleanup(web.Close)
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	if err := s.Save(web.URL, "FedAuth=x"); err != nil {
		t.Fatal(err)
	}
	return NewServer(web.URL, s, "test")
}

func TestAPauseForTheQuestionWhoIsIn(t *testing.T) {
	var asked atomic.Int64
	c := own(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/_api/") {
			asked.Add(1)
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	hurry(t, 3*time.Second)
	if _, _, err := c.Files(docs, "/sites/finance").Read(t.Context(), "a", 0, 10); !errors.Is(err, drive.ErrOffline) {
		t.Error(err)
	}
	if n := asked.Load(); n != 1 || c.Resting() < 50*time.Second {
		t.Errorf("asked %d times in a pause, and it rests for %s", n, c.Resting())
	}
}

func TestAPauseThatGetsLonger(t *testing.T) {
	c := own(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	c.beQuiet("1", 0)
	start := time.Now()
	time.AfterFunc(500*time.Millisecond, func() { c.beQuiet("2", 0) })
	if err := c.waitForQuiet(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 2400*time.Millisecond {
		t.Errorf("it waited for %s, and the server wanted 2.5 s", took)
	}
}

func TestAShorterFileWithoutRanges(t *testing.T) {
	fake, c, _ := start(t)
	fake.Break(fakepoint.Faults{WholeFile: true})
	fake.Put(docs+"/2026 budget.xlsx", fakepoint.File{Size: 1 << 20})
	if _, _, err := c.Files(docs, "/sites/finance").Read(t.Context(), "2026 budget.xlsx", 2<<20, 2<<20); !errors.Is(err, drive.ErrChanged) {
		t.Error(err)
	}
}

func TestTroubleLongAgoDoesNotCount(t *testing.T) {
	hurry(t, 2*time.Second)
	fake, c, _ := start(t)
	files := c.Files(docs, "/sites/finance")
	fake.Break(fakepoint.Faults{Busy: tries, RetryAfter: "0"})
	if _, err := files.List(t.Context(), ""); !errors.Is(err, drive.ErrOffline) {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	fake.Break(fakepoint.Faults{Busy: 1, RetryAfter: "1"})
	if _, _, err := files.Read(t.Context(), "Notes.txt", 0, 28); err != nil {
		t.Error(err)
	}
}

// TestNoHelpForAGoodSignIn has the new sign-in come while a refused request still asks about the old one. Nobody
// needs help then, and a folder opens as well as a file.
func TestNoHelpForAGoodSignIn(t *testing.T) {
	fake := fakepoint.New().Sample().Abroad()
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	var c *Server
	var comes atomic.Bool
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.ServeHTTP(w, r)
		if strings.Contains(r.URL.Path, "/_api/") && comes.CompareAndSwap(true, false) {
			if err := s.Save(c.Host, "FedAuth="+fake.SignIn()); err != nil {
				t.Error(err)
			}
			c.SignedIn()
		}
	}))
	defer web.Close()
	if err := s.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	c = NewServer(web.URL, s, "test")
	c.Help = func() <-chan struct{} { t.Error("it asks for help"); return nil }
	fake.SignOut()
	comes.Store(true)
	if _, err := c.Files(docs, "/sites/finance").List(context.Background(), ""); err != nil {
		t.Error(err)
	}
	if comes.Load() {
		t.Error("nobody signed in, and so this showed nothing")
	}
}

func TestANewSignInUnderARequest(t *testing.T) {
	fake, c, s := start(t)
	fake.SignOut()
	fake.Break(fakepoint.Faults{Slow: 500 * time.Millisecond})
	done := make(chan error)
	go func() {
		_, _, err := c.Files(docs, "/sites/finance").Read(context.Background(), "Notes.txt", 0, 28)
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if err := s.Save(c.Host, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	c.SignedIn()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestCookieFrom(t *testing.T) {
	const at, want = "https://contoso.sharepoint.com", "FedAuth=77u/PD94bWw+ab/c%3D==; rtFa=xy+z/w=="
	for name, text := range map[string]string{
		"a header":             "Cookie: a=b; rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c%3D==; c=d",
		"Chrome, bash":         "curl 'https://contoso.sharepoint.com/sites/a?x=1' \\\n  -H 'accept: text/html' \\\n  -b 'a=b; rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c%3D==; c=d' \\\n  -H 'referer: https://elsewhere.example/'",
		"Chrome 161":           "curl --url 'https://contoso.sharepoint.com/' \\\n  -H 'Accept: text/html,*/*;q=0.8' \\\n  -b $'a=b\\u0021c; rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c%3D==' \\\n  -H 'sec-ch-ua: \"Chromium\";v=\"161\"'",
		"Chrome, bash, signs":  "curl --location $'https://contoso.sharepoint.com/' \\\n  -b $'a=b\\u0021; rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c%3D=='",
		"Chrome, cmd":          "curl ^\"https://contoso.sharepoint.com/^\" ^\r\n  -b ^\"a=^\\^\"b^\\^\"; rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c^%^3D==^\" ^\r\n",
		"Chrome, PowerShell":   "$session = New-Object Microsoft.PowerShell.Commands.WebRequestSession\n$session.Cookies.Add((New-Object System.Net.Cookie(\"rtFa\", \"xy+z/w==\", \"/\", \".sharepoint.com\")))\n$session.Cookies.Add((New-Object System.Net.Cookie(\"FedAuth\", \"77u/PD94bWw+ab/c%3D==\", \"/\", \"contoso.sharepoint.com\")))\nInvoke-WebRequest -UseBasicParsing -Uri \"https://contoso.sharepoint.com/\"",
		"Firefox":              "curl 'https://contoso.sharepoint.com/' --compressed -H 'User-Agent: Mozilla/5.0' -H 'Cookie: rtFa=xy+z/w==; FedAuth=77u/PD94bWw+ab/c%3D==' -H 'Origin: https://elsewhere.example'",
		"spoondrive elsewhere": Written(at, want),
	} {
		cookie, host, err := CookieFrom(text)
		if err != nil || cookie != want {
			t.Errorf("%s: %q, %v", name, cookie, err)
		}
		if name != "a header" && host != at || name == "a header" && host != "" {
			t.Errorf("%s: the server is %q", name, host)
		}
	}
	// A file that the PowerShell of Windows wrote.
	wide := "\xff\xfe"
	for _, c := range Written(at, want) {
		wide += string([]byte{byte(c), 0})
	}
	for _, text := range []string{wide, "\ufeff" + Written(at, want)} {
		if cookie, host, err := CookieFrom(text); err != nil || cookie != want || host != at {
			t.Errorf("%q: %q for %q, %v", text[:8], cookie, host, err)
		}
	}
	for _, text := range []string{"", "curl 'https://contoso.sharepoint.com/' -H 'accept: text/html'", "FedAuth", "77u/short"} {
		if _, _, err := CookieFrom(text); !errors.Is(err, ErrNotInIt) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// TestManyRefusals reads many closed files at the same time.
func TestManyRefusals(t *testing.T) {
	var now, most, asked atomic.Int64
	c := own(t, func(w http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		if strings.Contains(r.URL.Path, "/_api/") {
			asked.Add(1)
			_, _ = io.WriteString(w, "{}")
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	var wait sync.WaitGroup
	for i := range 60 {
		wait.Go(func() {
			if _, _, err := c.Files(docs, "/sites/finance").Read(t.Context(), fmt.Sprint(i), 0, 10); !errors.Is(err, drive.ErrDenied) {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if most.Load() > atOnce || asked.Load() > 30 {
		t.Errorf("%d requests at once, and %d questions about the sign-in", most.Load(), asked.Load())
	}
}

// TestManyRefusalsAndNoAnswer has files refused while the question about the sign-in gets nothing.
func TestManyRefusalsAndNoAnswer(t *testing.T) {
	hurry(t, time.Second)
	c := own(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/_api/") {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	c.silence = 500 * time.Millisecond
	began := time.Now()
	var wait sync.WaitGroup
	for i := range 20 {
		wait.Go(func() {
			if _, _, err := c.Files(docs, "/sites/finance").Read(t.Context(), fmt.Sprint(i), 0, 10); !errors.Is(err, drive.ErrOffline) {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	// One after the other it would be 10 seconds and more.
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("20 reads waited for %s", took)
	}
}

// TestThePaceStaysBelowTheLimit holds the numbers against each other: whatever programs do, no 5 minutes have
// more requests than four fifths of what Microsoft takes.
func TestThePaceStaysBelowTheLimit(t *testing.T) {
	if most := burst + steady*int(within.Seconds()); most > allowed*4/5 {
		t.Errorf("%d requests in 5 minutes", most)
	}
}

// TestManyRequestsGoOneByOne has a program that reads without a pause, and a person who opens a folder meanwhile.
func TestManyRequestsGoOneByOne(t *testing.T) {
	fake, server, _ := start(t)
	// Every request is its own, and none of them comes out of memory.
	server.pace = &pace{left: 30, at: time.Now(), share: 1, most: 30, each: 40}
	files := server.Files("/sites/finance/Shared Documents", "/sites/finance")
	fake.Counts()
	began := time.Now()
	var wait sync.WaitGroup
	next := make(chan int)
	for range 8 {
		wait.Go(func() {
			for i := range next {
				if _, _, err := files.Read(context.Background(), "2026 budget.xlsx", int64(i)<<10, 1<<10); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var longest time.Duration
	wait.Go(func() {
		for range 4 {
			time.Sleep(200 * time.Millisecond)
			asked := time.Now()
			if _, err := files.List(context.Background(), "Quarter 3"); err != nil {
				t.Error(err)
			}
			longest = max(longest, time.Since(asked))
		}
	})
	const many = 65
	for i := range many {
		next <- i
	}
	close(next)
	wait.Wait()
	// 25 at once, since 5 are spared, and the other 40 at 40 a second.
	if took := time.Since(began); took < 900*time.Millisecond || took > 3*time.Second {
		t.Errorf("%d requests took %v", many, took)
	}
	if longest > 150*time.Millisecond {
		t.Errorf("a folder waited %v behind the files", longest)
	}
	if lately, _ := server.Requests(); lately != many+4 {
		t.Errorf("%d requests counted", lately)
	}
}

// TestFilesBehindManyFolders has a program list folders without an end. A file does not wait for that end, and
// all together stay below the limit.
func TestFilesBehindManyFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPace()
		began := time.Now()
		for range burst {
			if err := p.turn(t.Context(), false, wanted); err != nil {
				t.Fatal(err)
			}
		}
		if took := time.Since(began); took > 0 {
			t.Errorf("the first ones took %v", took)
		}
		ctx, stop := context.WithCancel(t.Context())
		var others sync.WaitGroup
		for range 5 {
			others.Go(func() {
				for p.turn(ctx, false, wanted) == nil {
				}
			})
		}
		files, longest := 0, time.Duration(0)
		for time.Since(began) < 5*time.Minute-time.Second {
			asked := time.Now()
			if err := p.turn(t.Context(), true, wanted); err != nil {
				t.Fatal(err)
			}
			files, longest = files+1, max(longest, time.Since(asked))
		}
		if files < 150 || longest > 3*time.Second {
			t.Errorf("%d files, and one waited for %v", files, longest)
		}
		if n := p.lately(); n > burst+steady*int(within.Seconds()) {
			t.Errorf("%d requests in 5 minutes", n)
		}
		stop()
		others.Wait()
	})
}

// TestOldRequestsAreForgotten counts over 5 minutes, and over a clock that is set.
func TestOldRequestsAreForgotten(t *testing.T) {
	p := newPace()
	now := time.Now()
	for i := range 600 {
		p.count(now.Add(time.Duration(i-599) * time.Second))
	}
	if n := p.lately(); n < 298 || n > 300 {
		t.Errorf("one a second for 10 minutes: %d in the last 5", n)
	}
	p.count(now.Add(time.Hour))
	p.count(now)
	if n := p.lately(); n != 1 {
		t.Errorf("after the clock was set back: %d", n)
	}
}

// TestAFileAfterManyFolders has a program read files for a while after the burst is used up, and list folders then. The file that a person
// opens next is one of every two requests, and does not wait until all that is spared for folders is there again.
func TestAFileAfterManyFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPace()
		var wait sync.WaitGroup
		for range 5 {
			wait.Go(func() {
				for range 240 {
					if err := p.turn(t.Context(), true, wanted); err != nil {
						t.Error(err)
					}
				}
			})
		}
		wait.Wait()
		for range 100 {
			if err := p.turn(t.Context(), false, wanted); err != nil {
				t.Fatal(err)
			}
		}
		for range 5 {
			began := time.Now()
			if err := p.turn(t.Context(), true, wanted); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(began); took > time.Second {
				t.Errorf("a file waits for %v", took)
			}
		}
	})
}
