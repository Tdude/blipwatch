package adsb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/region"
)

const (
	api              = "https://api.adsb.lol/v2/point"
	DefaultUserAgent = "flight-map/0.1"
	// Pause is the shortest wait between two questions (3 s drew "429"). Most waits are longer: see budget.
	Pause        = 6 * time.Second
	firstBackoff = 30 * time.Second
	maxBackoff   = 120 * time.Second
	timeout      = 15 * time.Second
	largestBody  = 32 << 20
	// missingAfter: an aircraft this much older than the oldest circle's last answer has left.
	missingAfter = 15 * time.Minute
)

// Keeper is what the feed needs from the keeper: the pause between questions, and the count.
type Keeper interface {
	Wait(ctx context.Context, busy, idle time.Duration) bool
	Asked(source string, answered bool)
}

// Feed asks the aircraft feed circle after circle.
type Feed struct {
	Picture   *picture.Picture
	Region    region.Region
	Keeper    Keeper
	IdleRound time.Duration // how often every circle is asked while nobody watches
	UserAgent string
	Key       string // "": asked without a key, which the feed allows less often
	PerDay    int    // questions allowed in a UTC day; 0: DefaultPerDay
	Clock     func() float64
	Logf      func(format string, args ...any)
	Client    *http.Client // nil: one with a 15 s timeout
	BaseURL   string       // "": the real feed
	Pause     time.Duration
}

func (f Feed) fetch(ctx context.Context, circle region.Circle) ([]byte, http.Header, error) {
	address := fmt.Sprintf("%s/%v/%v/%d", f.BaseURL, circle.Lat, circle.Lon, f.Region.PlaneRadiusNm)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("User-Agent", f.UserAgent)
	if f.Key != "" {
		request.Header.Set("X-Api-Key", f.Key)
	}
	response, err := f.Client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, response.Header, fmt.Errorf("the feed answered %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, largestBody))
	return body, response.Header, err
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// withDefaults fills in what was left empty.
func (f Feed) withDefaults() Feed {
	if f.Client == nil { // redirects are not followed: the key is for the feed only
		f.Client = &http.Client{Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if f.PerDay == 0 {
		f.PerDay = DefaultPerDay
	}
	if f.BaseURL == "" {
		f.BaseURL = api
	}
	if f.Pause == 0 {
		f.Pause = Pause
	}
	if f.UserAgent == "" {
		f.UserAgent = DefaultUserAgent
	}
	return f
}

// Follow asks until ctx ends, within the day's budget. Errors slow it down; they never end it.
func (f Feed) Follow(ctx context.Context) {
	f = f.withDefaults()
	circles := f.Region.PlaneCircles
	if len(circles) == 0 {
		return
	}
	idleRound := f.IdleRound / time.Duration(len(circles))
	backoff, left := f.Pause, budget{perDay: f.PerDay}
	answered := make([]float64, len(circles)) // when each circle was last answered; 0: not yet
	for at := 0; ctx.Err() == nil; at = (at + 1) % len(circles) {
		body, header, err := f.fetch(ctx, circles[at])
		if ctx.Err() != nil {
			return
		}
		f.Keeper.Asked(Source, err == nil)
		now := f.Clock()
		left = left.after(now, header)
		if err != nil {
			backoff = min(max(backoff*2, firstBackoff), maxBackoff)
			wait := max(backoff, retryAfter(header))
			if left.spent() {
				wait = max(wait, left.untilMore(now))
			}
			f.Logf("aircraft feed: %v; trying again in %.0f s", err, wait.Seconds())
			if !sleep(ctx, wait) {
				return
			}
			continue
		}
		backoff = f.Pause
		f.Picture.SetPlanes(ParseResponse(body, now, f.Picture.ShowMilitary()))
		answered[at] = now
		if oldest := slices.Min(answered); oldest > 0 {
			f.Picture.ForgetPlanesBefore(oldest - missingAfter.Seconds())
		}
		stale := now-answered[(at+1)%len(circles)] > staleAfter.Seconds()
		busy, idle := left.pauses(now, f.Pause, stale)
		if !f.Keeper.Wait(ctx, busy, max(idle, idleRound)) {
			return
		}
	}
}
