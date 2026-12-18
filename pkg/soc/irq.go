package soc

import "github.com/brennoo/rtl51/pkg/mcs51"

// PumpEX1IRQWithTracer asserts External Interrupt 1 (TCON.3 / IE1) when enabled, pending,
// and the DW8051 IE.EX1 mask bit are set, emitting a rising-edge TraceIRQ event when enabled.
func PumpEX1IRQWithTracer(cpu *mcs51.CPU, enabled, pending bool, tracer *Tracer, target string) {
	if !enabled || !pending {
		return
	}
	if (cpu.RawSFR(mcs51.SFR_IE) & (1 << 2)) == 0 {
		return
	}
	tcon := cpu.RawSFR(mcs51.SFR_TCON)
	if (tcon & (1 << 3)) != 0 {
		return
	}
	if target == "" {
		target = "ex1"
	}
	updateTCONIRQ(cpu, tcon|(1<<3), tracer, "assert", target, "EX1/IE1")
}

// PumpEX0IRQ drives External Interrupt 0 (TCON.1 / IE0) from an external active-low irq line (`pending == true`).
// In level-sensitive mode (TCON.0 IT0 == 0), IE0 mirrors pending and clears automatically when pending drops;
// in edge-sensitive mode (IT0 == 1), IE0 latches on false->true edges until cleared by vectoring/software.
func PumpEX0IRQ(cpu *mcs51.CPU, pending bool, prevPending *bool, tracer *Tracer, target string) {
	if cpu == nil {
		return
	}
	cpu.SetINT0Pin(!pending)
	wasPending := false
	if prevPending != nil {
		wasPending = *prevPending
		*prevPending = pending
	}
	tcon := cpu.RawSFR(mcs51.SFR_TCON)
	edgeMode := (tcon & 0x01) != 0
	if target == "" {
		target = "ex0"
	}

	if !edgeMode {
		if pending && (tcon&(1<<1)) == 0 {
			updateTCONIRQ(cpu, tcon|(1<<1), tracer, "assert", target, "EX0/IE0 level")
		} else if !pending && (tcon&(1<<1)) != 0 {
			updateTCONIRQ(cpu, tcon&^(1<<1), tracer, "deassert", target, "EX0/IE0 level")
		}
		return
	}

	if pending && !wasPending && (tcon&(1<<1)) == 0 {
		updateTCONIRQ(cpu, tcon|(1<<1), tracer, "assert", target, "EX0/IE0 edge")
	}
}

func updateTCONIRQ(cpu *mcs51.CPU, next byte, tracer *Tracer, op, target, detail string) {
	cpu.SetRawSFR(mcs51.SFR_TCON, next)
	if tracer.Enabled(TraceIRQ) {
		tracer.EmitCPU(TraceIRQ, cpu, TraceEvent{
			Op:       op,
			Target:   target,
			Addr:     uint32(mcs51.SFR_TCON),
			HasAddr:  true,
			Value:    uint32(next),
			HasValue: true,
			Detail:   detail,
		})
	}
}
