package sharepoint

import (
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
	Web     string
	Root    string
	Items   int
	Changed time.Time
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
	// page is how many sites the search sends at once, which is the most that it does.
	page = 500
	// mostSites ends the search at a server that never stops sending.
	mostSites = 100_000
)

// Sites returns the sites that the search knows, as their titles and paths on the server.
func (c *Server) Sites(ctx context.Context) (map[string]string, error) {
	sites := map[string]string{}
	for start := 0; ; {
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
		q := fmt.Sprintf("/_api/search/query?querytext='contentclass:STS_Site'&selectproperties='Title,Path'"+
			"&rowlimit=%d&startrow=%d&trimduplicates=false", page, start)
		if err := c.get(ctx, "", q, &found); err != nil {
			return nil, err
		}
		got := found.PrimaryQueryResult.RelevantResults
		for _, row := range got.Table.Rows {
			cell := map[string]string{}
			for _, x := range row.Cells {
				cell[x.Key] = x.Value
			}
			u, err := url.Parse(cell["Path"])
			// The search also finds the OneDrive of other people and sites on the server's other
			// names, which this cookie does not open.
			if err != nil || !strings.EqualFold(u.Scheme+"://"+u.Host, c.Host) || strings.HasPrefix(u.Path, "/personal/") {
				continue
			}
			sites[strings.TrimRight(u.Path, "/")] = plain(cell["Title"])
		}
		// A large company has more than one page of them.
		start += len(got.Table.Rows)
		if len(got.Table.Rows) == 0 || start >= min(got.TotalRows, mostSites) {
			return sites, nil
		}
	}
}

// Libraries returns the document libraries of a site.
func (c *Server) Libraries(ctx context.Context, web, title string) ([]Found, error) {
	var lists struct {
		Value []struct {
			Title                string
			ItemCount            int
			LastItemModifiedDate time.Time
			RootFolder           struct{ ServerRelativeUrl string }
		}
	}
	// 101 is the kind of list that is a document library.
	const q = "/_api/web/lists?$filter=BaseTemplate%20eq%20101%20and%20Hidden%20eq%20false" +
		"&$select=Title,ItemCount,LastItemModifiedDate,RootFolder/ServerRelativeUrl&$expand=RootFolder"
	if err := c.get(ctx, escape(web), q, &lists); err != nil {
		return nil, err
	}
	var all []Found
	for _, l := range lists.Value {
		root := path.Clean("/" + l.RootFolder.ServerRelativeUrl)
		// Sites and Teams have these for themselves, and nobody keeps files in them.
		if slices.Contains([]string{"SiteAssets", "Style Library", "FormServerTemplates", "Teams Wiki Data"}, path.Base(root)) {
			continue
		}
		all = append(all, Found{Site: title, Title: l.Title, Web: web, Root: root, Items: l.ItemCount, Changed: l.LastItemModifiedDate})
	}
	return all, nil
}

// Discover returns the libraries of all sites that the search knows. A site that does not answer
// is left out, and the error says so next to those that did. progress hears how many sites
// answered, one call at a time.
func (c *Server) Discover(ctx context.Context, progress func(done, of int)) ([]Found, error) {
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
	slices.SortFunc(all, func(a, b Found) int {
		return strings.Compare(strings.ToLower(a.Site+"\x00"+a.Title), strings.ToLower(b.Site+"\x00"+b.Title))
	})
	return all, errors.Join(errs...)
}

// Resolve turns a link that SharePoint made for sharing into the address of what it opens.
func (c *Server) Resolve(ctx context.Context, link *url.URL) (string, error) {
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
	return u.String(), nil
}

// Look returns the library that an address leads to, with the names people see on the web.
func (c *Server) Look(ctx context.Context, l Library) (Found, error) {
	web := WebOf(l.Root)
	var site struct{ Title string }
	if err := c.get(ctx, escape(web), "/_api/web?$select=Title", &site); err != nil {
		return Found{}, err
	}
	// The listing proves that the address leads to a folder which this person can open.
	entries, err := c.Files(l.Root, web).List(ctx, "")
	if err != nil {
		return Found{}, err
	}
	// The name of a library can differ from its address: Documents is at Shared Documents. A folder in
	// one has no other name.
	if all, err := c.Libraries(ctx, web, site.Title); err == nil {
		if i := slices.IndexFunc(all, func(f Found) bool { return strings.EqualFold(f.Root, l.Root) }); i >= 0 {
			return all[i], nil
		}
	}
	return Found{Site: site.Title, Title: path.Base(l.Root), Web: web, Root: l.Root, Items: len(entries)}, nil
}

// WebOf returns the path of the site that a folder is in: /sites/finance for all below it, and ""
// for the server's first site.
func WebOf(root string) string {
	parts := strings.Split(strings.TrimPrefix(root, "/"), "/")
	if len(parts) > 1 && slices.Contains([]string{"sites", "teams", "personal"}, strings.ToLower(parts[0])) {
		return "/" + parts[0] + "/" + parts[1]
	}
	return ""
}
