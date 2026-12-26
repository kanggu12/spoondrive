// Package version says which build this is.
package version

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// A release build writes these in. A build from source keeps them as they are.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// "go install ...@v1.2.3" writes nothing in, and Go itself notes which release it took.
func init() {
	b, ok := debug.ReadBuildInfo()
	if ok && Version == "dev" && regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(b.Main.Version) {
		Version = strings.TrimPrefix(b.Main.Version, "v")
	}
}
