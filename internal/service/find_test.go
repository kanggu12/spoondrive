package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

func TestSize(t *testing.T) {
	for text, want := range map[string]int64{"10G": 10 << 30, "500 mb": 500 << 20, "1.5GiB": 3 << 29, "64k": 64 << 10, "2T": 2 << 40, "0": 0, "10": 0, "-1G": 0, "NaNG": 0, "infG": 0, "G": 0, "": 0, "9999999T": 0} {
		if got, err := Size(text); got != want || (err == nil) != (want != 0) {
			t.Errorf("%q: %d, %v", text, got, err)
		}
	}
}

func TestWhen(t *testing.T) {
	here := time.FixedZone("here", 9*3600)
	now := time.Date(2026, 12, 28, 10, 30, 0, 0, here)
	for text, want := range map[string]string{"2026-12-19": "2026-12-19T00:00:00+09:00", "2026-12": "2026-12-01T00:00:00+09:00", "2025": "2025-01-01T00:00:00+09:00",
		"2026-12-19 08:15": "2026-12-19T08:15:00+09:00", "2026-12-19T08:15:00Z": "2026-12-19T08:15:00Z", "12h": "2026-12-27T22:30:00+09:00", "7d": "2026-12-21T10:30:00+09:00",
		" 2W ": "2026-12-14T10:30:00+09:00", "3m": "2026-09-28T10:30:00+09:00", "1y": "2025-12-28T10:30:00+09:00",
		"today": "2026-12-28T00:00:00+09:00", "Yesterday": "2026-12-27T00:00:00+09:00",
		"": "", "d": "", "-3d": "", "3x": "", "2026-13-01": "", "99999999999d": ""} {
		got, err := When(text, now)
		if want == "" && err == nil || want != "" && got.Format(time.RFC3339) != want {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
}

func TestBelow(t *testing.T) {
	for _, c := range []struct {
		path, folder, rest string
		in                 bool
	}{
		{"Finance/Documents/a/b", "Finance/Documents", "a/b", true}, {"finance/DOCUMENTS/a/", "Finance/Documents", "a", true}, {"Finance/Documents", "Finance/Documents", "", true},
		{"Finance/Documents 2/a", "Finance/Documents", "", false}, {"Finance", "Finance/Documents", "", false}, {"", "Finance", "", false}, {"a", "a/b/c", "", false}, {"/sites/x/Docs/y", "/sites/x/docs", "y", true}, {"/", "/", "", true},
		// One program writes é as one letter, and another as two.
		{"Cafe\u0301/Plan", "Café", "Plan", true}, {"Café/Plan", "Cafe\u0301", "Plan", true}, {"보고서/a", "보고", "", false},
	} {
		if rest, in := below(c.path, c.folder); rest != c.rest || in != c.in {
			t.Errorf("%q in %q: %q %v", c.path, c.folder, rest, in)
		}
	}
}

// town is a service with two servers that somebody is signed in to, and two libraries of each.
func town(t *testing.T) (*service, []*fakepoint.Server) {
	t.Helper()
	dir := t.TempDir()
	log := OpenLog(filepath.Join(dir, "log"))
	log.Out = io.Discard
	ctx, stop := context.WithCancel(context.Background())
	s := &service{ctx: ctx, log: log, agains: map[string]*again{}, servers: map[string]*sharepoint.Server{}, drives: map[string]*drive.Drive{}, folder: &mount.Mount{},
		places: place.Places{State: dir, Home: "/home/minji"}, sessions: &sharepoint.Sessions{Path: filepath.Join(dir, "sessions.json")}, config: config.Config{Folder: "/home/minji/SharePoint"}}
	t.Cleanup(stop)
	memory := drive.NewMemory(8 << 20)
	var fakes []*fakepoint.Server
	for i, name := range []string{"Finance/", "Sister/"} {
		fake := fakepoint.New().Sample()
		web := httptest.NewServer(fake)
		t.Cleanup(web.Close)
		if err := s.sessions.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
			t.Fatal(err)
		}
		for _, root := range []string{"Shared Documents", "Reports"} {
			l := config.Library{Name: name + strings.TrimPrefix(root, "Shared "), Host: web.URL, Web: "/sites/finance", Root: "/sites/finance/" + root}
			s.config.On = append(s.config.On, l)
			d := drive.New(s.server(l.Host).Files(l.Root, l.Web), memory, nil, l.ID())
			t.Cleanup(d.Close)
			s.drives[l.ID()] = d
		}
		for j := range 3 {
			fake.Put(fmt.Sprintf("/sites/finance/Reports/%d of %d.txt", j, i), fakepoint.File{Data: []byte(strings.Repeat("harbour ", 1+2*j+i)), Modified: time.Date(2026, 12, 1+j, 0, 0, 0, 0, time.UTC)})
		}
		fakes = append(fakes, fake)
	}
	return s, fakes
}

func TestTargets(t *testing.T) {
	s, _ := town(t)
	host := s.config.On[0].Host
	for place, want := range map[string]string{
		"": "Finance/Documents, Finance/Reports, Sister/Documents, Sister/Reports", "~/SharePoint": "Finance/Documents, Finance/Reports, Sister/Documents, Sister/Reports",
		"/home/minji/SharePoint/": "Finance/Documents, Finance/Reports, Sister/Documents, Sister/Reports",
		"Finance/Documents":       "Finance/Documents", "finance/documents/Quarter 3/": "Finance/Documents/Quarter 3", "/Finance/Reports/x.pdf": "Finance/Reports/x.pdf",
		"~/SharePoint/Sister/Reports/a": "Sister/Reports/a", "/home/minji/SharePoint/Sister/Reports": "Sister/Reports",
		// Nothing leads out of a library.
		"Finance/Documents/../../../etc/passwd": "nothing that is on is called \"Finance/Documents/../../../etc/passwd\"", "../../etc": "nothing that is on is called \"../../etc\"",
		"Finance/Documents/a/../../Reports/b": "Finance/Reports/b",
		"sister/rep":                          "Sister/Reports", "reports": "2 libraries match \"reports\"", "nothing": "nothing that is on is called \"nothing\"",
		host + "/sites/finance/Shared%20Documents/Quarter%203": "Finance/Documents/Quarter 3", host + "/sites/hr/Shared%20Documents": "that library is not on",
	} {
		all, err := s.targets(place)
		var got []string
		for _, a := range all {
			got = append(got, a.name(a.path))
		}
		if err != nil {
			got = []string{err.Error()}
		}
		if g := strings.Join(got, ", "); g != want {
			t.Errorf("%q: %s", place, g)
		}
	}
	s.config.On = nil
	if _, err := s.targets(""); err == nil || err.Error() != "nobody is signed in" {
		t.Error(err)
	}
	s.config.Accounts = []config.Account{{Host: host}}
	if _, err := s.targets(""); err == nil || err.Error() != "no library is on" {
		t.Error(err)
	}
}

// get asks the handler and reads the answer.
func get(t *testing.T, s *service, at string, into any) int {
	t.Helper()
	m := http.NewServeMux()
	s.answering(m)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", at, nil))
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		t.Fatalf("%s: %v\n%s", at, err, w.Body)
	}
	return w.Code
}

// TestSearchInTwoPlaces puts the answers of two servers together, in the order of how well they fit.
func TestSearchInTwoPlaces(t *testing.T) {
	s, fakes := town(t)
	names := func(f Files) string {
		var all []string
		for _, one := range f.Files {
			all = append(all, one.Path)
		}
		return strings.Join(all, ", ")
	}
	var f Files
	const want = "Sister/Reports/2 of 1.txt, Finance/Reports/2 of 0.txt, Sister/Reports/1 of 1.txt, Finance/Reports/1 of 0.txt, Sister/Reports/0 of 1.txt, Finance/Reports/0 of 0.txt"
	if code := get(t, s, "/api/search?words=harbour", &f); code != 200 || f.Total != 6 || f.Next != 0 || names(f) != want {
		t.Errorf("%d %+v", code, f)
	}
	// In parts it is the same, and each comes once.
	var parts []string
	for offset := 0; ; {
		var f Files
		if code := get(t, s, fmt.Sprint("/api/search?words=harbour&limit=4&offset=", offset), &f); code != 200 || f.Total != 6 {
			t.Fatalf("%d %+v", code, f)
		}
		parts = append(parts, names(f))
		if offset = f.Next; offset == 0 {
			break
		}
	}
	if got := strings.Join(parts, ", "); got != want || len(parts) != 2 {
		t.Errorf("%d parts: %s", len(parts), got)
	}
	f = Files{}
	if code := get(t, s, "/api/search?words=harbour&in=finance/reports", &f); code != 200 || f.Total != 3 {
		t.Errorf("%d %+v", code, f)
	}
	// One of them fails: the other still answers, and it says what is missing.
	fakes[1].SignOut()
	f = Files{}
	if code := get(t, s, "/api/search?words=harbour", &f); code != 200 || f.Total != 3 || len(f.Gaps) != 2 || f.Gaps[0].Library != "Sister/Documents" {
		t.Errorf("%d %+v", code, f)
	}
	fakes[0].SignOut()
	var r Refusal
	if code := get(t, s, "/api/search?words=harbour", &r); code != 401 || r.Kind != "sign-in" || r.Try != "spoondrive login" {
		t.Errorf("%d %+v", code, r)
	}
}

// TestSearchCutShort goes on after an answer that was too long, when the server sent results from elsewhere too.
func TestSearchCutShort(t *testing.T) {
	s, fakes := town(t)
	for i := range 20 {
		for _, folder := range []string{"Reports", "Elsewhere"} {
			fakes[0].Put(fmt.Sprintf("/sites/finance/%s/%02d.txt", folder, i), fakepoint.File{Data: []byte("anchor"), Modified: time.Now()})
		}
	}
	s.config.On = s.config.On[1:2]
	// This is no question that anybody asks, but the server may take a word in another way than it was meant.
	q := question{max: 50, Query: drive.Query{Words: []string{"anchor)", `path:"` + s.config.On[0].Host + `/sites/finance/Elsewhere"`, "(anchor"}}}
	seen := map[string]bool{}
	for range 20 {
		f, err := s.search(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		f = f.First(3).(Files)
		for _, one := range f.Files {
			if seen[one.Path] {
				t.Errorf("%s comes twice", one.Path)
			}
			seen[one.Path] = true
		}
		if q.offset = f.Next; q.offset == 0 {
			break
		}
	}
	if len(seen) != 20 {
		t.Errorf("%d files", len(seen))
	}
}

func TestWrongQuestions(t *testing.T) {
	s, _ := town(t)
	for at, want := range map[string]string{
		"/api/files?limit=-1": "limit has to be a whole number from 0", "/api/files?offset=x": "offset has to be a whole number from 0", "/api/files?newer=soon": `"soon" is no time. Write 2026-12-19, or 7d for a week ago`,
		"/api/files?larger=10": `"10" has no unit. Write 10G or 10M`, "/api/files?sort=up": `"up" is no order. There are best, newest, oldest, largest, smallest and name`,
		"/api/count?by=size": `"size" is nothing to count by. There are type, folder, month and year`, "/api/search": "words is empty", "/api/text": "path is empty", "/api/text?path=Finance/Documents/Notes.txt&offset=x": "offset has to be a whole number from 0",
	} {
		var r Refusal
		if code := get(t, s, at, &r); code != 400 || r.Text != want || r.Kind != "usage" {
			t.Errorf("%s: %d %+v", at, code, r)
		}
	}
	for at, want := range map[string]string{
		"/api/text?path=Finance/Documents":             "Finance/Documents is a folder",
		"/api/text?path=Finance/Documents/Quarter%203": "Finance/Documents/Quarter 3 is a folder",
		"/api/text?path=Finance/Documents/none.txt":    `there is no "none.txt" in Finance/Documents`,
		"/api/folder?in=Finance/Documents/Notes.txt":   "Finance/Documents/Notes.txt is a file",
		"/api/files?in=Finance/Documents/none":         `there is no "none" in Finance/Documents`,
	} {
		var r Refusal
		if code := get(t, s, at, &r); code != 422 || r.Text != want || r.Kind != "failed" {
			t.Errorf("%s: %d %+v", at, code, r)
		}
	}
}

// TestTheEndOfAnOffset never cuts a letter in two, and the parts are the whole.
func TestTheEndOfAnOffset(t *testing.T) {
	s, fakes := town(t)
	whole := strings.Repeat("가나다 plan\n", 50)
	fakes[0].Put("/sites/finance/Reports/long.txt", fakepoint.File{Data: []byte(whole), Modified: time.Now()})
	got := ""
	for offset := 0; ; {
		var x Text
		if code := get(t, s, fmt.Sprint("/api/text?limit=100&path=Finance/Reports/long.txt&offset=", offset), &x); code != 200 || x.Length != len(whole) || x.Offset != offset || len(x.Text) > 100 {
			t.Fatalf("%d %+v", code, x)
		}
		got += x.Text
		if offset = x.Next; offset == 0 {
			break
		}
	}
	if got != whole {
		t.Errorf("%d bytes of %d", len(got), len(whole))
	}
	x, err := s.read(t.Context(), "Finance/Reports/long.txt", "", 1, 10)
	if err != nil || !strings.HasPrefix(x.Text, "가") {
		t.Errorf("%+v %v", x, err)
	}
	if x, err = s.read(t.Context(), "Finance/Reports/long.txt", "", 1<<30, 10); err != nil || x.Text != "" || x.Next != 0 {
		t.Errorf("%+v %v", x, err)
	}
	if _, err := s.read(t.Context(), "Finance/Reports/2025.pdf", "", 0, 0); err == nil || errors.Is(err, drive.ErrNotFound) {
		t.Error(err)
	}
}

// TestAllThatTheSearchFinds goes through more results than one answer of SharePoint has, from one server and from two.
// Those that are in no place that was asked for take a number and nothing else.
func TestAllThatTheSearchFinds(t *testing.T) {
	s, fakes := town(t)
	for i, fake := range fakes {
		for j := range 600 {
			// The same words as often in many files, so that the order is one of the server alone.
			fake.Put(fmt.Sprintf("/sites/finance/Reports/%03d.txt", j), fakepoint.File{Data: []byte(strings.Repeat("anchor ", 1+(j+i)%3)), Modified: time.Now()})
			if j%2 == 0 {
				fake.Put(fmt.Sprintf("/sites/finance/Elsewhere/%03d.txt", j), fakepoint.File{Data: []byte("anchor anchor"), Modified: time.Now()})
			}
		}
	}
	all := func(words, in string, max int) (paths map[string]bool, asked int) {
		t.Helper()
		paths = map[string]bool{}
		for offset := 0; ; asked++ {
			var f Files
			at := "/api/search?" + url.Values{"words": {words}, "in": {in}, "limit": {fmt.Sprint(max)}, "offset": {fmt.Sprint(offset)}}.Encode()
			if code := get(t, s, at, &f); code != 200 || asked > 50 {
				t.Fatalf("%d %+v", code, f.Gaps)
			}
			for _, one := range f.Files {
				if paths[one.Path] {
					t.Errorf("%s comes twice", one.Path)
				}
				paths[one.Path] = true
			}
			if f.Next == 0 {
				return paths, asked
			}
			if f.Next <= offset {
				t.Fatalf("after %d comes %d", offset, f.Next)
			}
			offset = f.Next
		}
	}
	for _, max := range []int{70, 500, 5000} {
		if got, _ := all("anchor", "Finance/Reports", max); len(got) != 600 {
			t.Errorf("%d at a time: %d of 600", max, len(got))
		}
		if got, _ := all("anchor", "", max); len(got) != 1200 {
			t.Errorf("%d at a time: %d of 1200", max, len(got))
		}
	}
	// Somebody can write a query that leads elsewhere. The numbers of what is there are passed over.
	elsewhere := `anchor) path:"` + s.config.On[0].Host + `/sites/finance/Elsewhere" (anchor`
	for in, want := range map[string]int{"Finance/Reports": 600, "": 1200} {
		if got, _ := all(elsewhere, in, 100); len(got) != want {
			t.Errorf("in %q beside others: %d of %d", in, len(got), want)
		}
	}
	var r Refusal
	if code := get(t, s, "/api/search?words=anchor&offset=5000", &r); code != 422 || !strings.HasPrefix(r.Text, "only the best 5000 are there") {
		t.Errorf("%d %+v", code, r)
	}
	if code := get(t, s, "/api/search?words=anchor&types=folder", &r); code != 400 {
		t.Errorf("folders: %d %+v", code, r)
	}
	var f Files
	if code := get(t, s, "/api/search?words=anchor&types=file", &f); code != 200 || f.Total != 1200 {
		t.Errorf("any file: %d %d", code, f.Total)
	}
}

// TestWithoutOneServer has somebody signed out of one of two on purpose. Answers say what they do not have.
func TestWithoutOneServer(t *testing.T) {
	s, _ := town(t)
	if err := s.sessions.Save(s.config.On[2].Host, ""); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"/api/files?words=harbour", "/api/count", "/api/search?words=harbour", "/api/folder"} {
		var f struct{ Gaps []Gap }
		if code := get(t, s, at, &f); code != 200 || len(f.Gaps) != 2 || f.Gaps[0].Library != "Sister/Documents" || f.Gaps[0].Why != "signed out" {
			t.Errorf("%s: %d %+v", at, code, f)
		}
	}
	// By library it stays, also when only one of them is left.
	s.config.On = slices.Delete(s.config.On, 0, 1)
	var c Counts
	if code := get(t, s, "/api/count?by=folder&words=txt", &c); code != 200 || len(c.Groups) != 1 || c.Groups[0].Name != "Finance/Reports" {
		t.Errorf("%d %+v", code, c)
	}
	if err := s.sessions.Save(s.config.On[0].Host, ""); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"/api/files", "/api/count", "/api/search?words=x", "/api/folder", "/api/folder?in=Finance/Reports", "/api/text?path=Finance/Reports/a.txt"} {
		var r Refusal
		if code := get(t, s, at, &r); code != 401 || r.Kind != "sign-in" {
			t.Errorf("%s: %d %+v", at, code, r)
		}
	}
}

func TestCounts(t *testing.T) {
	s, fakes := town(t)
	for i := range 1003 {
		fakes[0].Put(fmt.Sprintf("/sites/finance/Reports/deep/%d/file.x%d", i%7, i), fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	}
	for at, want := range map[string]string{
		// 7 folders with files and the library itself. What is above the 7 has only folders in it.
		"/api/count?in=Finance/Reports":                       "1007 files in 8, 0 groups and 0 more",
		"/api/count?in=Finance/Reports&by=type":               "1007 files in 8, 1000 groups and 5 more",
		"/api/count?in=Finance/Reports&types=x1,x2,x8":        "3 files in 2, 0 groups and 0 more",
		"/api/count?in=Finance/Reports&types=folder":          "0 files in 8, 0 groups and 0 more",
		"/api/count?in=Finance/Reports&words=elephant":        "0 files in 0, 0 groups and 0 more",
		"/api/count?in=Finance/Reports/deep&types=x3&by=type": "1 files in 1, 1 groups and 0 more",
	} {
		var c Counts
		code := get(t, s, at, &c)
		if got := fmt.Sprintf("%d files in %d, %d groups and %d more", c.Files, c.Folders, len(c.Groups), c.More); code != 200 || got != want {
			t.Errorf("%s: %d %s", at, code, got)
		}
	}
	// What the library is called counts like a folder above its files.
	var f Files
	if get(t, s, "/api/files?words=finance+x777", &f); f.Total != 1 {
		t.Errorf("%d files with the name of the library: %+v", f.Total, f.Files)
	}
	var r Refusal
	if code := get(t, s, "/api/files?in=finance/reports/deep/1/FILE.x1", &r); code != 422 || r.Text != "Finance/Reports/deep/1/FILE.x1 is a file" {
		t.Errorf("%d %+v", code, r)
	}
}

// TestPassages asks for what a document says about something.
func TestPassages(t *testing.T) {
	s, fakes := town(t)
	var long strings.Builder
	for i := range 400 {
		fmt.Fprintf(&long, "Paragraph %d is about the harbour. %s\n", i, strings.Repeat("It goes on for a while. ", 20))
	}
	fakes[0].Put("/sites/finance/Reports/long.txt", fakepoint.File{Data: []byte(long.String()), Modified: time.Now()})
	const at = "/api/text?path=Finance/Reports/long.txt&"
	var x Text
	if code := get(t, s, at+"about=harbour", &x); code != 200 || len(x.Passages) == 0 || x.Len() > aboutText || x.Len() < aboutText/2 {
		t.Errorf("%d, %d bytes in %d", code, x.Len(), len(x.Passages))
	}
	if get(t, s, at+"about=harbour&limit=100000", &x); x.Len() < 90_000 {
		t.Errorf("%d bytes", x.Len())
	}
	// Whoever has less room takes a part, and that is one of whole letters.
	for _, n := range []int{0, 1, 5000, 1 << 20} {
		if short := x.First(n).(Text); short.Len() > max(n, 1) || short.Len() < min(n, x.Len())*4/5 {
			t.Errorf("%d bytes of %d", short.Len(), n)
		}
	}
	x = Text{}
	if code := get(t, s, at+"about=elephant", &x); code != 200 || x.Passages == nil || len(x.Passages) != 0 {
		t.Errorf("about nothing: %d %+v", code, x)
	}
	var r Refusal
	if code := get(t, s, at+"about=harbour&offset=10", &r); code != 400 {
		t.Errorf("%d %+v", code, r)
	}
}

// TestRequestsAreRemembered starts the service again. It may send as many as it could before, and some for the time since.
func TestRequestsAreRemembered(t *testing.T) {
	s, _ := town(t)
	host := s.config.On[0].Host
	c := s.server(host)
	full := c.Allowance().Left
	s.note(true)
	if _, err := os.Stat(s.places.Requests()); err == nil {
		t.Error("it is written down before there was a request")
	}
	c.Resume(sharepoint.Allowance{Left: 200, At: time.Now()})
	noted := func() {
		s.note(false)
		// It goes to the disk behind the scenes.
		s.writing.Lock()
		defer s.writing.Unlock()
	}
	noted()
	again := func(at time.Duration) float64 {
		if at != 0 {
			was := s.left[host]
			was.At = was.At.Add(-at)
			if !was.Until.IsZero() {
				was.Until = was.Until.Add(-at)
			}
			data, _ := json.Marshal(map[string]sharepoint.Allowance{host: was})
			if err := os.WriteFile(s.places.Requests(), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		next := &service{places: s.places, sessions: s.sessions, servers: map[string]*sharepoint.Server{}}
		return next.server(host).Allowance().Left
	}
	if left := again(0); left < 200 || left > 210 {
		t.Errorf("%v at once after a restart", left)
	}
	if left := again(time.Minute); left < 440 || left > 450 {
		t.Errorf("%v at once after a minute", left)
	}
	if left := again(-time.Hour); left < 200 || left > 210 {
		t.Errorf("%v at once with the clock set back", left)
	}
	if left := again(time.Hour); left != full {
		t.Errorf("%v at once after an hour", left)
	}
	// So is a pause that the server has asked for, and what it told about how much is too much.
	c.Resume(sharepoint.Allowance{Left: 50, At: time.Now(), Share: 0.5, Until: time.Now().Add(time.Minute)})
	noted()
	next := &service{places: s.places, sessions: s.sessions, servers: map[string]*sharepoint.Server{}}
	if rest := next.server(host).Resting(); rest < 55*time.Second || rest > time.Minute {
		t.Errorf("it rests for %v after a restart", rest)
	}
	if _, most := next.server(host).Requests(); most < 1190 || most > 1210 {
		t.Errorf("%d requests in 5 minutes after a restart", most)
	}
	if left := again(-time.Hour); left > 51 {
		t.Errorf("%v at once in a pause with the clock set back", left)
	}
	if err := os.WriteFile(s.places.Requests(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if left := again(0); left != full {
		t.Errorf("%v at once with a damaged file", left)
	}
}

func TestWhyALibraryIsMissing(t *testing.T) {
	for want, err := range map[string]error{
		"SharePoint asked for a pause": errors.Join(drive.ErrOffline, &sharepoint.Pause{For: time.Minute}),
		"no answer from the server":    errors.Join(drive.ErrOffline, errors.New("connection refused")),
		"the disk is full":             errors.New("the disk is full\nand more"),
	} {
		if got := because(target{}, err); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
