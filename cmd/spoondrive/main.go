// Command spoondrive shows SharePoint as a folder, with the sign-in of a browser.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/kanggu12/spoondrive/internal/cli"
)

func main() {
	// Ctrl-C ends a command in order: the sign-in window closes, and the folder comes off.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Main(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
