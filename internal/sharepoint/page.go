package sharepoint

import "path"

// Page returns the address at which a browser shows a file or a folder that is at p in the library, or in the site, at root.
func Page(host, root, p string, folder bool) string {
	at := host + escape(path.Join(root, p))
	if folder {
		return at
	}
	// At the plain address the browser downloads the file. This way SharePoint opens it in Word, Excel or PowerPoint for the web, and
	// everything else in its viewer.
	return at + "?web=1"
}
