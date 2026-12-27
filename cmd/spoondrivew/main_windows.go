// Command spoondrivew runs spoondrive with the same words and shows no window of a terminal. Windows starts it when
// somebody signs in to the computer.
package main

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/kanggu12/spoondrive/internal/system"
)

func main() {
	self, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	c := exec.Command(filepath.Join(filepath.Dir(self), "spoondrive.exe"), os.Args[1:]...)
	system.Outlive(c)
	if c.Start() != nil {
		os.Exit(1)
	}
}
