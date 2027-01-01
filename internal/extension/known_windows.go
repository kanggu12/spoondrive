package extension

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/place"
)

// browsers are where each browser looks for programs that it may start, for this person. A test has another place.
var browsers = []string{`Software\Google\Chrome\NativeMessagingHosts`, `Software\Microsoft\Edge\NativeMessagingHosts`, `Software\Chromium\NativeMessagingHosts`}

// Introduce tells the browsers of this person which program answers the button. at is the file that says so.
func Introduce(at, program string) error {
	if err := place.Write(at, introduction(program)); err != nil {
		return err
	}
	var errs []error
	for _, b := range browsers {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, b+`\`+name, registry.SET_VALUE)
		if err == nil {
			err = errors.Join(k.SetStringValue("", at), k.Close())
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Introduced says whether one of them knows the program.
func Introduced(string) bool {
	for _, b := range browsers {
		if k, err := registry.OpenKey(registry.CURRENT_USER, b+`\`+name, registry.QUERY_VALUE); err == nil {
			k.Close()
			return true
		}
	}
	return false
}

// Forget takes that back.
func Forget(at string) error {
	errs := []error{gone(at)}
	for _, b := range browsers {
		if err := registry.DeleteKey(registry.CURRENT_USER, b+`\`+name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
		// A browser that is not there has no keys, and those above are from here then, up to the one below Software. A key with others in it does not go.
		for above := b; strings.Contains(above, `\`) && bare(above); above = above[:strings.LastIndexByte(above, '\\')] {
			if registry.DeleteKey(registry.CURRENT_USER, above) != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// bare says whether a key is there with nothing in it.
func bare(at string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, at, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return false
	}
	defer k.Close()
	has, err := k.Stat()
	return err == nil && has.SubKeyCount == 0 && has.ValueCount == 0
}
