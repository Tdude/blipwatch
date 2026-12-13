package reader

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

const (
	maxKept        = 200
	maxAnswerChars = 900
)

var thinking = regexp.MustCompile(`(?s)<think>.*?</think>`)

// reading is one question to the model on its way: everyone asking the same waits for the one answer.
type reading struct {
	done chan struct{}
	text string
	err  error
}

// Reader asks the model once per observation and remembers the answer.
type Reader struct {
	chat Chat

	mu     sync.Mutex
	kept   map[string]string
	order  []string // the keys of kept, oldest first
	flying map[string]*reading
}

// New makes a reader. A nil chat is a reader that is switched off.
func New(chat Chat) *Reader {
	return &Reader{chat: chat, kept: map[string]string{}, flying: map[string]*reading{}}
}

// Model is the model's name; nil when the reader is switched off.
func (r *Reader) Model() *string {
	if r == nil || r.chat == nil {
		return nil
	}
	name := r.chat.Name()
	return &name
}

// Read gives the model's explanation of the facts. key names the observation: the same key gets
// the same answer without asking again. The error is ErrUnavailable when no model answered.
func (r *Reader) Read(ctx context.Context, key string, facts []string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%w: the reader is switched off", ErrUnavailable)
	}
	r.mu.Lock()
	if text, known := r.kept[key]; known {
		r.mu.Unlock()
		return text, nil
	}
	if r.chat == nil {
		r.mu.Unlock()
		return "", fmt.Errorf("%w: the reader is switched off", ErrUnavailable)
	}
	flight, underWay := r.flying[key]
	if !underWay {
		flight = &reading{done: make(chan struct{})}
		r.flying[key] = flight
		go r.ask(key, facts, flight)
	}
	r.mu.Unlock()
	select {
	case <-flight.done:
		return flight.text, flight.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func clipped(text string) string {
	if letters := []rune(text); len(letters) > maxAnswerChars {
		return string(letters[:maxAnswerChars])
	}
	return text
}

// ask runs apart from the visitor who caused it: a model's answer costs too much to throw away.
func (r *Reader) ask(key string, facts []string, flight *reading) {
	text, err := r.chat.Complete(context.Background(), Messages(facts, false))
	if err == nil {
		if text = clipped(StripThinking(text)); text == "" {
			err = fmt.Errorf("%w: the model returned nothing", ErrUnavailable)
		}
	}
	flight.text, flight.err = text, err
	r.mu.Lock()
	delete(r.flying, key)
	if err == nil {
		r.kept[key], r.order = text, append(r.order, key)
		for len(r.order) > maxKept {
			delete(r.kept, r.order[0])
			r.order = r.order[1:]
		}
	}
	r.mu.Unlock()
	close(flight.done)
}

// StripThinking takes out what a model that thinks aloud wrote before its answer.
func StripThinking(text string) string {
	return strings.TrimSpace(thinking.ReplaceAllString(text, ""))
}
