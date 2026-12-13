package barents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	tokenURL  = "https://id.barentswatch.no/connect/token"
	latestURL = "https://live.ais.barentswatch.no/live/v1/latest/combined"
	userAgent = "ship-map/0.1"
	// Pause between two questions while somebody watches.
	Pause          = 30 * time.Second
	overlapSeconds = 10.0 // ask a little further back than the last question, so nothing falls between two
	tokenMargin    = 120.0
	defaultExpiry  = 3600.0
	maxBackoff     = 300 * time.Second
	timeout        = 60 * time.Second
	largestBody    = 64 << 20
	sinceLayout    = "2006-01-02T15:04:05Z"
)

// ErrRefused means the credentials were refused: asking again will not help. Every other error is
// worth another try later. No error from this package ever holds the secret or a token.
var ErrRefused = fmt.Errorf("sign-in refused: check %s and %s (the client must be an AIS client)", IDVariable, SecretVariable)

// Client fetches a token when needed and asks for the latest positions.
type Client struct {
	ID, Secret string
	HTTP       *http.Client   // nil: one with a 60 s timeout
	Clock      func() float64 // seconds since 1970
	TokenURL   string         // "": the real one
	LatestURL  string         // "": the real one

	token   string
	expires float64
}

func (c *Client) http() *http.Client {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: timeout}
	}
	return c.HTTP
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// down describes a failed request without the request itself: its address may be fine to print,
// but nothing that travelled with it is.
func down(what string, err error) error {
	var timedOut interface{ Timeout() bool }
	if errors.As(err, &timedOut) && timedOut.Timeout() {
		return fmt.Errorf("%s did not answer in time", what)
	}
	return fmt.Errorf("%s did not answer", what)
}

func (c *Client) freshToken(ctx context.Context) (string, error) {
	if c.token != "" && c.Clock() < c.expires-tokenMargin {
		return c.token, nil
	}
	form := url.Values{"client_id": {c.ID}, "client_secret": {c.Secret}, "scope": {"ais"}, "grant_type": {"client_credentials"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, orDefault(c.TokenURL, tokenURL), strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("sign-in could not be asked")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", userAgent)
	response, err := c.http().Do(request)
	if err != nil {
		return "", down("sign-in", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnauthorized {
		return "", ErrRefused
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("sign-in answered %d", response.StatusCode)
	}
	var body struct {
		AccessToken string   `json:"access_token"`
		ExpiresIn   *float64 `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, largestBody)).Decode(&body); err != nil || body.AccessToken == "" {
		return "", errors.New("sign-in gave an answer that could not be read")
	}
	expiry := defaultExpiry
	if body.ExpiresIn != nil {
		expiry = *body.ExpiresIn
	}
	c.token, c.expires = body.AccessToken, c.Clock()+expiry
	return c.token, nil
}

// Latest asks for the latest position of every ship that has reported since since (all within 24
// hours when since is nil).
func (c *Client) Latest(ctx context.Context, since *float64) ([]any, error) {
	token, err := c.freshToken(ctx)
	if err != nil {
		return nil, err
	}
	query := url.Values{"modelType": {"Full"}, "modelFormat": {"Json"}} // "Full" carries the destination
	if since != nil {
		query.Set("since", time.UnixMilli(int64(*since*millis)).UTC().Format(sinceLayout))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, orDefault(c.LatestURL, latestURL)+"?"+query.Encode(), nil)
	if err != nil {
		return nil, errors.New("the position service could not be asked")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", userAgent)
	response, err := c.http().Do(request)
	if err != nil {
		return nil, down("the position service", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		c.token = "" // the next round signs in again
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the position service answered %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, largestBody))
	if err != nil {
		return nil, down("the position service", err)
	}
	rows, err := rowsOf(body)
	if err != nil {
		return nil, errors.New("the position service gave an answer that could not be read")
	}
	return rows, nil
}

// Keeper is what the feed needs from the keeper: the pause between questions, and the count.
type Keeper interface {
	Wait(ctx context.Context, busy, idle time.Duration) bool
	Asked(source string, answered bool)
}

// Feed asks for Norwegian ships until told to stop.
type Feed struct {
	Picture *picture.Picture
	Client  *Client
	Sink    Sink // nil: positions are not counted in a flow grid
	Keeper  Keeper
	Idle    time.Duration // the pause while nobody watches
	Since   *float64      // where the first question starts: nil asks for everything within 24 hours
	Logf    func(format string, args ...any)
	Pause   time.Duration // 0: 30 s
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

// Follow asks until ctx ends, or until the credentials are refused. Other errors only slow it down.
func (f Feed) Follow(ctx context.Context) {
	if f.Pause == 0 {
		f.Pause = Pause
	}
	since, backoff := f.Since, f.Pause
	for ctx.Err() == nil {
		asked := f.Client.Clock()
		rows, err := f.Client.Latest(ctx, since)
		if ctx.Err() != nil {
			return
		}
		f.Keeper.Asked(Source, err == nil)
		if errors.Is(err, ErrRefused) {
			f.Logf("Norwegian ship feed stopped: %v", err)
			return
		}
		if err != nil {
			backoff = min(max(backoff*2, f.Pause*2), maxBackoff)
			f.Logf("Norwegian ship feed: %v; trying again in %.0f s", err, backoff.Seconds())
			if !sleep(ctx, backoff) {
				return
			}
			continue
		}
		ApplyRows(f.Picture, rows, f.Sink)
		from := asked - overlapSeconds
		since, backoff = &from, f.Pause
		if !f.Keeper.Wait(ctx, f.Pause, max(f.Idle, f.Pause)) {
			return
		}
	}
}
