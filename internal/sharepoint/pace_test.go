package sharepoint

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// TestAmple has somebody who downloads what nobody waits for, and asks before each request whether there is room. Half of what may go out at once is
// left for people all the time, and the whole of it comes back after a while.
func TestAmple(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Server{pace: newPace()}
		files := &Files{server: c}
		began, sent := time.Now(), 0
		for time.Since(began) < 10*time.Minute {
			if !files.Ample() {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			if err := c.turn(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			sent++
		}
		// The first half goes at once, and then as many as come back.
		if most := burst/2 + 600*steady + 2; sent < most-10 || sent > most {
			t.Errorf("%d went out in 10 minutes", sent)
		}
		for range burst/2 - 2 {
			at := time.Now()
			if err := c.turn(t.Context(), false); err != nil || time.Since(at) > 0 {
				t.Fatalf("a person waits for %v, %v", time.Since(at), err)
			}
		}
		// After a pause that the server asked for, it takes longer.
		c.pace.rest(time.Now().Add(time.Minute))
		if files.Ample() {
			t.Error("there is room in a pause")
		}
		time.Sleep(time.Hour)
		if !files.Ample() {
			t.Error("there is no room after an hour of rest")
		}
	})
}

// TestSeveralDrives has one person with several drives that read as much as they may, for two hours. The server counts all of them
// together, and asks for a pause as soon as they go over the limit. Nobody tells one drive of the others.
func TestSeveralDrives(t *testing.T) {
	for drives, pauses := range map[int]int{1: 0, 2: 4, 3: 24, 4: 40} {
		t.Run(strconv.Itoa(drives), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const long = 2 * time.Hour
				ctx, stop := context.WithTimeout(t.Context(), long)
				defer stop()
				// What the server knows: the requests of the last 5 minutes. Those that it refuses count, too.
				var mu sync.Mutex
				var sent []time.Time
				asked, read := 0, 0
				refuses := func() bool {
					mu.Lock()
					defer mu.Unlock()
					now := time.Now()
					for len(sent) > 0 && now.Sub(sent[0]) > within {
						sent = sent[1:]
					}
					if sent = append(sent, now); len(sent) <= allowed {
						read++
						return false
					}
					return true
				}
				var longest time.Duration
				var all sync.WaitGroup
				for n := range drives {
					c := &Server{pace: newPace()}
					one := func(file bool) bool {
						if err := c.turn(ctx, file); errors.Is(err, drive.ErrOffline) {
							// The program that reads gets an error in a long pause, and somebody tries again.
							return sleep(ctx, time.Second) == nil
						} else if err != nil {
							return false
						}
						time.Sleep(150 * time.Millisecond)
						if refuses() {
							mu.Lock()
							if c.Resting() == 0 {
								asked++
							}
							mu.Unlock()
							c.beQuiet("110", 0)
						}
						return true
					}
					for range 5 {
						all.Go(func() {
							for one(true) {
							}
						})
					}
					if n > 0 {
						continue
					}
					// And somebody who opens a folder now and then.
					all.Go(func() {
						for sleep(ctx, 17*time.Second) == nil {
							if c.Resting() > 0 {
								continue
							}
							began := time.Now()
							if one(false) && c.Resting() == 0 {
								longest = max(longest, time.Since(began))
							}
						}
					})
				}
				all.Wait()
				t.Logf("%d drives: %d pauses, %d requests answered, and a folder waited for %v at most", drives, asked, read, longest)
				if asked > pauses {
					t.Errorf("%d drives were asked for %d pauses", drives, asked)
				}
				// 3,000 in 5 minutes would be 72,000.
				if least := 40_000; drives > 1 && read < least {
					t.Errorf("%d drives got only %d answers", drives, read)
				}
				if longest > 3*time.Second {
					t.Errorf("a folder waited for %v", longest)
				}
			})
		})
	}
}

// wanted is for a request that somebody waits for.
func wanted() bool { return false }

// spent is as when many requests went out a moment ago. Each one after that waits for its turn.
func spent() *pace { return &pace{at: time.Now(), share: 1, most: burst, each: steady} }

// TestWhoGoesFirst has uploads go out without an end, and somebody who opens a file now and then. That one does not wait behind them, and
// no more requests go out because of it.
func TestWhoGoesFirst(t *testing.T) {
	longest, sent := map[bool]time.Duration{}, map[bool]int{}
	for _, yields := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			p := spent()
			ctx, stop := context.WithCancel(t.Context())
			var uploads sync.WaitGroup
			for range 4 {
				uploads.Go(func() {
					for p.turn(ctx, true, func() bool { return yields }) == nil {
						time.Sleep(100 * time.Millisecond)
					}
				})
			}
			start := time.Now()
			for time.Since(start) < 280*time.Second {
				time.Sleep(7 * time.Second)
				began := time.Now()
				if err := p.turn(ctx, true, wanted); err != nil {
					t.Fatal(err)
				}
				longest[yields] = max(longest[yields], time.Since(began))
			}
			// Both for the same time.
			time.Sleep(time.Until(start.Add(290 * time.Second)))
			sent[yields] = p.lately()
			stop()
			uploads.Wait()
		})
	}
	t.Logf("a file waited for %v at most, and for %v before; %d requests, and %d before", longest[true], longest[false], sent[true], sent[false])
	if longest[true] > 600*time.Millisecond || longest[true] > longest[false]/2 {
		t.Errorf("a file waited for %v, and for %v before", longest[true], longest[false])
	}
	if d := sent[true] - sent[false]; d > 3 || d < -3 {
		t.Errorf("%d requests went out, and %d before", sent[true], sent[false])
	}
}

// TestUploadsGoOnBehindOthers has programs ask without an end. An upload lets some of them go first, and still gets its turn.
func TestUploadsGoOnBehindOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := spent()
		ctx, stop := context.WithCancel(t.Context())
		var others sync.WaitGroup
		for range 5 {
			others.Go(func() {
				for p.turn(ctx, false, wanted) == nil {
				}
			})
		}
		uploads, longest := 0, time.Duration(0)
		for began := time.Now(); time.Since(began) < 5*time.Minute; uploads++ {
			asked := time.Now()
			if err := p.turn(ctx, true, func() bool { return true }); err != nil {
				t.Fatal(err)
			}
			longest = max(longest, time.Since(asked))
		}
		t.Logf("%d uploads, and one waited for %v", uploads, longest)
		if uploads < 100 || longest > 5*time.Second {
			t.Errorf("%d uploads, and one waited for %v", uploads, longest)
		}
		stop()
		others.Wait()
	})
}

// TestSomeGiveUpTheirTurn has requests of both kinds end while they wait, also when they have just changed places. All others get their turn,
// in no more time than they need.
func TestSomeGiveUpTheirTurn(t *testing.T) {
	for seed := range uint64(200) {
		synctest.Test(t, func(t *testing.T) {
			r, p := rand.New(rand.NewPCG(seed, 1)), spent()
			began := time.Now()
			var all sync.WaitGroup
			var went atomic.Int64
			for range 60 {
				// What is random is chosen here, since r is for one at a time.
				starts, ends := time.Duration(r.IntN(5000))*time.Millisecond, time.Duration(r.IntN(9000))*time.Millisecond
				file, first, later := r.IntN(2) == 0, r.IntN(2) == 0, r.IntN(2) == 0
				gives := r.IntN(3) == 0
				all.Go(func() {
					time.Sleep(starts)
					ctx, stop := context.WithCancel(t.Context())
					defer stop()
					if gives {
						time.AfterFunc(ends, stop)
					}
					var asked atomic.Bool
					asked.Store(first)
					// Somebody may begin to wait for it on the way.
					time.AfterFunc(ends/2, func() { asked.Store(later) })
					if err := p.turn(ctx, file, func() bool { return !asked.Load() }); err == nil {
						went.Add(1)
					} else if !gives {
						t.Error(err)
					}
				})
			}
			all.Wait()
			if took := time.Since(began); went.Load() < 20 || took > 40*time.Second {
				t.Errorf("seed %d: %d went out in %v", seed, went.Load(), took)
			}
			if n := len(p.line); n > 0 {
				t.Errorf("seed %d: %d still wait", seed, n)
			}
			time.Sleep(time.Minute)
		})
	}
}

// TestAPauseIsNoRest looks at what goes out after a pause.
func TestAPauseIsNoRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Server{pace: newPace()}
		c.beQuiet("100", 0)
		// Six at the same time get the same answer, and that is one pause.
		for range 5 {
			c.beQuiet("100", 0)
		}
		if _, most := c.Requests(); most != 1200 {
			t.Errorf("%d in 5 minutes", most)
		}
		began := time.Now()
		n := 0
		for time.Since(began) < 160*time.Second {
			if err := c.turn(t.Context(), true); errors.Is(err, drive.ErrOffline) {
				time.Sleep(time.Second)
			} else if err != nil {
				t.Fatal(err)
			} else {
				n++
			}
		}
		// 2 a second for the minute after the pause.
		if n < 100 || n > 130 {
			t.Errorf("%d requests for files within a minute after the pause", n)
		}
		time.Sleep(3 * time.Hour)
		if _, most := c.Requests(); most != 2400 {
			t.Errorf("%d in 5 minutes, long after", most)
		}
		// The server has trouble of its own.
		c.beQuiet("", 0)
		if _, most := c.Requests(); most != 2400 {
			t.Errorf("%d in 5 minutes, after an answer that names no time", most)
		}
	})
}

// TestAPauseOutlivesTheProgram starts again during a pause, and also with a clock that was set back.
func TestAPauseOutlivesTheProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Server{pace: newPace()}
		c.beQuiet("100", 0)
		time.Sleep(40 * time.Second)
		a := c.Allowance()
		next := &Server{pace: newPace()}
		next.Resume(a)
		if rest := next.Resting(); rest < 59*time.Second || rest > 61*time.Second {
			t.Errorf("it rests for %v", rest)
		}
		if _, most := next.Requests(); most != 1200 {
			t.Errorf("%d in 5 minutes", most)
		}
		a.Until = a.Until.Add(24 * time.Hour)
		next = &Server{pace: newPace()}
		if next.Resume(a); next.Resting() > longestPause {
			t.Errorf("it rests for %v", next.Resting())
		}
		// After the pause, and from a version that knew nothing of all this.
		time.Sleep(time.Hour)
		for _, a := range []Allowance{c.Allowance(), {Left: 5, At: time.Now().Add(-time.Hour)}} {
			next = &Server{pace: newPace()}
			if next.Resume(a); next.Resting() != 0 || next.Allowance().Left < 600 {
				t.Errorf("%v: %v, %+v", a, next.Resting(), next.Allowance())
			}
		}
	})
}

// TestADamagedShare takes over what no program has written. It goes on with the least share, and does not stand still.
func TestADamagedShare(t *testing.T) {
	for _, share := range []float64{1e-9, -3, 0, 7} {
		c := &Server{pace: newPace()}
		c.Resume(Allowance{Left: 100, At: time.Now(), Share: share})
		if _, most := c.Requests(); most < least*2400 || most > 2400 {
			t.Errorf("with a share of %v there are %d requests in 5 minutes", share, most)
		}
	}
}

// TestTheMomentsStay sends the same requests twice, once with some that let others go first, and once without. They come at random moments, whoever
// goes first. As many go out, at the same moments, and none waits for much longer than the others.
func TestTheMomentsStay(t *testing.T) {
	for seed := range uint64(100) {
		var times [2][]time.Duration
		var late [2]time.Duration
		for i, polite := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				r := rand.New(rand.NewPCG(seed, 1))
				p := &pace{at: time.Now(), share: []float64{0.25, 1}[r.IntN(2)], most: burst, each: steady}
				p.left = float64(r.IntN(250) - 20)
				began := time.Now()
				var mu sync.Mutex
				var all sync.WaitGroup
				for range 60 {
					comes, file, behind := time.Duration(r.IntN(15000))*time.Millisecond, r.IntN(3) > 0, r.IntN(2) == 0
					all.Go(func() {
						time.Sleep(comes)
						if err := p.turn(context.Background(), file, func() bool { return polite && behind }); err != nil {
							t.Error(err)
						}
						mu.Lock()
						defer mu.Unlock()
						times[i] = append(times[i], time.Since(began).Round(time.Millisecond))
						late[i] = max(late[i], time.Since(began)-comes)
					})
				}
				all.Wait()
				if len(p.line) > 0 {
					t.Errorf("seed %d: %d still wait", seed, len(p.line))
				}
			})
		}
		slices.Sort(times[0])
		slices.Sort(times[1])
		if !slices.Equal(times[0], times[1]) {
			t.Errorf("seed %d: other moments\n%v\n%v", seed, times[0], times[1])
		}
		if late[1] > 2*late[0]+30*time.Second {
			t.Errorf("seed %d: the longest wait is %v, and %v without", seed, late[1], late[0])
		}
	}
}
