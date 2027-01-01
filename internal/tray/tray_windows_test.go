package tray

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
)

// TestPictures makes every icon in every size, without a window.
func TestPictures(t *testing.T) {
	for _, n := range []int{8, 16, 17, 20, 24, 32, 48, 64} {
		for m := Fine; m <= Off; m++ {
			for _, bar := range []bool{false, true} {
				h, err := picture(m, bar, n)
				if err != nil {
					t.Fatal(err)
				}
				_, _, _ = destroyIcon.Call(uintptr(h))
			}
		}
	}
}

// takePicture returns what the screen shows in a box, or what a window draws, also while something else is in front of it.
func takePicture(t *testing.T, w uintptr, at rect) *image.RGBA {
	t.Helper()
	getDC, releaseDC, printWindow := user.NewProc("GetDC"), user.NewProc("ReleaseDC"), user.NewProc("PrintWindow")
	screen, _, _ := getDC.Call(0)
	defer releaseDC.Call(0, screen)
	wide, high := at.right-at.left, at.bottom-at.top
	memory, _, _ := createDC.Call(screen)
	defer deleteDC.Call(memory)
	head := bitmapHeader{size: uint32(unsafe.Sizeof(bitmapHeader{})), width: wide, height: -high, planes: 1, bits: 32}
	var bits *byte
	bitmap, _, err := createPicture.Call(memory, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 {
		t.Fatal(err)
	}
	defer deleteObject.Call(bitmap)
	before, _, _ := selectObject.Call(memory, bitmap)
	const copies, all = 0xCC0020, 2
	if w != 0 {
		if ok, _, err := printWindow.Call(w, memory, all); ok == 0 {
			t.Fatal(err)
		}
	} else if ok, _, err := copyBits.Call(memory, 0, 0, uintptr(wide), uintptr(high), screen, uintptr(at.left), uintptr(at.top), copies); ok == 0 {
		t.Fatal(err)
	}
	_, _, _ = selectObject.Call(memory, before)
	one := image.NewRGBA(image.Rect(0, 0, int(wide), int(high)))
	from := unsafe.Slice(bits, len(one.Pix))
	for i := 0; i < len(from); i += 4 {
		one.Pix[i], one.Pix[i+1], one.Pix[i+2], one.Pix[i+3] = from[i+2], from[i+1], from[i], 255
	}
	return one
}

// save keeps a picture where SPOONDRIVE_TEST_PICTURES says.
func save(t *testing.T, name string, one image.Image) {
	t.Helper()
	f, err := os.Create(filepath.Join(os.Getenv("SPOONDRIVE_TEST_PICTURES"), name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(png.Encode(f, one), f.Close()); err != nil {
		t.Error(err)
	}
}

// promote takes the icon of this program out of those that the taskbar hides, as a person does who drags it. Windows knows it only after it was there once.
func promote(t *testing.T) {
	const at = `Control Panel\NotifyIconSettings`
	all, err := registry.OpenKey(registry.CURRENT_USER, at, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		t.Log(err)
		return
	}
	defer all.Close()
	names, _ := all.ReadSubKeyNames(-1)
	self, _ := os.Executable()
	for _, n := range names {
		k, err := registry.OpenKey(registry.CURRENT_USER, at+`\`+n, registry.QUERY_VALUE|registry.SET_VALUE)
		if err != nil {
			continue
		}
		if of, _, err := k.GetStringValue("ExecutablePath"); err == nil && strings.EqualFold(filepath.Base(of), filepath.Base(self)) {
			t.Log("out of the hidden ones: ", k.SetDWordValue("IsPromoted", 1))
		}
		k.Close()
	}
}

// TestTheWindow shows the icon and its window with all that can be going on, and presses the buttons. It leaves pictures of them where
// SPOONDRIVE_TEST_PICTURES says.
func TestTheWindow(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" || os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this opens a window and changes the colours of Windows")
	}
	good := []service.Account{{Host: "https://contoso.sharepoint.com", State: service.Good}}
	libraries := func(changes ...drive.Change) service.Status {
		return service.Status{Folder: `S:\`, Accounts: good, Libraries: []service.Library{{Name: "Finance/Documents", Changes: changes}, {Name: "Design/Assets"}, {Name: "Operations/Handbook"}}}
	}
	out := libraries(drive.Change{Path: "May/Q2 forecast and headcount plan for the board.xlsx", State: drive.Waiting, Open: true})
	out.Accounts = []service.Account{{Host: "https://contoso.sharepoint.com", State: service.SignedOut}}
	states := []struct {
		name string
		st   service.Status
		err  error
	}{
		{"fine", libraries(), nil},
		{"sending", libraries(drive.Change{Path: "May/Launch film, final cut.mp4", State: drive.Sending, Size: 1000, Sent: 430}, drive.Change{Path: "Budget 2027.xlsx", State: drive.Waiting, Open: true},
			drive.Change{Path: "a/Notes.txt", State: drive.Waiting}, drive.Change{Path: "b/Offer.docx", State: drive.Waiting}, drive.Change{Path: "c/Photo 1.jpg", State: drive.Waiting},
			drive.Change{Path: "c/Photo 2.jpg", State: drive.Waiting}, drive.Change{Path: "c/Photo 3.jpg", State: drive.Waiting}), nil},
		{"refused", libraries(drive.Change{Path: "May/Contract.docx", State: drive.Refused, Why: "somebody has it checked out on SharePoint, and it goes there when they check it in"}), nil},
		{"signed-out", out, nil},
		{"stopped", service.Status{}, errors.New("nobody answers")},
	}
	var mu sync.Mutex
	now := states[0]
	var did []string
	o := Options{Version: "0.16.0",
		Status: func() (service.Status, error) { mu.Lock(); defer mu.Unlock(); return now.st, now.err },
		Wanted: func() bool { return true },
		Do: func(words ...string) error {
			mu.Lock()
			defer mu.Unlock()
			did = append(did, strings.Join(words, " "))
			return errors.New("spoondrive: nobody is there")
		},
		Open: func(folder string) error { mu.Lock(); defer mu.Unlock(); did = append(did, "open "+folder); return nil }}
	pictures := os.Getenv("SPOONDRIVE_TEST_PICTURES")
	windowRect := user.NewProc("GetWindowRect")
	visible := user.NewProc("IsWindowVisible")
	for _, c := range []struct {
		name  string
		light uint32
		scale int32
	}{{"dark", 0, 96}, {"light", 1, 96}, {"dark-150", 0, 144}} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(k.SetDWordValue("AppsUseLightTheme", c.light), k.SetDWordValue("SystemUsesLightTheme", c.light), k.Close()); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		now, scale = states[0], c.scale
		mu.Unlock()
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- Run(ctx, o) }()
		until := func(what string, is func() bool) {
			t.Helper()
			for began := time.Now(); !is(); time.Sleep(100 * time.Millisecond) {
				if time.Since(began) > 30*time.Second {
					t.Fatalf("%s, %s: not so after 30 seconds", c.name, what)
				}
			}
		}
		until("the window is made", Here)
		w := find()
		if pictures != "" {
			time.Sleep(3 * time.Second)
			promote(t)
		}
		// A second one goes away by itself.
		if err := Run(ctx, o); !errors.Is(err, ErrThere) {
			t.Errorf("a second icon: %v", err)
		}
		seen := func() bool { is, _, _ := visible.Call(w); return is != 0 }
		for _, s := range states {
			mu.Lock()
			now = s
			mu.Unlock()
			_, _, _ = post.Call(w, fromIcon, 0, wmUser)
			until(s.name+" opens", seen)
			// The drive counts as stopped only after a while.
			wait := 2500 * time.Millisecond
			if s.err != nil {
				wait += stopped
			}
			time.Sleep(wait)
			var at rect
			_, _, _ = windowRect.Call(w, uintptr(unsafe.Pointer(&at)))
			if high := at.bottom - at.top; high < 120*c.scale/96 || high > 420*c.scale/96 || at.right-at.left != width*c.scale/96 {
				t.Errorf("%s %s: the window is at %+v", c.name, s.name, at)
			}
			if pictures != "" {
				save(t, c.name+"-"+s.name, takePicture(t, w, at))
				save(t, "bar-"+c.name+"-"+s.name, takePicture(t, 0, rect{at.right - 440, at.bottom + 2, at.right + 12, at.bottom + 60}))
			}
			// A second press closes it.
			_, _, _ = post.Call(w, fromIcon, 0, wmUser)
			until(s.name+" closes", func() bool { return !seen() })
			time.Sleep(400 * time.Millisecond)
		}
		// The buttons. What went wrong stands in the window after that.
		_, _, _ = post.Call(w, fromIcon, 0, wmUser)
		until("it opens", seen)
		time.Sleep(1500 * time.Millisecond)
		for _, id := range []uintptr{actButton, downButton, openButton} {
			_, _, _ = post.Call(w, wmCommand, id, 0)
			time.Sleep(1500 * time.Millisecond)
		}
		until("opening the folder closes it", func() bool { return !seen() })
		mu.Lock()
		if want := []string{"up", "down", `open S:\`}; !slices.Equal(did, want) {
			t.Errorf("%s: %q", c.name, did)
		}
		did = nil
		mu.Unlock()
		if c.scale == 96 {
			stop()
		} else {
			// It ends also when nobody wants it, which another program says to its window.
			_, _, _ = post.Call(w, wmClose, 0, 0)
		}
		select {
		case err := <-ended:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("it does not end")
		}
		stop()
	}
}
