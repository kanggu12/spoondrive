package drive

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// errStopped is why a file waits that gets no answer while everything else does.
var errStopped = fmt.Errorf("%w to this file, and there is one to everything else. Something on the way may stop it, such as a proxy", ErrOffline)

const (
	// unanswered is for how long there was no answer to a file before somebody looks whether there is one to other questions.
	unanswered = 10 * time.Minute
	// lonely is how often in a row that has to be so. A connection can also break off in the middle of a file, and hold the next time.
	lonely = 3
	// rebound is how long after a try the server can seem to be back only because the next small question did get an answer.
	rebound = 2 * time.Minute
	// little is what a file may have at most to be tried more often than every ten minutes, while something stops it on the way. Nobody minds if that
	// was for nothing.
	little = 1 << 20
)

// unheard notes that there was no answer to a draft, and returns what to say of it. Mostly the network is away. If only this one gets no
// answer, a person has to hear of it, since nothing else looks wrong. mu is held.
func (o *outbox) unheard(d *draft, err error) error {
	if d.silent.IsZero() {
		d.silent = time.Now()
	}
	if d.alone >= lonely {
		d.stopped = time.Now()
		return errStopped
	}
	if d.missed = true; time.Since(d.silent) >= unanswered && !o.probing {
		o.probing = true
		go o.probe(parent(d.path))
	}
	return err
}

// answered forgets that there was no answer to a draft. mu is held.
func (d *draft) answered() { d.silent, d.alone, d.missed = time.Time{}, 0, false }

// probe asks for a folder right after a file got no answer, and counts how often the server has one for the folder only.
func (o *outbox) probe(folder string) {
	ctx, stop := context.WithTimeout(Unattended(context.Background()), time.Minute)
	defer stop()
	_, err := o.drive.remote.List(ctx, folder)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.probing = false
	for _, some := range o.in {
		for _, d := range some {
			if !d.missed || time.Since(d.silent) < unanswered {
				continue
			}
			if err != nil && !errors.Is(err, ErrNotFound) {
				// Nothing gets an answer. The time without a network does not count.
				d.answered()
				continue
			}
			d.missed = false
			if d.alone++; d.alone == lonely {
				// Each try can send all of a large file for nothing.
				d.why, d.stopped, d.next = errStopped, time.Now(), time.Now().Add(d.patience())
				o.tell("%s was not sent: %v", d.path, errStopped)
				o.trouble(Trouble{Path: d.path, Why: errStopped.Error()})
			}
		}
	}
	o.stir()
}

// patience is how long a draft waits that something on the way stops. What has only just begun can be over soon. mu is held.
func (d *draft) patience() time.Duration {
	d.mu.Lock()
	size := d.size
	d.mu.Unlock()
	if size > little {
		return stubborn
	}
	return min(max(latest, time.Since(d.silent)/10), stubborn)
}

// passes notes that a file has gone out. If that is the first one since there was no answer to some others, the way is free for all of them, and they
// do not wait for their next turn. If files went out all the time, only something in those others is in the way. mu is held.
func (o *outbox) passes() {
	for _, some := range o.in {
		for _, d := range some {
			if !d.silent.IsZero() && o.wentOut.Before(d.silent) {
				d.next = time.Time{}
			}
		}
	}
	o.wentOut = time.Now()
}

// echoes says whether a draft goes on waiting although the server is there again: it was only away for this one. mu is held.
func (d *draft) echoes() bool { return d.alone >= lonely && time.Since(d.stopped) < rebound }
