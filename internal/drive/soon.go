package drive

import (
	"context"
	"errors"
	"time"
)

const (
	// away is how long a question waits for a server that does not answer. A request was repeated already before
	// this begins.
	away = 5 * time.Second
	// signing is how long it waits for a sign-in that has ended. One without a window takes some seconds.
	signing = 20 * time.Second
)

// inTime returns a context for somebody who asks what is in a file. A program in the middle of a file waits for two
// minutes when the server is away, as an error would end it. Somebody who asks can ask again, and wants to hear
// what is wrong. why turns the error of what was done with the context into that, and has to be called.
//
// It looks at the requests for this file only. What fails elsewhere says nothing about one that is on its way.
func (d *Drive) inTime(ctx context.Context, file string) (soon context.Context, why func(error) error) {
	soon, stop := context.WithCancelCause(ctx)
	why = func(err error) error {
		if cause := context.Cause(soon); cause != nil && ctx.Err() == nil && errors.Is(err, context.Canceled) {
			err = cause
		}
		stop(nil)
		return err
	}
	remote, is := d.remote.(interface{ Trouble(file string) error })
	if !is {
		return soon, why
	}
	go func() {
		look := time.NewTicker(200 * time.Millisecond)
		defer look.Stop()
		var since time.Time
		for {
			select {
			case <-soon.Done():
				return
			case <-look.C:
			}
			err := remote.Trouble(file)
			switch {
			case err == nil:
				since = time.Time{}
			case since.IsZero():
				since = time.Now()
			case time.Since(since) >= signing, time.Since(since) >= away && !errors.Is(err, ErrSignedOut):
				stop(err)
				return
			}
		}
	}()
	return soon, why
}
