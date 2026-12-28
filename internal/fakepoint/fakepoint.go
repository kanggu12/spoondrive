// Package fakepoint is a SharePoint for tests: the few parts of it that spoondrive talks to, with
// the oddities that were seen on a real one, and with faults that can be switched on. It refuses
// what the real one refuses.
package fakepoint

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// File is a file on the server. One without data has made-up content of its size.
type File struct {
	Data     []byte
	Size     int64
	Modified time.Time
	version  int
	id       int
	// seed is what made-up content grows from, and older what was in the versions before this one.
	seed  string
	older [][]byte
}

// Faults are what goes wrong. The zero value is a server in good health.
type Faults struct {
	// Slow is added to every answer.
	Slow time.Duration
	// Busy answers this many requests with 429, and RetryAfter is what it says then.
	Busy       int
	RetryAfter string
	// Fail answers this many requests with the status With.
	Fail, With int
	// Changing leaves out of Busy and Fail what only asks something.
	Changing bool
	// Mute takes this many requests and never answers them.
	Mute int
	// Crawl is how long each part of 256 KB of a file takes.
	Crawl time.Duration
	// NoWord answers no question about who is signed in.
	NoWord bool
	// Drop breaks this many connections in the middle of a file.
	Drop int
	// WholeFile ignores the range and sends everything, as servers may.
	WholeFile bool
	// Lost breaks this many connections after a change was made, before anybody hears of it.
	Lost int
	// Unheard breaks this many before anything is done. Late breaks this many, and does what was asked LateBy later. Neither
	// counts the questions for a token.
	Unheard, Late int
	LateBy        time.Duration
	// Both is how long a folder that moves is in both places.
	Both time.Duration
	// Blind takes a folder for empty when this person sees nothing in it.
	Blind bool
	// Full says that there is no room for anything new.
	Full bool
	// PageForAll sends the sign-in page with a 200 to requests that are not signed in.
	PageForAll bool
}

// Server is the fake.
type Server struct {
	// Page is how many items an answer has at most, or 0 for as many as the real one sends. It is set before the start.
	Page int

	mu      sync.Mutex
	faults  Faults
	files   map[string]*File
	sites   map[string]string // path to title
	libs    map[string]string // path to title
	closed  map[string]bool   // sites and folders that this person may not open
	shared  string            // where links made for sharing lead, or ""
	valid   map[string]bool   // values of FedAuth that work
	counts  map[string]int
	refused int
	// given counts the sign-ins, so that no two have the same value.
	given int
	// ids are the numbers of the folders, and last is the highest number that was given out.
	ids  map[string]int
	last int
	// changed and deleted are when something was put into a library last, and when something left it.
	changed, deleted map[string]time.Time
	// made are the folders that were made as such, locked and open the files that somebody has open, and uploads what has not come
	// whole. token is the number of the one that the REST interface takes, and touched is what was changed over the network.
	made, locked, open map[string]bool
	// holder is who has the files open that are.
	holder holder
	// hidden is what this person does not see, bin what is in the recycle bin, and thrown how much ever went there. strange are the
	// requests that nothing here may send.
	hidden  map[string]bool
	bin     []*binned
	thrown  int
	strange []string
	uploads map[string]*upload
	token   int
	touched []string
	// name and email are those of the person.
	name, email string
	// busy and most count the requests that run at the same time.
	busy, most int
}

// Person is who the fake knows.
const (
	Person = "Minji Kim"
	Email  = "minji@contoso.com"
)

// New makes a server without anything on it.
func New() *Server {
	return &Server{files: map[string]*File{}, sites: map[string]string{}, libs: map[string]string{},
		closed: map[string]bool{}, valid: map[string]bool{}, counts: map[string]int{}, name: Person, email: Email,
		ids: map[string]int{}, changed: map[string]time.Time{}, deleted: map[string]time.Time{},
		made: map[string]bool{}, locked: map[string]bool{}, open: map[string]bool{}, hidden: map[string]bool{}, uploads: map[string]*upload{}, holder: holder{11, "Sora Lee"}}
}

// Sample puts something on the server to look at.
func (s *Server) Sample() *Server {
	day := time.Date(2026, 12, 19, 14, 2, 0, 0, time.UTC)
	for _, l := range []struct{ web, title, root, name string }{
		{"/sites/finance", "Finance", "/sites/finance/Shared Documents", "Documents"},
		{"/sites/finance", "Finance", "/sites/finance/Reports", "Reports"},
		{"/sites/design", "Design", "/sites/design/Shared Documents", "Documents"},
		{"/sites/design", "Design", "/sites/design/Assets", "Assets"},
		{"/sites/hr", "People & Culture", "/sites/hr/Shared Documents", "Documents"},
	} {
		s.Library(l.web, l.title, l.root, l.name)
	}
	docs := "/sites/finance/Shared Documents"
	s.Put(docs+"/2026 budget.xlsx", File{Size: 88 << 20, Modified: day})
	s.Put(docs+"/Notes.txt", File{Data: []byte("The budget is due on Friday.\n"), Modified: day})
	s.Put(docs+"/Quarter 3/[draft] plan #2 100%.docx", File{Size: 3<<20 + 17, Modified: day.AddDate(0, -2, 0)})
	s.Put(docs+"/Quarter 4/empty.csv", File{Data: []byte{}, Modified: day})
	s.Put("/sites/finance/Reports/2025.pdf", File{Size: 1 << 20, Modified: day.AddDate(-1, 0, 0)})
	s.Put("/sites/design/Assets/film.mp4", File{Size: 240 << 20, Modified: day.AddDate(0, 0, -3)})
	s.Put("/sites/design/Shared Documents/Logo.svg", File{Data: []byte("<svg/>"), Modified: day})
	s.Put("/sites/hr/Shared Documents/Holidays.pdf", File{Size: 300 << 10, Modified: day})
	return s
}

// Abroad adds names outside ASCII, for the tests.
func (s *Server) Abroad() *Server {
	day := time.Date(2026, 12, 19, 14, 2, 0, 0, time.UTC)
	s.Library("/sites/seoul", "서울 사무소", "/sites/seoul/Shared Documents", "문서")
	s.Put("/sites/seoul/Shared Documents/회의록.txt", File{Data: []byte("안녕하세요\n"), Modified: day})
	s.Put("/sites/finance/Shared Documents/Quarter 3/보고서 최종.pdf", File{Size: 5<<20 + 1, Modified: day.AddDate(0, -1, 0)})
	return s
}

// Library makes a site and a library in it.
func (s *Server) Library(web, site, root, title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sites[web], s.libs[root] = site, title
}

// Put places a file, or a new version of one.
func (s *Server) Put(p string, f File) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.place(p, f)
}

// place is Put with the lock held.
func (s *Server) place(p string, f File) {
	if f.Data != nil {
		f.Size = int64(len(f.Data))
	}
	if old := s.files[p]; old != nil {
		f.version, f.id, f.older = old.version, old.id, append(slices.Clip(old.older), old.Data)
	} else {
		// The folders above it get theirs first, as somebody made them before.
		if root := s.library(p); root != "" {
			for i := len(root) + 1; i < len(p); i++ {
				if p[i] == '/' && s.ids[p[:i]] == 0 {
					s.last++
					s.ids[p[:i]] = s.last
				}
			}
		}
		s.last++
		f.id = s.last
	}
	f.version++
	f.seed = fmt.Sprintf("%s %d", p, f.version)
	s.files[p] = &f
	s.changed[s.library(p)] = time.Now()
}

// library returns the library that something is in, or "". The lock is held.
func (s *Server) library(p string) string {
	for root := range s.libs {
		if p == root || strings.HasPrefix(p, root+"/") {
			return root
		}
	}
	return ""
}

// Age moves the times of all changes back, as if nobody had done anything for so long.
func (s *Server) Age(by time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, times := range []map[string]time.Time{s.changed, s.deleted} {
		for root, at := range times {
			times[root] = at.Add(-by)
		}
	}
}

// Remove takes a file away, or a folder with all that is in it.
func (s *Server) Remove(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.files, func(at string, _ *File) bool { return at == p || strings.HasPrefix(at, p+"/") })
	s.deleted[s.library(p)] = time.Now()
}

// Close keeps this person out of a site or a folder, or lets them in again.
func (s *Server) Close(p string, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed[p] = closed
}

// SignIn makes a value of FedAuth that works.
func (s *Server) SignIn() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.given++
	v := fmt.Sprintf("77u/fake%d", s.given)
	s.valid[v] = true
	return v
}

// As makes every sign-in one of somebody else.
func (s *Server) As(name, email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.name, s.email = name, email
}

// Allow makes a sign-in work again, given as the header Cookie.
func (s *Server) Allow(cookie string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.valid[strings.TrimPrefix(cookie, "FedAuth=")] = true
}

// SignOut ends all sign-ins.
func (s *Server) SignOut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.valid)
}

// Break sets what goes wrong from now on.
func (s *Server) Break(f Faults) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = f
}

// Counts returns how many requests of each kind came, and starts counting anew. "write" are those
// that would have changed something.
func (s *Server) Counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.counts
	was["most"] = s.most
	s.counts, s.most = map[string]int{}, 0
	return was
}

// Bytes returns a part of what a file holds, to compare with what was read.
func (s *Server) Bytes(p string, off, n int64) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[p].bytes(off, n)
}

// bytes returns a part of a file. Made-up content differs with the place where the file came first and its
// version, so that a part from the wrong one never goes unnoticed.
func (f *File) bytes(off, n int64) []byte {
	n = max(0, min(n, f.Size-off))
	if f.Data != nil {
		return f.Data[off : off+n]
	}
	out := make([]byte, 0, n+64)
	seed := sha256.Sum256([]byte(f.seed))
	const page = 4096
	for at := off / page; int64(len(out)) < n+off%page; at++ {
		var s [32]byte
		copy(s[:], seed[:])
		s[0] ^= byte(at)
		s[1] ^= byte(at >> 8)
		s[2] ^= byte(at >> 16)
		b := make([]byte, page)
		rand.NewChaCha8(s).Read(b)
		out = append(out, b...)
	}
	return out[off%page:][:n]
}

// etag names the file and its version. Another file under the same name is another one, and a file that moves stays the same.
func (f *File) etag() string {
	return fmt.Sprintf(`"{%s},%d"`, strings.ToUpper(guid("file", f.id)), f.version)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	f := s.faults
	s.busy++
	s.most = max(s.most, s.busy)
	counts := !s.faults.Changing || r.Method != http.MethodGet && r.Method != "PROPFIND"
	busy := s.faults.Busy > 0 && counts
	if busy {
		s.faults.Busy--
	}
	mute, fail := s.faults.Mute > 0, s.faults.Fail > 0 && counts
	if mute {
		s.faults.Mute--
	} else if fail {
		s.faults.Fail--
	}
	cookie, _ := r.Cookie("FedAuth")
	in := cookie != nil && s.valid[cookie.Value]
	p := path.Clean(r.URL.Path)
	switch api := strings.Contains(p, "/_api/"); {
	case r.Method == "PROPFIND":
		s.counts["list"]++
	case r.Method != http.MethodGet:
		s.counts["write"]++
	case api:
		s.counts["api"]++
	default:
		s.counts["read"]++
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.mu.Unlock()
	}()
	time.Sleep(f.Slow)

	switch {
	case mute:
		// Until whoever asked goes away, which shows only after the whole request was read.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	case fail:
		w.Header().Set("Retry-After", f.RetryAfter)
		w.WriteHeader(f.With)
	case f.NoWord && strings.Contains(p, "/_api/"):
		w.WriteHeader(http.StatusTooManyRequests)
	case busy:
		if f.RetryAfter != "" {
			w.Header().Set("Retry-After", f.RetryAfter)
		}
		w.WriteHeader(http.StatusTooManyRequests)
	case len(utf16.Encode([]rune(r.URL.Path))) > longest:
		// It says so before it looks at who asks, and has no number for it.
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "<html><title>The length of the URL for this request exceeds the configured maxUrlLength value.</title></html>")
	case p == "/signin":
		s.signInPage(w, r)
	case !in:
		s.refuse(w, r, f)
	case p == "/_layouts/15/sharepoint.aspx":
		fmt.Fprint(w, "<title>SharePoint</title><h1>SharePoint</h1>")
	case r.Method != http.MethodGet && r.Method != "PROPFIND":
		if s.isClosed(p) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		s.change(w, r, p, f)
	case strings.HasPrefix(p, "/:"):
		s.follow(w, r, p)
	case strings.Contains(p, "/_api/"):
		s.api(w, r, p)
	case s.isClosed(p):
		w.WriteHeader(http.StatusForbidden)
	case r.Method == "PROPFIND":
		s.list(w, r, p)
	default:
		s.read(w, r, p, f)
	}
}

// refuse answers a request without a sign-in: a browser is led to the sign-in page, and the rest
// gets an error.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, f Faults) {
	s.mu.Lock()
	s.refused++
	s.mu.Unlock()
	switch {
	case f.PageForAll:
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><title>Sign in to your account</title></html>")
	case r.Method == http.MethodGet && !strings.Contains(r.URL.Path, "/_api/"):
		http.Redirect(w, r, "/signin?back="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	default:
		w.Header().Set("X-MSDAVEXT_Error", "917656; Access+denied.+Before+opening+files+in+this+location%2c+you+must+first+browse+to+the+web+site+and+select+the+option+to+login+automatically.")
		w.WriteHeader(http.StatusForbidden)
	}
}

// Refused returns how many requests came without a sign-in that works.
func (s *Server) Refused() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// signInPage signs in whoever opens it with a browser, after a moment.
func (s *Server) signInPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("done") == "" {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<title>Sign in to your account</title><h1>Sign in</h1><script>setTimeout(()=>location='/signin?done=1&back='+encodeURIComponent(%q),900)</script>", r.URL.Query().Get("back"))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "rtFa", Value: "fakeroot", Path: "/", HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: s.SignIn(), Path: "/", HttpOnly: true})
	http.Redirect(w, r, r.URL.Query().Get("back"), http.StatusFound)
}

// Share says where all links made for sharing lead from now on.
func (s *Server) Share(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shared = p
}

// follow answers a link made for sharing: /:f:/s/finance/CODE leads to the first library of the site, or where Share says.
func (s *Server) follow(w http.ResponseWriter, r *http.Request, p string) {
	parts := strings.Split(p, "/")
	if len(parts) < 5 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	library := "/sites/" + parts[3] + "/Shared Documents"
	s.mu.Lock()
	to := cmpOr(s.shared, library)
	s.mu.Unlock()
	http.Redirect(w, r, escaped(library+"/Forms/AllItems.aspx")+"?id="+url.QueryEscape(to), http.StatusFound)
}

func (s *Server) isClosed(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shut(p)
}

// shut is isClosed with the lock held.
func (s *Server) shut(p string) bool {
	for c, closed := range s.closed {
		if closed && (p == c || strings.HasPrefix(p, c+"/")) {
			return true
		}
	}
	return false
}

// api answers the few questions of the REST interface.
func (s *Server) api(w http.ResponseWriter, r *http.Request, p string) {
	web, q, _ := strings.Cut(p, "/_api/")
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json;odata=nometadata")
		json.NewEncoder(w).Encode(v)
	}
	if q != "search/query" && s.isClosed(cmpOr(web, "/")) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if what, is := strings.CutPrefix(q, "web/GetList(@l)"); is {
		s.census(w, r, what, answer)
		return
	}
	if is := aThing.FindStringSubmatch(inline(r, q)); is != nil {
		s.about(w, is, answer)
		return
	}
	switch q {
	case "web/currentuser":
		answer(map[string]any{"Id": 7, "Title": s.name, "Email": s.email, "LoginName": "i:0#.f|membership|" + s.email})
	case "web":
		answer(map[string]any{"Title": s.sites[web]})
	case "web/lists":
		var all []map[string]any
		for root, title := range s.libs {
			if path.Dir(root) != web {
				continue
			}
			n, last := 0, time.Time{}
			for p, f := range s.files {
				if strings.HasPrefix(p, root+"/") {
					n++
					if f.Modified.After(last) {
						last = f.Modified
					}
				}
			}
			all = append(all, map[string]any{"Title": title, "ItemCount": n, "LastItemModifiedDate": last,
				"RootFolder": map[string]any{"ServerRelativeUrl": root}})
		}
		// What every site has beside its own.
		for _, name := range []string{"SiteAssets", "Teams Wiki Data"} {
			all = append(all, map[string]any{"Title": name, "RootFolder": map[string]any{"ServerRelativeUrl": web + "/" + name}})
		}
		answer(map[string]any{"value": all})
	case "search/query":
		if text := strings.Trim(r.URL.Query().Get("querytext"), "'"); strings.Contains(text, `path:"`) {
			s.search(r, strings.ReplaceAll(text, "''", "'"), answer)
			return
		}
		// Like the real one it sends no more than 500 at once, or fewer when asked for fewer.
		limit, _ := strconv.Atoi(r.URL.Query().Get("rowlimit"))
		start, _ := strconv.Atoi(r.URL.Query().Get("startrow"))
		webs := slices.Sorted(maps.Keys(s.sites))
		total := len(webs)
		webs = webs[min(start, total):]
		webs = webs[:min(limit, 500, len(webs))]
		rows := []any{}
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		for _, web := range webs {
			title := s.sites[web]
			rows = append(rows, map[string]any{"Cells": []any{
				map[string]any{"Key": "Title", "Value": title},
				map[string]any{"Key": "Path", "Value": scheme + r.Host + web}}})
		}
		answer(map[string]any{"PrimaryQueryResult": map[string]any{"RelevantResults": map[string]any{
			"TotalRows": total, "Table": map[string]any{"Rows": rows}}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func cmpOr(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// list answers PROPFIND. '[', ']' and letters outside ASCII go out as they are, as from the real one.
func (s *Server) list(w http.ResponseWriter, r *http.Request, p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	depth := r.Header.Get("Depth")
	if depth != "1" && depth != "0" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	folders, files := map[string]bool{}, []string{}
	for f := range s.files {
		rest, below := strings.CutPrefix(f, p+"/")
		if !below {
			continue
		}
		name, _, deeper := strings.Cut(rest, "/")
		switch {
		case s.unseen(p + "/" + name):
		case deeper:
			folders[p+"/"+name] = true
		default:
			files = append(files, f)
		}
	}
	for f := range s.made {
		if path.Dir(f) == p && !s.unseen(f) {
			folders[f] = true
		}
	}
	file := s.files[p]
	if file == nil && !s.isFolder(p) || s.unseen(p) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	slices.Sort(files)
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusMultiStatus)
	fmt.Fprint(w, `<?xml version="1.0" encoding="utf-8" ?><D:multistatus xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:">`)
	one := func(at string, folder bool, f *File) {
		fmt.Fprintf(w, `<D:response><D:href>http://%s%s</D:href><D:propstat><D:prop>`, r.Host, halfEscaped(at))
		if folder {
			fmt.Fprint(w, `<D:resourcetype><D:collection/></D:resourcetype>`)
			if path.Base(at) == "Forms" {
				fmt.Fprint(w, `<Z:Win32FileAttributes>00000012</Z:Win32FileAttributes>`)
			}
		} else {
			fmt.Fprintf(w, `<D:resourcetype/><D:getcontentlength>%d</D:getcontentlength><D:getlastmodified>%s</D:getlastmodified><D:getetag>%s</D:getetag>`,
				f.Size, f.Modified.UTC().Format(http.TimeFormat), strings.ReplaceAll(f.etag(), `"`, "&quot;"))
		}
		fmt.Fprint(w, `</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`)
	}
	// A file is alone in its own listing.
	one(p, file == nil, file)
	if depth == "0" {
		folders, files = map[string]bool{}, nil
	} else if _, is := s.libs[p]; is {
		folders[p+"/Forms"] = true
	}
	for f := range folders {
		one(f, true, nil)
	}
	for _, f := range files {
		one(f, false, s.files[f])
	}
	fmt.Fprint(w, `</D:multistatus>`)
}

// read sends a file or a part of one.
func (s *Server) read(w http.ResponseWriter, r *http.Request, p string, f Faults) {
	s.mu.Lock()
	file := s.files[p]
	if s.unseen(p) {
		file = nil
	}
	drop := s.faults.Drop > 0
	if drop {
		s.faults.Drop--
	}
	s.mu.Unlock()
	if file == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("ETag", file.etag())
	from, to := int64(0), file.Size-1
	if spec, part := strings.CutPrefix(r.Header.Get("Range"), "bytes="); part && !f.WholeFile {
		a, b, _ := strings.Cut(spec, "-")
		from, _ = strconv.ParseInt(a, 10, 64)
		if end, err := strconv.ParseInt(b, 10, 64); err == nil {
			to = min(to, end)
		}
		if from >= file.Size {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, file.Size))
		w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(file.Size, 10))
	}
	const step = 256 << 10
	for off := from; off <= to; off += step {
		if drop && off > from {
			// Ends the connection in the middle, without the rest.
			panic(http.ErrAbortHandler)
		}
		time.Sleep(f.Crawl)
		if _, err := w.Write(file.bytes(off, min(step, to-off+1))); err != nil {
			return
		}
	}
}

// escaped writes a path as a URL has it.
func escaped(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// halfEscaped writes a path as SharePoint does in listings: spaces, '#' and '%' are escaped, and
// brackets and letters outside ASCII are not. '&' is escaped for XML.
func halfEscaped(p string) string {
	return strings.NewReplacer("%", "%25", " ", "%20", "#", "%23", "&", "&amp;").Replace(p)
}
