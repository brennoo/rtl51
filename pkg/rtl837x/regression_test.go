package rtl837x

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
)

// newLoopSoC runs "NOP; SJMP $-2", which keeps CPU.Cycles odd.
func newLoopSoC(t *testing.T) *SoC {
	t.Helper()
	raw := make([]byte, 0x80000)
	for i := range raw {
		raw[i] = 0xFF
	}
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], []byte{0x00, 0x80, 0xFE})
	s, err := NewSoC(raw, firmware.ImageInfo{Kind: firmware.ImageKindFullUnmanaged}, nil)
	if err != nil {
		t.Fatalf("NewSoC: %v", err)
	}
	return s
}

// The emulated-seconds clock must tick on every period boundary, even when a multi-cycle instruction
// steps over the exact multiple, and must leave the firmware's scratch register 0x06F4 alone.
func TestEmulatedSecondsTickOnEveryPeriodBoundary(t *testing.T) {
	s := newLoopSoC(t)
	const periods = 3
	for s.CPU.Cycles < periods*CyclesPerSecond {
		s.StepBatch(100_000)
	}
	if got, want := s.EmulatedSeconds(), s.CPU.Cycles/CyclesPerSecond; got != want {
		t.Fatalf("EmulatedSeconds = %d after %d cycles, want %d", got, s.CPU.Cycles, want)
	}
	if got := s.ASIC.Regs[RegSecCounter]; got != 0 {
		t.Fatalf("RegSecCounter = %d: the hardware must not count in the firmware's scratch register", got)
	}
}
