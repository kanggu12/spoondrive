package sharepoint

import (
	"strings"
	"testing"
)

// TestPage makes the addresses of files and folders, and reads them as those that somebody has copied out of a browser.
func TestPage(t *testing.T) {
	const host, root = "https://contoso.sharepoint.com", "/sites/finance/Shared Documents"
	for _, one := range []struct {
		p      string
		folder bool
		want   string
	}{
		{"Plans/Plan #2 100%.DOCX", false, "/Plans/Plan%20%232%20100%25.DOCX?web=1"},
		{"A & B/it's + 메모?.txt", false, "/A%20&%20B/it%27s%20+%20%EB%A9%94%EB%AA%A8%3F.txt?web=1"},
		{"Quarter 3", true, "/Quarter%203"},
		{"", true, ""},
	} {
		got := Page(host, root, one.p, one.folder)
		if got != host+"/sites/finance/Shared%20Documents"+one.want {
			t.Errorf("%q: %s", one.p, got)
		}
		if l, err := ParseLibrary(got); err != nil || l.Host != host || l.Root != strings.TrimSuffix(root+"/"+one.p, "/") {
			t.Errorf("%q comes back as %q: %v", one.p, l.Root, err)
		}
	}
}
