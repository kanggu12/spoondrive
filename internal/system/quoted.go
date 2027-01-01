package system

import (
	"net/url"
	"runtime"
	"strings"
	"unicode"
)

// Quoted writes a name the way it can be typed into a shell.
func Quoted(name string) string {
	if strings.HasPrefix(name, "https://") || strings.HasPrefix(name, "http://") {
		// Somebody else can have written an address. It stays the same one without the signs that a shell reads inside of quotes.
		for _, r := range "$`\"“”„‘’‚‛" {
			name = strings.ReplaceAll(name, string(r), url.QueryEscape(string(r)))
		}
	}
	plain := "/._-+,:@%="
	if runtime.GOOS == "windows" {
		plain = `/\._-+:%=`
	}
	safe := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(plain, r)
	}
	if name != "" && strings.IndexFunc(name, func(r rune) bool { return !safe(r) }) < 0 {
		return name
	}
	if runtime.GOOS == "windows" {
		// Both shells know these quotes. What PowerShell reads inside of them, it leaves alone inside of the others, which
		// come twice for one. It takes the quotes of a text for its own.
		if !strings.ContainsAny(name, "$`\"“”„") {
			return `"` + name + `"`
		}
		return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(name) + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(name) + `"`
}
