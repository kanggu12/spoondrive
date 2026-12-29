package cli

import (
	"context"
	"net"
	"testing"
)

func TestAServerThatIsNotThere(t *testing.T) {
	was := address
	defer func() { address = was }()
	const page = "login.microsoftonline.com"
	a := &app{ctx: t.Context()}
	for name, c := range map[string]struct {
		known []string
		// slow is whether the network does not answer at all.
		slow, want bool
	}{
		"it is there":                         {known: []string{"contoso.sharepoint.com", page}},
		"it is not":                           {known: []string{page}, want: true},
		"this computer knows no names at all": {},
		"there is no answer":                  {known: []string{page}, slow: true},
	} {
		address = func(_ context.Context, host string) ([]string, error) {
			for _, one := range c.known {
				if one == host {
					return []string{"192.0.2.1"}, nil
				}
			}
			return nil, &net.DNSError{Err: "no", Name: host, IsNotFound: !c.slow, IsTimeout: c.slow}
		}
		if got := a.nowhere("https://contoso.sharepoint.com"); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
