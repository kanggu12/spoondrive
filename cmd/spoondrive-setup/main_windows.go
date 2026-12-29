// Command spoondrive-setup is the program in the setup file for Windows, see scripts/setup.sh.
package main

import (
	"os"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/setup"
)

func main() {
	// It runs in the folder of downloads, where a web page can have put a library with the name of one of Windows.
	_ = windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	os.Exit(setup.Main(os.Args[1:]))
}
