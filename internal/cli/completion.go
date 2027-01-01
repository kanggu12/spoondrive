package cli

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/version"
)

// The scripts ask the program for everything. Names in the middle can be completed that way: fin
// becomes Finance/Documents.
var scripts = map[string]string{
	"bash": `_spoondrive() {
  local IFS=$'\n'
  if [[ ${COMP_WORDS[1]} == folder || ${COMP_WORDS[1]} == read && ${COMP_WORDS[COMP_CWORD]} != -* || ${COMP_WORDS[COMP_CWORD-1]} == --browser ]]; then
    compopt -o filenames
    COMPREPLY=($(compgen -f -- "${COMP_WORDS[COMP_CWORD]}"))
    return
  fi
  # Line by line, because the names have spaces. They come as they have to be typed.
  COMPREPLY=($(spoondrive __complete bash "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null))
  if [[ ${#COMPREPLY[@]} == 0 && ${COMP_WORDS[1]} == web && ${COMP_WORDS[COMP_CWORD]} != -* ]]; then
    compopt -o filenames
    COMPREPLY=($(compgen -f -- "${COMP_WORDS[COMP_CWORD]}"))
  fi
}
complete -F _spoondrive spoondrive
`,
	"zsh": `#compdef spoondrive
_spoondrive() {
  local -a found
  if [[ "$words[2]" == folder || "$words[2]" == read && "$words[CURRENT]" != -* || "$words[CURRENT-1]" == --browser ]]; then
    _files
    return
  fi
  found=("${(@f)$(spoondrive __complete zsh "${(@)words[2,CURRENT]}" 2>/dev/null)}")
  # -U also takes names that do not start with what was typed.
  if [[ -n "$found" ]]; then
    compadd -U -a found
  elif [[ "$words[2]" == web && "$words[CURRENT]" != -* ]]; then
    _files
  fi
}
compdef _spoondrive spoondrive
# As a file that zsh loads by itself, this is the first call and has to answer.
[[ "$funcstack[1]" == _spoondrive ]] && _spoondrive
return 0
`,
	"fish": `complete -c spoondrive -f -a '(spoondrive __complete fish (commandline -opc)[2..] (commandline -ct))'
complete -c spoondrive -n '__fish_seen_subcommand_from folder read web' -F
complete -c spoondrive -n '__fish_seen_subcommand_from login' -l browser -r -F
`,
	"powershell": `Register-ArgumentCompleter -Native -CommandName spoondrive -ScriptBlock {
  param($word, $line, $at)
  $words = @($line.CommandElements | Select-Object -Skip 1 | Where-Object { $_.Extent.StartOffset -lt $at } | ForEach-Object { "$_" })
  # An old PowerShell leaves out a word with nothing in it. This one arrives, and has no more in it either.
  if (-not $word) { $words += '""' }
  # Names in the middle can be completed that way: fin becomes Finance/Documents.
  $was = [Console]::OutputEncoding
  try { [Console]::OutputEncoding = [Text.Encoding]::UTF8 } catch { }
  $all = @(& spoondrive __complete powershell @words 2>$null)
  try { [Console]::OutputEncoding = $was } catch { }
  $all | ForEach-Object {
    $typed = if ($_ -match '[^\w/.:-]') { "'" + [Management.Automation.Language.CodeGeneration]::EscapeSingleQuotedStringContent($_) + "'" } else { $_ }
    [Management.Automation.CompletionResult]::new($typed, $_, 'ParameterValue', $_)
  }
}
`,
}

func (a *app) completion(words []string) error {
	if len(words) != 1 || scripts[words[0]] == "" {
		return &problem{code: misused, text: "completion needs one of bash, zsh, fish and powershell", try: "spoondrive completion " + usualShell}
	}
	fmt.Fprint(a.out, scripts[words[0]])
	return nil
}

// complete writes what the last word can become. The first word is the shell, and the rest is what
// was typed after spoondrive.
func (a *app) complete(words []string) error {
	if len(words) < 2 {
		return nil
	}
	shell, typed := words[0], words[1:]
	last := typed[len(typed)-1]
	// Within quotes the marks of the shell would be a part of the name.
	quotes := strings.HasPrefix(last, `"`) || strings.HasPrefix(last, "'")
	// What bash hands over still has the marks of the shell in it.
	last = strings.NewReplacer(`\`, "", `"`, "", `'`, "").Replace(last)
	var all []string
	if len(typed) == 1 {
		for _, c := range commands {
			if c.group != "" && strings.HasPrefix(c.name, last) {
				all = append(all, c.name)
			}
		}
	} else if c := named(typed[0]); c != nil {
		all = a.candidates(c, typed[1:len(typed)-1], last)
	}
	for _, s := range all {
		if shell == "bash" && !quotes {
			s = escaped(s)
		}
		fmt.Fprintln(a.out, s)
	}
	return nil
}

// candidates are what can follow a command.
func (a *app) candidates(c *command, before []string, last string) (all []string) {
	if strings.HasPrefix(last, "-") {
		for _, f := range c.shown() {
			if name, _, _ := strings.Cut(dashed(f), " "); strings.HasPrefix(name, last) {
				all = append(all, name)
			}
		}
		return all
	}
	from := func(names ...string) {
		for _, n := range names {
			if strings.HasPrefix(n, last) {
				all = append(all, n)
			}
		}
	}
	if len(before) > 0 {
		option := before[len(before)-1]
		switch at := slices.IndexFunc(c.flags, func(f flag) bool { return f.value != "" && "--"+f.name == option }); {
		case at < 0 && option != "-n":
		case option == "--type":
			// The last of several with commas between them.
			head := last[:strings.LastIndexByte(last, ',')+1]
			for _, t := range []string{"docx", "xlsx", "pptx", "pdf", "txt", "csv", "folder", "file"} {
				if c.name == "find" || t != "folder" && t != "file" {
					from(head + t)
				}
			}
			return all
		case option == "--sort":
			from("best", "newest", "oldest", "largest", "smallest", "name")
			return all
		case option == "--count-by":
			from("type", "folder", "month", "year")
			return all
		case option == "--in":
			return a.candidates(named("off"), nil, last)
		default:
			// A number, a time or a size.
			return nil
		}
	}
	switch c.name {
	case "on", "off", "open", "web":
		// Out of the files on this disk alone: nobody waits for a server at a press of Tab.
		s, err := config.Load(a.places)
		if err != nil {
			return nil
		}
		if c.name == "web" {
			// In the folder of the drive the shell completes the names of files by itself, and those of libraries are folders there. A library instead
			// of them would take away what was typed.
			if at, err := filepath.Abs(filepath.Dir(last + "x")); err == nil && within(s.Folder, at) {
				return nil
			}
		}
		libraries := asKnown(s.On)
		if c.name == "on" {
			libraries = nil
			for _, k := range config.LoadFound(a.places).Libraries {
				if !isOn(s, k.Library) {
					libraries = append(libraries, k)
				}
			}
		}
		if last != "" {
			libraries = config.Match(libraries, last)
		}
		for _, k := range libraries {
			if c.name != "web" || !strings.HasPrefix(strings.ToLower(last), strings.ToLower(k.Name)+"/") {
				all = append(all, k.Name)
			}
		}
	case "cache":
		if len(before) == 0 {
			from("clear", "size")
		}
	case "tray", "extension":
		if len(before) == 0 {
			from("on", "off")
		}
	case "write", "offline":
		if len(before) == 0 {
			from("on", "off")
			break
		}
		now, err := config.Load(a.places)
		if err != nil || before[0] != "off" {
			return nil
		}
		folders, _, _ := openFolders(now)
		if c.name == "offline" {
			folders, _, _ = keptFolders(now)
		}
		if last != "" {
			folders = config.Match(folders, last)
		}
		for _, k := range folders {
			all = append(all, k.Name)
		}
	case "renew":
		if len(before) == 0 {
			from(config.AgainAuto, config.AgainAsk, config.AgainOff)
		}
	case "completion":
		from("bash", "zsh", "fish", "powershell")
	case "help":
		for _, c := range commands {
			if c.group != "" {
				from(c.name)
			}
		}
	}
	return all
}

// escaped writes a name for bash, with a backslash before all that it would read as its own.
func escaped(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/._-+,:@%=", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// man writes the manual page. It comes out of the list of commands, so that it cannot be behind.
func (a *app) man([]string) error {
	// A point or a quote at the start of a line is a command to the reader of these pages.
	text := func(s string) string {
		s = strings.NewReplacer(`\`, `\e`, "-", `\-`).Replace(s)
		if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "'") {
			s = `\&` + s
		}
		return s
	}
	// In prose, the commands are bold.
	prose := func(s string) string {
		var b strings.Builder
		done := 0
		for _, at := range aCommand.FindAllStringSubmatchIndex(s, -1) {
			if at[2] >= 0 && named(s[at[2]:at[3]]) == nil {
				continue
			}
			b.WriteString(s[done:at[0]] + "\x01" + s[at[0]:at[1]] + "\x02")
			done = at[1]
		}
		return strings.NewReplacer("\x01", `\fB`, "\x02", `\fR`).Replace(text(b.String() + s[done:]))
	}
	// What stands for something else is in italics: a word in capitals.
	args := func(s string) string { return inCapitals.ReplaceAllString(text(s), `\fI$0\fR`) }
	w := func(format string, args ...any) { fmt.Fprintf(a.out, format+"\n", args...) }
	w(`.TH SPOONDRIVE 1 "%s" "spoondrive %s" "User Commands"`, version.Date, version.Version)
	w(".SH NAME\nspoondrive \\- %s", slogan)
	w(".SH SYNOPSIS\n.B spoondrive\n.RI [ COMMAND ]\n.RI [ OPTIONS ]\n.br\n.B spoondrive help\n.RI [ COMMAND ]")
	w(".SH DESCRIPTION\nShows document libraries of SharePoint Online as a folder on this computer. You sign in in a browser window, and no app has to be registered.\n.PP")
	w("Without a command it goes through the sign\\-in and the choice of libraries the first time, and later shows what is on and what is being read.")
	w(".SH EXAMPLES")
	for _, one := range examples {
		w(".TP\n.B %s\n%s", text(one[0]), text(one[1]))
	}
	group := ""
	for _, c := range commands {
		if c.group == "" {
			continue
		}
		if c.group != group {
			group = c.group
			w(".SH %s", strings.ToUpper(group))
		}
		w(".TP\n%s", strings.TrimSpace(`\fB`+text(c.name)+`\fR `+args(c.args)))
		w("%s.", prose(upper(c.what)))
		if c.more != "" {
			w(".IP")
			for line := range strings.SplitSeq(c.more, "\n") {
				word, what, two := strings.Cut(strings.TrimSpace(line), "  ")
				switch {
				case line == "":
					w(".IP")
				case !strings.HasPrefix(line, " "):
					w("%s", prose(line))
				case two:
					w(".RS\n.TP 7\n.B %s\n%s\n.RE", text(word), prose(strings.TrimSpace(what)))
				default:
					if strings.HasPrefix(word, "spoondrive ") {
						word = `\fB` + text(word) + `\fR`
					} else {
						word = prose(word)
					}
					w(".RS 11\n.nf\n%s\n.fi\n.RE", word)
				}
			}
		}
		for _, f := range c.shown() {
			// It is the same everywhere, and stands under OPTIONS.
			if f.name != "json" {
				w(".RS\n.TP\n%s\n%s\n.RE", strings.TrimSpace(`\fB`+text(strings.TrimSuffix(dashed(f), " "+f.value))+`\fR `+args(f.value)), prose(f.what))
			}
		}
	}
	w(".SH OPTIONS\n.TP\n.B \\-\\-json\nPrint JSON, for programs. Nearly all commands take it, and errors are JSON too then.")
	w(".SH EXIT STATUS\n.TP\n.B 0\nIt worked.\n.TP\n.B 1\nThe command failed.\n.TP\n.B 2\nThe command was not understood.\n.TP\n.B 3\nSomebody has to sign in first.\n.TP\n.B 4\nThe drive is up already.")
	w(".SH FILES\n.TP\n.I ~/SharePoint\nThe folder.\n.TP\n.I ~/.config/spoondrive/config.json\nThe settings.\n.TP\n.I ~/.local/state/spoondrive\nThe sign\\-ins, which only their owner can read, and the log.\n.TP\n.I ~/.cache/spoondrive\nThe copies.")
	w(".SH ENVIRONMENT\n.TP\n.B NO_COLOR\nWrites without colours.")
	w(".SH SEE ALSO\nhttps://github.com/kanggu12/spoondrive")
	return nil
}

// inCapitals finds the words of a command that stand for something else.
var inCapitals = regexp.MustCompile("[A-Z]{2,}")

// examples are for the manual page.
var examples = [][2]string{
	{"spoondrive", "Begin. It asks for all that it needs."},
	{"spoondrive ls finance", "Find libraries by a word in their names."},
	{"spoondrive on finance/documents", "Show a library in ~/SharePoint."},
	{"spoondrive on 'https://contoso.sharepoint.com/sites/Finance'", "Show it by its address, copied from the browser."},
	{"spoondrive open", "Open the folder in the file manager."},
	{"spoondrive web Finance/Documents/Plan.docx", "Work on a document in the browser, together with others."},
	{"spoondrive find budget 2026", "Find files by name in all libraries that are on."},
	{"spoondrive search travel costs", "Find files by what is in them."},
	{"spoondrive read finance/documents/Plan.docx --about costs", "Print what a document says about something."},
	{"spoondrive renew ask", "Be asked each time before a sign-in is renewed."},
	{"spoondrive status --json", "Read in a script how everything stands."},
	{"spoondrive cache size 20G", "Let the copies use more of the disk."},
}
