package service

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// TestClearLeavesWhatIsKept has somebody type "spoondrive cache clear" while the settings on the disk cannot be read, or are not there. The service has read
// them before that, and knows what is kept.
func TestClearLeavesWhatIsKept(t *testing.T) {
	for name, happens := range map[string]func(p string) error{
		"nothing": func(string) error { return nil },
		"damaged": func(p string) error { return os.WriteFile(p, []byte(`{"folder": `), 0o600) },
		"gone":    os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := place.Places{Home: dir, Config: filepath.Join(dir, "c", "config.json"), State: filepath.Join(dir, "state"), Copies: filepath.Join(dir, "cache", "copies")}
			l := config.Library{Host: "https://contoso.sharepoint.com", Root: "/sites/team/Documents", Name: "Team"}
			c, err := config.Change(p, func(c *config.Config) error {
				c.On = []config.Library{l}
				c.KeepHere(l, "Work")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			s := &service{places: p, config: c, sessions: &sharepoint.Sessions{Path: p.Sessions()}}
			if err := s.sessions.Save(l.Host, "FedAuth=x"); err != nil {
				t.Fatal(err)
			}
			// A part of a file, and what was kept of a library that is off by now.
			part := strings.Repeat("ab", 32)
			mine, other := filepath.Join(p.Kept(l.ID()), part[:2], part), filepath.Join(p.Kept("another"), part[:2], part)
			for _, at := range []string{mine, other} {
				if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o700), os.WriteFile(at, make([]byte, 5000), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			if err := happens(p.Config); err != nil {
				t.Fatal(err)
			}
			if _, err := s.dropKept(); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(mine); err != nil {
				t.Errorf("what is kept is gone: %v", err)
			}
			if _, err := os.Stat(other); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("what nobody wants is still there: %v", err)
			}
			// Whoever signs out leaves nothing, whatever the settings are.
			if err := s.sessions.Save(l.Host, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := s.dropKept(); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(mine); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("after the sign-out it is still there: %v", err)
			}
		})
	}
}
