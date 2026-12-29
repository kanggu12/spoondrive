package service

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// TestGuard has the rounds of a service go on for an hour, with pauses as on a slow computer, and then stand still.
func TestGuard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rounds, ended atomic.Int64
		over := make(chan struct{})
		go guard(&rounds, over, func() { ended.Add(1) })
		for i := range 100 {
			time.Sleep(time.Duration(2+i%4*14) * time.Second)
			rounds.Add(1)
		}
		if ended.Load() > 0 {
			t.Fatal("it ended a service that works")
		}
		time.Sleep(55 * time.Second)
		if ended.Load() != 1 {
			t.Errorf("a service that hangs ended %d times", ended.Load())
		}
		// One that goes down takes its time for the last files, and has no rounds any more.
		go guard(&rounds, over, func() { ended.Add(1) })
		time.Sleep(10 * time.Second)
		close(over)
		time.Sleep(time.Hour)
		if ended.Load() != 1 {
			t.Error("it ended a service that goes down")
		}
	})
}
