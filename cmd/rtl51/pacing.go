package main

import (
	"time"

	"github.com/brennoo/rtl51/pkg/rtl837x"
)

const (
	// fastBootCycles is how long the emulator runs flat out from power-on (8 emulated seconds, past the
	// login prompt of every bundled image) before it settles to real time.
	fastBootCycles = 8 * rtl837x.CyclesPerSecond
	// maxPacingDebtCycles caps how far behind real time the emulator may fall before the shortfall is
	// written off instead of being caught up in a burst.
	maxPacingDebtCycles = rtl837x.CyclesPerSecond / 4
	// pacedStepChunk is the instruction batch run between clock checks: under a millisecond of
	// emulated time, so serial and HTTP input are picked up promptly.
	pacedStepChunk = 5_000
	// pacingIdleSleep is how long the loop sleeps when the emulated clock is ahead of the wall clock.
	pacingIdleSleep = 500 * time.Microsecond
)

// realTimePacer holds the emulated clock to the wall clock: CyclesPerSecond instruction cycles per second.
type realTimePacer struct {
	origin       time.Time
	originCycles uint64
}

func newRealTimePacer(now time.Time, cycles uint64) *realTimePacer {
	return &realTimePacer{origin: now, originCycles: cycles}
}

// cyclesDue returns how many instruction cycles the CPU, now at cycles, is behind the wall clock;
// negative when it is ahead. A shortfall beyond maxPacingDebtCycles is dropped to that limit for good.
func (p *realTimePacer) cyclesDue(now time.Time, cycles uint64) int64 {
	target := int64(now.Sub(p.origin).Seconds() * rtl837x.CyclesPerSecond)
	due := target - int64(cycles-p.originCycles)
	if due > maxPacingDebtCycles {
		p.originCycles -= uint64(due - maxPacingDebtCycles)
		due = maxPacingDebtCycles
	}
	return due
}
