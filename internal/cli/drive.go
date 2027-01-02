package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// home is what the name alone does: the first step for somebody new, and how it stands for all others.
func (a *app) home() error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	switch asks := a.asks(); {
	case asks && len(c.Accounts) == 0:
		return a.welcome(c)
	case asks:
		st, err := a.standing()
		if err != nil {
			return err
		}
		a.banner()
		a.say("")
		if at := slices.IndexFunc(st.Accounts, func(one service.Account) bool { return one.State == service.SignedOut }); at >= 0 {
			a.tell(st)
			return a.again([]string{st.Accounts[at].Host})
		}
		if len(c.On) > 0 {
			next := a.tell(st)
			if next == "" {
				a.say("\n%s", a.typed(dim, a.fit("spoondrive on adds more, and spoondrive help lists all commands.", 0, 0)))
			} else {
				a.next(next)
			}
			return nil
		}
		one := c.Accounts[0]
		a.line("Account", plain, a.who(one.Name, one.Email, one.Host))
		all, err := a.known(false)
		if err != nil {
			return err
		}
		return a.choose(all)
	case len(c.Accounts) > 0:
		return a.status(nil)
	}
	a.banner()
	a.say("")
	for i, step := range [][2]string{{"spoondrive login", "sign in, in a browser window"},
		{"spoondrive on NAME", "show a library in " + a.places.Short(c.Folder)}, {"spoondrive open", "open the folder"}} {
		a.say("  %s  %s%s", a.paint(dim, fmt.Sprint(i+1)), a.typed(plain, fmt.Sprintf("%-20s", step[0])), a.paint(dim, step[1]))
	}
	a.say("\n%s", a.typed(dim, "spoondrive help lists all commands."))
	return nil
}

// again offers to sign in again, with the words for the command.
func (a *app) again(words []string) error {
	if line, ok := a.ask("\nPress Enter to sign in again."); !ok || line != "" {
		return nil
	}
	a.say("")
	return a.login(words)
}

// colours of the states.
var colours = map[string]string{service.Good: plain, service.On: green, service.Reading: green, service.SignedOut: red,
	service.Offline: yellow, service.Resting: yellow, service.Checking: yellow, service.Down: red, service.NoAccess: red, service.NotThere: red}

// check says whether the drive is up, and with ready also whether everything can be read. It is what
// Docker and Kubernetes ask.
func (a *app) check(ready bool) error {
	st, err := a.client.Status()
	if err != nil {
		return err
	}
	a.answer = st
	if mount.On(st.Folder) == "" {
		return errors.New("the folder is not on this system")
	}
	if !ready {
		return nil
	}
	if len(st.Accounts) == 0 {
		return &problem{code: failed, text: "nobody is signed in"}
	}
	for _, one := range st.Accounts {
		if one.State != service.Good && one.State != service.Resting {
			return &problem{code: failed, text: bare(one.Host) + ": " + one.State}
		}
	}
	if len(st.Missing) > 0 {
		return &problem{code: failed, text: "not on yet: " + strings.Join(st.Missing, ", ")}
	}
	for _, l := range st.Libraries {
		if l.State == service.NotThere {
			return &problem{code: failed, text: l.Name + ": " + l.State}
		}
	}
	return nil
}

func (a *app) status([]string) error {
	if a.has("up") || a.has("ready") {
		return a.check(a.has("ready"))
	}
	st, err := a.standing()
	if err != nil {
		return err
	}
	a.answer = st
	if next := a.tell(st); next != "" {
		a.next(next)
	}
	return nil
}

// standing is how everything stands, whether the drive is up or not.
func (a *app) standing() (service.Status, error) {
	st, err := a.client.Status()
	if errors.Is(err, service.ErrDown) {
		return a.resting()
	}
	return st, err
}

// tell writes a status, and returns the command that helps, if there is something to do.
func (a *app) tell(st service.Status) (next string) {
	for _, one := range st.Accounts {
		who := a.who("", one.Email, one.Host)
		if one.Email == "" {
			who = a.who(one.Name, "", one.Host)
		}
		switch one.State {
		case service.SignedOut:
			a.line("Account", plain, who)
			if st.Running && st.Copies.Bytes > 0 {
				a.line("", red, "signed out. What you read before still opens")
			} else {
				a.line("", red, "signed out")
			}
			next = "spoondrive login"
			if len(st.Accounts) > 1 {
				next += " " + strings.TrimSuffix(bare(one.Host), ".sharepoint.com")
			}
		case service.Offline:
			a.line("Account", plain, who)
			a.line("", yellow, "does not answer. Files on this disk still open")
		case service.Checking:
			a.line("Account", plain, who)
			a.line("", yellow, "asking whether the sign-in still works")
		case service.Resting:
			a.line("Account", plain, who)
			a.line("", yellow, fmt.Sprintf("asked for a pause. Reading goes on in %d s", one.Wait))
		default:
			a.line("Account", plain, who)
		}
	}
	if len(st.Accounts) == 0 {
		a.line("Account", red, "nobody is signed in")
		next = "spoondrive login"
	}
	// Without a library the drive has nothing to do, and that it is down is no fault.
	if st.Ending {
		// Whoever asked for that knows, and others should not take the folder for one that stays.
		a.line("Folder", plain, a.places.Short(st.Folder)+a.paint(yellow, "  the drive is stopping"))
	} else if st.Running || len(st.Libraries) == 0 {
		a.line("Folder", plain, a.places.Short(st.Folder))
	} else {
		a.line("Folder", plain, a.places.Short(st.Folder)+a.paint(red, "  the drive is down"))
		if next == "" {
			next = "spoondrive up"
		}
	}
	a.line("Copies", plain, of(st.Copies.Bytes, st.Copies.Limit))
	open := writables(st)
	for i, one := range open {
		name := "Write"
		if i > 0 {
			name = ""
		}
		if i == 3 && len(open) > 4 {
			a.line(name, plain, fmt.Sprintf("and %d more", len(open)-i))
			break
		}
		can := ""
		if one.Delete {
			can = a.paint(dim, "  also rename, move and delete")
		}
		a.line(name, plain, one.Path+can)
		if one.Now != "" {
			a.line("", yellow, "somebody has moved it to "+one.Now)
		}
	}
	if next == "" {
		next = goesOn(open)
	}
	if len(open) == 0 && len(st.Libraries) > 0 {
		// Whoever wonders why a program cannot save looks here first.
		a.line("Write", plain, a.typed(dim, "nowhere. spoondrive write on FOLDER opens a folder"))
	}
	for i, o := range offliners(st) {
		name := "Offline"
		if i > 0 {
			name = ""
		}
		if all := len(offliners(st)); i == 3 && all > 4 {
			a.line(name, plain, fmt.Sprintf("and %d more", all-i))
			break
		}
		text, size := o.Path, o.size()
		if state, colour := o.stands(); o.Stage != drive.Here {
			text += "  " + a.paint(colour, state)
		}
		if size != "" {
			text += a.paint(dim, "  "+size)
		}
		a.line(name, plain, text)
		if o.Why != "" && o.Stage != drive.Waits {
			a.line("", yellow, oneLine(errors.New(o.Why)))
		}
	}
	if !st.Braked.IsZero() {
		a.line("Deleting", yellow, "off, because too much was deleted at once")
		if next == "" {
			next = "spoondrive write on --delete FOLDER"
			if st.BrakedIn != "" {
				next = "spoondrive write on --delete " + quoted(st.BrakedIn)
			}
		}
	}
	if st.Older() {
		runs := st.Version
		if runs == version.Version {
			runs = "another build of " + runs
		}
		a.line("Version", yellow, fmt.Sprintf("%s runs, and %s is installed", runs, version.Version))
		if next == "" {
			next = "spoondrive up"
		}
	}
	if len(st.Missing) > 0 {
		a.line("Missing", yellow, strings.Join(st.Missing, ", "))
	}
	if len(st.Libraries) == 0 {
		a.say("\n  Nothing is on.")
		if next == "" {
			next = "spoondrive on NAME"
		}
	} else {
		a.say("")
		a.showLibraries(st)
	}
	a.showFiles(st)
	a.showChanges(st)
	a.showConflicts(st)
	return next
}

// resting is the status while no service runs.
func (a *app) resting() (service.Status, error) {
	c, err := config.Load(a.places)
	if err != nil {
		return service.Status{}, err
	}
	st := service.Status{Version: version.Version, Commit: version.Commit, Folder: c.Folder, Accounts: []service.Account{}, Libraries: []service.Library{},
		Copies: service.Copies{Folder: a.places.Copies, Limit: c.Copies}, Renew: c.Again(), Braked: c.Braked, BrakedIn: c.BrakedIn}
	if copies, err := drive.OpenCopies(a.places.Copies, c.Copies); err == nil {
		st.Copies.Bytes, _ = copies.Size()
	}
	for _, one := range c.Accounts {
		state := service.Good
		if a.server(one.Host).SignedOut() {
			state = service.SignedOut
		}
		st.Accounts = append(st.Accounts, service.Account{Host: one.Host, Name: one.Name, Email: one.Email, State: state})
	}
	for _, l := range c.On {
		one := service.NewLibrary(c, l, c.Folder, service.Down)
		if waits, err := drive.Unsent(a.places.Outbox(l.ID()), c.Open(l)); err == nil {
			one.Changes = append(one.Changes, waits...)
		}
		st.Libraries = append(st.Libraries, one)
	}
	st.Stuck, st.Conflicts = service.Stuck(a.places, c, nil), service.Conflicts(a.places, c)
	return st, nil
}

func (a *app) showLibraries(st service.Status) {
	var rows [][]cell
	for _, l := range st.Libraries {
		speed := ""
		// The average still has what came before a sign-in ran out, and would speak against the state.
		if l.State == service.Reading {
			speed = bytes(l.Pace.Speed) + "/s"
		}
		rows = append(rows, []cell{{l.Name, plain}, {l.State, colours[l.State]}, {speed, plain}})
	}
	a.table([]column{{title: "LIBRARY", shrink: true}, {title: "STATE"}, {title: "SPEED", right: true}}, rows)
}

// showFiles writes what is being read, the newest first.
func (a *app) showFiles(st service.Status) {
	const most = 8
	var rows [][]cell
	more := 0
	for _, l := range st.Libraries {
		for _, f := range l.Files {
			if len(rows) == most {
				more++
				continue
			}
			// Whole, because most libraries are called Documents. The table shortens it.
			name := l.Name + "/" + f.Path
			rows = append(rows, []cell{{name, plain}, {a.band(f.Parts, 16), bar}, {of(f.Have, f.Size), plain}, {strings.Join(f.Programs, ", "), plain}})
		}
	}
	if len(rows) == 0 {
		return
	}
	a.say("")
	a.table([]column{{title: "FILE", shrink: true}, {title: "PARTS", drop: 1}, {title: "READ", right: true, drop: 2}, {title: "BY", drop: 3}}, rows)
	if more > 0 {
		a.say("  and %d more", more)
	}
}

// showChanges writes what SharePoint does not have yet, the oldest first.
func (a *app) showChanges(st service.Status) {
	all := st.Unsent()
	if len(all) == 0 {
		return
	}
	var rows [][]cell
	// below are the files with a reason that has a line of its own. Those with the same one stand together, and it is there once, below them.
	below := map[string][]int{}
	some := someOf(all)
	for _, c := range some {
		size, state := bytes(c.Size), cell{"waits", plain}
		if c.Folder {
			size = ""
		}
		switch {
		case c.State == drive.Sending:
			state = cell{"sending " + of(c.Sent, c.Size), green}
		case c.Why != "":
			// A refusal stays until somebody does something about it.
			state = cell{c.Why, yellow}
			if c.State == drive.Refused {
				state.colour = red
			}
		case c.Open:
			state.text = "a program has it open"
		}
		row := []cell{{c.Path, plain}, {size, plain}, state}
		if c.Why != "" && a.width > 0 && width(c.Path)+width(size)+width(c.Why)+6 > a.width {
			// A long reason takes the place of the names, and then nobody sees which files these are.
			row[2].text = "waits"
			row = append(row, cell{c.Why, state.colour})
			if before := below[c.Why]; len(before) > 0 {
				last := before[len(before)-1]
				rows[last] = rows[last][:3]
				rows = slices.Insert(rows, last+1, row)
				for why, at := range below {
					for i := range at {
						if at[i] > last {
							below[why][i]++
						}
					}
				}
				below[c.Why] = append(before, last+1)
				continue
			}
			below[c.Why] = []int{len(rows)}
		}
		rows = append(rows, row)
	}
	a.say("")
	a.table([]column{{title: "NOT ON SHAREPOINT YET", shrink: true}, {title: "SIZE", right: true, drop: 1}, {title: "STATE"}}, rows)
	if more := len(all) - len(some); more > 0 {
		a.say("  and %d more", more)
	}
}

// showConflicts writes of which files there are two versions, the newest first.
func (a *app) showConflicts(st service.Status) {
	const most = 5
	all := st.Conflicts
	if len(all) == 0 {
		return
	}
	var rows [][]cell
	for _, c := range all[:min(most, len(all))] {
		// The name of the other one begins with this, and is so long that the end would be missing.
		rows = append(rows, []cell{{c.Path, plain}, {a.day(c.Since), plain}})
	}
	a.say("")
	a.table([]column{{title: "CHANGED BY SOMEBODY ELSE TOO", shrink: true}, {title: "SINCE", drop: 1}}, rows)
	if more := len(all) - most; more > 0 {
		a.say("  and %d more", more)
	}
	a.say("  %s", a.paint(dim, a.fit("Your version is next to it, with (conflict ...) in its name.", 2, 0)))
}

func (a *app) up([]string) error {
	st, err := a.client.Wanted()
	if err != nil || st.Older() {
		// Before the one that runs is taken down.
		if err := seen(); err != nil {
			return err
		}
	}
	if errors.Is(err, service.ErrSilent) {
		// Whoever wants it up does not want one that hangs.
		c, err := config.Load(a.places)
		if err != nil {
			return err
		}
		if err := a.client.Kill(c.Folder); err != nil {
			return err
		}
		a.say("The drive did not answer and is restarted.")
	}
	was := err == nil
	// What a program started long ago can itself be the old one, and would take the new one down.
	if was && st.Older() && !a.alone {
		// Another version was installed, and the one before it still runs.
		last := a.client.Process()
		if err := a.takeDown(false, "up"); err != nil {
			return err
		}
		if last != nil {
			// Before 0.18.2 it closes a sign-in window after that, and systemd starts none while its process is there.
			system.Ended(last, 15*time.Second)
		}
		was = false
	}
	if !was {
		if st, err = a.start(); err != nil {
			return err
		}
	}
	a.answer = st
	a.say("The drive is %s: %s", a.paint(green, "up"), a.places.Short(st.Folder))
	switch {
	case len(st.Accounts) == 0:
		a.next("spoondrive login")
	case len(st.Libraries) == 0:
		a.next("spoondrive on NAME")
	}
	for _, one := range st.Accounts {
		if one.State == service.SignedOut {
			return a.signedOut(one.Host)
		}
	}
	return nil
}

// running says whether the drive is up, for a program.
type running struct {
	Running bool `json:"running"`
	// Unsent is how much stays on this disk until the drive is up again.
	Unsent int `json:"unsent,omitempty"`
}

func (a *app) down([]string) error {
	a.wait("Drive", "stopping")
	_, err := a.client.Status()
	a.erase()
	if err := a.goDown(err); err != nil {
		return err
	}
	left := 0
	if st, err := a.resting(); err == nil {
		left = len(st.Unsent())
	}
	a.answer = running{Unsent: left}
	if left > 0 {
		a.say("%s not on SharePoint yet. That goes on when the drive is up again.", upper(plural(left, "change is", "changes are")))
		a.next("spoondrive up")
	}
	return nil
}

// goDown stops the drive. err is what came of asking it how it is.
func (a *app) goDown(err error) error {
	defer a.shelveIcon()
	if errors.Is(err, service.ErrSilent) {
		// It would not hear that it should stop either.
		if !a.has("now") {
			return wrong("spoondrive down --now", "%v", err)
		}
		c, err := config.Load(a.places)
		if err != nil && !errors.Is(err, config.ErrDamaged) {
			return err
		}
		if err := errors.Join(a.client.Kill(c.Folder), service.Uninstall(a.places)); err != nil {
			return err
		}
		a.say("The drive is down.")
		return nil
	}
	if errors.Is(err, service.ErrDown) {
		if err := service.Uninstall(a.places); err != nil {
			return err
		}
		// A service that died leaves a folder behind that answers nothing.
		left := false
		if c, err := config.Load(a.places); err == nil || errors.Is(err, config.ErrDamaged) {
			if left, err = mount.Clean(c.Folder); err != nil {
				return err
			}
		}
		if left {
			a.say("The drive is down.")
		} else {
			a.say("The drive is down already.")
		}
		return nil
	}
	if err := a.takeDown(a.has("now"), "down"); err != nil {
		return err
	}
	a.say("The drive is down.")
	return nil
}

// above returns the numbers of the programs that this one was started from.
func above() (all []string) {
	for pid := os.Getppid(); pid > 1; {
		all = append(all, strconv.Itoa(pid))
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			break
		}
		// "507 (bash) S 506 ...", and the name can have a bracket in it.
		fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
		if len(fields) < 2 {
			break
		}
		if pid, err = strconv.Atoi(fields[1]); err != nil {
			break
		}
	}
	return all
}

// inUse says which programs are in the way of a command.
func (a *app) inUse(programs []string, command string) *problem {
	p := &problem{code: failed, text: "programs still use the folder", try: "spoondrive " + command + " --now"}
	// Few people see that the shell they type in is one of them.
	mine, others := above(), 0
	if a.alone {
		mine = nil
	}
	for _, name := range programs {
		if at := strings.LastIndexByte(name, '('); at >= 0 && slices.Contains(mine, strings.Trim(name[at:], "()")) {
			name += ", this terminal"
		} else {
			others++
		}
		p.more = append(p.more, name)
	}
	if others == 0 && len(p.more) > 0 {
		p.try = "cd && spoondrive " + command
	}
	if len(p.more) == 0 {
		p.more = []string{"a program that does not show its name, such as a file manager"}
	}
	return p
}

// takeDown stops the service and waits until it is gone. command is the one that needs this, as somebody types it.
func (a *app) takeDown(now bool, command string) error {
	// This program would itself be in the way when it was typed in the folder.
	_ = os.Chdir("/")
	was, no := a.client.Status()
	_, err := a.client.Stop(now)
	// The service took itself from what starts it. Whoever wants the drive back puts it there again as soon as this one is gone, and that
	// has to stay.
	registered := err != nil || service.Installed(a.places)
	if err != nil && !errors.Is(err, service.ErrDown) {
		// Versions before 0.14.1 could wait for ever with the folder off already. No program is in the way then.
		if c, bad := config.Load(a.places); bad == nil && mount.On(c.Folder) == "" {
			err = a.client.Finish()
		}
	}
	var busy *service.BusyError
	if errors.As(err, &busy) {
		p := a.inUse(busy.Programs, "down")
		switch {
		case strings.HasPrefix(p.try, "cd "):
			// Once the shell has left the folder nothing is in the way, and down would leave somebody without a drive who wants the new one.
			p.try = "cd && spoondrive " + command
		case command != "down" && !signin.OnWindows():
			// The same goes for somebody who has other programs in it. The PowerShell of Windows does not know &&.
			p.try += " && spoondrive " + command
		}
		return p
	}
	if err != nil && !errors.Is(err, service.ErrDown) {
		return err
	}
	// A sign-in window that is open closes first.
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		st, err := a.client.Status()
		if no == nil && err == nil && !st.Since.Equal(was.Since) {
			// Another command has started the next one already.
			return nil
		}
		if errors.Is(err, service.ErrDown) && service.Gone(a.places) {
			if registered {
				return service.Uninstall(a.places)
			}
			return nil
		}
	}
	return errors.New("the drive does not stop")
}

// copies says how much there is on this disk.
func (a *app) copies() (service.Copies, error) {
	st, err := a.client.Status()
	if errors.Is(err, service.ErrDown) {
		st, err = a.resting()
	}
	return st.Copies, err
}

// deleted says how many bytes went, for a program.
type deleted struct {
	Bytes int64 `json:"bytes"`
}

func (a *app) cache(words []string) error {
	switch {
	case len(words) == 0:
		has, err := a.copies()
		if err != nil {
			return err
		}
		a.answer = has
		a.line("Copies", plain, of(has.Bytes, has.Limit))
		a.line("Folder", plain, a.places.Short(has.Folder))
		return nil
	case len(words) == 1 && words[0] == "clear":
		had, err := a.clearCopies()
		if err != nil {
			return err
		}
		a.answer = deleted{had}
		if had == 0 {
			a.say("There are no copies on this disk.")
			return nil
		}
		a.say("Deleted %s of copies from this disk. Nothing on SharePoint was changed.", bytes(had))
		return nil
	case words[0] == "size" && len(words) == 1:
		return &problem{code: misused, text: "cache size needs a size, such as 10G", try: "spoondrive cache size 10G"}
	case words[0] == "size":
		// "20 G" is one size too.
		text := strings.Join(words[1:], " ")
		limit, err := service.Size(text)
		if err != nil {
			try := "10G"
			if _, err := strconv.ParseUint(text, 10, 16); err == nil && text != "0" {
				try = text + "G"
			}
			return &problem{code: misused, text: err.Error(), try: "spoondrive cache size " + try}
		}
		if _, err := config.Change(a.places, func(c *config.Config) error { c.Copies = limit; return nil }); err != nil {
			return err
		}
		if _, err := a.client.Reload(); err != nil && !errors.Is(err, service.ErrDown) {
			return err
		}
		has, err := a.copies()
		if err != nil {
			return err
		}
		a.answer = has
		a.say("Copies can now use up to %s.", bytes(limit))
		return nil
	}
	return &problem{code: misused, text: fmt.Sprintf("cache has no %q, only clear and size", words[0]), try: "spoondrive help cache"}
}

// clearCopies deletes the copies, through the service when it runs. What is kept of folders goes with them where nobody is signed in any more.
func (a *app) clearCopies() (int64, error) {
	had, err := a.client.ClearCopies()
	if !errors.Is(err, service.ErrDown) {
		return had, err
	}
	copies, err := drive.OpenCopies(a.places.Copies, 1<<62)
	if err != nil {
		return 0, err
	}
	c, err := config.Load(a.places)
	if err != nil {
		return 0, err
	}
	var on, wanted []string
	for _, l := range c.On {
		// A sign-in that Windows does not unlock has not ended on purpose. Of somebody who left nothing stays, and that has names of files in it.
		if _, err := a.sessions().Cookie(l.Host); errors.Is(err, sharepoint.ErrNoSession) && !errors.Is(err, sharepoint.ErrLocked) {
			continue
		}
		on = append(on, l.ID())
		if len(c.Kept(l)) > 0 {
			wanted = append(wanted, l.ID())
		}
	}
	kept, err := service.EmptyKept(a.places, wanted)
	return drive.ClearCopies(copies, on) + kept, err
}

// event is a line of the log, for a program.
type event struct {
	At   time.Time `json:"at,omitzero"`
	Text string    `json:"text"`
}

// events takes lines of the log apart.
func events(lines []string) []event {
	out := make([]event, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSuffix(l, "\n")
		e := event{Text: l}
		if day, rest, found := strings.Cut(l, "  "); found {
			if at, err := time.ParseInLocation(service.LogTime, day, time.Local); err == nil {
				e = event{at.UTC(), rest}
			}
		}
		out = append(out, e)
	}
	return out
}

func (a *app) log([]string) error {
	most := 20
	switch {
	case a.has("f") && a.has("json"):
		return &problem{code: misused, text: "-f does not end, and --json is one piece", try: "spoondrive log --json"}
	case a.has("all"):
		most = math.MaxInt
	case a.has("n"):
		var err error
		if most, err = strconv.Atoi(a.flags["n"]); err != nil || most < 0 {
			return &problem{code: misused, text: fmt.Sprintf("%q is not a number of lines", a.flags["n"]), try: "spoondrive log -n 100"}
		}
	}
	text := func(p string) string {
		data, err := os.ReadFile(p)
		if err != nil {
			return ""
		}
		return string(data)
	}
	all := text(a.places.Log()+".1") + text(a.places.Log())
	lines := strings.SplitAfter(all, "\n")
	// The last line ends with a line break, so the last piece is empty.
	lines = lines[:len(lines)-1]
	lines = lines[max(0, len(lines)-most):]
	a.answer = events(lines)
	if all == "" && !a.has("f") {
		a.say("Nothing happened yet.")
		return nil
	}
	out := &dated{ui: a.ui}
	fmt.Fprint(out, strings.Join(lines, ""))
	if !a.has("f") {
		return nil
	}
	var f *os.File
	defer func() { f.Close() }()
	for {
		// Another log begins when it is large, and then the open file is the old one.
		now, err := os.Stat(a.places.Log())
		if err == nil {
			if f == nil {
				if f, err = os.Open(a.places.Log()); err == nil {
					f.Seek(0, io.SeekEnd)
				}
			} else if was, _ := f.Stat(); !os.SameFile(was, now) {
				io.Copy(out, f)
				f.Close()
				if f, err = os.Open(a.places.Log()); err != nil {
					f = nil
				}
			}
		}
		if f != nil {
			io.Copy(out, f)
		}
		select {
		case <-a.ctx.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// dated writes lines of the log, whose times step back.
type dated struct {
	*ui
	rest string
}

func (d *dated) Write(data []byte) (int, error) {
	d.rest += string(data)
	for {
		line, rest, whole := strings.Cut(d.rest, "\n")
		if !whole {
			return len(data), nil
		}
		d.rest = rest
		if n := len(service.LogTime); len(line) > n {
			line = d.paint(dim, line[:n]) + line[n:]
		}
		if _, err := fmt.Fprintln(d.out, line); err != nil {
			return 0, err
		}
	}
}
