// Package system has what each system does in its own way: locks on files, and processes.
package system

import "errors"

// ErrLocked means that somebody else has the lock.
var ErrLocked = errors.New("somebody else has the lock")
