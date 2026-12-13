package soc

import (
	"bytes"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestPumpEX0IRQLevelAndEdgeModes(t *testing.T) {
	t.Run("level_sensitive_IT0_0", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceIRQ, TraceText)
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		cpu.SetRawSFR(mcs51.SFR_TCON, 0x20) // IT0 = 0
		var prev bool

		// false -> true asserts TCON.1 and emits TraceIRQ assert.
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 {
			t.Fatalf("after assert TCON = 0x%02X, want 0x22", got)
		}
		if !strings.Contains(buf.String(), "assert test-ex0") {
			t.Fatalf("expected assert trace, got %q", buf.String())
		}

		// Held pending stays asserted without duplicate trace lines.
		buf.Reset()
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 || buf.Len() != 0 {
			t.Fatalf("held high: TCON=0x%02X buf=%q", got, buf.String())
		}

		// true -> false deasserts TCON.1 and emits TraceIRQ deassert.
		PumpEX0IRQ(cpu, false, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x20 {
			t.Fatalf("after deassert TCON = 0x%02X, want 0x20", got)
		}
		if !strings.Contains(buf.String(), "deassert test-ex0") {
			t.Fatalf("expected deassert trace, got %q", buf.String())
		}

		// false -> true reasserts.
		buf.Reset()
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 || !strings.Contains(buf.String(), "assert test-ex0") {
			t.Fatalf("reassert: TCON=0x%02X buf=%q", got, buf.String())
		}
	})

	t.Run("edge_sensitive_IT0_1", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceIRQ, TraceText)
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		cpu.SetRawSFR(mcs51.SFR_TCON, 0x01) // IT0 = 1
		var prev bool

		// Rising pending edge (false -> true) latches IE0 once.
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x03 {
			t.Fatalf("edge assert TCON = 0x%02X, want 0x03", got)
		}
		if !strings.Contains(buf.String(), "assert test-ex0") {
			t.Fatalf("expected assert trace, got %q", buf.String())
		}

		// Clearing IE0 (as vectoring does) while line remains pending must NOT re-latch.
		buf.Reset()
		cpu.SetRawSFR(mcs51.SFR_TCON, 0x01)
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x01 || buf.Len() != 0 {
			t.Fatalf("steady pending re-latched: TCON=0x%02X buf=%q", got, buf.String())
		}

		// Dropping pending does NOT clear a latched IE0 in edge mode.
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		cpu.SetRawSFR(mcs51.SFR_TCON, 0x03)
		PumpEX0IRQ(cpu, false, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x03 {
			t.Fatalf("edge mode cleared latched IE0 on pending drop: TCON=0x%02X", got)
		}

		// New false -> true edge after pending dropped asserts again.
		cpu.SetRawSFR(mcs51.SFR_TCON, 0x01)
		PumpEX0IRQ(cpu, true, &prev, tr, "test-ex0")
		if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x03 {
			t.Fatalf("second edge did not latch IE0: TCON=0x%02X", got)
		}
	})
}
