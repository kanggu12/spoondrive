package service

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/system"
)

// A service that starts anew has not forgotten how many requests the one before sent: Microsoft has not either.

// spent is how many requests have to go out before the disk hears of it.
const spent = 100

// resume lets a server go on with what an earlier service left of the requests that may go out at once. mu is held.
func (s *service) resume(host string, c *sharepoint.Server) {
	if s.left == nil {
		s.left = map[string]sharepoint.Allowance{}
		// A file that says nothing is as good as none.
		if data, err := system.ReadFile(s.places.Requests()); err == nil {
			_ = json.Unmarshal(data, &s.left)
		}
	}
	if was, there := s.left[host]; there {
		if now := time.Now(); was.At.After(now) {
			// The clock was set back since. From now on it counts again, or the disk would never hear of it. A pause lasts for as long as
			// it did.
			if !was.Until.IsZero() {
				was.Until = was.Until.Add(now.Sub(was.At)).Round(0)
			}
			was.At = now.Round(0)
			s.left[host] = was
		}
		c.Resume(was)
	}
}

// note writes down how many requests may go out at once, when that has changed by much or in any case. mu is held.
func (s *service) note(always bool) {
	now := maps.Clone(s.left)
	if now == nil {
		now = map[string]sharepoint.Allowance{}
	}
	changed := false
	for host, c := range s.servers {
		a := c.Allowance()
		// A pause goes to the disk at once: whoever starts again in it would break it.
		if was := now[host].By(a.At); a.Left < was-spent || always && a.Left < was || a.Until.Sub(now[host].Until) > time.Second {
			changed = true
			now[host] = a
		}
	}
	if !changed {
		return
	}
	data, err := json.Marshal(now)
	if err == nil {
		err = place.Write(s.places.Requests(), data)
	}
	if err != nil {
		s.log.Again("The number of requests cannot be written down: %v", err)
	}
	s.left = now
}
