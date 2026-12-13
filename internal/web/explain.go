package web

import (
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/rules"
)

const (
	readingsPerMinute = 20 // per visitor: each one is a model call
	readingsWindow    = 60.0
	longestID         = 40
	searchedEvents    = 200 // how far back an ended encounter is looked for
)

// explainBody is either one blip, or the two blips of an encounter and when it started.
type explainBody struct {
	Blip    *string  `json:"blip"`
	A       *string  `json:"a"`
	B       *string  `json:"b"`
	Started *float64 `json:"started"`
}

func (b explainBody) ok() bool {
	for _, id := range []*string{b.Blip, b.A, b.B} {
		if id != nil && !between(id, 0, longestID) {
			return false
		}
	}
	return true
}

func given(text *string) bool { return text != nil && *text != "" }

type explainAnswer struct {
	Text    string   `json:"text"`
	Verdict *string  `json:"verdict"`
	Model   *string  `json:"model"`
	Facts   []string `json:"facts"`
}

// observation is what the model is asked about: the facts, the app's own verdict, and a key that
// is the same for as long as the answer would be.
type observation struct {
	key, verdict string
	facts        []string
}

func (s *server) facts() reader.Facts {
	return reader.Facts{CoastKm: s.config.CoastKm, Flow: s.config.Flow}
}

// ruleMark tells two people's rules apart when they share an id: the label and the value are
// among the facts, so the remembered answer of one must not be given to the other.
func ruleMark(matched []rules.Rule) string {
	sum := fnv.New64a()
	for _, rule := range matched {
		fmt.Fprintf(sum, "%s|%s|%s|%v|%v\n", rule.ID, rule.Kind, rule.Label, rule.Value != nil, value(rule.Value))
		if rule.Text != nil {
			fmt.Fprintln(sum, *rule.Text)
		}
	}
	return fmt.Sprintf("%x", sum.Sum64())
}

func value(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func (s *server) aboutBlip(id string, who viewer, blips []picture.Blip, now float64) (observation, int, error) {
	at := slices.IndexFunc(blips, func(blip picture.Blip) bool { return blip.ID == id })
	if at < 0 {
		return observation{}, http.StatusNotFound, errors.New("That blip is no longer on the map.")
	}
	blip := blips[at]
	current, err := s.rulesOf(who)
	if err != nil {
		return observation{}, http.StatusInternalServerError, err
	}
	flags := current.Flags(blip, s.asOf(blip, now), s.together())
	matched := []rules.Rule{}
	for _, rule := range current.Rules {
		if slices.Contains(flags, rule.ID) {
			matched = append(matched, rule)
		}
	}
	verdict := reader.BlipVerdict(blip, matched, now, blips)
	return observation{
		key: fmt.Sprintf("%s|%s|%s|%.0f|%.0f", blip.ID, strings.Join(flags, ","), ruleMark(matched),
			math.RoundToEven(blip.Time/600), math.RoundToEven(now/600)),
		verdict: verdict,
		facts:   append(s.facts().Blip(blip, matched, now, blips), reader.Assessment(verdict)...),
	}, 0, nil
}

// findEncounter looks among the ongoing and the ended; the one that started then, else any of that pair.
func (s *server) findEncounter(a, b string, started *float64, who viewer) (*encounters.Shown, error) {
	listed := []encounters.Shown{}
	if s.config.Tracker != nil {
		for _, encounter := range s.config.Tracker.Ongoing() {
			listed = append(listed, encounter.Shown())
		}
	}
	if s.config.Events != nil {
		ended, err := s.config.Events.Recent(searchedEvents)
		if err != nil {
			return nil, err
		}
		listed = append(listed, ended...)
	}
	var found *encounters.Shown
	for _, encounter := range listed {
		if encounter.A.ID != a || encounter.B.ID != b || (encounter.Military() && !who.seesMilitary()) {
			continue
		}
		if started != nil && math.Abs(encounter.Started-*started) < 1 {
			return &encounter, nil
		}
		if found == nil {
			found = &encounter
		}
	}
	return found, nil
}

func (s *server) aboutEncounter(body explainBody, who viewer, blips []picture.Blip, now float64) (observation, int, error) {
	found, err := s.findEncounter(*body.A, *body.B, body.Started, who)
	if err != nil {
		return observation{}, http.StatusInternalServerError, err
	}
	if found == nil {
		return observation{}, http.StatusNotFound, errors.New("That encounter is no longer listed.")
	}
	onMap := func(id string) *picture.Blip {
		if at := slices.IndexFunc(blips, func(blip picture.Blip) bool { return blip.ID == id }); at >= 0 {
			return &blips[at]
		}
		return nil
	}
	verdict := reader.EncounterVerdict(*found)
	return observation{
		key:     fmt.Sprintf("%s|%s|%v|%.0f", *body.A, *body.B, found.Started, math.RoundToEven(found.Minutes/10)),
		verdict: verdict,
		facts:   append(s.facts().Encounter(*found, onMap(*body.A), onMap(*body.B), now), reader.Assessment(verdict)...),
	}, 0, nil
}

func (s *server) explain(w http.ResponseWriter, r *http.Request) {
	var body explainBody
	if !readJSON(w, r, &body) {
		return
	}
	if !body.ok() {
		fail(w, http.StatusUnprocessableEntity, "That could not be read. Check the values.")
		return
	}
	who, ok := s.who(w, r)
	if !ok {
		return
	}
	host, _ := s.sender(r)
	asker, now := clientOf(host), s.config.Clock()
	if s.readings.Full(asker, now) {
		fail(w, http.StatusTooManyRequests, "That is a lot of questions. Try again in a minute.")
		return
	}
	s.readings.Add(asker, now)
	blips := who.visible(s.config.Picture.Snapshot(now))
	var about observation
	var status int
	var err error
	switch {
	case given(body.Blip):
		about, status, err = s.aboutBlip(*body.Blip, who, blips, now)
	case given(body.A) && given(body.B):
		about, status, err = s.aboutEncounter(body, who, blips, now)
	default:
		status, err = http.StatusUnprocessableEntity, errors.New("Give either 'blip' or both 'a' and 'b'.")
	}
	switch {
	case status == http.StatusInternalServerError:
		broken(w, err)
		return
	case err != nil:
		fail(w, status, err.Error())
		return
	}
	text, err := s.config.Reader.Read(r.Context(), about.key, about.facts)
	if err != nil {
		if s.config.Reader.Model() != nil { // switched off is no news
			log.Printf("reader: %v", err)
		}
		fail(w, http.StatusServiceUnavailable, "The AI reader is not connected. Start a local model (see the README) and try again.")
		return
	}
	reply := explainAnswer{Text: text, Model: s.config.Reader.Model(), Facts: about.facts}
	if about.verdict != "" {
		reply.Verdict = &about.verdict
	}
	answer(w, r, reply)
}
