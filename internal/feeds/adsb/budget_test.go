package adsb

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

const someDay = 20 * daySeconds

func said(left, reset int) http.Header {
	header := http.Header{}
	header.Set("X-RateLimit-Remaining", strconv.Itoa(left))
	header.Set("X-RateLimit-Reset", strconv.Itoa(reset))
	return header
}

// playDay asks through a whole day, always watched or never. It answers how many questions were
// asked and the longest a circle went unasked between 07 and 22 in Swedish winter time.
func playDay(perDay int, watched bool) (asked int, oldest time.Duration) {
	const circles, from, to = 7, someDay + 6*hourSeconds, someDay + 21*hourSeconds
	b, last := budget{perDay: perDay}, [circles]float64{}
	for now, at := float64(someDay), 0; now < someDay+daySeconds; at = (at + 1) % circles {
		if last[at] >= from && now <= to {
			oldest = max(oldest, toDuration(now-last[at]))
		}
		asked++
		b, last[at] = b.after(now, nil), now
		busy, idle := b.pauses(now, Pause, now-last[(at+1)%circles] > staleAfter.Seconds())
		if watched {
			now += busy.Seconds()
		} else {
			now += idle.Seconds()
		}
	}
	return asked, oldest
}

func TestADayKeepsToTheBudgetAndTheDaytimeStaysFresh(t *testing.T) {
	for _, perDay := range []int{1, 500, 1000, 7200} {
		for _, watched := range []bool{true, false} {
			asked, oldest := playDay(perDay, watched)
			t.Logf("%d a day, watched %v: %d asked, oldest daytime circle %v", perDay, watched, asked, oldest.Round(time.Second))
			if asked > perDay {
				t.Errorf("%d a day, watched %v: %d asked", perDay, watched, asked)
			}
			if perDay >= DefaultPerDay && (oldest == 0 || oldest > time.Hour) {
				t.Errorf("%d a day, watched %v: a circle was %v old in the daytime", perDay, watched, oldest)
			}
		}
	}
}

func TestTheFeedsOwnCountIsBelieved(t *testing.T) {
	noon := float64(someDay + daySeconds/2)
	restarted := budget{perDay: 500}.after(noon, said(10, daySeconds/2))
	if restarted.asked != 490 || restarted.spent() || restarted.ahead(noon) {
		t.Errorf("ten left at noon: %+v", restarted)
	}
	if out := (budget{perDay: 500}).after(noon, said(0, daySeconds/2)); !out.spent() || out.untilMore(noon) != (daySeconds/2+1)*time.Second {
		t.Errorf("nothing left at noon: %v", out.untilMore(noon))
	}
	short := budget{perDay: 500}.after(noon, said(0, 600)) // a shorter window than the day
	if busy, idle := short.pauses(noon, Pause, true); busy != 10*time.Minute || idle != busy {
		t.Errorf("nothing left for ten minutes: %v %v", busy, idle)
	}
}

func TestANewDayFillsTheBudget(t *testing.T) {
	b := budget{perDay: 2}.after(someDay+10, nil).after(someDay+20, nil)
	if !b.spent() || b.after(someDay+daySeconds+1, nil).spent() {
		t.Error("the budget does not follow the day")
	}
}

func TestAVisitorGetsAQuickFirstRound(t *testing.T) {
	noon := float64(someDay + daySeconds/2)
	b := budget{perDay: 500}.after(noon, nil) // hardly anything asked
	if busy, _ := b.pauses(noon, Pause, true); busy != Pause {
		t.Errorf("a stale circle waits %v", busy)
	}
	if busy, _ := b.pauses(noon, Pause, false); busy <= Pause {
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
