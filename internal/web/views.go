package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Tdude/blipwatch/internal/destinations"
	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
)

const (
	shownAfterMinutes = 2.0 // shorter than this is usually one ship passing another
	allGroups         = "all"
)

// EventStore keeps the encounters that have ended. encounters.Events is the one that exists.
type EventStore interface {
	Recent(limit int) ([]encounters.Shown, error)
}

type encountersAnswer struct {
	Ongoing           []encounters.Shown         `json:"ongoing"`
	Recent            []encounters.Shown         `json:"recent"`
	NearestHelicopter *encounters.NearHelicopter `json:"nearest_helicopter"`
}

// together is the minutes each blip has spent close to another: what "meets another" rules check.
func (s *server) together() map[string]float64 {
	if s.config.Tracker == nil {
		return nil
	}
	return s.config.Tracker.MinutesTogether()
}

func (s *server) encounters(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	shown := func(e encounters.Shown) bool { return found.seesMilitary() || !e.Military() }
	reply := encountersAnswer{Ongoing: []encounters.Shown{}, Recent: []encounters.Shown{}}
	if s.config.Tracker != nil {
		for _, encounter := range s.config.Tracker.Ongoing() {
			if row := encounter.Shown(); encounter.Minutes() >= shownAfterMinutes && shown(row) {
				reply.Ongoing = append(reply.Ongoing, row)
			}
		}
	}
	if s.config.Events != nil {
		recent, err := s.config.Events.Recent(encounters.RecentShown)
		if err != nil {
			broken(w, err)
			return
		}
		reply.Recent = slices.DeleteFunc(recent, func(e encounters.Shown) bool { return !shown(e) })
	}
	now := s.config.Clock()
	reply.NearestHelicopter = encounters.NearestHelicopter(found.visible(s.config.Picture.Snapshot(now)), now)
	answer(w, r, reply)
}

func (s *server) destinations(w http.ResponseWriter, r *http.Request) {
	found, ok := s.who(w, r)
	if !ok {
		return
	}
	answer(w, r, destinations.Summarise(found.visible(s.config.Picture.Snapshot(s.config.Clock()))))
}

func (s *server) flow(w http.ResponseWriter, r *http.Request) {
	group := allGroups
	if r.URL.Query().Has("group") {
		group = r.URL.Query().Get("group")
	}
	if group == allGroups {
		answer(w, r, s.config.Flow.View(""))
		return
	}
	if !slices.Contains(flow.Groups(), group) {
		fail(w, http.StatusUnprocessableEntity, fmt.Sprintf("group must be 'all' or one of %s", strings.Join(flow.Groups(), ", ")))
		return
	}
	answer(w, r, s.config.Flow.View(group))
}
