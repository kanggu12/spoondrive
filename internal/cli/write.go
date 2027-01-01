package cli

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/version"
)

// writable is a folder that is open for changes, for a program.
type writable struct {
	// Path begins with the name of the library, and Folder is where it is on this computer.
	Path   string `json:"path"`
	Folder string `json:"folder"`
	// Delete is whether programs can also delete, move and rename in it.
	Delete bool `json:"delete"`
	// Unsent is how much in it is not on SharePoint yet.
	Unsent int `json:"unsent"`
	// Now is where somebody else has moved it, if nothing can be saved there from here.
	Now string `json:"now,omitempty"`
	// taken is whether another folder has its name by now.
	taken bool
}

// goesOn is the command that has the first of some folders open for changes where it is now, or "" if all are where they were.
func goesOn(all []writable) string {
	for _, one := range all {
		if one.Now != "" && one.Delete {
			// What programs can do there stays as it is.
			return "spoondrive write on --delete " + quoted(one.Now)
		} else if one.Now != "" {
			return "spoondrive write on " + quoted(one.Now)
		}
	}
	return ""
}

// writables are the folders that are open for changes. A part of one that is open for deleting too is there by itself.
func writables(st service.Status) []writable {
	all := []writable{}
	for _, l := range st.Libraries {
		folders := slices.Concat(l.Write, l.Delete)
		slices.Sort(folders)
		for _, p := range slices.Compact(folders) {
			one := writable{Path: p, Folder: filepath.Join(st.Folder, filepath.FromSlash(p)), Delete: slices.Contains(l.Delete, p), Now: l.Moved[p], taken: slices.Contains(l.Taken, p)}
			for _, c := range l.Changes {
				if strings.HasPrefix(path.Join(l.Name, c.Path), p+"/") {
					one.Unsent++
				}
			}
			all = append(all, one)
		}
	}
	return all
}

// write shows the folders that are open for changes, or opens or closes one.
func (a *app) write(words []string) error {
	if a.has("delete") && (len(words) == 0 || words[0] != "on") {
		return &problem{code: misused, text: "--delete goes with write on", try: "spoondrive help write"}
	}
	if len(words) == 0 {
		st, err := a.standing()
		if err != nil {
			return err
		}
		all := writables(st)
		a.answer = all
		if len(all) == 0 {
			a.say("All that is on is for reading only.")
			if a.live {
				a.next("spoondrive write on FOLDER")
			}
			return nil
		}
		var rows [][]cell
		for _, one := range all {
			left := cell{}
			if one.Unsent > 0 {
				left = cell{count(one.Unsent), yellow}
			}
			can := "save"
			if one.Delete {
				can = "save, rename, move, delete"
			}
			row := []cell{{one.Path, plain}, {can, plain}, left}
			if one.Now != "" {
				row = append(row, cell{"somebody has moved it to " + one.Now, yellow})
			}
			rows = append(rows, row)
		}
		a.table([]column{{title: "FOLDER", shrink: true}, {title: "PROGRAMS CAN"}, {title: "TO SEND", right: true}}, rows)
		if next := goesOn(all); next != "" {
			a.say("  %s", a.paint(dim, a.fit("What is saved in a folder that somebody has moved stays on this computer until you let it go there.", 2, 0)))
			a.next(next)
		}
		return nil
	}
	// Without quotes, a name with spaces comes as several words.
	folder := strings.Join(words[1:], " ")
	switch words[0] {
	case "on", "off":
		if len(words) > 1 && strings.Trim(folder, " /\t\n") == "" {
			return &problem{code: misused, text: "the name of the folder is empty", try: "spoondrive help write"}
		}
	default:
		return &problem{code: misused, text: fmt.Sprintf("write has no %q, only on and off", words[0]), try: "spoondrive help write"}
	}
	if words[0] == "on" {
		if len(words) == 1 {
			return &problem{code: misused, text: "write on needs a folder, such as Finance/Documents/Plans", try: "spoondrive find --type folder"}
		}
		return a.writeOn(folder)
	}
	return a.writeOff(folder)
}

// asIs is an option of write on that no list has: it opens a folder and leaves alone what can be deleted where. The tools for agents
// use it, because only a person turns deleting on, and other programs that say nothing about it.
const asIs = "as-is"

// ready is a drive that is up, for a command that changes what it does. It starts one if there is none.
func (a *app) ready() (service.Status, error) {
	st, err := a.client.Status()
	if err == nil && st.Older() {
		return st, wrong("spoondrive up", "version %s of the drive still runs, and %s is installed", st.Version, version.Version)
	}
	if err != nil && !errors.Is(err, service.ErrDown) {
		return st, err
	}
	if err != nil {
		if c, err := config.Load(a.places); err == nil && len(c.Accounts) == 0 {
			return st, &problem{code: needLogin, text: "nobody is signed in", try: "spoondrive login"}
		}
		if st, err = a.start(); err != nil {
			return st, err
		}
	}
	return st, nil
}

func (a *app) writeOn(folder string) error {
	st, err := a.ready()
	if err != nil {
		return err
	}
	if a.has("delete") && st.NeverDelete {
		return &problem{code: failed, text: "deleting is off for good here: the drive was started with --never-delete"}
	}
	at, err := a.oneFolder(folder, "write")
	n, known := a.newPlace(folder)
	if known && (err != nil || n.unsent > 0) {
		// What waits keeps the old one in view on this computer. To open that again would bring nothing.
		command := "spoondrive write on "
		if a.has("delete") || n.deletes || deletesAt(st, n.now) {
			command += "--delete "
		}
		if moved := a.elsewhere(command, folder, true, ", and is open for changes under that name"); moved != nil {
			return moved
		}
	}
	if err != nil {
		return err
	}
	var its config.Library
	var p string
	var lowered []string
	var was config.Config
	c, err := config.Change(a.places, func(c *config.Config) error {
		l, in, found := inLibrary(c.On, at)
		if !found {
			// Somebody turned it off a moment ago.
			return wrong("spoondrive on "+quoted(folder), "that library is not on")
		}
		its, p, was = l, in, *c
		saves, deletes := c.Open(l), c.Deletes(l)
		// If this is where somebody has moved a folder that is open, the two are one from now on, as with the button on the notification.
		var moved, before []string
		for _, one := range writables(st) {
			switch f, in := strings.CutPrefix(one.Path, l.Name+"/"); {
			case !in || one.Now != at:
			case one.taken:
				before = append(before, f)
			default:
				moved = append(moved, f)
			}
		}
		if a.has(asIs) {
			// This turns no deleting on, and so it has to be open already when the other one is noted.
			c.Allow(l, p)
		}
		for _, f := range moved {
			c.Follow(l, f, p)
		}
		for _, f := range before {
			c.Beside(l, f, p)
		}
		switch {
		case a.has("delete"):
			c.AllowDeleting(l, p)
		case a.has(asIs):
		default:
			var err error
			lowered, err = c.OnlySave(l, p)
			if above := (*config.AboveError)(nil); errors.As(err, &above) {
				// It would look safe there, and everything could be deleted all the same.
				in := path.Join(l.Name, above.Folder)
				return wrong("spoondrive write on "+quoted(in), "%s is in %s, where programs can delete too", at, in)
			}
			if err != nil {
				return err
			}
		}
		// The drive does not go back to its own folder then.
		c.ByHand = c.ByHand || !slices.Equal(saves, c.Open(l)) || !slices.Equal(deletes, c.Deletes(l))
		return nil
	})
	if err != nil {
		return err
	}
	if st, err = a.client.Reload(); err != nil {
		return err
	}
	a.answer = writables(st)
	here := a.paint(bold, a.places.Short(filepath.Join(c.Folder, filepath.FromSlash(at))))
	if a.has("delete") {
		a.say("Programs can now save, rename, move and delete in %s", here)
		a.say("%s", a.paint(dim, a.fit("What they delete goes to the recycle bin of SharePoint and stays there for 93 days:", 0, 0)))
		// It is as long as it is, so that it can be opened from here.
		a.say("%s", recycleBin(its))
		return nil
	}
	a.say("Programs can now save in %s", here)
	for _, f := range lowered {
		if f != p && (was.Hidden(its, f) || c.Hidden(its, f)) {
			// Nothing is called that any more.
			continue
		}
		a.say("Deleting is off now in %s", a.paint(bold, path.Join(its.Name, f)))
	}
	a.say("%s", a.paint(dim, a.fit("Everybody who can open this folder on SharePoint sees what is saved there. What is there already can be changed, and not renamed or deleted.", 0, 0)))
	return nil
}

// deletesAt says whether programs can delete in a folder.
func deletesAt(st service.Status, at string) bool {
	return slices.ContainsFunc(st.Libraries, func(l service.Library) bool {
		return slices.ContainsFunc(l.Delete, func(f string) bool { return f == at || strings.HasPrefix(at, f+"/") })
	})
}

// newPlace is where an open folder is by now that somebody else has given another name or moved, for a person who still knows only the path before that.
type newPlace struct {
	was, now string
	// rest is what follows in the path that the person has typed, and begins with a slash.
	rest string
	// waits is whether nothing can be saved there before the person opens it, and deletes whether deleting was on where it was.
	waits, deletes bool
	// unsent is how much was saved under the old path and goes to the new one after that.
	unsent int
}

// newPlace looks for that.
func (a *app) newPlace(typed string) (at newPlace, known bool) {
	c, err := config.Load(a.places)
	if err != nil || sharepoint.IsAddress(typed) {
		return at, false
	}
	typed = a.inside(c, typed)
	for up := typed; up != "." && up != "/"; up = path.Dir(up) {
		for _, l := range c.On {
			for _, p := range c.Open(l) {
				if !c.Hidden(l, p) || !mayOpen(up, l, p) {
					continue
				}
				for _, now := range c.Same(l, p) {
					if !c.Hidden(l, now) {
						return newPlace{was: up, now: path.Join(l.Name, now), rest: typed[len(up):]}, true
					}
				}
			}
		}
	}
	st, err := a.client.Status()
	if err != nil {
		return at, false
	}
	for _, one := range writables(st) {
		if rest, in := strings.CutPrefix(typed+"/", one.Path+"/"); in && one.Now != "" {
			return newPlace{was: one.Path, now: one.Now, rest: strings.TrimSuffix("/"+rest, "/"), waits: true, deletes: one.Delete, unsent: one.Unsent}, true
		}
	}
	return at, false
}

// elsewhere is the problem that a person has typed such a path, or nil. command is what takes the new one. With folders it wants a folder, and open is what
// there is to say about one that can be changed already.
func (a *app) elsewhere(command, typed string, folders bool, open string) error {
	n, known := a.newPlace(typed)
	c, err := config.Load(a.places)
	if !known || err != nil {
		return nil
	}
	was, now := n.was+n.rest, n.now+n.rest
	says := func(was, now string) string { return was + " is called " + now + " now" }
	if n.waits {
		says, open = func(was, now string) string { return "somebody has moved " + was + " to " + now }, ""
	}
	switch is, err := os.Stat(filepath.Join(c.Folder, filepath.FromSlash(now))); {
	case errors.Is(err, os.ErrNotExist) && n.rest != "":
		return wrong(command+quoted(n.now), "%s, and there is no %s in it", says(n.was, n.now), n.rest[1:])
	case folders && err == nil && !is.IsDir():
		return wrong(command+quoted(path.Dir(now)), "%s, and it is a file", says(was, now))
	}
	return wrong(command+quoted(now), "%s%s", says(was, now), open)
}

// recycleBin is the address of the page with what was deleted in the site of a library.
func recycleBin(l config.Library) string {
	return l.Host + (&url.URL{Path: path.Join("/", l.Web, "_layouts/15/RecycleBin.aspx")}).EscapedPath()
}

// oneFolder finds the folder that somebody means, and returns its path as SharePoint has it.
//
// Everywhere else a part of a name is enough. Here it is not: a name that stops too early would open a whole library, or download it. command is
// write or offline, for what a person can type instead.
func (a *app) oneFolder(folder, command string) (string, error) {
	typed, isAddress := folder, sharepoint.IsAddress(folder)
	if !isAddress {
		c, err := config.Load(a.places)
		if err != nil {
			return "", err
		}
		folder = a.inside(c, folder)
		typed = strings.Trim(path.Clean("/"+folder), "/")
	}
	if isAddress {
		var err error
		if folder, err = a.led(folder); err != nil {
			return "", err
		}
	}
	a.wait("Folder", "looking it up")
	defer a.erase()
	var got service.Files
	if err := a.client.Ask(a.ctx, "folder", url.Values{"in": {folder}, "limit": {"1"}}, &got); err != nil {
		err = a.answered(command, err)
		if several := (*problem)(nil); errors.As(err, &several) && len(several.more) > 0 && several.try == "spoondrive status" {
			several.try = "spoondrive " + command + " on " + quoted(several.more[0])
		}
		return "", err
	}
	if got.In == "" {
		return "", &problem{code: misused, text: command + " on needs a library or a folder in one", try: "spoondrive find --type folder"}
	}
	if !isAddress && !strings.EqualFold(typed, got.In) {
		return "", wrong("spoondrive "+command+" on "+quoted(got.In), "%q is not the whole path of a folder", typed)
	}
	if isAddress {
		// An address loses its folder easily: a shell without quotes ends it at the first "&". Its name says it for sure.
		c, err := config.Load(a.places)
		if err != nil {
			return "", err
		}
		// What is on can be a folder itself, and then the address did name one.
		if l, p, found := inLibrary(c.On, got.In); found && p == "" && !l.Single() {
			return "", &problem{code: failed, text: "this address names no folder, only the whole library " + got.In, try: "spoondrive " + command + " on " + quoted(got.In), final: true}
		}
	}
	return got.In, nil
}

// led follows a link that SharePoint made for sharing, and returns every other address as it is.
func (a *app) led(address string) (string, error) {
	full := sharepoint.Full(address)
	link := sharepoint.SharedLink(full)
	if link == nil {
		return address, nil
	}
	host, err := sharepoint.ParseHost(full)
	if err != nil {
		return "", &problem{code: misused, text: err.Error(), try: "spoondrive help write"}
	}
	to, err := a.server(host).Resolve(a.ctx, link)
	if err != nil {
		return "", wrong("spoondrive help write", "the link leads to nothing that you can open: %v", oneLine(err))
	}
	return to, nil
}

// below is the path in the folder of the libraries that the shell is in, or "" when it is in none of them.
func (a *app) below(c config.Config) string {
	here, err := os.Getwd()
	if err != nil {
		return ""
	}
	if at := a.inside(c, here); at != filepath.ToSlash(here) {
		return at
	}
	return ""
}

// inside takes the folder of the libraries off a path on this computer, and leaves every other name as it is.
func (a *app) inside(c config.Config, name string) string {
	if at, err := filepath.Abs(name); err == nil && !filepath.IsAbs(name) {
		// From the folder that the shell is in: always if it begins with a dot, and otherwise if there is something of that name.
		slashed := filepath.ToSlash(name)
		if name == "." || name == ".." || strings.HasPrefix(slashed, "./") || strings.HasPrefix(slashed, "../") || a.isBelow(c, at) {
			name = at
		}
	}
	name = filepath.ToSlash(name)
	if rest, home := strings.CutPrefix(name, "~/"); home {
		name = filepath.ToSlash(a.places.Home) + "/" + rest
	}
	// In a container the commands print where the folder is on the host.
	for _, root := range []string{c.Folder, a.places.Seen(c.Folder)} {
		root = strings.TrimSuffix(filepath.ToSlash(root), "/") + "/"
		if len(name) >= len(root) && (name[:len(root)] == root || runtime.GOOS == "windows" && strings.EqualFold(name[:len(root)], root)) {
			return name[len(root):]
		}
	}
	return name
}

// isBelow says whether something is in the folder of the libraries under this path, as programs see it.
func (a *app) isBelow(c config.Config, at string) bool {
	here, err := os.Getwd()
	if err != nil {
		return false
	}
	// Elsewhere this would only ask the disk for a name that has nothing to do with it.
	if rest, err := filepath.Rel(c.Folder, here); err != nil || rest == ".." || strings.HasPrefix(rest, ".."+string(filepath.Separator)) {
		return false
	}
	_, err = os.Lstat(at)
	return err == nil
}

// inLibrary finds the library that a path begins with, and returns what comes after its name.
func inLibrary(on []config.Library, at string) (l config.Library, rest string, found bool) {
	for _, one := range on {
		p, below := strings.CutPrefix(at+"/", one.Name+"/")
		if below && (!found || len(one.Name) > len(l.Name)) {
			l, rest, found = one, strings.TrimSuffix(p, "/"), true
		}
	}
	return l, rest, found
}

// openFolders are the folders that are open for changes, with their libraries, by their paths. Parts of them that are open for deleting
// too are among them.
func openFolders(c config.Config) (all []config.Known, of map[string]config.Library, in map[string]string) {
	of, in = map[string]config.Library{}, map[string]string{}
	for _, l := range c.On {
		for _, p := range slices.Concat(c.Open(l), c.Deletes(l)) {
			at := path.Join(l.Name, p)
			if _, twice := of[at]; twice {
				continue
			}
			all, of[at], in[at] = append(all, config.Known{Library: config.Library{Name: at, Host: l.Host, Root: path.Join(l.Root, p)}}), l, p
		}
	}
	return all, of, in
}

// writeOff closes one folder, or all of them when none is named.
func (a *app) writeOff(folder string) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	open, of, in := openFolders(c)
	if folder != "" {
		var found []config.Known
		switch {
		case sharepoint.IsAddress(folder):
			to, err := a.led(folder)
			if err != nil {
				return err
			}
			l, err := sharepoint.ParseLibrary(sharepoint.Full(to))
			if err != nil {
				return &problem{code: misused, text: err.Error(), try: "spoondrive write"}
			}
			found = slices.DeleteFunc(slices.Clone(open), func(k config.Known) bool { return k.Host != l.Host || !strings.EqualFold(k.Root, l.Root) })
		default:
			at := a.inside(c, folder)
			// Who gives a path that begins with a library means this folder. The words of it can be in the name of another one, and that one stays open.
			if found, _ = exactly(open, at); len(found) == 0 && !wholePath(c, folder, at) {
				found = config.Match(open, at)
			}
		}
		if len(found) > 1 {
			// A folder that somebody else has given another name is open under both, and it is one.
			if seen := slices.DeleteFunc(slices.Clone(found), func(k config.Known) bool { return c.Hidden(of[k.Name], in[k.Name]) }); len(seen) > 0 {
				found = seen
			}
		}
		if len(found) == 0 {
			return wrong("spoondrive write", "no folder that is open for changes is called %q", folder)
		}
		for i, k := range found {
			// A person reads the name that it has now.
			for _, one := range c.Same(of[k.Name], in[k.Name]) {
				if name := path.Join(of[k.Name].Name, one); c.Hidden(of[k.Name], in[k.Name]) && !c.Hidden(of[k.Name], one) && in[name] != "" {
					found[i].Name = name
				}
			}
		}
		// Where a name means a folder and a part of it, it means the folder.
		inside := func(k config.Known) (above string) {
			for _, other := range open {
				if strings.HasPrefix(k.Name, other.Name+"/") && (above == "" || !c.Hidden(of[other.Name], in[other.Name])) {
					above = other.Name
				}
			}
			return above
		}
		if len(found) > 1 {
			found = slices.DeleteFunc(found, func(k config.Known) bool { return inside(k) != "" })
		}
		if above := inside(found[0]); len(found) == 1 && above != "" {
			// Without its own entry it is still open.
			return wrong("spoondrive write on "+quoted(found[0].Name), "%s is open because %s is", found[0].Name, above)
		}
		if len(found) > 1 {
			p := &problem{code: failed, text: fmt.Sprintf("%d folders match %q", len(found), folder), try: "spoondrive write off " + quoted(found[0].Name)}
			for _, k := range found {
				p.more = append(p.more, k.Name)
			}
			return p
		}
		open = found
	}
	if len(open) == 0 {
		if !c.ByHand {
			// It counts also when the drive has not opened its folder yet.
			if _, err := config.Change(a.places, func(c *config.Config) error { c.ByHand = true; return nil }); err != nil {
				return err
			}
		}
		a.answer = []writable{}
		a.say("Nothing is open for changes.")
		return nil
	}
	// One that somebody else has given another name is closed under both, and what waits can be under either of them. A person hears the name that
	// it has now.
	var all, seen []string
	for _, k := range open {
		l := of[k.Name]
		for _, one := range c.Same(l, in[k.Name]) {
			name := path.Join(l.Name, one)
			if all = append(all, name); !c.Hidden(l, one) && !slices.Contains(seen, name) {
				seen = append(seen, name)
			}
		}
	}
	if err := a.settled(func(p string) bool {
		return slices.ContainsFunc(all, func(name string) bool { return strings.HasPrefix(p, name+"/") })
	}); err != nil {
		return err
	}
	if err := a.close(c, func(c *config.Config) error {
		for _, k := range open {
			c.Close(of[k.Name], in[k.Name])
		}
		c.ByHand = true
		return nil
	}); err != nil {
		return err
	}
	st, err := a.standing()
	if err != nil {
		return err
	}
	a.answer = writables(st)
	for _, name := range seen {
		a.say("%s is for reading only again.", a.paint(bold, name))
	}
	a.kept()
	return nil
}

// close changes the settings so that some folders are not open any more. What was not sent out of them goes to a place where
// people find it: the drive does that, or this program when the drive is down.
func (a *app) close(was config.Config, f func(*config.Config) error) error {
	now, err := config.Change(a.places, f)
	if err != nil {
		return err
	}
	moved, err := a.client.Closed()
	if errors.Is(err, service.ErrDown) {
		if moved.Files, err = service.Rescue(a.places, was, now); err != nil {
			moved.Failed, err = strings.ReplaceAll(err.Error(), "\n", ". "), nil
		}
		// What was kept of libraries that are off now goes at once too. The next start can be a long way off.
		if left := a.emptyKept(); moved.Failed == "" {
			err = left
		}
	} else if err == nil && !maps.EqualFunc(was.Offline, now.Offline, slices.Equal) {
		err = a.client.LetGo()
	}
	a.moved = append(a.moved, moved.Files...)
	if err == nil && moved.Failed != "" {
		return a.notMoved(moved.Failed)
	}
	return err
}

// notMoved is the problem that files could not be taken out of a folder that is closed.
func (a *app) notMoved(why string) *problem {
	p := &problem{code: failed, text: "files that SharePoint does not have could not be put into " + a.places.Short(a.places.Unsent()), try: "spoondrive send"}
	p.more = []string{why, "They are still on this computer. When that is mended, send puts them there."}
	if len(a.moved) > 0 {
		p.more = append(p.more, upper(plural(len(a.moved), "other file is", "other files are"))+" there now.")
	}
	return p
}

// kept says where files are that were not sent.
func (a *app) kept() {
	if len(a.moved) == 0 {
		return
	}
	text := fmt.Sprintf("%s on this computer now, which SharePoint does not have: %s", upper(plural(len(a.moved), "file is", "files are")), a.places.Short(a.places.Unsent()))
	if a.has("json") {
		a.note("%s", text)
		return
	}
	a.say("%s", text)
}

// aMoment is how long a command that closes folders waits until all that is in them is sent.
const aMoment = 20 * time.Second

// settled makes sure that a command takes no folder away with something in it that is not on SharePoint yet, unless --now says
// so. in says which paths the command is about.
func (a *app) settled(in func(path string) bool) error {
	unsent := func() (all []drive.Change, running bool, err error) {
		st, err := a.standing()
		if errors.Is(err, service.ErrSilent) {
			// It cannot say, and what is on the disk can.
			st, err = a.resting()
		}
		return slices.DeleteFunc(st.Unsent(), func(c drive.Change) bool { return !in(c.Path) }), st.Running, err
	}
	left, running, err := unsent()
	if err != nil || len(left) == 0 {
		return err
	}
	if running {
		a.wait("Changes", "sending "+plural(len(left), "file", "files"))
		_, err := a.client.Send(a.ctx, aMoment)
		a.erase()
		if err != nil {
			return err
		}
		if left, _, err = unsent(); err != nil {
			return err
		}
	}
	files := slices.DeleteFunc(left, func(c drive.Change) bool { return c.Folder })
	if len(files) == 0 || a.has("now") {
		return nil
	}
	p := a.notSent(files)
	switch {
	case !running:
		p.try = "spoondrive up"
	case !reasons(files):
		p.try = "spoondrive send"
	}
	what := "the files go"
	if len(files) == 1 {
		what = "the file goes"
	}
	p.more = append(p.more, "To go on without SharePoint, add --now. Then "+what+" to "+a.places.Short(a.places.Unsent())+".")
	return p
}

// reasons says whether it is known of each file why it is not on SharePoint. Sending all of them once more brings nothing new then.
func reasons(left []drive.Change) bool {
	return !slices.ContainsFunc(left, func(c drive.Change) bool { return c.Why == "" })
}

// mostChanges is how many files are named that are not on SharePoint yet.
const mostChanges = 8

// someOf returns the changes that people see by name. Each reason that one of them has is among those, also when the first ones all have another one.
func someOf(all []drive.Change) []drive.Change {
	if len(all) <= mostChanges {
		return all
	}
	reasons, left := map[string]bool{}, mostChanges
	for _, c := range all {
		reasons[c.Why] = true
	}
	some := make([]drive.Change, 0, mostChanges)
	for _, c := range all {
		// One place is kept for each reason that is still to come.
		if left > len(reasons) || reasons[c.Why] && left > 0 {
			some, left = append(some, c), left-1
			delete(reasons, c.Why)
		}
	}
	return some
}

// notSent is the problem that something is not on SharePoint, with the names of what that is. A reason that several files have is there once.
func (a *app) notSent(left []drive.Change) *problem {
	p := &problem{code: failed, text: plural(len(left), "file is", "files are") + " not on SharePoint yet"}
	some, count := someOf(left), map[string]int{}
	for _, c := range left {
		count[c.Why]++
	}
	same := len(left) > 1 && len(count) == 1 && left[0].Why != ""
	if same {
		p.text += ": " + left[0].Why
	}
	done := map[string]bool{}
	for _, c := range some {
		line := c.Path
		switch {
		case same:
		case count[c.Why] > 1 && c.Why != "":
			if done[c.Why] {
				continue
			}
			// All of those stand together, below it.
			done[c.Why], line = true, c.Why+":"
			for _, one := range some {
				if one.Why == c.Why {
					line += "\n  " + one.Path
				}
			}
		case c.Why != "":
			line += ": " + c.Why
		case c.Open:
			line += ": a program still has it open"
		}
		p.more = append(p.more, strings.Split(line, "\n")...)
	}
	if more := len(left) - len(some); more > 0 {
		p.more = append(p.more, fmt.Sprintf("and %d more", more))
	}
	return p
}

// send sends what was changed now, and waits until SharePoint has it.
func (a *app) send([]string) error {
	most := service.MostWait
	if a.has("wait") {
		q, err := a.asking("send", nil, map[string]string{"wait": "wait_seconds"})
		if err != nil {
			return err
		}
		n, _ := time.ParseDuration(q.Get("wait_seconds") + "s")
		most = min(most, n)
	}
	st, err := a.client.Status()
	if err != nil {
		return a.answered("send", err)
	}
	had := len(st.Unsent())
	type said struct {
		service.Sent
		err error
	}
	ended := make(chan said, 1)
	go func() {
		sent, err := a.client.Send(a.ctx, most)
		ended <- said{sent, err}
	}()
	var got said
	for look := time.NewTicker(500 * time.Millisecond); ; {
		select {
		case got = <-ended:
		case <-look.C:
			if st, err := a.client.Status(); err == nil && a.live {
				all, sent, size := st.Unsent(), int64(0), int64(0)
				for _, c := range all {
					sent, size = sent+c.Sent, size+c.Size
				}
				a.wait("Changes", fmt.Sprintf("sending %s, %s", plural(len(all), "file", "files"), of(sent, size)))
			}
			continue
		}
		look.Stop()
		break
	}
	a.erase()
	if got.err != nil {
		return a.answered("send", got.err)
	}
	a.answer = got.Sent
	if got.Moved != nil {
		a.moved = append(a.moved, got.Moved.Files...)
		if a.kept(); got.Moved.Failed != "" {
			p := a.notMoved(got.Moved.Failed)
			p.told = true
			return p
		}
	}
	if len(got.Unsent) > 0 {
		p := a.notSent(got.Unsent)
		if p.told = true; !reasons(got.Unsent) {
			p.try = "spoondrive status"
		}
		if slices.ContainsFunc(got.Unsent, func(c drive.Change) bool { return c.Why == drive.ErrSignedOut.Error() }) {
			p.code, p.try = needLogin, "spoondrive login"
		}
		return p
	}
	switch {
	case had == 0:
		a.say("There is nothing to send.")
	case had > len(a.moved):
		a.say("SharePoint has everything.")
	}
	return nil
}
