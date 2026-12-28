package mount

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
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

// TestExplorer has a real window of Explorer open while somebody else changes the folder on the server. Nobody touches the window.
func TestExplorer(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	// The first one shows what Windows does by itself.
	var usual *habits
	t.Run("on the disk", func(t *testing.T) {
		at := filepath.Join(t.TempDir(), "Plans")
		if err := os.Mkdir(at, 0o700); err != nil {
			t.Fatal(err)
		}
		put := func(name, data string) {
			to := filepath.Join(at, filepath.FromSlash(name))
			if err := errors.Join(os.MkdirAll(filepath.Dir(to), 0o700), os.WriteFile(to, []byte(data), 0o600)); err != nil {
				t.Error(err)
			}
		}
		usual = inExplorer(t, at, nil, put, func(name string) { _ = os.Remove(filepath.Join(at, name)) })
	})
	t.Run("on the drive", func(t *testing.T) {
		d, _ := newCleaner(t)
		d.fake.Remove(docs + "/Plans/Old.txt")
		put := func(name, data string) {
			d.fake.Put(docs+"/Plans/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
		}
		inExplorer(t, d.folder, usual, put, func(name string) { d.fake.Remove(docs + "/Plans/" + name) })
	})
}

// habits are what Explorer does by itself while somebody writes a new name in its window. The one of Windows 11 shows nothing new until
// that is over, and gives up on the name when a lot comes. That can take it most of a minute, and many is whether it did.
type habits struct {
	shows, keeps, many bool
}

// inExplorer looks at a folder in a window while others change what is in there. usual is how that goes in a folder on the disk, and
// nil for that one.
func inExplorer(t *testing.T, at string, usual *habits, put func(name, data string), remove func(name string)) (is *habits) {
	is = &habits{}
	put("Alpha.txt", "a")
	put("Beta.txt", "b")

	tmp := t.TempDir()
	script, orders := filepath.Join(tmp, "eyes.ps1"), filepath.Join(tmp, "orders")
	if err := os.WriteFile(script, []byte(eyes), 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, orders)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	say := teller(t)
	began := time.Now()
	var mu sync.Mutex
	var now screen
	// behind is whether another window has come to the front since a name is being changed. Windows ends that by itself then, and on a
	// computer of GitHub the one of the tests does so now and then.
	behind := false
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			var s screen
			if text, is := strings.CutPrefix(lines.Text(), "EDIT "); is {
				say("%5.1f s  %s", time.Since(began).Seconds(), text)
				if _, front, is := strings.Cut(text, "', in front "); is && strings.HasPrefix(text, "box ") {
					mu.Lock()
					behind = behind || front != "CabinetWClass"
					mu.Unlock()
				}
			}
			if text, is := strings.CutPrefix(lines.Text(), "EYES "); is && json.Unmarshal([]byte(text), &s) == nil {
				say("%5.1f s  %s", time.Since(began).Seconds(), text)
				mu.Lock()
				now = s
				mu.Unlock()
			}
		}
	}()
	// until waits for the window to show something.
	limit, must := 40*time.Second, true
	until := func(what string, is func(s screen) bool) bool {
		t.Helper()
		since := time.Now()
		for time.Since(since) < limit {
			mu.Lock()
			s := now
			mu.Unlock()
			if is(s) {
				say("%s: after %.1f s", what, time.Since(since).Seconds())
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if must {
			t.Errorf("%s: not after %v, and the window shows %+v", what, limit, now)
		} else {
			say("%s: not after %v, and the window shows %+v", what, limit, now)
		}
		return false
	}
	order := func(what string) {
		t.Helper()
		if err := os.WriteFile(orders+".new", []byte(what), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(orders+".new", orders); err != nil {
			t.Fatal(err)
		}
	}
	// Explorer leaves the ends of names out that it knows.
	shows := func(s screen, name string) bool {
		return slices.ContainsFunc(s.Names, func(n string) bool { return n == name || n+".txt" == name })
	}
	_ = exec.Command("explorer.exe", at).Start()
	// Windows takes a window along to the next drive with this letter.
	defer func() {
		order("close window")
		until("the window is gone", func(s screen) bool { return s.Title == "" })
	}()
	if !until("the window is there", func(s screen) bool { return shows(s, "Alpha.txt") && shows(s, "Beta.txt") }) {
		return is
	}
	// It takes a moment until Explorer keeps the folder open, and the drive sees that.
	time.Sleep(3 * time.Second)

	order("select Alpha.txt")
	until("a file is selected", func(s screen) bool { return len(s.Selected) == 1 })
	put("Gamma.txt", "c")
	until("another file came", func(s screen) bool { return shows(s, "Gamma.txt") && len(s.Selected) == 1 && len(s.Names) == 3 })
	put("새 폴더/안.txt", "c")
	remove("Beta.txt")
	until("a folder came and a file went", func(s screen) bool {
		return shows(s, "새 폴더") && !shows(s, "Beta.txt") && len(s.Selected) == 1 && len(s.Names) == 3
	})

	// Somebody writes a new name at this moment.
	order("edit Alpha.txt")
	if until("a name is being changed", func(s screen) bool { return strings.HasPrefix(s.Editing, "Alpha") }) {
		mu.Lock()
		behind = false
		mu.Unlock()
		// So long nothing happens.
		time.Sleep(20 * time.Second)
		mu.Lock()
		say("after a while of nothing, the name that is being changed is %q", now.Editing)
		mu.Unlock()
		put("Delta.txt", "d")
		if usual == nil || !usual.shows {
			// On the disk it is there within a second or two, or not before the name is written.
			limit, must = 15*time.Second, false
		}
		is.shows = until("a file came beside that", func(s screen) bool { return shows(s, "Delta.txt") && strings.HasPrefix(s.Editing, "Alpha") })
		limit, must = 40*time.Second, true
		mu.Lock()
		if !strings.HasPrefix(now.Editing, "Alpha") && !behind && usual != nil {
			t.Errorf("a file came, and the name that is being changed is %q", now.Editing)
		}
		mu.Unlock()
	}
	for i := range 30 {
		put(fmt.Sprintf("Many %02d.txt", i), "d")
	}
	// If Windows does not do it on the disk, nobody can ask for it on the drive.
	limit, must = 90*time.Second, usual != nil && usual.many
	is.many = until("many came", func(s screen) bool { return shows(s, "Many 03.txt") })
	limit, must = 40*time.Second, true
	mu.Lock()
	defer mu.Unlock()
	say("while many came, the name that was being changed is %q", now.Editing)
	if is.keeps = strings.HasPrefix(now.Editing, "Alpha"); !is.keeps && !behind && usual != nil && usual.keeps {
		t.Error("the name that was being changed is gone, and in a folder on the disk it stays")
	}
	return is
}
