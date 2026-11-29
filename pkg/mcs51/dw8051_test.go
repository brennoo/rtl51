package mcs51

import "testing"

// Cycle counts and SFR behaviour below follow the Synopsys DW8051 chapters of the Cypress EZ-USB FX
// Technical Reference Manual (Table 17-2, sections 17.1.5, 17.1.6, 18.2-18.6).

func timer0(c *CPU) uint16 { return uint16(c.RawSFR(SFR_TH0))<<8 | uint16(c.RawSFR(SFR_TL0)) }
func timer2(c *CPU) uint16 { return uint16(c.RawSFR(SFR_TH2))<<8 | uint16(c.RawSFR(SFR_TL2)) }

func TestDW8051InstructionCycles(t *testing.T) {
	cases := []struct {
		name string
		code []byte
		want uint32
	}{
		{"NOP", []byte{0x00}, 1},
		{"INC A", []byte{0x04}, 1},
		{"ADD A,Rn", []byte{0x28}, 1},
		{"MOV A,@Ri", []byte{0xE6}, 1},
		{"reserved A5", []byte{0xA5}, 1},
		{"ADD A,#imm", []byte{0x24, 0x01}, 2},
		{"MOV A,direct", []byte{0xE5, 0x30}, 2},
		{"INC direct", []byte{0x05, 0x30}, 2},
		{"MOV Rn,#imm", []byte{0x78, 0x01}, 2},
		{"SETB bit", []byte{0xD2, 0x00}, 2},
		{"MOV C,bit", []byte{0xA2, 0x00}, 2},
		{"PUSH direct", []byte{0xC0, 0x30}, 2},
		{"MOV direct,#imm", []byte{0x75, 0x30, 0x01}, 3},
		{"MOV direct,direct", []byte{0x85, 0x30, 0x31}, 3},
		{"ORL direct,#imm", []byte{0x43, 0x30, 0x01}, 3},
		{"MOV DPTR,#imm16", []byte{0x90, 0x12, 0x34}, 3},
		{"INC DPTR", []byte{0xA3}, 3},
		{"MOVC A,@A+DPTR", []byte{0x93}, 3},
		{"AJMP", []byte{0x01, 0x10}, 3},
		{"ACALL", []byte{0x11, 0x10}, 3},
		{"SJMP", []byte{0x80, 0x00}, 3},
		{"JZ", []byte{0x60, 0x00}, 3},
		{"DJNZ Rn", []byte{0xD8, 0x00}, 3},
		{"LJMP", []byte{0x02, 0x00, 0x10}, 4},
		{"LCALL", []byte{0x12, 0x00, 0x10}, 4},
		{"RET", []byte{0x22}, 4},
		{"JB", []byte{0x20, 0x00, 0x00}, 4},
		{"CJNE A,#imm", []byte{0xB4, 0x00, 0x00}, 4},
		{"DJNZ direct", []byte{0xD5, 0x30, 0x00}, 4},
		{"MUL AB", []byte{0xA4}, 5},
		{"DIV AB", []byte{0x84}, 5},
		{"MOVX A,@DPTR (reset stretch 1)", []byte{0xE0}, 3},
		{"MOVX @Ri,A (reset stretch 1)", []byte{0xF2}, 3},
	}
	for _, tc := range cases {
		c := newFlatCPU(tc.code)
		if got := c.Step(); got != tc.want || c.Cycles != uint64(tc.want) {
			t.Errorf("%s: Step() = %d cycles (Cycles=%d), want %d", tc.name, got, c.Cycles, tc.want)
		}
	}
}

func TestCKCONResetAndMOVXStretch(t *testing.T) {
	c := newFlatCPU([]byte{0xE0, 0xE0, 0xE0})
	if got := c.RawSFR(SFR_CKCON); got != 0x01 {
		t.Fatalf("CKCON after reset = 0x%02X, want 0x01", got)
	}
	for _, tc := range []struct{ stretch, want uint32 }{{1, 3}, {0, 2}, {7, 9}} {
		c.SetRawSFR(SFR_CKCON, byte(tc.stretch))
		if got := c.Step(); got != tc.want {
			t.Errorf("MOVX with stretch %d = %d cycles, want %d", tc.stretch, got, tc.want)
		}
	}
}

func TestTimer0CountsClockOverTwelveByDefault(t *testing.T) {
	// 12 NOPs = 12 instruction cycles = 48 clocks: 4 timer ticks at clk/12, 12 at clk/4 (T0M).
	for _, tc := range []struct {
		ckcon byte
		want  uint16
	}{{0x01, 4}, {0x09, 12}} {
		c := newFlatCPU(make([]byte, 12))
		c.SetRawSFR(SFR_CKCON, tc.ckcon)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TCON, 0x10)
		for range 12 {
			c.Step()
		}
		if got := timer0(c); got != tc.want {
			t.Errorf("CKCON=0x%02X: Timer 0 after 12 cycles = %d, want %d", tc.ckcon, got, tc.want)
		}
	}
}

func TestTimerInCounterModeIgnoresTheClock(t *testing.T) {
	c := newFlatCPU(make([]byte, 12))
	c.SetRawSFR(SFR_TMOD, 0x05) // C/T0 = 1: counts the T0 pin, which is not modelled
	c.SetRawSFR(SFR_TCON, 0x10)
	for range 12 {
		c.Step()
	}
	if got := timer0(c); got != 0 {
		t.Fatalf("Timer 0 in counter mode advanced to %d", got)
	}
}

func TestTimer2BaudRateGenerator(t *testing.T) {
	// RCLK|TCLK|TR2: counts clk/2 (2 per instruction cycle), reloads from RCAP2 and never sets TF2.
	c := newFlatCPU(make([]byte, 8))
	c.SetRawSFR(SFR_RCAP2H, 0xFF)
	c.SetRawSFR(SFR_RCAP2L, 0xF0)
	c.SetRawSFR(SFR_TH2, 0xFF)
	c.SetRawSFR(SFR_TL2, 0xFE)
	c.SetRawSFR(SFR_T2CON, 0x34)
	c.Step() // +2: 0xFFFE -> overflow -> 0xFFF0
	if got := timer2(c); got != 0xFFF0 {
		t.Fatalf("Timer 2 after one cycle = 0x%04X, want reload 0xFFF0", got)
	}
	c.Step()
	if got := timer2(c); got != 0xFFF2 {
		t.Fatalf("Timer 2 after two cycles = 0x%04X, want 0xFFF2", got)
	}
	if c.RawSFR(SFR_T2CON)&0x80 != 0 {
		t.Fatal("TF2 set in baud-rate generator mode")
	}
}

func TestTimer2CaptureModeOverflowsToZero(t *testing.T) {
	c := newFlatCPU(make([]byte, 4))
	c.SetRawSFR(SFR_CKCON, 0x21) // T2M: clk/4
	c.SetRawSFR(SFR_RCAP2H, 0x12)
	c.SetRawSFR(SFR_RCAP2L, 0x34)
	c.SetRawSFR(SFR_TH2, 0xFF)
	c.SetRawSFR(SFR_TL2, 0xFF)
	c.SetRawSFR(SFR_T2CON, 0x05) // TR2 | CP/RL2
	c.Step()
	if got := timer2(c); got != 0 || c.RawSFR(SFR_T2CON)&0x80 == 0 {
		t.Fatalf("capture-mode overflow: Timer 2 = 0x%04X T2CON = 0x%02X, want 0 with TF2", got, c.RawSFR(SFR_T2CON))
	}
}

// irqROM has a main program at 0x80 and one-instruction ISRs that count entries in IRAM 0x30+n.
func irqROM(main []byte) []byte {
	rom := make([]byte, 0x200)
	rom[0], rom[1], rom[2] = 0x02, 0x00, 0x80 // LJMP 0x0080
	for n, vec := range []uint16{VecExt0, VecTimer0, VecExt1, VecTimer1, VecSerial, VecTimer2, 0x3B, VecExt2, VecExt3, VecExt4, VecExt5} {
		rom[vec], rom[vec+1], rom[vec+2] = 0x05, byte(0x30+n), 0x32 // INC 0x30+n; RETI
	}
	copy(rom[0x80:], main)
	return rom
}

func TestInterruptVectoringCostsFourCycles(t *testing.T) {
	c := newFlatCPU(irqROM([]byte{0x00, 0x00}))
	c.Step() // LJMP
	c.SetRawSFR(SFR_IE, 0x82)
	c.SetRawSFR(SFR_TCON, 0x20) // TF0 pending
	before := c.Cycles
	if got := c.Step(); got != 5 || c.Cycles-before != 5 { // NOP (1) + vectoring LCALL (4)
		t.Fatalf("NOP + vectoring = %d cycles, want 5", got)
	}
	if c.PC != VecTimer0 {
		t.Fatalf("PC = 0x%04X, want Timer 0 vector", c.PC)
	}
}

func TestInterruptWaitsOneInstructionAfterRETIAndIEWrite(t *testing.T) {
	t.Run("IE write", func(t *testing.T) {
		// SETB EA; INC 0x40; NOP: the pending Timer 0 interrupt must not preempt INC 0x40.
		c := newFlatCPU(irqROM([]byte{0xD2, 0xAF, 0x05, 0x40, 0x00}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x02)
		c.SetRawSFR(SFR_TCON, 0x20)
		c.Step() // SETB EA
		if c.PC != 0x82 {
			t.Fatalf("interrupt taken right after the IE write (PC=0x%04X)", c.PC)
		}
		c.Step() // INC 0x40, then vector
		if c.IRAM[0x40] != 1 || c.PC != VecTimer0 {
			t.Fatalf("after one more instruction: IRAM[0x40]=%d PC=0x%04X, want 1 and the Timer 0 vector", c.IRAM[0x40], c.PC)
		}
	})
	t.Run("RETI", func(t *testing.T) {
		// RI stays set, so the serial interrupt is pending again as soon as its ISR returns.
		c := newFlatCPU(irqROM([]byte{0x05, 0x40, 0x05, 0x40, 0x05, 0x40}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x90)
		c.SetRawSFR(SFR_SCON, 0x01)
		c.Step() // INC 0x40 -> vector
		c.Step() // INC 0x34
		c.Step() // RETI: must not re-vector yet
		if c.PC != 0x82 {
			t.Fatalf("interrupt taken right after RETI (PC=0x%04X)", c.PC)
		}
		c.Step() // one main-line instruction runs, then the ISR again
		if c.IRAM[0x40] != 2 || c.PC != VecSerial {
			t.Fatalf("after RETI + 1: IRAM[0x40]=%d PC=0x%04X, want 2 and the serial vector", c.IRAM[0x40], c.PC)
		}
	})
}

func TestExternalInterruptFlagClearedOnlyWhenEdgeTriggered(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tcon     byte
		wantFlag bool
	}{{"edge (IT0=1)", 0x03, false}, {"level (IT0=0)", 0x02, true}} {
		c := newFlatCPU(irqROM([]byte{0x00, 0x00}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x81)
		c.SetRawSFR(SFR_TCON, tc.tcon)
		c.Step()
		if c.PC != VecExt0 {
			t.Fatalf("%s: PC = 0x%04X, want INT0 vector", tc.name, c.PC)
		}
		if got := c.RawSFR(SFR_TCON)&0x02 != 0; got != tc.wantFlag {
			t.Errorf("%s: IE0 after vectoring = %v, want %v", tc.name, got, tc.wantFlag)
		}
	}
}

func TestSerialInterruptFiresOnTI(t *testing.T) {
	c := newFlatCPU(irqROM([]byte{0x00, 0x00}))
	c.Step()
	c.SetRawSFR(SFR_IE, 0x90)
	c.SetRawSFR(SFR_SCON, 0x02) // TI only
	c.Step()
	if c.PC != VecSerial {
		t.Fatalf("PC = 0x%04X, want serial vector on TI", c.PC)
	}
}

func TestExtendedInterrupts(t *testing.T) {
	for n, vec := range []uint16{VecExt2, VecExt3, VecExt4, VecExt5} {
		c := newFlatCPU(irqROM([]byte{0x00, 0x00, 0x00}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x80)
		c.SetRawSFR(SFR_EIE, 1<<n)
		c.SetRawSFR(SFR_EXIF, 0x10<<n)
		c.Step()
		if c.PC != vec {
			t.Fatalf("INT%d: PC = 0x%04X, want 0x%04X", n+2, c.PC, vec)
		}
		if c.RawSFR(SFR_EXIF)&(0x10<<n) == 0 {
			t.Errorf("INT%d: EXIF flag cleared by vectoring; it is software-cleared", n+2)
		}
	}
	t.Run("masked without EIE", func(t *testing.T) {
		c := newFlatCPU(irqROM([]byte{0x00, 0x00}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x80)
		c.SetRawSFR(SFR_EXIF, 0xF0)
		c.Step()
		if c.PC != 0x81 {
			t.Fatalf("INT2..5 taken with EIE = 0 (PC=0x%04X)", c.PC)
		}
	})
	t.Run("EIP high priority preempts a low-priority ISR", func(t *testing.T) {
		c := newFlatCPU(irqROM([]byte{0x00, 0x00}))
		c.Step()
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, 0x20)
		c.Step() // vector to Timer 0 (low)
		c.SetRawSFR(SFR_EIE, 0x01)
		c.SetRawSFR(SFR_EIP, 0x01)
		c.SetRawSFR(SFR_EXIF, 0x10)
		c.Step() // INC in the Timer 0 ISR, then INT2 preempts
		if c.PC != VecExt2 {
			t.Fatalf("PC = 0x%04X, want INT2 vector preempting Timer 0", c.PC)
		}
	})
}

func TestDualDataPointer(t *testing.T) {
	c := newFlatCPU([]byte{
		0x90, 0x12, 0x34, // MOV DPTR,#0x1234 (DPTR0)
		0x05, 0x86, // INC DPS
		0x90, 0x56, 0x78, // MOV DPTR,#0x5678 (DPTR1)
		0xA3,       // INC DPTR
		0x05, 0x86, // INC DPS: only bit 0 exists, so this selects DPTR0 again
		0xA3, // INC DPTR
	})
	for range 6 {
		c.Step()
	}
	dptr0 := uint16(c.RawSFR(SFR_DPH))<<8 | uint16(c.RawSFR(SFR_DPL))
	dptr1 := uint16(c.RawSFR(SFR_DPH1))<<8 | uint16(c.RawSFR(SFR_DPL1))
	if dptr0 != 0x1235 || dptr1 != 0x5679 || c.RawSFR(SFR_DPS) != 0 {
		t.Fatalf("DPTR0=0x%04X DPTR1=0x%04X DPS=0x%02X, want 0x1235 0x5679 0x00", dptr0, dptr1, c.RawSFR(SFR_DPS))
	}
}

func TestIdleModeHaltsUntilInterrupt(t *testing.T) {
	// ORL PCON,#1; INC 0x40. Timer 0 (clk/4) overflows after 3 idle cycles and wakes the CPU.
	c := newFlatCPU(irqROM([]byte{0x43, 0x87, 0x01, 0x05, 0x40, 0x00}))
	c.Step()
	c.SetRawSFR(SFR_CKCON, 0x09)
	c.SetRawSFR(SFR_IE, 0x82)
	c.SetRawSFR(SFR_TMOD, 0x01)
	c.SetRawSFR(SFR_TH0, 0xFF)
	c.SetRawSFR(SFR_TL0, 0xFA)
	c.SetRawSFR(SFR_TCON, 0x10)
	c.Step() // ORL PCON,#1 (3 cycles): idle from here
	for range 2 {
		c.Step()
		if c.PC != 0x83 || c.IRAM[0x40] != 0 {
			t.Fatalf("CPU kept executing in idle (PC=0x%04X)", c.PC)
		}
	}
	c.Step() // overflow -> vector
	if c.PC != VecTimer0 {
		t.Fatalf("PC = 0x%04X, want Timer 0 vector waking idle", c.PC)
	}
	c.Step() // INC 0x31
	c.Step() // RETI
	c.Step() // resumes after the instruction that set IDLE
	if c.IRAM[0x40] != 1 {
		t.Fatalf("execution did not resume after the idle instruction (IRAM[0x40]=%d)", c.IRAM[0x40])
	}
}
