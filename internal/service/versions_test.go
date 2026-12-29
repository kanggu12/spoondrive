package service

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestStatusWhileFilesConflict has the engine note a conflict with its lock held, while the status asks the engine about another one.
func TestStatusWhileFilesConflict(t *testing.T) {
	p := openPairs(filepath.Join(t.TempDir(), "conflicts"))
	now := time.Now()
	p.add(pair{"x", "Plan.docx", "Plan (conflict 1).docx", now})
	p.add(pair{"x", "Gone.docx", "Gone (conflict 1).docx", now})
	var engine sync.Mutex
	var all []pair
	done := make(chan struct{})
	go func() {
		defer close(done)
		all = p.still(now, func(one pair) bool {
			held := make(chan struct{})
			go func() {
				engine.Lock()
				defer engine.Unlock()
				close(held)
				p.add(pair{"x", "New.docx", "New (conflict 1).docx", now})
			}()
			<-held
			engine.Lock()
			defer engine.Unlock()
			return one.Path != "Gone.docx"
		})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("they wait for each other")
	}
	if len(all) != 1 || all[0].Path != "Plan.docx" {
		t.Errorf("%+v", all)
	}
	// What came meanwhile is in the next answer.
	if all = p.still(now, func(pair) bool { return true }); len(all) != 3 {
		t.Errorf("%+v", all)
	}
	// It is written down behind the callers.
	p.writes.Lock()
	defer p.writes.Unlock()
}
