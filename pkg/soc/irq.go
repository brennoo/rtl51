package soc

import "github.com/brennoo/rtl51/pkg/mcs51"

// PumpEX1IRQ asserts External Interrupt 1 (TCON.3 / IE1) when enabled and pending are true and
// the DW8051 IE.EX1 mask bit is set.
func PumpEX1IRQ(cpu *mcs51.CPU, enabled, pending bool) {
	if !enabled || !pending {
		return
	}
	if (cpu.RawSFR(mcs51.SFR_IE) & (1 << 2)) == 0 {
		return
	}
	cpu.SetRawSFR(mcs51.SFR_TCON, cpu.RawSFR(mcs51.SFR_TCON)|(1<<3))
}
