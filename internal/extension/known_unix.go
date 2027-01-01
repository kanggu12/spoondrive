//go:build !windows

package extension

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/kanggu12/spoondrive/internal/place"
)

// browsers are the folders that each browser has for one person, in that for settings.
var browsers = []string{"google-chrome", "microsoft-edge", "chromium"}

// hosts is where a browser looks for programs that it may start.
const hosts = "NativeMessagingHosts"

// settings is the folder that all programs have theirs in.
func settings() (string, error) { return os.UserConfigDir() }

// Introduce tells the browsers of this person which program answers the button. Each has a file of its own for that, and only those that somebody uses get one.
func Introduce(_, program string) error {
	dir, err := settings()
	if err != nil {
		return err
	}
	found, errs := false, []error(nil)
	for _, b := range browsers {
		if i, err := os.Stat(filepath.Join(dir, b)); err != nil || !i.IsDir() {
			continue
		}
		found = true
		errs = append(errs, place.Write(filepath.Join(dir, b, hosts, name+".json"), introduction(program)))
	}
	if !found {
		if packaged() {
			return ErrPackaged
		}
		return ErrNoBrowser
	}
	return errors.Join(errs...)
}

// packaged says whether somebody uses a browser here that keeps its settings elsewhere, because it runs in a box of its own.
func packaged() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	for _, at := range []string{"snap/chromium", ".var/app/com.google.Chrome", ".var/app/com.microsoft.Edge", ".var/app/org.chromium.Chromium"} {
		if i, err := os.Stat(filepath.Join(home, at)); err == nil && i.IsDir() {
			return true
		}
	}
	return false
}

// Introduced says whether one of them knows the program.
func Introduced(string) bool {
	dir, err := settings()
	if err != nil {
		return false
	}
	for _, b := range browsers {
		if _, err := os.Stat(filepath.Join(dir, b, hosts, name+".json")); err == nil {
			return true
		}
	}
	return false
}

// Forget takes that back.
func Forget(string) error {
	dir, err := settings()
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range browsers {
		errs = append(errs, gone(filepath.Join(dir, b, hosts, name+".json")))
		// This takes only an empty one. A link to the folder of another browser is from somebody else, and would go with all that is in there.
		if i, err := os.Lstat(filepath.Join(dir, b, hosts)); err == nil && i.IsDir() {
			_ = os.Remove(filepath.Join(dir, b, hosts))
		}
	}
	return errors.Join(errs...)
}
