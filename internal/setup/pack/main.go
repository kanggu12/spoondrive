// Command pack writes the setup file for Windows. scripts/setup.sh runs it:
//
//	pack OUT PROGRAM NAME=FILE...
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/kanggu12/spoondrive/internal/setup"
)

func main() {
	if err := pack(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pack:", err)
		os.Exit(1)
	}
}

func pack(args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("it takes OUT PROGRAM NAME=FILE..., and got %q", args)
	}
	files := map[string]string{}
	for _, one := range args[2:] {
		name, file, ok := strings.Cut(one, "=")
		if !ok {
			return fmt.Errorf("%q is not NAME=FILE", one)
		}
		files[name] = file
	}
	program, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer program.Close()
	out, err := os.Create(args[0])
	if err != nil {
		return err
	}
	if err := setup.Pack(out, program, files); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
