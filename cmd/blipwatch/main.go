// Command blipwatch is the Go version of blipwatch (docs/GO_PLAN.md).
//
// It serves the page, shows Finnish and Norwegian ships and aircraft, flags the odd ones by rules
// set in the page, has accounts, sign-in and invites, draws where ships travel, wait, meet and say
// they are going, and has the paddling weather and the AI reader, on the same files as the Python
// version. The Python version in src/ is still the one that runs for real, until the switch.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	blipwatch "github.com/Tdude/blipwatch"
	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/keeper"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/region"
	"github.com/Tdude/blipwatch/internal/rules"
	"github.com/Tdude/blipwatch/internal/store"
	"github.com/Tdude/blipwatch/internal/weather"
	"github.com/Tdude/blipwatch/internal/web"
)

const (
	defaultHost     = "127.0.0.1"
	defaultPort     = 8377
	defaultRules    = "data/rules.json"
	headerTimeout   = 10 * time.Second
	seedTimeout     = 30 * time.Second
	shutdownTimeout = 10 * time.Second
)

// version is set at release with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	log.SetFlags(0)
	os.Exit(run(os.Args[1:], os.Getenv))
}

func run(args []string, env func(string) string) int {
	switch {
	case len(args) == 0:
		if err := serve(env); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	case args[0] == "user":
		return runUser(args[1:], userTool{env: env, out: os.Stdout, errOut: os.Stderr, askPassword: askAtTerminal,
			cost: identity.RecommendedCost, now: time.Now})
	case slices.Contains(toolNames, args[0]):
		return runTool(args[0], args[1:], env, os.Stdout)
	case len(args) == 1 && args[0] == "health":
		if err := health(env, nil); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	case len(args) == 1 && args[0] == "version":
		fmt.Println("blipwatch", version)
		return 0
	}
	log.Print("usage: blipwatch            run the server\n       blipwatch user …     accounts and invites\n" +
		"       blipwatch health     is the server on this machine answering?\n       blipwatch version\n" + toolsUsage)
	return 2
}

var cookiePath = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)

// cookieRules reads how the session cookie is set.
func cookieRules(env func(string) string) (web.CookieRules, error) {
	path := env("BLIPWATCH_COOKIE_PATH")
	if path == "" {
		path = "/"
	}
	if !cookiePath.MatchString(path) {
		return web.CookieRules{}, errors.New(`BLIPWATCH_COOKIE_PATH must be a path such as "/" or "/blipwatch-live/"`)
	}
	return web.CookieRules{Secure: isOn(env("BLIPWATCH_COOKIE_SECURE")), Path: path}, nil
}

// settings reads what the server needs from the environment and refuses what it cannot use.
// The database is not opened here: serve does that.
func settings(env func(string) string) (address string, config web.Config, err error) {
	host := env("BLIPWATCH_HOST")
	if host == "" {
		host = defaultHost
	}
	port := defaultPort
	if text := env("BLIPWATCH_PORT"); text != "" {
		if port, err = strconv.Atoi(text); err != nil || port < 1 || port > 65535 {
			return "", web.Config{}, errors.New("BLIPWATCH_PORT must be a number between 1 and 65535")
		}
	}
	tags, err := web.ShareTags(env("BLIPWATCH_PUBLIC_URL"), env("BLIPWATCH_SHARE_IMAGE"))
	if err != nil {
		return "", web.Config{}, err
	}
	cookie, err := cookieRules(env)
	if err != nil {
		return "", web.Config{}, err
	}
	trusted := env("BLIPWATCH_TRUSTED_PROXIES")
	if trusted == "" {
		trusted = "127.0.0.1" // believes this machine alone
	}
	proxies, err := web.ParseProxies(trusted)
	if err != nil {
		return "", web.Config{}, err
	}
	rulesPath := env("BLIPWATCH_RULES")
	if rulesPath == "" {
		rulesPath = defaultRules
	}
	static, err := blipwatch.Static()
	if err != nil {
		return "", web.Config{}, fmt.Errorf("the page's files: %w", err)
	}
	config = web.Config{
		Static: static, Coastline: blipwatch.Coastline, Region: region.Nordics(),
		Sources:        []string{digitraffic.Attribution},
		FrameAncestors: env("BLIPWATCH_FRAME_ANCESTORS"), HeadTags: tags,
		Clock:           func() float64 { return float64(time.Now().UnixMilli()) / 1000 },
		Picture:         picture.New(isOn(env("BLIPWATCH_SHOW_MILITARY"))),
		Rules:           rules.Open(rulesPath, log.Printf),
		RequireAccounts: isOn(env("BLIPWATCH_REQUIRE_ACCOUNTS")), Cookie: cookie, Proxies: proxies,
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), config, nil
}

// isOn reads a yes-or-no setting the way the Python version does.
func isOn(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func serve(env func(string) string) error {
	address, config, err := settings(env)
	if err != nil {
		return err
	}
	asked, err := readFeedSettings(env)
	if err != nil {
		return err
	}
	dbPath := env("BLIPWATCH_DB")
	if dbPath == "" {
		dbPath = defaultDB
	}
	database, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer database.Close()
	if config.Accounts, err = identity.New(database, identity.RecommendedCost); err != nil {
		return err
	}
	if saved, _, err := config.Accounts.AppSetting("show_military"); err != nil {
		return err
	} else if saved == "1" { // the admin switch, as it was left
		config.Picture.SetShowMilitary(true)
	}
	shore, err := coast.Parse(blipwatch.Coastline)
	if err != nil {
		return err
	}
	flowPath := env("BLIPWATCH_FLOW")
	if flowPath == "" {
		flowPath = defaultFlow
	}
	events := encounters.NewEvents(database)
	config.Flow, config.Tracker, config.Events = flow.Load(flowPath, log.Printf), encounters.NewTracker(shore.Capped), events
	watch, kept := keeper.New(idleAfter, time.Now), store.NewKept(database)
	config.Sources, config.Visit, config.Heard, config.BlipsEvery = asked.sources(), watch.Visit, watch.LastHeard, blipsEvery
	config.Reader, config.CoastKm = reader.New(reader.FromSettings(env)), shore.Capped
	if asked.weather != weatherOff { // asked for only when a visitor wants it, and then kept (weather.Weather)
		source := &weather.OpenMeteo{Asked: func(answered bool) { watch.Asked(weatherSource, answered) }}
		config.Weather, config.WeatherMembersOnly = weather.New(source, config.Clock), asked.weather == weatherPrivate
	}
	working, finish := context.WithCancel(context.Background())
	var jobs sync.WaitGroup
	defer func() { // on the way out: stop the feeds and the jobs, then keep what has been gathered
		finish()
		jobs.Wait()
		saveFlow(config.Flow, flowPath)
		savePicture(config.Picture, kept, now())
		report(watch)
	}()
	starting := feeds{settings: asked, picture: config.Picture, flow: config.Flow, keeper: watch}
	starting.keptAge, starting.restored = restorePicture(config.Picture, kept, watch, now())
	if err := starting.start(working, &jobs); err != nil {
		return err
	}
	every(working, &jobs, flowSaveEvery, func() { saveFlow(config.Flow, flowPath) })
	every(working, &jobs, pictureSaveEvery, func() { savePicture(config.Picture, kept, now()) })
	every(working, &jobs, encounterEvery, func() { checkEncounters(config.Picture, config.Tracker, events, now()) })
	every(working, &jobs, reportEvery, func() { report(watch) })
	handler, err := web.New(config)
	if err != nil {
		return err
	}
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: headerTimeout}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Printf("blipwatch %s (Go): http://%s   %s", version, address, strings.Join(config.Sources, " · "))
	select {
	case err := <-failed:
		return fmt.Errorf("could not serve on %s: %w", address, err)
	case <-stop.Done():
	}
	ending, release := context.WithTimeout(context.Background(), shutdownTimeout)
	defer release()
	if err := server.Shutdown(ending); err != nil {
		return fmt.Errorf("stopping: %w", err)
	}
	return nil
}
