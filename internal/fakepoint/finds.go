package fakepoint

import (
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// scheme is what addresses begin with that this server gives out.
func scheme(r *http.Request) string {
	if r.TLS != nil {
		return "https://"
	}
	return "http://"
}

// siteOf is the innermost site that a path is in. The lock is held.
func (s *Server) siteOf(p string) string {
	for at := path.Clean("/" + p); at != "/"; at = path.Dir(at) {
		if _, is := s.sites[at]; is {
			return at
		}
	}
	return ""
}

// finds answers what the search is asked for sites and libraries. Unlike the sites themselves, it says nothing of what is closed to a
// person, except for a whole site that was closed since. The lock is held.
func (s *Server) finds(r *http.Request, answer func(any)) {
	q := r.URL.Query()
	what := strings.Trim(q.Get("querytext"), "'")
	home := scheme(r) + r.Host
	var rows []map[string]string
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.0000000Z") }
	switch {
	case strings.Contains(what, "contentclass:STS_ListItem_DocumentLibrary"):
		// The newest file of each library, with the newest of these first.
		newest := map[string]string{}
		for p, f := range s.files {
			root := s.library(p)
			if strings.Contains(q.Get("querytemplate"), "EditorOWSUSER:{User.AccountName}") && !f.Mine || root == "" || s.shut(p) {
				continue
			}
			if last := newest[root]; last == "" || f.Modified.After(s.files[last].Modified) {
				newest[root] = p
			}
		}
		for _, p := range slices.SortedFunc(maps.Values(newest), func(a, b string) int { return s.files[b].Modified.Compare(s.files[a].Modified) }) {
			rows = append(rows, map[string]string{"Path": home + p, "LastModifiedTime": stamp(s.files[p].Modified)})
		}
	case strings.Contains(what, "contentclass:STS_List_DocumentLibrary"):
		for _, root := range slices.Sorted(maps.Keys(s.libs)) {
			if s.shut(root) {
				continue
			}
			// The name of the site comes first in many of them, and not in others.
			site, title := s.sites[path.Dir(root)], s.libs[root]
			if len(rows)%2 == 0 {
				title = site + " - " + title
			}
			rows = append(rows, map[string]string{"Path": home + root + "/Forms/AllItems.aspx", "Title": title, "SiteTitle": site})
			// What every site has beside its own.
			if own := path.Dir(root) + "/SiteAssets"; !slices.ContainsFunc(rows, func(x map[string]string) bool { return x["Path"] == home+own+"/Forms/AllItems.aspx" }) {
				rows = append(rows, map[string]string{"Path": home + own + "/Forms/AllItems.aspx", "Title": "Site Assets", "SiteTitle": site})
			}
		}
		// And the OneDrive of somebody else, which does not open.
		rows = append(rows, map[string]string{"Path": home + "/personal/sora_contoso_com/Documents/Forms/All.aspx", "Title": "Documents", "SiteTitle": "Sora Lee"})
	default:
		for _, web := range slices.Sorted(maps.Keys(s.sites)) {
			// Sites in other sites are of another kind.
			if s.siteOf(path.Dir(web)) == "" {
				rows = append(rows, map[string]string{"Path": home + web, "Title": s.sites[web]})
			}
		}
	}
	if s.unlisted && strings.Contains(what, "DocumentLibrary") {
		rows = nil
	}
	// Like the real one it sends no more than 500 at once, or fewer when asked for fewer.
	limit, _ := strconv.Atoi(q.Get("rowlimit"))
	start, _ := strconv.Atoi(q.Get("startrow"))
	total := len(rows)
	rows = rows[min(start, total):]
	rows = rows[:min(limit, 500, len(rows))]
	out := []any{}
	for _, one := range rows {
		cells := []any{}
		for _, k := range slices.Sorted(maps.Keys(one)) {
			cells = append(cells, map[string]any{"Key": k, "Value": one[k]})
		}
		out = append(out, map[string]any{"Cells": cells})
	}
	answer(map[string]any{"PrimaryQueryResult": map[string]any{"RelevantResults": map[string]any{
		"TotalRows": total, "Table": map[string]any{"Rows": out}}}})
}

// Unlisted has the search leave out all libraries, as in a company that has set it so.
func (s *Server) Unlisted(is bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unlisted = is
}
