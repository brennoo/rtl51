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
	next := tcon | (1 << 3)
	cpu.SetRawSFR(mcs51.SFR_TCON, next)
	if tracer.Enabled(TraceIRQ) {
		if target == "" {
			target = "ex1"
		}
		tracer.EmitCPU(TraceIRQ, cpu, TraceEvent{
			Op:       "assert",
			Target:   target,
			Addr:     uint32(mcs51.SFR_TCON),
			HasAddr:  true,
			Value:    uint32(next),
			HasValue: true,
			Detail:   "EX1/IE1",
		})
	}
}
