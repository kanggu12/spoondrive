package drive

import (
	"testing"
	"time"
)

// TestStockRenamedFolderAndANewOneInItsPlace has somebody else give a whole folder in a kept one another name, and begin a new one with the same files
// under the old name, between two rounds. The files in the folder that went keep their tags. Once the drive says that all is here, all of them have to
// open without a connection.
func TestStockRenamedFolderAndANewOneInItsPlace(t *testing.T) {
	for _, after := range []time.Duration{time.Second, 11 * time.Minute, 50 * time.Minute, 2 * time.Hour} {
		t.Run(after.String(), func(t *testing.T) {
			keepingIn(t, func(k *keeping) {
				names := []string{"Budget.xlsx", "Plan.txt", "Notes.txt"}
				for _, n := range names {
					k.put("Work/Current/"+n, 1000)
				}
				time.Sleep(time.Minute)
				k.open(Stocked{Path: "Work"})
				k.until(Here, time.Minute)
				time.Sleep(3 * time.Minute)
				k.rename("Work/Current", "Work/December")
				for _, n := range names {
					k.put("Work/Current/"+n, 2000)
				}
				time.Sleep(11 * time.Minute)
				if is := k.until(Here, 20*time.Minute); is.Files != 2*len(names) || is.FilesHere != is.Files {
					k.Errorf("%+v", is)
				}
				time.Sleep(after)
				k.Logf("%+v", k.d.Stocks()[0])
				k.broken(ErrOffline)
				for _, in := range []string{"Current", "December"} {
					for _, n := range names {
						if err := k.whole("Work/" + in + "/" + n); err != nil {
							k.Errorf("%v after it said that all is here, Work/%s/%s does not open without a connection: %v", after, in, n, err)
						}
					}
				}
				k.d.Close()
				time.Sleep(time.Minute)
			})
		})
	}
}

// TestStockRenamedAndChangedAgain has somebody else keep the old plan under another name, put a new one in its place, and then change the old one too. The
// connection ends when only the new plan has come. The old one has to open as it was before.
func TestStockRenamedAndChangedAgain(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/A plan.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		time.Sleep(3 * time.Minute)
		k.mu.Lock()
		k.bad["Work/A plan.txt"] = ErrDenied
		k.mu.Unlock()
		k.rename("Work/A plan.txt", "Work/B plan.txt")
		k.put("Work/A plan.txt", 2000)
		time.Sleep(11 * time.Minute)
		k.Logf("%+v", k.d.Stocks()[0])
		k.mu.Lock()
		delete(k.bad, "Work/A plan.txt")
		k.bad["Work/B plan.txt"] = ErrDenied
		k.mu.Unlock()
		k.put("Work/B plan.txt", 1500)
		time.Sleep(11 * time.Minute)
		k.Logf("%+v", k.d.Stocks()[0])
		k.broken(ErrOffline)
		if err := k.whole("Work/A plan.txt"); err != nil {
			k.Errorf("the new plan: %v", err)
		}
		// The first one to open it can still get what the folder had while there was a connection.
		time.Sleep(time.Minute)
		f, err := k.d.Open(k.Context(), "Work/B plan.txt")
		if err != nil {
			k.Errorf("the old plan: %v", err)
		} else {
			buf := make([]byte, 2000)
			if n, err := f.ReadAt(k.Context(), buf, 0); n != 1000 {
				k.Errorf("the old plan: %d bytes, %v", n, err)
			}
			f.Done()
		}
		k.d.Close()
		time.Sleep(5 * time.Minute)
	})
}
