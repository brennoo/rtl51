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

	t.Run("back_to_back_irq_tx_timer2", func(t *testing.T) {
		var code [512]byte
		copy(code[0x00:], []byte{0x02, 0x00, 0x30})
		copy(code[mcs51.VecSerial:], []byte{0x02, 0x00, 0x50})
		copy(code[0x30:], []byte{
			0x75, mcs51.SFR_T2CON, 0x34,
			0x75, mcs51.SFR_RCAP2H, 0xFF,
			0x75, mcs51.SFR_RCAP2L, 0xFF,
			0x75, mcs51.SFR_SCON, 0x50,
			0x75, mcs51.SFR_IE, 0x90,
			0x75, mcs51.SFR_SBUF, '1',
			0x02, 0x00, 0x60, // LJMP 0x0060 (NOP slide)
		})
		copy(code[0x50:], []byte{
			0xC2, 0x99, // CLR TI
			0x05, 0x30, // INC 0x30
			0xE5, 0x30, // MOV A, 0x30
			0xB4, 0x01, 0x03, // CJNE A, #1, 0x5C
			0x75, mcs51.SFR_SBUF, '2', // 3 cyc (skipStep consumed)
			0x32, // RETI (4 cyc -> 76 left)
		})
		var out bytes.Buffer
		c := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
		u := NewUARTConsole(&out)
		u.AttachCPU(c)

		for range 7 { // LJMP 0x30 + 6 MOVs
			c.Step()
		}
		if out.String() != "1" || c.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
			t.Fatalf("after first SBUF write: out=%q SCON=0x%02X", out.String(), c.RawSFR(mcs51.SFR_SCON))
		}
		for range 100 {
			c.Step()
			if c.IRAM[0x30] == 1 && c.PC >= 0x60 {
				break
			}
		}
		if out.String() != "12" || c.IRAM[0x30] != 1 || c.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
			t.Fatalf("after first ISR RETI: out=%q [0x30]=%d SCON=0x%02X PC=0x%04X",
				out.String(), c.IRAM[0x30], c.RawSFR(mcs51.SFR_SCON), c.PC)
		}
		for i := range 75 {
			c.Step()
			if c.RawSFR(mcs51.SFR_SCON)&0x02 != 0 || c.IRAM[0x30] != 1 {
				t.Fatalf("second byte asserted TI early on NOP %d: SCON=0x%02X [0x30]=%d",
					i+1, c.RawSFR(mcs51.SFR_SCON), c.IRAM[0x30])
			}
		}
		c.Step() // 76th NOP completes TX (final cycle defers)
		if c.RawSFR(mcs51.SFR_SCON)&0x02 == 0 || c.PC == mcs51.VecSerial {
			t.Fatalf("76th NOP: SCON=0x%02X PC=0x%04X; want TI=1 deferred", c.RawSFR(mcs51.SFR_SCON), c.PC)
		}
		if dt := c.Step(); dt != 5 || c.PC != mcs51.VecSerial {
			t.Fatalf("77th NOP: dt=%d PC=0x%04X; want dt=5 PC=0x%04X", dt, c.PC, mcs51.VecSerial)
		}
		for range 6 { // LJMP, CLR TI, INC, MOV A, CJNE, RETI
			c.Step()
		}
		if c.IRAM[0x30] != 2 || c.RawSFR(mcs51.SFR_SCON)&0x02 != 0 || out.String() != "12" {
			t.Fatalf("after second ISR: [0x30]=%d SCON=0x%02X out=%q", c.IRAM[0x30], c.RawSFR(mcs51.SFR_SCON), out.String())
		}
		for range 50 {
			c.Step()
		}
		if c.IRAM[0x30] != 2 || c.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
			t.Fatalf("spurious re-entry after second TX: [0x30]=%d SCON=0x%02X", c.IRAM[0x30], c.RawSFR(mcs51.SFR_SCON))
		}
	})

	t.Run("shared_vector_ri_and_ti_simultaneous", func(t *testing.T) {
		var code [256]byte
		copy(code[0x00:], []byte{0x02, 0x00, 0x30})
		copy(code[mcs51.VecSerial:], []byte{0x02, 0x00, 0x50})
		copy(code[0x30:], []byte{
			0x05, 0x31, // INC 0x31 (2 cyc)
			0x80, 0xFC, // SJMP 0x0030 (3 cyc)
		})
		copy(code[0x50:], []byte{
			0x30, 0x98, 0x06, // JNB RI, 0x59
			0x85, mcs51.SFR_SBUF, 0x32, // MOV 0x32, SBUF
			0xC2, 0x98, // CLR RI
			0x32,       // RETI
			0xC2, 0x99, // CLR TI
			0x05, 0x33, // INC 0x33
			0x32, // RETI
		})
		var out bytes.Buffer
		c := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
		u := NewUARTConsole(&out)
		u.AttachCPU(c)
		c.WriteDirect(mcs51.SFR_T2CON, 0x34)
		c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
		c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
		c.WriteDirect(mcs51.SFR_SCON, 0x50)
		c.WriteDirect(mcs51.SFR_IE, 0x90)
		c.Step() // LJMP 0x0030
		c.WriteDirect(mcs51.SFR_SBUF, 'T')

		for range 32 { // 16 * (INC + SJMP) = 80 cycles; final cycle sets TI=1
			c.Step()
		}
		if c.RawSFR(mcs51.SFR_SCON)&0x02 == 0 || c.PC != 0x0030 {
			t.Fatalf("after 80 cycles: SCON=0x%02X PC=0x%04X; want TI=1 PC=0x0030", c.RawSFR(mcs51.SFR_SCON), c.PC)
		}
		u.Send([]byte{'R'})
		u.PumpRX(c)
		if c.RawSFR(mcs51.SFR_SCON)&0x03 != 0x03 {
			t.Fatalf("expected RI|TI set: SCON=0x%02X", c.RawSFR(mcs51.SFR_SCON))
		}

		c.Step() // INC 0x31 -> vectors to VecSerial
		if c.IRAM[0x31] != 17 || c.PC != mcs51.VecSerial {
			t.Fatalf("entry #1: [0x31]=%d PC=0x%04X", c.IRAM[0x31], c.PC)
		}
		for range 5 { // LJMP, JNB RI, MOV 0x32,SBUF, CLR RI, RETI
			c.Step()
		}
		if c.IRAM[0x32] != 'R' || c.RawSFR(mcs51.SFR_SCON)&0x03 != 0x02 || c.IRAM[0x33] != 0 || c.PC != 0x0032 {
			t.Fatalf("after ISR #1: [0x32]=0x%02X SCON=0x%02X [0x33]=%d PC=0x%04X",
				c.IRAM[0x32], c.RawSFR(mcs51.SFR_SCON), c.IRAM[0x33], c.PC)
		}
		c.Step() // SJMP 0x0030 (RETI hold-off) -> re-enters VecSerial for TI
		if c.PC != mcs51.VecSerial {
			t.Fatalf("expected re-entry on remaining TI: PC=0x%04X", c.PC)
		}
		for range 5 { // LJMP, JNB RI taken, CLR TI, INC 0x33, RETI
			c.Step()
		}
		if c.IRAM[0x33] != 1 || c.RawSFR(mcs51.SFR_SCON)&0x03 != 0 || out.String() != "T" || c.PC != 0x0030 {
			t.Fatalf("after ISR #2: [0x33]=%d SCON=0x%02X out=%q PC=0x%04X",
				c.IRAM[0x33], c.RawSFR(mcs51.SFR_SCON), out.String(), c.PC)
		}
		for range 10 {
			c.Step()
		}
		if c.IRAM[0x33] != 1 || c.RawSFR(mcs51.SFR_SCON)&0x03 != 0 {
			t.Fatalf("spurious re-entry: [0x33]=%d SCON=0x%02X", c.IRAM[0x33], c.RawSFR(mcs51.SFR_SCON))
		}
	})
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
			name: "mode1_t2_ignores_smod0_and_t2m",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x34)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xDF)
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1
				c.WriteDirect(mcs51.SFR_CKCON, 0x21) // T2M=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 2640, // 10 * 8 * 33 (SMOD0 and T2M ignored)
		},
		{
			name: "mode1_t2_tclk_only",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x14) // TCLK=1, RCLK=0, TR2=1
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 80, // 10 * 8 * 1
		},
		{
			name: "mode1_t2_rclk_only_uses_t1_for_tx",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x24) // RCLK=1, TCLK=0, TR2=1
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40)  // TR1=1
				c.WriteDirect(mcs51.SFR_CKCON, 0x11) // T1M=1
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			wantCycles: 160, // 10 * 16 * 1 * 1 (Timer 1 clocks TX)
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

func TestUARTConsoleRXTimingModes(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(*mcs51.CPU)
		clearSCON  byte
		wantCycles uint64
	}{
		{
			name: "mode0_sm2_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_SCON, 0x10) // Mode 0, REN=1
			},
			clearSCON:  0x10,
			wantCycles: 24,
		},
		{
			name: "mode0_sm2_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_SCON, 0x30) // Mode 0, SM2=1, REN=1
			},
			clearSCON:  0x30,
			wantCycles: 8,
		},
		{
			name: "mode1_t2_rclk_only_rcap_ffff",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x24) // RCLK=1, TCLK=0, TR2=1
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				// Configure Timer 1 differently to confirm RX follows RCLK, not TCLK.
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x01)
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 80, // 10 * 8 * 1
		},
		{
			name: "mode1_t2_rtlplayground_115200",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x24)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xDF)
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1 (ignored by T2)
				c.WriteDirect(mcs51.SFR_CKCON, 0x21) // T2M=1 (ignored by T2)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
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
			clearSCON:  0x50,
			wantCycles: 5360, // 10 * 8 * 67
		},
		{
			name: "mode1_t2_tclk_only_uses_t1_for_rx",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x14) // TCLK=1, RCLK=0, TR2=1
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_TCON, 0x40)
				c.WriteDirect(mcs51.SFR_CKCON, 0x11) // T1M=1
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 160, // 10 * 16 * 1 * 1 (Timer 1 clocks RX while TCLK clocks TX at 80)
		},
		{
			name: "mode1_t1_smod0_0_t1m_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x01)
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 960,
		},
		{
			name: "mode1_t1_smod0_1_t1m_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x01)
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 480,
		},
		{
			name: "mode1_t1_smod0_0_t1m_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x11)
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 320,
		},
		{
			name: "mode1_t1_smod0_1_t1m_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_TMOD, 0x20)
				c.WriteDirect(mcs51.SFR_TH1, 0xFF)
				c.WriteDirect(mcs51.SFR_CKCON, 0x11)
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 160,
		},
		{
			name: "mode2_smod0_0",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_PCON, 0x30)
				c.WriteDirect(mcs51.SFR_SCON, 0x90)
			},
			clearSCON:  0x90,
			wantCycles: 176,
		},
		{
			name: "mode2_smod0_1",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_PCON, 0xB0)
				c.WriteDirect(mcs51.SFR_SCON, 0x90)
			},
			clearSCON:  0x90,
			wantCycles: 88,
		},
		{
			name: "mode3_t2_rclk_11bit",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x24)
				c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
				c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF)
				c.WriteDirect(mcs51.SFR_SCON, 0xD0)
			},
			clearSCON:  0xD0,
			wantCycles: 88,
		},
		{
			name: "unsupported_t2_external_counter_immediate",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x26) // RCLK=1, C/T2=1
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 0,
		},
		{
			name: "unsupported_t1_mode3_immediate",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_T2CON, 0x00) // RCLK=0
				c.WriteDirect(mcs51.SFR_TMOD, 0x30)  // Timer 1 Mode 3 (halted)
				c.WriteDirect(mcs51.SFR_SCON, 0x50)
			},
			clearSCON:  0x50,
			wantCycles: 0,
		},
		{
			name: "mode_change_on_ri_clear_uses_new_mode",
			setup: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_PCON, 0xB0) // SMOD0=1
				c.WriteDirect(mcs51.SFR_SCON, 0x10) // Mode 0 (24 cycles)
			},
			clearSCON:  0x90, // switch to Mode 2 (88 cycles with SMOD0=1) while clearing RI
			wantCycles: 88,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cpu := mcs51.NewCPU(func(uint16) byte { return 0 }) // NOPs (1 cycle each)
			uart := NewUARTConsole(nil)
			uart.AttachCPU(cpu)
			tc.setup(cpu)

			uart.Send([]byte("AB"))
			uart.PumpRX(cpu)
			if cpu.RawSFR(mcs51.SFR_SBUF) != 'A' || cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 {
				t.Fatalf("first RX byte not latched: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
			}

			// Clear RI (1 -> 0) to arm baud-derived cooldown.
			cpu.WriteDirect(mcs51.SFR_SCON, tc.clearSCON)
			start := cpu.Cycles
			for cpu.Cycles-start < tc.wantCycles {
				uart.PumpRX(cpu)
				if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 {
					t.Fatalf("second RX byte latched early at +%d cycles, want %d", cpu.Cycles-start, tc.wantCycles)
				}
				cpu.Step()
			}
			uart.PumpRX(cpu)
			if cpu.RawSFR(mcs51.SFR_SBUF) != 'B' || cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 {
				t.Fatalf("second RX byte did not latch at +%d cycles: SBUF=0x%02X SCON=0x%02X", cpu.Cycles-start, cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
			}
		})
	}

	// Verify TX uses TCLK while RX uses RCLK simultaneously on the same CPU.
	t.Run("split_tclk_tx_and_rclk_rx", func(t *testing.T) {
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		uart := NewUARTConsole(nil)
		uart.AttachCPU(cpu)
		cpu.WriteDirect(mcs51.SFR_T2CON, 0x14) // TCLK=1, RCLK=0, TR2=1
		cpu.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
		cpu.WriteDirect(mcs51.SFR_RCAP2L, 0xFF) // TX = 80 cycles
		cpu.WriteDirect(mcs51.SFR_TMOD, 0x20)
		cpu.WriteDirect(mcs51.SFR_TH1, 0xFF)
		cpu.WriteDirect(mcs51.SFR_TCON, 0x40)
		cpu.WriteDirect(mcs51.SFR_CKCON, 0x11) // T1M=1
		cpu.WriteDirect(mcs51.SFR_PCON, 0xB0)  // SMOD0=1 -> RX = 160 cycles
		cpu.WriteDirect(mcs51.SFR_SCON, 0x50)

		uart.Send([]byte("AB"))
		uart.PumpRX(cpu)
		cpu.WriteDirect(mcs51.SFR_SCON, 0x50) // clears RI -> RX cooldown 160 cycles
		cpu.WriteDirect(mcs51.SFR_SBUF, 'T')  // TX countdown 80 cycles

		for range 80 {
			uart.PumpRX(cpu)
			cpu.Step()
		}
		if cpu.RawSFR(mcs51.SFR_SCON)&sconTI == 0 {
			t.Fatal("TX TI did not assert after 80 cycles (TCLK)")
		}
		if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 {
			t.Fatal("RX RI asserted early after 80 cycles; expected 160 (RCLK)")
		}
		for range 80 {
			uart.PumpRX(cpu)
			cpu.Step()
		}
		uart.PumpRX(cpu)
		if cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 || cpu.RawSFR(mcs51.SFR_SBUF) != 'B' {
			t.Fatalf("RX byte 'B' did not latch after 160 cycles: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
		}
	})
}

func TestUARTConsoleRXCooldownAndReset(t *testing.T) {
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	uart := NewUARTConsole(nil)
	uart.AttachCPU(cpu)

	if cpu.RawSFR(mcs51.SFR_SCON) != 0x00 {
		t.Fatalf("initial SCON = 0x%02X, want 0x00", cpu.RawSFR(mcs51.SFR_SCON))
	}

	// Bytes queued while REN (SCON.4) == 0 stay buffered without setting RI or overwriting SBUF.
	uart.Send([]byte("AB"))
	if !uart.Pending() {
		t.Fatal("Pending = false after Send")
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 || cpu.RawSFR(mcs51.SFR_SBUF) != 0 || !uart.Pending() {
		t.Fatalf("RX delivered with SCON=0x00 (REN=0): SBUF=0x%02X SCON=0x%02X pending=%v",
			cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON), uart.Pending())
	}
	cpu.WriteDirect(mcs51.SFR_SCON, 0x40) // Mode 1, REN=0
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 || cpu.RawSFR(mcs51.SFR_SBUF) != 0 || !uart.Pending() {
		t.Fatalf("RX delivered with SCON=0x40 (REN=0): SBUF=0x%02X SCON=0x%02X pending=%v",
			cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON), uart.Pending())
	}

	// Enabling REN delivers the preserved first byte 'A'.
	cpu.WriteDirect(mcs51.SFR_T2CON, 0x34)
	cpu.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
	cpu.WriteDirect(mcs51.SFR_RCAP2L, 0xFF) // 80 cycles/frame
	cpu.WriteDirect(mcs51.SFR_SCON, 0x50)   // Mode 1, REN=1
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'A' || cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 {
		t.Fatalf("first RX byte not latched after REN=1: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}

	// Clearing RI arms the 80-cycle baud cooldown before 'B' can latch.
	cpu.WriteDirect(mcs51.SFR_SCON, 0x50)
	for range 80 {
		uart.PumpRX(cpu)
		if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 {
			t.Fatalf("next RX byte latched before cooldown elapsed at cycle %d", cpu.Cycles)
		}
		cpu.Step()
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'B' || cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 {
		t.Fatalf("second RX byte did not latch after cooldown: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}
	if uart.Pending() {
		t.Fatal("Pending = true after draining queue")
	}

	// Cooldown is invariant to instruction cycle length (Idle, 1-cycle NOP, 3-cycle SJMP $).
	for _, mode := range []struct {
		name string
		code []byte
		pcon byte
	}{
		{name: "nop_1cyc", code: []byte{0x00}, pcon: 0x30},
		{name: "idle_1cyc", code: []byte{0x00}, pcon: 0x31},
		{name: "sjmp_3cyc", code: []byte{0x80, 0xFE}, pcon: 0x30},
	} {
		t.Run("pacing_invariant/"+mode.name, func(t *testing.T) {
			c := mcs51.NewCPU(func(pc uint16) byte { return mode.code[int(pc)%len(mode.code)] })
			u := NewUARTConsole(nil)
			u.AttachCPU(c)
			c.WriteDirect(mcs51.SFR_T2CON, 0x34)
			c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
			c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF) // 80 cycles
			c.WriteDirect(mcs51.SFR_PCON, mode.pcon)
			c.WriteDirect(mcs51.SFR_SCON, 0x50)
			u.Send([]byte("12"))
			u.PumpRX(c)
			c.WriteDirect(mcs51.SFR_SCON, 0x50) // clears RI at cycle 0
			var latchedAt uint64
			for range 120 {
				u.PumpRX(c)
				if c.RawSFR(mcs51.SFR_SCON)&sconRI != 0 {
					latchedAt = c.Cycles
					break
				}
				c.Step()
			}
			if latchedAt < 80 || latchedAt >= 83 {
				t.Fatalf("%s latched at cycle %d, want in [80, 82]", mode.name, latchedAt)
			}
		})
	}

	// Reset clears pending RX data, active cooldown, active TX countdown, and restores SCON = 0x00.
	cpu.WriteDirect(mcs51.SFR_T2CON, 0x34)
	cpu.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
	cpu.WriteDirect(mcs51.SFR_RCAP2L, 0xBD) // 5360 cycles
	cpu.WriteDirect(mcs51.SFR_SCON, 0x50)   // clears RI (arms long cooldown) and sets Mode 1 + REN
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
	if cpu.RawSFR(mcs51.SFR_SCON)&sconTI != 0 {
		t.Fatalf("in-flight TX survived Reset: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
	}
	uart.Send([]byte{'Z'})
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SCON)&sconRI != 0 || !uart.Pending() {
		t.Fatalf("RX delivered while SCON=0x00 after Reset: SCON=0x%02X pending=%v", cpu.RawSFR(mcs51.SFR_SCON), uart.Pending())
	}
	cpu.WriteDirect(mcs51.SFR_SCON, 0x50) // enable REN
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'Z' || cpu.RawSFR(mcs51.SFR_SCON)&sconRI == 0 {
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

	t1Mode2Setup := func(c *mcs51.CPU, tmod byte) {
		c.WriteDirect(mcs51.SFR_SCON, 0x50)
		c.WriteDirect(mcs51.SFR_TMOD, tmod)
		c.WriteDirect(mcs51.SFR_TH1, 0xFF)
		c.WriteDirect(mcs51.SFR_CKCON, 0x10) // T1M=1
		c.WriteDirect(mcs51.SFR_PCON, 0x80)  // SMOD0=1 -> 160 cycles
	}
	t2Mode1Setup := func(c *mcs51.CPU, t2con byte) {
		c.WriteDirect(mcs51.SFR_SCON, 0x50)
		c.WriteDirect(mcs51.SFR_T2CON, t2con)
		c.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
		c.WriteDirect(mcs51.SFR_RCAP2L, 0xFF) // 80 cycles
	}

	stepCases := []struct {
		name        string
		code        []byte
		setup       func(*mcs51.CPU)
		pauseSteps  int
		resume      func(*mcs51.CPU)
		wantFirstDT uint32
		wantFirstPC uint16
		wantCycles  int
	}{
		{
			name:        "step_mov_sbuf_imm_timer2_stopped_then_started",
			code:        []byte{0x75, mcs51.SFR_SBUF, 'A'},
			setup:       func(c *mcs51.CPU) { t2Mode1Setup(c, 0x30) },
			pauseSteps:  50,
			resume:      func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_T2CON, 0x34) },
			wantFirstDT: 3,
			wantFirstPC: 3,
			wantCycles:  80,
		},
		{
			// Unlike TestUARTConsoleTXTimingModes (which writes SBUF via WriteDirect outside Step),
			// this uniquely verifies serial0TXSkipStep is consumed cleanly under Step() with TR2=1.
			name:        "step_mov_sbuf_imm_timer2_already_running",
			code:        []byte{0x75, mcs51.SFR_SBUF, 'A'},
			setup:       func(c *mcs51.CPU) { t2Mode1Setup(c, 0x34) },
			wantFirstDT: 3,
			wantFirstPC: 3,
			wantCycles:  80,
		},
		{
			name:        "step_mov_sbuf_a_timer1_stopped_then_started",
			code:        []byte{0xF5, mcs51.SFR_SBUF},
			setup:       func(c *mcs51.CPU) { t1Mode2Setup(c, 0x20); c.SetA('B') },
			pauseSteps:  50,
			resume:      func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_TCON, 0x40) },
			wantFirstDT: 2,
			wantFirstPC: 2,
			wantCycles:  160,
		},
		{
			name: "step_mov_sbuf_imm_timer1_gate1_low_then_high",
			code: []byte{0x75, mcs51.SFR_SBUF, 'G'},
			setup: func(c *mcs51.CPU) {
				t1Mode2Setup(c, 0xA0) // GATE1=1
				c.WriteDirect(mcs51.SFR_TCON, 0x40)
				c.SetINT1Pin(false)
			},
			pauseSteps:  50,
			resume:      func(c *mcs51.CPU) { c.SetINT1Pin(true) },
			wantFirstDT: 3,
			wantFirstPC: 3,
			wantCycles:  160,
		},
		{
			// MOV SBUF consumes skipStep (0 TX cycles), then immediate 4-cycle LCALL ticks 80 -> 76.
			name: "step_mov_sbuf_with_pending_et0_vector_counts_lcall_cycles",
			code: []byte{0x75, mcs51.SFR_SBUF, 'V'},
			setup: func(c *mcs51.CPU) {
				t2Mode1Setup(c, 0x34)
				c.WriteDirect(mcs51.SFR_IE, 0x82) // EA=1, ET0=1
				c.SetRawSFR(mcs51.SFR_TCON, 0x20) // TF0=1 pending
			},
			wantFirstDT: 7,
			wantFirstPC: mcs51.VecTimer0,
			wantCycles:  76,
		},
	}

	for _, tc := range stepCases {
		t.Run(tc.name, func(t *testing.T) {
			var code [256]byte
			copy(code[0x00:], tc.code)
			cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
			uart := NewUARTConsole(nil)
			uart.AttachCPU(cpu)
			tc.setup(cpu)

			if dt := cpu.Step(); dt != tc.wantFirstDT || cpu.PC != tc.wantFirstPC {
				t.Fatalf("first Step(): dt=%d PC=0x%04X; want dt=%d PC=0x%04X", dt, cpu.PC, tc.wantFirstDT, tc.wantFirstPC)
			}
			for range tc.pauseSteps {
				cpu.Step()
				if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
					t.Fatalf("TI asserted while paused: SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SCON))
				}
			}
			if tc.resume != nil {
				tc.resume(cpu)
			}
			for i := range tc.wantCycles - 1 {
				cpu.Step()
				if cpu.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
					t.Fatalf("TI asserted early on cycle %d of %d", i+1, tc.wantCycles)
				}
			}
			cpu.Step()
			if cpu.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
				t.Fatalf("TI not asserted on cycle %d", tc.wantCycles)
			}
		})
	}
}
