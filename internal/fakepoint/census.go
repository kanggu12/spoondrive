package fakepoint

import (
	"cmp"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// fields are those of an item that the real one was seen to know. It refuses a question with any other.
var fields = []string{"Id", "FileRef", "FSObjType", "FileSizeDisplay", "Last_x0020_Modified", "Modified", "owshiddenversion", "UniqueId", "File/ETag", "File/Length"}

var (
	aRange = regexp.MustCompile(`^Id ge (\d+) and Id le (\d+)$`)
	aPlace = regexp.MustCompile(`^Paged=TRUE&p_SortBehavior=1&p_ID=(\d+)$`)
)

// census answers what is asked about a list, or about the list that a folder is in. The lock is held.
func (s *Server) census(w http.ResponseWriter, r *http.Request, what string, answer func(any)) {
	refuse := func(code int, format string, args ...any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"odata.error":{"code":"-1, Microsoft.SharePoint.SPException","message":{"lang":"en-US","value":%q}}}`, fmt.Sprintf(format, args...))
	}
	q := r.URL.Query()
	at := strings.ReplaceAll(strings.Trim(q.Get("@l"), "'"), "''", "'")
	root := s.library(at)
	if root == "" {
		refuse(http.StatusNotFound, "File Not Found.")
		return
	}
	if at != root && s.ids[at] == 0 {
		refuse(http.StatusNotFound, "File Not Found.")
		return
	}
	if what == "" && q.Get("$select") == "DefaultViewUrl" {
		answer(map[string]any{"DefaultViewUrl": root + "/Forms/AllItems.aspx"})
		return
	}
	type one struct {
		id     int
		path   string
		folder bool
		file   *File
	}
	var all []one
	for p, f := range s.files {
		if strings.HasPrefix(p, root+"/") {
			all = append(all, one{f.id, p, false, f})
		}
	}
	for p, id := range s.ids {
		// A folder whose last file left is still there on the real one. Here a folder is what files are in, or what somebody
		// made as one.
		if strings.HasPrefix(p, root+"/") && (s.made[p] || slices.ContainsFunc(all, func(o one) bool { return strings.HasPrefix(o.path, p+"/") })) {
			all = append(all, one{id, p, true, nil})
		}
	}
	slices.SortFunc(all, func(a, b one) int { return a.id - b.id })
	if what == "" {
		// The server counts in seconds.
		second := func(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }
		answer(map[string]any{"ItemCount": len(all), "LastItemModifiedDate": second(s.changed[root]), "LastItemDeletedDate": second(s.deleted[root])})
		return
	}
	if what != "/items" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.counts["items"]++
	// Somebody who does not see them finds a list that is shorter than its count.
	all = slices.DeleteFunc(all, func(o one) bool { return s.unseen(o.path) })
	wanted := strings.Split(q.Get("$select"), ",")
	for _, f := range wanted {
		if !slices.Contains(fields, f) {
			refuse(http.StatusBadRequest, "The field or property '%s' does not exist.", f)
			return
		}
		if strings.HasPrefix(f, "File/") && q.Get("$expand") != "File" {
			refuse(http.StatusBadRequest, "The query to field '%s' is not valid. The $select query string must specify the target fields and the $expand query string must contains File.", f)
			return
		}
	}
	if f := q.Get("$filter"); f != "" {
		is := aRange.FindStringSubmatch(f)
		if is == nil {
			refuse(http.StatusInternalServerError, "The attempted operation is prohibited because it exceeds the list view threshold.")
			return
		}
		first, _ := strconv.Atoi(is[1])
		last, _ := strconv.Atoi(is[2])
		all = slices.DeleteFunc(all, func(o one) bool { return o.id < first || o.id > last })
	}
	if token := q.Get("$skiptoken"); token != "" {
		is := aPlace.FindStringSubmatch(token)
		if is == nil {
			refuse(http.StatusBadRequest, "The value of the $skiptoken is not valid.")
			return
		}
		after, _ := strconv.Atoi(is[1])
		all = slices.DeleteFunc(all, func(o one) bool { return o.id <= after })
	}
	top, err := strconv.Atoi(q.Get("$top"))
	if err != nil {
		top = 100
	}
	top = min(top, 5000)
	if s.Page > 0 {
		top = min(top, s.Page)
	}
	next := map[string]any{}
	if len(all) > top {
		all = all[:top]
		again := r.URL.Query()
		again.Set("$skiptoken", fmt.Sprintf("Paged=TRUE&p_SortBehavior=1&p_ID=%d", all[top-1].id))
		next["odata.nextLink"] = "https://" + r.Host + r.URL.Path + "?" + again.Encode()
	}
	value := make([]map[string]any, 0, len(all))
	for _, o := range all {
		row := map[string]any{"ID": o.id}
		for _, f := range wanted {
			switch {
			case f == "Id":
				row["Id"] = o.id
			case f == "FileRef":
				row[f] = o.path
			case f == "FSObjType":
				row[f] = map[bool]int{true: 1}[o.folder]
			case f == "owshiddenversion":
				row[f] = 1
				if !o.folder {
					row[f] = o.file.version
				}
			case o.folder:
				// It has no size and no file, and a time that a listing does not show.
				row[strings.Split(f, "/")[0]] = nil
			case f == "FileSizeDisplay":
				row[f] = strconv.FormatInt(o.file.Size, 10)
			case f == "Last_x0020_Modified":
				row[f] = o.file.Modified.UTC().Format("2006-01-02T15:04:05Z")
			case f == "File/ETag":
				row["File"] = map[string]any{"ETag": o.file.etag()}
			}
		}
		value = append(value, row)
	}
	next["value"] = value
	answer(next)
}

// kql is the part of a query that is a property with a value in quotes.
var kql = regexp.MustCompile(`(path|filetype):"([^"]*)"`)

// search finds files by words in their names and in what is in them, in the folders and of the kinds that the
// query names. The lock is held.
func (s *Server) search(r *http.Request, query string, answer func(any)) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("rowlimit"))
	start, _ := strconv.Atoi(r.URL.Query().Get("startrow"))
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	in, kinds := []string{}, []string{}
	for _, m := range kql.FindAllStringSubmatch(query, -1) {
		if m[1] == "path" {
			in = append(in, strings.ToLower(strings.TrimPrefix(m[2], scheme+r.Host))+"/")
		} else {
			kinds = append(kinds, "."+m[2])
		}
	}
	words := strings.FieldsFunc(strings.ToLower(query[:strings.Index(query, ") ")]), func(r rune) bool { return strings.ContainsRune(` ()"`, r) })
	type hit struct {
		path  string
		times int
	}
	var found []hit
	for p, f := range s.files {
		text := strings.ToLower(path.Base(p) + "\n" + string(f.Data))
		lower := strings.ToLower(p)
		if !slices.ContainsFunc(in, func(at string) bool { return strings.HasPrefix(lower, at) }) ||
			len(kinds) > 0 && !slices.Contains(kinds, path.Ext(lower)) || slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			continue
		}
		times := 0
		for _, w := range words {
			times += strings.Count(text, w)
		}
		found = append(found, hit{p, times})
	}
	slices.SortFunc(found, func(a, b hit) int { return cmp.Or(b.times-a.times, strings.Compare(a.path, b.path)) })
	total := len(found)
	found = found[min(start, total):]
	found = found[:min(limit, 500, len(found))]
	hits := []any{}
	for _, h := range found {
		f := s.files[h.path]
		line := ""
		for l := range strings.Lines(string(f.Data)) {
			for _, w := range words {
				if i := strings.Index(strings.ToLower(l), w); i >= 0 && line == "" {
					line = l[:i] + "<c0>" + l[i:i+len(w)] + "</c0>" + strings.TrimRight(l[i+len(w):], "\r\n") + "<ddd/>"
				}
			}
		}
		hits = append(hits, map[string]any{"Cells": []any{
			map[string]any{"Key": "Path", "Value": scheme + r.Host + h.path},
			map[string]any{"Key": "Size", "Value": strconv.FormatInt(f.Size, 10)},
			map[string]any{"Key": "LastModifiedTime", "Value": f.Modified.UTC().Format("2006-01-02T15:04:05.0000000Z")},
			map[string]any{"Key": "HitHighlightedSummary", "Value": line},
			map[string]any{"Key": "Rank", "Value": strconv.Itoa(h.times)},
		}})
	}
	answer(map[string]any{"PrimaryQueryResult": map[string]any{"RelevantResults": map[string]any{
		"TotalRows": total, "Table": map[string]any{"Rows": hits}}}})
}
