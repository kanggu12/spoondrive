package sharepoint

import (
	"context"
	"net/url"
	"path"
	"slices"
	"strings"
)

// ofOffice are the ends of the names of files that Office opens in a browser, where several people can write at the same time.
var ofOffice = []string{".docx", ".docm", ".doc", ".dotx", ".xlsx", ".xlsm", ".xlsb", ".xls", ".pptx", ".pptm", ".ppt", ".ppsx", ".potx", ".odt", ".ods", ".odp", ".one", ".vsdx"}

// Page returns the address at which a browser shows a file or a folder. The plain address of a file has the browser download it.
func (c *Server) Page(ctx context.Context, web, root, p string, folder bool) string {
	at := path.Join(root, p)
	if !folder && slices.Contains(ofOffice, strings.ToLower(path.Ext(p))) {
		return c.Host + escape(at) + "?web=1"
	}
	// This is what the browser has in its address bar when somebody has found the file there.
	var list struct{ DefaultViewUrl string }
	of := "@l=" + url.QueryEscape("'"+strings.ReplaceAll(root, "'", "''")+"'")
	if err := c.get(ctx, web, "/_api/web/GetList(@l)?$select=DefaultViewUrl&"+of, &list); err != nil || !strings.HasPrefix(list.DefaultViewUrl, "/") {
		// Of a folder the server makes the same out of the plain one, once somebody is signed in.
		if folder {
			return c.Host + escape(at)
		}
		return c.Host + escape(at) + "?web=1"
	}
	in := func(p string) string { return strings.ReplaceAll(url.QueryEscape(p), "+", "%20") }
	page := c.Host + escape(list.DefaultViewUrl) + "?id=" + in(at)
	if !folder {
		page += "&parent=" + in(path.Dir(at))
	}
	return page
}
