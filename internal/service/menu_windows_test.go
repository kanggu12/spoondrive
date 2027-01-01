package service

import (
	"slices"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestTheMenuLeavesNothing puts the entries into the menu of Explorer and takes them away again. What was there before stays, and nothing else.
func TestTheMenuLeavesNothing(t *testing.T) {
	const top = `Software\spoondrive-test`
	was := classes
	classes = top + `\Classes`
	defer func() { classes = was }()
	// all has every key below one, the deepest first.
	var all func(at string) []string
	all = func(at string) (keys []string) {
		k, err := registry.OpenKey(registry.CURRENT_USER, at, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			return nil
		}
		defer k.Close()
		names, _ := k.ReadSubKeyNames(-1)
		for _, name := range names {
			keys = append(append(keys, all(at+`\`+name)...), at+`\`+name)
		}
		return keys
	}
	defer func() {
		for _, one := range append(all(top), top) {
			_ = registry.DeleteKey(registry.CURRENT_USER, one)
		}
	}()
	for _, others := range []string{"", `\*\shell\other\command`, `\Directory\shell`} {
		if err := write(classes, nil); err != nil {
			t.Fatal(err)
		}
		if others != "" {
			// A value is something too, also without a name.
			if err := write(classes+others, [][2]string{{"", "of another program"}}); err != nil {
				t.Fatal(err)
			}
		}
		before := all(top)
		for range 2 {
			if err := offer(`S:\`, []string{`S:\Finance\Documents\Plans`}); err != nil {
				t.Fatal(err)
			}
		}
		if now := all(top); !slices.Contains(now, classes+`\Directory\shell\spoondrive.keep\command`) || !slices.Contains(now, classes+`\Directory\shell\spoondrive.stop\command`) {
			t.Errorf("the menu has %q", now)
		}
		// With nothing that is kept, nothing can be kept no more.
		if err := offer(`S:\`, nil); err != nil {
			t.Fatal(err)
		}
		if now := all(top); slices.Contains(now, classes+`\Directory\shell\spoondrive.stop`) {
			t.Errorf("the menu has %q", now)
		}
		if now := all(top); !slices.Contains(now, classes+`\*\shell\spoondrive\command`) || !slices.Contains(now, classes+`\Directory\shell\spoondrive\command`) {
			t.Errorf("the menu has %q", now)
		}
		for range 2 {
			if err := withdraw(); err != nil {
				t.Error(err)
			}
			if after := all(top); !slices.Equal(after, before) {
				t.Errorf("with %q there was %q, and now there is %q", others, before, after)
			}
		}
	}
}
