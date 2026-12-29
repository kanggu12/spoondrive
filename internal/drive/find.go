package drive

import (
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Fold is a name as it is compared: without a difference between large and small letters, and between the two
// ways to write an accent or a Korean syllable. A Mac sends the one, and a keyboard writes the other.
func Fold(s string) string {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return strings.ToLower(norm.NFC.String(s))
		}
	}
	return strings.ToLower(s)
}

// Query says what to look for. What is empty takes everything.
type Query struct {
	// Words all have to be in the name or in the folders above it, and one of them at least in the name. One
	// with * or ? in it stands for the whole name.
	Words []string
	// In is a folder, and Here says that only what is directly in it counts.
	In   string
	Here bool
	// Under is what the library is called. It counts like the names of the folders.
	Under string
	// Kinds are endings such as docx, or "folder", or "file" for anything else.
	Kinds []string
	// After and Before are times of the last change. A folder has none.
	After, Before time.Time
	// Least and Most are sizes in bytes. 0 means no limit.
	Least, Most int64
}

// Hit is a file or a folder that was found.
type Hit struct {
	Path string
	Entry
	// Rank says how well the name fits the words: the more the better.
	Rank int
}

// Kind is the ending of a name as people say it, or "folder", or "" when it has none.
func (e Entry) Kind() string {
	if e.Folder {
		return "folder"
	}
	// ".bashrc" has no ending.
	if at := strings.LastIndexByte(e.Name, '.'); at > 0 && at < len(e.Name)-1 {
		return strings.ToLower(e.Name[at+1:])
	}
	return ""
}

// Folder returns the path of a folder as the server writes it, and whether there is one. Large and small letters do
// not have to fit.
func (x *Index) Folder(p string) (string, bool) {
	if _, there := x.at[p]; there {
		return p, true
	}
	want, found := Fold(p), ""
	for _, f := range x.folders {
		if len(f) > 0 && Fold(f) == want {
			if found != "" {
				return "", false
			}
			found = f
		}
	}
	return found, found != ""
}

// Has says whether there is a file or a folder with this path. Large and small letters do not have to fit.
func (x *Index) Has(p string) bool {
	in, there := x.Folder(parent(p))
	if parent(p) == "" {
		in, there = "", true
	}
	if !there {
		return false
	}
	n, name := x.at[in], Fold(p[strings.LastIndexByte(p, '/')+1:])
	return slices.Contains(x.folded[x.first[n]:x.first[n+1]], name)
}

// Find calls hit for everything that fits. It ends early when hit says so.
func (x *Index) Find(q Query, hit func(Hit) bool) {
	from, there := int32(0), true
	if q.In != "" {
		if from, there = x.at[q.In]; !there {
			return
		}
	}
	// Each word is one bit. all is what has to be set.
	var words, globs []string
	for _, w := range q.Words {
		for _, w := range strings.Fields(Fold(w)) {
			if strings.ContainsAny(w, "*?") {
				// These two are letters here like all others.
				globs = append(globs, strings.NewReplacer(`\`, `\\`, "[", `\[`).Replace(w))
			} else if !slices.Contains(words, w) && len(words) < 64 {
				words = append(words, w)
			}
		}
	}
	all := uint64(1)<<len(words) - 1
	if len(words) == 64 {
		all = ^uint64(0)
	}
	has := func(name string) (bits uint64) {
		for i, w := range words {
			if strings.Contains(name, w) {
				bits |= 1 << i
			}
		}
		return bits
	}
	under := has(Fold(q.Under))
	kinds := make([]string, len(q.Kinds))
	for i, k := range q.Kinds {
		kinds[i] = strings.TrimPrefix(strings.ToLower(k), ".")
	}
	below := q.In + "/"
	for n, folder := range x.folders {
		inside := int32(n) == from || !q.Here && (q.In == "" || strings.HasPrefix(folder, below))
		if !inside || x.first[n] == x.first[n+1] {
			continue
		}
		// What the folders above say counts for all that is in them.
		above := uint64(0)
		if len(words) > 1 {
			above = under | has(Fold(folder))
		}
		for i := x.first[n]; i < x.first[n+1]; i++ {
			name := x.folded[i]
			own := has(name)
			if own|above != all || own == 0 && all != 0 {
				continue
			}
			if slices.ContainsFunc(globs, func(g string) bool { is, _ := path.Match(g, name); return !is }) {
				continue
			}
			e := x.entry(int(i), x.tags[i])
			if !q.fits(e, kinds) {
				continue
			}
			if !hit(Hit{path.Join(folder, e.Name), e, rank(name, words)}) {
				return
			}
		}
	}
}

func (q *Query) fits(e Entry, kinds []string) bool {
	if len(kinds) > 0 {
		kind := e.Kind()
		if !slices.Contains(kinds, kind) && (e.Folder || !slices.Contains(kinds, "file")) {
			return false
		}
	}
	if !q.After.IsZero() && (e.Folder || e.Modified.Before(q.After)) || !q.Before.IsZero() && (e.Folder || !e.Modified.Before(q.Before)) {
		return false
	}
	return (q.Least == 0 || !e.Folder && e.Size >= q.Least) && (q.Most == 0 || !e.Folder && e.Size <= q.Most)
}

// rank says how well a name fits words. One that is the whole name comes before one that begins a word of it,
// and that before one in the middle. A short name says more about a word than a long one does.
func rank(name string, words []string) int {
	if len(words) == 0 {
		return 0
	}
	points := 0
	stem := strings.TrimSuffix(name, path.Ext(name))
	for _, w := range words {
		at := strings.Index(name, w)
		switch {
		case at < 0:
			// It is in the name of a folder.
			points += 10
		case w == stem || w == name:
			points += 100
		case at == 0:
			points += 60
		case strings.ContainsRune(" _-.([", rune(name[at-1])):
			points += 50
		default:
			points += 30
		}
	}
	return points*100/len(words) - min(len(name), 99)
}
