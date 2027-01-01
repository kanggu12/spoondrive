// Package sharepoint reads a SharePoint Online document library with the sign-in of a web browser.
package sharepoint

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Library is a document library, or a folder in one.
type Library struct {
	// Host is the scheme and the server, such as https://contoso.sharepoint.com.
	Host string
	// Root is the decoded path on that server, with no slash at its end.
	Root string
}

// ParseLibrary reads an address as people have it: copied from the browser's address bar, with
// the page that shows the library and the folder that was open, or the plain address.
func ParseLibrary(raw string) (Library, error) {
	u, err := url.Parse(strings.TrimSpace(Unwrapped(raw)))
	if err != nil {
		return Library{}, fmt.Errorf("the address cannot be read: %w", err)
	}
	// The cookie is as good as a password, so it never goes out unencrypted. A server on this
	// machine is the exception, because the tests run one.
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return Library{}, errors.New("the address must start with https://")
	}
	if !isServer(u.Host) {
		return Library{}, errors.New("the address names no server")
	}
	root := unlettered(u.Path)
	isPage := strings.HasSuffix(strings.ToLower(root), ".aspx")
	// The browser shows a library as .../Shared Documents/Forms/AllItems.aspx.
	if at := strings.Index(root, "/Forms/"); at > 0 && isPage {
		root = root[:at]
	}
	// The folder that was open is in the query, as a path from the server's root. Newer pages call it
	// id and older ones RootFolder, and the own OneDrive is at /my. Some that show a document call its path sourcedoc.
	if isPage || strings.TrimSuffix(root, "/") == "/my" {
		query, err := url.ParseQuery(u.RawQuery)
		found := false
		for name, values := range query {
			if name = strings.ToLower(name); (name == "id" || name == "rootfolder" || name == "sourcedoc") && strings.HasPrefix(values[0], "/") {
				root, found = values[0], true
			}
		}
		if err != nil && !found {
			// The folder may be in the part that is damaged, and without it this would mean the whole library.
			return Library{}, fmt.Errorf("the address cannot be read: %w", err)
		}
	}
	// Clean also drops the slash at the end and any "..", so that Root compares as text.
	root = path.Clean("/" + root)
	if root == "/" {
		return Library{}, errors.New("the address names a server but no library")
	}
	return Library{Host: u.Scheme + "://" + strings.ToLower(u.Host), Root: root}, nil
}

// ParseHost reads the address of a server: contoso.sharepoint.com, or anything copied from there.
func ParseHost(raw string) (string, error) {
	raw = strings.TrimSpace(Unwrapped(raw))
	// People leave out what a browser fills in.
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	// What people type for a sign-in elsewhere. As an address it would be a name for the server
	// contoso.com, and the window would open there.
	if err == nil && u.User != nil && strings.Trim(u.Path, "/") != "" {
		return "", errors.New("the address has a name in front of the server")
	}
	if err == nil && u.User != nil {
		return "", fmt.Errorf("%s is an e-mail address. You type it in the window", strings.TrimPrefix(raw, "https://"))
	}
	if err != nil || !isServer(u.Host) {
		return "", errors.New("the address names no server")
	}
	// "finance/doc" is a library, and not the company Finance.
	if short := !strings.ContainsAny(u.Host, ".:") && u.Host != "localhost"; short && strings.Trim(u.Path, "/") != "" {
		return "", fmt.Errorf("%q is a library, and this takes a server", strings.TrimPrefix(raw, "https://"))
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopback(u.Hostname())) {
		return "", errors.New("the address must start with https://")
	}
	host := strings.ToLower(u.Host)
	// "contoso" alone is what people call their SharePoint.
	if !strings.ContainsAny(host, ".:") && host != "localhost" {
		host += ".sharepoint.com"
	}
	if name := (&url.URL{Host: host}).Hostname(); !isLoopback(name) && !isSharePoint(name) {
		return "", fmt.Errorf("%s is %w%s", host, ErrElsewhere, inTeams(name))
	}
	return u.Scheme + "://" + host, nil
}

// ErrElsewhere means that an address is not one of SharePoint. A window would open there, and nobody
// could ever sign in to SharePoint in it.
var ErrElsewhere = errors.New("not a SharePoint address")

// isSharePoint says whether a server is one of SharePoint Online: that of the world, the two of the
// government of the United States, and the one in China.
func isSharePoint(host string) bool {
	return slices.ContainsFunc([]string{".sharepoint.com", ".sharepoint.us", ".sharepoint-mil.us", ".sharepoint.cn"}, func(end string) bool {
		return strings.HasSuffix(host, end) && len(host) > len(end)
	})
}

// inTeams helps with the address that people copy most, after those of SharePoint.
func inTeams(host string) string {
	if strings.Contains(host, "teams.") {
		return ". In Teams, \"Open in SharePoint\" leads to one"
	}
	return ""
}

// IsAddress says whether a text is an address and not the name of a library. People also copy it
// without the https://, which some browsers do not show.
func IsAddress(text string) bool {
	host, _, below := strings.Cut(strings.ToLower(strings.TrimSpace(text)), "/")
	return strings.Contains(text, "://") || below && strings.Contains(host, ".sharepoint.")
}

// Full returns an address with the https:// that it may lack.
func Full(address string) string {
	address = strings.TrimSpace(Unwrapped(address))
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	return address
}

// guards are the servers that Outlook and Teams put before each link, with the link in their address.
const guards = ".safelinks.protection.outlook.com"

// Unwrapped returns the link that somebody has sent, when this is what Outlook has made of it: https://eur01.safelinks.protection.outlook.com/?url=https%3A...
// Every other address comes back as it is.
func Unwrapped(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), guards) {
		return raw
	}
	if to := u.Query().Get("url"); strings.HasPrefix(to, "https://") {
		return to
	}
	return raw
}

// SharedLink returns the address when it is a link that SharePoint made for sharing, else nil.
// Such a link has no path in it, only a code: /:f:/s/finance/EhT0c...
func SharedLink(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(Unwrapped(raw)))
	if err != nil || !strings.HasPrefix(u.Path, "/:") || unlettered(u.Path) != u.Path {
		return nil
	}
	// The request goes out as it is, with the sign-in. One with ".." in it would ask for any page of the server.
	if strings.Contains(strings.ReplaceAll(u.Path, `\`, "/")+"/", "/../") {
		return nil
	}
	return u
}

// unlettered takes off what SharePoint puts before the path of a file or a folder when somebody copies its link: /:w:/r/sites/finance/... The letter is for the
// kind of file, and the r says that the path follows. Links with another letter there have a code instead, and stay as they are.
func unlettered(p string) string {
	kind, rest, found := strings.Cut(strings.TrimPrefix(p, "/:"), ":/r/")
	if !strings.HasPrefix(p, "/:") || !found || len(kind) != 1 {
		return p
	}
	return "/" + rest
}

// layouts is where the pages of a site begin that belong to no library.
var layouts = regexp.MustCompile(`(?i)/_layouts/`)

// Document returns the site and the number of a document when that is all that an address says about it, as that of a page in which Word, Excel or PowerPoint
// has it open: /sites/finance/_layouts/15/Doc.aspx?sourcedoc={...}. For all other addresses, id is "".
func Document(raw string) (web, id string) {
	u, err := url.Parse(strings.TrimSpace(Unwrapped(raw)))
	if err != nil {
		return "", ""
	}
	p := unlettered(u.Path)
	// Not by the text in small letters: some of them take more room than the large ones.
	at := layouts.FindStringIndex(p)
	if at == nil {
		return "", ""
	}
	// What is damaged in the rest of it does not matter here.
	query, _ := url.ParseQuery(u.RawQuery)
	for name, values := range query {
		if !strings.EqualFold(name, "sourcedoc") {
			continue
		}
		if id = strings.ToLower(strings.Trim(values[0], "{}")); aNumber.MatchString(id) {
			return p[:at[0]], id
		}
	}
	return "", ""
}

// isServer says whether a text can be the name of a server, with its port. The standard library
// lets through nearly everything here, and the name goes on to other programs.
func isServer(host string) bool {
	if host == "" || strings.HasPrefix(host, ".") || strings.HasPrefix(host, "-") {
		return false
	}
	for _, r := range host {
		// The last three are for a port and for an address like [::1].
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune(".-:[]", r) {
			return false
		}
	}
	return true
}

// isLoopback says whether a host name is this machine.
func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// escape writes a decoded path the way a URL carries it. Each part is escaped by itself, which
// keeps the slashes and covers '[', ']', '#', '%' and letters outside ASCII.
func escape(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
