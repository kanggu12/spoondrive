package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/text"
)

const (
	// usual is how many files one answer has, and mostRows how many it can have.
	usual, mostRows = 50, 5000
	// mostGroups is how many groups a count has.
	mostGroups = 1000
	// ofText is how many bytes of a document one answer has when nobody says how many, and aboutText how many of
	// passages.
	ofText, aboutText = 30_000, 8_000
	// longest is how long an answer may wait for the names in a library, and usualWait how long one does when nobody says.
	longest, usualWait = 10 * time.Minute, 50 * time.Second
	// MostWait is how long a program can wait for an answer.
	MostWait = longest
)

// File is a file or a folder in an answer.
type File struct {
	// Path begins with the name of the library. All that takes a path takes this one.
	Path string `json:"path"`
	// Type is the ending of the name in small letters, or "folder".
	Type     string    `json:"type,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Modified time.Time `json:"modified,omitzero"`
	// State says of a file whether it is on this computer, or how far it is on its way to SharePoint. A search by words leaves it out.
	State string `json:"state,omitempty"`
	// Summary has the places with the words, in an answer of the search.
	Summary string `json:"summary,omitempty"`
	// Skipped is how many results of the search before this one are left out, as they are somewhere else. The
	// offsets count them.
	Skipped int `json:"skipped,omitempty"`
}

// Gap is a library that an answer does not have everything of.
type Gap struct {
	Library string `json:"library"`
	Why     string `json:"why"`
	// AsOf is when that was true what the answer has of it, if it has something.
	AsOf time.Time `json:"as_of,omitzero"`
	// Done and Of say how many names are here of a library that is being read.
	Done int `json:"done,omitempty"`
	Of   int `json:"of,omitempty"`
}

// Files is an answer with files: Total are there, and Files are those from Offset on.
type Files struct {
	// Folder is where the libraries are on this computer. With a path behind it, a program opens the file.
	Folder string `json:"folder"`
	// In is the one folder that was listed, as SharePoint writes its name.
	In     string `json:"in,omitempty"`
	Total  int    `json:"total"`
	Offset int    `json:"offset,omitempty"`
	Files  []File `json:"files"`
	// Next is the offset for the rest, if there is one.
	Next int   `json:"next,omitempty"`
	Gaps []Gap `json:"gaps,omitempty"`
}

// Len and First are for those who cannot take a long answer.
func (f Files) Len() int { return len(f.Files) }

// First returns the answer with its first n files only.
func (f Files) First(n int) any {
	if n < len(f.Files) {
		f.Files, f.Next = f.Files[:n], f.Offset+n
		for _, one := range f.Files {
			f.Next += one.Skipped
		}
	}
	return f
}

// Group is a number of files that have something in common.
type Group struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// Counts is an answer with numbers.
type Counts struct {
	Files   int     `json:"files"`
	Folders int     `json:"folders"`
	Bytes   int64   `json:"bytes"`
	Groups  []Group `json:"groups,omitempty"`
	// More is how many groups are left out, the smallest ones or the oldest.
	More int   `json:"more_groups,omitempty"`
	Gaps []Gap `json:"gaps,omitempty"`
}

// Text is an answer with the words of a document.
type Text struct {
	File
	// Length is how many bytes of words there are, and Text are those from Offset on.
	Length int    `json:"length"`
	Offset int    `json:"offset,omitempty"`
	Text   string `json:"text,omitempty"`
	Next   int    `json:"next,omitempty"`
	// Passages are there in place of the text for somebody who asked about something.
	Passages []text.Passage `json:"passages,omitzero"`
	// Cut is a document with more words than are taken out.
	Cut bool `json:"cut,omitempty"`
}

// Len and First are for those who cannot take a long answer.
func (t Text) Len() int {
	n := len(t.Text)
	for _, p := range t.Passages {
		n += len(p.Text)
	}
	return n
}

// First returns the answer with the first n bytes of its text only.
func (t Text) First(n int) any {
	for i, p := range t.Passages {
		if n < len(p.Text) {
			t.Passages = slices.Clone(t.Passages[:i+1])
			if p.Text = p.Text[:text.Break(p.Text, 0, n)]; n > 0 {
				t.Passages[i] = p
			} else {
				t.Passages = t.Passages[:i]
			}
			break
		}
		n -= len(p.Text)
	}
	if n < len(t.Text) {
		n = text.Break(t.Text, 0, n)
		t.Text, t.Next = t.Text[:n], t.Offset+n
	}
	return t
}

// Refusal is an answer that says why there is none.
type Refusal struct {
	Text string   `json:"error"`
	Kind string   `json:"kind"`
	More []string `json:"more,omitempty"`
	Try  string   `json:"try,omitempty"`
	// err is the reason, for those who know it.
	err error
}

func (r *Refusal) Error() string { return r.Text }

// Unwrap returns the reason.
func (r *Refusal) Unwrap() error { return r.err }

func usage(format string, args ...any) error {
	return &Refusal{Text: fmt.Sprintf(format, args...), Kind: "usage"}
}

// target is a library, or a folder or a file in it. It has no drive when nobody is signed in to its server.
type target struct {
	config.Library
	drive *drive.Drive
	path  string
}

// name is a path as answers have it.
func (t target) name(p string) string {
	if p == "" {
		return t.Name
	}
	return t.Name + "/" + p
}

// on returns the libraries that are on.
func (s *service) on() (all []target, folder string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.config.On {
		t := target{l, s.drives[l.ID()], ""}
		if _, err := s.sessions.Cookie(l.Host); errors.Is(err, sharepoint.ErrNoSession) {
			t.drive = nil
		}
		all = append(all, t)
	}
	return all, s.config.Folder
}

// targets finds what somebody means with a place: a path that an answer had, a path on this computer, the name of a
// library or an address. Without one it is all that is on.
func (s *service) targets(place string) ([]target, error) {
	all, folder := s.on()
	if len(all) == 0 {
		s.mu.Lock()
		nobody := len(s.config.Accounts) == 0
		s.mu.Unlock()
		if nobody {
			return nil, &Refusal{Text: "nobody is signed in", Kind: "sign-in", Try: "spoondrive login", err: drive.ErrSignedOut}
		}
		return nil, &Refusal{Text: "no library is on", Kind: "failed", Try: "spoondrive on"}
	}
	given := place
	if place = strings.TrimSpace(place); place == "" {
		return all, nil
	}
	if sharepoint.IsAddress(place) {
		l, err := sharepoint.ParseLibrary(sharepoint.Full(place))
		if err != nil {
			return nil, usage("%v", err)
		}
		for _, t := range all {
			if rest, in := below(l.Root, t.Root); in && t.Host == l.Host {
				t.path = rest
				return []target{t}, nil
			}
		}
		return nil, &Refusal{Text: "that library is not on", Kind: "failed", Try: "spoondrive on " + system.Quoted(place)}
	}
	clean := s.within(folder, place)
	if clean == "" {
		return all, nil
	}
	for _, t := range all {
		if rest, in := below(clean, t.Name); in {
			t.path = rest
			return []target{t}, nil
		}
	}
	known := make([]config.Known, len(all))
	for i, t := range all {
		known[i].Library = t.Library
	}
	found := config.Match(known, clean)
	if len(found) == 1 {
		return []target{all[slices.IndexFunc(all, func(t target) bool { return t.Library == found[0].Library })]}, nil
	}
	r := &Refusal{Text: fmt.Sprintf("nothing that is on is called %q", given), Kind: "failed", Try: "spoondrive status"}
	switch off := s.isOff(clean); {
	case len(found) > 1:
	case off != "":
		r.Text, r.Try = off+" is not on", "spoondrive on "+system.Quoted(off)
	case path.Ext(clean) != "":
		// Somebody gave the name of a file without the library that it is in.
		r.Try = finding(clean)
	default:
		r.Try = strings.Replace(finding(clean), "find ", "find --type folder ", 1)
	}
	if len(found) > 1 {
		r.Text = fmt.Sprintf("%d libraries match %q", len(found), given)
		for _, k := range found[:min(10, len(found))] {
			r.More = append(r.More, k.Name)
		}
	}
	return nil, r
}

// within returns what of a path comes after the folder of all libraries, or "" for that folder itself.
func (s *service) within(folder, place string) string {
	if runtime.GOOS == "windows" {
		place, folder = filepath.ToSlash(place), filepath.ToSlash(folder)
	}
	if rest, home := strings.CutPrefix(place, "~/"); home {
		place = path.Join(filepath.ToSlash(s.places.Home), rest)
	}
	// Clean takes out "..", which leads nowhere here.
	clean := path.Clean("/" + strings.TrimPrefix(place, "/"))
	if runtime.GOOS == "windows" {
		clean = path.Clean(place)
	}
	if rest, in := below(clean, strings.TrimSuffix(folder, "/")); in {
		clean = rest
	}
	if clean = strings.Trim(clean, "/"); clean == "." {
		return ""
	}
	return clean
}

// isOff returns the library that a path is in when that is known and not on, or "".
func (s *service) isOff(p string) string {
	all := config.LoadFound(s.places).Libraries
	for _, k := range all {
		if _, in := below(p, k.Name); in {
			return k.Name
		}
	}
	// A part of the name does as well, but one word can also be meant for a folder.
	if found := config.Match(all, p); strings.Contains(p, "/") && len(found) == 1 {
		return found[0].Name
	}
	return ""
}

// below returns what of a path comes after a folder. SharePoint knows no difference between large and small
// letters, and neither do people.
func below(p, folder string) (rest string, in bool) {
	// By the number of names and not of bytes: an accent can take more room in the one than in the other.
	n := 0
	for left := strings.Count(folder, "/"); n < len(p); n++ {
		if p[n] == '/' {
			if left == 0 {
				break
			}
			left--
		}
	}
	if drive.Fold(p[:n]) != drive.Fold(folder) {
		return "", false
	}
	return strings.Trim(p[n:], "/"), true
}

// indexed is a target with its index.
type indexed struct {
	target
	*drive.Index
}

// indexes gets the names in some libraries, all at the same time, and says of which ones they are not here or not
// new. Without any there is an error.
func (s *service) indexes(ctx context.Context, all []target, wait time.Duration) (have []indexed, gaps []Gap, err error) {
	type one struct {
		index *drive.Index
		at    time.Time
		err   error
	}
	got := make([]one, len(all))
	var each sync.WaitGroup
	for i, t := range all {
		if t.drive == nil {
			got[i].err = drive.ErrSignedOut
			continue
		}
		each.Go(func() { got[i].index, got[i].at, got[i].err = t.drive.Index(ctx, wait) })
	}
	each.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	unfinished := false
	for i, t := range all {
		g := got[i]
		if why := nameless(t, g.err); err == nil || refused(err) && why != nil && !refused(why) {
			// What ends by itself comes first: the names may be there in a moment.
			err = why
		}
		if g.index != nil {
			// The path is one that somebody typed.
			p, there := g.index.Folder(t.path)
			if !there && g.index.Has(t.path) {
				return nil, nil, isFile(t)
			}
			if !there && g.err != nil {
				// It can be a new one, and nobody knows yet: these names are old.
				unfinished = true
				gaps = append(gaps, Gap{Library: t.Name, Why: because(t, g.err), AsOf: seconds(g.at)})
				continue
			}
			if !there {
				// Only one library has a path, and then it is the only one.
				return nil, nil, notThere(t)
			}
			t.path = p
			have = append(have, indexed{t, g.index})
		}
		switch {
		case g.err != nil && g.index != nil:
			gaps = append(gaps, Gap{Library: t.Name, Why: because(t, g.err), AsOf: seconds(g.at)})
		case g.err != nil:
			gaps = append(gaps, Gap{Library: t.Name, Why: because(t, g.err)})
		case g.index == nil:
			unfinished = true
			done, of := t.drive.Making()
			gaps = append(gaps, Gap{Library: t.Name, Why: Unfinished, Done: done, Of: of})
		}
	}
	if len(have) > 0 || unfinished {
		err = nil
	}
	return have, gaps, err
}

// because is why for a gap. Somebody reads that, and nothing follows from it.
func because(t target, err error) string {
	if pause := new(sharepoint.Pause); errors.As(err, &pause) {
		return "SharePoint asked for a pause"
	}
	if refused(err) && t.drive != nil && t.drive.Barred() {
		return NoAccess
	}
	return why(err)
}

// why says in a line what went wrong. The log has the rest, such as the address that did not answer.
func why(err error) string {
	for _, known := range []error{drive.ErrSignedOut, drive.ErrOffline, drive.ErrDenied} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

// Unfinished is why a gap is there when the names in a library are still on their way.
const Unfinished = "still reading the names"

// refused says whether SharePoint has answered that somebody may not have something, or that it is not there.
func refused(err error) bool {
	return errors.Is(err, drive.ErrNotFound) || errors.Is(err, drive.ErrDenied)
}

// Closed is what there is to say about a library with the state NoAccess or NotThere. SharePoint does not tell the reasons apart.
func Closed(l config.Library) string {
	if l.Single() {
		// This one can also have another name now, and nobody can look for it from here.
		return "Somebody has renamed, moved or deleted it, or you have no right to it any more"
	}
	return "It was deleted, or you have no right to it any more"
}

// closed is the error for a library that nobody can open here any more.
func closed(t target, err error) error {
	return &Refusal{Text: "you cannot open " + t.Name + ". " + Closed(t.Library), Kind: "failed", Try: "spoondrive off " + system.Quoted(t.Name), err: err}
}

// inside makes an error about something in a library one about the library itself, if that is what is wrong.
func inside(t target, err error) error {
	if refused(err) && (t.path == "" || t.drive != nil && t.drive.Barred()) {
		return closed(t, err)
	}
	return err
}

// nameless is the error for a library that gives no list of all that is in it.
func nameless(t target, err error) error {
	switch {
	case !refused(err):
		return err
	case t.drive != nil && t.drive.Barred():
		return closed(t, err)
	}
	return &Refusal{Text: "SharePoint gives you no list of all files in " + t.Name, Kind: "failed", Try: "spoondrive find --here --in " + system.Quoted(t.Name), err: err}
}

func notThere(t target) error {
	if t.drive != nil && t.drive.Barred() {
		return closed(t, drive.ErrNotFound)
	}
	return &Refusal{Text: fmt.Sprintf("there is no %q in %s", t.path, t.Name), Kind: "failed", Try: finding(t.path), err: drive.ErrNotFound}
}

// finding is the command that looks for something by the name at the end of its path.
func finding(p string) string {
	name := system.Quoted(path.Base(p))
	if strings.HasPrefix(path.Base(p), "-") {
		name = "-- " + name
	}
	return "spoondrive find " + name
}

func isFile(t target) error {
	return &Refusal{Text: t.name(t.path) + " is a file", Kind: "failed", err: drive.ErrNotFolder}
}

// Pending says whether more of a library may be there in a moment.
func (g Gap) Pending() bool {
	return g.Why == Unfinished || g.Why == drive.ErrNoAnswer.Error() || g.Why == drive.ErrMaking.Error()
}

// question is what somebody asks for, out of the parameters of a request.
type question struct {
	drive.Query
	in          string
	sort        string
	by          string
	offset, max int
	wait        time.Duration
}

// filters are the parameters that say which files are meant.
var filters = []string{"words", "in", "types", "newer", "older", "larger", "smaller", "wait_seconds"}

// questionOf reads a question.
func questionOf(f url.Values, now time.Time) (q question, err error) {
	number := func(name string, otherwise, most int) int {
		if !f.Has(name) {
			return otherwise
		}
		n, wrong := strconv.ParseUint(f.Get(name), 10, 31)
		if wrong != nil && err == nil {
			err = usage("%s has to be a whole number from 0", name)
		}
		return min(int(n), most)
	}
	q.in, q.sort, q.by = f.Get("in"), f.Get("sort"), f.Get("by")
	q.Words = strings.Fields(f.Get("words"))
	for _, t := range f["types"] {
		q.Kinds = append(q.Kinds, strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' })...)
	}
	for i, k := range q.Kinds {
		q.Kinds[i] = strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(k, "*"), "."))
	}
	q.offset, q.max = number("offset", 0, 1<<30), number("limit", usual, mostRows)
	q.wait = min(time.Duration(number("wait_seconds", int(usualWait/time.Second), 1<<20))*time.Second, longest)
	for name, to := range map[string]*time.Time{"newer": &q.After, "older": &q.Before} {
		if t := f.Get(name); t != "" && err == nil {
			*to, err = When(t, now)
		}
	}
	for name, to := range map[string]*int64{"larger": &q.Least, "smaller": &q.Most} {
		if t := f.Get(name); t != "" && err == nil {
			*to, err = Size(t)
			if err != nil {
				err = usage("%v", err)
			}
		}
	}
	return q, err
}

// orders are the ways to sort files.
var orders = map[string]func(a, b *row) int{
	"best":     func(a, b *row) int { return cmp.Or(b.Rank-a.Rank, b.Modified.Compare(a.Modified)) },
	"newest":   func(a, b *row) int { return b.Modified.Compare(a.Modified) },
	"oldest":   func(a, b *row) int { return a.Modified.Compare(b.Modified) },
	"largest":  func(a, b *row) int { return cmp.Compare(b.Size, a.Size) },
	"smallest": func(a, b *row) int { return cmp.Compare(a.Size, b.Size) },
	"name":     func(a, b *row) int { return strings.Compare(drive.Fold(a.Path), drive.Fold(b.Path)) },
}

// row is a file that was found, with the place of its library.
type row struct {
	drive.Hit
	of int
}

// find answers which files fit a question.
func (s *service) find(ctx context.Context, q question) (Files, error) {
	if q.sort == "" {
		if q.sort = "newest"; len(q.Words) > 0 {
			q.sort = "best"
		}
	}
	order := orders[q.sort]
	if order == nil {
		return Files{}, usage("%q is no order. There are best, newest, oldest, largest, smallest and name", q.sort)
	}
	all, err := s.targets(q.in)
	if err != nil {
		return Files{}, err
	}
	have, gaps, err := s.indexes(ctx, all, q.wait)
	if err != nil {
		return Files{}, err
	}
	compare := func(a, b row) int {
		return cmp.Or(order(&a, &b), cmp.Compare(a.of, b.of), strings.Compare(a.Path, b.Path))
	}
	out := Files{Folder: s.folder.Folder(), Offset: q.offset, Files: []File{}, Gaps: gaps}
	// Of 300,000 only the first few are wanted. The others go as soon as there are twice as many.
	most := q.offset + q.max
	var rows []row
	trim := func() {
		slices.SortFunc(rows, compare)
		rows = rows[:min(most, len(rows))]
	}
	for i, x := range have {
		q.Query.In, q.Under = x.path, x.Name
		x.Find(q.Query, func(h drive.Hit) bool {
			out.Total++
			if rows = append(rows, row{h, i}); len(rows) >= 2*most+1000 {
				trim()
			}
			return out.Total%1000 != 0 || ctx.Err() == nil
		})
	}
	if err := ctx.Err(); err != nil {
		return Files{}, err
	}
	trim()
	places := map[*drive.Drive][]placed{}
	for i, r := range rows[min(q.offset, len(rows)):] {
		x := have[r.of]
		out.Files = append(out.Files, file(x.name(r.Path), r.Entry))
		places[x.drive] = append(places[x.drive], placed{i, r.Path})
	}
	present(out.Files, places)
	if end := q.offset + len(out.Files); end < out.Total && len(out.Files) > 0 {
		out.Next = end
	}
	return out, nil
}

// placed is a file of an answer, by its number there and its path in the library.
type placed struct {
	at   int
	path string
}

// present says of each file in an answer whether it is on this computer.
func present(files []File, of map[*drive.Drive][]placed) {
	for d, some := range of {
		some = slices.DeleteFunc(some, func(p placed) bool { return files[p.at].Type == "folder" })
		paths := make([]string, len(some))
		for i, p := range some {
			paths[i] = p.path
		}
		if d == nil || len(paths) == 0 {
			continue
		}
		for i, state := range d.Present(paths) {
			files[some[i].at].State = state
		}
	}
}

func file(name string, e drive.Entry) File {
	return File{Path: name, Type: e.Kind(), Size: e.Size, Modified: e.Modified}
}

// list answers what is in one folder. It asks the server, as opening the folder does.
func (s *service) list(ctx context.Context, q question) (Files, error) {
	all, err := s.targets(q.in)
	if err != nil {
		return Files{}, err
	}
	var files []File
	var gaps []Gap
	in := ""
	// library is where all of them are, when there is one.
	var library target
	if len(all) != 1 || strings.TrimSpace(q.in) == "" {
		// Above the libraries there is nothing but them.
		for _, t := range all {
			if t.drive == nil {
				gaps = append(gaps, Gap{Library: t.Name, Why: because(t, drive.ErrSignedOut)})
				continue
			}
			files = append(files, File{Path: t.Name, Type: "folder"})
		}
		if len(files) == 0 {
			return Files{}, drive.ErrSignedOut
		}
	} else {
		t := all[0]
		if t.drive == nil {
			return Files{}, drive.ErrSignedOut
		}
		ctx = drive.Outside(ctx)
		p, e, err := t.drive.Named(ctx, t.path)
		if errors.Is(err, drive.ErrNotFound) && t.path != "" {
			// Somebody can have made it or moved it there since that folder was listed, and whoever asks for it by its name knows of that.
			t.drive.MakeSure(ctx, t.path)
			p, e, err = t.drive.Named(ctx, t.path)
		}
		if errors.Is(err, drive.ErrNotFound) && t.path != "" {
			return Files{}, notThere(t)
		}
		if err != nil {
			return Files{}, inside(t, err)
		}
		if !e.Folder {
			t.path = p
			return Files{}, isFile(t)
		}
		in, library = t.name(p), t
		entries, at, old, err := t.drive.Latest(ctx, p)
		if err = inside(t, err); err != nil {
			return Files{}, err
		}
		if old != nil {
			gaps = append(gaps, Gap{Library: t.Name, Why: because(t, old), AsOf: seconds(at)})
		}
		for _, e := range entries {
			files = append(files, file(t.name(path.Join(p, e.Name)), e))
		}
	}
	slices.SortStableFunc(files, func(a, b File) int {
		if (a.Type == "folder") != (b.Type == "folder") {
			if a.Type == "folder" {
				return -1
			}
			return 1
		}
		return strings.Compare(drive.Fold(a.Path), drive.Fold(b.Path))
	})
	out := Files{Folder: s.folder.Folder(), In: in, Total: len(files), Offset: q.offset, Gaps: gaps}
	out.Files = append([]File{}, files[min(q.offset, len(files)):min(q.offset+q.max, len(files))]...)
	if library.drive != nil {
		some := make([]placed, len(out.Files))
		for i, f := range out.Files {
			some[i] = placed{i, strings.TrimPrefix(f.Path, library.Name+"/")}
		}
		present(out.Files, map[*drive.Drive][]placed{library.drive: some})
	}
	if end := q.offset + len(out.Files); end < out.Total && len(out.Files) > 0 {
		out.Next = end
	}
	return out, nil
}

// count answers how many files fit a question and how large they are, all together and in groups.
func (s *service) count(ctx context.Context, q question) (Counts, error) {
	if !slices.Contains([]string{"", "type", "folder", "month", "year"}, q.by) {
		return Counts{}, usage("%q is nothing to count by. There are type, folder, month and year", q.by)
	}
	all, err := s.targets(q.in)
	if err != nil {
		return Counts{}, err
	}
	have, gaps, err := s.indexes(ctx, all, q.wait)
	if err != nil {
		return Counts{}, err
	}
	out := Counts{Gaps: gaps}
	groups := map[string]*Group{}
	// Folders are what is counted for somebody who asks for them, and else those that the files are in.
	folders := slices.Contains(q.Kinds, "folder")
	for _, x := range have {
		q.Query.In, q.Under = x.path, x.Name
		in := "/"
		x.Find(q.Query, func(h drive.Hit) bool {
			if h.Folder {
				if folders {
					out.Folders++
				}
				return true
			}
			// What is in one folder comes together.
			if at := path.Dir(h.Path); at != in && !folders {
				out.Folders++
				in = at
			}
			out.Files++
			out.Bytes += h.Size
			var name string
			switch q.by {
			case "":
				return true
			case "type":
				name = h.Kind()
			case "folder":
				name = x.name(x.path)
				// Above the libraries it is by library.
				if len(all) == 1 {
					rest := strings.TrimPrefix(strings.TrimPrefix(h.Path, x.path), "/")
					if first, _, deeper := strings.Cut(rest, "/"); deeper {
						name += "/" + first
					}
				}
			case "month":
				name = h.Modified.Local().Format("2006-01")
			case "year":
				name = h.Modified.Local().Format("2006")
			}
			g := groups[name]
			if g == nil {
				g = &Group{Name: name}
				groups[name] = g
			}
			g.Files++
			g.Bytes += h.Size
			return true
		})
	}
	for _, g := range groups {
		out.Groups = append(out.Groups, *g)
	}
	slices.SortFunc(out.Groups, func(a, b Group) int {
		if q.by == "month" || q.by == "year" {
			return strings.Compare(b.Name, a.Name)
		}
		return cmp.Or(b.Files-a.Files, strings.Compare(a.Name, b.Name))
	})
	if out.More = max(0, len(out.Groups)-mostGroups); out.More > 0 {
		out.Groups = out.Groups[:mostGroups]
	}
	return out, nil
}

// read answers what a document says.
func (s *service) read(ctx context.Context, place, about string, offset, most int) (Text, error) {
	if strings.TrimSpace(place) == "" {
		return Text{}, usage("path is empty")
	}
	if about = strings.TrimSpace(about); about != "" && offset > 0 {
		return Text{}, usage("offset does not go with about. Each passage says where it is")
	}
	all, err := s.targets(place)
	if err != nil {
		return Text{}, err
	}
	t := all[0]
	switch {
	case len(all) > 1 || t.path == "":
		return Text{}, &Refusal{Text: place + " is a folder", Kind: "failed", err: drive.ErrNotFile}
	case t.drive == nil:
		return Text{}, drive.ErrSignedOut
	}
	ctx = drive.Outside(ctx)
	p, e, err := t.drive.Named(ctx, t.path)
	if err == nil && e.Folder {
		return Text{}, &Refusal{Text: t.name(p) + " is a folder", Kind: "failed", err: drive.ErrNotFile}
	}
	var words string
	var more bool
	if err == nil {
		e, words, more, err = t.drive.Text(ctx, p)
	}
	switch {
	case errors.Is(err, drive.ErrNotFound):
		return Text{}, notThere(t)
	case errors.Is(err, text.ErrNone), errors.Is(err, text.ErrLocked), errors.Is(err, text.ErrDamaged), errors.Is(err, text.ErrPictures):
		return Text{}, &Refusal{Text: t.name(p) + ": " + err.Error(), Kind: "failed", err: err,
			More: []string{"The file itself is " + filepath.Join(s.folder.Folder(), filepath.FromSlash(t.name(p)))}}
	case err != nil:
		return Text{}, inside(t, err)
	}
	out := Text{File: file(t.name(p), e), Length: len(words), Cut: more}
	if about != "" {
		// An empty list says that nothing is about it.
		out.Passages = append([]text.Passage{}, text.Passages(words, about, min(cmp.Or(most, aboutText), text.Most))...)
		return out, nil
	}
	// Into the middle of a letter only somebody comes who made up the number.
	out.Offset = min(offset, len(words))
	for out.Offset < len(words) && out.Offset > 0 && words[out.Offset]&0xc0 == 0x80 {
		out.Offset--
	}
	out.Text = words[out.Offset:]
	return out.First(cmp.Or(most, ofText)).(Text), nil
}

// Address is where a browser shows a file, a folder, a library or a site.
type Address struct {
	Path    string `json:"path"`
	Address string `json:"address"`
}

// address finds what somebody means, and where a browser shows it.
func (s *service) address(ctx context.Context, place string) (Address, error) {
	if strings.TrimSpace(place) == "" {
		return Address{}, usage("path is empty")
	}
	on, folder := s.on()
	if len(on) > 0 && !sharepoint.IsAddress(place) {
		clean := s.within(folder, strings.TrimSpace(place))
		if clean == "" {
			return Address{}, &Refusal{Text: "this is the folder of all libraries, and no page shows them together", Kind: "failed", Try: "spoondrive status"}
		}
		// The folder of a site has its libraries in it.
		for _, t := range on {
			if site := path.Dir(t.Name); drive.Fold(site) == drive.Fold(clean) {
				return Address{site, sharepoint.Page(t.Host, t.Web, "", true)}, nil
			}
		}
	}
	all, err := s.targets(place)
	if err != nil {
		return Address{}, err
	}
	t := all[0]
	if t.path == "" {
		if t.drive != nil && t.Single() {
			// No page is at the address of a folder that somebody has moved.
			if t.drive.Check(drive.Unattended(ctx)); t.drive.Missing() {
				return Address{}, notThere(t)
			}
		}
		return Address{t.Name, sharepoint.Page(t.Host, t.Root, "", true)}, nil
	}
	if t.drive == nil {
		return Address{}, drive.ErrSignedOut
	}
	ctx = drive.Outside(ctx)
	p, e, err := isNow(ctx, t)
	switch {
	case errors.Is(err, drive.ErrNotFound), errors.Is(err, drive.ErrNotFolder):
		return Address{}, notThere(t)
	case err != nil:
		return Address{}, inside(t, err)
	case t.drive.OnlyWaits(p):
		// No page is at its address, and the command line knows where it is now.
		return Address{}, notThere(t)
	case t.drive.OnlyHere(p):
		// The page would say that there is nothing.
		return Address{}, &Refusal{Text: t.name(p) + " is not on SharePoint yet", Kind: "failed", Try: "spoondrive send"}
	}
	return Address{t.name(p), sharepoint.Page(t.Host, t.Root, p, e.Folder)}, nil
}

// isNow finds something under the path that somebody knows, and says under which one it is now.
func isNow(ctx context.Context, t target) (p string, e drive.Entry, err error) {
	p, e, err = t.drive.Named(ctx, t.path)
	if errors.Is(err, drive.ErrNotFound) {
		// Somebody may have made it a moment ago, and sent the path along.
		t.drive.MakeSure(ctx, t.path)
		p, e, err = t.drive.Named(ctx, t.path)
	}
	if err == nil && p != "" {
		// The page is found by its path alone, and somebody may have moved it since its folder was listed.
		t.drive.MakeSure(ctx, p)
		p, e, err = t.drive.Named(ctx, p)
	}
	if now := t.drive.NowAt(t.path); errors.Is(err, drive.ErrNotFound) && now != t.path {
		// Somebody has moved it, and a program here goes on with it under the old path.
		p, e, err = t.drive.Named(ctx, now)
	}
	return p, e, err
}

// Spot is where the folder has what an address of SharePoint leads to.
type Spot struct {
	Path string `json:"path"`
	// At is that path on this computer.
	At     string `json:"at"`
	Folder bool   `json:"is_folder"`
}

// spot finds where that is. People copy an address from the browser, or get a link from somebody. No library is turned on for it.
func (s *service) spot(ctx context.Context, address string) (Spot, error) {
	if !sharepoint.IsAddress(address) {
		return Spot{}, usage("%q is no address", strings.TrimSpace(address))
	}
	full := sharepoint.Full(address)
	host, err := sharepoint.ParseHost(full)
	if err != nil {
		return Spot{}, usage("%v", err)
	}
	on, folder := s.on()
	ctx = drive.Outside(ctx)
	if link := sharepoint.SharedLink(full); link != nil && slices.ContainsFunc(on, func(t target) bool { return t.Host == host }) {
		// Only the server knows what its code stands for.
		s.mu.Lock()
		c := s.server(host)
		s.mu.Unlock()
		to, err := c.Resolve(ctx, link)
		if refused(err) || errors.Is(err, drive.ErrNotFound) {
			return Spot{}, &Refusal{Text: "the link leads to nothing that you can open", Kind: "failed", err: err}
		} else if err != nil {
			return Spot{}, err
		}
		full = to
	}
	var t target
	if web, id := sharepoint.Document(full); id != "" {
		if t, err = numbered(ctx, on, host, web, id); err != nil {
			return Spot{}, err
		}
	} else {
		if all, err := s.targets(full); err != nil {
			if site := siteAt(on, full); site != "" {
				return Spot{site, filepath.Join(folder, filepath.FromSlash(site)), true}, nil
			}
			return Spot{}, err
		} else {
			t = all[0]
		}
		if t.drive == nil {
			return Spot{}, drive.ErrSignedOut
		}
	}
	p, e := "", drive.Entry{Folder: true}
	if t.path != "" {
		p, e, err = isNow(ctx, t)
	}
	switch {
	case errors.Is(err, drive.ErrNotFound), errors.Is(err, drive.ErrNotFolder):
		return Spot{}, notThere(t)
	case err != nil:
		return Spot{}, inside(t, err)
	}
	return Spot{t.name(p), filepath.Join(folder, filepath.FromSlash(t.name(p))), e.Folder}, nil
}

// ownPage is a page of a site itself, by the rest of its address: its first one, one that somebody wrote, and the two that list what it has. Any other one
// belongs to a site in it, or is about one document, and what is on says nothing about that.
var ownPage = regexp.MustCompile(`(?i)^([^/]+|sitepages/.+|_layouts/15/(onedrive|viewlsts))\.aspx$`)

// siteAt returns what is on of the site that an address leads to, or of the own OneDrive: the only library, or the folder with all of them. It is ""
// when nothing is, and when the address is that of something else.
func siteAt(on []target, address string) (name string) {
	l, err := sharepoint.ParseLibrary(address)
	if err != nil {
		return ""
	}
	longest := 0
	for _, t := range on {
		rest, in := below(l.Root, t.Web)
		own := strings.EqualFold(l.Root, "/my") && strings.HasPrefix(strings.ToLower(t.Web), "/personal/")
		if t.Host != l.Host || t.Web == "" || !own && (!in || rest != "" && !ownPage.MatchString(rest)) || len(t.Web) < longest {
			continue
		}
		if name == "" || len(t.Web) > longest {
			name, longest = t.Name, len(t.Web)
		} else {
			name = path.Dir(t.Name)
		}
	}
	return name
}

// numbered finds a document of which an address has only the number, in the libraries of its site that are on.
func numbered(ctx context.Context, on []target, host, web, id string) (target, error) {
	for _, t := range on {
		if t.Host != host || !strings.EqualFold(t.Web, web) {
			continue
		}
		if t.drive == nil {
			return target{}, drive.ErrSignedOut
		}
		p, err := t.drive.Numbered(ctx, id, false)
		if errors.Is(err, drive.ErrNotFound) {
			// A notebook of OneNote is a folder.
			p, err = t.drive.Numbered(ctx, id, true)
		}
		switch {
		case err == nil:
			t.path = p
			return t, nil
		case !errors.Is(err, drive.ErrNotFound):
			return target{}, inside(t, err)
		}
	}
	return target{}, &Refusal{Text: "that document is in no library that is on", Kind: "failed", Try: "spoondrive on"}
}

const (
	// mostFound is how many results of the search one answer has at most, which is how many SharePoint sends.
	mostFound = 500
	// mostMixed is how many there are of several servers together, or of more libraries than fit into a request.
	// For the last of them all before it have to be asked for again.
	mostMixed = 5000
)

// roomForPaths is how long the folders in one request to the search may be together, as they stand in it. The
// server takes no address that is much longer.
const roomForPaths = 2500

// search answers in which files some words are, also inside. SharePoint has read them all, and this asks it.
func (s *service) search(ctx context.Context, q question) (Files, error) {
	switch {
	case len(q.Words) == 0:
		return Files{}, usage("words is empty")
	case slices.Contains(q.Kinds, "folder"):
		return Files{}, usage("the search in files finds no folders")
	case slices.Contains(q.Kinds, "file"):
		// They all are.
		q.Kinds = nil
	}
	all, err := s.targets(q.in)
	if err != nil {
		return Files{}, err
	}
	// Each part is one request: libraries of one server, and no more of them than fit.
	type part struct {
		host  string
		of    []target
		roots []string
		size  int
		found []sharepoint.Result
		total int
		err   error
	}
	var parts []*part
	var gaps []Gap
	for _, t := range all {
		if t.drive == nil {
			gaps = append(gaps, Gap{Library: t.Name, Why: because(t, drive.ErrSignedOut)})
			continue
		}
		root := t.Root
		if t.path != "" {
			ctx = drive.Outside(ctx)
			p, _, err := t.drive.Named(ctx, t.path)
			if errors.Is(err, drive.ErrNotFound) {
				return Files{}, notThere(t)
			}
			if err == nil {
				t.path = p
			}
			root += "/" + t.path
		}
		size := len(url.QueryEscape(root)) + 50
		at := slices.IndexFunc(parts, func(p *part) bool { return p.host == t.Host && p.size+size <= roomForPaths })
		if at < 0 {
			at = len(parts)
			parts = append(parts, &part{host: t.Host})
		}
		p := parts[at]
		p.of, p.roots, p.size = append(p.of, t), append(p.roots, root), p.size+size
	}
	if len(parts) == 0 {
		return Files{}, drive.ErrSignedOut
	}
	// ask gets the results of a part from one number to another.
	ask := func(p *part, server *sharepoint.Server, from, to int) {
		for from < to && p.err == nil {
			var some []sharepoint.Result
			some, p.total, p.err = server.Search(ctx, strings.Join(q.Words, " "), p.roots, q.Kinds, from, to-from)
			p.found = append(p.found, some...)
			if from += len(some); len(some) == 0 || from >= p.total {
				return
			}
		}
	}
	from, to := q.offset, q.offset+min(q.max, mostFound)
	if len(parts) > 1 {
		// Which of them the next ones are in shows only when all are here.
		if from, to = 0, min(to, mostMixed); q.offset >= mostMixed {
			return Files{}, &Refusal{Text: fmt.Sprintf("only the best %d are there from several places together. One place in \"in\", or more words, brings the others", mostMixed), Kind: "failed"}
		}
	}
	var each sync.WaitGroup
	for _, p := range parts {
		s.mu.Lock()
		server := s.server(p.host)
		s.mu.Unlock()
		each.Go(func() { ask(p, server, from, to) })
	}
	each.Wait()
	out := Files{Folder: s.folder.Folder(), Offset: q.offset, Files: []File{}, Gaps: gaps}
	var good []*part
	for _, p := range parts {
		if p.err != nil {
			err = p.err
			for _, t := range p.of {
				out.Gaps = append(out.Gaps, Gap{Library: t.Name, Why: because(t, p.err)})
			}
			continue
		}
		out.Total += p.total
		good = append(good, p)
	}
	if len(good) == 0 {
		return Files{}, err
	}
	// Always the best of those that are the first of their part. In this way the order is the same however many
	// of each are here.
	at := q.offset
	if len(parts) > 1 {
		at = 0
	}
	seen, skipped := at, 0
	for ; seen < to; seen++ {
		var best *part
		for _, p := range good {
			if len(p.found) > 0 && (best == nil || p.found[0].Rank > best.found[0].Rank) {
				best = p
			}
		}
		if best == nil {
			break
		}
		r := best.found[0]
		best.found = best.found[1:]
		if seen < q.offset {
			continue
		}
		before := len(out.Files)
		for _, t := range best.of {
			if rest, in := below(r.Path, t.Root); in && rest != "" {
				out.Files = append(out.Files, File{Path: t.name(rest), Type: drive.Entry{Name: path.Base(rest)}.Kind(), Size: r.Size, Modified: r.Modified, Summary: r.Summary, Skipped: skipped})
				skipped = 0
				break
			}
		}
		if len(out.Files) == before {
			skipped++
		}
	}
	// The server counts those too that were left out here.
	if seen > q.offset && seen < out.Total {
		out.Next = seen
	}
	return out, nil
}

// answering adds what is asked about files to the handler.
func (s *service) answering(m *http.ServeMux) {
	// send writes an answer, or why there is none.
	send := func(w http.ResponseWriter, answer any, err error) {
		if err == nil {
			Send(w, http.StatusOK, answer)
			return
		}
		var r *Refusal
		if !errors.As(err, &r) {
			r = &Refusal{Text: why(err), Kind: "failed"}
		}
		code := http.StatusUnprocessableEntity
		switch {
		case errors.Is(err, drive.ErrSignedOut):
			r = &Refusal{Text: r.Text, Kind: "sign-in", Try: "spoondrive login"}
			code = http.StatusUnauthorized
		case r.Kind == "usage":
			r = &Refusal{Text: r.Text, Kind: r.Kind, Try: "GET /api"}
			code = http.StatusBadRequest
		}
		Send(w, code, r)
	}
	files := func(at string, names []string, answer func(context.Context, question) (any, error)) {
		m.HandleFunc(at, func(w http.ResponseWriter, r *http.Request) {
			if !only(w, r, names...) {
				return
			}
			q, err := questionOf(r.Form, time.Now())
			if err != nil {
				send(w, nil, err)
				return
			}
			got, err := answer(r.Context(), q)
			send(w, got, err)
		})
	}
	files("GET /api/files", append([]string{"sort", "offset", "limit"}, filters...), func(ctx context.Context, q question) (any, error) { return s.find(ctx, q) })
	files("GET /api/folder", []string{"in", "offset", "limit"}, func(ctx context.Context, q question) (any, error) { return s.list(ctx, q) })
	files("GET /api/count", append([]string{"by"}, filters...), func(ctx context.Context, q question) (any, error) { return s.count(ctx, q) })
	files("GET /api/search", []string{"words", "in", "types", "offset", "limit"}, func(ctx context.Context, q question) (any, error) { return s.search(ctx, q) })
	m.HandleFunc("GET /api/address", func(w http.ResponseWriter, r *http.Request) {
		if only(w, r, "path") {
			got, err := s.address(r.Context(), r.Form.Get("path"))
			send(w, got, err)
		}
	})
	m.HandleFunc("GET /api/path", func(w http.ResponseWriter, r *http.Request) {
		if only(w, r, "address") {
			got, err := s.spot(r.Context(), r.Form.Get("address"))
			send(w, got, err)
		}
	})
	m.HandleFunc("GET /api/text", func(w http.ResponseWriter, r *http.Request) {
		if !only(w, r, "path", "about", "offset", "limit") {
			return
		}
		offset, most := 0, 0
		for name, to := range map[string]*int{"offset": &offset, "limit": &most} {
			if t := r.Form.Get(name); t != "" {
				n, err := strconv.ParseUint(t, 10, 31)
				if err != nil {
					send(w, nil, usage("%s has to be a whole number from 0", name))
					return
				}
				*to = int(n)
			}
		}
		got, err := s.read(r.Context(), r.Form.Get("path"), r.Form.Get("about"), offset, most)
		send(w, got, err)
	})
}

// Size reads 10G, 500M or 2 TB.
func Size(text string) (int64, error) {
	s := strings.ToUpper(strings.TrimSpace(text))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "I")
	unit := int64(1)
	for i, letter := range []string{"K", "M", "G", "T"} {
		if rest, found := strings.CutSuffix(s, letter); found {
			s, unit = strings.TrimSpace(rest), 1<<(10*(i+1))
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	// Most likely it was meant in gigabytes, and not in bytes.
	if err == nil && unit == 1 && n > 0 {
		return 0, fmt.Errorf("%q has no unit. Write %sG or %sM", text, s, s)
	}
	// Written so that it also refuses what is no number at all, which ParseFloat knows by name.
	if err != nil || !(n > 0 && n <= 1<<20) {
		return 0, fmt.Errorf("%q is not a size. Write 10G or 500M", text)
	}
	return int64(n * float64(unit)), nil
}

// When reads a day such as 2026-12-19, a month, a year, an exact time, or how long ago something was: 12h, 7d, 2w,
// 3m or 1y. A day begins when it does here.
func When(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	switch strings.ToLower(text) {
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), nil
	case "yesterday":
		return time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, now.Location()), nil
	}
	for _, form := range []string{"2006-01-02", "2006-01", "2006", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(form, text, now.Location()); err == nil {
			return t, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return t, nil
	}
	if len(text) > 1 {
		if n, err := strconv.ParseUint(text[:len(text)-1], 10, 16); err == nil {
			n := int(n)
			switch text[len(text)-1] | 0x20 {
			case 'h':
				return now.Add(-time.Duration(n) * time.Hour), nil
			case 'd':
				return now.AddDate(0, 0, -n), nil
			case 'w':
				return now.AddDate(0, 0, -7*n), nil
			case 'm':
				return now.AddDate(0, -n, 0), nil
			case 'y':
				return now.AddDate(-n, 0, 0), nil
			}
		}
	}
	return time.Time{}, usage("%q is no time. Write 2026-12-19, or 7d for a week ago", text)
}
