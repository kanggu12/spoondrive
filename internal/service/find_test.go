package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
		"": "", "d": "", "-3d": "", "yesterday": "", "3x": "", "2026-13-01": "", "99999999999d": ""} {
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
