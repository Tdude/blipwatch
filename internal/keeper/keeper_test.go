package keeper

import (
	"context"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newKeeper() (*Keeper, *clock) {
	at := &clock{now: time.Unix(1000, 0)}
	return New(5*time.Minute, at.Now), at
}

func TestNobodyWatchesUntilSomebodyAsksAndAgainAfterAWhile(t *testing.T) {
	k, at := newKeeper()
	if k.Watched() {
		t.Error("watched before anybody asked")
	}
	k.Visit()
	at.pass(4 * time.Minute)
	if !k.Watched() {
		t.Error("not watched four minutes after a visit")
	}
	at.pass(2 * time.Minute)
	if k.Watched() {
		t.Error("still watched six minutes after the last visit")
	}
}

func TestThePauseIsShortWhenWatchedAndLongWhenNot(t *testing.T) {
	k, _ := newKeeper()
	began := time.Now()
	if !k.Wait(context.Background(), time.Hour, 20*time.Millisecond) || time.Since(began) < 20*time.Millisecond {
		t.Error("the idle pause was not kept")
	}
	k.Visit()
	began = time.Now()
	if !k.Wait(context.Background(), 20*time.Millisecond, time.Hour) || time.Since(began) > 5*time.Second {
		t.Error("the busy pause was not used while watched")
	}
}

func TestAVisitorEndsALongPauseButNotBeforeTheShortOne(t *testing.T) {
	k, _ := newKeeper()
	done := make(chan time.Duration)
	began := time.Now()
	go func() {
		k.Wait(context.Background(), 60*time.Millisecond, time.Hour)
		done <- time.Since(began)
	}()
	time.Sleep(10 * time.Millisecond)
	k.Visit()
	select {
	case took := <-done:
		if took < 60*time.Millisecond {
			t.Errorf("asked again after %v: sooner than the busy pause allows", took)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the visitor did not end the long pause")
	}
}

func TestStoppingEndsThePause(t *testing.T) {
	k, _ := newKeeper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan bool)
	go func() { done <- k.Wait(ctx, time.Hour, time.Hour) }()
	stop()
	select {
	case went := <-done:
		if went {
			t.Error("a stopped pause said go on")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stopping did not end the pause")
	}
}

func TestQuestionsAreCountedWatchedAndUnwatched(t *testing.T) {
	k, at := newKeeper()
	if k.Report() != "" {
		t.Error("a report with nothing asked")
	}
	k.Asked("aircraft", true)
	k.Asked("aircraft", false)
	k.Visit()
	k.Asked("aircraft", true)
	k.Asked("Norwegian ships", true)
	at.pass(10 * time.Minute)
	want := "questions asked in the last 10 min: Norwegian ships 1 watched + 0 unwatched; aircraft 1 watched + 2 unwatched (1 failed)"
	if got := k.Report(); got != want {
		t.Errorf("report: %q", got)
	}
	if k.Report() != "" {
		t.Error("the count did not start again")
	}
}

func TestWhenAFeedWasLastHeardFrom(t *testing.T) {
	k, at := newKeeper()
	if _, known := k.LastHeard("aircraft"); known {
		t.Error("heard from a feed that never spoke")
	}
	k.Asked("aircraft", false)
	if _, known := k.LastHeard("aircraft"); known {
		t.Error("a failed question counted as hearing from the feed")
	}
	k.Asked("aircraft", true)
	at.pass(time.Minute)
	k.Heard("stream")
	k.HeardAt("kept", 42)
	planes, _ := k.LastHeard("aircraft")
	stream, _ := k.LastHeard("stream")
	kept, _ := k.LastHeard("kept")
	if planes != 1000 || stream != 1060 || kept != 42 {
		t.Errorf("heard: %v %v %v", planes, stream, kept)
	}
}
