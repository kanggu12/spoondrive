// Package internal has the tests of what is written about spoondrive.
package internal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// guides are the pages that people read. The licenses of others are as they came.
func guides(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	for _, pattern := range []string{"../*.md", "../docs/*.md", "../.github/*.md", "../deploy/helm/*/*.md"} {
		names, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if filepath.Base(name) == "THIRD_PARTY_NOTICES.md" {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			pages[name] = string(b)
		}
	}
	if len(pages) < 10 {
		t.Fatalf("only %d pages were found", len(pages))
	}
	return pages
}

var (
	fenced   = regexp.MustCompile("(?ms)^ *```.*?^ *```$")
	heading  = regexp.MustCompile(`(?m)^#{1,6} (.+)$`)
	markdown = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	tagged   = regexp.MustCompile(`(?:href|src|srcset)="([^"]+)"`)
	picture  = regexp.MustCompile(`(?s)<picture>.*?</picture>`)
	named    = regexp.MustCompile(`alt="([^"]*)"`)
	linked   = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
)

// own is where the pages of this repository are on the web. Some of them name each other like that,
// because they are also shown elsewhere.
const own = "https://github.com/kanggu12/spoondrive/blob/main/"

// anchors are the names that GitHub gives to the headings of a page: small letters, a hyphen for each
// space, and nothing of what is neither a letter nor a digit.
func anchors(page string) map[string]bool {
	found := map[string]bool{}
	for _, m := range heading.FindAllStringSubmatch(fenced.ReplaceAllString(page, ""), -1) {
		var b strings.Builder
		for _, c := range strings.ToLower(linked.ReplaceAllString(m[1], "$1")) {
			switch {
			case unicode.IsLetter(c), unicode.IsDigit(c), c == '-', c == '_':
				b.WriteRune(c)
			case c == ' ':
				b.WriteByte('-')
			}
		}
		found[b.String()] = true
	}
	return found
}

// TestEveryLinkLeadsSomewhere follows the links between the pages, to their headings, and to the
// pictures.
func TestEveryLinkLeadsSomewhere(t *testing.T) {
	pages, links := guides(t), 0
	for name, page := range pages {
		text := fenced.ReplaceAllString(page, "")
		for _, m := range append(markdown.FindAllStringSubmatch(text, -1), tagged.FindAllStringSubmatch(text, -1)...) {
			from, to := filepath.Dir(name), m[1]
			if here, ok := strings.CutPrefix(to, own); ok {
				from, to = "..", here
			}
			if strings.Contains(to, "://") {
				continue
			}
			links++
			file, anchor, _ := strings.Cut(to, "#")
			at := name
			if file != "" {
				at = filepath.Join(from, file)
			}
			if _, err := os.Stat(at); err != nil {
				t.Errorf("%s: %s leads nowhere", name, to)
			} else if anchor != "" && !anchors(pages[at])[anchor] {
				t.Errorf("%s: %s has no such heading", name, to)
			}
		}
	}
	if links < 60 {
		t.Errorf("only %d links were found", links)
	}
}

// TestEveryPictureSuitsBothThemes looks at the pictures: each has a version for dark pages and one for
// light ones, and says in words what it shows. None is left over.
func TestEveryPictureSuitsBothThemes(t *testing.T) {
	used := map[string]bool{}
	for name, page := range guides(t) {
		for _, m := range tagged.FindAllStringSubmatch(page, -1) {
			used[filepath.Base(m[1])] = true
		}
		for _, p := range picture.FindAllString(page, -1) {
			dark, light := strings.Count(p, "-dark."), strings.Count(p, "-light.")
			if dark != 1 || light != 1 {
				t.Errorf("%s: a picture with %d dark and %d light versions: %.120s", name, dark, light, p)
			}
			if m := named.FindStringSubmatch(p); m == nil || len(m[1]) < 5 {
				t.Errorf("%s: a picture without words: %.120s", name, p)
			}
		}
	}
	files, err := filepath.Glob("../docs/assets/*-*.*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !used[filepath.Base(f)] {
			t.Errorf("no page shows %s", f)
		}
	}
}

// TestBothScriptsSayGoodbyeAlike compares the page that the two scripts for another computer show at the end. Each has it in itself, because
// people run them from one address and nothing else is downloaded.
func TestBothScriptsSayGoodbyeAlike(t *testing.T) {
	pages := map[string]bool{}
	for _, name := range []string{"../scripts/signin.ps1", "../scripts/signin.sh"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		_, page, _ := strings.Cut(strings.ReplaceAll(string(b), "\r", ""), "<!doctype html>")
		page, _, whole := strings.Cut(page, "</main>")
		// It goes through a shell, and through a text in JavaScript in one of JSON.
		if !whole || strings.ContainsAny(page, "\"\\$`") {
			t.Errorf("%s: %q", name, page)
		}
		pages[page] = true
	}
	if len(pages) != 1 {
		t.Error("they are not the same")
	}
}
