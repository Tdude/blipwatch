package main

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	defaultFlow     = "data/flow.json"
	flowSaveEvery   = 300 * time.Second
	encounterEvery  = 15 * time.Second
	millisPerSecond = 1000
)

func now() float64 { return float64(time.Now().UnixMilli()) / millisPerSecond }

// every runs job each interval until ctx ends, and tells done when it has stopped.
func every(ctx context.Context, done *sync.WaitGroup, interval time.Duration, job func()) {
	done.Add(1)
	go func() {
		defer done.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				job()
			}
		}
	}()
}

func saveFlow(grid *flow.Grid, path string) {
	if err := grid.Save(path); err != nil {
		log.Printf("could not save the flow grid: %v", err)
	}
}

// checkEncounters looks at the picture for close pairs and keeps the encounters that have ended.
func checkEncounters(p *picture.Picture, tracker *encounters.Tracker, events *encounters.Events, when float64) {
	for _, ended := range tracker.Update(p.Snapshot(when), when) {
		if err := events.Add(ended); err != nil {
			log.Printf("could not save an encounter: %v", err)
		}
	}
}
