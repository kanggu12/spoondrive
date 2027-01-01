package config

import (
	"fmt"
	"testing"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// TestKeptFoldersTakeOverNames has two kept folders of which the second gets the name that the first had until then, as when "Current" becomes "2026" and
// "Next" becomes "Current". The drive tells of both at the same time, and nobody knows which one comes first.
func TestKeptFoldersTakeOverNames(t *testing.T) {
	l := Library{Host: "https://contoso.sharepoint.com", Root: "/sites/team/Documents", Name: "Team"}
	moves := [][2]string{{"1", "2026"}, {"2", "Current"}}
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		var c Config
		c.On = []Library{l}
		c.Offline = map[string][]drive.Stocked{l.ID(): {{Path: "Current", ID: "1"}, {Path: "Next", ID: "2"}}}
		for _, i := range order {
			c.KeepMoved(l, moves[i][0], moves[i][1])
		}
		if got := fmt.Sprint(c.Kept(l)); got != "[{2026 1 } {Current 2 }]" {
			t.Errorf("in the order %v: %s", order, got)
		}
	}
}

// TestKeptFoldersTakeOverTheNameAbove has two kept folders, and the first gets the name that the folder above the second one had until then: "Archive" becomes
// "Old", and "Plans" becomes "Archive". The drive tells of both at the same time.
func TestKeptFoldersTakeOverTheNameAbove(t *testing.T) {
	l := Library{Host: "https://contoso.sharepoint.com", Root: "/sites/team/Documents", Name: "Team"}
	moves := [][2]string{{"1", "Archive"}, {"2", "Old/2026"}}
	for _, order := range [][2]int{{1, 0}, {0, 1}} {
		var c Config
		c.On = []Library{l}
		c.Offline = map[string][]drive.Stocked{l.ID(): {{Path: "Archive/2026", ID: "2"}, {Path: "Plans", ID: "1"}}}
		for _, i := range order {
			c.KeepMoved(l, moves[i][0], moves[i][1])
		}
		if got := fmt.Sprint(c.Kept(l)); got != "[{Archive 1 } {Old/2026 2 }]" {
			t.Errorf("in the order %v: %s", order, got)
		}
	}
}
