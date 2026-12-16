package adsb

import (
	"net/http"
	"testing"
	"time"
)

func said(left, reset string) http.Header {
	header := http.Header{}
	header.Set("X-RateLimit-Remaining", left)
	header.Set("X-RateLimit-Reset", reset)
	return header
}

// A whole day is played through, always watched or never: the cap must hold, and questions must
// still be left over for the evening.
func TestADayNeverCostsMoreThanTheBudget(t *testing.T) {
	const circles, start = 7, 20 * daySeconds
	for _, perDay := range []int{1, 500, 1000, 7200} {
		for _, watched := range []bool{true, false} {
			b, asked, evening := budget{perDay: perDay}, 0, 0
			last := [circles]float64{}
			for now, at := float64(start), 0; now < start+daySeconds; at = (at + 1) % circles {
				asked++
				if now > start+daySeconds*3/4 {
					evening++
				}
				b, last[at] = b.after(now, nil), now
				busy, idle := b.pauses(now, Pause, now-last[(at+1)%circles] > staleAfter.Seconds())
				if !watched {
					busy = idle
				}
				now += busy.Seconds()
			}
			if asked > perDay || (perDay >= 500 && evening < circles) {
				t.Errorf("%d a day, watched %v: %d asked, %d in the evening", perDay, watched, asked, evening)
			}
		}
	}
}

func TestTheFeedsOwnCountIsBelieved(t *testing.T) {
	b := budget{perDay: 500}.after(1000, said("10", "36000"))
	if even, spent := b.even(1000); even != time.Hour || spent {
		t.Errorf("ten left for ten hours: %v %v", even, spent)
	}
	b = b.after(1000, said("0", "600"))
	if busy, idle := b.pauses(1000, Pause, true); busy != 10*time.Minute || idle != busy {
		t.Errorf("nothing left for ten minutes: %v %v", busy, idle)
	}
}

func TestANewDayFillsTheBudget(t *testing.T) {
	b := budget{perDay: 2}.after(10, nil).after(20, nil)
	if pause, spent := b.even(20); !spent || pause != (daySeconds+1-20)*time.Second {
		t.Errorf("a spent budget: %v %v", pause, spent)
	}
	if _, spent := b.after(daySeconds+1, nil).even(daySeconds + 1); spent {
		t.Error("still spent the next day")
	}
}

func TestAVisitorGetsAQuickFirstRound(t *testing.T) {
	b := budget{perDay: 500}.after(daySeconds/2, nil) // noon, and hardly anything asked
	if busy, _ := b.pauses(daySeconds/2, Pause, true); busy != Pause {
		t.Errorf("a stale circle waits %v", busy)
	}
	if busy, _ := b.pauses(daySeconds/2, Pause, false); busy <= Pause {
		t.Errorf("a fresh circle waits only %v", busy)
	}
}

func TestRetryAfter(t *testing.T) {
	for text, want := range map[string]time.Duration{"": 0, "90": 90 * time.Second, "-5": 0, "soon": 0, "9999999": 24 * time.Hour} {
		if got := retryAfter(http.Header{"Retry-After": {text}}); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
