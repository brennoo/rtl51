package soc

import "github.com/brennoo/rtl51/pkg/mcs51"

// PumpEX0IRQ drives External Interrupt 0 (int0_n / TCON.1 IE0) from an external active-low irq line
// (`pending == true`). Level-sensitive tracking and falling-edge latching are handled by cpu.SetINT0Pin.
func PumpEX0IRQ(cpu *mcs51.CPU, pending bool, tracer *Tracer, target string) {
	if cpu == nil || pending == cpu.INT0Low() {
		return
	}
	if !tracer.Enabled(TraceIRQ) {
		cpu.SetINT0Pin(!pending)
		return
	}
	if target == "" {
		target = "ex0"
	}
	before := cpu.EffectiveTCON()
	cpu.SetINT0Pin(!pending)
	after := cpu.EffectiveTCON()
	traceTCONIRQDelta(cpu, before, after, 1<<1, 0x01, tracer, target, "EX0/IE0")
}

func traceTCONIRQDelta(cpu *mcs51.CPU, before, after, ieMask, itMask byte, tracer *Tracer, target, prefix string) {
	if (before^after)&ieMask == 0 {
		return
	}
	op := "deassert"
	detail := prefix + " level"
	if after&ieMask != 0 {
		op = "assert"
		if after&itMask != 0 {
			detail = prefix + " edge"
		}
	}
	tracer.EmitCPU(TraceIRQ, cpu, TraceEvent{
		Op:       op,
		Target:   target,
		Addr:     uint32(mcs51.SFR_TCON),
		HasAddr:  true,
		Value:    uint32(after),
		HasValue: true,
		Detail:   detail,
	})
}
