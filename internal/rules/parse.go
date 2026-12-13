package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	maxRules     = 50
	maxID        = 40
	maxLabel     = 80
	maxText      = 40
	largestValue = 100000
)

var slug = regexp.MustCompile(`^[a-z0-9-]+$`)

// What each kind of rule cannot do without.
var needs = map[string]string{FasterThan: "value", SilentFor: "value", Inside: "area", Outside: "area",
	NameContains: "text", MeetsAnother: "value"}

// The rules as they arrive: every field may be missing, so what is missing can be told from what is empty.
type wireRule struct {
	ID        *string  `json:"id"`
	Label     *string  `json:"label"`
	AppliesTo *string  `json:"applies_to"`
	Kind      *string  `json:"kind"`
	Value     *float64 `json:"value"`
	Text      *string  `json:"text"`
	Area      *Area    `json:"area"`
	Enabled   *bool    `json:"enabled"`
}

type wireSet struct {
	Rules *[]wireRule `json:"rules"`
}

// Parse reads and checks a set of rules from JSON, as the page sends it and as the file holds it.
// Anything unknown, missing or out of range is refused with a message a person can act on.
func Parse(text []byte) (Set, error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	var wire wireSet
	if err := decoder.Decode(&wire); err != nil {
		return Set{}, fmt.Errorf("the rules could not be read: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Set{}, errors.New("the rules could not be read: something follows them")
	}
	if wire.Rules == nil {
		return Set{}, errors.New("'rules' is missing")
	}
	if len(*wire.Rules) > maxRules {
		return Set{}, fmt.Errorf("at most %d rules", maxRules)
	}
	set := Set{Rules: make([]Rule, 0, len(*wire.Rules))}
	seen := map[string]bool{}
	for _, arrived := range *wire.Rules {
		rule, err := checked(arrived)
		if err != nil {
			return Set{}, err
		}
		if seen[rule.ID] {
			return Set{}, errors.New("rule ids must be unique")
		}
		seen[rule.ID] = true
		set.Rules = append(set.Rules, rule)
	}
	return set, nil
}

func checked(w wireRule) (Rule, error) {
	if w.ID == nil || len(*w.ID) == 0 || len(*w.ID) > maxID || !slug.MatchString(*w.ID) {
		return Rule{}, fmt.Errorf("a rule's id must be 1 to %d of a-z, 0-9 and '-'", maxID)
	}
	if w.Label == nil || *w.Label == "" || utf8.RuneCountInString(*w.Label) > maxLabel {
		return Rule{}, fmt.Errorf("a rule needs a label of 1 to %d characters", maxLabel)
	}
	rule := Rule{ID: *w.ID, Label: *w.Label, AppliesTo: All, Value: w.Value, Text: w.Text, Area: w.Area, Enabled: true}
	if w.AppliesTo != nil {
		rule.AppliesTo = *w.AppliesTo
	}
	if w.Enabled != nil {
		rule.Enabled = *w.Enabled
	}
	if rule.AppliesTo != All && !slices.Contains(picture.Domains(), rule.AppliesTo) &&
		!slices.Contains(picture.Categories(), rule.AppliesTo) {
		return Rule{}, fmt.Errorf("unknown category: %s", rule.AppliesTo)
	}
	if w.Kind == nil || needs[*w.Kind] == "" {
		return Rule{}, errors.New("a rule's kind must be one of faster_than, silent_for, inside, outside, name_contains, meets_another")
	}
	rule.Kind = *w.Kind
	if err := checkValues(rule); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func checkValues(rule Rule) error {
	if rule.Value != nil && (*rule.Value < 0 || *rule.Value > largestValue) {
		return fmt.Errorf("a rule's value must be between 0 and %d", largestValue)
	}
	if rule.Text != nil && (*rule.Text == "" || utf8.RuneCountInString(*rule.Text) > maxText) {
		return fmt.Errorf("a rule's text must be 1 to %d characters", maxText)
	}
	if a := rule.Area; a != nil {
		if a.South < -90 || a.South > 90 || a.North < -90 || a.North > 90 || a.West < -180 || a.West > 180 || a.East < -180 || a.East > 180 {
			return errors.New("an area must lie within -90 to 90 north and -180 to 180 east")
		}
		if a.South >= a.North || a.West >= a.East {
			return errors.New("area must have south < north and west < east")
		}
	}
	need := needs[rule.Kind]
	missing := (need == "value" && rule.Value == nil) || (need == "text" && rule.Text == nil) || (need == "area" && rule.Area == nil)
	if missing {
		return fmt.Errorf("a %s rule needs '%s'", rule.Kind, need)
	}
	return nil
}
