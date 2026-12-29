package sharepoint

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestChooseProxy(t *testing.T) {
	for _, c := range []struct{ list, past, to, want string }{
		{"proxy:8080", "", "https://contoso.sharepoint.com", "http://proxy:8080"},
		{"http=one:80;https=two:81", "", "https://contoso.sharepoint.com", "http://two:81"},
		{"http=one:80", "", "https://contoso.sharepoint.com", ""},
		{"one:80;two:80", "<local>", "https://contoso.sharepoint.com", "http://one:80"},
		{"one:80", "*.SharePoint.com;<local>", "https://contoso.sharepoint.com", ""},
		{"one:80", "https://*.sharepoint.com", "https://contoso.sharepoint.com", ""},
		{"one:80", "<local>", "http://intranet", ""},
		{"https://one:443", "", "https://contoso.sharepoint.com", "https://one:443"},
	} {
		to, _ := url.Parse(c.to)
		got := ""
		if by := choose(c.list, c.past, to); by != nil {
			got = by.String()
		}
		if got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

// TestProxyOfWindows writes a proxy into the settings of this person, and then the address of a script. Both times the
// request has to come out of the proxy.
func TestProxyOfWindows(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this changes the settings of Windows, and runs only on one that is thrown away")
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "contoso.test" {
			io.WriteString(w, "through the proxy")
			return
		}
		if strings.HasSuffix(r.URL.Path, "proxy.pac") {
			w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
			io.WriteString(w, `function FindProxyForURL(url, host) { return host == "contoso.test" ? "PROXY `+r.Host+`" : "DIRECT"; }`)
		}
	}))
	defer proxy.Close()
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	// This one is made of the others, and is taken before them.
	connections, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings\Connections`, registry.SET_VALUE)
	if err == nil {
		_ = connections.DeleteValue("DefaultConnectionSettings")
		connections.Close()
	}
	reach := func(what string) {
		t.Helper()
		c := http.Client{Transport: &http.Transport{Proxy: newProxy("http://contoso.test")}}
		got, err := c.Get("http://contoso.test/")
		if err != nil {
			t.Errorf("%s: %v", what, err)
			return
		}
		defer got.Body.Close()
		if said, _ := io.ReadAll(got.Body); string(said) != "through the proxy" {
			t.Errorf("%s: %s", what, said)
		}
		if by := ofWindows("http://127.0.0.1:1"); by != nil {
			t.Errorf("%s: this computer is reached through %s", what, by)
		}
	}
	_ = k.SetStringValue("ProxyServer", strings.TrimPrefix(proxy.URL, "http://"))
	_ = k.SetDWordValue("ProxyEnable", 1)
	reach("written down")
	_ = k.SetDWordValue("ProxyEnable", 0)
	_ = k.DeleteValue("ProxyServer")
	_ = k.SetStringValue("AutoConfigURL", proxy.URL+"/proxy.pac")
	reach("by a script")
	_ = k.DeleteValue("AutoConfigURL")
	if by := ofWindows("http://contoso.test"); by != nil {
		t.Errorf("without any: %s", by)
	}
	if ProxySource() == "HTTPS_PROXY" {
		t.Error("the variables are not set")
	}
}
