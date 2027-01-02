package mcs51

import "errors"

// Snapshot is an opaque, immutable capture of a DW8051 CPU's architectural and
// hidden internal state. Multiple goroutines may share a single *Snapshot for
// concurrent read-only Restore calls.
type Snapshot struct {
	pc                 uint16
	cycles             uint64
	iram               [256]byte
	sfr                [128]byte
	xdata              [65536]byte
	irqActiveMask      byte
	irqInhibit         bool
	clk12              uint32
	serial0TXRemaining uint64
	serial0TXSkipStep  bool
	int0Low            bool
	int1Low            bool
	pfiPin             bool
	halted             bool
}

// Snapshot captures the CPU's state (all fields covered by WriteStateHash)
// without disturbing hooks, callbacks, or code windows.
func (c *CPU) Snapshot() *Snapshot {
	return &Snapshot{
		pc:                 c.PC,
		cycles:             c.Cycles,
		iram:               c.IRAM,
		sfr:                c.SFR,
		xdata:              c.XDATA,
		irqActiveMask:      c.irqActiveMask,
		irqInhibit:         c.irqInhibit,
		clk12:              c.clk12,
		serial0TXRemaining: c.serial0TXRemaining,
		serial0TXSkipStep:  c.serial0TXSkipStep,
		int0Low:            c.int0Low,
		int1Low:            c.int1Low,
		pfiPin:             c.pfiPin,
		halted:             c.halted,
	}
}

// Restore copies s back into c and clears transient step-observer/reset flags and edge state,
// leaving all hooks, callbacks, code windows, step-hook wiring, and edge-map slices untouched.
func (c *CPU) Restore(s *Snapshot) error {
	if s == nil {
		return errors.New("mcs51: cannot restore nil snapshot")
	}
	c.PC = s.pc
	c.Cycles = s.cycles
	c.IRAM = s.iram
	c.SFR = s.sfr
	c.XDATA = s.xdata
	c.irqActiveMask = s.irqActiveMask
	c.irqInhibit = s.irqInhibit
	c.clk12 = s.clk12
	c.serial0TXRemaining = s.serial0TXRemaining
	c.serial0TXSkipStep = s.serial0TXSkipStep
	c.int0Low = s.int0Low
	c.int1Low = s.int1Low
	c.pfiPin = s.pfiPin
	c.halted = s.halted
	c.postStep &^= postStepReset
	c.lastStep = StepResult{}
	c.stepFaults = 0
	c.stepIRQTaken = false
	c.stepIRQVector = 0
	c.ResetEdgeState()
	return nil
}
