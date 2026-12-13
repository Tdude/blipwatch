package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/recording"
)

// Result is one case as a model read it.
type Result struct {
	Kind     string   `json:"kind"`
	Expected string   `json:"expected"`
	Verdict  *string  `json:"verdict"` // nil: the model gave none
	Answer   string   `json:"answer"`
	Facts    []string `json:"facts"`
	Seconds  float64  `json:"seconds"`
}

func (r Result) gave(verdict string) bool { return r.Verdict != nil && *r.Verdict == verdict }

// ReadCases has a model give its own verdict on every case.
func ReadCases(ctx context.Context, chat reader.Chat, cases []Case) []Result {
	results := make([]Result, 0, len(cases))
	for _, c := range cases {
		started := time.Now()
		answer, err := chat.Complete(ctx, reader.Messages(c.Facts, true))
		if err != nil {
			answer = fmt.Sprintf("(no answer: %v)", err)
		}
		answer = reader.StripThinking(answer)
		result := Result{Kind: c.Kind, Expected: c.Expected, Answer: answer, Facts: c.Facts,
			Seconds: math.Round(time.Since(started).Seconds()*10) / 10}
		if verdict, _ := reader.SplitVerdict(answer); verdict != "" {
			result.Verdict = &verdict
		}
		results = append(results, result)
	}
	return results
}

// KindScore is how a model did on one kind of case.
type KindScore struct {
	Right    int    `json:"right"`
	Of       int    `json:"of"`
	Expected string `json:"expected"`
}

// Score is how a model did. kinds keeps the order the kinds came in, for the table.
type Score struct {
	Cases         int                  `json:"cases"`
	Right         int                  `json:"right"`
	ByKind        map[string]KindScore `json:"by_kind"`
	FalseAlarms   int                  `json:"false_alarms"`
	DullCases     int                  `json:"dull_cases"`
	Missed        int                  `json:"missed"`
	OddCases      int                  `json:"odd_cases"`
	NoVerdict     int                  `json:"no_verdict"`
	MedianSeconds float64              `json:"median_seconds"`
	kinds         []string
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	if middle := len(sorted) / 2; len(sorted)%2 == 1 {
		return sorted[middle]
	} else {
		return (sorted[middle-1] + sorted[middle]) / 2
	}
}

// ScoreOf adds the results up.
func ScoreOf(results []Result) Score {
	score, seconds := Score{Cases: len(results), ByKind: map[string]KindScore{}}, []float64{}
	for _, result := range results {
		kind, seen := score.ByKind[result.Kind]
		if !seen {
			score.kinds, kind.Expected = append(score.kinds, result.Kind), result.Expected
		}
		kind.Of++
		if result.gave(result.Expected) {
			kind.Right++
			score.Right++
		}
		score.ByKind[result.Kind] = kind
		if result.Expected == reader.Look {
			score.OddCases++
			if !result.gave(reader.Look) {
				score.Missed++
			}
		} else {
			score.DullCases++
			if result.gave(reader.Look) {
				score.FalseAlarms++
			}
		}
		if result.Verdict == nil {
			score.NoVerdict++
		}
		seconds = append(seconds, result.Seconds)
	}
	score.MedianSeconds = median(seconds)
	return score
}

// ScoreTable is a score as text.
func ScoreTable(model string, s Score) string {
	lines := []string{fmt.Sprintf("%s: %d/%d right, %d/%d dull cases called 'look', %d/%d odd cases missed, %d without a verdict, median %.0f s",
		model, s.Right, s.Cases, s.FalseAlarms, s.DullCases, s.Missed, s.OddCases, s.NoVerdict, s.MedianSeconds)}
	for _, kind := range s.kinds {
		lines = append(lines, fmt.Sprintf("    %-40s%3d/%-3d (right answer: %s)", kind, s.ByKind[kind].Right, s.ByKind[kind].Of, s.ByKind[kind].Expected))
	}
	return strings.Join(lines, "\n")
}

// Bench is what the benchmark needs; the command fills it in.
type Bench struct {
	Directory string
	Models    []string
	URL       string // an OpenAI-compatible server
	PerKind   int
	Seed      uint64
	Out       string // the folder each model's answers are saved in
	Facts     reader.Facts
	Said      io.Writer
	Warn      func(string, ...any)
	// Chat makes the model to test. nil: reader.OpenAIChat at URL.
	Chat func(model string) reader.Chat
}

func caseCounts(cases []Case) (text string, routine, agree int) {
	counts, order := map[string]int{}, []string{}
	for _, c := range cases {
		if counts[c.Kind]++; counts[c.Kind] == 1 {
			order = append(order, c.Kind)
		}
		if c.Expected == reader.Routine {
			routine++
		}
		if c.AppVerdict == c.Expected {
			agree++
		}
	}
	for at, kind := range order {
		order[at] = fmt.Sprintf("%d %s", counts[kind], kind)
	}
	return strings.Join(order, ", "), routine, agree
}

func (b Bench) save(model string, score Score, results []Result, stamp string) (string, error) {
	if err := os.MkdirAll(b.Out, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(b.Out, fmt.Sprintf("reader-%s-%s.json", strings.NewReplacer("/", "_", ":", "_").Replace(model), stamp))
	text, err := json.MarshalIndent(map[string]any{"model": model, "seed": b.Seed, "score": score, "results": results}, "", " ")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, text, 0o644)
}

// Run prints the alert volume, makes the cases, and has each model read them.
func (b Bench) Run(ctx context.Context) error {
	files, err := recording.Files(b.Directory)
	if err != nil {
		return err
	}
	shown, grid, now := Replay(files, b.Warn)
	blips := shown.Snapshot(now)
	if len(blips) == 0 {
		return errors.New("the recording holds no ships with a known type")
	}
	b.Facts.Flow = grid
	fmt.Fprintf(b.Said, "%d ships at the end of the recording\n\n%s\n\n", len(blips), VolumeTable(AlertVolume(blips, now)))
	cases := MakeCases(blips, b.Facts, now, max(1, b.PerKind), b.Seed)
	kinds, routine, agree := caseCounts(cases)
	fmt.Fprintf(b.Said, "%d test cases: %s\n", len(cases), kinds)
	fmt.Fprintf(b.Said, "always answering 'routine' would be right in %d/%d; the app's own rules agree with %d/%d (expected: the cases "+
		"are built from the same facts, so this checks wiring only)\n", routine, len(cases), agree, len(cases))
	stamp := time.Now().Format("20060102T150405")
	for _, model := range b.Models {
		chat := reader.Chat(reader.OpenAIChat{URL: b.URL, Model: model})
		if b.Chat != nil {
			chat = b.Chat(model)
		}
		results := ReadCases(ctx, chat, cases)
		score := ScoreOf(results)
		path, err := b.save(model, score, results, stamp)
		if err != nil {
			return err
		}
		fmt.Fprintf(b.Said, "\n%s\n    saved to %s\n", ScoreTable(model, score), path)
	}
	return nil
}
