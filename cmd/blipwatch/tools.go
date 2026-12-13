package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Tdude/blipwatch"
	"github.com/Tdude/blipwatch/internal/coast"
	"github.com/Tdude/blipwatch/internal/feeds/digitraffic"
	"github.com/Tdude/blipwatch/internal/reader"
	"github.com/Tdude/blipwatch/internal/tools"
)

const (
	defaultRecording = "data/raw"
	defaultBench     = "data/bench"
	defaultPerKind   = 8
	toolsUsage       = `       blipwatch record [--hours N] [--out DIR]  write the live ship feed to hourly files (default 24 h, data/raw)
       blipwatch summary DIR [--grid FILE]       what a recording holds; the coverage grid as CSV
       blipwatch flow DIR [--out FILE]           build the flow grid from a recording (stop the server first)
       blipwatch bench DIR [--models A,B] [--url URL] [--per-kind N] [--seed N] [--out DIR]
                                                 what each threshold would flag, and how well models read test cases`
)

var toolNames = []string{"record", "summary", "flow", "bench"}

// interrupted ends when the program is asked to stop.
func interrupted() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// runTool runs one of the offline tools: what the program does with a recording instead of the
// live feed, and the recorder that makes one. It returns the exit code.
func runTool(name string, args []string, env func(string) string, said io.Writer) int {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	run, wanted := map[string]func(*flag.FlagSet) (func([]string) error, int){
		"record": recordTool(env, said), "summary": summaryTool(said), "flow": flowTool(env, said), "bench": benchTool(said),
	}[name](flags)
	rest, err := parse(flags, args)
	if err != nil || len(rest) != wanted {
		log.Print("usage:\n" + toolsUsage)
		return 2
	}
	if err := run(rest); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

// Each tool below declares its options and says how many other words it takes.

func summaryTool(said io.Writer) func(*flag.FlagSet) (func([]string) error, int) {
	return func(flags *flag.FlagSet) (func([]string) error, int) {
		grid := flags.String("grid", "", "write the coverage grid as CSV")
		return func(rest []string) error { return tools.Summarise(rest[0], *grid, said, log.Printf) }, 1
	}
}

func flowTool(env func(string) string, said io.Writer) func(*flag.FlagSet) (func([]string) error, int) {
	return func(flags *flag.FlagSet) (func([]string) error, int) {
		out := flags.String("out", defaultFlow, "where the flow grid is saved")
		return func(rest []string) error {
			return tools.Flow(rest[0], *out, isOn(env("BLIPWATCH_SHOW_MILITARY")), said, log.Printf)
		}, 1
	}
}

func recordTool(env func(string) string, said io.Writer) func(*flag.FlagSet) (func([]string) error, int) {
	return func(flags *flag.FlagSet) (func([]string) error, int) {
		hours := flags.Float64("hours", 24, "how long to record")
		out := flags.String("out", defaultRecording, "the folder the hourly files go in")
		return func([]string) error {
			if *hours <= 0 {
				return fmt.Errorf("--hours must be more than 0")
			}
			user := env("DIGITRAFFIC_USER")
			if user == "" {
				user = digitraffic.DefaultUser
			}
			ctx, stop := interrupted()
			defer stop()
			written, skipped, err := tools.Recorder{Directory: *out, Hours: *hours, User: user, Clock: now, Said: os.Stderr}.Record(ctx)
			if err != nil {
				return err
			}
			fmt.Fprintf(said, "done: %d messages in %s (%d skipped). %s\n", written, *out, skipped, digitraffic.Attribution)
			return nil
		}, 0
	}
}

func benchTool(said io.Writer) func(*flag.FlagSet) (func([]string) error, int) {
	return func(flags *flag.FlagSet) (func([]string) error, int) {
		models := flags.String("models", "", "comma-separated model names to test as readers")
		url := flags.String("url", reader.DefaultURL, "an OpenAI-compatible server (default: Ollama on this machine)")
		perKind := flags.Int("per-kind", defaultPerKind, "test cases per kind")
		seed := flags.Uint64("seed", 1, "the same seed gives the same cases")
		out := flags.String("out", defaultBench, "the folder each model's answers are saved in")
		return func(rest []string) error {
			shore, err := coast.Parse(blipwatch.Coastline)
			if err != nil {
				return err
			}
			named := []string{}
			for _, model := range strings.Split(*models, ",") {
				if model = strings.TrimSpace(model); model != "" {
					named = append(named, model)
				}
			}
			ctx, stop := interrupted()
			defer stop()
			return tools.Bench{Directory: rest[0], Models: named, URL: *url, PerKind: *perKind, Seed: *seed, Out: *out,
				Facts: reader.Facts{CoastKm: shore.Capped}, Said: said, Warn: log.Printf}.Run(ctx)
		}, 1
	}
}
