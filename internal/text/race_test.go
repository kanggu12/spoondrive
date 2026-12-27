//go:build race

package text

// raced is whether the race detector is on. It makes this package ten times as slow, and there is one thread in it.
const raced = true
