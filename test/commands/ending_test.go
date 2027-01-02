//go:build !windows

package commands

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// TestUpWhileItGoesDown wants the drive again while another command still takes it down. The folder is off by then, and the service goes on
// for some seconds, because it tries once more to send what was changed.
func TestUpWhileItGoesDown(t *testing.T) {
	for _, one := range []struct {
		name  string
		words []string
	}{
		{"up", []string{"up"}},
		{"on", []string{"on", "finance/doc"}},
		{"write", []string{"write", "on", "finance/documents/plans"}},
	} {
		t.Run(one.name, func(t *testing.T) {
			p := newWriter(t)
			// SharePoint takes its time, so the service has something to send until its own is over.
			p.fake.Break(fakepoint.Faults{Slow: 20 * time.Second})
			p.save("late.txt", "late\n")
			down := p.command("down")
			if err := down.Start(); err != nil {
				t.Fatal(err)
			}
			p.within(20*time.Second, "the folder is off", func() bool { return !p.mounted() })
			p.want(0, "the drive is stopping", "status")
			p.want(0, "", one.words...)
			p.fake.Break(fakepoint.Faults{})
			if err := down.Wait(); err != nil {
				t.Errorf("down: %v", err)
			}
			// Longer than the first one had left.
			time.Sleep(8 * time.Second)
			if data, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil || !strings.Contains(string(data), "Friday") {
				t.Errorf("%q, %v", data, err)
			}
			p.want(0, "", "status", "--up")
		})
	}
}
