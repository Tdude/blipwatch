package adsb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/region"
)

const (
	api              = "https://api.adsb.lol/v2/point"
	DefaultUserAgent = "flight-map/0.1"
	// Pause between two questions while somebody watches: seven circles are refreshed about every
	// 40 s (3 s drew "429").
	Pause        = 6 * time.Second
	firstBackoff = 30 * time.Second
	maxBackoff   = 120 * time.Second
	timeout      = 15 * time.Second
	largestBody  = 32 << 20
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
	Clock     func() float64
	Logf      func(format string, args ...any)
	Client    *http.Client // nil: one with a 15 s timeout
	BaseURL   string       // "": the real feed
	Pause     time.Duration
}

func (f Feed) fetch(ctx context.Context, circle region.Circle) ([]byte, error) {
	address := fmt.Sprintf("%s/%v/%v/%d", f.BaseURL, circle.Lat, circle.Lon, f.Region.PlaneRadiusNm)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", f.UserAgent)
	response, err := f.Client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the feed answered %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, largestBody))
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

// Follow asks until ctx ends. Errors slow it down; they never end it.
func (f Feed) Follow(ctx context.Context) {
	if f.Client == nil {
		f.Client = &http.Client{Timeout: timeout}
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
	circles := f.Region.PlaneCircles
	if len(circles) == 0 {
		return
	}
	idle := max(f.IdleRound/time.Duration(len(circles)), f.Pause)
	backoff := f.Pause
	for at := 0; ctx.Err() == nil; at = (at + 1) % len(circles) {
		body, err := f.fetch(ctx, circles[at])
		if ctx.Err() != nil {
			return
		}
		f.Keeper.Asked(Source, err == nil)
		if err != nil {
			backoff = min(max(backoff*2, firstBackoff), maxBackoff)
			f.Logf("aircraft feed: %v; trying again in %.0f s", err, backoff.Seconds())
			if !sleep(ctx, backoff) {
				return
			}
			continue
		}
		backoff = f.Pause
		f.Picture.SetPlanes(ParseResponse(body, f.Clock(), f.Picture.ShowMilitary()))
		if !f.Keeper.Wait(ctx, f.Pause, idle) {
			return
		}
	}
}
