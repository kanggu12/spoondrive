package service

import (
	"os"
	"runtime"
	"sync/atomic"
	"time"
)

// patience is for how many seconds the rounds of the service may stand still before it ends. It is less than what systemd and the keeper
// of Windows give it, so that the log says why.
const patience = 50

// guard calls end when the count of rounds has stood still for that long. The rounds take every lock that programs wait for, and one that
// is never given back would leave them all waiting for ever, with a service that looks well from outside. It counts seconds in which this
// program ran, and so those in which the computer slept are none.
func guard(rounds *atomic.Int64, over <-chan struct{}, end func()) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for last, still := rounds.Load(), 0; still < patience; {
		select {
		case <-over:
			return
		case <-tick.C:
		}
		if now := rounds.Load(); now != last {
			last, still = now, 0
			continue
		}
		still++
	}
	end()
}

// give ends a service that hangs. Whatever keeps it up starts a new one, which goes on with what is on the disk.
func (s *service) give() {
	// The log can be on the disk that keeps everybody waiting, and then what follows takes for ever too.
	time.AfterFunc(5*time.Second, func() { os.Exit(1) })
	s.log.Say("The drive hangs, and ends. What is not on SharePoint yet goes there after the next start")
	// Where everybody waits is what somebody needs who looks for the reason. It goes to the journal of systemd, or to a container's.
	where := make([]byte, 256<<10)
	_, _ = os.Stderr.Write(where[:runtime.Stack(where, true)])
	os.Exit(1)
}
