package sharepoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// TestPage asks for the addresses of files and folders, and reads them as somebody who copies them out of a browser.
func TestPage(t *testing.T) {
	const root = "/sites/finance/Shared Documents"
	fake := fakepoint.New().Sample()
	web := httptest.NewServer(fake)
	defer web.Close()
	s := &Sessions{}
	if err := s.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	c := NewServer(web.URL, s, "test")
	const view = "/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents"
	for _, one := range []struct {
		p      string
		folder bool
		want   string
	}{
		{"Plans/Plan #2 100%.DOCX", false, "/sites/finance/Shared%20Documents/Plans/Plan%20%232%20100%25.DOCX?web=1"},
		{"A & B/it's + 메모.txt", false, view + "%2FA%20%26%20B%2Fit%27s%20%2B%20%EB%A9%94%EB%AA%A8.txt&parent=%2Fsites%2Ffinance%2FShared%20Documents%2FA%20%26%20B"},
		{"Quarter 3", true, view + "%2FQuarter%203"},
		{"", true, view},
	} {
		got := c.Page(t.Context(), "/sites/finance", root, one.p, one.folder)
		if got != web.URL+one.want {
			t.Errorf("%q: %s", one.p, got)
		}
		if l, err := ParseLibrary(got); err != nil || l.Root != strings.TrimSuffix(root+"/"+one.p, "/") {
			t.Errorf("%q comes back as %q: %v", one.p, l.Root, err)
		}
	}
	// Without an answer there is an address all the same.
	mute := httptest.NewServer(http.NotFoundHandler())
	defer mute.Close()
	c = NewServer(mute.URL, s, "test")
	for p, want := range map[string]string{"a b.txt": "/a%20b.txt?web=1", "a b": "/a%20b"} {
		if got := c.Page(t.Context(), "/sites/finance", root, p, !strings.Contains(p, ".")); got != mute.URL+"/sites/finance/Shared%20Documents"+want {
			t.Errorf("%q: %s", p, got)
		}
	}
}
