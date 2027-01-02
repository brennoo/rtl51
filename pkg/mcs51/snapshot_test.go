package mcs51

import (
	"crypto/sha256"
	"testing"
)

func cpuStateDigest(c *CPU) [32]byte {
	h := sha256.New()
	c.WriteStateHash(h)
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func TestCPUSnapshotRestore(t *testing.T) {
	var common [0x4000]byte
	common[0] = 0x00 // NOP
	var hookCalls int
	c := NewCPU(func(uint16) byte { return 0x00 })
	c.SetCodeWindows(&common, nil)
	c.SetSFRHooks(SFR_P1, func(cpu *CPU, addr byte) byte {
		hookCalls++
		return cpu.RawSFR(addr)
	}, nil)
	c.SetStepHook(StepNotifyAll, func(StepResult) {})

	c.PC = 0x1234
	c.Cycles = 999
	c.IRAM[0x42] = 0xAB
	c.SFR[SFR_ACC-0x80] = 0x55
	c.XDATA[0x2222] = 0x7E
	c.irqActiveMask = irqPrioLow
	c.irqInhibit = true
	c.clk12 = 2
	c.serial0TXRemaining = 123
	c.serial0TXSkipStep = true
	c.int0Low = true
	c.int1Low = true
	c.pfiPin = true
	c.halted = true

	snap := c.Snapshot()
	wantDigest := cpuStateDigest(c)

	if err := c.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
	if got := cpuStateDigest(c); got != wantDigest {
		t.Fatalf("Restore(nil) mutated CPU state: got %x, want %x", got, wantDigest)
	}

	// Mutate every single snapshotted field plus transient step/reset fields.
	c.PC = 0x0000
	c.Cycles = 1
	c.IRAM[0x42] = 0x00
	c.SFR[SFR_ACC-0x80] = 0x00
	c.XDATA[0x2222] = 0x00
	c.irqActiveMask = irqPrioHigh
	c.irqInhibit = false
	c.clk12 = 0
	c.serial0TXRemaining = 0
	c.serial0TXSkipStep = false
	c.int0Low = false
	c.int1Low = false
	c.pfiPin = false
	c.halted = false
	c.postStep |= postStepReset
	c.lastStep = StepResult{Executed: true, PC: 0x5555}
	c.stepFaults = FaultReservedOpcode
	c.stepIRQTaken = true
	c.stepIRQVector = VecExt0

	if cpuStateDigest(c) == wantDigest {
		t.Fatal("expected mutated CPU digest to differ")
	}

	if err := c.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := cpuStateDigest(c); got != wantDigest {
		t.Fatalf("post-Restore digest mismatch: got %x, want %x", got, wantDigest)
	}
	if (c.postStep&postStepReset) != 0 || c.lastStep != (StepResult{}) || c.stepFaults != 0 || c.stepIRQTaken || c.stepIRQVector != 0 {
		t.Fatal("Restore did not clear transient step/reset state")
	}
	// Verify hooks, stepHook, and code window wiring were preserved.
	if c.commonCode != &common {
		t.Fatal("Restore replaced commonCode window pointer")
	}
	if !c.trackStep || c.stepHook == nil {
		t.Fatal("Restore cleared stepHook wiring")
	}
	_ = c.ReadDirect(SFR_P1)
	if hookCalls != 1 {
		t.Fatalf("SFR read hook calls = %d, want 1", hookCalls)
	}
}
