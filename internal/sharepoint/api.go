package sharepoint

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// asJSON asks for plain JSON, without the links and types that Microsoft adds by default.
const asJSON = "application/json;odata=nometadata"

// Person is who is signed in.
type Person struct {
	Name  string
	Email string
}

// Found is a library that the signed-in person can open.
type Found struct {
	// Site and Title are the names that people see on the web.
	Site  string
	Title string
	// Web and Root are the decoded paths of the site and of the library on the server.
	Web  string
	Root string
	// Changed is when anybody changed something in it last, and Edited when this person did. One of long ago is not known.
	Changed time.Time
	Edited  time.Time
}

// get asks the server's REST interface. at is an escaped path with its query.
func (c *Server) get(ctx context.Context, web, at string, into any) error {
	got, err := c.ask(ctx, request{method: http.MethodGet, target: web + at, header: map[string]string{"Accept": asJSON}})
	if err != nil {
		return err
	}
	if got.status != http.StatusOK {
		return c.failure(ctx, got, web)
	}
	if err := json.Unmarshal(got.body, into); err != nil {
		return fmt.Errorf("the answer cannot be read: %w", err)
	}
	return nil
}

// Me returns who is signed in. web is a site that this person can open, or "" for the first one.
func (c *Server) Me(ctx context.Context, web string) (Person, error) {
	var me struct{ Title, Email, UserPrincipalName, LoginName string }
	err := c.get(ctx, escape(strings.TrimRight(web, "/")), "/_api/web/currentuser", &me)
	p := Person{Name: me.Title, Email: me.Email}
	if p.Email == "" {
		p.Email = me.UserPrincipalName
	}
	if p.Email == "" {
		// "i:0#.f|membership|name@contoso.com" ends with the address.
		p.Email = me.LoginName[strings.LastIndexByte(me.LoginName, '|')+1:]
	}
	p.Name, p.Email = plain(p.Name), plain(p.Email)
	return p, err
}

// plain takes out of a name what would give orders to a terminal.
func plain(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

// Try finds out whether a cookie signs somebody in to a server, and who that is. It leaves the
// saved sign-ins alone. When the server's first site is closed to them, the sites in webs can say who it is,
// and otherwise the person has no name.
func Try(ctx context.Context, host, cookie, version string, webs ...string) (Person, error) {
	s := &Sessions{}
	if err := s.Save(host, cookie); err != nil {
		return Person{}, err
	}
	c := NewServer(host, s, version)
	p, err := c.Me(ctx, "")
	if errors.Is(err, drive.ErrDenied) {
		// Closed to this person, which the server can only know of someone who is signed in.
		err = nil
		for _, web := range webs {
			if q, err := c.Me(ctx, web); err == nil {
				return q, nil
			}
		}
	}
	return p, err
}

const (
	// page is how many rows the search sends at once, which is the most that it does.
	page = 500
	// mostRows ends the search at a server that never stops sending.
	mostRows = 100_000
)

// found asks the search something, and returns some rows of the answer and how many there are in all.
func (c *Server) found(ctx context.Context, q string) (total int, rows []map[string]string, err error) {
	var found struct {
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
	if err := c.get(ctx, "", "/_api/search/query?"+q, &found); err != nil {
		return 0, nil, err
	}
	got := found.PrimaryQueryResult.RelevantResults
	for _, row := range got.Table.Rows {
		cell := map[string]string{}
		for _, x := range row.Cells {
			cell[x.Key] = x.Value
		}
		rows = append(rows, cell)
	}
	return got.TotalRows, rows, nil
}

// rows returns some of what the search has for something, beginning with number start, and how many there are in all.
func (c *Server) rows(ctx context.Context, what, fields string, start int) (total int, rows []map[string]string, err error) {
	// By their number, because without an order a row can be on two pages and another one on none.
	return c.found(ctx, fmt.Sprintf("querytext='%s'&selectproperties='%s'&sortlist='[docid]:ascending'"+
		"&rowlimit=%d&startrow=%d&trimduplicates=false", what, fields, page, start))
}

// here returns the path of something that the search found, if this cookie opens it. The search also finds the OneDrive of other
// people, and sites on the server's other names.
func (c *Server) here(address string) (string, bool) {
	// It writes names as they are, also those with a % or a # in them, which would be something else in an address.
	p, ok := cutFold(address, c.Host)
	if !ok || p != "" && p[0] != '/' || strings.HasPrefix(strings.ToLower(p), "/personal/") {
		return "", false
	}
	return strings.TrimRight(p, "/"), true
}

// search returns all rows that the search has for something. The first page says how many others there are, and those come at the same
// time. progress hears how many are here, one call at a time.
func (c *Server) search(ctx context.Context, what, fields string, progress func(done, of int)) ([]map[string]string, error) {
	total, all, err := c.rows(ctx, what, fields, 0)
	if err != nil {
		return nil, err
	}
	// A server can send fewer at once than it was asked for.
	step := len(all)
	if total = min(total, mostRows); step == 0 || step >= total {
		return all, nil
	}
	progress(step, total)
	var (
		wait  sync.WaitGroup
		mu    sync.Mutex
		errs  []error
		pages = make([][]map[string]string, (total-1)/step)
		done  = step
	)
	for i := range pages {
		wait.Go(func() {
			_, some, err := c.rows(ctx, what, fields, (i+1)*step)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			pages[i] = some
			done += len(some)
			progress(min(done, total), total)
		})
	}
	wait.Wait()
	return slices.Concat(append([][]map[string]string{all}, pages...)...), errors.Join(errs...)
}

// Sites returns the sites that the search knows, as their titles and paths on the server.
func (c *Server) Sites(ctx context.Context) (map[string]string, error) {
	rows, err := c.search(ctx, "contentclass:STS_Site", "Title,Path", func(int, int) {})
	sites := map[string]string{}
	for _, r := range rows {
		if at, ok := c.here(r["Path"]); ok {
			sites[at] = plain(r["Title"])
		}
	}
	return sites, err
}

// Libraries returns the document libraries of a site.
func (c *Server) Libraries(ctx context.Context, web, title string) ([]Found, error) {
	var lists struct {
		Value []struct {
			Title                string
			LastItemModifiedDate time.Time
			RootFolder           struct{ ServerRelativeUrl string }
		}
	}
	// 101 is the kind of list that is a document library.
	const q = "/_api/web/lists?$filter=BaseTemplate%20eq%20101%20and%20Hidden%20eq%20false" +
		"&$select=Title,LastItemModifiedDate,RootFolder/ServerRelativeUrl&$expand=RootFolder"
	if err := c.get(ctx, escape(web), q, &lists); err != nil {
		return nil, err
	}
	var all []Found
	for _, l := range lists.Value {
		root := path.Clean("/" + l.RootFolder.ServerRelativeUrl)
		if ofTheSite(root) {
			continue
		}
		all = append(all, Found{Site: title, Title: l.Title, Web: web, Root: root, Changed: l.LastItemModifiedDate})
	}
	return all, nil
}

// ofTheSite is whether a library belongs to its site, which keeps pictures of its pages there and the like. Sites and Teams have these
// for themselves, and nobody keeps files in them.
func ofTheSite(root string) bool {
	return slices.ContainsFunc([]string{"SiteAssets", "Style Library", "FormServerTemplates", "Teams Wiki Data"}, func(own string) bool {
		return strings.EqualFold(own, path.Base(root))
	})
}

// Discover returns the libraries that the search knows, of all sites and of the sites in them. It is a few requests, also in a company
// with thousands of them. progress hears how far it is, one call at a time.
func (c *Server) Discover(ctx context.Context, progress func(done, of int)) ([]Found, error) {
	var (
		wait         sync.WaitGroup
		mine, others []map[string]string
	)
	// Only the order depends on these two, so it goes on without them.
	wait.Go(func() { mine, _ = c.lately(ctx, true) })
	wait.Go(func() { others, _ = c.lately(ctx, false) })
	rows, err := c.search(ctx, "contentclass:STS_List_DocumentLibrary", "Title,Path,SiteTitle", progress)
	wait.Wait()
	at, all := map[string]int{}, []Found{}
	for _, r := range rows {
		root, ok := c.here(r["Path"])
		if !ok {
			continue
		}
		// It gives the page that shows the library, which is in the library or in a folder of it.
		if i := strings.LastIndex(root, "/Forms/"); i >= 0 {
			root = root[:i]
		} else if strings.EqualFold(path.Ext(root), ".aspx") {
			root = path.Dir(root)
		}
		if _, twice := at[strings.ToLower(root)]; twice || root == "" || ofTheSite(root) {
			continue
		}
		site := plain(r["SiteTitle"])
		// Many have the name of their site before their own.
		title := cmp.Or(strings.TrimPrefix(plain(r["Title"]), site+" - "), path.Base(root))
		at[strings.ToLower(root)] = len(all)
		all = append(all, Found{Site: site, Title: title, Web: strings.TrimRight(path.Dir(root), "/"), Root: root})
	}
	if err == nil && len(all) == 0 {
		// Some companies have it leave out libraries. The sites themselves know what they have.
		return c.bySite(ctx, progress)
	}
	// note finds the library that a file is in, and keeps the last time that something changed there.
	note := func(rows []map[string]string, of func(*Found) *time.Time) {
		for _, r := range rows {
			t, err := time.Parse(time.RFC3339, r["LastModifiedTime"])
			file, ok := c.here(r["Path"])
			for p := strings.ToLower(path.Dir(file)); err == nil && ok && len(p) > 1; p = path.Dir(p) {
				if i, is := at[p]; is {
					if last := of(&all[i]); t.After(*last) {
						*last = t
					}
					break
				}
			}
		}
	}
	note(others, func(f *Found) *time.Time { return &f.Changed })
	note(mine, func(f *Found) *time.Time { return &f.Changed })
	note(mine, func(f *Found) *time.Time { return &f.Edited })
	byName(all)
	return all, err
}

// lately returns the newest file of each of the sites where something changed last, or where this person has changed something. The
// search itself knows who is asking. Asked for each library, it gives all files.
func (c *Server) lately(ctx context.Context, mine bool) ([]map[string]string, error) {
	// Without the second part, most of what is new are pages that sites make for themselves.
	q := "querytext='contentclass:STS_ListItem_DocumentLibrary%20IsDocument:1'"
	if mine {
		q = "querytext='contentclass:STS_ListItem_DocumentLibrary'&querytemplate='" + url.PathEscape("{searchTerms} EditorOWSUSER:{User.AccountName}") + "'"
	}
	_, rows, err := c.found(ctx, q+fmt.Sprintf("&selectproperties='Path,LastModifiedTime'&collapsespecification='SPSiteURL:1'"+
		"&sortlist='LastModifiedTime:descending'&rowlimit=%d&trimduplicates=false", page))
	return rows, err
}

func byName(all []Found) {
	slices.SortFunc(all, func(a, b Found) int {
		return strings.Compare(strings.ToLower(a.Site+"\x00"+a.Title+"\x00"+a.Root), strings.ToLower(b.Site+"\x00"+b.Title+"\x00"+b.Root))
	})
}

// bySite asks each site that the search knows for its libraries. A site that does not answer
// is left out, and the error says so next to those that did. progress hears how many sites
// answered, one call at a time.
func (c *Server) bySite(ctx context.Context, progress func(done, of int)) ([]Found, error) {
	sites, err := c.Sites(ctx)
	if err != nil {
		return nil, err
	}
	var (
		mu   sync.Mutex
		all  []Found
		errs []error
		done int
		wait sync.WaitGroup
	)
	for web, title := range sites {
		// The server's slots keep this to a few requests at a time.
		wait.Go(func() {
			found, err := c.Libraries(ctx, web, title)
			mu.Lock()
			defer mu.Unlock()
			all = append(all, found...)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", title, err))
			}
			done++
			progress(done, len(sites))
		})
	}
	wait.Wait()
	byName(all)
	return all, errors.Join(errs...)
}

// Resolve turns a link that SharePoint made for sharing into the address of what it opens.
func (c *Server) Resolve(ctx context.Context, link *url.URL) (string, error) {
	to, err := c.resolve(ctx, link)
	// A person waits for this, as for the search.
	if errors.Is(err, drive.ErrSignedOut) && c.helped(ctx) {
		return c.resolve(ctx, link)
	}
	return to, err
}

// resolve is Resolve without the help.
func (c *Server) resolve(ctx context.Context, link *url.URL) (string, error) {
	got, err := c.ask(ctx, request{method: http.MethodGet, target: link.RequestURI()})
	if err != nil {
		return "", err
	}
	to := got.header.Get("Location")
	if to == "" {
		return "", c.failure(ctx, got, "")
	}
	// A relative address is meant from the link on.
	u, err := link.Parse(to)
	if err != nil {
		return "", err
	}
	// Without a sign-in it leads to the page for that, and without the right to one that says no. Neither is a place in a library.
	l, err := ParseLibrary(u.String())
	page := strings.HasSuffix(strings.ToLower(l.Root), ".aspx")
	if _, id := Document(u.String()); id == "" && (err != nil || page || u.Host != link.Host || WebOf(l.Root) == "") {
		// A page that somebody wrote in a site can be shared too. It is none of those below /_layouts/, and is open to this person.
		if err := c.failure(ctx, got, ""); layouts.MatchString(l.Root) || !errors.Is(err, drive.ErrDenied) {
			return "", err
		}
	}
	return u.String(), nil
}

// Look returns the library that an address leads to, with the names people see on the web.
func (c *Server) Look(ctx context.Context, l Library) (Found, error) {
	web, err := c.Web(ctx, l.Root)
	if err != nil {
		return Found{}, err
	}
	site, err := c.title(ctx, web)
	if err != nil {
		return Found{}, err
	}
	// The listing proves that the address leads to a folder which this person can open.
	if _, err := c.Files(l.Root, web).List(ctx, ""); err != nil {
		return Found{}, err
	}
	// The name of a library can differ from its address: Documents is at Shared Documents. A folder in
	// one has no other name.
	if all, err := c.Libraries(ctx, web, site); err == nil {
		if i := slices.IndexFunc(all, func(f Found) bool { return strings.EqualFold(f.Root, l.Root) }); i >= 0 {
			return all[i], nil
		}
	}
	return Found{Site: site, Title: path.Base(l.Root), Web: web, Root: l.Root}, nil
}

// title is the name of a site.
func (c *Server) title(ctx context.Context, web string) (string, error) {
	var site struct{ Title string }
	err := c.get(ctx, escape(web), "/_api/web?$select=Title", &site)
	return plain(site.Title), err
}

// In returns the libraries of a site.
func (c *Server) In(ctx context.Context, web string) ([]Found, error) {
	title, err := c.title(ctx, web)
	if err != nil {
		return nil, err
	}
	return c.Libraries(ctx, web, title)
}

// Web returns the path of the site that something on the server is in, and "" for the server's first site. The address alone does not
// say it: a site can have others in it, which look like folders.
func (c *Server) Web(ctx context.Context, p string) (string, error) {
	outer := WebOf(p)
	// The full address, in quotes. One in it is written twice.
	q := "/_api/SP.Web.GetWebUrlFromPageUrl(@v)?@v='" + strings.ReplaceAll(url.QueryEscape(strings.ReplaceAll(c.Host+p, "'", "''")), "+", "%20") + "'"
	// The outer site can be closed to somebody who may open the one in it, and so can the server's first one.
	for _, from := range slices.Compact([]string{outer, ""}) {
		var at struct{ Value string }
		err := c.get(ctx, escape(from), q, &at)
		if errors.Is(err, drive.ErrSignedOut) || errors.Is(err, drive.ErrOffline) || ctx.Err() != nil {
			return "", err
		}
		if err != nil {
			continue
		}
		if u, err := url.Parse(at.Value); err == nil && strings.EqualFold(u.Scheme+"://"+u.Host, c.Host) {
			return strings.TrimRight(u.Path, "/"), nil
		}
	}
	// What follows says what is wrong with it.
	return outer, nil
}

// WebOf returns the path of the outermost site that a folder is in: /sites/finance for all below it, and ""
// for the server's first site.
func WebOf(root string) string {
	parts := strings.Split(strings.TrimPrefix(root, "/"), "/")
	if len(parts) > 1 && slices.Contains([]string{"sites", "teams", "personal"}, strings.ToLower(parts[0])) {
		return "/" + parts[0] + "/" + parts[1]
	}
	return ""
}
