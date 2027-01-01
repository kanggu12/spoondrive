package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// offliner is a folder that is on this computer as a whole, for a program.
type offliner struct {
	drive.Stock
	// Folder is where it is on this computer.
	Folder string `json:"folder"`
}

// offliners are the folders that are on this computer as a whole, of all libraries.
func offliners(st service.Status) []offliner {
	all := []offliner{}
	for _, l := range st.Libraries {
		for _, k := range l.Offline {
			all = append(all, offliner{k, filepath.Join(st.Folder, filepath.FromSlash(k.Path))})
		}
	}
	return all
}

// size says how much of a folder is here: all of it in one number, and otherwise a part of the whole.
func (o offliner) size() string {
	switch {
	case o.Stage == drive.Lost || o.Checked.IsZero():
		// Nobody has counted it yet.
		return ""
	case o.BytesHere == o.Bytes:
		return bytes(o.Bytes)
	}
	return of(o.BytesHere, o.Bytes)
}

// stands says in a few words how far a folder is, and in which colour.
func (o offliner) stands() (string, string) {
	switch o.Stage {
	case drive.Here:
		return "here", green
	case drive.Counting:
		return "counting", plain
	case drive.Coming:
		if o.Why != "" {
			return "coming", yellow
		}
		return "coming", plain
	case drive.Full:
		return "disk full", yellow
	case drive.Lost:
		return "not there", red
	}
	return "waiting", yellow
}

// offline shows the folders that are on this computer as a whole, or adds one, or takes one away.
func (a *app) offline(words []string) error {
	if len(words) == 0 {
		st, err := a.standing()
		if err != nil {
			return err
		}
		return a.showOffline(st)
	}
	// Without quotes, a name with spaces comes as several words.
	folder := strings.Join(words[1:], " ")
	if words[0] != "on" && words[0] != "off" {
		return &problem{code: misused, text: fmt.Sprintf("offline has no %q, only on and off", words[0]), try: "spoondrive help offline"}
	}
	if len(words) > 1 && strings.Trim(folder, " /\t\n") == "" {
		// An empty variable in a script must not mean all of them.
		return &problem{code: misused, text: "the name of the folder is empty", try: "spoondrive help offline"}
	}
	if words[0] == "off" {
		return a.offlineOff(folder, false)
	}
	if len(words) == 1 {
		return &problem{code: misused, text: "offline on needs a folder, such as Finance/Documents/Plans", try: "spoondrive find --type folder"}
	}
	return a.offlineOn(folder)
}

// showOffline writes the folders and how far each is.
func (a *app) showOffline(st service.Status) error {
	all := offliners(st)
	a.answer = all
	if len(all) == 0 {
		a.say("No folder is on this computer as a whole. What you open is downloaded at that moment.")
		if a.live {
			a.next("spoondrive offline on FOLDER")
		}
		return nil
	}
	var rows [][]cell
	for _, o := range all {
		state, colour := o.stands()
		files := ""
		if !o.Checked.IsZero() && o.Stage != drive.Lost {
			files = count(o.Files)
		}
		rows = append(rows, []cell{{o.Path, plain}, {state, colour}, {files, plain}, {o.size(), plain}})
	}
	a.table([]column{{title: "FOLDER", shrink: true}, {title: "STATE"}, {title: "FILES", right: true, drop: 1}, {title: "HERE", right: true}}, rows)
	for _, o := range all {
		if o.Why != "" {
			a.say("  %s", a.paint(yellow, a.fit(o.Path+": "+oneLine(errors.New(o.Why)), 2, 0)))
		}
	}
	return nil
}

// offlineOn has a folder be on this computer as a whole.
func (a *app) offlineOn(folder string) error {
	if _, err := a.ready(); err != nil {
		return err
	}
	at, err := a.oneFolder(folder, "offline")
	if err != nil {
		return err
	}
	var already string
	if _, err := config.Change(a.places, func(c *config.Config) error {
		l, p, found := inLibrary(c.On, at)
		if !found {
			// Somebody turned it off a moment ago.
			return wrong("spoondrive on "+quoted(folder), "that library is not on")
		}
		if in, twice := c.KeepHere(l, p); twice {
			already = path.Join(l.Name, in)
		}
		return nil
	}); err != nil {
		return err
	}
	st, err := a.client.Reload()
	if err != nil {
		return err
	}
	here := a.paint(bold, at)
	switch already {
	case "":
	case at:
		a.say("%s is one of them already.", here)
		return a.showOffline(st)
	default:
		a.say("%s is in %s, which is on this computer as a whole already.", here, a.paint(bold, already))
		a.answer = offliners(st)
		return nil
	}
	// To say how much it is takes a moment, and for a large one nobody waits.
	one := offliner{}
	a.wait("Folder", "counting what is in it")
	for end := a.now().Add(5 * time.Second); a.now().Before(end) && a.ctx.Err() == nil; time.Sleep(200 * time.Millisecond) {
		if st, err = a.client.Status(); err != nil {
			a.erase()
			return err
		}
		if i := slices.IndexFunc(offliners(st), func(o offliner) bool { return o.Path == at }); i >= 0 {
			if one = offliners(st)[i]; one.Stage != drive.Counting {
				break
			}
		}
	}
	a.erase()
	a.answer = offliners(st)
	if strings.HasPrefix(one.Why, service.Unusable) {
		// Nothing of it can come. It does when the disk takes something again.
		return wrong("spoondrive doctor", "nothing of %s is here: %s", at, oneLine(errors.New(one.Why)))
	}
	a.say("%s opens without a connection too, as soon as all of it is here.", here)
	switch {
	case one.Why != "":
		a.say("%s", a.paint(yellow, a.fit(oneLine(errors.New(one.Why)), 0, 0)))
	case one.Stage == drive.Here:
		a.did("All of it is here: " + plural(one.Files, "file", "files") + ", " + bytes(one.Bytes))
	case one.Files > 0:
		a.say("%s", a.paint(dim, a.fit(plural(one.Files, "file", "files")+" with "+bytes(one.Bytes)+" come in the background. What others change there comes too. spoondrive offline shows how far it is.", 0, 0)))
	default:
		a.say("%s", a.paint(dim, a.fit("It comes in the background. What others change there comes too. spoondrive offline shows how far it is.", 0, 0)))
	}
	return nil
}

// keptFolders are the folders that are on this computer as a whole, with their libraries and their paths in these.
func keptFolders(c config.Config) (all []config.Known, of map[string]config.Library, in map[string]string) {
	of, in = map[string]config.Library{}, map[string]string{}
	for _, l := range c.On {
		for _, f := range c.Kept(l) {
			at := path.Join(l.Name, f.Path)
			all, of[at], in[at] = append(all, config.Known{Library: config.Library{Name: at, Host: l.Host, Root: path.Join(l.Root, f.Path)}}), l, f.Path
		}
	}
	return all, of, in
}

// exactly finds the one of these folders that has this path, and the one that it is in. Letters count as one, large or small.
func exactly(all []config.Known, at string) (found []config.Known, above string) {
	at = strings.ToLower(strings.Trim(path.Clean("/"+strings.TrimSpace(at)), "/"))
	for _, k := range all {
		switch name := strings.ToLower(k.Name); {
		case name == at:
			found = append(found, k)
		case strings.HasPrefix(at, name+"/"):
			above = k.Name
		}
	}
	return found, above
}

// wholePath says whether somebody has typed a whole path and no part of a name: one in the folder of the drive, a library that is on, or something in it.
// at is what inside makes of it.
func wholePath(c config.Config, typed, at string) bool {
	if at != filepath.ToSlash(typed) {
		return true
	}
	at = strings.ToLower(strings.TrimSpace(at)) + "/"
	return slices.ContainsFunc(c.On, func(l config.Library) bool { return strings.HasPrefix(at, strings.ToLower(l.Name)+"/") })
}

// offlineOff takes back that one folder is on this computer as a whole, or that all of them are when none is named. whole is whether the name is a path
// and no part of one.
func (a *app) offlineOff(folder string, whole bool) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	all, of, in := keptFolders(c)
	if folder != "" {
		var found []config.Known
		above := ""
		if sharepoint.IsAddress(folder) {
			to, err := a.led(folder)
			if err != nil {
				return err
			}
			l, err := sharepoint.ParseLibrary(sharepoint.Full(to))
			if err != nil {
				return &problem{code: misused, text: err.Error(), try: "spoondrive offline"}
			}
			found = slices.DeleteFunc(slices.Clone(all), func(k config.Known) bool { return k.Host != l.Host || !strings.EqualFold(k.Root, l.Root) })
			for _, k := range all {
				if k.Host == l.Host && strings.HasPrefix(strings.ToLower(l.Root), strings.ToLower(k.Root)+"/") {
					above = k.Name
				}
			}
		} else {
			at := a.inside(c, folder)
			found, above = exactly(all, at)
			// Who gives a path that begins with a library means this folder. The words of it can be in the name of another one, and that one stays.
			if len(found) == 0 && above == "" && !whole && !wholePath(c, folder, at) {
				found = config.Match(all, at)
			}
		}
		switch {
		case len(found) == 0 && above != "":
			return wrong("spoondrive offline off "+quoted(above), "%q is in %s, which is on this computer as a whole", folder, above)
		case len(found) == 0:
			return wrong("spoondrive offline", "no folder that is on this computer as a whole is called %q", folder)
		case len(found) > 1:
			p := &problem{code: failed, text: fmt.Sprintf("%d folders match %q", len(found), folder), try: "spoondrive offline off " + quoted(found[0].Name)}
			for _, k := range found {
				p.more = append(p.more, k.Name)
			}
			return p
		}
		all = found
	}
	if len(all) == 0 {
		a.answer = []offliner{}
		a.say("No folder is on this computer as a whole.")
		return nil
	}
	if _, err := config.Change(a.places, func(c *config.Config) error {
		for _, k := range all {
			c.KeepNoMore(of[k.Name], in[k.Name])
		}
		return nil
	}); err != nil {
		return err
	}
	a.wait("Disk", "deleting what was kept")
	err = a.client.LetGo()
	if errors.Is(err, service.ErrDown) {
		// The drive would do that with its next start, and the room on the disk can be needed now.
		err = a.emptyKept()
	}
	if a.erase(); err != nil {
		return err
	}
	st, err := a.standing()
	if err != nil {
		return err
	}
	a.answer = offliners(st)
	for _, k := range all {
		a.say("%s is downloaded again when somebody opens it.", a.paint(bold, k.Name))
	}
	a.say("%s", a.paint(dim, a.fit("What was kept of it on this disk is deleted. Nothing on SharePoint was changed.", 0, 0)))
	return nil
}

// emptyKept deletes what no folder needs any more, while the drive is down.
func (a *app) emptyKept() error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	var wanted []string
	for _, l := range c.On {
		if len(c.Kept(l)) > 0 {
			wanted = append(wanted, l.ID())
		}
	}
	_, err = service.EmptyKept(a.places, wanted)
	return err
}

// keepFromMenu is offline on for the menu of Explorer. There is no terminal, so a notification says what came of it.
func (a *app) keepFromMenu(words []string) error {
	folder := strings.Join(words, " ")
	c, err := config.Load(a.places)
	if err == nil {
		if at := a.inside(c, folder); at != "" && !strings.Contains(at, "/") {
			// Explorer has the line for the folder of a site too, in which there are only libraries.
			err = &problem{code: failed, text: filepath.Base(folder) + " is a site. Its libraries can be kept, and the folders in them"}
		}
	}
	if err == nil {
		err = a.offlineOn(folder)
	}
	all, _ := a.answer.([]offliner)
	i := slices.IndexFunc(all, func(o offliner) bool { return within(o.Folder, folder) })
	switch {
	case err != nil:
		return errors.Join(err, a.announce("It is not kept on this computer", upper(oneLine(err))+"."))
	case i < 0:
		return nil
	}
	text := "What is missing comes in the background, and what others change there too."
	switch o := all[i]; {
	case o.Why != "":
		text = upper(o.Why) + "."
	case o.Stage == drive.Here:
		text = "All of it is here: " + plural(o.Files, "file", "files") + ", " + bytes(o.Bytes) + "."
	case o.Files > 0:
		text = plural(o.Files, "file", "files") + " with " + bytes(o.Bytes) + " come in the background, and what others change there too."
	}
	return a.announce(filepath.Base(folder)+" stays on this computer", text)
}

// letGoFromMenu is offline off for the same menu.
func (a *app) letGoFromMenu(words []string) error {
	folder := strings.Join(words, " ")
	// Without a name it would be all of them.
	if strings.Trim(folder, `/\ `) == "" {
		return &problem{code: misused, text: "the name of the folder is empty", try: "spoondrive help offline"}
	}
	title := "It is still kept on this computer"
	if c, err := config.Load(a.places); err == nil {
		all, _, _ := keptFolders(c)
		if found, above := exactly(all, a.inside(c, folder)); len(found) == 0 && above == "" {
			// With many of them Explorer has the line for every folder.
			title = filepath.Base(folder) + " is not kept on this computer"
		}
	}
	if err := a.offlineOff(folder, true); err != nil {
		return errors.Join(err, a.announce(title, upper(oneLine(err))+"."))
	}
	return a.announce(filepath.Base(folder)+" is not kept on this computer any more", "Its files are downloaded again when somebody opens them. On SharePoint nothing was changed.")
}

// announce shows a notification that wants nothing from anybody.
func (a *app) announce(title, text string) error {
	ctx, stop := context.WithTimeout(a.ctx, 20*time.Second)
	defer stop()
	if _, err := notice.Show(ctx, notice.Notice{Title: title, Text: text, Tag: "offline"}); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
