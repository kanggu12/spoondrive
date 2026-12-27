//go:build !windows

package service

import (
	"strings"
	"testing"
)

// TestWhatSystemdIsTold has the shell of somebody behind the proxy of a company.
func TestWhatSystemdIsTold(t *testing.T) {
	env := map[string]string{"HTTPS_PROXY": "http://minji:a%20b@proxy.contoso.com:3128", "no_proxy": "localhost,.contoso.com",
		"SSL_CERT_FILE": "/etc/ssl/contoso.pem", "XDG_STATE_HOME": "relative", "NO_PROXY": "two\nlines", "HOME": "/home/minji"}
	got := definition("/usr/bin/spoondrive", func(name string) string { return env[name] })
	for _, line := range []string{
		`Environment="HTTPS_PROXY=http://minji:a%%20b@proxy.contoso.com:3128"`,
		`Environment="no_proxy=localhost,.contoso.com"`,
		`Environment="SSL_CERT_FILE=/etc/ssl/contoso.pem"`,
		`ExecStart="/usr/bin/spoondrive" serve`,
	} {
		if !strings.Contains(got, "\n"+line+"\n") {
			t.Errorf("%s is not in %s", line, got)
		}
	}
	if strings.Count(got, "Environment=") != 3 {
		t.Errorf("%s", got)
	}
}
