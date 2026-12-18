package soc

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestUARTConsolePolledAndIRQDrivenTX(t *testing.T) {
	// Polled TX with Timer 2 (T2CON=0x34, RCAP2=0xFFFF -> 80 cycles for 10-bit Mode 1 frame) and ES0=0.
	var pollCode [128]byte
	copy(pollCode[0x00:], []byte{0x02, 0x00, 0x30})
	copy(pollCode[mcs51.VecSerial:], []byte{0x05, 0x30, 0x32}) // INC 0x30; RETI
	copy(pollCode[0x30:], []byte{
		0x75, mcs51.SFR_T2CON, 0x34, // RCLK=1, TCLK=1, TR2=1
		0x75, mcs51.SFR_RCAP2H, 0xFF,
		0x75, mcs51.SFR_RCAP2L, 0xFF,
		0x75, mcs51.SFR_SCON, 0x50, // Mode 1, REN=1, TI=0
		0x75, mcs51.SFR_IE, 0x80, // EA=1, ES0=0
		0x75, mcs51.SFR_SBUF, 'P',
		0x30, 0x99, 0xFD, // JNB TI, $
		0xC2, 0x99, // CLR TI
		0x05, 0x31, // INC 0x31 (marks poll completion)
		0x80, 0xFE, // SJMP $
	})
	var pollOut bytes.Buffer
	pollCPU := mcs51.NewCPU(func(pc uint16) byte { return pollCode[pc] })
	pollUART := NewUARTConsole(&pollOut)
	pollUART.AttachCPU(pollCPU)
	for range 60 {
		pollCPU.Step()
	}
	if got := pollOut.String(); got != "P" {
		t.Fatalf("polled output = %q, want %q", got, "P")
	}
	if pollCPU.IRAM[0x30] != 0 {
		t.Fatalf("polled TX fired VecSerial %d times, want 0", pollCPU.IRAM[0x30])
	}
	if pollCPU.IRAM[0x31] != 1 {
		t.Fatalf("polled TX did not pass JNB TI, $: IRAM[0x31]=%d SCON=0x%02X", pollCPU.IRAM[0x31], pollCPU.RawSFR(mcs51.SFR_SCON))
	}
	if pollCPU.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
		t.Fatal("CLR TI did not clear SCON.1 after polled TX")
	}

	// IRQ-driven TX with Timer 2 (RCAP2=0xFFFF -> 80 cycles): TI stays 0 during shift, fires VecSerial once on completion.
	var irqCode [96]byte
	copy(irqCode[0x00:], []byte{0x02, 0x00, 0x30})
	copy(irqCode[mcs51.VecSerial:], []byte{
		0x30, 0x99, 0x04, // JNB TI, +4
		0xC2, 0x99, // CLR TI
		0xD2, 0x00, // SETB bit 0x00
		0x32,
	})
	copy(irqCode[0x30:], []byte{
		0x75, mcs51.SFR_T2CON, 0x34,
		0x75, mcs51.SFR_RCAP2H, 0xFF,
		0x75, mcs51.SFR_RCAP2L, 0xFF,
		0x75, mcs51.SFR_SCON, 0x50, // Mode 1, TI=0
		0x75, mcs51.SFR_IE, 0x90, // EA=1, ES0=1
		0xC2, 0x00,
		0x75, mcs51.SFR_SBUF, 'I',
		0x30, 0x00, 0xFD, // wait for ISR bit 0x00
		0x05, 0x31, // INC 0x31
		0x80, 0xFE,
	})
	var irqOut bytes.Buffer
	irqCPU := mcs51.NewCPU(func(pc uint16) byte { return irqCode[pc] })
	irqUART := NewUARTConsole(&irqOut)
	irqUART.AttachCPU(irqCPU)

	// Step right past MOV SBUF, #'I' (7 instructions); TI must still be 0 while shifting.
	for range 8 {
		irqCPU.Step()
	}
	if irqCPU.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
		t.Fatalf("TI asserted immediately on SBUF write: SCON=0x%02X", irqCPU.RawSFR(mcs51.SFR_SCON))
	}

	for range 60 {
		irqCPU.Step()
	}
	if got := irqOut.String(); got != "I" {
		t.Fatalf("irq-driven output = %q, want %q", got, "I")
	}
	if irqCPU.IRAM[0x31] != 1 {
		t.Fatalf("irq-driven TX did not resume after ISR: IRAM[0x31]=%d SCON=0x%02X", irqCPU.IRAM[0x31], irqCPU.RawSFR(mcs51.SFR_SCON))
	}
	if irqCPU.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
		t.Fatal("irq-driven ISR did not keep TI cleared")
	}
}

func TestUARTConsoleTXTimingModes(t *testing.T) {
	// Full-duplex: writing TX SBUF must not overwrite an unread RX byte in SBUF.
	t.Run("full_duplex_rx_preserved", func(t *testing.T) {
		var out bytes.Buffer
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		uart := NewUARTConsole(&out)
		uart.AttachCPU(cpu)
		cpu.WriteDirect(mcs51.SFR_SCON, 0x50) // Mode 1, REN=1
		uart.Send([]byte{'R'})
		uart.PumpRX(cpu)
		cpu.WriteDirect(mcs51.SFR_SBUF, 'T')
		if got := cpu.RawSFR(mcs51.SFR_SBUF); got != 'R' {
			t.Fatalf("RX SBUF clobbered by TX write: got 0x%02X, want 'R'", got)
		}
		if got := out.String(); got != "T" {
			t.Fatalf("TX output = %q, want %q", got, "T")
		}
	})

	cases := []struct {
		name       string
		setup      func(*mcs51.CPU)
		wantCycles uint64
		neverTI    bool
	}{
		{
			name: "mode0_sm2_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_SCON, 0x00)
			},
			wantCycles: 24,
		},
		{
			name: "mode0_sm2_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_SCON, 0x20)
			},
			wantCycles: 8,
		},
		{
			name: "mode1_t2_rtlplayground_115200",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x34)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xDF)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 2640, // 10 * 8 * 33
		},
		{
			name: "mode1_t2_vendor_57600",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x34)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xBD)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 5360, // 10 * 8 * 67
		},
		{
			name: "mode1_t1_smod0_0_t1m_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40) // TR1=1
				c.WriteDirect(mcs51.SFR_CKCON, 0x01)
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 960, // 10 * 32 * 3 * 1
		},
		{
			name: "mode1_t1_smod0_1_t1m_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40)
				c.WriteDirect(mcs51.SFR_CKCON, 0x01)
				c.WriteDirect(mcs51.SFR_PCON, 0xB0) // SMOD0=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 480, // 10 * 16 * 3 * 1
		},
		{
			name: "mode1_t1_smod0_0_t1m_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40)
				c.WriteDirect(mcs51.SFR_CKCON, 0x11) // T1M=1
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 320, // 10 * 32 * 1 * 1
		},
		{
			name: "mode1_t1_smod0_1_t1m_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40)
				c.WriteDirect(mcs51.SFR_CKCON, 0x11) // T1M=1
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 160, // 10 * 16 * 1 * 1
		},
		{
			name: "mode2_smod0_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x90)
			},
			wantCycles: 176, // 11 * 16
		},
		{
			name: "mode2_smod0_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)
				c.WriteDirect(mcs51.SFR_SCON, 0x90)
			},
			wantCycles: 88, // 11 * 8
		},
		{
			name: "mode3_t2_11bit",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x34)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_SCON, 0xD0)
			},
			wantCycles: 88, // 11 * 8 * 1
		},
		{
			name: "mode1_t2_stopped",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x30) // TR2=0
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			neverTI: true,
		},
		{
			name: "mode1_t1_stopped",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20) // TR1=0
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x10)
				c.WriteDirect(mcs51.SFR_PCON, 0x80)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			neverTI: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cpu := mcs51.NewCPU(func(uint16) byte { return 0 }) // NOPs (1 cycle each)
			uart := NewUARTConsole(nil)
			uart.AttachCPU(cpu)
			tc.setup(cpu)
			cpu.WriteDirect(mcs51.SFR_SBUF, 'X')

			if tc.neverTI {
				for range 200 {
					cpu.Step()
					if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
						t.Fatalf("TI set with stopped baud timer at cycle %d", cpu.Cycles)
					}
				}
				return
			}

			for range tc.wantCycles - 1 {
				cpu.Step()
				if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
					t.Fatalf("TI set early at cycle %d, want %d", cpu.Cycles, tc.wantCycles)
				}
			}
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
				t.Fatalf("TI not set after %d cycles", tc.wantCycles)
			}
		})
	}
}

func TestUARTConsoleRXCooldownAndReset(t *testing.T) {
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	uart := NewUARTConsole(nil)
	uart.AttachCPU(cpu)

	if cpu.RawSFR(mcs51.SFR_SCON) != 0x00 {
		t.Fatalf("initial SCON = 0x%02X, want 0x00", cpu.RawSFR(mcs51.SFR_SCON))
	}

	uart.Send([]byte("AB"))
	if !uart.Pending() {
		t.Fatal("Pending = false after Send")
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'A' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("first RX byte not latched: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}

	// Clearing RI arms the 2000-step cooldown before 'B' can latch.
	cpu.WriteDirect(mcs51.SFR_SCON, cpu.RawSFR(mcs51.SFR_SCON)&^0x01)
	for range uartRXCooldownSteps {
		uart.PumpRX(cpu)
		if cpu.RawSFR(mcs51.SFR_SCON)&0x01 != 0 {
			t.Fatal("next RX byte latched before rxCooldown elapsed")
		}
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'B' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("second RX byte did not latch after cooldown: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}
	if uart.Pending() {
		t.Fatal("Pending = true after draining queue")
	}

	// Reset clears pending RX data, active cooldown, active TX countdown, and restores SCON = 0x00.
	cpu.WriteDirect(mcs51.SFR_SCON, 0x50) // clears RI (arms cooldown) and sets Mode 1 + REN
	cpu.WriteDirect(mcs51.SFR_T2CON, 0x34)
	cpu.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
	cpu.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
	cpu.WriteDirect(mcs51.SFR_SBUF, 'X')
	uart.Send([]byte("stale"))
	cpu.Reset()
	uart.Reset(cpu)
	if uart.Pending() {
		t.Fatal("Pending = true after Reset")
	}
	if cpu.RawSFR(mcs51.SFR_SCON) != 0x00 {
		t.Fatalf("SCON after Reset = 0x%02X, want 0x00", cpu.RawSFR(mcs51.SFR_SCON))
	}
	for range 100 {
		cpu.Step()
	}
	if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
		t.Fatalf("in-flight TX survived Reset: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
	}
	uart.Send([]byte{'Z'})
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'Z' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("cooldown survived Reset: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}
}

func TestUARTConsoleTXPreservedWhenTimerInitiallyStopped(t *testing.T) {
	t.Run("timer2_started_subsequent_to_sbuf_write", func(t *testing.T) {
		// Firmware writes SBUF when Timer 2 is stopped (TR2=0), then starts TR2.
		// TX countdown must be preserved and TI asserted 80 cycles after TR2=1.
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 }) // NOPs
		uart := NewUARTConsole(nil)
		uart.AttachCPU(cpu)

		cpu.WriteDirect(mcs51.SFR_SCON, 0x50)  // Mode 1
		cpu.WriteDirect(mcs51.SFR_T2CON, 0x30) // TCLK=1, RCLK=1, TR2=0 (stopped)
		cpu.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
		cpu.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)

		cpu.WriteDirect(mcs51.SFR_SBUF, 'A')

		// Step with TR2=0: TX countdown does not advance, TI remains 0.
		for range 50 {
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
				t.Fatalf("TI asserted while TR2=0: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
			}
		}

		// Subsequent start of Timer 2: TR2=1.
		cpu.WriteDirect(mcs51.SFR_T2CON, 0x34)

		// 80 cycles required for 10-bit Mode 1 frame with RCAP2=0xFFFF.
		for range 79 {
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
				t.Fatalf("TI asserted prematurely at cycle %d", cpu.Cycles)
			}
		}
		cpu.Step()
		if cpu.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
			t.Fatalf("TI not asserted 80 cycles after TR2=1: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
		}
	})

	t.Run("timer1_started_subsequent_to_sbuf_write", func(t *testing.T) {
		// Firmware writes SBUF when Timer 1 is stopped (TR1=0), then starts TR1.
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		uart := NewUARTConsole(nil)
		uart.AttachCPU(cpu)

		cpu.WriteDirect(mcs51.SFR_SCON, 0x50)  // Mode 1
		cpu.WriteDirect(mcs51.SFR_TMOD, 0x20)  // Timer 1 Mode 2 auto-reload
		cpu.WriteDirect(mcs51.SFR_TH1, 0xFF)   // reload 0xFF -> 1 tick per overflow
		cpu.WriteDirect(mcs51.SFR_CKCON, 0x10) // T1M=1 -> clk/4 (1 cycle per tick)
		cpu.WriteDirect(mcs51.SFR_PCON, 0x80)  // SMOD0=1 -> 16 ovf per bit
		// 10 * 16 * 1 * 1 = 160 cycles total.
		// TCON left at 0x00 (TR1=0).

		cpu.WriteDirect(mcs51.SFR_SBUF, 'B')

		// Step with TR1=0: TX countdown does not advance.
		for range 50 {
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
				t.Fatalf("TI asserted while TR1=0: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
			}
		}

		// Subsequent start of Timer 1: TR1=1.
		cpu.WriteDirect(mcs51.SFR_TCON, 0x40)

		for range 159 {
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
				t.Fatalf("TI asserted prematurely at cycle %d", cpu.Cycles)
			}
		}
		cpu.Step()
		if cpu.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
			t.Fatalf("TI not asserted 160 cycles after TR1=1: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
		}
	})

	t.Run("unsupported_baud_fallback_immediate_ti", func(t *testing.T) {
		// If baud timer cannot run (e.g. Timer 1 in Mode 3), fallback immediately asserts TI.
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		uart := NewUARTConsole(nil)
		uart.AttachCPU(cpu)

		cpu.WriteDirect(mcs51.SFR_SCON, 0x50) // Mode 1
		cpu.WriteDirect(mcs51.SFR_TMOD, 0x30) // Timer 1 Mode 3 (halted)

		cpu.WriteDirect(mcs51.SFR_SBUF, 'C')
		if cpu.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
			t.Fatalf("unsupported baud mode did not fall back to immediate TI: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
		}
	})
}
