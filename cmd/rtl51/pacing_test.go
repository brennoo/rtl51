package main

import (
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/rtl837x"
)

func TestRealTimePacer(t *testing.T) {
	start := time.Unix(1000, 0)
	const startCycles = 5_000_000
	p := newRealTimePacer(start, startCycles)

	if got := p.cyclesDue(start, startCycles); got != 0 {
		t.Errorf("nothing is due at the start, got %d", got)
	}
	// 100 ms of wall time is worth a tenth of a second of emulated cycles.
	if got, want := p.cyclesDue(start.Add(100*time.Millisecond), startCycles), int64(rtl837x.CyclesPerSecond/10); got != want {
		t.Errorf("after 100 ms: %d cycles due, want %d", got, want)
	}
	// Running ahead of the clock leaves nothing due.
	if got := p.cyclesDue(start.Add(100*time.Millisecond), startCycles+rtl837x.CyclesPerSecond); got >= 0 {
		t.Errorf("ahead of real time: %d cycles due, want a negative number", got)
	}
}

// A host that stalls (suspend, debugger, overload) must not make the emulator sprint to catch up.
func TestRealTimePacerForgetsLongStalls(t *testing.T) {
	start := time.Unix(1000, 0)
	p := newRealTimePacer(start, 0)
	late := start.Add(10 * time.Second)
	if got := p.cyclesDue(late, 0); got > maxPacingDebtCycles {
		t.Fatalf("after a 10 s stall %d cycles are due, want at most %d", got, int64(maxPacingDebtCycles))
	}
	// The rest was written off: once the capped debt is worked through, only new wall time is owed.
	if got, want := p.cyclesDue(late.Add(10*time.Millisecond), maxPacingDebtCycles), int64(rtl837x.CyclesPerSecond/100); got != want {
		t.Errorf("10 ms after catching up: %d cycles due, want %d", got, want)
	}
}
