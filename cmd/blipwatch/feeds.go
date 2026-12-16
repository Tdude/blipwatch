package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tdude/blipwatch/internal/feeds/adsb"
	"github.com/Tdude/blipwatch/internal/feeds/barents"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/keeper"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/region"
	"github.com/Tdude/blipwatch/internal/store"
)

const (
	idleAfter          = 5 * time.Minute  // without a visitor for this long, nobody is watching
	defaultIdlePlanes  = 300              // seconds between two rounds of aircraft while nobody watches (D41)
	defaultIdleNorway  = 120              // seconds between two questions about Norwegian ships then (D41)
	pictureSaveEvery   = 5 * time.Minute  // the picture is kept this often, and on the way out
	reportEvery        = 10 * time.Minute // the count of questions is logged this often
	pictureKey         = "picture"
	keptTooOld         = 3 * 3600  // seconds: every ship in an older kept picture would have left the map anyway
	planesTooOld       = 24 * 3600 // seconds: aircraft come back from a kept picture up to this old
	seedNotNeededUnder = 300       // seconds: a kept picture this fresh is not asked for again at start
	barentsOverlap     = 10        // seconds asked again before the kept picture, so nothing falls between
	blipsEvery         = 1.0       // seconds one built map answer serves everyone (see web.Config)
)

// feedSettings is what the environment says about the feeds that are asked.
type feedSettings struct {
	planes                 bool
	idlePlanes, idleNorway time.Duration
	planesPerDay           int    // questions to the aircraft feed in a day
	adsbKey                string // "": the aircraft feed is asked without a key
	userAgent              string
	digitrafficUser        string
	barentsID, barentsKey  string
	weather                string // weatherOn, weatherOff or weatherPrivate
}

// What BLIPWATCH_WEATHER may say: for everyone, switched off, or only for people who are signed in.
const weatherOn, weatherOff, weatherPrivate, weatherSource = "on", "off", "private", "weather"

func secondsSetting(env func(string) string, name string, fallback int) (time.Duration, error) {
	text := env(name)
	if text == "" {
		return time.Duration(fallback) * time.Second, nil
	}
	seconds, err := strconv.Atoi(text)
	if err != nil || seconds < 1 || seconds > 24*3600 {
		return 0, fmt.Errorf("%s must be a number of seconds from 1 to 86400", name)
	}
	return time.Duration(seconds) * time.Second, nil
}

func perDaySetting(env func(string) string) (int, error) {
	text := env("BLIPWATCH_PLANES_PER_DAY")
	if text == "" {
		return adsb.DefaultPerDay, nil
	}
	count, err := strconv.Atoi(text)
	if err != nil || count < 1 || count > 1_000_000 {
		return 0, errors.New("BLIPWATCH_PLANES_PER_DAY must be a number from 1 to 1000000")
	}
	return count, nil
}

func readFeedSettings(env func(string) string) (feedSettings, error) {
	found := feedSettings{planes: env("BLIPWATCH_PLANES") == "" || isOn(env("BLIPWATCH_PLANES")),
		adsbKey: strings.TrimSpace(env("BLIPWATCH_ADSB_KEY")), userAgent: env("BLIPWATCH_USER_AGENT"), digitrafficUser: env("DIGITRAFFIC_USER"),
		barentsID: env(barents.IDVariable), barentsKey: env(barents.SecretVariable)}
	if found.digitrafficUser == "" {
		found.digitrafficUser = digitraffic.DefaultUser
	}
	if (found.barentsID == "") != (found.barentsKey == "") {
		return feedSettings{}, errors.New(barents.IDVariable + " and " + barents.SecretVariable + " must both be set, or neither")
	}
	if found.weather = env("BLIPWATCH_WEATHER"); found.weather == "" {
		found.weather = weatherOn
	}
	if !slices.Contains([]string{weatherOn, weatherOff, weatherPrivate}, found.weather) {
		return feedSettings{}, errors.New(`BLIPWATCH_WEATHER must be "on", "off" or "private"`)
	}
	var err error
	if found.planesPerDay, err = perDaySetting(env); err != nil {
		return feedSettings{}, err
	}
	if found.idlePlanes, err = secondsSetting(env, "BLIPWATCH_IDLE_PLANES_SECONDS", defaultIdlePlanes); err != nil {
		return feedSettings{}, err
	}
	if found.idleNorway, err = secondsSetting(env, "BLIPWATCH_IDLE_NORWAY_SECONDS", defaultIdleNorway); err != nil {
		return feedSettings{}, err
	}
	return found, nil
}

func (f feedSettings) norway() bool { return f.barentsID != "" && f.barentsKey != "" }

// sources is the credit line of every feed that is on, in the order the page shows them.
func (f feedSettings) sources() []string {
	credits := []string{digitraffic.Attribution}
	if f.norway() {
		credits = append(credits, barents.Attribution)
	}
	if f.planes {
		credits = append(credits, adsb.Attribution)
	}
	return credits
}

// savePicture keeps the ships and aircraft for the next start.
func savePicture(p *picture.Picture, kept *store.Kept, when float64) {
	text, err := json.Marshal(p.Save())
	if err == nil {
		err = kept.Put(pictureKey, when, text)
	}
	if err != nil {
		log.Printf("could not keep the picture: %v", err)
	}
}

// restorePicture puts the kept ships back and tells the keeper how old they are, so that nothing
// looks silent only because the program was away. It returns the kept picture's age in seconds;
// false when there was none worth using for the ships. Aircraft are put back from an older one too (D68).
func restorePicture(p *picture.Picture, kept *store.Kept, k *keeper.Keeper, when float64) (age float64, restored bool) {
	text, saved, found, err := kept.Get(pictureKey)
	if err != nil {
		log.Printf("starting with an empty picture: %v", err)
		return 0, false
	}
	if age = when - saved; !found || age < 0 || age > planesTooOld {
		return 0, false
	}
	var saw picture.Saved
	if err := json.Unmarshal(text, &saw); err != nil {
		log.Printf("starting with an empty picture: the kept one cannot be read (%v)", err)
		return 0, false
	}
	p.RestorePlanes(saw)
	if age > keptTooOld {
		log.Printf("picture kept %.0f s ago: too old for the ships, %d aircraft are back", age, len(saw.Planes))
		return 0, false
	}
	p.Restore(saw)
	for _, source := range []string{digitraffic.Source, barents.Source} {
		k.HeardAt(source, saved)
	}
	log.Printf("picture kept %.0f s ago: %d ships and %d aircraft are back", age, len(saw.Ships), len(saw.Planes))
	return age, true
}

// feeds is everything the feeds are started with.
type feeds struct {
	settings feedSettings
	picture  *picture.Picture
	flow     *flow.Grid
	keeper   *keeper.Keeper
	keptAge  float64 // seconds since the picture was kept; only when restored
	restored bool
}

// seedShips asks once for every Finnish ship, unless a fresh kept picture makes that needless. A
// failure is not fatal: the stream alone still fills the map, only slower.
func (f feeds) seedShips() {
	if f.restored && f.keptAge < seedNotNeededUnder {
		log.Printf("the kept picture is fresh: the Finnish ships are not asked for again")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), seedTimeout)
	defer cancel()
	vessels, positions, err := digitraffic.Seed(ctx, &http.Client{Timeout: seedTimeout}, f.picture, f.settings.digitrafficUser)
	f.keeper.Asked(digitraffic.Source, err == nil)
	if err != nil {
		log.Printf("%v\ncontinuing with the live stream only", err)
		return
	}
	log.Printf("starting picture: %d vessels, %d positions", vessels, positions)
}

// start begins every feed that is on. They end when ctx does; done is told when they have.
func (f feeds) start(ctx context.Context, done *sync.WaitGroup) error {
	f.seedShips()
	stopStream, err := digitraffic.Stream(f.picture, f.flow, func() { f.keeper.Heard(digitraffic.Source) },
		f.settings.digitrafficUser, log.Printf)
	if err != nil {
		return err
	}
	done.Go(func() {
		<-ctx.Done()
		stopStream()
	})
	if f.settings.planes {
		done.Go(func() {
			adsb.Feed{Picture: f.picture, Region: region.Nordics(), Keeper: f.keeper, IdleRound: f.settings.idlePlanes,
				Key: f.settings.adsbKey, PerDay: f.settings.planesPerDay, UserAgent: f.settings.userAgent, Clock: now, Logf: log.Printf}.Follow(ctx)
		})
	}
	if f.settings.norway() {
		feed := barents.Feed{Picture: f.picture, Sink: f.flow, Keeper: f.keeper, Idle: f.settings.idleNorway, Logf: log.Printf,
			Client: &barents.Client{ID: f.settings.barentsID, Secret: f.settings.barentsKey, Clock: now}}
		if f.restored {
			since := now() - f.keptAge - barentsOverlap
			feed.Since = &since
		}
		log.Printf("Norwegian ships: on. %s", barents.Attribution)
		done.Go(func() { feed.Follow(ctx) })
	}
	return nil
}

func report(k *keeper.Keeper) {
	if line := k.Report(); line != "" {
		log.Print(line)
	}
}
