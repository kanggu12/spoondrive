package cli

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// TestAway asks servers that cannot be reached, each for a reason of its own. What is said has to name
// that reason, because the browser of the same computer often gets through.
func TestAway(t *testing.T) {
	// The proxy of a process is looked up once, so each case is a process.
	if host := os.Getenv("AWAY_HOST"); host != "" {
		_, err := sharepoint.Try(t.Context(), host, "FedAuth=x", "test")
		if err == nil {
			t.Fatal("it answers")
		}
		t.Logf("SAYS %s", away(host, err))
		return
	}
	secure := httptest.NewTLSServer(fakepoint.New())
	// The cases below go on after this function.
	t.Cleanup(secure.Close)
	for name, one := range map[string]struct{ host, proxy, says string }{
		"a certificate that is not known": {secure.URL, "", "does not know the certificate that " + bare(secure.URL)},
		"a proxy that is not there":       {"https://contoso.sharepoint.com", "http://127.0.0.1:9", "the proxy 127.0.0.1:9 does not answer. It comes from HTTPS_PROXY"},
		"a name that is not there":        {"https://nothing.invalid", "", "there is no server nothing.invalid, or this computer has no network"},
		"nobody listens":                  {"http://127.0.0.1:9", "", "127.0.0.1:9 does not answer"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := exec.Command(os.Args[0], "-test.run=^TestAway$", "-test.v")
			c.Env = append(os.Environ(), "AWAY_HOST="+one.host, "HTTPS_PROXY="+one.proxy)
			out, err := c.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "SAYS "+one.says) && !strings.Contains(string(out), one.says) {
				t.Errorf("%v: want %q in %s", err, one.says, out)
			}
		})
	}
}

// TestFit breaks what is longer than the terminal between two words, and nothing else.
func TestFit(t *testing.T) {
	u := &ui{width: 40}
	for _, one := range []struct {
		text          string
		indent, first int
		want          string
	}{
		{"short", 13, 0, "short"},
		{"asked for a pause. Reading goes on in 25 s", 13, 0, "asked for a pause. Reading\n             goes on in 25 s"},
		{"this computer has no screen for a browser window", 0, 12, "this computer has no screen\nfor a browser window"},
		{"/home/minji/Documents/SharePoint/2026 has files in it", 0, 12, "/home/minji/Documents/SharePoint/2026\nhas files in it"},
		{"\x1b[33mcoloured and much longer than the terminal is\x1b[0m", 0, 0, "\x1b[33mcoloured and much longer than the\nterminal is\x1b[0m"},
		{"\x1b[33mcoloured, and 34 letters are\x1b[0m shown", 0, 0, "\x1b[33mcoloured, and 34 letters are\x1b[0m shown"},
	} {
		if got := u.fit(one.text, one.indent, one.first); got != one.want {
			t.Errorf("%q", got)
		}
	}
	if long := strings.Repeat("word ", 50); (&ui{}).fit(long, 0, 0) != long {
		t.Error("broken where there is no terminal")
	}
}
