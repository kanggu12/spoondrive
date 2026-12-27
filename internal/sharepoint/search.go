package sharepoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// Result is a file that the search of SharePoint found.
type Result struct {
	// Path is the decoded path on the server. It is empty for a result that is in none of the places that
	// were asked for: that one only holds its number.
	Path     string
	Size     int64
	Modified time.Time
	// Summary are the places in it with the words.
	Summary string
	// Rank says how well it fits: the more the better.
	Rank float64
}

// Search looks for words in the names and in the contents of files, in all of these libraries and folders. The
// server does that with what it has noted, and no file is read for it. It returns one part of the results
// after the other, from the best on, and how many there are.
func (c *Server) Search(ctx context.Context, words string, roots, kinds []string, from, most int) (found []Result, total int, err error) {
	oneOf := func(property string, values []string) string {
		all := make([]string, len(values))
		for i, v := range values {
			// Nothing gets out of the quotes: a path has none, and what somebody typed loses them.
			all[i] = property + `:"` + strings.ReplaceAll(v, `"`, "") + `"`
		}
		return "(" + strings.Join(all, " OR ") + ")"
	}
	paths := make([]string, len(roots))
	for i, r := range roots {
		paths[i] = c.Host + r
	}
	// Folders are found too, by their names, and the names are what the index has.
	query := "(" + words + ") IsContainer:false " + oneOf("path", paths)
	if len(kinds) > 0 {
		query += " " + oneOf("filetype", kinds)
	}
	at := fmt.Sprintf("/_api/search/query?querytext=%s&selectproperties='Path,Size,LastModifiedTime,HitHighlightedSummary,Rank'&rowlimit=%d&startrow=%d&trimduplicates=false",
		url.QueryEscape("'"+strings.ReplaceAll(query, "'", "''")+"'"), min(most, page), from)
	var got struct {
		PrimaryQueryResult struct {
			RelevantResults struct {
				TotalRows int
				Table     struct {
					Rows []struct {
						Cells []struct{ Key, Value string }
					}
				}
			}
		}
	}
	err = c.get(ctx, "", at, &got)
	if errors.Is(err, drive.ErrSignedOut) && c.helped(ctx) {
		err = c.get(ctx, "", at, &got)
	}
	if err != nil {
		return nil, 0, err
	}
	results := got.PrimaryQueryResult.RelevantResults
	for _, row := range results.Table.Rows {
		cell := map[string]string{}
		for _, x := range row.Cells {
			cell[x.Key] = x.Value
		}
		one := Result{Summary: summary(cell["HitHighlightedSummary"])}
		// Somebody can write a query that leads elsewhere.
		if p, here := cutFold(cell["Path"], c.Host); here && below(p, roots) {
			one.Path = p
		} else {
			one.Summary = ""
		}
		one.Size, _ = strconv.ParseInt(cell["Size"], 10, 64)
		one.Modified, _ = time.Parse(time.RFC3339, cell["LastModifiedTime"])
		// As in all other answers.
		one.Modified = one.Modified.Truncate(time.Second)
		one.Rank, _ = strconv.ParseFloat(cell["Rank"], 64)
		found = append(found, one)
	}
	return found, results.TotalRows, nil
}

// below says whether a path is in one of the folders.
func below(p string, roots []string) bool {
	for _, r := range roots {
		if rest, in := cutFold(p, r); in && strings.HasPrefix(rest, "/") {
			return true
		}
	}
	return false
}

// cutFold is strings.CutPrefix for the paths of a server that knows no difference between large and small letters.
func cutFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// marks are what SharePoint puts into a summary: <c0> around the words, and <ddd/> for what it leaves out.
var marks = regexp.MustCompile(`</?c\d+>`)

func summary(s string) string {
	s = marks.ReplaceAllString(strings.ReplaceAll(s, "<ddd/>", " … "), "")
	return plain(strings.Join(strings.Fields(s), " "))
}
