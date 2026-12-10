package core

import (
	"bufio"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/metacubex/mihomo/constant"
)

// How a node has held up over the last hours, best first; one with too few
// samples to tell sits with the fair ones.
type stabilityTier int

const (
	tierStable stabilityTier = iota
	tierFair
	tierUnstable
)

const (
	stabilityWindow     = 6 * time.Hour
	stabilityMinSamples = 4
)

type stabilityBook struct {
	mu      sync.Mutex
	samples map[string][]pickSample
}

var stability = &stabilityBook{samples: map[string][]pickSample{}}

func (b *stabilityBook) add(samples []pickSample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sample := range samples {
		b.samples[sample.Name] = append(b.samples[sample.Name], sample)
	}
}

func (b *stabilityBook) load(path string, now time.Time) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	since := now.Add(-stabilityWindow).Unix()
	var samples []pickSample
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var sample pickSample
		if json.Unmarshal(scanner.Bytes(), &sample) == nil && sample.Time >= since {
			samples = append(samples, sample)
		}
	}
	b.add(samples)
}

// The lines drawn here are the ones the host labels a node by.
func (b *stabilityBook) tierOf(node string, now time.Time) stabilityTier {
	b.mu.Lock()
	defer b.mu.Unlock()
	since := now.Add(-stabilityWindow).Unix()
	kept := b.samples[node][:0]
	for _, sample := range b.samples[node] {
		if sample.Time >= since {
			kept = append(kept, sample)
		}
	}
	b.samples[node] = kept
	if len(kept) < stabilityMinSamples {
		return tierFair
	}
	var delays []float64
	for _, sample := range kept {
		if sample.Delay > 0 {
			delays = append(delays, float64(sample.Delay))
		}
	}
	timeouts := float64(len(kept)-len(delays)) / float64(len(kept))
	if len(delays) == 0 || timeouts > 0.1 {
		return tierUnstable
	}
	var sum, change float64
	for i, delay := range delays {
		sum += delay
		if i > 0 {
			change += max(delay-delays[i-1], delays[i-1]-delay)
		}
	}
	average, swing := sum/float64(len(delays)), 0.0
	if len(delays) > 1 {
		swing = change / float64(len(delays)-1)
	}
	switch {
	case swing > max(100, average*0.5):
		return tierUnstable
	case timeouts <= 0.02 && swing <= max(30, average*0.2):
		return tierStable
	}
	return tierFair
}

// The steadier node goes first, then the faster one.
func steadierFirst(a, b string, health map[string]memberHealth) int {
	now := time.Now()
	if byTier := cmp.Compare(stability.tierOf(a, now), stability.tierOf(b, now)); byTier != 0 {
		return byTier
	}
	return fasterFirst(a, b, health)
}

const lastLinesFile = "sloth-lines.json"

// The node a line was last on and the address it left by, kept across a
// restart so the next run leaves by the same address.
type lastLine struct {
	Node string `json:"node"`
	Exit string `json:"exit"`
}

type lastLineBook struct {
	mu     sync.Mutex
	path   func() string
	loaded bool
	lines  map[string]lastLine
}

var lastLines = &lastLineBook{path: lastLinesPath}

func lastLinesPath() string {
	return filepath.Join(constant.Path.HomeDir(), lastLinesFile)
}

func (b *lastLineBook) loadLocked() {
	if b.loaded {
		return
	}
	b.loaded, b.lines = true, map[string]lastLine{}
	if b.path == nil {
		return
	}
	if buf, err := os.ReadFile(b.path()); err == nil {
		_ = json.Unmarshal(buf, &b.lines)
	}
}

func (b *lastLineBook) of(group string) lastLine {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	return b.lines[group]
}

func (b *lastLineBook) remember(group, node, exit string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	line := lastLine{Node: node, Exit: exit}
	if exit == "" && b.lines[group].Node == node {
		line.Exit = b.lines[group].Exit
	}
	if b.lines[group] == line {
		return
	}
	b.lines[group] = line
	buf, err := json.Marshal(b.lines)
	if err != nil || b.path == nil {
		return
	}
	path := b.path()
	temporary := path + ".tmp"
	if os.WriteFile(temporary, buf, 0o600) == nil {
		_ = os.Rename(temporary, path)
	}
}
