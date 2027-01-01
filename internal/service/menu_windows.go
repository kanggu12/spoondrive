package service

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// classes is where Windows has what this person can do with each kind of file. A test has another place.
var classes = `Software\Classes`

// entry is a line in the menu of Explorer.
type entry struct {
	// at is its key, and says what a person reads.
	at, says string
	// runs is the command, and applies for what Explorer shows the line. It is "" for one that is for nothing at the moment.
	runs, applies string
}

// mostNamed is how many folders the conditions name. Explorer reads all of them before it shows a menu: 16 take it 80 ms, and 60 take 650.
const mostNamed = 16

// entries are all lines for a drive, with the folders on it that are on this computer as a whole. A folder has the one line or the other, by what it is.
func entries(folder string, kept []string) []entry {
	// Explorer leaves them out of the menus of everything that is somewhere else.
	on := `System.ItemPathDisplay:~<"` + strings.TrimRight(folder, `\`) + `\"`
	var are, in []string
	for _, k := range kept {
		are = append(are, `System.ItemPathDisplay:="`+k+`"`)
		in = append(in, `System.ItemPathDisplay:~<"`+k+`\"`)
	}
	keep := on
	if len(kept) > 0 {
		// What is in such a folder is here too.
		keep += " AND NOT (" + strings.Join(append(in, are...), " OR ") + ")"
	}
	stop := strings.Join(are, " OR ")
	if len(kept) > mostNamed {
		// Then both lines are there for every folder, and say so if there is nothing to do.
		keep, stop = on, on
	}
	return []entry{
		{classes + `\*\shell\spoondrive`, "Open in browser", FromMenu, on},
		{classes + `\Directory\shell\spoondrive`, "Open in browser", FromMenu, on},
		{classes + `\Directory\shell\spoondrive.keep`, "Always keep on this computer", KeepFromMenu, keep},
		{classes + `\Directory\shell\spoondrive.stop`, "Stop keeping on this computer", LetGoFromMenu, stop},
	}
}

// offer puts them into the menu. They are of one person, as all else here.
func offer(folder string, kept []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries(folder, kept) {
		if e.applies == "" {
			errs = append(errs, remove(e.at))
			continue
		}
		errs = append(errs, write(e.at, [][2]string{
			{"MUIVerb", e.says}, {"Icon", self},
			// A press opens one page. Without this, one on many files would open as many.
			{"MultiSelectModel", "Single"},
			{"AppliesTo", e.applies},
		}), write(e.at+`\command`, [][2]string{{"", `"` + windowless(self) + `" ` + e.runs + ` "%1"`}}))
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

// remove takes one of them away.
func remove(at string) error {
	// A key goes only without others in it.
	for _, one := range []string{at + `\command`, at} {
		if err := registry.DeleteKey(registry.CURRENT_USER, one); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	return nil
}

// withdraw takes all of them away again.
func withdraw() error {
	var errs []error
	for _, e := range entries("", nil) {
		if err := remove(e.at); err != nil {
			errs = append(errs, err)
			continue
		}
		// The two above it can be from here too.
		for above := e.at; ; {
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
