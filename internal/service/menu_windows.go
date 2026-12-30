package service

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// classes is where Windows has what this person can do with each kind of file. A test has another place.
var classes = `Software\Classes`

// menus are where Explorer looks for more entries in the menu of a file and of a folder. They are of one person, as all else here.
func menus() []string {
	return []string{classes + `\*\shell\spoondrive`, classes + `\Directory\shell\spoondrive`}
}

// offer puts "Open in browser" into the menu that Explorer shows for what is on the drive.
func offer(folder string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	var errs []error
	for _, at := range menus() {
		errs = append(errs, write(at, [][2]string{
			{"MUIVerb", "Open in browser"}, {"Icon", self},
			// A press opens one page. Without this, one on many files would open as many.
			{"MultiSelectModel", "Single"},
			// Explorer leaves it out of the menus of everything that is somewhere else.
			{"AppliesTo", `System.ItemPathDisplay:~<"` + strings.TrimRight(folder, `\`) + `\"`},
		}), write(at+`\command`, [][2]string{{"", `"` + windowless(self) + `" ` + FromMenu + ` "%1"`}}))
	}
	return errors.Join(errs...)
}

// write puts values into a key of this person.
func write(at string, values [][2]string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, at, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for _, v := range values {
		if err := k.SetStringValue(v[0], v[1]); err != nil {
			return err
		}
	}
	return nil
}

// withdraw takes the entries away again.
func withdraw() error {
	var errs []error
	for _, at := range menus() {
		// A key goes only without others in it.
		for _, one := range []string{at + `\command`, at} {
			if err := registry.DeleteKey(registry.CURRENT_USER, one); err != nil && !errors.Is(err, registry.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		// The two above it can be from here too.
		for above := at; len(errs) == 0; {
			if above = above[:strings.LastIndexByte(above, '\\')]; above == classes || !empty(above) || registry.DeleteKey(registry.CURRENT_USER, above) != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// empty says whether a key is there with nothing in it.
func empty(at string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, at, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return false
	}
	defer k.Close()
	has, err := k.Stat()
	return err == nil && has.SubKeyCount == 0 && has.ValueCount == 0
}
