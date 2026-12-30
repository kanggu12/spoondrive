package fakepoint

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Binned is something in the recycle bin: a file, or a folder with what was in it.
type Binned struct {
	ID, Path, ETag string
	Folder         bool
	// Data is what was in the file, or nil if that was made up.
	Data []byte
}

// binned is that with all it takes to put it back.
type binned struct {
	Binned
	files        map[string]*File
	ids          map[string]int
	made, hidden map[string]bool
}

var (
	// aThing is an address of the REST interface about one file or folder, and what is asked of it.
	aThing = regexp.MustCompile(`^web/Get(File|Folder)ByServerRelativePath\(decodedurl='((?:[^']|'')*)'\)(?:/(.*))?$`)
	// byNumber is an address about one file or folder, wherever that is.
	byNumber = regexp.MustCompile(`^web/Get(File|Folder)ById\('([0-9a-f-]{36})'\)$`)
	// aMove is a move that writes over nothing. A folder cannot say so.
	aMove = regexp.MustCompile(`^MoveToUsingPath\(DecodedUrl='((?:[^']|'')*)'(,moveOperations=0)?\)$`)
	// aRestore puts something back that is in the recycle bin.
	aRestore = regexp.MustCompile(`^web/RecycleBin\('([0-9a-f-]{36})'\)/restore\(\)$`)
)

// guid makes a number as SharePoint has them out of a small one. Two kinds never have the same.
func guid(kind string, n int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", kind, n))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// Bin returns what is in the recycle bin, in the order in which it went there.
func (s *Server) Bin() []Binned {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]Binned, 0, len(s.bin))
	for _, b := range s.bin {
		all = append(all, b.Binned)
	}
	return all
}

// Restore puts something back, as somebody does in the browser. It says whether that is in the bin.
func (s *Server) Restore(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restore(id) != ""
}

// Move gives a file or a folder another place, as a colleague does. It says whether that is possible.
func (s *Server) Move(from, to string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.actual(from) != from || s.library(from) == from || s.inTheWay(from, to) != 0 {
		return false
	}
	s.carry(from, to)
	return true
}

// Recycle puts a file, or a folder with all that is in it, into the recycle bin, as a colleague does. It says whether it was there.
func (s *Server) Recycle(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.actual(p) != p || s.library(p) == p {
		return false
	}
	s.bury(p)
	return true
}

// Retag gives a file another version number, and changes neither its contents nor its time. The real one does that to
// pictures some seconds after they came.
func (s *Server) Retag(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Somebody may be reading the one before.
	f := *s.files[p]
	f.version++
	s.files[p] = &f
	s.changed[s.library(p)] = time.Now()
}

// Hide keeps this person from seeing a file or a folder that is there, or lets them see it again.
func (s *Server) Hide(p string, hidden bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hidden {
		s.hidden[p] = true
	} else {
		delete(s.hidden, p)
	}
}

// Versions returns what was in a file before its present version, the oldest first, and nil for what was made up.
func (s *Server) Versions(p string) [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files[p] == nil {
		return nil
	}
	return slices.Clone(s.files[p].older)
}

// ID returns the number that a file or a folder has wherever it is, or "" if there is none.
func (s *Server) ID(p string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.number(p)
}

// Strange returns the requests that would change something in a way that nothing here may ask for.
func (s *Server) Strange() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.strange)
}

// odd notes such a request. The lock is held.
func (s *Server) odd(r *http.Request) {
	s.strange = append(s.strange, r.Method+" "+path.Clean(r.URL.Path))
}

// number is ID with the lock held.
func (s *Server) number(p string) string {
	switch {
	case s.files[p] != nil:
		return guid("file", s.files[p].id)
	case s.libs[p] != "":
		return guid("library "+p, 0)
	case s.isFolder(p):
		return guid("folder", s.ids[p])
	}
	return ""
}

// unseen says whether this person does not see something, because it is hidden or in what is hidden. The lock is held.
func (s *Server) unseen(p string) bool {
	for h := range s.hidden {
		if p == h || strings.HasPrefix(p, h+"/") {
			return true
		}
	}
	return false
}

// actual returns the path of a file or folder as it is written there, for one that can differ in the case of its letters, or
// "". The lock is held.
func (s *Server) actual(p string) string {
	if s.files[p] != nil || s.isFolder(p) {
		return p
	}
	for f := range s.files {
		// Its folders are there because it is in them.
		for at := f; at != "/" && len(at) >= len(p); at = path.Dir(at) {
			if strings.EqualFold(at, p) {
				return at
			}
		}
	}
	for f := range s.made {
		if strings.EqualFold(f, p) {
			return f
		}
	}
	return ""
}

// inTheWay is the status with which a move is refused, or 0. The lock is held.
func (s *Server) inTheWay(from, to string) int {
	up := path.Dir(to)
	switch has := s.actual(to); {
	case s.library(up) == "" || !s.isFolder(up), strings.HasPrefix(to, from+"/"):
		return http.StatusNotFound
	case has != "" && has != from:
		return http.StatusBadRequest
	}
	return 0
}

// take takes out of a map what is about a path and what is below it.
func take[V any](all map[string]V, p string) map[string]V {
	out := map[string]V{}
	for at, v := range all {
		if at == p || strings.HasPrefix(at, p+"/") {
			out[at] = v
			delete(all, at)
		}
	}
	return out
}

// give puts that back at another path.
func give[V any](all, back map[string]V, from, to string) {
	for at, v := range back {
		all[to+strings.TrimPrefix(at, from)] = v
	}
}

// carry gives a file or a folder another place, with all that is known of it. The lock is held.
func (s *Server) carry(from, to string) {
	if f := s.files[from]; f != nil && path.Dir(from) != path.Dir(to) {
		// A file gets another version and time in another folder, and what is in a folder keeps them. Nobody knows this of a new
		// name in the same folder. Somebody may be reading the one before.
		next := *f
		next.version, next.Modified = f.version+1, time.Now().UTC().Truncate(time.Second)
		s.files[from] = &next
	}
	give(s.files, take(s.files, from), from, to)
	give(s.ids, take(s.ids, from), from, to)
	give(s.made, take(s.made, from), from, to)
	give(s.locked, take(s.locked, from), from, to)
	give(s.open, take(s.open, from), from, to)
	give(s.hidden, take(s.hidden, from), from, to)
	s.stay(from)
	s.changed[s.library(to)] = time.Now()
	if left := s.library(from); left != s.library(to) {
		s.deleted[left] = time.Now()
	}
}

// stay keeps the folders above something that has left them. Otherwise a folder is there because files are in it. The lock
// is held.
func (s *Server) stay(p string) {
	for up := path.Dir(p); s.library(up) != "" && s.library(up) != up; up = path.Dir(up) {
		if !s.isFolder(up) {
			s.made[up] = true
		}
	}
}

// slowly is carry for a folder that is in both places for a while. Its number stays with the old one until the end, and
// whoever changes something in the old one meanwhile finds it in the new one. The lock is held, and not while this waits.
func (s *Server) slowly(from, to string, both time.Duration) {
	there := func(p string) string { return to + strings.TrimPrefix(p, from) }
	in := func(p string) bool { return p == from || strings.HasPrefix(p, from+"/") }
	was := map[string]*File{}
	for p, f := range s.files {
		if in(p) {
			was[p] = f
		}
	}
	for p, f := range was {
		s.files[there(p)] = f
	}
	folders := map[string]bool{from: true}
	for p := range s.ids {
		if in(p) && s.isFolder(p) {
			folders[p] = true
		}
	}
	for p := range folders {
		s.folder(there(p))
	}
	s.mu.Unlock()
	time.Sleep(both)
	s.mu.Lock()
	for p, copied := range was {
		if s.files[p] == nil && s.files[there(p)] == copied {
			// Somebody deleted the old one.
			delete(s.files, there(p))
		}
	}
	for p, f := range take(s.files, from) {
		switch copied, now := was[p], s.files[there(p)]; {
		case now == copied:
			// The new one is the copy, or there is none of a file that came after the copying.
			s.files[there(p)] = f
		case now != nil && f != copied:
			// Somebody changed both. One is the version before the other.
			both := *now
			both.older = append(slices.Clip(both.older), f.Data)
			s.files[there(p)] = &both
		}
	}
	for p := range folders {
		delete(s.made, there(p))
	}
	s.carry(from, to)
	if !s.isFolder(to) {
		s.made[to] = true
	}
}

// bury puts something into the recycle bin and returns its number there. The lock is held.
func (s *Server) bury(p string) string {
	s.thrown++
	b := &binned{Binned: Binned{ID: guid("bin", s.thrown), Path: p, Folder: s.files[p] == nil}}
	if f := s.files[p]; f != nil {
		b.ETag, b.Data = f.etag(), f.Data
	}
	b.files, b.ids, b.made, b.hidden = take(s.files, p), take(s.ids, p), take(s.made, p), take(s.hidden, p)
	take(s.locked, p)
	take(s.open, p)
	s.stay(p)
	s.bin = append(s.bin, b)
	s.deleted[s.library(p)] = time.Now()
	return b.ID
}

// restore puts something back where it was, and returns where it is now, or "" if it is not in the bin. The lock is held.
func (s *Server) restore(id string) string {
	i := slices.IndexFunc(s.bin, func(b *binned) bool { return b.ID == id })
	if i < 0 {
		return ""
	}
	b := s.bin[i]
	s.bin = slices.Delete(s.bin, i, i+1)
	// Folders that are not there any more are made again, and what else was in them does not come back.
	root := s.library(b.Path)
	for i := len(root) + 1; i < len(b.Path); i++ {
		if b.Path[i] == '/' && !s.isFolder(b.Path[:i]) {
			s.folder(b.Path[:i])
		}
	}
	to, end := b.Path, ""
	if !b.Folder {
		end = path.Ext(b.Path)
	}
	for n := 1; s.actual(to) != ""; n++ {
		// Something else has the name now.
		to = strings.TrimSuffix(b.Path, end) + strconv.Itoa(n) + end
	}
	if f := b.files[b.Path]; f != nil {
		back := *f
		back.version++
		b.files[b.Path] = &back
	}
	give(s.files, b.files, b.Path, to)
	give(s.ids, b.ids, b.Path, to)
	give(s.made, b.made, b.Path, to)
	give(s.hidden, b.hidden, b.Path, to)
	s.changed[root] = time.Now()
	return to
}

// inside is how many files and folders are right in a folder. The lock is held.
func (s *Server) inside(p string, hidden bool) int {
	all := map[string]bool{}
	note := func(at string) {
		rest, below := strings.CutPrefix(at, p+"/")
		name, _, _ := strings.Cut(rest, "/")
		if below && (hidden || !s.unseen(p+"/"+name)) {
			all[name] = true
		}
	}
	for at := range s.files {
		note(at)
	}
	for at := range s.made {
		note(at)
	}
	return len(all)
}

// refusal is how the REST interface says that something cannot be.
func refusal(code, why string) any {
	return map[string]any{"odata.error": map[string]any{"code": code, "message": map[string]any{"lang": "en-US", "value": why}}}
}

func noToken() (int, any) {
	return http.StatusForbidden, refusal("-2130575251, Microsoft.SharePoint.SPException", "The security validation for this page is invalid.")
}

// about answers a question about one file or folder, as aThing has found it. The lock is held.
func (s *Server) about(w http.ResponseWriter, is []string, answer func(any)) {
	p := s.actual(strings.ReplaceAll(is[2], "''", "'"))
	f := s.files[p]
	there := p != "" && !s.unseen(p) && (f != nil) == (is[1] == "File")
	switch {
	case is[3] == "LockedByUser" && there && f != nil && !s.shut(p):
		if s.locked[p] || s.open[p] {
			answer(map[string]any{"Id": s.holder.id, "Title": s.holder.name})
		} else {
			answer(map[string]any{"odata.null": true})
		}
	case is[3] == "ModifiedBy" && there && f != nil && !s.shut(p):
		by := s.holder
		if f.Mine {
			by = holder{7, s.name}
		}
		answer(map[string]any{"Id": by.id, "Title": by.name})
	case is[3] != "" && is[3] != "LockedByUser":
		w.WriteHeader(http.StatusNotFound)
	case s.shut(p):
		w.WriteHeader(http.StatusForbidden)
		answer(refusal("-2147024891, System.UnauthorizedAccessException", "Access is denied."))
	case is[1] == "Folder" && !there:
		answer(map[string]any{"Exists": false})
	case !there:
		w.WriteHeader(http.StatusNotFound)
		answer(refusal("-2130575338, Microsoft.SharePoint.SPException", "File Not Found."))
	case f == nil:
		answer(map[string]any{"Exists": true, "Name": path.Base(p), "UniqueId": s.number(p), "ItemCount": s.inside(p, true)})
	default:
		answer(map[string]any{"Exists": true, "Name": path.Base(p), "Length": strconv.FormatInt(f.Size, 10), "ETag": f.etag(), "UniqueId": s.number(p),
			"UIVersionLabel": strconv.Itoa(len(f.older)+1) + ".0", "TimeLastModified": f.Modified.UTC().Format(time.RFC3339)})
	}
}

// where answers a question about the file or the folder with a number, as byNumber has found it. The lock is held.
func (s *Server) where(w http.ResponseWriter, is []string, answer func(any)) {
	at := ""
	for p := range s.files {
		if is[1] == "File" && s.number(p) == is[2] {
			at = p
		}
		// Its folders are there because it is in them.
		for up := path.Dir(p); is[1] == "Folder" && s.library(up) != ""; up = path.Dir(up) {
			if s.number(up) == is[2] {
				at = up
			}
		}
	}
	for p := range s.made {
		if is[1] == "Folder" && s.number(p) == is[2] {
			at = p
		}
	}
	if at == "" || s.unseen(at) {
		w.WriteHeader(http.StatusNotFound)
		answer(refusal("-2147024894, System.IO.FileNotFoundException", "File Not Found."))
		return
	}
	answer(map[string]any{"Exists": true, "ServerRelativeUrl": at})
}

// call answers a request of the REST interface that deletes, moves or restores something. The real one knows many more, and
// nothing here may send those, with a good token or without. The lock is held.
func (s *Server) call(r *http.Request, q string, data []byte, f Faults, good bool) (int, any) {
	if is := aRestore.FindStringSubmatch(q); is != nil && !good {
		return noToken()
	} else if is != nil {
		s.counts["restore"]++
		to := s.restore(is[1])
		if to == "" {
			return http.StatusNotFound, refusal("-2147024893, System.IO.DirectoryNotFoundException", "The item is not in the recycle bin.")
		}
		s.touched = append(s.touched, to)
		return http.StatusOK, map[string]any{"odata.null": true}
	}
	is := aThing.FindStringSubmatch(q)
	if is == nil {
		s.odd(r)
		return http.StatusInternalServerError, nil
	}
	folder := is[1] == "Folder"
	move := aMove.FindStringSubmatch(is[3])
	var how struct {
		Parameters struct {
			ETagMatch                                         string
			DeleteIfEmpty, BypassSharedLock, BypassCheckedOut bool
		}
	}
	switch {
	case is[3] == "RecycleWithParameters":
		s.counts["delete"]++
		// Without its condition the real one deletes whatever is there.
		if json.Unmarshal(data, &how) != nil || how.Parameters.BypassSharedLock || how.Parameters.BypassCheckedOut ||
			folder && !how.Parameters.DeleteIfEmpty || !folder && (how.Parameters.ETagMatch == "" || how.Parameters.ETagMatch == "*") {
			s.odd(r)
			return http.StatusTeapot, nil
		}
	case move != nil && folder == (move[2] == ""):
		s.counts["move"]++
	default:
		s.odd(r)
		return http.StatusTeapot, nil
	}

	p := s.actual(strings.ReplaceAll(is[2], "''", "'"))
	switch {
	case !good:
		return noToken()
	case s.shut(p):
		return http.StatusForbidden, refusal("-2147024891, System.UnauthorizedAccessException", "Access is denied.")
	case p == "" || s.unseen(p) || s.library(p) == p || folder == (s.files[p] != nil):
		return http.StatusNotFound, refusal("-2130575338, Microsoft.SharePoint.SPException", "File Not Found.")
	}
	for at, locked := range s.locked {
		if locked && (at == p || strings.HasPrefix(at, p+"/")) {
			return http.StatusLocked, refusal("-2147018887, Microsoft.SharePoint.SPFileLockException", "The file is locked for exclusive use.")
		}
	}
	if move != nil {
		to := strings.ReplaceAll(move[1], "''", "'")
		if up := s.actual(path.Dir(to)); up != "" {
			// Its folder can be written with other letters.
			to = up + "/" + path.Base(to)
		}
		switch s.inTheWay(p, to) {
		case http.StatusNotFound:
			return http.StatusInternalServerError, refusal("-2130247142, Microsoft.SharePoint.SPException", "The folder does not exist.")
		case http.StatusBadRequest:
			return http.StatusBadRequest, refusal("-2130575257, Microsoft.SharePoint.SPException", "A file or folder with this name already exists.")
		}
		s.touched = append(s.touched, p, to)
		if folder && f.Both > 0 {
			s.slowly(p, to, f.Both)
		} else {
			s.carry(p, to)
		}
		return http.StatusOK, map[string]any{"odata.null": true}
	}
	switch {
	case !folder && how.Parameters.ETagMatch != s.files[p].etag():
		return http.StatusConflict, refusal("-2130246326, Microsoft.SharePoint.SPException", "The file has been modified.")
	case folder && s.inside(p, !f.Blind) > 0:
		return http.StatusInternalServerError, refusal("-2130575223, Microsoft.SharePoint.SPException", "The folder is not empty.")
	}
	s.touched = append(s.touched, p)
	return http.StatusOK, map[string]any{"value": s.bury(p)}
}

// nobody hears the answer to a request whose connection is gone.
type nobody http.Header

func (n nobody) Header() http.Header          { return http.Header(n) }
func (nobody) Write(data []byte) (int, error) { return len(data), nil }
func (nobody) WriteHeader(int)                {}
