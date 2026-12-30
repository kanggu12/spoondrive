package mount

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// eyes is a script that says what the window of Explorer shows, each time that this is something else, and does in it what is written
// into a file: select NAME, edit NAME as F2 does, or close.
const eyes = `
param($orders)
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Windows.Forms
Add-Type @'
using System; using System.Text; using System.Threading; using System.Runtime.InteropServices;
public static class Front {
  delegate bool Each(IntPtr w, IntPtr x);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr w);
  [DllImport("user32.dll")] static extern bool EnumChildWindows(IntPtr w, Each f, IntPtr x);
  [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr w);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassName(IntPtr w, StringBuilder s, int n);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessage(IntPtr w, int m, IntPtr n, StringBuilder s);
  [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr FindWindow(string kind, string name);
  // Watch says at once when the box or the window in front is another. To ask for all names takes seconds on a slow computer.
  public static void Watch() {
    new Thread(() => {
      for (string last = ""; ; Thread.Sleep(100)) {
        var kind = new StringBuilder(100); GetClassName(GetForegroundWindow(), kind, 100);
        var w = FindWindow("CabinetWClass", null);
        string now = "box '" + (w == IntPtr.Zero ? "" : Box(w)) + "', in front " + kind;
        if (now != last) Console.WriteLine("EDIT " + (last = now));
      }
    }) { IsBackground = true }.Start();
  }
  // The box over a name is a small window of its own.
  public static string Box(IntPtr window) {
    string all = "";
    EnumChildWindows(window, (w, x) => {
      var name = new StringBuilder(100); GetClassName(w, name, 100);
      if (name.ToString() == "Edit" && IsWindowVisible(w)) { var text = new StringBuilder(500); SendMessage(w, 0xD, (IntPtr)500, text); all += text; }
      return true;
    }, IntPtr.Zero);
    return all;
  }
}
'@
$A = [Windows.Automation.AutomationElement]; $T = [Windows.Automation.TreeScope]
function Has($property, $value) { New-Object Windows.Automation.PropertyCondition($property, $value) }
$window = Has $A::ClassNameProperty 'CabinetWClass'
$item = Has $A::ControlTypeProperty ([Windows.Automation.ControlType]::ListItem)
$shell = New-Object -ComObject Shell.Application
$last = ''
[Front]::Watch()
while ($true) {
  $is = @{ title = ''; names = @(); selected = @(); editing = ''; said = '' }
  try {
    if (Test-Path -LiteralPath $orders) {
      $what, $name = [IO.File]::ReadAllText($orders).Split(' ', 2); [IO.File]::Delete($orders)
      foreach ($w in @($shell.Windows())) {
        if ($what -eq 'close') { $w.Quit(); continue }
        $one = $w.Document.Folder.ParseName($name)
        if ($what -eq 'edit') {
          # First as a program asks for it, and then as a person does. Only the window in front takes keys, and a key of its own lets
          # this program say which one that is.
          $can = [bool]($one.Verbs() | Where-Object { $_.Name.Replace('&', '') -eq 'Rename' })
          $w.Document.SelectItem($one, 31); Start-Sleep -Milliseconds 700; $first = [Front]::Box([IntPtr]$w.HWND)
          if (-not $first) {
            [Windows.Forms.SendKeys]::SendWait('%'); $front = [Front]::SetForegroundWindow([IntPtr]$w.HWND); Start-Sleep -Milliseconds 300
            $w.Document.SelectItem($one, 29); [Windows.Forms.SendKeys]::SendWait('{F2}'); Start-Sleep -Milliseconds 700
          }
          [Console]::WriteLine("EDIT may be renamed: $can, asked for: '$first', in front: $front, after F2: '$([Front]::Box([IntPtr]$w.HWND))'")
        } else { $w.Document.SelectItem($one, 29) }
      }
    }
    $w = $A::RootElement.FindFirst($T::Children, $window)
    if ($w) {
      $is.title = $w.Current.Name
      foreach ($i in $w.FindAll($T::Descendants, $item)) {
        $p = $null; $is.names += $i.Current.Name
        if ($i.TryGetCurrentPattern([Windows.Automation.SelectionItemPattern]::Pattern, [ref]$p) -and $p.Current.IsSelected) { $is.selected += $i.Current.Name }
      }
      $is.editing = [Front]::Box([IntPtr]$w.Current.NativeWindowHandle)
    }
  } catch { $is.said = "$_" }
  $now = ConvertTo-Json $is -Compress
  if ($now -ne $last) { [Console]::WriteLine('EYES ' + $now); $last = $now }
  Start-Sleep -Milliseconds 200
}
`

// screen is what the window shows at one moment.
type screen struct {
	Title, Editing, Said string
	Names, Selected      []string
}

// asWindows returns what a program of Windows calls a file.
func asWindows(t *testing.T, p string) string {
	t.Helper()
	// On WSL it has to be there.
	at, err := signin.ToWindows(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	return at + `\` + filepath.Base(p)
}

// habits are what Explorer does by itself while somebody writes a new name in its window. The one of Windows 11 shows nothing new until
// that is over, and gives up on the name when a lot comes. That can take it most of a minute, and many is whether it did.
type habits struct {
	shows, keeps, many bool
}

// pane is a window of Explorer.
type pane struct {
	t      *testing.T
	orders string
	say    func(format string, args ...any)
	began  time.Time
	// limit is how long something may take, and must is whether it has to come.
	limit time.Duration
	must  bool

	mu  sync.Mutex
	now screen
	// behind is whether another window has come to the front since a name is being changed. Windows ends that by itself then, and on a
	// computer of GitHub the one of the tests does so now and then.
	behind bool
}

// opens has Explorer show a folder. at and the path that a program of Windows has for it are the same on Windows, and not on WSL.
func opens(t *testing.T, at string) *pane {
	t.Helper()
	tmp := t.TempDir()
	x := &pane{t: t, orders: filepath.Join(tmp, "orders"), say: teller(t), began: time.Now(), limit: 40 * time.Second, must: true}
	script := filepath.Join(tmp, "eyes.ps1")
	if err := os.WriteFile(script, []byte(eyes), 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), signin.InWindows(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", asWindows(t, script), asWindows(t, x.orders))
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			var s screen
			if text, is := strings.CutPrefix(lines.Text(), "EDIT "); is {
				x.say("%5.1f s  %s", time.Since(x.began).Seconds(), text)
				if _, front, is := strings.Cut(text, "', in front "); is && strings.HasPrefix(text, "box ") {
					x.mu.Lock()
					x.behind = x.behind || front != "CabinetWClass"
					x.mu.Unlock()
				}
			}
			if text, is := strings.CutPrefix(lines.Text(), "EYES "); is && json.Unmarshal([]byte(text), &s) == nil {
				x.say("%5.1f s  %s", time.Since(x.began).Seconds(), text)
				x.mu.Lock()
				x.now = s
				x.mu.Unlock()
			}
		}
	}()
	_ = exec.Command(signin.InWindows(`C:\Windows\explorer.exe`), asWindows(t, at)).Start()
	return x
}

// until waits for the window to show something.
func (x *pane) until(what string, is func(s screen) bool) bool {
	x.t.Helper()
	since := time.Now()
	for time.Since(since) < x.limit {
		x.mu.Lock()
		s := x.now
		x.mu.Unlock()
		if is(s) {
			x.say("%s: after %.1f s", what, time.Since(since).Seconds())
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.must {
		x.t.Errorf("%s: not after %v, and the window shows %+v", what, x.limit, x.now)
	} else {
		x.say("%s: not after %v, and the window shows %+v", what, x.limit, x.now)
	}
	return false
}

func (x *pane) order(what string) {
	x.t.Helper()
	if err := os.WriteFile(x.orders+".new", []byte(what), 0o600); err != nil {
		x.t.Fatal(err)
	}
	if err := os.Rename(x.orders+".new", x.orders); err != nil {
		x.t.Fatal(err)
	}
}

// ends closes the window. Windows takes one along to the next drive with this letter.
func (x *pane) ends() {
	x.order("close window")
	x.until("the window is gone", func(s screen) bool { return s.Title == "" })
}

// shows says whether a file is in the window. Explorer leaves the ends of names out that it knows.
func (s screen) shows(name string) bool {
	return slices.ContainsFunc(s.Names, func(n string) bool { return n == name || n+".txt" == name })
}

// windowGoesAlong has a window on a folder while somebody else moves that, or the one above it. root is the library.
func windowGoesAlong(t *testing.T, fake *fakepoint.Server, root string) {
	for _, c := range []struct{ name, moves, to, in, now string }{
		// In an address, # and % would be something else.
		{"another name", "Plans now", "C# 100%20 then", "Plans now", "C# 100%20 then"},
		{"the one above", "Work #1", "Works 50%", "Work #1/Today", "Works 50%/Today"},
	} {
		t.Run(c.name, func(t *testing.T) {
			put := func(p string) {
				fake.Put(docs+"/"+p, fakepoint.File{Data: []byte("a"), Modified: time.Now()})
			}
			put(c.in + "/Alpha.txt")
			// A listing of a moment ago does not have it yet.
			for until := time.Now().Add(40 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.in))); err == nil {
					break
				} else if time.Now().After(until) {
					t.Fatal(err)
				}
			}
			x := opens(t, filepath.Join(root, filepath.FromSlash(c.in)))
			defer x.ends()
			x.limit = 2 * time.Minute
			if !x.until("the window is there", func(s screen) bool { return s.shows("Alpha.txt") }) {
				return
			}
			x.limit = 60 * time.Second
			// It takes a moment until Explorer keeps the folder open, and the drive sees that.
			time.Sleep(3 * time.Second)
			if !fake.Move(docs+"/"+c.moves, docs+"/"+c.to) {
				t.Fatal("it did not move")
			}
			put(c.now + "/Beta.txt")
			x.until("the window is where the folder is", func(s screen) bool {
				return strings.HasPrefix(s.Title, path.Base(c.now)) && s.shows("Alpha.txt") && s.shows("Beta.txt")
			})
			// It hears of what comes after that too.
			time.Sleep(3 * time.Second)
			put(c.now + "/Gamma.txt")
			x.until("another file came", func(s screen) bool { return s.shows("Gamma.txt") && len(s.Names) == 3 })
		})
	}
}

// inExplorer looks at a folder in a window while others change what is in there. usual is how that goes in a folder on the disk, and
// nil for that one.
func inExplorer(t *testing.T, at string, usual *habits, put func(name, data string), remove func(name string)) (is *habits) {
	is = &habits{}
	put("Alpha.txt", "a")
	put("Beta.txt", "b")

	x := opens(t, at)
	defer x.ends()
	until, order, say := x.until, x.order, x.say
	// The first program of Windows on a computer of GitHub can take most of a minute to start, and this one is among the first.
	x.limit = 2 * time.Minute
	if !until("the window is there", func(s screen) bool { return s.shows("Alpha.txt") && s.shows("Beta.txt") }) {
		return is
	}
	x.limit = 40 * time.Second
	// It takes a moment until Explorer keeps the folder open, and the drive sees that.
	time.Sleep(3 * time.Second)

	order("select Alpha.txt")
	until("a file is selected", func(s screen) bool { return len(s.Selected) == 1 })
	put("Gamma.txt", "c")
	until("another file came", func(s screen) bool { return s.shows("Gamma.txt") && len(s.Selected) == 1 && len(s.Names) == 3 })
	put("새 폴더/안.txt", "c")
	remove("Beta.txt")
	until("a folder came and a file went", func(s screen) bool {
		return s.shows("새 폴더") && !s.shows("Beta.txt") && len(s.Selected) == 1 && len(s.Names) == 3
	})

	// Somebody writes a new name at this moment.
	order("edit Alpha.txt")
	if until("a name is being changed", func(s screen) bool { return strings.HasPrefix(s.Editing, "Alpha") }) {
		x.mu.Lock()
		x.behind = false
		x.mu.Unlock()
		// So long nothing happens.
		time.Sleep(20 * time.Second)
		x.mu.Lock()
		say("after a while of nothing, the name that is being changed is %q", x.now.Editing)
		x.mu.Unlock()
		put("Delta.txt", "d")
		if usual == nil || !usual.shows {
			// On the disk it is there within a second or two, or not before the name is written.
			x.limit, x.must = 15*time.Second, false
		}
		is.shows = until("a file came beside that", func(s screen) bool { return s.shows("Delta.txt") && strings.HasPrefix(s.Editing, "Alpha") })
		x.limit, x.must = 40*time.Second, true
		x.mu.Lock()
		if !strings.HasPrefix(x.now.Editing, "Alpha") && !x.behind && usual != nil {
			t.Errorf("a file came, and the name that is being changed is %q", x.now.Editing)
		}
		x.mu.Unlock()
	}
	for i := range 30 {
		put(fmt.Sprintf("Many %02d.txt", i), "d")
	}
	// If Windows does not do it on the disk, nobody can ask for it on the drive.
	x.limit, x.must = 90*time.Second, usual != nil && usual.many
	is.many = until("many came", func(s screen) bool { return s.shows("Many 03.txt") })
	x.limit, x.must = 40*time.Second, true
	x.mu.Lock()
	defer x.mu.Unlock()
	say("while many came, the name that was being changed is %q", x.now.Editing)
	if is.keeps = strings.HasPrefix(x.now.Editing, "Alpha"); !is.keeps && !x.behind && usual != nil && usual.keeps {
		t.Error("the name that was being changed is gone, and in a folder on the disk it stays")
	}
	return is
}
