package mcs51

import (
	"testing"
)

func newFlatCPU(code []byte) *CPU {
	var rom [65536]byte
	copy(rom[:], code)
	return NewCPU(func(pc uint16) byte {
		return rom[pc]
	})
}

func TestArithmeticAndFlags(t *testing.T) {
	t.Run("ADD_ADDC_Flags", func(t *testing.T) {
		// MOV A, #0x7F; ADD A, #0x01 -> A=0x80, CY=0, AC=1, OV=1, P=1
		// ADDC A, #0x80 -> A=0x00, CY=1, AC=0, OV=1, P=0
		// ADDC A, #0x05 -> A=0x06 (includes CY=1), CY=0, AC=0, OV=0, P=0
		cpu := newFlatCPU([]byte{
			0x74, 0x7F, // MOV A, #0x7F
			0x24, 0x01, // ADD A, #0x01
			0x34, 0x80, // ADDC A, #0x80
			0x34, 0x05, // ADDC A, #0x05
		})
		cpu.Step() // MOV
		cpu.Step() // ADD
		if cpu.A() != 0x80 || cpu.CY() || !cpu.AC() || !cpu.OV() || (cpu.PSW()&PSW_P) == 0 {
			t.Fatalf("after 0x7F+0x01: A=0x%02x CY=%v AC=%v OV=%v PSW=0x%02x", cpu.A(), cpu.CY(), cpu.AC(), cpu.OV(), cpu.PSW())
		}
		cpu.Step() // ADDC A, #0x80
		if cpu.A() != 0x00 || !cpu.CY() || cpu.AC() || !cpu.OV() || (cpu.PSW()&PSW_P) != 0 {
			t.Fatalf("after 0x80+0x80: A=0x%02x CY=%v AC=%v OV=%v PSW=0x%02x", cpu.A(), cpu.CY(), cpu.AC(), cpu.OV(), cpu.PSW())
		}
		cpu.Step() // ADDC A, #0x05 (with CY=1)
		if cpu.A() != 0x06 || cpu.CY() || cpu.AC() || cpu.OV() || (cpu.PSW()&PSW_P) != 0 {
			t.Fatalf("after 0x00+0x05+1: A=0x%02x CY=%v AC=%v OV=%v PSW=0x%02x", cpu.A(), cpu.CY(), cpu.AC(), cpu.OV(), cpu.PSW())
		}
	})

	t.Run("SUBB_Flags", func(t *testing.T) {
		// CLR C; MOV A, #0x80; SUBB A, #0x01 -> A=0x7F, CY=0, AC=1, OV=1
		// SUBB A, #0x80 -> A=0xFF, CY=1, AC=0, OV=0
		cpu := newFlatCPU([]byte{
			0xC3,       // CLR C
			0x74, 0x80, // MOV A, #0x80
			0x94, 0x01, // SUBB A, #0x01
			0x94, 0x80, // SUBB A, #0x80
		})
		for range 3 {
			cpu.Step()
		}
		if cpu.A() != 0x7F || cpu.CY() || !cpu.AC() || !cpu.OV() {
			t.Fatalf("after 0x80-0x01: A=0x%02x CY=%v AC=%v OV=%v", cpu.A(), cpu.CY(), cpu.AC(), cpu.OV())
		}
		cpu.Step()
		if cpu.A() != 0xFF || !cpu.CY() || cpu.AC() || !cpu.OV() {
			t.Fatalf("after 0x7F-0x80: A=0x%02x CY=%v AC=%v OV=%v", cpu.A(), cpu.CY(), cpu.AC(), cpu.OV())
		}
	})

	t.Run("DA_A_BCD", func(t *testing.T) {
		// BCD 0x58 + 0x47 = 105 (0x05 with CY=1)
		cpu := newFlatCPU([]byte{
			0x74, 0x58, // MOV A, #0x58
			0x24, 0x47, // ADD A, #0x47
			0xD4, // DA A
		})
		for range 3 {
			cpu.Step()
		}
		if cpu.A() != 0x05 || !cpu.CY() {
			t.Fatalf("DA A failed: got A=0x%02x CY=%v, want A=0x05 CY=true", cpu.A(), cpu.CY())
		}
	})

	t.Run("MUL_DIV_AB", func(t *testing.T) {
		cpu := newFlatCPU([]byte{
			0x74, 0x41, // MOV A, #0x41
			0x75, 0xF0, 0x05, // MOV B, #0x05
			0xA4,             // MUL AB -> 0x0145 (A=0x45, B=0x01, OV=1, CY=0)
			0x75, 0xF0, 0x0A, // MOV B, #0x0A
			0x84, // DIV AB -> 0x45 / 10 = 6 rem 9 (A=6, B=9, OV=0, CY=0)
		})
		for range 3 {
			cpu.Step()
		}
		if cpu.A() != 0x45 || cpu.B() != 0x01 || !cpu.OV() || cpu.CY() {
			t.Fatalf("MUL AB failed: A=0x%02x B=0x%02x OV=%v CY=%v", cpu.A(), cpu.B(), cpu.OV(), cpu.CY())
		}
		for range 2 {
			cpu.Step()
		}
		if cpu.A() != 6 || cpu.B() != 9 || cpu.OV() || cpu.CY() {
			t.Fatalf("DIV AB failed: A=%d B=%d OV=%v CY=%v", cpu.A(), cpu.B(), cpu.OV(), cpu.CY())
		}
	})
}

func TestMOVDirectSrcDstAndBankTrampoline(t *testing.T) {
	// Test Keil C51 bank switch trampoline sequence from SWTG118AS-v2.bin CODE 0x0103:
	// 85 96 bb  MOV 0xBB, 0x96  (src=0x96 PSBANK, dst=0xBB SFR_BANK_RET)
	// 75 96 03  MOV 0x96, #0x03
	// 85 bb 96  MOV 0x96, 0xBB  (src=0xBB, dst=0x96)
	cpu := newFlatCPU([]byte{
		0x85, 0x96, 0xBB,
		0x75, 0x96, 0x03,
		0x85, 0xBB, 0x96,
	})
	cpu.WriteDirect(0x96, 0x01)
	cpu.Step() // MOV 0xBB, 0x96
	if got := cpu.ReadDirect(0xBB); got != 0x01 {
		t.Fatalf("after MOV 0xBB, 0x96: 0xBB = 0x%02x, want 0x01", got)
	}
	cpu.Step() // MOV 0x96, #0x03
	if got := cpu.ReadDirect(0x96); got != 0x03 {
		t.Fatalf("after MOV 0x96, #3: 0x96 = 0x%02x, want 0x03", got)
	}
	cpu.Step() // MOV 0x96, 0xBB
	if got := cpu.ReadDirect(0x96); got != 0x01 {
		t.Fatalf("after MOV 0x96, 0xBB: 0x96 = 0x%02x, want 0x01", got)
	}
}

func TestBitOperationsAndSFRHook(t *testing.T) {
	var triggered bool
	cpu := newFlatCPU([]byte{
		0xD2, 0x82, // SETB 0x82 (SFR 0x80 bit 2 = SFR_FLASH_EXEC_GO)
		0x20, 0x80, 0xFD, // JB 0x80, $ (wait while SFR 0x80 bit 0 == 1)
		0x74, 0x42, // MOV A, #0x42
	})
	cpu.SetSFRHooks(0x80, nil, func(c *CPU, addr, val byte) {
		if (val & (1 << 2)) != 0 {
			triggered = true
			// Clear busy bit 0 and go bit 2
			c.SetRawSFR(0x80, val&^0x05)
		} else {
			c.SetRawSFR(0x80, val)
		}
	})
	for range 3 {
		cpu.Step()
	}
	if !triggered || cpu.A() != 0x42 {
		t.Fatalf("SFR bit hook failed: triggered=%v, A=0x%02x", triggered, cpu.A())
	}
}

func TestTimer1AndInterruptPriorityPreemption(t *testing.T) {
	// Layout:
	// 0x0000: SJMP 0x0040 (main loop)
	// 0x000B (VecTimer0, low-priority):
	//   INC 0x30 (record Timer0 ISR entry)
	//   ; While inside low-priority Timer0 ISR, Timer1 overflows and preempts Timer0 ISR!
	//   NOP
	//   NOP
	//   MOV 0x32, 0x31 (copy Timer1 ISR counter into 0x32 BEFORE Timer0 ISR exits, proving preemption!)
	//   RETI
	// 0x001B (VecTimer1, high-priority via IP.3 = PT1):
	//   INC 0x31 (record Timer1 ISR entry)
	//   RETI
	var rom [256]byte
	rom[0x0000] = 0x80
	rom[0x0001] = 0x3E // SJMP 0x0040

	// 0x000B: Timer 0 ISR vector -> jump to 0x0050
	rom[0x000B] = 0x02
	rom[0x000C] = 0x00
	rom[0x000D] = 0x50 // LJMP 0x0050

	// 0x001B: Timer 1 ISR (high priority)
	rom[0x001B] = 0x05
	rom[0x001C] = 0x31 // INC 0x31
	rom[0x001D] = 0x32 // RETI

	// 0x0040: Main loop
	rom[0x0040] = 0x80
	rom[0x0041] = 0xFE // SJMP $

	// 0x0050: Timer 0 ISR body (low priority)
	rom[0x0050] = 0x05
	rom[0x0051] = 0x30 // INC 0x30
	// Burn 12 cycles (12 NOPs) so Timer 1 ticks and overflows while still inside Timer 0 ISR
	for i := range 12 {
		rom[0x0052+i] = 0x00 // NOP
	}
	rom[0x005E] = 0x85
	rom[0x005F] = 0x31
	rom[0x0060] = 0x32 // MOV 0x32, 0x31 (src=0x31, dst=0x32)
	rom[0x0061] = 0x32 // RETI

	cpu := newFlatCPU(rom[:])
	// Enable EA (IE.7), ET1 (IE.3), ET0 (IE.1) -> 0x8A
	cpu.SetRawSFR(SFR_IE, 0x8A)
	// Set PT1 (IP.3 = 1) high priority, PT0 (IP.1 = 0) low priority -> 0x08
	cpu.SetRawSFR(SFR_IP, 0x08)
	// TMOD: Timer 1 in Mode 1 (16-bit, 0x10), Timer 0 in Mode 1 (16-bit, 0x01) -> 0x11
	cpu.SetRawSFR(SFR_TMOD, 0x11)
	// Timer 0 about to overflow in 1 tick (0xFFFF), Timer 1 about to overflow in 2 ticks (0xFFFE)
	cpu.SetRawSFR(SFR_TH0, 0xFF)
	cpu.SetRawSFR(SFR_TL0, 0xFF)
	cpu.SetRawSFR(SFR_TH1, 0xFF)
	cpu.SetRawSFR(SFR_TL1, 0xFE)
	// Start TR0 (TCON.4) and TR1 (TCON.6) -> 0x50
	cpu.SetRawSFR(SFR_TCON, 0x50)

	for range 30 {
		cpu.Step()
	}

	if cpu.IRAM[0x30] != 1 {
		t.Fatalf("Timer 0 ISR count = %d, want 1", cpu.IRAM[0x30])
	}
	if cpu.IRAM[0x31] != 1 {
		t.Fatalf("Timer 1 ISR count = %d, want 1", cpu.IRAM[0x31])
	}
	if cpu.IRAM[0x32] != 1 {
		t.Fatalf("High-priority Timer 1 ISR did not preempt low-priority Timer 0 ISR (0x32 = %d, want 1)", cpu.IRAM[0x32])
	}
	if cpu.irqActiveMask != 0 {
		t.Fatalf("irqActiveMask after both RETIs = 0x%02x, want 0", cpu.irqActiveMask)
	}
}

func TestOpcodeTable(t *testing.T) {
	cases := []struct {
		name  string
		code  []byte
		setup func(c *CPU)
		check func(t *testing.T, c *CPU)
	}{
		{"MOV_Rn_imm", []byte{0x78, 0x11}, nil, func(t *testing.T, c *CPU) { // MOV R0, #0x11
			if c.R(0) != 0x11 {
				t.Fatalf("R0 = 0x%02x, want 0x11", c.R(0))
			}
		}},
		{"MOV_direct_imm", []byte{0x75, 0x40, 0x22}, nil, func(t *testing.T, c *CPU) { // MOV 0x40, #0x22
			if got := c.ReadDirect(0x40); got != 0x22 {
				t.Fatalf("0x40 = 0x%02x, want 0x22", got)
			}
		}},
		{"MOV_indirect_imm", []byte{0x76, 0x33}, func(c *CPU) { c.SetR(0, 0x50) }, func(t *testing.T, c *CPU) { // MOV @R0, #0x33
			if got := c.ReadIndirect(0x50); got != 0x33 {
				t.Fatalf("@R0 = 0x%02x, want 0x33", got)
			}
		}},
		{"MOV_A_direct", []byte{0xE5, 0x40}, func(c *CPU) { c.WriteDirect(0x40, 0x77) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x77 {
				t.Fatalf("A = 0x%02x, want 0x77", c.A())
			}
		}},
		{"ADD_A_imm", []byte{0x24, 0x05}, func(c *CPU) { c.SetA(0x10) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x15 {
				t.Fatalf("A = 0x%02x, want 0x15", c.A())
			}
		}},
		{"ADD_A_direct", []byte{0x25, 0x40}, func(c *CPU) { c.SetA(0x10); c.WriteDirect(0x40, 0x05) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x15 {
				t.Fatalf("A = 0x%02x, want 0x15", c.A())
			}
		}},
		{"ADD_A_indirect", []byte{0x26}, func(c *CPU) { c.SetA(0x10); c.SetR(0, 0x50); c.WriteIndirect(0x50, 0x05) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x15 {
				t.Fatalf("A = 0x%02x, want 0x15", c.A())
			}
		}},
		{"ADD_A_Rn", []byte{0x28}, func(c *CPU) { c.SetA(0x10); c.SetR(0, 0x05) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x15 {
				t.Fatalf("A = 0x%02x, want 0x15", c.A())
			}
		}},
		{"ANL_A_imm", []byte{0x54, 0x0F}, func(c *CPU) { c.SetA(0xF5) }, func(t *testing.T, c *CPU) {
			if c.A() != 0x05 {
				t.Fatalf("A = 0x%02x, want 0x05", c.A())
			}
		}},
		{"ANL_direct_A", []byte{0x52, 0x40}, func(c *CPU) { c.SetA(0x0F); c.WriteDirect(0x40, 0xF5) }, func(t *testing.T, c *CPU) {
			if got := c.ReadDirect(0x40); got != 0x05 {
				t.Fatalf("0x40 = 0x%02x, want 0x05", got)
			}
		}},
		{"ORL_A_imm", []byte{0x44, 0x0F}, func(c *CPU) { c.SetA(0xF0) }, func(t *testing.T, c *CPU) {
			if c.A() != 0xFF {
				t.Fatalf("A = 0x%02x, want 0xFF", c.A())
			}
		}},
		{"ORL_direct_imm", []byte{0x43, 0x40, 0x0F}, func(c *CPU) { c.WriteDirect(0x40, 0xF0) }, func(t *testing.T, c *CPU) {
			if got := c.ReadDirect(0x40); got != 0xFF {
				t.Fatalf("0x40 = 0x%02x, want 0xFF", got)
			}
		}},
		{"XRL_A_imm", []byte{0x64, 0xFF}, func(c *CPU) { c.SetA(0x0F) }, func(t *testing.T, c *CPU) {
			if c.A() != 0xF0 {
				t.Fatalf("A = 0x%02x, want 0xF0", c.A())
			}
		}},
		{"XRL_direct_A", []byte{0x62, 0x40}, func(c *CPU) { c.SetA(0xFF); c.WriteDirect(0x40, 0x0F) }, func(t *testing.T, c *CPU) {
			if got := c.ReadDirect(0x40); got != 0xF0 {
				t.Fatalf("0x40 = 0x%02x, want 0xF0", got)
			}
		}},
		{"SJMP", []byte{0x80, 0x05}, nil, func(t *testing.T, c *CPU) { // SJMP +5 from PC=2
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7", c.PC)
			}
		}},
		{"AJMP", []byte{0x01, 0x10}, nil, func(t *testing.T, c *CPU) { // AJMP within page -> addr11=0x010
			if c.PC != 0x0010 {
				t.Fatalf("PC = 0x%04x, want 0x0010", c.PC)
			}
		}},
		{"LJMP", []byte{0x02, 0x12, 0x34}, nil, func(t *testing.T, c *CPU) {
			if c.PC != 0x1234 {
				t.Fatalf("PC = 0x%04x, want 0x1234", c.PC)
			}
		}},
		{"JZ_taken", []byte{0x60, 0x05}, func(c *CPU) { c.SetA(0) }, func(t *testing.T, c *CPU) {
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7 (branch taken)", c.PC)
			}
		}},
		{"JZ_not_taken", []byte{0x60, 0x05}, func(c *CPU) { c.SetA(1) }, func(t *testing.T, c *CPU) {
			if c.PC != 2 {
				t.Fatalf("PC = %d, want 2 (branch not taken)", c.PC)
			}
		}},
		{"JNZ_taken", []byte{0x70, 0x05}, func(c *CPU) { c.SetA(1) }, func(t *testing.T, c *CPU) {
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7 (branch taken)", c.PC)
			}
		}},
		{"JC_taken", []byte{0x40, 0x05}, func(c *CPU) { c.SetCY(true) }, func(t *testing.T, c *CPU) {
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7 (branch taken)", c.PC)
			}
		}},
		{"JNC_taken", []byte{0x50, 0x05}, func(c *CPU) { c.SetCY(false) }, func(t *testing.T, c *CPU) {
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7 (branch taken)", c.PC)
			}
		}},
		{"JB_taken", []byte{0x20, 0x00, 0x05}, func(c *CPU) { c.WriteBit(0x00, true) }, func(t *testing.T, c *CPU) {
			if c.PC != 8 {
				t.Fatalf("PC = %d, want 8 (branch taken)", c.PC)
			}
		}},
		{"JNB_taken", []byte{0x30, 0x00, 0x05}, func(c *CPU) { c.WriteBit(0x00, false) }, func(t *testing.T, c *CPU) {
			if c.PC != 8 {
				t.Fatalf("PC = %d, want 8 (branch taken)", c.PC)
			}
		}},
		{"JBC_clears_bit", []byte{0x10, 0x00, 0x05}, func(c *CPU) { c.WriteBit(0x00, true) }, func(t *testing.T, c *CPU) {
			if c.PC != 8 {
				t.Fatalf("PC = %d, want 8 (branch taken)", c.PC)
			}
			if c.ReadBit(0x00) {
				t.Fatal("bit 0x00 not cleared by JBC")
			}
		}},
		{"CJNE_equal_not_taken", []byte{0xB4, 0x10, 0x05}, func(c *CPU) { c.SetA(0x10) }, func(t *testing.T, c *CPU) {
			if c.PC != 3 {
				t.Fatalf("PC = %d, want 3 (branch not taken on equal)", c.PC)
			}
			if c.CY() {
				t.Fatal("CY set on equal comparison, want false")
			}
		}},
		{"CJNE_less_taken_sets_CY", []byte{0xB4, 0x10, 0x05}, func(c *CPU) { c.SetA(0x05) }, func(t *testing.T, c *CPU) {
			if c.PC != 8 {
				t.Fatalf("PC = %d, want 8 (branch taken, A < imm)", c.PC)
			}
			if !c.CY() {
				t.Fatal("CY not set when A < imm")
			}
		}},
		{"DJNZ_Rn_wrap_0x01_no_branch", []byte{0xD8, 0x05}, func(c *CPU) { c.SetR(0, 0x01) }, func(t *testing.T, c *CPU) { // DJNZ R0: 0x01 -> 0x00
			if c.R(0) != 0x00 {
				t.Fatalf("R0 = 0x%02x, want 0x00", c.R(0))
			}
			if c.PC != 2 {
				t.Fatalf("PC = %d, want 2 (no branch, R0 reached 0)", c.PC)
			}
		}},
		{"DJNZ_Rn_wrap_0x00_branches", []byte{0xD8, 0x05}, func(c *CPU) { c.SetR(0, 0x00) }, func(t *testing.T, c *CPU) { // DJNZ R0: 0x00 -> 0xFF (wraps, nonzero)
			if c.R(0) != 0xFF {
				t.Fatalf("R0 = 0x%02x, want 0xFF", c.R(0))
			}
			if c.PC != 7 {
				t.Fatalf("PC = %d, want 7 (branch taken, R0 wrapped to nonzero)", c.PC)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cpu := newFlatCPU(tc.code)
			if tc.setup != nil {
				tc.setup(cpu)
			}
			cpu.Step()
			tc.check(t, cpu)
		})
	}
}

func TestTimerTicksOncePerMachineCycle(t *testing.T) {
	// 5 NOPs = 5 machine cycles; Timer 0 in 16-bit mode (TMOD=0x01) on clk/4 (CKCON.T0M) must advance by exactly 5.
	cpu := newFlatCPU([]byte{0x00, 0x00, 0x00, 0x00, 0x00})
	cpu.SetRawSFR(SFR_CKCON, 0x09)
	cpu.SetRawSFR(SFR_TMOD, 0x01)
	cpu.SetRawSFR(SFR_TCON, 0x10) // TR0 = 1
	for range 5 {
		cpu.Step()
	}
	got := (uint16(cpu.RawSFR(SFR_TH0)) << 8) | uint16(cpu.RawSFR(SFR_TL0))
	if got != 5 {
		t.Fatalf("Timer 0 after 5 machine cycles = %d, want 5", got)
	}
}

func TestTimersHoldInExternalCounterMode(t *testing.T) {
	const initialCount = 0xFF
	for _, tc := range []struct {
		name                  string
		tmod                  byte
		control, config       byte
		low, high             byte
		wantHigh, wantControl byte
	}{
		{"Timer 0 mode 0", 0x04, SFR_TCON, 0x10, SFR_TL0, SFR_TH0, initialCount, 0x10},
		{"Timer 0 mode 1", 0x05, SFR_TCON, 0x10, SFR_TL0, SFR_TH0, initialCount, 0x10},
		{"Timer 0 mode 2", 0x06, SFR_TCON, 0x10, SFR_TL0, SFR_TH0, initialCount, 0x10},
		{"Timer 0 mode 3", 0x07, SFR_TCON, 0x50, SFR_TL0, SFR_TH0, 0x00, 0xD0},
		{"Timer 1 mode 0", 0x40, SFR_TCON, 0x40, SFR_TL1, SFR_TH1, initialCount, 0x40},
		{"Timer 1 mode 1", 0x50, SFR_TCON, 0x40, SFR_TL1, SFR_TH1, initialCount, 0x40},
		{"Timer 1 mode 2", 0x60, SFR_TCON, 0x40, SFR_TL1, SFR_TH1, initialCount, 0x40},
		{"Timer 2 auto-reload", 0, SFR_T2CON, 0x06, SFR_TL2, SFR_TH2, initialCount, 0x06},
		{"Timer 2 capture", 0, SFR_T2CON, 0x07, SFR_TL2, SFR_TH2, initialCount, 0x07},
		{"Timer 2 RX baud clock", 0, SFR_T2CON, 0x26, SFR_TL2, SFR_TH2, initialCount, 0x26},
		{"Timer 2 TX baud clock", 0, SFR_T2CON, 0x16, SFR_TL2, SFR_TH2, initialCount, 0x16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const steps = 3 // Enough for one clk/12 tick.
			cpu := newFlatCPU(make([]byte, steps))
			cpu.SetRawSFR(SFR_TMOD, tc.tmod)
			cpu.SetRawSFR(tc.control, tc.config)
			cpu.SetRawSFR(tc.low, initialCount)
			cpu.SetRawSFR(tc.high, initialCount)

			for range steps {
				cpu.Step()
			}

			if got := cpu.RawSFR(tc.low); got != initialCount {
				t.Errorf("low count = %#02x, want %#02x", got, initialCount)
			}
			if got := cpu.RawSFR(tc.high); got != tc.wantHigh {
				t.Errorf("high count = %#02x, want %#02x", got, tc.wantHigh)
			}
			if got := cpu.RawSFR(tc.control); got != tc.wantControl {
				t.Errorf("control register = %#02x, want %#02x", got, tc.wantControl)
			}
		})
	}
}

func TestTimer2AutoReloadToZero(t *testing.T) {
	// 3 NOPs = 3 machine cycles; Timer 2 starts at 0xFFFE with RCAP2 = 0, so it overflows once
	// after 2 cycles and must reload to 0 (not back to the stale pre-overflow value).
	cpu := newFlatCPU([]byte{0x00, 0x00, 0x00})
	cpu.SetRawSFR(SFR_CKCON, 0x21) // T2M: clk/4
	cpu.SetRawSFR(SFR_TH2, 0xFF)
	cpu.SetRawSFR(SFR_TL2, 0xFE)
	cpu.SetRawSFR(SFR_RCAP2H, 0)
	cpu.SetRawSFR(SFR_RCAP2L, 0)
	cpu.SetRawSFR(SFR_T2CON, 0x04) // TR2 = 1
	for range 3 {
		cpu.Step()
	}
	if (cpu.SFR[SFR_T2CON-0x80] & (1 << 7)) == 0 {
		t.Fatal("TF2 not set after Timer 2 overflow")
	}
	got := (uint16(cpu.RawSFR(SFR_TH2)) << 8) | uint16(cpu.RawSFR(SFR_TL2))
	if got != 1 {
		t.Fatalf("Timer 2 after overflow at cycle 2 + 1 more cycle = %d, want 1 (reload to 0, then +1)", got)
	}
}

func TestTimer2OverflowModes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      byte
		ckcon     byte
		rcap2     uint16
		code      []byte
		start     uint16
		steps     int
		wantCount uint16
		wantTF2   bool
	}{
		{name: "capture wraps", mode: 0x01, start: 0xFFFF, steps: 1, wantCount: 0x0000, wantTF2: true},
		{name: "capture continues from zero", mode: 0x01, start: 0xFFFF, steps: 2, wantCount: 0x0001, wantTF2: true},
		{name: "auto-reload uses latch", mode: 0x00, start: 0xFFFF, steps: 1, wantCount: 0xFFF0, wantTF2: true},
		{name: "receive baud clock overrides capture", mode: 0x21, start: 0xFFFE, steps: 1, wantCount: 0xFFF0, wantTF2: false},
		{name: "transmit baud clock overrides capture", mode: 0x11, start: 0xFFFE, steps: 1, wantCount: 0xFFF0, wantTF2: false},
		{name: "baud_gen_0x34_ignores_T2M_0", mode: 0x30, ckcon: 0x01, start: 0xFFFE, steps: 2, wantCount: 0xFFF2, wantTF2: false},
		{name: "baud_gen_0x34_ignores_T2M_1", mode: 0x30, ckcon: ckconT2M | 0x01, start: 0xFFFE, steps: 2, wantCount: 0xFFF2, wantTF2: false},
		{name: "baud_gen_0x34_multi_overflow_single_step", mode: 0x30, ckcon: 0x01, rcap2: 0xFFFE, start: 0xFFFE, code: []byte{0xA4}, steps: 1, wantCount: 0xFFFE, wantTF2: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reload := tc.rcap2
			if reload == 0 {
				reload = 0xFFF0
			}
			ckcon := tc.ckcon
			if ckcon == 0 {
				ckcon = ckconT2M | 0x01
			}
			code := tc.code
			if code == nil {
				code = make([]byte, tc.steps) // One machine cycle per NOP.
			}
			cpu := newFlatCPU(code)
			cpu.SetRawSFR(SFR_CKCON, ckcon)
			cpu.SetRawSFR(SFR_T2CON, tc.mode|0x04) // TR2
			cpu.SetRawSFR(SFR_TH2, byte(tc.start>>8))
			cpu.SetRawSFR(SFR_TL2, byte(tc.start))
			cpu.SetRawSFR(SFR_RCAP2H, byte(reload>>8))
			cpu.SetRawSFR(SFR_RCAP2L, byte(reload))

			for range tc.steps {
				cpu.Step()
			}
			count := uint16(cpu.RawSFR(SFR_TH2))<<8 | uint16(cpu.RawSFR(SFR_TL2))
			if count != tc.wantCount {
				t.Errorf("TH2:TL2 = %#04x, want %#04x", count, tc.wantCount)
			}
			tf2 := cpu.RawSFR(SFR_T2CON)&0x80 != 0
			if tf2 != tc.wantTF2 {
				t.Errorf("TF2 = %t, want %t", tf2, tc.wantTF2)
			}
			latch := uint16(cpu.RawSFR(SFR_RCAP2H))<<8 | uint16(cpu.RawSFR(SFR_RCAP2L))
			if latch != reload {
				t.Errorf("RCAP2 = %#04x, want unchanged %#04x", latch, reload)
			}
		})
	}
}

func TestDW8051InstructionCycles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  []byte
		ckcon byte
		want  uint32
	}{
		{"NOP", []byte{0x00}, 0x01, 1},
		{"ADD A,#imm", []byte{0x24, 0x01}, 0x01, 2},
		{"MOV A,direct", []byte{0xE5, 0x30}, 0x01, 2},
		{"SETB bit", []byte{0xD2, 0x00}, 0x01, 2},
		{"MOV direct,#imm", []byte{0x75, 0x30, 0x01}, 0x01, 3},
		{"INC DPTR", []byte{0xA3}, 0x01, 3},
		{"SJMP", []byte{0x80, 0x00}, 0x01, 3},
		{"DJNZ Rn", []byte{0xD8, 0x00}, 0x01, 3},
		{"LJMP", []byte{0x02, 0x00, 0x10}, 0x01, 4},
		{"RET", []byte{0x22}, 0x01, 4},
		{"CJNE A,#imm", []byte{0xB4, 0x00, 0x00}, 0x01, 4},
		{"MUL AB", []byte{0xA4}, 0x01, 5},
		{"DIV AB", []byte{0x84}, 0x01, 5},
		{"MOVX A,@DPTR at the reset stretch", []byte{0xE0}, 0x01, 3},
		{"MOVX @Ri,A with stretch 0", []byte{0xF2}, 0x00, 2},
		{"MOVX @DPTR,A with stretch 7", []byte{0xF0}, 0x07, 9},
	} {
		cpu := newFlatCPU(tc.code)
		if got := cpu.RawSFR(SFR_CKCON); got != 0x01 {
			t.Fatalf("CKCON after reset = 0x%02X, want 0x01", got)
		}
		cpu.SetRawSFR(SFR_CKCON, tc.ckcon)
		if got := cpu.Step(); got != tc.want || cpu.Cycles != uint64(tc.want) {
			t.Errorf("%s: %d cycles (Cycles = %d), want %d", tc.name, got, cpu.Cycles, tc.want)
		}
	}
}

func TestTimerClocksFollowCKCON(t *testing.T) {
	// 12 NOPs = 48 clocks: 4 ticks at clk/12, 12 at clk/4.
	for _, tc := range []struct {
		ckcon byte
		want  [3]byte // TL0, TL1, TL2
	}{{0x01, [3]byte{4, 4, 4}}, {0x09, [3]byte{12, 4, 4}}, {0x11, [3]byte{4, 12, 4}}, {0x21, [3]byte{4, 4, 12}}} {
		cpu := newFlatCPU(make([]byte, 12))
		cpu.SetRawSFR(SFR_CKCON, tc.ckcon)
		cpu.SetRawSFR(SFR_TMOD, 0x11)
		cpu.SetRawSFR(SFR_TCON, 0x50)  // TR0 | TR1
		cpu.SetRawSFR(SFR_T2CON, 0x04) // TR2
		for range 12 {
			cpu.Step()
		}
		if got := [3]byte{cpu.RawSFR(SFR_TL0), cpu.RawSFR(SFR_TL1), cpu.RawSFR(SFR_TL2)}; got != tc.want {
			t.Errorf("CKCON=0x%02X: timers = %v after 12 cycles, want %v", tc.ckcon, got, tc.want)
		}
	}

	// Timer 2 as baud-rate generator (RCLK | TCLK | TR2) counts clk/2 and reloads without TF2.
	cpu := newFlatCPU(make([]byte, 2))
	cpu.SetRawSFR(SFR_RCAP2H, 0xFF)
	cpu.SetRawSFR(SFR_RCAP2L, 0xF0)
	cpu.SetRawSFR(SFR_TH2, 0xFF)
	cpu.SetRawSFR(SFR_TL2, 0xFE)
	cpu.SetRawSFR(SFR_T2CON, 0x34)
	cpu.Step()
	cpu.Step()
	if cpu.RawSFR(SFR_TL2) != 0xF2 || cpu.RawSFR(SFR_T2CON) != 0x34 {
		t.Errorf("baud-rate generator: TL2 = 0x%02X, T2CON = 0x%02X, want 0xF2 (reloaded, +2 per cycle) and no TF2",
			cpu.RawSFR(SFR_TL2), cpu.RawSFR(SFR_T2CON))
	}
}

func TestAutoReloadTimersReloadOnEveryOverflow(t *testing.T) {
	// Timers 0 and 1 in mode 2 on clk/4, reload 0xFD (period 3), counting from 0xFE through one MOVX.
	for _, tc := range []struct {
		name    string
		stretch byte
		want    byte
	}{
		{"2 ticks, one overflow", 0, 0xFD},
		{"9 ticks, three overflows", 7, 0xFE},
	} {
		cpu := newFlatCPU([]byte{0xE0}) // MOVX A,@DPTR: 2 cycles plus the stretch
		cpu.SetRawSFR(SFR_CKCON, ckconT0M|ckconT1M|tc.stretch)
		cpu.SetRawSFR(SFR_TMOD, 0x22)
		for _, sfr := range []byte{SFR_TH0, SFR_TH1} {
			cpu.SetRawSFR(sfr, 0xFD)
		}
		for _, sfr := range []byte{SFR_TL0, SFR_TL1} {
			cpu.SetRawSFR(sfr, 0xFE)
		}
		cpu.SetRawSFR(SFR_TCON, 0x50) // TR0 | TR1
		cpu.Step()
		if tl0, tl1, tcon := cpu.RawSFR(SFR_TL0), cpu.RawSFR(SFR_TL1), cpu.RawSFR(SFR_TCON); tl0 != tc.want || tl1 != tc.want || tcon&0xA0 != 0xA0 {
			t.Errorf("%s: TL0 = 0x%02X, TL1 = 0x%02X, TCON = 0x%02X; want 0x%02X in both with TF0 and TF1 set", tc.name, tl0, tl1, tcon, tc.want)
		}
	}
}

// newIRQTestCPU runs main at 0x0080; each vector holds "INC 0x30+n; RETI" for its natural priority n.
func newIRQTestCPU(main ...byte) *CPU {
	rom := make([]byte, 0x100)
	for n, vec := range []uint16{VecExt0, VecTimer0, VecExt1, VecTimer1, VecSerial, VecTimer2, 0x3B, VecExt2, VecExt2 + 8, VecExt2 + 16, VecExt2 + 24} {
		copy(rom[vec:], []byte{0x05, byte(0x30 + n), 0x32})
	}
	copy(rom[0x80:], main)
	cpu := newFlatCPU(rom)
	cpu.PC = 0x80
	return cpu
}

func TestInterruptLatency(t *testing.T) {
	// SETB EA; INC 0x40 with Timer 0 pending: INC 0x40 runs first, then the 4-cycle vectoring LCALL.
	cpu := newIRQTestCPU(0xD2, 0xAF, 0x05, 0x40)
	cpu.SetRawSFR(SFR_IE, 0x02)
	cpu.SetRawSFR(SFR_TCON, 0x20)
	cpu.Step()
	if cpu.PC != 0x82 {
		t.Fatalf("interrupt taken right after the IE write (PC = 0x%04X)", cpu.PC)
	}
	cpu.Step()
	if cpu.IRAM[0x40] != 1 || cpu.PC != VecTimer0 || cpu.Cycles != 2+2+4 {
		t.Fatalf("IRAM[0x40] = %d, PC = 0x%04X, Cycles = %d; want 1, the Timer 0 vector, 8", cpu.IRAM[0x40], cpu.PC, cpu.Cycles)
	}

	// An IE write from outside Step (a debugger, a test) holds nothing off.
	cpu = newIRQTestCPU(0x05, 0x40)
	cpu.SetRawSFR(SFR_TCON, 0x20)
	cpu.WriteDirect(SFR_IE, 0x82)
	cpu.Step()
	if cpu.PC != VecTimer0 {
		t.Fatalf("PC = 0x%04X after an IE write between steps, want the Timer 0 vector", cpu.PC)
	}

	// RI stays set, so the serial interrupt is pending again as soon as its ISR returns.
	cpu = newIRQTestCPU(0x05, 0x40, 0x05, 0x40)
	cpu.SetRawSFR(SFR_IE, 0x90)
	cpu.SetRawSFR(SFR_SCON, 0x01)
	for range 3 { // INC 0x40 -> vector; INC 0x34; RETI
		cpu.Step()
	}
	if cpu.PC != 0x82 {
		t.Fatalf("interrupt taken right after RETI (PC = 0x%04X)", cpu.PC)
	}
	cpu.Step()
	if cpu.IRAM[0x40] != 2 || cpu.PC != VecSerial {
		t.Fatalf("after RETI + 1: IRAM[0x40] = %d, PC = 0x%04X; want 2 and the serial vector", cpu.IRAM[0x40], cpu.PC)
	}

	t.Run("last_cycle_nop_overflow", func(t *testing.T) {
		c := newIRQTestCPU(0x00, 0x00) // NOP, NOP
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFF)
		c.SetRawSFR(SFR_TCON, 0x10) // TR0=1

		if dt := c.Step(); dt != 1 || c.PC != 0x81 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("NOP #1: dt=%d PC=0x%04X TCON=0x%02X; want dt=1 PC=0x0081 TF0=1", dt, c.PC, c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.Cycles != 1+1+vectorCycles {
			t.Fatalf("NOP #2: dt=%d PC=0x%04X Cycles=%d; want dt=5 PC=0x%04X Cycles=6", dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("mul_ab_early_overflow_cycle_4", func(t *testing.T) {
		c := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles)
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFC) // overflows on cycle 4 of 5
		c.SetRawSFR(SFR_TCON, 0x10)

		if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer0 || c.Cycles != 9 {
			t.Fatalf("MUL AB early overflow: dt=%d PC=0x%04X Cycles=%d; want dt=9 PC=0x%04X Cycles=9", dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("mul_ab_last_cycle_overflow_cycle_5", func(t *testing.T) {
		c := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles), NOP (1 cycle)
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFB) // overflows on cycle 5 of 5
		c.SetRawSFR(SFR_TCON, 0x10)

		if dt := c.Step(); dt != 5 || c.PC != 0x81 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("MUL AB cycle-5 overflow: dt=%d PC=0x%04X TCON=0x%02X; want dt=5 PC=0x0081 TF0=1", dt, c.PC, c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.Cycles != 10 {
			t.Fatalf("NOP after MUL AB: dt=%d PC=0x%04X Cycles=%d; want dt=5 PC=0x%04X Cycles=10", dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("software_flag_write_setb_tf0", func(t *testing.T) {
		c := newIRQTestCPU(0xD2, 0x8D, 0x00) // SETB TF0 (2 cycles), NOP (1 cycle)
		c.SetRawSFR(SFR_IE, 0x82)

		if dt := c.Step(); dt != 2 || c.PC != 0x82 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("SETB TF0: dt=%d PC=0x%04X TCON=0x%02X; want dt=2 PC=0x0082 TF0=1", dt, c.PC, c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.Cycles != 7 {
			t.Fatalf("NOP after SETB TF0: dt=%d PC=0x%04X Cycles=%d; want dt=5 PC=0x%04X Cycles=7", dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("idle_mode_timer_overflow_wakeup", func(t *testing.T) {
		c := newIRQTestCPU(0x43, SFR_PCON, 0x01, 0x00) // ORL PCON, #0x01 (3 cycles)
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFC) // 3 cycles -> 0xFFFF, 1st Idle cycle -> 0x0000 overflow
		c.SetRawSFR(SFR_TCON, 0x10)

		if dt := c.Step(); dt != 3 || c.PC != 0x83 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
			t.Fatalf("ORL PCON,#1: dt=%d PC=0x%04X PCON=0x%02X", dt, c.PC, c.RawSFR(SFR_PCON))
		}
		if dt := c.Step(); dt != 1 || c.PC != 0x83 || c.RawSFR(SFR_PCON)&pconIdle == 0 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("Idle overflow cycle: dt=%d PC=0x%04X PCON=0x%02X TCON=0x%02X; want dt=1 IDLE=1 TF0=1",
				dt, c.PC, c.RawSFR(SFR_PCON), c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_PCON)&pconIdle != 0 {
			t.Fatalf("Idle wakeup cycle: dt=%d PC=0x%04X PCON=0x%02X; want dt=5 PC=0x%04X IDLE=0",
				dt, c.PC, c.RawSFR(SFR_PCON), VecTimer0)
		}
	})

	t.Run("max_latency_reti_plus_mul_ab", func(t *testing.T) {
		c := newIRQTestCPU(0xA4, 0x00) // MUL AB at 0x0080
		c.PC = 0x80
		c.PushPC()
		c.PC = VecExt0 + 2 // RETI instruction (0x32)
		c.irqActiveMask = 0x01
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, 0x20) // TF0 already pending

		if dt := c.Step(); dt != 4 || c.PC != 0x80 {
			t.Fatalf("RETI: dt=%d PC=0x%04X; want dt=4 PC=0x0080", dt, c.PC)
		}
		if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer0 || c.Cycles != 13 {
			t.Fatalf("MUL AB after RETI: dt=%d PC=0x%04X Cycles=%d; want dt=9 PC=0x%04X Cycles=13",
				dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("software_clears_pending_flag", func(t *testing.T) {
		c := newIRQTestCPU(0xC2, 0x8D, 0x00) // CLR TF0 (2 cycles), NOP
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, 0x20) // TF0 pending before CLR TF0

		if dt := c.Step(); dt != 2 || c.PC != 0x82 || c.RawSFR(SFR_TCON)&0x20 != 0 {
			t.Fatalf("CLR TF0: dt=%d PC=0x%04X TCON=0x%02X", dt, c.PC, c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1 || c.PC != 0x83 {
			t.Fatalf("NOP after CLR TF0: dt=%d PC=0x%04X; want dt=1 PC=0x0083", dt, c.PC)
		}
	})

	t.Run("clr_tf0_final_cycle_overflow_defers", func(t *testing.T) {
		c := newIRQTestCPU(0xC2, 0x8D, 0x00) // CLR TF0 (2 cycles), NOP
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFE)  // overflows on cycle 2 (final cycle) of CLR TF0
		c.SetRawSFR(SFR_TCON, 0x30) // TR0=1, TF0=1 pending before CLR TF0

		if dt := c.Step(); dt != 2 || c.PC != 0x82 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("CLR TF0 w/ final-cycle overflow: dt=%d PC=0x%04X TCON=0x%02X; want dt=2 PC=0x0082 TF0=1",
				dt, c.PC, c.RawSFR(SFR_TCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.Cycles != 7 {
			t.Fatalf("NOP after CLR TF0: dt=%d PC=0x%04X Cycles=%d; want dt=5 PC=0x%04X Cycles=7",
				dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("clr_tf0_early_cycle_overflow_vectors", func(t *testing.T) {
		c := newIRQTestCPU(0xC2, 0x8D, 0x00) // CLR TF0 (2 cycles), NOP
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFF)  // overflows on cycle 1 (early cycle) of CLR TF0
		c.SetRawSFR(SFR_TCON, 0x30) // TR0=1, TF0=1

		if dt := c.Step(); dt != 2+vectorCycles || c.PC != VecTimer0 || c.Cycles != 6 {
			t.Fatalf("CLR TF0 w/ early overflow: dt=%d PC=0x%04X Cycles=%d; want dt=6 PC=0x%04X Cycles=6",
				dt, c.PC, c.Cycles, VecTimer0)
		}
	})

	t.Run("mov_tcon_clear_tf0_with_tf1_pending", func(t *testing.T) {
		c := newIRQTestCPU(0x75, SFR_TCON, 0x90, 0x00) // MOV TCON, #0x90 (3 cycles: TF1=1, TR0=1, TF0=0)
		c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c.SetRawSFR(SFR_IE, 0x8A) // EA=1, ET1=1, ET0=1
		c.SetRawSFR(SFR_TMOD, 0x01)
		c.SetRawSFR(SFR_TH0, 0xFF)
		c.SetRawSFR(SFR_TL0, 0xFD)  // overflows on cycle 3 (final cycle) of MOV TCON
		c.SetRawSFR(SFR_TCON, 0xB0) // TF1=1, TF0=1, TR0=1

		if dt := c.Step(); dt != 3+vectorCycles || c.PC != VecTimer1 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("MOV TCON clear TF0 w/ TF1 pending: dt=%d PC=0x%04X TCON=0x%02X; want dt=7 PC=0x%04X TF0=1",
				dt, c.PC, c.RawSFR(SFR_TCON), VecTimer1)
		}
	})

	t.Run("clr_ti_final_cycle_serial_tx_defers", func(t *testing.T) {
		c := newIRQTestCPU(0xC2, 0x99, 0x00) // CLR TI (2 cycles), NOP
		c.SetRawSFR(SFR_IE, 0x90)            // EA=1, ES0=1
		c.SetRawSFR(SFR_SCON, 0x52)          // Mode 1, REN=1, TI=1
		c.SetRawSFR(SFR_TCON, 0x40)          // TR1=1
		c.StartSerial0TX(2)                  // expires on cycle 2 (final cycle) of CLR TI

		if dt := c.Step(); dt != 2 || c.PC != 0x82 || c.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("CLR TI w/ final-cycle TX completion: dt=%d PC=0x%04X SCON=0x%02X; want dt=2 PC=0x0082 TI=1",
				dt, c.PC, c.RawSFR(SFR_SCON))
		}
		if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecSerial || c.Cycles != 7 {
			t.Fatalf("NOP after CLR TI: dt=%d PC=0x%04X Cycles=%d; want dt=5 PC=0x%04X Cycles=7",
				dt, c.PC, c.Cycles, VecSerial)
		}
	})

	t.Run("step_timers_and_interrupts_direct", func(t *testing.T) {
		// Pre-existing TF0 dispatches immediately.
		c1 := newIRQTestCPU(0x00)
		c1.SetRawSFR(SFR_IE, 0x82)
		c1.SetRawSFR(SFR_TCON, 0x20)
		c1.StepTimersAndInterrupts(1)
		if c1.PC != VecTimer0 || c1.Cycles != vectorCycles {
			t.Fatalf("direct pre-existing TF0: PC=0x%04X Cycles=%d; want PC=0x%04X Cycles=%d",
				c1.PC, c1.Cycles, VecTimer0, vectorCycles)
		}

		// Early overflow dispatches immediately.
		c2 := newIRQTestCPU(0x00)
		c2.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c2.SetRawSFR(SFR_IE, 0x82)
		c2.SetRawSFR(SFR_TMOD, 0x01)
		c2.SetRawSFR(SFR_TH0, 0xFF)
		c2.SetRawSFR(SFR_TL0, 0xFF)
		c2.SetRawSFR(SFR_TCON, 0x10)
		c2.StepTimersAndInterrupts(2)
		if c2.PC != VecTimer0 || c2.Cycles != vectorCycles {
			t.Fatalf("direct early overflow: PC=0x%04X Cycles=%d; want PC=0x%04X Cycles=%d",
				c2.PC, c2.Cycles, VecTimer0, vectorCycles)
		}

		// Final-cycle overflow defers until next call.
		c3 := newIRQTestCPU(0x00)
		c3.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
		c3.SetRawSFR(SFR_IE, 0x82)
		c3.SetRawSFR(SFR_TMOD, 0x01)
		c3.SetRawSFR(SFR_TH0, 0xFF)
		c3.SetRawSFR(SFR_TL0, 0xFE)
		c3.SetRawSFR(SFR_TCON, 0x10)
		c3.StepTimersAndInterrupts(2)
		if c3.PC != 0x80 || c3.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("direct final-cycle overflow should defer: PC=0x%04X TCON=0x%02X", c3.PC, c3.RawSFR(SFR_TCON))
		}
		c3.StepTimersAndInterrupts(1)
		if c3.PC != VecTimer0 || c3.Cycles != vectorCycles {
			t.Fatalf("direct follow-up after final-cycle overflow: PC=0x%04X Cycles=%d", c3.PC, c3.Cycles)
		}
	})

	t.Run("movx_stretch_early_vs_final_and_reti_max_latency", func(t *testing.T) {
		for _, stretch := range []byte{0, 1, 7} {
			cyc := uint32(movxBaseCycles) + uint32(stretch)
			// Early overflow on cycle cyc-1 vectors immediately at the end of MOVX.
			ce := newIRQTestCPU(0xE0, 0x00) // MOVX A, @DPTR; NOP
			ce.SetRawSFR(SFR_CKCON, ckconT0M|stretch)
			ce.SetRawSFR(SFR_IE, 0x82)
			ce.SetRawSFR(SFR_TMOD, 0x01)
			ce.SetRawSFR(SFR_TH0, 0xFF)
			ce.SetRawSFR(SFR_TL0, byte(0x100-(cyc-1)))
			ce.SetRawSFR(SFR_TCON, 0x10)
			if dt := ce.Step(); dt != cyc+vectorCycles || ce.PC != VecTimer0 {
				t.Fatalf("MOVX stretch=%d early overflow: dt=%d PC=0x%04X; want dt=%d PC=0x%04X",
					stretch, dt, ce.PC, cyc+vectorCycles, VecTimer0)
			}

			// Final-cycle overflow on cycle cyc defers vectoring to the following NOP.
			cf := newIRQTestCPU(0xE0, 0x00)
			cf.SetRawSFR(SFR_CKCON, ckconT0M|stretch)
			cf.SetRawSFR(SFR_IE, 0x82)
			cf.SetRawSFR(SFR_TMOD, 0x01)
			cf.SetRawSFR(SFR_TH0, 0xFF)
			cf.SetRawSFR(SFR_TL0, byte(0x100-cyc))
			cf.SetRawSFR(SFR_TCON, 0x10)
			if dt := cf.Step(); dt != cyc || cf.PC != 0x81 || cf.RawSFR(SFR_TCON)&0x20 == 0 {
				t.Fatalf("MOVX stretch=%d final overflow: dt=%d PC=0x%04X TCON=0x%02X; want dt=%d PC=0x0081 TF0=1",
					stretch, dt, cf.PC, cf.RawSFR(SFR_TCON), cyc)
			}
			if dt := cf.Step(); dt != 1+vectorCycles || cf.PC != VecTimer0 {
				t.Fatalf("NOP after MOVX stretch=%d final overflow: dt=%d PC=0x%04X; want dt=%d PC=0x%04X",
					stretch, dt, cf.PC, 1+vectorCycles, VecTimer0)
			}
		}

		// Max latency RETI (4) + MOVX stretch=7 (9) + vector LCALL (4) = 17 cycles.
		cm := newIRQTestCPU(0xE0, 0x00)
		cm.PC = 0x80
		cm.PushPC()
		cm.PC = VecExt0 + 2 // RETI
		cm.irqActiveMask = irqPrioLow
		cm.SetRawSFR(SFR_CKCON, 0x07)
		cm.SetRawSFR(SFR_IE, 0x82)
		cm.SetRawSFR(SFR_TCON, 0x20)
		if dt := cm.Step(); dt != 4 || cm.PC != 0x80 {
			t.Fatalf("RETI before MOVX: dt=%d PC=0x%04X; want dt=4 PC=0x0080", dt, cm.PC)
		}
		if dt := cm.Step(); dt != 9+vectorCycles || cm.PC != VecTimer0 || cm.Cycles != 17 {
			t.Fatalf("MOVX stretch=7 after RETI: dt=%d PC=0x%04X Cycles=%d; want dt=13 PC=0x%04X Cycles=17",
				dt, cm.PC, cm.Cycles, VecTimer0)
		}
	})

	t.Run("timer_overflow_during_vector_lcall", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			pt0  bool
		}{
			{"low_prio_waits_for_reti_plus_1", false},
			{"high_prio_preempts_first_isr_instr", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rom := make([]byte, 0x100)
				copy(rom[0x80:], []byte{0x00, 0x00})            // NOP; NOP
				copy(rom[VecExt0:], []byte{0x00, 0x32})         // NOP; RETI
				copy(rom[VecTimer0:], []byte{0x05, 0x31, 0x32}) // INC 0x31; RETI
				c := newFlatCPU(rom)
				c.PC = 0x80
				c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
				c.SetRawSFR(SFR_TMOD, 0x01)
				c.SetRawSFR(SFR_TH0, 0xFF)
				c.SetRawSFR(SFR_TL0, 0xFD)  // 1 (NOP) + 2 (of 4-cycle LCALL) overflows; ends at 0x0002
				c.SetRawSFR(SFR_TCON, 0x13) // TR0=1, IT0=1, IE0=1
				c.SetRawSFR(SFR_IE, 0x83)   // EA | ET0 | EX0
				if tc.pt0 {
					c.SetRawSFR(SFR_IP, 0x02) // PT0=1
				}

				if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecExt0 || c.RawSFR(SFR_TCON)&0x20 == 0 {
					t.Fatalf("vector LCALL step: dt=%d PC=0x%04X TCON=0x%02X; want dt=5 PC=0x%04X TF0=1",
						dt, c.PC, c.RawSFR(SFR_TCON), VecExt0)
				}
				if got := (uint16(c.RawSFR(SFR_TH0)) << 8) | uint16(c.RawSFR(SFR_TL0)); got != 0x0002 {
					t.Fatalf("TH0:TL0 after vector LCALL = 0x%04X, want 0x0002", got)
				}

				if tc.pt0 {
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.irqActiveMask != (irqPrioLow|irqPrioHigh) {
						t.Fatalf("high-prio ET0 preemption: dt=%d PC=0x%04X active=0x%02X", dt, c.PC, c.irqActiveMask)
					}
					c.Step() // INC 0x31
					c.Step() // RETI -> VecExt0+1
					if c.PC != VecExt0+1 || c.irqActiveMask != irqPrioLow {
						t.Fatalf("after ET0 RETI: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
					}
					c.Step() // RETI -> 0x81
					if c.PC != 0x81 || c.irqActiveMask != 0 || c.IRAM[0x31] != 1 {
						t.Fatalf("after EX0 RETI: PC=0x%04X active=0x%02X [0x31]=%d", c.PC, c.irqActiveMask, c.IRAM[0x31])
					}
				} else {
					if dt := c.Step(); dt != 1 || c.PC != VecExt0+1 || c.RawSFR(SFR_TCON)&0x20 == 0 {
						t.Fatalf("low-prio ET0 preempted EX0: dt=%d PC=0x%04X TCON=0x%02X", dt, c.PC, c.RawSFR(SFR_TCON))
					}
					c.Step() // RETI -> 0x81 (hold-off)
					if c.PC != 0x81 || c.irqActiveMask != 0 {
						t.Fatalf("after EX0 RETI: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
					}
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 {
						t.Fatalf("NOP after EX0 RETI: dt=%d PC=0x%04X; want dt=5 PC=0x%04X", dt, c.PC, VecTimer0)
					}
					c.Step() // INC 0x31
					c.Step() // RETI -> 0x82
					if c.PC != 0x82 || c.IRAM[0x31] != 1 {
						t.Fatalf("after ET0 RETI: PC=0x%04X [0x31]=%d", c.PC, c.IRAM[0x31])
					}
				}
			})
		}
	})
}

func TestExternalInterrupts(t *testing.T) {
	// Edge-triggered IE0/IE1 are auto-cleared on vectoring.
	for _, tcon := range []byte{0x03, 0x0C} {
		cpu := newIRQTestCPU(0x00)
		cpu.SetRawSFR(SFR_IE, 0x85)
		cpu.SetRawSFR(SFR_TCON, tcon)
		if got := cpu.Step(); got != 1+vectorCycles {
			t.Errorf("TCON=0x%02X: Step returned %d cycles, want NOP + vectoring = %d", tcon, got, 1+vectorCycles)
		}
		if cpu.RawSFR(SFR_TCON)&0x0A != 0 || (cpu.PC != VecExt0 && cpu.PC != VecExt1) {
			t.Errorf("TCON=0x%02X: PC = 0x%04X, TCON = 0x%02X; want a vector with the flag cleared", tcon, cpu.PC, cpu.RawSFR(SFR_TCON))
		}
	}

	// INT2..INT5: EXIF.4..7 enabled by EIE.0..3; software clears the flags.
	for n := range 4 {
		cpu := newIRQTestCPU(0x00, 0x00)
		cpu.SetRawSFR(SFR_IE, 0x80)
		cpu.SetRawSFR(SFR_EXIF, 0x10<<n)
		cpu.Step()
		if cpu.PC != 0x81 {
			t.Fatalf("INT%d taken with EIE = 0 (PC = 0x%04X)", n+2, cpu.PC)
		}
		cpu.SetRawSFR(SFR_EIE, 1<<n)
		cpu.Step()
		if want := VecExt2 + 8*uint16(n); cpu.PC != want || cpu.RawSFR(SFR_EXIF) != 0x10<<n {
			t.Errorf("INT%d: PC = 0x%04X, EXIF = 0x%02X; want 0x%04X with the flag still set", n+2, cpu.PC, cpu.RawSFR(SFR_EXIF), want)
		}
	}

	// A high-priority INT2 (EIP.0) preempts the low-priority Timer 0 ISR.
	cpu := newIRQTestCPU(0x00)
	cpu.SetRawSFR(SFR_IE, 0x82)
	cpu.SetRawSFR(SFR_TCON, 0x20)
	cpu.Step()
	cpu.SetRawSFR(SFR_EIE, 0x01)
	cpu.SetRawSFR(SFR_EIP, 0x01)
	cpu.SetRawSFR(SFR_EXIF, 0x10)
	cpu.Step()
	if cpu.PC != VecExt2 {
		t.Errorf("PC = 0x%04X, want INT2 preempting the Timer 0 ISR", cpu.PC)
	}

	t.Run("level_sensitive_pin_held_preserves_IE0_and_IE1", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			ie     byte
			ieBit  byte
			vec    uint16
			setPin func(*CPU, bool)
		}{
			{"EX0", 0x81, 1 << 1, VecExt0, (*CPU).SetINT0Pin},
			{"EX1", 0x84, 1 << 3, VecExt1, (*CPU).SetINT1Pin},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newIRQTestCPU(0x00, 0x00, 0x00)
				c.SetRawSFR(SFR_IE, tc.ie)
				tc.setPin(c, false) // ITn=0 (level-sensitive): asserts IEn directly from pin
				if c.RawSFR(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("driving pin low did not assert IEn: TCON=0x%02X", c.RawSFR(SFR_TCON))
				}

				c.Step() // NOP -> vectors to EXn
				if c.PC != tc.vec || c.RawSFR(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("vectoring cleared level-held IEn: PC=0x%04X TCON=0x%02X", c.PC, c.RawSFR(SFR_TCON))
				}
				c.Step() // INC 0x30+n
				c.Step() // RETI -> 0x81 (1-instruction hold-off)
				if c.PC != 0x81 || c.RawSFR(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("after RETI: PC=0x%04X TCON=0x%02X", c.PC, c.RawSFR(SFR_TCON))
				}
				c.Step() // NOP at 0x81 -> re-enters EXn while pin stays low
				if c.PC != tc.vec || c.RawSFR(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("held pin did not re-enter EXn: PC=0x%04X TCON=0x%02X", c.PC, c.RawSFR(SFR_TCON))
				}
				c.Step() // INC
				c.Step() // RETI -> 0x82
				tc.setPin(c, true)
				if c.RawSFR(SFR_TCON)&tc.ieBit != 0 {
					t.Fatalf("releasing pin did not clear level-sensitive IEn: TCON=0x%02X", c.RawSFR(SFR_TCON))
				}
				c.Step() // NOP at 0x82 -> does not re-enter
				if c.PC != 0x83 {
					t.Fatalf("released pin re-entered EXn: PC=0x%04X", c.PC)
				}
			})
		}
	})

	t.Run("edge_sensitive_pin_held_autoclears_IE0_and_IE1", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			ie     byte
			tcon   byte
			ieBit  byte
			vec    uint16
			setPin func(*CPU, bool)
		}{
			{"EX0", 0x81, 0x03, 1 << 1, VecExt0, (*CPU).SetINT0Pin},
			{"EX1", 0x84, 0x0C, 1 << 3, VecExt1, (*CPU).SetINT1Pin},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newIRQTestCPU(0x00, 0x00)
				c.SetRawSFR(SFR_IE, tc.ie)
				c.SetRawSFR(SFR_TCON, tc.tcon) // ITn=1 (edge-sensitive), IEn=1
				tc.setPin(c, false)            // external pin held low
				tc.setPin(c, true)             // releasing pin must not clear latched edge IEn
				if c.RawSFR(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("releasing pin cleared edge-sensitive IEn: TCON=0x%02X", c.RawSFR(SFR_TCON))
				}
				tc.setPin(c, false) // hold low during vectoring

				c.Step() // NOP -> vectors to EXn and auto-clears IEn even though pin is low
				if c.PC != tc.vec || c.RawSFR(SFR_TCON)&tc.ieBit != 0 {
					t.Fatalf("edge-sensitive IEn not auto-cleared: PC=0x%04X TCON=0x%02X", c.PC, c.RawSFR(SFR_TCON))
				}
			})
		}
	})

	t.Run("level_mode_masks_sw_writes_and_tracks_pin", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			ie      byte
			itBit   byte
			ieBit   byte
			tconBit byte // bit address of IEn in TCON
			vec     uint16
			setPin  func(*CPU, bool)
		}{
			{"EX0", 0x81, tconIT0, tconIE0, 0x89, VecExt0, (*CPU).SetINT0Pin},
			{"EX1", 0x84, tconIT1, tconIE1, 0x8B, VecExt1, (*CPU).SetINT1Pin},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// 1. Pin high: SETB IEn / MOV TCON,#IEn cannot raise a spurious level interrupt,
				// and a stale raw backing bit neither reads high nor dispatches.
				c := newIRQTestCPU(0xD2, tc.tconBit, 0x00) // SETB IEn; NOP
				c.SetRawSFR(SFR_IE, tc.ie)
				c.Step() // SETB IEn
				if got := c.ReadDirect(SFR_TCON); got&tc.ieBit != 0 || c.PC != 0x82 {
					t.Fatalf("SETB IEn in level mode raised flag/IRQ: TCON=0x%02X PC=0x%04X", got, c.PC)
				}
				c.WriteDirect(SFR_TCON, tc.ieBit)
				if got := c.ReadDirect(SFR_TCON); got&tc.ieBit != 0 {
					t.Fatalf("WriteDirect(TCON, IEn) in level mode set IEn: TCON=0x%02X", got)
				}
				c.SetRawSFR(SFR_TCON, tc.ieBit)
				if got := c.ReadDirect(SFR_TCON); got&tc.ieBit != 0 {
					t.Fatalf("ReadDirect(TCON) leaked stale raw IEn with pin high: TCON=0x%02X", got)
				}
				c.Step() // NOP must not vector
				if c.PC != 0x83 {
					t.Fatalf("stale raw IEn dispatched with pin high: PC=0x%04X", c.PC)
				}

				// 2. Pin low: MOV TCON,#0x50 and CLR IEn cannot clear IEn or cancel dispatch.
				c2 := newIRQTestCPU(0x75, SFR_TCON, 0x50, 0x00) // MOV TCON,#0x50; NOP
				c2.SetRawSFR(SFR_IE, tc.ie)
				tc.setPin(c2, false)
				c2.Step() // MOV TCON,#0x50
				if got := c2.ReadDirect(SFR_TCON); got&tc.ieBit == 0 {
					t.Fatalf("MOV TCON,#0x50 cleared level-held IEn: TCON=0x%02X", got)
				}
				if c2.PC != tc.vec {
					t.Fatalf("level-held IEn did not dispatch after MOV TCON,#0x50: PC=0x%04X", c2.PC)
				}

				// 3. Switching ITn from 1->0 while pin is held low immediately reflects IEn=1
				// via ReadDirect/JB and dispatches.
				c3 := newIRQTestCPU(0x20, tc.tconBit, 0x02, 0x00, 0x00) // JB IEn, +2; NOP; NOP
				c3.SetRawSFR(SFR_TCON, tc.itBit)                        // edge mode, IEn=0
				tc.setPin(c3, false)                                    // latches IEn=1 in edge mode
				c3.WriteDirect(SFR_TCON, tc.itBit)                      // clear latched IEn=0 while pin stays low
				if got := c3.ReadDirect(SFR_TCON); got&tc.ieBit != 0 {
					t.Fatalf("edge mode showed IEn=1 after clearing: TCON=0x%02X", got)
				}
				c3.WriteDirect(SFR_TCON, 0x00) // switch ITn 1->0 while pin low
				if got := c3.ReadDirect(SFR_TCON); got&tc.ieBit == 0 {
					t.Fatalf("switching ITn 1->0 while low did not expose IEn=1: TCON=0x%02X", got)
				}
				c3.Step() // JB IEn, +2 must take branch to 0x85
				if c3.PC != 0x85 {
					t.Fatalf("JB IEn did not see level-derived IEn: PC=0x%04X", c3.PC)
				}
			})
		}
	})

	t.Run("edge_mode_latches_inside_SetINTxPin", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			ie     byte
			itBit  byte
			ieBit  byte
			vec    uint16
			setPin func(*CPU, bool)
		}{
			{"EX0", 0x81, tconIT0, tconIE0, VecExt0, (*CPU).SetINT0Pin},
			{"EX1", 0x84, tconIT1, tconIE1, VecExt1, (*CPU).SetINT1Pin},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := newIRQTestCPU(0x00, 0x00, 0x00)
				c.SetRawSFR(SFR_IE, tc.ie)
				c.SetRawSFR(SFR_TCON, tc.itBit) // edge mode

				// Falling edge latches IEn.
				tc.setPin(c, false)
				if c.ReadDirect(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("falling edge did not latch IEn: TCON=0x%02X", c.ReadDirect(SFR_TCON))
				}
				// Rising edge does not clear latched IEn.
				tc.setPin(c, true)
				if c.ReadDirect(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("rising edge cleared latched IEn: TCON=0x%02X", c.ReadDirect(SFR_TCON))
				}
				// Vectoring clears IEn.
				c.Step()
				if c.PC != tc.vec || c.ReadDirect(SFR_TCON)&tc.ieBit != 0 {
					t.Fatalf("vectoring failed: PC=0x%04X TCON=0x%02X", c.PC, c.ReadDirect(SFR_TCON))
				}
				// Falling edge then held low: second low call does not re-latch after clear.
				tc.setPin(c, false)
				c.WriteDirect(SFR_TCON, tc.itBit) // clear latched IEn
				tc.setPin(c, false)               // still low -> no edge
				if c.ReadDirect(SFR_TCON)&tc.ieBit != 0 {
					t.Fatalf("steady low re-latched edge IEn: TCON=0x%02X", c.ReadDirect(SFR_TCON))
				}
				// Rising then falling edge latches again.
				tc.setPin(c, true)
				tc.setPin(c, false)
				if c.ReadDirect(SFR_TCON)&tc.ieBit == 0 {
					t.Fatalf("second falling edge did not latch IEn: TCON=0x%02X", c.ReadDirect(SFR_TCON))
				}
			})
		}
	})
}

func TestIRQInhibitOpcodeAudit(t *testing.T) {
	// Every opcode class writing IE must inhibit vectoring for the write instruction and dispatch
	// only after the following NOP. (IP/EIE/EIP/EICON write hold-offs are covered by
	// TestNaturalAndEqualPriorityInterruptArbitration and TestPFIPriorityTierAndNesting.)
	writeCases := []struct {
		name string
		code []byte
		prep func(c *CPU)
	}{
		{"MOV_IE_imm", []byte{0x75, SFR_IE, 0x83, 0x00}, nil},
		{"MOV_IE_A", []byte{0xF5, SFR_IE, 0x00}, func(c *CPU) { c.SetA(0x83) }},
		{"MOV_IE_R0", []byte{0x88, SFR_IE, 0x00}, func(c *CPU) { c.SetR(0, 0x83) }},
		{"MOV_IE_atR0", []byte{0x86, SFR_IE, 0x00}, func(c *CPU) { c.SetR(0, 0x40); c.IRAM[0x40] = 0x83 }},
		{"MOV_IE_direct", []byte{0x85, 0x40, SFR_IE, 0x00}, func(c *CPU) { c.IRAM[0x40] = 0x83 }},
		{"SETB_EX0", []byte{0xD2, 0xA8, 0x00}, nil},
		{"CLR_EX0", []byte{0xC2, 0xA8, 0x00}, func(c *CPU) { c.SetRawSFR(SFR_IE, 0x83) }},
		{"CPL_EX0", []byte{0xB2, 0xA8, 0x00}, nil},
		{"MOV_EX0_C", []byte{0x92, 0xA8, 0x00}, func(c *CPU) { c.SetCY(true) }},
		{"JBC_EX0_taken", []byte{0x10, 0xA8, 0x00, 0x00}, func(c *CPU) { c.SetRawSFR(SFR_IE, 0x83) }},
		{"ORL_IE_A", []byte{0x42, SFR_IE, 0x00}, func(c *CPU) { c.SetA(0x01) }},
		{"ORL_IE_imm", []byte{0x43, SFR_IE, 0x01, 0x00}, nil},
		{"ANL_IE_A", []byte{0x52, SFR_IE, 0x00}, func(c *CPU) { c.SetA(0xFE); c.SetRawSFR(SFR_IE, 0x83) }},
		{"ANL_IE_imm", []byte{0x53, SFR_IE, 0xFE, 0x00}, func(c *CPU) { c.SetRawSFR(SFR_IE, 0x83) }},
		{"XRL_IE_A", []byte{0x62, SFR_IE, 0x00}, func(c *CPU) { c.SetA(0x01) }},
		{"XRL_IE_imm", []byte{0x63, SFR_IE, 0x01, 0x00}, nil},
		{"INC_IE", []byte{0x05, SFR_IE, 0x00}, nil},
		{"DEC_IE", []byte{0x15, SFR_IE, 0x00}, func(c *CPU) { c.SetRawSFR(SFR_IE, 0x83) }},
		{"DJNZ_IE", []byte{0xD5, SFR_IE, 0x00, 0x00}, func(c *CPU) { c.SetRawSFR(SFR_IE, 0x83) }},
		{"XCH_A_IE", []byte{0xC5, SFR_IE, 0x00}, func(c *CPU) { c.SetA(0x83) }},
		{"POP_IE", []byte{0xD0, SFR_IE, 0x00}, func(c *CPU) { c.PushByte(0x83) }},
	}

	for _, tc := range writeCases {
		t.Run("write/"+tc.name, func(t *testing.T) {
			c := newIRQTestCPU(tc.code...)
			c.SetRawSFR(SFR_IE, 0x82) // EA=1, ET0=1 already eligible before instruction
			c.SetRawSFR(SFR_TCON, 0x20)
			if tc.prep != nil {
				tc.prep(c)
			}
			wantNextPC := uint16(0x80 + len(tc.code) - 1)
			c.Step()
			if c.PC != wantNextPC || !c.irqInhibit {
				t.Fatalf("vectored without hold-off on %s: PC=0x%04X irqInhibit=%v, want PC=0x%04X irqInhibit=true",
					tc.name, c.PC, c.irqInhibit, wantNextPC)
			}
			c.Step()
			if c.PC != VecTimer0 {
				t.Fatalf("after hold-off NOP on %s: PC=0x%04X, want 0x%04X", tc.name, c.PC, VecTimer0)
			}
		})
	}

	// Read-only accesses to IE, IP, EIE, EIP, and EICON must NOT trigger hold-off.
	readCases := []struct {
		name string
		code []byte
	}{
		{"MOV_A_IE", []byte{0xE5, SFR_IE, 0x00}},
		{"PUSH_IE", []byte{0xC0, SFR_IE, 0x00}},
		{"JB_EA", []byte{0x20, 0xAF, 0x00, 0x00}},
		{"JNB_EX0", []byte{0x30, 0xA8, 0x00, 0x00}},
		{"JBC_EX0_not_taken", []byte{0x10, 0xA8, 0x00, 0x00}},
		{"MOV_40_IE_src", []byte{0x85, SFR_IE, 0x40, 0x00}},
		{"MOV_C_EA", []byte{0xA2, 0xAF, 0x00}},
		{"ORL_C_EA", []byte{0x72, 0xAF, 0x00}},
		{"ANL_C_EA", []byte{0x82, 0xAF, 0x00}},
		{"CJNE_A_IE", []byte{0xB5, SFR_IE, 0x00, 0x00}},
		{"MOV_A_IP", []byte{0xE5, SFR_IP, 0x00}},
		{"MOV_A_EIE", []byte{0xE5, SFR_EIE, 0x00}},
		{"MOV_A_EIP", []byte{0xE5, SFR_EIP, 0x00}},
		{"MOV_A_EICON", []byte{0xE5, SFR_EICON, 0x00}},
	}

	for _, tc := range readCases {
		t.Run("read/"+tc.name, func(t *testing.T) {
			c := newIRQTestCPU(tc.code...)
			c.SetRawSFR(SFR_IE, 0x82) // EA=1, ET0=1, EX0=0
			c.SetRawSFR(SFR_TCON, 0x20)
			c.Step()
			if c.PC != VecTimer0 || c.irqInhibit {
				t.Fatalf("read-only %s unexpectedly held off interrupt: PC=0x%04X irqInhibit=%v, want PC=0x%04X irqInhibit=false",
					tc.name, c.PC, c.irqInhibit, VecTimer0)
			}
		})
	}
}

func TestDualDataPointer(t *testing.T) {
	// MOV DPTR,#0x1234; INC DPS; MOV DPTR,#0x5678; INC DPTR; INC DPS (toggles back); INC DPTR
	cpu := newFlatCPU([]byte{0x90, 0x12, 0x34, 0x05, 0x86, 0x90, 0x56, 0x78, 0xA3, 0x05, 0x86, 0xA3})
	for range 6 {
		cpu.Step()
	}
	dptr0 := uint16(cpu.RawSFR(SFR_DPH))<<8 | uint16(cpu.RawSFR(SFR_DPL))
	dptr1 := uint16(cpu.RawSFR(SFR_DPH1))<<8 | uint16(cpu.RawSFR(SFR_DPL1))
	if dptr0 != 0x1235 || dptr1 != 0x5679 || cpu.RawSFR(SFR_DPS) != 0 {
		t.Fatalf("DPTR0 = 0x%04X, DPTR1 = 0x%04X, DPS = 0x%02X; want 0x1235, 0x5679, 0x00", dptr0, dptr1, cpu.RawSFR(SFR_DPS))
	}
}

func TestIdleModePCONWakesOnInterrupt(t *testing.T) {
	// 0x0000: ORL PCON, #1  (enter Idle Mode)
	// 0x0003: INC 0x30      (runs only after Timer 0 ISR wakes CPU)
	// 0x0005: SJMP $
	// 0x000B (VecTimer0):
	//   INC 0x31
	//   RETI
	var rom [32]byte
	copy(rom[0x0000:], []byte{
		0x43, SFR_PCON, 0x01, // ORL PCON, #1
		0x05, 0x30, // INC 0x30
		0x80, 0xFE, // SJMP $
	})
	copy(rom[VecTimer0:], []byte{
		0x05, 0x31, // INC 0x31
		0x32, // RETI
	})

	cpu := newFlatCPU(rom[:])
	cpu.SetRawSFR(SFR_CKCON, 0x09) // T0M: Timer 0 counts every cycle (clk/4), not every third (clk/12)
	cpu.SetRawSFR(SFR_IE, 0x82)    // EA=1, ET0=1
	cpu.SetRawSFR(SFR_TMOD, 0x01)  // Timer 0 Mode 1 (16-bit)
	cpu.SetRawSFR(SFR_TH0, 0xFF)
	cpu.SetRawSFR(SFR_TL0, 0xF6)  // overflows after 10 cycles
	cpu.SetRawSFR(SFR_TCON, 0x10) // TR0=1

	// Step 1 executes ORL PCON, #1 (2 cycles), entering Idle Mode with PC=0x0003.
	cpu.Step()
	if cpu.PC != 0x0003 || (cpu.RawSFR(SFR_PCON)&0x01) == 0 {
		t.Fatalf("after ORL PCON, #1: PC=0x%04X PCON=0x%02X, want PC=0x0003 PCON.0=1", cpu.PC, cpu.RawSFR(SFR_PCON))
	}

	// Next 5 steps stay halted in Idle Mode: PC must not advance past 0x0003 and IRAM[0x30] stays 0.
	for range 5 {
		cpu.Step()
	}
	if cpu.PC != 0x0003 || cpu.IRAM[0x30] != 0 || cpu.IRAM[0x31] != 0 {
		t.Fatalf("CPU did not stay halted in Idle Mode: PC=0x%04X [0x30]=%d [0x31]=%d", cpu.PC, cpu.IRAM[0x30], cpu.IRAM[0x31])
	}

	// Continue stepping past Timer 0 overflow -> ISR wakes CPU, clears PCON.0, RETI resumes at INC 0x30.
	for range 10 {
		cpu.Step()
	}
	if (cpu.RawSFR(SFR_PCON) & 0x01) != 0 {
		t.Fatalf("PCON.0 still set after wakeup: 0x%02X", cpu.RawSFR(SFR_PCON))
	}
	if cpu.IRAM[0x31] != 1 || cpu.IRAM[0x30] != 1 {
		t.Fatalf("post-wakeup counts: ISR[0x31]=%d main[0x30]=%d, want 1, 1", cpu.IRAM[0x31], cpu.IRAM[0x30])
	}

	t.Run("firmware_wakeup_sources", func(t *testing.T) {
		const mainAddr = 0x0030
		newIdleCPU := func(vec uint16, main []byte) *CPU {
			r := make([]byte, 0x60)
			copy(r[mainAddr:], main)
			copy(r[vec:], []byte{0x05, 0x31, 0x32}) // INC 0x31; RETI
			c := newFlatCPU(r)
			c.PC = mainAddr
			return c
		}
		baseMain := []byte{
			0x43, SFR_PCON, 0x01, // ORL PCON, #1
			0x05, 0x30, // INC 0x30
			0x80, 0xFE, // SJMP $
		}

		t.Run("ex0_level_pin_held", func(t *testing.T) {
			c := newIdleCPU(VecExt0, baseMain)
			c.SetRawSFR(SFR_IE, 0x81) // EA | EX0
			c.Step()                  // ORL PCON, #1
			for range 3 {
				c.Step()
				if c.PC != mainAddr+3 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
					t.Fatalf("did not stay idle: PC=0x%04X PCON=0x%02X", c.PC, c.RawSFR(SFR_PCON))
				}
			}
			c.SetINT0Pin(false) // IT0=0 -> asserts IE0
			c.Step()
			if c.PC != VecExt0 || c.RawSFR(SFR_PCON)&pconIdle != 0 || c.RawSFR(SFR_TCON)&0x02 == 0 {
				t.Fatalf("EX0 level wakeup: PC=0x%04X PCON=0x%02X TCON=0x%02X", c.PC, c.RawSFR(SFR_PCON), c.RawSFR(SFR_TCON))
			}
			c.SetINT0Pin(true) // release pin -> clears IE0
			for range 3 {
				c.Step()
			}
			if c.IRAM[0x31] != 1 || c.IRAM[0x30] != 1 {
				t.Fatalf("counts: ISR=%d main=%d, want 1, 1", c.IRAM[0x31], c.IRAM[0x30])
			}
		})

		t.Run("ex1_edge_latched", func(t *testing.T) {
			c := newIdleCPU(VecExt1, baseMain)
			c.SetRawSFR(SFR_IE, 0x84)   // EA | EX1
			c.SetRawSFR(SFR_TCON, 0x04) // IT1=1
			c.Step()                    // ORL PCON, #1
			for range 3 {
				c.Step()
				if c.PC != mainAddr+3 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
					t.Fatalf("did not stay idle: PC=0x%04X PCON=0x%02X", c.PC, c.RawSFR(SFR_PCON))
				}
			}
			c.SetRawSFR(SFR_TCON, 0x0C) // IE1=1
			c.Step()
			if c.PC != VecExt1 || c.RawSFR(SFR_PCON)&pconIdle != 0 || c.RawSFR(SFR_TCON)&0x08 != 0 {
				t.Fatalf("EX1 edge wakeup: PC=0x%04X PCON=0x%02X TCON=0x%02X", c.PC, c.RawSFR(SFR_PCON), c.RawSFR(SFR_TCON))
			}
			for range 3 {
				c.Step()
			}
			if c.IRAM[0x31] != 1 || c.IRAM[0x30] != 1 {
				t.Fatalf("counts: ISR=%d main=%d, want 1, 1", c.IRAM[0x31], c.IRAM[0x30])
			}
		})

		t.Run("et0_clk12_default", func(t *testing.T) {
			c := newIdleCPU(VecTimer0, baseMain)
			c.SetRawSFR(SFR_CKCON, ckconReset) // clk/12
			c.SetRawSFR(SFR_TMOD, 0x01)
			c.SetRawSFR(SFR_TH0, 0xFF)
			c.SetRawSFR(SFR_TL0, 0xFE) // 2 clk/12 ticks = 6 cycles
			c.SetRawSFR(SFR_TCON, 0x10)
			c.SetRawSFR(SFR_IE, 0x82)
			c.Step() // ORL PCON, #1 (3 cycles -> 1st tick, TL0=0xFF, clk12=0)
			if c.RawSFR(SFR_TL0) != 0xFF || c.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("after ORL: TL0=0x%02X PCON=0x%02X", c.RawSFR(SFR_TL0), c.RawSFR(SFR_PCON))
			}
			for i := range 2 {
				c.Step()
				if c.RawSFR(SFR_TCON)&0x20 != 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
					t.Fatalf("idle cycle %d woke early: TCON=0x%02X PCON=0x%02X", i+1, c.RawSFR(SFR_TCON), c.RawSFR(SFR_PCON))
				}
			}
			c.Step() // 3rd idle cycle overflows TF0; detected on next cycle
			if c.RawSFR(SFR_TCON)&0x20 == 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("overflow cycle: TCON=0x%02X PCON=0x%02X; want TF0=1 IDLE=1", c.RawSFR(SFR_TCON), c.RawSFR(SFR_PCON))
			}
			if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_PCON)&pconIdle != 0 {
				t.Fatalf("wakeup cycle: dt=%d PC=0x%04X PCON=0x%02X; want dt=5 PC=0x%04X IDLE=0",
					dt, c.PC, c.RawSFR(SFR_PCON), VecTimer0)
			}
		})

		t.Run("et1_overflow", func(t *testing.T) {
			c := newIdleCPU(VecTimer1, baseMain)
			c.SetRawSFR(SFR_CKCON, ckconT1M|0x01)
			c.SetRawSFR(SFR_TMOD, 0x10)
			c.SetRawSFR(SFR_TH1, 0xFF)
			c.SetRawSFR(SFR_TL1, 0xFB) // 5 cycles: 3 in ORL + 2 in Idle
			c.SetRawSFR(SFR_TCON, 0x40)
			c.SetRawSFR(SFR_IE, 0x88)
			c.Step() // ORL PCON, #1 -> 0xFFFE
			c.Step() // Idle #1 -> 0xFFFF
			if c.RawSFR(SFR_TCON)&0x80 != 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("Idle #1: TCON=0x%02X PCON=0x%02X", c.RawSFR(SFR_TCON), c.RawSFR(SFR_PCON))
			}
			c.Step() // Idle #2 -> 0x0000, TF1=1, still Idle
			if c.RawSFR(SFR_TCON)&0x80 == 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("Idle #2 overflow: TCON=0x%02X PCON=0x%02X", c.RawSFR(SFR_TCON), c.RawSFR(SFR_PCON))
			}
			if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer1 || c.RawSFR(SFR_PCON)&pconIdle != 0 {
				t.Fatalf("Idle #3 wakeup: dt=%d PC=0x%04X PCON=0x%02X", dt, c.PC, c.RawSFR(SFR_PCON))
			}
		})

		t.Run("orl_pcon_early_vs_final_overflow", func(t *testing.T) {
			// Early overflow on cycle 2 of 3-cycle ORL PCON, #1 wakes immediately.
			ce := newIdleCPU(VecTimer0, baseMain)
			ce.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
			ce.SetRawSFR(SFR_TMOD, 0x01)
			ce.SetRawSFR(SFR_TH0, 0xFF)
			ce.SetRawSFR(SFR_TL0, 0xFE)
			ce.SetRawSFR(SFR_TCON, 0x10)
			ce.SetRawSFR(SFR_IE, 0x82)
			if dt := ce.Step(); dt != 3+vectorCycles || ce.PC != VecTimer0 || ce.RawSFR(SFR_PCON)&pconIdle != 0 {
				t.Fatalf("early overflow during ORL PCON,#1: dt=%d PC=0x%04X PCON=0x%02X",
					dt, ce.PC, ce.RawSFR(SFR_PCON))
			}

			// Final-cycle overflow on cycle 3 enters Idle for 1 cycle, then wakes.
			cf := newIdleCPU(VecTimer0, baseMain)
			cf.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
			cf.SetRawSFR(SFR_TMOD, 0x01)
			cf.SetRawSFR(SFR_TH0, 0xFF)
			cf.SetRawSFR(SFR_TL0, 0xFD)
			cf.SetRawSFR(SFR_TCON, 0x10)
			cf.SetRawSFR(SFR_IE, 0x82)
			if dt := cf.Step(); dt != 3 || cf.PC != mainAddr+3 || cf.RawSFR(SFR_PCON)&pconIdle == 0 || cf.RawSFR(SFR_TCON)&0x20 == 0 {
				t.Fatalf("final overflow during ORL PCON,#1: dt=%d PC=0x%04X PCON=0x%02X TCON=0x%02X",
					dt, cf.PC, cf.RawSFR(SFR_PCON), cf.RawSFR(SFR_TCON))
			}
			if dt := cf.Step(); dt != 1+vectorCycles || cf.PC != VecTimer0 || cf.RawSFR(SFR_PCON)&pconIdle != 0 {
				t.Fatalf("wakeup after final overflow: dt=%d PC=0x%04X PCON=0x%02X",
					dt, cf.PC, cf.RawSFR(SFR_PCON))
			}
		})

		t.Run("setb_ea_holdoff_then_orl_pcon_pending_irq", func(t *testing.T) {
			main := []byte{
				0xD2, 0xAF, // SETB EA (2 cycles, hold-off)
				0x43, SFR_PCON, 0x01, // ORL PCON, #1 (3 cycles, samples preFlags TF0)
				0x05, 0x30, // INC 0x30
			}
			c := newIdleCPU(VecTimer0, main)
			c.SetRawSFR(SFR_IE, 0x02)   // ET0=1, EA=0
			c.SetRawSFR(SFR_TCON, 0x20) // TF0=1 already pending
			if dt := c.Step(); dt != 2 || c.PC != mainAddr+2 {
				t.Fatalf("SETB EA: dt=%d PC=0x%04X; want dt=2 PC=0x%04X", dt, c.PC, mainAddr+2)
			}
			if dt := c.Step(); dt != 3+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_PCON)&pconIdle != 0 {
				t.Fatalf("ORL PCON,#1 with pending TF0: dt=%d PC=0x%04X PCON=0x%02X",
					dt, c.PC, c.RawSFR(SFR_PCON))
			}
			for range 3 {
				c.Step()
			}
			if c.IRAM[0x31] != 1 || c.IRAM[0x30] != 1 {
				t.Fatalf("counts: ISR=%d main=%d, want 1, 1", c.IRAM[0x31], c.IRAM[0x30])
			}
		})
	})
}

func TestSerialTXInterruptLevelTriggered(t *testing.T) {
	// 1. Level-triggered TI re-entry after RETI + 1-instruction hold-off when ISR leaves TI=1.
	// 0x0000: SJMP 0x0030
	// 0x0023 (VecSerial): INC 0x30; RETI (leaves TI=1)
	// 0x0030: INC 0x31; SJMP 0x0030
	var rom [64]byte
	rom[0x0000] = 0x80
	rom[0x0001] = 0x2E // SJMP 0x0030
	copy(rom[VecSerial:], []byte{0x05, 0x30, 0x32})
	copy(rom[0x0030:], []byte{0x05, 0x31, 0x80, 0xFC})

	cpu := newFlatCPU(rom[:])
	cpu.SetRawSFR(SFR_IE, 0x90)   // EA=1, ES0=1
	cpu.SetRawSFR(SFR_SCON, 0x52) // TI=1, RI=0

	for range 12 {
		cpu.Step()
	}
	if cpu.IRAM[0x30] < 2 || cpu.IRAM[0x31] < 2 {
		t.Fatalf("level-triggered TI did not re-enter with RETI+1 hold-off: ISR=%d main=%d", cpu.IRAM[0x30], cpu.IRAM[0x31])
	}

	// 2. When the ISR clears TI, VecSerial fires once and the main loop runs uninterrupted.
	var clearROM [64]byte
	clearROM[0x0000] = 0x80
	clearROM[0x0001] = 0x2E
	copy(clearROM[VecSerial:], []byte{0xC2, 0x99, 0x05, 0x30, 0x32}) // CLR TI; INC 0x30; RETI
	copy(clearROM[0x0030:], []byte{0x05, 0x31, 0x80, 0xFC})

	clearCPU := newFlatCPU(clearROM[:])
	clearCPU.SetRawSFR(SFR_IE, 0x90)
	clearCPU.SetRawSFR(SFR_SCON, 0x52)
	for range 12 {
		clearCPU.Step()
	}
	if clearCPU.IRAM[0x30] != 1 {
		t.Fatalf("serial ISR count after CLR TI = %d, want 1", clearCPU.IRAM[0x30])
	}
	if clearCPU.IRAM[0x31] == 0 {
		t.Fatal("main loop did not execute after CLR TI ISR")
	}

	// 3. StartSerial0TX timing: exact cycle countdown, 5-cycle latency, Idle wakeup, Stop halt, and Reset cancel.
	t.Run("countdown_and_latency", func(t *testing.T) {
		c := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles), NOP (1 cycle)
		c.SetRawSFR(SFR_IE, 0x90)      // EA=1, ES0=1
		c.SetRawSFR(SFR_SCON, 0x50)    // TI=0
		c.SetRawSFR(SFR_TCON, 0x40)    // TR1=1 for Mode 1 baud generation
		c.StartSerial0TX(4)            // expires on cycle 4 of 5 (detected for immediate 4-cycle LCALL)
		if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecSerial || c.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("early TX completion: dt=%d PC=0x%04X SCON=0x%02X; want dt=9 PC=0x%04X TI=1",
				dt, c.PC, c.RawSFR(SFR_SCON), VecSerial)
		}

		c2 := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles), NOP (1 cycle)
		c2.SetRawSFR(SFR_IE, 0x90)
		c2.SetRawSFR(SFR_SCON, 0x50)
		c2.SetRawSFR(SFR_TCON, 0x40) // TR1=1
		c2.StartSerial0TX(5)         // expires on cycle 5 of 5 -> sampled on next instruction
		if dt := c2.Step(); dt != 5 || c2.PC != 0x81 || c2.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("last-cycle TX completion: dt=%d PC=0x%04X SCON=0x%02X; want dt=5 PC=0x0081 TI=1",
				dt, c2.PC, c2.RawSFR(SFR_SCON))
		}
		if dt := c2.Step(); dt != 1+vectorCycles || c2.PC != VecSerial {
			t.Fatalf("post-MUL NOP after last-cycle TX: dt=%d PC=0x%04X; want dt=5 PC=0x%04X", dt, c2.PC, VecSerial)
		}
	})

	t.Run("idle_stop_and_reset", func(t *testing.T) {
		c := newIRQTestCPU(0x43, SFR_PCON, pconIdle, 0x00) // ORL PCON, #0x01; NOP
		c.SetRawSFR(SFR_IE, 0x90)
		c.SetRawSFR(SFR_SCON, 0x50)
		c.SetRawSFR(SFR_TCON, 0x40) // TR1=1 for Mode 1 baud generation
		c.Step()                    // enters Idle Mode
		c.StartSerial0TX(3)
		for range 2 {
			c.Step()
			if c.RawSFR(SFR_SCON)&sconTI != 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("TX woke Idle Mode prematurely: SCON=0x%02X PCON=0x%02X", c.RawSFR(SFR_SCON), c.RawSFR(SFR_PCON))
			}
		}
		c.Step() // 3rd Idle cycle completes TX -> TI=1; sampled on next Idle cycle
		if c.RawSFR(SFR_SCON)&sconTI == 0 || c.RawSFR(SFR_PCON)&pconIdle == 0 {
			t.Fatalf("expected TI=1 and still in Idle for 1-cycle detect: SCON=0x%02X PCON=0x%02X", c.RawSFR(SFR_SCON), c.RawSFR(SFR_PCON))
		}
		c.Step() // detects TI=1 -> wakes Idle and vectors
		if c.PC != VecSerial || c.RawSFR(SFR_SCON)&sconTI == 0 || c.RawSFR(SFR_PCON)&pconIdle != 0 {
			t.Fatalf("TX did not wake Idle Mode: PC=0x%04X SCON=0x%02X PCON=0x%02X", c.PC, c.RawSFR(SFR_SCON), c.RawSFR(SFR_PCON))
		}

		// Stop Mode halts TX countdown; Reset clears any pending countdown.
		c.Reset()
		c.SetRawSFR(SFR_SCON, 0x50)
		c.SetRawSFR(SFR_TCON, 0x40)
		c.SetRawSFR(SFR_PCON, pconStop)
		c.StartSerial0TX(2)
		for range 5 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX countdown advanced in Stop Mode: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
		c.Reset()
		c.SetRawSFR(SFR_SCON, 0x50)
		c.SetRawSFR(SFR_TCON, 0x40)
		for range 5 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX countdown survived CPU.Reset(): SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		// Timer 2 baud-gen (T2CON=0x34): TX stays paused in Idle while TR2=0 and wakes Idle after TR2=1.
		c2 := newIRQTestCPU(0x43, SFR_PCON, pconIdle, 0x00)
		c2.SetRawSFR(SFR_IE, 0x90)
		c2.SetRawSFR(SFR_SCON, 0x50)
		c2.SetRawSFR(SFR_T2CON, 0x30) // RCLK|TCLK, TR2=0
		c2.Step()                     // enters Idle Mode
		c2.StartSerial0TX(3)
		for range 5 {
			c2.Step()
			if c2.RawSFR(SFR_SCON)&sconTI != 0 || c2.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("T2 TX advanced in Idle with TR2=0: SCON=0x%02X PCON=0x%02X", c2.RawSFR(SFR_SCON), c2.RawSFR(SFR_PCON))
			}
		}
		c2.SetRawSFR(SFR_T2CON, 0x34) // TR2=1
		for range 2 {
			c2.Step()
			if c2.RawSFR(SFR_SCON)&sconTI != 0 || c2.RawSFR(SFR_PCON)&pconIdle == 0 {
				t.Fatalf("T2 TX woke Idle prematurely: SCON=0x%02X PCON=0x%02X", c2.RawSFR(SFR_SCON), c2.RawSFR(SFR_PCON))
			}
		}
		c2.Step() // 3rd Idle cycle completes TX -> TI=1; sampled on next Idle cycle
		if c2.RawSFR(SFR_SCON)&sconTI == 0 || c2.RawSFR(SFR_PCON)&pconIdle == 0 {
			t.Fatalf("T2 TX expected TI=1 IDLE=1: SCON=0x%02X PCON=0x%02X", c2.RawSFR(SFR_SCON), c2.RawSFR(SFR_PCON))
		}
		c2.Step() // detects TI=1 -> wakes Idle and vectors
		if c2.PC != VecSerial || c2.RawSFR(SFR_PCON)&pconIdle != 0 {
			t.Fatalf("T2 TX did not wake Idle: PC=0x%04X PCON=0x%02X", c2.PC, c2.RawSFR(SFR_PCON))
		}
	})
}

func TestSerialTXGatedByBaudRateGenerator(t *testing.T) {
	t.Run("timer1_gate1_pin", func(t *testing.T) {
		c := newFlatCPU(nil)
		c.SetRawSFR(SFR_SCON, 0x50) // Mode 1
		c.SetRawSFR(SFR_TMOD, 0x90) // Timer 1 Mode 1 (16-bit), GATE1=1
		c.SetRawSFR(SFR_TCON, 0x40) // TR1=1
		c.SetINT1Pin(false)         // INT1 held low -> Timer 1 gated off

		c.StartSerial0TX(4)
		for range 10 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed while Timer 1 gated by INT1 pin: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		c.SetINT1Pin(true) // Release INT1 pin -> Timer 1 runs
		for range 3 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed prematurely before 4 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
		c.Step()
		if c.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("TX did not complete after 4 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
	})

	t.Run("timer1_tr1_pause_resume", func(t *testing.T) {
		c := newFlatCPU(nil)
		c.SetRawSFR(SFR_SCON, 0x50) // Mode 1
		c.SetRawSFR(SFR_TMOD, 0x20) // Timer 1 Mode 2 (8-bit auto-reload), GATE1=0
		c.SetRawSFR(SFR_TCON, 0x40) // TR1=1

		c.StartSerial0TX(10)
		for range 5 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed early: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		c.SetRawSFR(SFR_TCON, 0x00) // TR1=0 -> Timer 1 stopped
		for range 10 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed while TR1=0: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		c.SetRawSFR(SFR_TCON, 0x40) // TR1=1 -> Timer 1 resumed
		for range 4 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed before 10 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
		c.Step()
		if c.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("TX did not complete after 10 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
	})

	t.Run("timer2_tr2_pause_resume", func(t *testing.T) {
		c := newFlatCPU(nil)
		c.SetRawSFR(SFR_SCON, 0x50)  // Mode 1
		c.SetRawSFR(SFR_T2CON, 0x34) // TCLK=1, RCLK=1, TR2=1

		c.StartSerial0TX(10)
		for range 5 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed early: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		c.SetRawSFR(SFR_T2CON, 0x30) // TR2=0 -> Timer 2 stopped
		for range 10 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed while TR2=0: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}

		c.SetRawSFR(SFR_T2CON, 0x34) // TR2=1 -> Timer 2 resumed
		for range 4 {
			c.Step()
		}
		if c.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("TX completed before 10 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
		c.Step()
		if c.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("TX did not complete after 10 active cycles: SCON=0x%02X", c.RawSFR(SFR_SCON))
		}
	})

	t.Run("mode0_and_mode2_unaffected_by_timers", func(t *testing.T) {
		// Mode 0: synchronous shift register, fixed clk/4 (TR1/TR2 clear)
		c0 := newFlatCPU(nil)
		c0.SetRawSFR(SFR_SCON, 0x00)  // Mode 0
		c0.SetRawSFR(SFR_TCON, 0x00)  // TR1=0
		c0.SetRawSFR(SFR_T2CON, 0x00) // TR2=0
		c0.StartSerial0TX(3)
		for range 2 {
			c0.Step()
		}
		if c0.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("Mode 0 completed early: SCON=0x%02X", c0.RawSFR(SFR_SCON))
		}
		c0.Step()
		if c0.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("Mode 0 TX should advance independently of timers: SCON=0x%02X", c0.RawSFR(SFR_SCON))
		}

		// Mode 2: 9-bit UART, fixed clk/32 or clk/64 (TR1/TR2 clear)
		c2 := newFlatCPU(nil)
		c2.SetRawSFR(SFR_SCON, 0x80)  // Mode 2
		c2.SetRawSFR(SFR_TCON, 0x00)  // TR1=0
		c2.SetRawSFR(SFR_T2CON, 0x00) // TR2=0
		c2.StartSerial0TX(3)
		for range 2 {
			c2.Step()
		}
		if c2.RawSFR(SFR_SCON)&sconTI != 0 {
			t.Fatalf("Mode 2 completed early: SCON=0x%02X", c2.RawSFR(SFR_SCON))
		}
		c2.Step()
		if c2.RawSFR(SFR_SCON)&sconTI == 0 {
			t.Fatalf("Mode 2 TX should advance independently of timers: SCON=0x%02X", c2.RawSFR(SFR_SCON))
		}
	})
}

func TestResetPreservesIRAM(t *testing.T) {
	cpu := newFlatCPU(nil)
	cpu.PC = 0x1234
	cpu.SetRawSFR(SFR_SP, 0x42)
	cpu.SetRawSFR(SFR_PSBANK, 0x03)
	cpu.SetRawSFR(SFR_P0, 0x12)
	cpu.IRAM[0x10] = 0xAA // lower IRAM (0x00..0x7F)
	cpu.IRAM[0x7F] = 0x55
	cpu.IRAM[0x80] = 0xBE // upper IRAM (0x80..0xFF)
	cpu.IRAM[0xFF] = 0xEF

	cpu.Reset()

	if cpu.PC != VecReset {
		t.Fatalf("PC = 0x%04X, want 0x%04X", cpu.PC, VecReset)
	}
	if cpu.SP() != 0x07 || cpu.RawSFR(SFR_PSBANK) != 0x01 || cpu.RawSFR(SFR_P0) != 0xFF {
		t.Fatalf("SFRs not reset: SP=0x%02X PSBANK=0x%02X P0=0x%02X",
			cpu.SP(), cpu.RawSFR(SFR_PSBANK), cpu.RawSFR(SFR_P0))
	}
	for _, tc := range []struct {
		addr byte
		want byte
	}{
		{0x10, 0xAA},
		{0x7F, 0x55},
		{0x80, 0xBE},
		{0xFF, 0xEF},
	} {
		if got := cpu.IRAM[tc.addr]; got != tc.want {
			t.Fatalf("IRAM[0x%02X] = 0x%02X after Reset(), want 0x%02X", tc.addr, got, tc.want)
		}
	}
}

func TestUpperIRAMDirectSFRDisambiguationAndStack(t *testing.T) {
	cpu := newFlatCPU([]byte{
		// 1. Indirect write to 0x90 via @R0 writes upper IRAM
		0x78, 0x90, // MOV R0, #0x90
		0x76, 0xAA, // MOV @R0, #0xAA
		// 2. Direct write to 0x90 writes SFR (P1 / raw SFR slot)
		0x75, 0x90, 0x55, // MOV 0x90, #0x55
		// 3. Indirect read from 0x90 via @R1 into A
		0x79, 0x90, // MOV R1, #0x90
		0xE7, // MOV A, @R1 (should be 0xAA)
		// 4. Direct read from 0x90 into B (0xF0)
		0x85, 0x90, 0xF0, // MOV 0xF0, 0x90 (should be 0x55)
		// 5. PUSH and POP into upper IRAM with SP = 0x7F
		0x75, 0x81, 0x7F, // MOV SP, #0x7F
		0x74, 0x12, // MOV A, #0x12
		0xC0, 0xE0, // PUSH ACC (writes IRAM[0x80], SP=0x80)
		0x74, 0x34, // MOV A, #0x34
		0xC0, 0xE0, // PUSH ACC (writes IRAM[0x81], SP=0x81)
		0xD0, 0x02, // POP 0x02 (R2 = 0x34, SP=0x80)
		0xD0, 0x03, // POP 0x03 (R3 = 0x12, SP=0x7F)
		// 6. Switch register bank to Bank 2 (PSW.4=1, PSW.3=0 -> RS1=1, RS0=0 -> base 0x10)
		0x75, 0xD0, 0x10, // MOV PSW, #0x10
		0x78, 0x42, // MOV R0, #0x42 (writes IRAM[0x10])
		0x80, 0xFE, // SJMP $ (halt at PC = 33)
	})

	// Step first 4 instructions (writes to @R0 and 0x90, reads back to A and B)
	for cpu.PC < 13 {
		cpu.Step()
	}

	if got := cpu.IRAM[0x90]; got != 0xAA {
		t.Fatalf("upper IRAM[0x90] = 0x%02X, want 0xAA", got)
	}
	if got := cpu.RawSFR(0x90); got != 0x55 {
		t.Fatalf("SFR[0x90] = 0x%02X, want 0x55", got)
	}
	if got := cpu.A(); got != 0xAA {
		t.Fatalf("A = 0x%02X, want 0xAA (from indirect read)", got)
	}
	if got := cpu.B(); got != 0x55 {
		t.Fatalf("B = 0x%02X, want 0x55 (from direct read)", got)
	}

	// Step remaining instructions through PUSH, POP, and register bank switch
	for cpu.PC < 33 {
		cpu.Step()
	}

	if got := cpu.IRAM[0x80]; got != 0x12 {
		t.Fatalf("IRAM[0x80] stack push = 0x%02X, want 0x12", got)
	}
	if got := cpu.IRAM[0x81]; got != 0x34 {
		t.Fatalf("IRAM[0x81] stack push = 0x%02X, want 0x34", got)
	}
	if got := cpu.IRAM[0x02]; got != 0x34 {
		t.Fatalf("R2 = 0x%02X, want 0x34", got)
	}
	if got := cpu.IRAM[0x03]; got != 0x12 {
		t.Fatalf("R3 = 0x%02X, want 0x12", got)
	}
	if got := cpu.SP(); got != 0x7F {
		t.Fatalf("SP = 0x%02X, want 0x7F after two pops", got)
	}
	if got := cpu.IRAM[0x10]; got != 0x42 {
		t.Fatalf("Bank 2 R0 (IRAM[0x10]) = 0x%02X, want 0x42", got)
	}
}

func TestMOVXDataPointersAndMPAGE(t *testing.T) {
	cpu := newFlatCPU([]byte{
		// 1. Write XDATA via DPTR0
		0x90, 0x12, 0x34, // MOV DPTR, #0x1234
		0x74, 0xAB, // MOV A, #0xAB
		0xF0, // MOVX @DPTR, A
		// 2. Switch to DPTR1 (DPS=1) and write different address
		0x75, SFR_DPS, 0x01, // MOV DPS, #0x01
		0x90, 0x56, 0x78, // MOV DPTR, #0x5678
		0x74, 0xCD, // MOV A, #0xCD
		0xF0, // MOVX @DPTR, A
		// 3. Switch back to DPTR0 (DPS=0), read into A, and save in B
		0x75, SFR_DPS, 0x00, // MOV DPS, #0x00
		0xE0,        // MOVX A, @DPTR (A = 0xAB)
		0xF5, SFR_B, // MOV B, A (preserve 0xAB before step 4 overwrites A)
		// 4. Test MPAGE with MOVX @Ri:
		// Set MPAGE = 0xB2, R0 = 0x69
		0x75, SFR_MPAGE, 0xB2, // MOV MPAGE, #0xB2
		0x78, 0x69, // MOV R0, #0x69
		0x74, 0x42, // MOV A, #0x42
		0xF2, // MOVX @R0, A (writes XDATA[0xB269])
		// Read via @R1
		0x79, 0x69, // MOV R1, #0x69
		0xE3,       // MOVX A, @R1 (reads XDATA[0xB269])
		0x80, 0xFE, // SJMP $ (halt at PC = 32)
	})

	const haltPC = 32
	steps := 0
	for cpu.PC != haltPC {
		cpu.Step()
		steps++
		if steps > 32 {
			t.Fatalf("did not reach haltPC=%d (stuck at PC=%d)", haltPC, cpu.PC)
		}
	}
	if steps != 16 {
		t.Fatalf("executed %d steps, want 16", steps)
	}

	if got := cpu.XDATA[0x1234]; got != 0xAB {
		t.Fatalf("XDATA[0x1234] = 0x%02X, want 0xAB", got)
	}
	if got := cpu.XDATA[0x5678]; got != 0xCD {
		t.Fatalf("XDATA[0x5678] = 0x%02X, want 0xCD", got)
	}
	if got := cpu.B(); got != 0xAB {
		t.Fatalf("B (read from @DPTR0 at 0x1234) = 0x%02X, want 0xAB", got)
	}
	if got := cpu.A(); got != 0x42 {
		t.Fatalf("A = 0x%02X, want 0x42 (read from @R1 at MPAGE:R1 0xB269)", got)
	}
	if got := cpu.XDATA[0xB269]; got != 0x42 {
		t.Fatalf("XDATA[0xB269] = 0x%02X, want 0x42", got)
	}
}

func TestJBCAndCPLBitWithSFRHooks(t *testing.T) {
	cpu := newFlatCPU([]byte{
		// Bit 0x82 is bit 2 of SFR 0x80
		0xB2, 0x82, // CPL 0x82 (toggles bit 2 from 0 to 1)
		0x10, 0x82, 0x02, // JBC 0x82, +2 (jumps if bit 2 was 1 and clears it)
		0x00, 0x00, // skipped
		0x80, 0xFE, // target: SJMP $
	})

	var readCount, writeCount int
	cpu.SetSFRHooks(0x80, func(c *CPU, addr byte) byte {
		readCount++
		return c.RawSFR(addr)
	}, func(c *CPU, addr, val byte) {
		writeCount++
		c.SetRawSFR(addr, val)
	})

	// Initial value of SFR 0x80 is 0
	cpu.SetRawSFR(0x80, 0x00)

	// Step CPL 0x82 (single-read RMW via cplBit: 1 read, 1 write)
	cpu.Step()
	if got := cpu.RawSFR(0x80); got != 0x04 {
		t.Fatalf("SFR[0x80] after CPL = 0x%02X, want 0x04", got)
	}
	if readCount != 1 || writeCount != 1 {
		t.Fatalf("after CPL: readCount=%d writeCount=%d, want 1, 1", readCount, writeCount)
	}

	// Step JBC 0x82, +2 (single-read RMW via jbcBit: +1 read, +1 write)
	cpu.Step()
	if got := cpu.RawSFR(0x80); got != 0x00 {
		t.Fatalf("SFR[0x80] after JBC = 0x%02X, want 0x00", got)
	}
	if readCount != 2 || writeCount != 2 {
		t.Fatalf("after JBC: readCount=%d writeCount=%d, want 2, 2", readCount, writeCount)
	}
	if cpu.PC != 0x07 {
		t.Fatalf("PC after JBC taken = 0x%04X, want 0x0007", cpu.PC)
	}
}

func TestIdleModeInsideLowPriorityISRWakesOnlyOnHighPriority(t *testing.T) {
	// Verified on RTL8372 silicon (Probe #1 [T4]): when a low-priority ISR enters Idle Mode
	// (ORL PCON, #0x01), a pending enabled low-priority interrupt does NOT wake the CPU;
	// Idle Mode persists until an enabled high-priority interrupt fires and preempts it.
	rom := make([]byte, 0x100)
	// 0x0000: jump to main at 0x0030
	rom[0x00], rom[0x01], rom[0x02] = 0x02, 0x00, 0x30
	// 0x0003 (EX0, low priority): should NOT run while ET0 (low priority) is active
	rom[0x03], rom[0x04], rom[0x05] = 0x75, 0x20, 0xEE // MOV 0x20, #0xEE
	rom[0x06] = 0x32                                   // RETI
	// 0x000B (ET0, low priority): enter PCON.IDL, then set 0x21 = 0xAA after waking
	copy(rom[0x0B:], []byte{
		0x43, SFR_PCON, 0x01, // ORL PCON, #0x01 (Idle Mode)
		0x75, 0x21, 0xAA, // MOV 0x21, #0xAA (runs after high-prio ISR wakes & returns)
		0x32, // RETI
	})
	// 0x001B (ET1, high priority): set 0x22 = 0x55 and return to wake ET0
	copy(rom[0x1B:], []byte{
		0x75, 0x22, 0x55,
		0x32, // RETI
	})
	// 0x0030: main spins at SJMP $
	rom[0x30], rom[0x31] = 0x80, 0xFE

	cpu := newFlatCPU(rom)
	cpu.Step() // LJMP 0x0030
	// Enable EA=1, ET1=1 (High prio via PT1=1), ET0=1 (Low prio), EX0=1 (Low prio)
	cpu.WriteDirect(SFR_IP, 0x08)   // PT1=1, PT0=0, PX0=0
	cpu.WriteDirect(SFR_IE, 0x8B)   // EA=1, ET1=1, ET0=1, EX0=1
	cpu.WriteDirect(SFR_TCON, 0x20) // TF0=1 -> enter low-priority ET0 ISR

	cpu.Step() // executes SJMP $ and vectors to 0x000B (ET0)
	if cpu.PC != VecTimer0 {
		t.Fatalf("PC = 0x%04X, want 0x%04X (VecTimer0)", cpu.PC, VecTimer0)
	}
	cpu.Step() // executes ORL PCON, #0x01 -> enters Idle Mode inside low-prio ET0 ISR
	if (cpu.RawSFR(SFR_PCON) & 0x01) == 0 {
		t.Fatal("expected PCON.0 (IDLE) to be set")
	}

	// Assert low-priority EX0 via int0_n pin while ET0 is active: must NOT wake PCON.IDL!
	cpu.SetINT0Pin(false)
	for range 10 {
		cpu.Step()
	}
	if (cpu.RawSFR(SFR_PCON) & 0x01) == 0 {
		t.Fatal("low-priority EX0 unexpectedly cleared PCON.0 while low-priority ET0 was active")
	}
	if cpu.IRAM[0x21] != 0x00 {
		t.Fatalf("ET0 resumed prematurely (IRAM[0x21]=0x%02X)", cpu.IRAM[0x21])
	}
	cpu.SetINT0Pin(true)

	// Now assert high-priority TF1 (TCON.7 = 1): must wake PCON.IDL and preempt into 0x001B!
	cpu.SetRawSFR(SFR_TCON, cpu.RawSFR(SFR_TCON)|0x80)
	cpu.Step() // wakes & vectors to 0x001B
	if (cpu.RawSFR(SFR_PCON)&0x01) != 0 || cpu.PC != VecTimer1 {
		t.Fatalf("after high-prio TF1: PCON=0x%02X PC=0x%04X, want IDLE=0 and PC=0x001B", cpu.RawSFR(SFR_PCON), cpu.PC)
	}
	cpu.Step() // MOV 0x22, #0x55
	cpu.Step() // RETI back to ET0 right after ORL PCON, #0x01
	cpu.Step() // MOV 0x21, #0xAA
	if cpu.IRAM[0x22] != 0x55 || cpu.IRAM[0x21] != 0xAA {
		t.Fatalf("IRAM[0x22]=0x%02X, IRAM[0x21]=0x%02X; want 0x55, 0xAA", cpu.IRAM[0x22], cpu.IRAM[0x21])
	}
}

func TestTimer0Mode3AndTimer1Coexistence(t *testing.T) {
	// Timer 0 in Mode 3 splits TL0 (TR0->TF0) and TH0 (TR1->TF1), while Timer 1 runs in its own
	// TMOD[5:4] mode (0/1/2) without gating on TR1 and without setting TF1.
	t.Run("mode2_free_run_when_TR1_clear", func(t *testing.T) {
		cpu := newFlatCPU(nil)
		cpu.WriteDirect(SFR_CKCON, 0x19) // T0M=1, T1M=1 (1 tick/cycle)
		cpu.WriteDirect(SFR_TMOD, 0x23)  // T1=Mode 2 (8-bit auto-reload), T0=Mode 3
		cpu.WriteDirect(SFR_TH1, 0xF0)
		cpu.WriteDirect(SFR_TL1, 0xFE)
		cpu.WriteDirect(SFR_TL0, 0xFC)
		cpu.WriteDirect(SFR_TH0, 0xFD)
		cpu.WriteDirect(SFR_TCON, 0x00) // TR0=0, TR1=0

		cpu.StepTimersAndInterrupts(4)
		// TL1 overflows (0xFE + 4 = 0x102 -> reload 0xF0 + 2 = 0xF2), without setting TF1.
		if got := cpu.ReadDirect(SFR_TL1); got != 0xF2 {
			t.Fatalf("TL1 in T0 Mode 3 (TR1=0) = 0x%02X, want 0xF2", got)
		}
		if tcon := cpu.ReadDirect(SFR_TCON); tcon != 0 {
			t.Fatalf("TCON = 0x%02X, want 0x00 (TF1 must stay 0)", tcon)
		}
		if cpu.ReadDirect(SFR_TL0) != 0xFC || cpu.ReadDirect(SFR_TH0) != 0xFD {
			t.Fatalf("TL0/TH0 changed while TR0=TR1=0: TL0=0x%02X TH0=0x%02X", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TH0))
		}

		// Enabling TR0 advances TL0 and sets TF0; TH0 stays stopped while TR1=0.
		cpu.WriteDirect(SFR_TCON, 1<<4) // TR0=1
		cpu.StepTimersAndInterrupts(5)
		if cpu.ReadDirect(SFR_TL0) != 0x01 || cpu.ReadDirect(SFR_TH0) != 0xFD {
			t.Fatalf("TL0/TH0 after TR0=1: TL0=0x%02X TH0=0x%02X", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TH0))
		}
		if tcon := cpu.ReadDirect(SFR_TCON); tcon&(1<<5) == 0 || tcon&(1<<7) != 0 {
			t.Fatalf("TCON after TL0 overflow = 0x%02X, want TF0=1 TF1=0", tcon)
		}

		// Enabling TR1 advances TH0 and sets TF1 on overflow.
		cpu.WriteDirect(SFR_TCON, 1<<6) // TR1=1, TF0=0
		cpu.StepTimersAndInterrupts(3)
		if cpu.ReadDirect(SFR_TH0) != 0x00 || cpu.ReadDirect(SFR_TCON)&(1<<7) == 0 {
			t.Fatalf("TH0=0x%02X TCON=0x%02X, want TH0=0x00 TF1=1", cpu.ReadDirect(SFR_TH0), cpu.ReadDirect(SFR_TCON))
		}
	})

	t.Run("mode0_and_mode1_run_mode3_and_CT1_halt", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			tmod    byte
			initTH1 byte
			initTL1 byte
			ticks   uint32
			wantTH1 byte
			wantTL1 byte
		}{
			{"mode0_runs", 0x03, 0xFF, 0x1F, 2, 0x00, 0x01},
			{"mode1_runs", 0x13, 0xFF, 0xFF, 2, 0x00, 0x01},
			{"mode3_halts", 0x33, 0x12, 0x34, 5, 0x12, 0x34},
			{"ct1_halts", 0x63, 0x12, 0x34, 5, 0x12, 0x34},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cpu := newFlatCPU(nil)
				cpu.WriteDirect(SFR_CKCON, 0x19) // T1M=1
				cpu.WriteDirect(SFR_TMOD, tc.tmod)
				cpu.WriteDirect(SFR_TH1, tc.initTH1)
				cpu.WriteDirect(SFR_TL1, tc.initTL1)
				cpu.WriteDirect(SFR_TCON, 0x00) // TR1=0
				cpu.StepTimersAndInterrupts(tc.ticks)
				if cpu.ReadDirect(SFR_TH1) != tc.wantTH1 || cpu.ReadDirect(SFR_TL1) != tc.wantTL1 {
					t.Fatalf("TH1:TL1 = 0x%02X:%02X, want 0x%02X:%02X",
						cpu.ReadDirect(SFR_TH1), cpu.ReadDirect(SFR_TL1), tc.wantTH1, tc.wantTL1)
				}
				if cpu.ReadDirect(SFR_TCON)&(1<<7) != 0 {
					t.Fatalf("TF1 set while Timer 0 in Mode 3: TCON=0x%02X", cpu.ReadDirect(SFR_TCON))
				}
			})
		}
	})
}

func TestTimerMode2BoundaryReloadsAndRolloverEdges(t *testing.T) {
	// 1. Mode 2 THn = 0x00 (period 256) and THn = 0xFF (period 1) for both Timer 0 and Timer 1.
	for _, timer := range []int{0, 1} {
		tmod, tlReg, thReg, trBit, tfBit, tconM := byte(0x02), SFR_TL0, SFR_TH0, byte(1<<4), byte(1<<5), byte(1<<3)
		if timer == 1 {
			tmod, tlReg, thReg, trBit, tfBit, tconM = 0x20, SFR_TL1, SFR_TH1, 1<<6, 1<<7, 1<<4
		}

		// THn = 0x00: 255 ticks from 0x00 reaches 0xFF without overflow; 1 more overflows to 0x00 and sets TFn.
		cpu := newFlatCPU(nil)
		cpu.WriteDirect(SFR_CKCON, tconM)
		cpu.WriteDirect(SFR_TMOD, tmod)
		cpu.WriteDirect(thReg, 0x00)
		cpu.WriteDirect(tlReg, 0x00)
		cpu.WriteDirect(SFR_TCON, trBit)
		cpu.StepTimersAndInterrupts(255)
		if cpu.ReadDirect(tlReg) != 0xFF || cpu.ReadDirect(SFR_TCON)&tfBit != 0 {
			t.Fatalf("timer %d TH=0x00 @255 ticks: TL=0x%02X TCON=0x%02X", timer, cpu.ReadDirect(tlReg), cpu.ReadDirect(SFR_TCON))
		}
		cpu.StepTimersAndInterrupts(1)
		if cpu.ReadDirect(tlReg) != 0x00 || cpu.ReadDirect(SFR_TCON)&tfBit == 0 {
			t.Fatalf("timer %d TH=0x00 @256 ticks: TL=0x%02X TCON=0x%02X", timer, cpu.ReadDirect(tlReg), cpu.ReadDirect(SFR_TCON))
		}

		// THn = 0xFF: every tick overflows and reloads 0xFF.
		cpu.WriteDirect(SFR_TCON, 0)
		cpu.WriteDirect(thReg, 0xFF)
		cpu.WriteDirect(tlReg, 0xFF)
		cpu.WriteDirect(SFR_TCON, trBit)
		for tick := range 3 {
			cpu.StepTimersAndInterrupts(1)
			if cpu.ReadDirect(tlReg) != 0xFF || cpu.ReadDirect(SFR_TCON)&tfBit == 0 {
				t.Fatalf("timer %d TH=0xFF tick %d: TL=0x%02X TCON=0x%02X", timer, tick, cpu.ReadDirect(tlReg), cpu.ReadDirect(SFR_TCON))
			}
			cpu.WriteDirect(SFR_TCON, trBit) // clear TFn
		}
	}

	// 2. Mode 0 (0x1FFE -> 0x1FFF -> 0x0000) and Mode 1 (0xFFFE -> 0xFFFF -> 0x0000) rollover edges.
	for _, tc := range []struct {
		name           string
		tmod           byte
		thReg, tlReg   byte
		ckconM         byte
		trBit, tfBit   byte
		initTH, initTL byte
		edgeTH, edgeTL byte
		wrapTH, wrapTL byte
	}{
		{"T0_mode0", 0x00, SFR_TH0, SFR_TL0, 1 << 3, 1 << 4, 1 << 5, 0xFF, 0x1E, 0xFF, 0x1F, 0x00, 0x00},
		{"T1_mode0", 0x00, SFR_TH1, SFR_TL1, 1 << 4, 1 << 6, 1 << 7, 0xFF, 0x1E, 0xFF, 0x1F, 0x00, 0x00},
		{"T0_mode1", 0x01, SFR_TH0, SFR_TL0, 1 << 3, 1 << 4, 1 << 5, 0xFF, 0xFE, 0xFF, 0xFF, 0x00, 0x00},
		{"T1_mode1", 0x10, SFR_TH1, SFR_TL1, 1 << 4, 1 << 6, 1 << 7, 0xFF, 0xFE, 0xFF, 0xFF, 0x00, 0x00},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cpu := newFlatCPU(nil)
			cpu.WriteDirect(SFR_CKCON, tc.ckconM)
			cpu.WriteDirect(SFR_TMOD, tc.tmod)
			cpu.WriteDirect(tc.thReg, tc.initTH)
			cpu.WriteDirect(tc.tlReg, tc.initTL)
			cpu.WriteDirect(SFR_TCON, tc.trBit)

			cpu.StepTimersAndInterrupts(1)
			if cpu.ReadDirect(tc.thReg) != tc.edgeTH || cpu.ReadDirect(tc.tlReg) != tc.edgeTL || cpu.ReadDirect(SFR_TCON)&tc.tfBit != 0 {
				t.Fatalf("before rollover: TH=0x%02X TL=0x%02X TCON=0x%02X",
					cpu.ReadDirect(tc.thReg), cpu.ReadDirect(tc.tlReg), cpu.ReadDirect(SFR_TCON))
			}
			cpu.StepTimersAndInterrupts(1)
			if cpu.ReadDirect(tc.thReg) != tc.wrapTH || cpu.ReadDirect(tc.tlReg) != tc.wrapTL || cpu.ReadDirect(SFR_TCON)&tc.tfBit == 0 {
				t.Fatalf("at rollover: TH=0x%02X TL=0x%02X TCON=0x%02X",
					cpu.ReadDirect(tc.thReg), cpu.ReadDirect(tc.tlReg), cpu.ReadDirect(SFR_TCON))
			}
		})
	}

	// 3. clk/12 prescaler phase continuity across 1-cycle + 2-cycle instructions (1 + 2 = 3 -> 1 tick).
	cpu := newFlatCPU([]byte{
		0x00,       // NOP (1 cycle)
		0x74, 0x00, // MOV A, #0x00 (2 cycles)
	})
	cpu.WriteDirect(SFR_CKCON, 0x01) // T0M=0 -> clk/12
	cpu.WriteDirect(SFR_TMOD, 0x01)
	cpu.WriteDirect(SFR_TCON, 1<<4) // TR0=1
	cpu.Step()                      // 1 cycle -> TL0 still 0
	if got := cpu.ReadDirect(SFR_TL0); got != 0 {
		t.Fatalf("TL0 after 1 clk/12 cycle = %d, want 0", got)
	}
	cpu.Step() // +2 cycles = 3 -> TL0 = 1
	if got := cpu.ReadDirect(SFR_TL0); got != 1 {
		t.Fatalf("TL0 after 1+2 clk/12 cycles = %d, want 1", got)
	}
}

func TestSFRResetDefaultsAndHardwiredBits(t *testing.T) {
	cpu := newFlatCPU([]byte{
		0x75, SFR_PCON, 0x00, // MOV PCON, #0x00 -> bits 5:4 hardwired 1 (0x30)
		0x75, SFR_EXIF, 0xF7, // MOV EXIF, #0xF7 -> bit 3=1, bits 2:0=0 -> 0xF8
		0x75, SFR_IP, 0x00, // MOV IP, #0x00 -> bit 7=1 (0x80)
		0x75, SFR_EICON, 0xFF, // MOV EICON, #0xFF -> bit 6=1, bits 2:0=0 -> 0xF8
		0x75, SFR_EICON, 0x00, // MOV EICON, #0x00 -> 0x40
		0x75, SFR_EIE, 0x00, // MOV EIE, #0x00 -> bits 7:5=1 (0xE0)
		0x75, SFR_EIP, 0x00, // MOV EIP, #0x00 -> bits 7:5=1 (0xE0)
		0x75, SFR_SPC_FNC, 0xFF, // MOV SPC_FNC, #0xFF -> bits 7:1=0 (0x01)
		0x75, SFR_DPS, 0xFF, // MOV DPS, #0xFF -> 0x01
		0x05, SFR_DPS, // INC DPS -> 0x02 & 1 = 0x00
	})
	var calls int
	cpu.OnUnsupported = func(string, string) { calls++ }

	// Mutate registers before calling Reset().
	cpu.SetRawSFR(SFR_PCON, 0xFF)
	cpu.SetRawSFR(SFR_EXIF, 0xFF)
	cpu.SetRawSFR(SFR_IP, 0x01)
	cpu.SetRawSFR(SFR_EICON, 0x00)
	cpu.SetRawSFR(SFR_EIE, 0x1F)
	cpu.SetRawSFR(SFR_EIP, 0x1F)
	cpu.SetRawSFR(SFR_DPS, 0xFF)
	cpu.SetRawSFR(SFR_SPC_FNC, 0xFF)
	cpu.SetRawSFR(SFR_PSBANK, 0x07)
	cpu.SetRawSFR(SFR_SP, 0x55)
	cpu.SetRawSFR(SFR_CKCON, 0x3F)
	cpu.Reset()

	if cpu.OnUnsupported == nil {
		t.Fatal("Reset cleared OnUnsupported callback")
	}
	for _, tc := range []struct {
		addr byte
		want byte
		name string
	}{
		{SFR_SP, 0x07, "SP"},
		{SFR_CKCON, 0x01, "CKCON"},
		{SFR_PSBANK, 0x01, "PSBANK"},
		{SFR_P0, 0xFF, "P0"},
		{SFR_P1, 0xFF, "P1"},
		{SFR_P2, 0xFF, "P2"},
		{SFR_P3, 0xFF, "P3"},
		{SFR_PCON, 0x30, "PCON"},
		{SFR_EXIF, 0x08, "EXIF"},
		{SFR_IP, 0x80, "IP"},
		{SFR_EICON, 0x40, "EICON"},
		{SFR_EIE, 0xE0, "EIE"},
		{SFR_EIP, 0xE0, "EIP"},
		{SFR_DPS, 0x00, "DPS"},
		{SFR_SPC_FNC, 0x00, "SPC_FNC"},
	} {
		if got := cpu.ReadDirect(tc.addr); got != tc.want {
			t.Fatalf("%s reset = 0x%02X, want 0x%02X", tc.name, got, tc.want)
		}
	}

	checks := []struct {
		addr byte
		want byte
		name string
	}{
		{SFR_PCON, 0x30, "PCON=0x00"},
		{SFR_EXIF, 0xF8, "EXIF=0xF7"},
		{SFR_IP, 0x80, "IP=0x00"},
		{SFR_EICON, 0xF8, "EICON=0xFF"},
		{SFR_EICON, 0x40, "EICON=0x00"},
		{SFR_EIE, 0xE0, "EIE=0x00"},
		{SFR_EIP, 0xE0, "EIP=0x00"},
		{SFR_SPC_FNC, 0x01, "SPC_FNC=0xFF"},
		{SFR_DPS, 0x01, "DPS=0xFF"},
		{SFR_DPS, 0x00, "INC DPS"},
	}
	for _, c := range checks {
		cpu.Step()
		if got := cpu.ReadDirect(c.addr); got != c.want {
			t.Fatalf("%s -> ReadDirect = 0x%02X, want 0x%02X", c.name, got, c.want)
		}
	}
	if calls != 1 { // SPC_FNC=0xFF only
		t.Fatalf("OnUnsupported calls = %d, want 1", calls)
	}
}

func TestNaturalAndEqualPriorityInterruptArbitration(t *testing.T) {
	// 1. Natural priority order when all equal-priority sources are pending simultaneously:
	// PFI (highest) > EX0 > ET0 > EX1 > ET1 > ES0 > ET2 > ES1 > INT2 > INT3 > INT4 > INT5 > WDTI.
	order := []struct {
		vec   uint16
		clear func(c *CPU)
	}{
		{VecPFI, func(c *CPU) { c.WriteDirect(SFR_EICON, c.ReadDirect(SFR_EICON)&^eiconEPFI) }},
		{VecExt0, func(c *CPU) { c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x01) }},
		{VecTimer0, func(c *CPU) { c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x02) }},
		{VecExt1, func(c *CPU) { c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x04) }},
		{VecTimer1, func(c *CPU) { c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x08) }},
		{VecSerial, func(c *CPU) { c.WriteDirect(SFR_SCON, 0); c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x10) }},
		{VecTimer2, func(c *CPU) { c.WriteDirect(SFR_T2CON, 0); c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x20) }},
		{VecSerial1, func(c *CPU) { c.WriteDirect(SFR_SCON1, 0); c.WriteDirect(SFR_IE, c.ReadDirect(SFR_IE)&^0x40) }},
		{VecExt2, func(c *CPU) { c.WriteDirect(SFR_EXIF, c.ReadDirect(SFR_EXIF)&^0x10) }},
		{VecExt2 + 8, func(c *CPU) { c.WriteDirect(SFR_EXIF, c.ReadDirect(SFR_EXIF)&^0x20) }},
		{VecExt2 + 16, func(c *CPU) { c.WriteDirect(SFR_EXIF, c.ReadDirect(SFR_EXIF)&^0x40) }},
		{VecExt2 + 24, func(c *CPU) { c.WriteDirect(SFR_EXIF, c.ReadDirect(SFR_EXIF)&^0x80) }},
		{VecWDTI, func(c *CPU) { c.WriteDirect(SFR_EICON, c.ReadDirect(SFR_EICON)&^eiconWDTI) }},
	}

	rom := make([]byte, 0x200)
	for i := range rom {
		rom[i] = 0x32 // RETI at every vector so irqActiveMask clears cleanly if needed
	}
	cpu := newFlatCPU(rom)
	cpu.SetRawSFR(SFR_TCON, 0xAF) // IT0=1, IT1=1; IE0, TF0, IE1, TF1 all set
	cpu.SetRawSFR(SFR_SCON, 0x01) // RI set
	cpu.SetRawSFR(SFR_T2CON, 0x80)
	cpu.SetRawSFR(SFR_SCON1, 0x01) // RI_1 set
	cpu.WriteDirect(SFR_EXIF, 0xF0)
	cpu.WriteDirect(SFR_EICON, eiconEPFI|eiconPFI|eiconWDTI)
	cpu.WriteDirect(SFR_EIE, 0x1F) // EWDI + EX5..EX2
	cpu.WriteDirect(SFR_IE, 0xFF)  // EA + ES1 + ET2 + ES0 + ET1 + EX1 + ET0 + EX0

	for i, step := range order {
		cpu.irqActiveMask = 0
		cpu.irqInhibit = false
		cpu.checkInterruptsMask(cpu.pendingIRQMaskFor(0x1FFF))
		if cpu.PC != step.vec {
			t.Fatalf("natural priority #%d: PC = 0x%04X, want 0x%04X", i, cpu.PC, step.vec)
		}
		step.clear(cpu)
	}

	// 2. Higher natural priority at equal priority level does NOT preempt active Low ISR until RETI + 1 instr.
	rom2 := make([]byte, 0x100)
	copy(rom2[0x00:], []byte{0x80, 0xFE})                // 0x0000: SJMP $
	copy(rom2[VecExt0:], []byte{0x75, 0x30, 0xAA, 0x32}) // EX0: MOV 0x30, #0xAA; RETI
	copy(rom2[VecTimer1:], []byte{
		0x00, // NOP inside Low ET1 ISR
		0x32, // RETI
	})
	cpu2 := newFlatCPU(rom2)
	cpu2.WriteDirect(SFR_IE, 0x89) // EA=1, ET1=1, EX0=1 (both Low priority)
	cpu2.SetRawSFR(SFR_TCON, 1<<7) // TF1=1 -> vector to ET1
	cpu2.Step()
	if cpu2.PC != VecTimer1 {
		t.Fatalf("PC = 0x%04X, want VecTimer1", cpu2.PC)
	}
	// Assert higher-natural-priority EX0 while ET1 is active.
	cpu2.SetRawSFR(SFR_TCON, tconIT0|tconIE0)
	cpu2.Step() // NOP in ET1: EX0 must not preempt
	if cpu2.PC != VecTimer1+1 {
		t.Fatalf("EX0 preempted equal-priority ET1: PC = 0x%04X", cpu2.PC)
	}
	cpu2.Step() // RETI -> returns to 0x0000 with 1-instruction hold-off
	if cpu2.PC != 0x0000 {
		t.Fatalf("after RETI PC = 0x%04X, want 0x0000 before EX0 vectors", cpu2.PC)
	}
	cpu2.Step() // executes 1 instruction (SJMP $) after RETI, then EX0 vectors
	if cpu2.PC != VecExt0 {
		t.Fatalf("after post-RETI instruction PC = 0x%04X, want VecExt0", cpu2.PC)
	}

	// 3. Disabled pending flag does NOT clear PCON.0 (Idle Mode) under either ET0=0 (with EA=1) or EA=0 (with ET0=1).
	for _, tc := range []struct {
		name string
		ie   byte
	}{
		{"et0_masked", 0x80}, // EA=1, ET0=0
		{"ea_masked", 0x02},  // EA=0, ET0=1
	} {
		t.Run(tc.name, func(t *testing.T) {
			idleROM := []byte{
				0x43, SFR_PCON, 0x01, // ORL PCON, #0x01
				0x00,
			}
			cpuIdle := newFlatCPU(idleROM)
			cpuIdle.WriteDirect(SFR_IE, tc.ie)
			cpuIdle.SetRawSFR(SFR_TCON, 1<<5) // TF0=1 pending, masked
			cpuIdle.Step()                    // ORL PCON, #0x01
			cpuIdle.Step()
			if cpuIdle.ReadDirect(SFR_PCON)&0x01 == 0 || cpuIdle.PC != 0x0003 {
				t.Fatalf("masked TF0 woke Idle Mode: PCON=0x%02X PC=0x%04X", cpuIdle.ReadDirect(SFR_PCON), cpuIdle.PC)
			}
		})
	}

	// 4. 1-instruction hold-off on writes to IP, EIE, and EIP.
	for _, tc := range []struct {
		name string
		code []byte
		prep func(c *CPU)
		want uint16
	}{
		{
			name: "write_EIE_holdoff",
			code: []byte{0x75, SFR_EIE, 0x01, 0x00, 0x80, 0xFE},
			prep: func(c *CPU) {
				c.WriteDirect(SFR_IE, 0x80)
				c.WriteDirect(SFR_EXIF, 0x10)
			},
			want: VecExt2,
		},
		{
			name: "write_EIP_holdoff",
			code: []byte{0x75, SFR_EIP, 0x01, 0x00, 0x80, 0xFE},
			prep: func(c *CPU) {
				c.WriteDirect(SFR_IE, 0x80)
				c.WriteDirect(SFR_EIE, 0x01)
				c.WriteDirect(SFR_EXIF, 0x10)
				c.irqActiveMask = 0x01 // Low ISR active; only High EIP promotes INT2
			},
			want: VecExt2,
		},
		{
			name: "write_IP_holdoff",
			code: []byte{0x75, SFR_IP, 0x02, 0x00, 0x80, 0xFE},
			prep: func(c *CPU) {
				c.WriteDirect(SFR_IE, 0x82) // EA + ET0
				c.SetRawSFR(SFR_TCON, 1<<5)
				c.irqActiveMask = 0x01 // Low ISR active; only High IP promotes ET0
			},
			want: VecTimer0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := make([]byte, 0x100)
			copy(r, tc.code)
			c := newFlatCPU(r)
			tc.prep(c)
			c.Step() // MOV sfr, #val -> hold-off active, must NOT vector yet
			if c.PC != 0x0003 {
				t.Fatalf("vectored without 1-instruction hold-off: PC = 0x%04X", c.PC)
			}
			c.Step() // NOP executes, then vectors
			if c.PC != tc.want {
				t.Fatalf("after hold-off instruction PC = 0x%04X, want 0x%04X", c.PC, tc.want)
			}
		})
	}

	t.Run("equal_high_priority_non_preemption", func(t *testing.T) {
		r := make([]byte, 0x40)
		copy(r[0x00:], []byte{0x80, 0xFE})          // SJMP $
		copy(r[VecExt0:], []byte{0x05, 0x30, 0x32}) // INC 0x30; RETI
		copy(r[VecExt1:], []byte{0x00, 0x32})       // NOP; RETI
		c := newFlatCPU(r)
		c.WriteDirect(SFR_IP, 0x05) // PX1=1, PX0=1
		c.WriteDirect(SFR_IE, 0x85) // EA | EX1 | EX0
		c.SetRawSFR(SFR_TCON, 0x0C) // IT1=1, IE1=1
		c.Step()
		if c.PC != VecExt1 || c.irqActiveMask != irqPrioHigh {
			t.Fatalf("entered High EX1: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.SetRawSFR(SFR_TCON, 0x03) // IT0=1, assert higher-natural-priority High EX0
		c.Step()                    // NOP in EX1: must not preempt
		if c.PC != VecExt1+1 || c.irqActiveMask != irqPrioHigh {
			t.Fatalf("High EX0 preempted equal-priority High EX1: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.Step() // RETI -> 0x0000 with hold-off
		if c.PC != 0x0000 || c.irqActiveMask != 0 {
			t.Fatalf("after EX1 RETI: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.Step() // SJMP $ -> vectors to VecExt0
		if c.PC != VecExt0 {
			t.Fatalf("after post-RETI instruction PC=0x%04X, want VecExt0", c.PC)
		}
	})

	t.Run("reti_high_to_low_with_pending_high_and_low", func(t *testing.T) {
		r := make([]byte, 0x40)
		copy(r[0x00:], []byte{0x80, 0xFE})            // SJMP $
		copy(r[VecExt0:], []byte{0x00, 0x00, 0x32})   // Low EX0: NOP; NOP; RETI
		copy(r[VecTimer0:], []byte{0x05, 0x30, 0x32}) // Low ET0: INC 0x30; RETI
		copy(r[VecExt1:], []byte{0x32})               // High EX1: RETI
		copy(r[VecTimer1:], []byte{0x05, 0x31, 0x32}) // High ET1: INC 0x31; RETI
		c := newFlatCPU(r)
		c.WriteDirect(SFR_IP, 0x0C) // PT1=1, PX1=1
		c.WriteDirect(SFR_IE, 0x8F) // EA | ET1 | EX1 | ET0 | EX0
		c.SetRawSFR(SFR_TCON, 0x03) // IT0=1, IE0=1
		c.Step()                    // SJMP $ -> Low VecExt0
		if c.PC != VecExt0 || c.irqActiveMask != irqPrioLow {
			t.Fatalf("step 1: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.SetRawSFR(SFR_TCON, 0x0C) // IT1=1, IE1=1
		c.Step()                    // NOP at VecExt0 -> preempts into High VecExt1
		if c.PC != VecExt1 || c.irqActiveMask != (irqPrioLow|irqPrioHigh) {
			t.Fatalf("step 2: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.SetRawSFR(SFR_TCON, 0xA0) // TF1=1 (High) and TF0=1 (Low)
		c.Step()                    // RETI at VecExt1 -> VecExt0+1 with hold-off
		if c.PC != VecExt0+1 || c.irqActiveMask != irqPrioLow {
			t.Fatalf("step 3 RETI hold-off: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.Step() // NOP at VecExt0+1 -> High ET1 preempts resumed Low EX0
		if c.PC != VecTimer1 || c.irqActiveMask != (irqPrioLow|irqPrioHigh) || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("step 4: PC=0x%04X active=0x%02X TCON=0x%02X", c.PC, c.irqActiveMask, c.RawSFR(SFR_TCON))
		}
		c.Step() // INC 0x31
		c.Step() // RETI -> VecExt0+2 (RETI)
		if c.PC != VecExt0+2 || c.irqActiveMask != irqPrioLow {
			t.Fatalf("step 6: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
		}
		c.Step() // RETI at VecExt0+2 -> 0x0000 with hold-off
		if c.PC != 0x0000 || c.irqActiveMask != 0 || c.RawSFR(SFR_TCON)&0x20 == 0 {
			t.Fatalf("step 7: PC=0x%04X active=0x%02X TCON=0x%02X", c.PC, c.irqActiveMask, c.RawSFR(SFR_TCON))
		}
		c.Step() // SJMP $ -> Low ET0
		if c.PC != VecTimer0 {
			t.Fatalf("step 8: PC=0x%04X, want VecTimer0", c.PC)
		}
		c.Step() // INC 0x30
		c.Step() // RETI -> 0x0000
		if c.IRAM[0x31] != 1 || c.IRAM[0x30] != 1 || c.irqActiveMask != 0 {
			t.Fatalf("final: [0x31]=%d [0x30]=%d active=0x%02X", c.IRAM[0x31], c.IRAM[0x30], c.irqActiveMask)
		}
	})
}

func TestCPUOnUnsupported(t *testing.T) {
	// Negative: nil callback must not panic, and allowed/benign writes stay quiet.
	cpuNil := newFlatCPU(nil)
	cpuNil.WriteDirect(SFR_PCON, 0x02)
	cpuNil.WriteDirect(SFR_SBUF1, 0x55)

	var events []string
	cpu := newFlatCPU(nil)
	cpu.OnUnsupported = func(key, detail string) {
		events = append(events, key+":"+detail)
	}

	// Quiet writes: PCON (Idle/Stop/SMOD0), SPC_FNC=0, SCON1=0/0x80, EICON=0x00/0x40/0x08.
	cpu.WriteDirect(SFR_PCON, 0x81)
	cpu.WriteDirect(SFR_PCON, 0x02)
	cpu.WriteDirect(SFR_SPC_FNC, 0x00)
	cpu.WriteDirect(SFR_SCON1, 0x00)
	cpu.WriteDirect(SFR_SCON1, 0x80)
	cpu.WriteDirect(SFR_EICON, 0x00)
	cpu.WriteDirect(SFR_EICON, 0x40)
	cpu.WriteDirect(SFR_EICON, 0x08)
	if len(events) != 0 {
		t.Fatalf("modeled writes emitted unsupported events: %v", events)
	}

	// Positive writes for remaining unmodeled SPC_FNC.0 (WRS) and stubbed SBUF1.
	cpu.WriteDirect(SFR_SPC_FNC, 0x01)
	cpu.WriteDirect(SFR_SBUF1, 0x55)

	// Reset preserves OnUnsupported callback.
	cpu.Reset()
	cpu.WriteDirect(SFR_SPC_FNC, 0x01)

	want := []string{
		"spc-fnc:SPC_FNC=0x01",
		"sbuf1:SBUF1=0x55",
		"spc-fnc:SPC_FNC=0x01",
	}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("events[%d] = %q, want %q", i, events[i], want[i])
		}
	}

	// Hooks installed on normalized/watched SFRs must still enforce hardwired masks and OnUnsupported.
	var hookedReadVal, hookedWriteVal byte
	cpuHooked := newFlatCPU(nil)
	var hookedEvents []string
	cpuHooked.OnUnsupported = func(key, detail string) {
		hookedEvents = append(hookedEvents, key+":"+detail)
	}
	cpuHooked.SetSFRHooks(SFR_EXIF, func(*CPU, byte) byte {
		return hookedReadVal
	}, func(_ *CPU, _ byte, v byte) {
		hookedWriteVal = v
	})
	cpuHooked.SetSFRHooks(SFR_PCON, nil, func(c *CPU, a, v byte) {
		c.SetRawSFR(a, v)
	})
	cpuHooked.SetSFRHooks(SFR_SPC_FNC, nil, func(c *CPU, a, v byte) {
		c.SetRawSFR(a, v)
	})
	hookedReadVal = 0xF7
	if got := cpuHooked.ReadDirect(SFR_EXIF); got != 0xF8 {
		t.Fatalf("hooked ReadDirect(EXIF) = 0x%02X, want 0xF8", got)
	}
	cpuHooked.WriteDirect(SFR_EXIF, 0xF7)
	if hookedWriteVal != 0xF8 {
		t.Fatalf("hooked WriteDirect(EXIF) delivered 0x%02X, want 0xF8", hookedWriteVal)
	}
	cpuHooked.WriteDirect(SFR_PCON, 0x02)
	if cpuHooked.RawSFR(SFR_PCON) != 0x32 {
		t.Fatalf("hooked RawSFR(PCON) = 0x%02X, want 0x32", cpuHooked.RawSFR(SFR_PCON))
	}
	cpuHooked.WriteDirect(SFR_SPC_FNC, 0xFF)
	if cpuHooked.RawSFR(SFR_SPC_FNC) != 0x01 {
		t.Fatalf("hooked RawSFR(SPC_FNC) = 0x%02X, want 0x01", cpuHooked.RawSFR(SFR_SPC_FNC))
	}
	if len(hookedEvents) != 1 || hookedEvents[0] != "spc-fnc:SPC_FNC=0xFF" {
		t.Fatalf("hooked OnUnsupported = %v, want [spc-fnc:SPC_FNC=0xFF]", hookedEvents)
	}
}

func TestStopModePCONHaltsUntilReset(t *testing.T) {
	// 0x0000: ORL PCON, #0x02
	// 0x0003: INC 0x30
	// 0x0005: SJMP $
	rom := make([]byte, 0x100)
	copy(rom[0x0000:], []byte{
		0x43, SFR_PCON, 0x02, // ORL PCON, #0x02
		0x05, 0x30, // INC 0x30
		0x80, 0xFE, // SJMP $
	})
	for _, vec := range []uint16{VecExt0, VecTimer0, VecExt2} {
		copy(rom[vec:], []byte{0x05, 0x31, 0x32}) // INC 0x31; RETI
	}

	cpu := newFlatCPU(rom)
	cpu.SetRawSFR(SFR_CKCON, 0x39) // T0M|T1M|T2M (clk/4)
	cpu.SetRawSFR(SFR_TMOD, 0x11)
	cpu.SetRawSFR(SFR_TL0, 0xFE)
	cpu.SetRawSFR(SFR_TH0, 0xFF)
	cpu.SetRawSFR(SFR_TL1, 0xFE)
	cpu.SetRawSFR(SFR_TH1, 0xFF)
	cpu.SetRawSFR(SFR_TL2, 0xFE)
	cpu.SetRawSFR(SFR_TH2, 0xFF)
	cpu.SetRawSFR(SFR_TCON, 0x50)  // TR0=1, TR1=1
	cpu.SetRawSFR(SFR_T2CON, 0x04) // TR2=1
	cpu.SetRawSFR(SFR_IE, 0x83)    // EA=1, ET0=1, EX0=1
	cpu.SetRawSFR(SFR_EIE, 0x01)   // EX2=1
	cpu.SetRawSFR(SFR_EIP, 0x01)   // PX2=1

	// Step 1 executes ORL PCON, #0x02 (3 cycles) -> enters Stop Mode at PC=0x0003.
	if dt := cpu.Step(); dt != 3 || cpu.PC != 0x0003 || cpu.RawSFR(SFR_PCON)&pconStop == 0 {
		t.Fatalf("after ORL PCON, #0x02: dt=%d PC=0x%04X PCON=0x%02X", dt, cpu.PC, cpu.RawSFR(SFR_PCON))
	}

	snapTL0, snapTH0 := cpu.RawSFR(SFR_TL0), cpu.RawSFR(SFR_TH0)
	snapTL1, snapTH1 := cpu.RawSFR(SFR_TL1), cpu.RawSFR(SFR_TH1)
	snapTL2, snapTH2 := cpu.RawSFR(SFR_TL2), cpu.RawSFR(SFR_TH2)
	snapTCON, snapT2CON := cpu.RawSFR(SFR_TCON), cpu.RawSFR(SFR_T2CON)

	// Assert IE0, TF0, high-priority INT2, and set IDLE alongside STOP (STOP must take precedence).
	cpu.SetRawSFR(SFR_TCON, snapTCON|0x22)
	cpu.SetRawSFR(SFR_EXIF, 0x18)
	cpu.SetRawSFR(SFR_PCON, cpu.RawSFR(SFR_PCON)|pconIdle)
	wantTCON := cpu.RawSFR(SFR_TCON)

	for range 8 {
		prevCycles := cpu.Cycles
		dt := cpu.Step()
		if dt != 1 || cpu.Cycles != prevCycles+1 {
			t.Fatalf("Stop Mode Step: dt=%d Cycles=%d (prev=%d), want dt=1", dt, cpu.Cycles, prevCycles)
		}
		if cpu.PC != 0x0003 || cpu.IRAM[0x30] != 0 || cpu.IRAM[0x31] != 0 || cpu.RawSFR(SFR_PCON)&pconStop == 0 {
			t.Fatalf("CPU did not stay halted in Stop Mode: PC=0x%04X [0x30]=%d [0x31]=%d PCON=0x%02X",
				cpu.PC, cpu.IRAM[0x30], cpu.IRAM[0x31], cpu.RawSFR(SFR_PCON))
		}
		if cpu.RawSFR(SFR_TL0) != snapTL0 || cpu.RawSFR(SFR_TH0) != snapTH0 ||
			cpu.RawSFR(SFR_TL1) != snapTL1 || cpu.RawSFR(SFR_TH1) != snapTH1 ||
			cpu.RawSFR(SFR_TL2) != snapTL2 || cpu.RawSFR(SFR_TH2) != snapTH2 ||
			cpu.RawSFR(SFR_TCON) != wantTCON || cpu.RawSFR(SFR_T2CON) != snapT2CON {
			t.Fatalf("timers/flags mutated in Stop Mode: T0=%02X%02X T1=%02X%02X T2=%02X%02X TCON=%02X T2CON=%02X",
				cpu.RawSFR(SFR_TH0), cpu.RawSFR(SFR_TL0), cpu.RawSFR(SFR_TH1), cpu.RawSFR(SFR_TL1),
				cpu.RawSFR(SFR_TH2), cpu.RawSFR(SFR_TL2), cpu.RawSFR(SFR_TCON), cpu.RawSFR(SFR_T2CON))
		}
	}

	// Direct StepTimersAndInterrupts while in Stop Mode also keeps timers and PC frozen.
	cpu.StepTimersAndInterrupts(10)
	if cpu.PC != 0x0003 || cpu.RawSFR(SFR_TL0) != snapTL0 || cpu.RawSFR(SFR_TL1) != snapTL1 || cpu.RawSFR(SFR_TL2) != snapTL2 {
		t.Fatalf("StepTimersAndInterrupts advanced timers/PC in Stop Mode: PC=0x%04X TL0=0x%02X", cpu.PC, cpu.RawSFR(SFR_TL0))
	}

	// Reset exits Stop Mode and resumes normal instruction execution and timer advancement.
	cpu.Reset()
	if cpu.RawSFR(SFR_PCON) != pconReset || cpu.PC != VecReset {
		t.Fatalf("after Reset: PCON=0x%02X PC=0x%04X; want 0x%02X, 0x0000", cpu.RawSFR(SFR_PCON), cpu.PC, pconReset)
	}
	cpu.SetRawSFR(SFR_CKCON, 0x09)
	cpu.SetRawSFR(SFR_TMOD, 0x01)
	cpu.SetRawSFR(SFR_TCON, 0x10)
	if dt := cpu.Step(); dt != 3 || cpu.PC != 0x0003 || cpu.RawSFR(SFR_TL0) != 0x03 {
		t.Fatalf("post-Reset Step: dt=%d PC=0x%04X TL0=0x%02X; want dt=3 PC=0x0003 TL0=0x03", dt, cpu.PC, cpu.RawSFR(SFR_TL0))
	}

	// Entering Stop Mode while an enabled interrupt is already pending does not vector out of Stop Mode.
	cpuPending := newFlatCPU(rom)
	cpuPending.SetRawSFR(SFR_IE, 0x82)   // EA=1, ET0=1
	cpuPending.SetRawSFR(SFR_TCON, 0x20) // TF0=1 already pending
	if dt := cpuPending.Step(); dt != 3 || cpuPending.PC != 0x0003 || cpuPending.RawSFR(SFR_PCON)&pconStop == 0 {
		t.Fatalf("ORL PCON,#0x02 with pending TF0: dt=%d PC=0x%04X PCON=0x%02X", dt, cpuPending.PC, cpuPending.RawSFR(SFR_PCON))
	}
	if dt := cpuPending.Step(); dt != 1 || cpuPending.PC != 0x0003 || cpuPending.IRAM[0x31] != 0 {
		t.Fatalf("CPU vectored out of Stop Mode with pending TF0: dt=%d PC=0x%04X [0x31]=%d",
			dt, cpuPending.PC, cpuPending.IRAM[0x31])
	}
}

func TestInstructionLenMatchesStepFetches(t *testing.T) {
	for op := range 256 {
		var code [16]byte
		code[0] = byte(op)
		code[1] = 0x30 // IRAM address (never touches PCON or other SFRs)
		code[2] = 0x30
		fetches := 0
		cpu := NewCPU(func(pc uint16) byte {
			fetches++
			if int(pc) < len(code) {
				return code[pc]
			}
			return 0
		})
		cpu.Step()
		// MOVC A,@A+PC (0x83) and MOVC A,@A+DPTR (0x93) perform 1 extra code data read after opcode fetch.
		if op == 0x83 || op == 0x93 {
			fetches--
		}
		if got := InstructionLen(byte(op)); got != fetches {
			t.Fatalf("opcode 0x%02X: InstructionLen = %d, Step fetched %d instruction byte(s)", op, got, fetches)
		}
	}
}

func TestPFIPriorityTierAndNesting(t *testing.T) {
	// Main: 0x0000 -> LJMP 0x0080 (0x0080: SJMP $)
	// Low EX0 (0x0003): INC 0x30; SJMP $ (loops until preempted by High ET0)
	// High ET0 (0x000B): INC 0x31; NOP; RETI
	// Highest PFI (0x0033): INC 0x32; ANL EICON, #~0x10; RETI
	rom := make([]byte, 0x100)
	copy(rom[0x0000:], []byte{0x02, 0x00, 0x80})
	copy(rom[0x0080:], []byte{0x80, 0xFE})
	copy(rom[VecExt0:], []byte{0x05, 0x30, 0x00, 0x32}) // INC 0x30; NOP; RETI
	copy(rom[VecTimer0:], []byte{0x05, 0x31, 0x00, 0x32})
	copy(rom[VecPFI:], []byte{0x05, 0x32, 0x53, SFR_EICON, ^eiconPFI, 0x32})

	cpu := newFlatCPU(rom)
	cpu.Step() // LJMP 0x0080

	// 1. PFI ignores EA=0 and vectors when EPFI=1 and PFI=1.
	cpu.WriteDirect(SFR_IE, 0x00) // EA=0
	cpu.WriteDirect(SFR_EICON, eiconEPFI)
	cpu.SetPFI(true)
	cpu.Step() // SJMP $ -> vectors to VecPFI despite EA=0
	if cpu.PC != VecPFI {
		t.Fatalf("PFI with EA=0: PC = 0x%04X, want 0x%04X", cpu.PC, VecPFI)
	}
	cpu.SetPFI(false) // release pin before ISR clears PFI flag
	cpu.Step()        // INC 0x32
	cpu.Step()        // ANL EICON, #~0x10
	cpu.Step()        // RETI -> 0x0080
	if cpu.IRAM[0x32] != 1 || cpu.PC != 0x0080 || cpu.irqActiveMask != 0 {
		t.Fatalf("after PFI RETI: [0x32]=%d PC=0x%04X active=0x%02X", cpu.IRAM[0x32], cpu.PC, cpu.irqActiveMask)
	}

	// 2. 3-level nesting: Low EX0 -> preempted by High ET0 -> preempted by Highest PFI -> RETI unwinds all 3.
	cpu.WriteDirect(SFR_IP, 0x02) // PT0=1 (High), PX0=0 (Low)
	cpu.WriteDirect(SFR_IE, 0x83) // EA=1, ET0=1, EX0=1
	cpu.SetRawSFR(SFR_TCON, 0x03) // IT0=1, IE0=1
	cpu.Step()                    // SJMP $ -> vectors to VecExt0 (Low)
	if cpu.PC != VecExt0 || cpu.irqActiveMask != irqPrioLow {
		t.Fatalf("entered Low EX0: PC=0x%04X active=0x%02X", cpu.PC, cpu.irqActiveMask)
	}
	cpu.SetRawSFR(SFR_TCON, 0x20) // TF0=1 -> preempts Low EX0
	cpu.Step()                    // INC 0x30 -> vectors to VecTimer0 (High)
	if cpu.PC != VecTimer0 || cpu.irqActiveMask != (irqPrioLow|irqPrioHigh) {
		t.Fatalf("preempted into High ET0: PC=0x%04X active=0x%02X", cpu.PC, cpu.irqActiveMask)
	}
	cpu.SetPFI(true)
	cpu.Step() // INC 0x31 -> preempts High ET0 into VecPFI (Highest)
	if cpu.PC != VecPFI || cpu.irqActiveMask != (irqPrioLow|irqPrioHigh|irqPrioHighest) {
		t.Fatalf("preempted into PFI: PC=0x%04X active=0x%02X", cpu.PC, cpu.irqActiveMask)
	}
	// While PFI is active, re-asserting PFI must not self-preempt.
	cpu.Step() // INC 0x32
	if cpu.PC != VecPFI+2 {
		t.Fatalf("PFI self-preempted: PC=0x%04X", cpu.PC)
	}
	cpu.SetPFI(false)
	cpu.Step() // ANL EICON, #~0x10
	cpu.Step() // RETI -> returns to VecTimer0+2 (High)
	if cpu.PC != VecTimer0+2 || cpu.irqActiveMask != (irqPrioLow|irqPrioHigh) {
		t.Fatalf("RETI from PFI: PC=0x%04X active=0x%02X", cpu.PC, cpu.irqActiveMask)
	}
	cpu.Step() // NOP in ET0
	cpu.Step() // RETI -> returns to VecExt0+2 (Low)
	if cpu.PC != VecExt0+2 || cpu.irqActiveMask != irqPrioLow {
		t.Fatalf("RETI from High ET0: PC=0x%04X active=0x%02X", cpu.PC, cpu.irqActiveMask)
	}
	cpu.Step() // NOP in EX0
	cpu.Step() // RETI -> returns to main (0x0080)
	if cpu.PC != 0x0080 || cpu.irqActiveMask != 0 || cpu.IRAM[0x30] != 1 || cpu.IRAM[0x31] != 1 || cpu.IRAM[0x32] != 2 {
		t.Fatalf("final unwind: PC=0x%04X active=0x%02X counts=[%d,%d,%d]",
			cpu.PC, cpu.irqActiveMask, cpu.IRAM[0x30], cpu.IRAM[0x31], cpu.IRAM[0x32])
	}

	// 3. PFI level persistence: while SetPFI(true) remains asserted, clearing EICON.4 re-asserts it after RETI + 1.
	cpu.SetPFI(true)
	cpu.Step() // vectors to VecPFI
	cpu.Step() // INC 0x32
	cpu.Step() // ANL EICON -> cleared, but pfiPin re-asserts it
	cpu.Step() // RETI -> 0x0080 (with 1-instr hold-off)
	if cpu.PC != 0x0080 || (cpu.ReadDirect(SFR_EICON)&eiconPFI) == 0 {
		t.Fatalf("held pfiPin did not re-latch EICON.4: PC=0x%04X EICON=0x%02X", cpu.PC, cpu.ReadDirect(SFR_EICON))
	}
	cpu.SetPFI(false)
	cpu.Step() // executes 1 instruction at 0x0080, then re-enters VecPFI once before pin dropped
	if cpu.PC != VecPFI {
		t.Fatalf("expected re-entry on held PFI after RETI+1, got PC=0x%04X", cpu.PC)
	}
	for range 3 {
		cpu.Step()
	}

	// 4. PFI wakes Idle Mode even with EA=0 and inside a High-priority ISR, and honors EICON write hold-off.
	romIdle := make([]byte, 0x100)
	copy(romIdle[0x0000:], []byte{
		0x43, SFR_PCON, 0x01, // ORL PCON, #0x01
		0x05, 0x33, // INC 0x33
		0x75, SFR_EICON, eiconEPFI | eiconPFI, // MOV EICON, #0x30 (must hold off 1 instruction)
		0x00,       // NOP (executes before VecPFI)
		0x80, 0xFE, // SJMP $
	})
	copy(romIdle[VecPFI:], []byte{0x05, 0x34, 0x53, SFR_EICON, ^eiconPFI, 0x32})
	cIdle := newFlatCPU(romIdle)
	cIdle.WriteDirect(SFR_IE, 0x00) // EA=0
	cIdle.WriteDirect(SFR_EICON, eiconEPFI)
	cIdle.irqActiveMask = irqPrioHigh // simulate inside High-priority ISR
	cIdle.Step()                      // ORL PCON, #0x01
	cIdle.SetPFI(true)
	cIdle.Step() // wakes Idle Mode -> VecPFI
	if cIdle.PC != VecPFI || cIdle.ReadDirect(SFR_PCON)&pconIdle != 0 {
		t.Fatalf("PFI did not wake Idle Mode with EA=0 inside High ISR: PC=0x%04X PCON=0x%02X",
			cIdle.PC, cIdle.ReadDirect(SFR_PCON))
	}
	cIdle.SetPFI(false)
	for range 3 {
		cIdle.Step()
	}
	cIdle.irqActiveMask = 0
	cIdle.Step() // INC 0x33 -> PC=0x0005
	cIdle.Step() // MOV EICON, #0x30 -> PC=0x0008 (hold-off!)
	if cIdle.PC != 0x0008 {
		t.Fatalf("EICON write vectored without 1-instruction hold-off: PC=0x%04X", cIdle.PC)
	}
	cIdle.Step() // NOP -> vectors to VecPFI
	if cIdle.PC != VecPFI {
		t.Fatalf("after EICON hold-off PC=0x%04X, want VecPFI", cIdle.PC)
	}

	// 5. PFI does NOT wake Stop Mode (PCON.1).
	cStop := newFlatCPU(romIdle)
	cStop.WriteDirect(SFR_EICON, eiconEPFI)
	cStop.WriteDirect(SFR_PCON, pconStop)
	cStop.SetPFI(true)
	cStop.Step()
	if cStop.PC != 0x0000 || cStop.ReadDirect(SFR_PCON)&pconStop == 0 || cStop.ReadDirect(SFR_EICON)&eiconPFI != 0 {
		t.Fatalf("PFI woke or latched in Stop Mode: PC=0x%04X PCON=0x%02X EICON=0x%02X",
			cStop.PC, cStop.ReadDirect(SFR_PCON), cStop.ReadDirect(SFR_EICON))
	}
}

func TestSerialPort1AndES1Interrupt(t *testing.T) {
	// Reproduces RTL8372 silicon Mode-2 probe (MOV SCON1,#0x80; MOV SBUF1,#0x55 -> SCON1=0x82)
	// plus ES1 (0x003B) TX/RX interrupt dispatch, IE.6/IP.6 control, and ReceiveSerial1 overrun rules.
	rom := make([]byte, 0x100)
	copy(rom[0x0000:], []byte{
		0x75, SFR_SCON1, 0x80, // MOV SCON1, #0x80 (Mode 2)
		0x75, SFR_SBUF1, 0x55, // MOV SBUF1, #0x55 -> sets TI_1 (0x82)
		0x80, 0xFE, // SJMP $
	})
	copy(rom[VecSerial1:], []byte{
		0x05, 0x30, // INC 0x30
		0x53, SFR_SCON1, 0xFC, // ANL SCON1, #0xFC (clear RI_1 and TI_1)
		0x32, // RETI
	})
	// Low Timer 0 ISR at 0x000B: NOP; RETI
	copy(rom[VecTimer0:], []byte{0x00, 0x32})

	cpu := newFlatCPU(rom)
	cpu.Step() // MOV SCON1, #0x80
	cpu.Step() // MOV SBUF1, #0x55
	if got := cpu.ReadDirect(SFR_SCON1); got != 0x82 {
		t.Fatalf("SCON1 after Mode-2 SBUF1 write = 0x%02X, want 0x82", got)
	}

	// Enable EA=1, ES1=1 (IE.6), PS1=1 (IP.6) -> enters VecSerial1 on TI_1, even preempting Low ET0.
	cpu.WriteDirect(SFR_IP, 0x40)
	cpu.WriteDirect(SFR_IE, 0xC2) // EA + ES1 + ET0
	cpu.irqActiveMask = irqPrioLow
	cpu.Step() // SJMP $ -> preempted into VecSerial1
	if cpu.PC != VecSerial1 {
		t.Fatalf("ES1 high-prio TI_1: PC = 0x%04X, want 0x%04X", cpu.PC, VecSerial1)
	}
	cpu.Step() // INC 0x30
	// Before ANL SCON1, TI_1 is still set (not auto-cleared by hardware).
	if cpu.ReadDirect(SFR_SCON1)&sconTI == 0 {
		t.Fatal("TI_1 was unexpectedly auto-cleared on ES1 ISR entry")
	}
	cpu.Step() // ANL SCON1, #0xFC
	cpu.Step() // RETI -> returns to 0x0006
	if cpu.IRAM[0x30] != 1 || cpu.PC != 0x0006 {
		t.Fatalf("after ES1 RETI: [0x30]=%d PC=0x%04X", cpu.IRAM[0x30], cpu.PC)
	}
	cpu.irqActiveMask = 0

	// ReceiveSerial1 requires REN_1 (SCON1.4) and drops overrun when RI_1 == 1.
	if cpu.ReceiveSerial1(0xA1) {
		t.Fatal("ReceiveSerial1 accepted byte while REN_1=0")
	}
	cpu.WriteDirect(SFR_SCON1, 0x50) // Mode 1 + REN_1=1
	if !cpu.ReceiveSerial1(0xA5) {
		t.Fatal("ReceiveSerial1 rejected byte with REN_1=1 and RI_1=0")
	}
	if cpu.ReceiveSerial1(0xB6) {
		t.Fatal("ReceiveSerial1 overwrote SBUF1 while RI_1=1")
	}
	if got := cpu.ReadDirect(SFR_SBUF1); got != 0xA5 {
		t.Fatalf("SBUF1 = 0x%02X, want 0xA5", got)
	}
	cpu.Step() // vectors to VecSerial1 on RI_1
	if cpu.PC != VecSerial1 {
		t.Fatalf("ES1 on RI_1: PC = 0x%04X, want 0x%04X", cpu.PC, VecSerial1)
	}

	// Custom SFRWriteHook on SFR_SBUF1 still triggers TI_1 (SCON1.1) post-write side effect.
	var hookedTX byte
	cpu.WriteDirect(SFR_SCON1, 0x80)
	cpu.SetSFRHooks(SFR_SBUF1, nil, func(c *CPU, a, v byte) {
		hookedTX = v
		c.SetRawSFR(a, v)
	})
	cpu.WriteDirect(SFR_SBUF1, 0x3C)
	if hookedTX != 0x3C || cpu.ReadDirect(SFR_SCON1) != 0x82 {
		t.Fatalf("hooked SBUF1 write: hookedTX=0x%02X SCON1=0x%02X, want 0x3C, 0x82", hookedTX, cpu.ReadDirect(SFR_SCON1))
	}
}

func TestWDTIInterruptAndPriority(t *testing.T) {
	rom := make([]byte, 0x100)
	copy(rom[0x0000:], []byte{0x80, 0xFE}) // SJMP $
	copy(rom[VecExt5:], []byte{0x05, 0x30, 0x53, SFR_EXIF, 0x7F, 0x32})
	copy(rom[VecWDTI:], []byte{0x05, 0x31, 0x53, SFR_EICON, ^eiconWDTI, 0x32})

	cpu := newFlatCPU(rom)
	cpu.WriteDirect(SFR_IE, 0x80)  // EA=1
	cpu.WriteDirect(SFR_EIE, 0x18) // EWDI=1 (bit 4) + EX5=1 (bit 3)

	// Equal low priority: INT5 beats WDTI in natural priority order.
	cpu.WriteDirect(SFR_EXIF, 0x88) // IE5=1
	cpu.TriggerWDTI()
	if cpu.ReadDirect(SFR_EICON)&eiconWDTI == 0 {
		t.Fatal("TriggerWDTI did not set EICON.3")
	}
	cpu.Step() // SJMP $ -> VecExt5 first
	if cpu.PC != VecExt5 {
		t.Fatalf("equal priority INT5 vs WDTI: PC = 0x%04X, want VecExt5", cpu.PC)
	}
	for range 3 {
		cpu.Step()
	}
	cpu.Step() // SJMP $ -> now VecWDTI
	if cpu.PC != VecWDTI {
		t.Fatalf("pending WDTI after INT5: PC = 0x%04X, want VecWDTI", cpu.PC)
	}
	cpu.Step() // INC 0x31 (EICON.3 must remain set until SW clears it)
	if cpu.ReadDirect(SFR_EICON)&eiconWDTI == 0 {
		t.Fatal("EICON.3 was unexpectedly auto-cleared on WDTI entry")
	}
	cpu.Step() // ANL EICON
	cpu.Step() // RETI

	// High priority PWDI (EIP.4) preempts Low INT5.
	cpu.WriteDirect(SFR_EIP, 0x10)
	cpu.WriteDirect(SFR_EXIF, 0x88)
	cpu.Step() // enters Low VecExt5
	if cpu.PC != VecExt5 {
		t.Fatalf("expected VecExt5, got 0x%04X", cpu.PC)
	}
	cpu.TriggerWDTI()
	cpu.Step() // preempts into VecWDTI
	if cpu.PC != VecWDTI {
		t.Fatalf("high-prio PWDI did not preempt Low INT5: PC = 0x%04X", cpu.PC)
	}
}

func TestExternalTimerCounterPinsAndGate(t *testing.T) {
	// 1. PulseT0 in Modes 0, 1, 2, and Mode 3 (TL0 only; TH0 unaffected) + VecTimer0 overflow.
	rom := make([]byte, 0x100)
	copy(rom[0x0000:], []byte{0x80, 0xFE})
	copy(rom[VecTimer0:], []byte{0x05, 0x30, 0x32})

	cpu := newFlatCPU(rom)
	// Mode 0 (13-bit): C/T0=1, TR0=1.
	cpu.WriteDirect(SFR_TMOD, 0x04)
	cpu.WriteDirect(SFR_TCON, 0x10)
	cpu.WriteDirect(SFR_TH0, 0xFF)
	cpu.WriteDirect(SFR_TL0, 0x1F)
	cpu.PulseT0()
	if cpu.ReadDirect(SFR_TH0) != 0x00 || cpu.ReadDirect(SFR_TL0)&0x1F != 0 || cpu.ReadDirect(SFR_TCON)&(1<<5) == 0 {
		t.Fatalf("PulseT0 mode 0 rollover: TH0=0x%02X TL0=0x%02X TCON=0x%02X",
			cpu.ReadDirect(SFR_TH0), cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TCON))
	}

	// Mode 1 (16-bit) + VecTimer0 trigger.
	cpu.WriteDirect(SFR_TMOD, 0x05)
	cpu.WriteDirect(SFR_TCON, 0x10)
	cpu.WriteDirect(SFR_TH0, 0xFF)
	cpu.WriteDirect(SFR_TL0, 0xFF)
	cpu.WriteDirect(SFR_IE, 0x82) // EA + ET0
	cpu.PulseT0()
	cpu.Step() // SJMP $ -> VecTimer0
	if cpu.PC != VecTimer0 {
		t.Fatalf("PulseT0 mode 1 overflow did not vector to VecTimer0: PC=0x%04X", cpu.PC)
	}
	cpu.Step() // INC 0x30
	cpu.Step() // RETI

	// Mode 2 (8-bit auto-reload).
	cpu.WriteDirect(SFR_IE, 0x00)
	cpu.WriteDirect(SFR_TMOD, 0x06)
	cpu.WriteDirect(SFR_TH0, 0xA5)
	cpu.WriteDirect(SFR_TL0, 0xFF)
	cpu.PulseT0()
	if cpu.ReadDirect(SFR_TL0) != 0xA5 || cpu.ReadDirect(SFR_TCON)&(1<<5) == 0 {
		t.Fatalf("PulseT0 mode 2 reload: TL0=0x%02X TCON=0x%02X", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TCON))
	}

	// Mode 3 (split): PulseT0 increments TL0 only, leaving TH0 untouched; ignored when C/T0=0 or TR0=0 or Stop.
	cpu.WriteDirect(SFR_TMOD, 0x07) // Mode 3, C/T0=1
	cpu.WriteDirect(SFR_TL0, 0xFE)
	cpu.WriteDirect(SFR_TH0, 0x42)
	cpu.WriteDirect(SFR_TCON, 0x10) // TR0=1
	cpu.PulseT0()
	if cpu.ReadDirect(SFR_TL0) != 0xFF || cpu.ReadDirect(SFR_TH0) != 0x42 {
		t.Fatalf("PulseT0 mode 3: TL0=0x%02X TH0=0x%02X, want 0xFF, 0x42", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TH0))
	}
	cpu.WriteDirect(SFR_TCON, 0x00) // TR0=0 -> ignored
	cpu.PulseT0()
	cpu.WriteDirect(SFR_TCON, 0x10)
	cpu.WriteDirect(SFR_TMOD, 0x03) // C/T0=0 -> ignored
	cpu.PulseT0()
	cpu.WriteDirect(SFR_TMOD, 0x07)
	cpu.WriteDirect(SFR_PCON, pconStop) // Stop mode -> ignored
	cpu.PulseT0()
	if cpu.ReadDirect(SFR_TL0) != 0xFF {
		t.Fatalf("PulseT0 incremented while disabled/Stop: TL0=0x%02X", cpu.ReadDirect(SFR_TL0))
	}

	// 2. PulseT1 in Modes 0/1/2, halted in Mode 3, and Timer 0 Mode 3 coexistence (no TF1).
	cpu.Reset()
	cpu.WriteDirect(SFR_TMOD, 0x60) // T1 Mode 2, C/T1=1
	cpu.WriteDirect(SFR_TH1, 0xCC)
	cpu.WriteDirect(SFR_TL1, 0xFF)
	cpu.WriteDirect(SFR_TCON, 0x40) // TR1=1
	cpu.PulseT1()
	if cpu.ReadDirect(SFR_TL1) != 0xCC || cpu.ReadDirect(SFR_TCON)&(1<<7) == 0 {
		t.Fatalf("PulseT1 mode 2: TL1=0x%02X TCON=0x%02X", cpu.ReadDirect(SFR_TL1), cpu.ReadDirect(SFR_TCON))
	}
	cpu.WriteDirect(SFR_TMOD, 0x70) // T1 Mode 3 -> halted
	cpu.PulseT1()
	if cpu.ReadDirect(SFR_TL1) != 0xCC {
		t.Fatalf("PulseT1 incremented in Mode 3: TL1=0x%02X", cpu.ReadDirect(SFR_TL1))
	}
	cpu.WriteDirect(SFR_TMOD, 0x53) // T0 Mode 3, T1 Mode 1 C/T1=1
	cpu.WriteDirect(SFR_TCON, 0x00) // TR1=0
	cpu.WriteDirect(SFR_TH1, 0xFF)
	cpu.WriteDirect(SFR_TL1, 0xFF)
	cpu.PulseT1()
	if cpu.ReadDirect(SFR_TH1) != 0 || cpu.ReadDirect(SFR_TL1) != 0 || cpu.ReadDirect(SFR_TCON)&(1<<7) != 0 {
		t.Fatalf("PulseT1 T0-Mode3 coexistence: TH1=0x%02X TL1=0x%02X TCON=0x%02X",
			cpu.ReadDirect(SFR_TH1), cpu.ReadDirect(SFR_TL1), cpu.ReadDirect(SFR_TCON))
	}

	// 3. GATE0 and GATE1 with SetINT0Pin / SetINT1Pin in both internal timer and external counter modes.
	cpu.Reset()
	cpu.WriteDirect(SFR_CKCON, 0x19) // T0M=1, T1M=1
	cpu.WriteDirect(SFR_TMOD, 0x99)  // T1: GATE1=1 Mode 1; T0: GATE0=1 Mode 1
	cpu.WriteDirect(SFR_TCON, 0x50)  // TR0=1, TR1=1
	cpu.SetINT0Pin(false)
	cpu.SetINT1Pin(false)
	cpu.Step() // 1 cycle -> both gated off
	if cpu.ReadDirect(SFR_TL0) != 0 || cpu.ReadDirect(SFR_TL1) != 0 {
		t.Fatalf("GATE=1 did not block counting while pins low: TL0=%d TL1=%d", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TL1))
	}
	cpu.SetINT0Pin(true)
	cpu.SetINT1Pin(true)
	cpu.Step() // SJMP $ = 3 cycles -> both count +3
	if cpu.ReadDirect(SFR_TL0) != 3 || cpu.ReadDirect(SFR_TL1) != 3 {
		t.Fatalf("GATE=1 did not resume counting when pins high: TL0=%d TL1=%d", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TL1))
	}
	// External counter mode with GATE=1.
	cpu.WriteDirect(SFR_TMOD, 0xDD) // GATE1|C/T1|Mode1, GATE0|C/T0|Mode1
	cpu.SetINT0Pin(false)
	cpu.SetINT1Pin(false)
	cpu.PulseT0()
	cpu.PulseT1()
	if cpu.ReadDirect(SFR_TL0) != 3 || cpu.ReadDirect(SFR_TL1) != 3 {
		t.Fatalf("GATE=1 did not block PulseT0/T1 while pins low: TL0=%d TL1=%d", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TL1))
	}
	cpu.SetINT0Pin(true)
	cpu.SetINT1Pin(true)
	cpu.PulseT0()
	cpu.PulseT1()
	if cpu.ReadDirect(SFR_TL0) != 4 || cpu.ReadDirect(SFR_TL1) != 4 {
		t.Fatalf("GATE=1 did not allow PulseT0/T1 when pins high: TL0=%d TL1=%d", cpu.ReadDirect(SFR_TL0), cpu.ReadDirect(SFR_TL1))
	}

	// 4. PulseT2 + TriggerT2EX + VecTimer2 non-auto-clearing TF2/EXF2.
	rom2 := make([]byte, 0x100)
	copy(rom2[0x0000:], []byte{0x80, 0xFE})
	copy(rom2[VecTimer2:], []byte{0x05, 0x35, 0x32}) // INC 0x35; RETI (intentionally leaves TF2/EXF2 set)
	c2 := newFlatCPU(rom2)

	// Auto-reload counter mode with C/T2=1, TR2=1.
	c2.WriteDirect(SFR_RCAP2H, 0x12)
	c2.WriteDirect(SFR_RCAP2L, 0x34)
	c2.WriteDirect(SFR_TH2, 0xFF)
	c2.WriteDirect(SFR_TL2, 0xFF)
	c2.WriteDirect(SFR_T2CON, 0x06) // TR2 | C/T2
	c2.PulseT2()
	if c2.ReadDirect(SFR_TH2) != 0x12 || c2.ReadDirect(SFR_TL2) != 0x34 || c2.ReadDirect(SFR_T2CON)&t2conTF2 == 0 {
		t.Fatalf("PulseT2 auto-reload: TH2:TL2=%02X%02X T2CON=%02X", c2.ReadDirect(SFR_TH2), c2.ReadDirect(SFR_TL2), c2.ReadDirect(SFR_T2CON))
	}
	// TriggerT2EX ignored when EXEN2=0.
	c2.WriteDirect(SFR_T2CON, 0x04) // TR2=1, EXEN2=0
	c2.WriteDirect(SFR_TH2, 0xAA)
	c2.WriteDirect(SFR_TL2, 0xBB)
	c2.TriggerT2EX()
	if c2.ReadDirect(SFR_T2CON)&t2conEXF2 != 0 || c2.ReadDirect(SFR_TH2) != 0xAA {
		t.Fatalf("TriggerT2EX acted with EXEN2=0: T2CON=%02X TH2=%02X", c2.ReadDirect(SFR_T2CON), c2.ReadDirect(SFR_TH2))
	}
	// EXEN2=1, CP/RL2=1 (Capture): TH2:TL2 -> RCAP2H:RCAP2L + EXF2.
	c2.WriteDirect(SFR_T2CON, 0x0D) // EXEN2 | TR2 | CP/RL2
	c2.TriggerT2EX()
	if c2.ReadDirect(SFR_RCAP2H) != 0xAA || c2.ReadDirect(SFR_RCAP2L) != 0xBB || c2.ReadDirect(SFR_T2CON)&t2conEXF2 == 0 {
		t.Fatalf("TriggerT2EX capture: RCAP2=%02X%02X T2CON=%02X", c2.ReadDirect(SFR_RCAP2H), c2.ReadDirect(SFR_RCAP2L), c2.ReadDirect(SFR_T2CON))
	}
	// EXEN2=1, CP/RL2=0 (Auto-reload): RCAP2 -> TH2:TL2 + EXF2.
	c2.WriteDirect(SFR_RCAP2H, 0x55)
	c2.WriteDirect(SFR_RCAP2L, 0x66)
	c2.WriteDirect(SFR_T2CON, 0x0C) // EXEN2 | TR2
	c2.TriggerT2EX()
	if c2.ReadDirect(SFR_TH2) != 0x55 || c2.ReadDirect(SFR_TL2) != 0x66 || c2.ReadDirect(SFR_T2CON)&t2conEXF2 == 0 {
		t.Fatalf("TriggerT2EX reload: TH2:TL2=%02X%02X T2CON=%02X", c2.ReadDirect(SFR_TH2), c2.ReadDirect(SFR_TL2), c2.ReadDirect(SFR_T2CON))
	}
	// Baud-rate generator mode (RCLK|TCLK): PulseT2 never sets TF2, TriggerT2EX sets EXF2 without reload/capture.
	c2.WriteDirect(SFR_RCAP2H, 0x99)
	c2.WriteDirect(SFR_RCAP2L, 0x88)
	c2.WriteDirect(SFR_TH2, 0xFF)
	c2.WriteDirect(SFR_TL2, 0xFF)
	c2.WriteDirect(SFR_T2CON, 0x3E) // RCLK | TCLK | EXEN2 | TR2 | C/T2
	c2.PulseT2()
	if c2.ReadDirect(SFR_TH2) != 0x99 || c2.ReadDirect(SFR_TL2) != 0x88 || c2.ReadDirect(SFR_T2CON)&t2conTF2 != 0 {
		t.Fatalf("PulseT2 baud-gen: TH2:TL2=%02X%02X T2CON=%02X", c2.ReadDirect(SFR_TH2), c2.ReadDirect(SFR_TL2), c2.ReadDirect(SFR_T2CON))
	}
	c2.WriteDirect(SFR_TH2, 0x11)
	c2.WriteDirect(SFR_TL2, 0x22)
	c2.TriggerT2EX()
	if c2.ReadDirect(SFR_TH2) != 0x11 || c2.ReadDirect(SFR_TL2) != 0x22 || c2.ReadDirect(SFR_T2CON)&t2conEXF2 == 0 {
		t.Fatalf("TriggerT2EX baud-gen: TH2:TL2=%02X%02X T2CON=%02X", c2.ReadDirect(SFR_TH2), c2.ReadDirect(SFR_TL2), c2.ReadDirect(SFR_T2CON))
	}
	// VecTimer2 vectors on EXF2 and does NOT auto-clear EXF2 or TF2 on ISR entry.
	c2.WriteDirect(SFR_IE, 0xA0) // EA + ET2
	c2.Step()                    // SJMP $ -> VecTimer2
	if c2.PC != VecTimer2 || c2.ReadDirect(SFR_T2CON)&t2conEXF2 == 0 {
		t.Fatalf("VecTimer2 EXF2: PC=0x%04X T2CON=0x%02X", c2.PC, c2.ReadDirect(SFR_T2CON))
	}
	c2.Step() // INC 0x35
	c2.Step() // RETI -> 0x0000
	c2.Step() // 1 instruction after RETI -> re-enters VecTimer2 because EXF2 is still set
	if c2.PC != VecTimer2 {
		t.Fatalf("VecTimer2 did not re-enter with EXF2 still set: PC=0x%04X", c2.PC)
	}
}

func TestAdvanceTimersSinglePassMatchesSingleCycleReference(t *testing.T) {
	type timerSeed struct {
		name               string
		tmod, tcon, t2con  byte
		tl0, th0, tl1, th1 byte
		tl2, th2           byte
		rcap2l, rcap2h     byte
		scon               byte
		serialRem          uint64
	}
	seeds := []timerSeed{
		{
			name: "t0_m0_t1_m0_t2_cap",
			tmod: 0x00, tcon: 0x50, t2con: 0x05,
			tl0: 0x1E, th0: 0xFF, tl1: 0x1D, th1: 0xFF,
			tl2: 0xFE, th2: 0xFF, rcap2l: 0x34, rcap2h: 0x12,
		},
		{
			name: "t0_m1_t1_m1_t2_reload",
			tmod: 0x11, tcon: 0x50, t2con: 0x04,
			tl0: 0xFE, th0: 0xFF, tl1: 0xFD, th1: 0xFF,
			tl2: 0xFE, th2: 0xFF, rcap2l: 0xFD, rcap2h: 0xFF,
		},
		{
			name: "t0_m2_t1_m2_t2_baud_serial_t2",
			tmod: 0x22, tcon: 0x50, t2con: 0x34,
			tl0: 0xFE, th0: 0xFD, tl1: 0xFE, th1: 0xFE,
			tl2: 0xFD, th2: 0xFF, rcap2l: 0xFD, rcap2h: 0xFF,
			scon: 0x50, serialRem: 4,
		},
		{
			name: "t0_m3_t1_m2_serial_t1",
			tmod: 0x23, tcon: 0x50, t2con: 0x00,
			tl0: 0xFE, th0: 0xFE, tl1: 0xFE, th1: 0xFD,
			scon: 0x50, serialRem: 5,
		},
		{
			name: "t0_m3_tr1_clear_t1_free_run",
			tmod: 0x13, tcon: 0x10, t2con: 0x04,
			tl0: 0xFE, th0: 0xFF, tl1: 0xFE, th1: 0xFF,
			tl2: 0xFC, th2: 0xFF, rcap2l: 0xFB, rcap2h: 0xFF,
			scon: 0x50, serialRem: 2,
		},
	}

	sfrWatch := []byte{
		SFR_TCON, SFR_TMOD, SFR_TL0, SFR_TH0, SFR_TL1, SFR_TH1,
		SFR_T2CON, SFR_TL2, SFR_TH2, SFR_RCAP2L, SFR_RCAP2H, SFR_SCON,
	}

	for _, seed := range seeds {
		for _, ckcon := range []byte{0x01, 0x09, 0x11, 0x21, 0x39} {
			for clk12 := range uint32(3) {
				for _, cycles := range []uint32{1, 2, 3, 4, 5, 9} {
					for _, serialRem := range []uint64{0, 1, 2, 4, 5, 8, 9} {
						ref := newRef8051(nil)
						ref.clk12 = clk12
						ref.sfr[SFR_CKCON-0x80] = ckcon
						ref.sfr[SFR_TMOD-0x80] = seed.tmod
						ref.sfr[SFR_TCON-0x80] = seed.tcon
						ref.sfr[SFR_T2CON-0x80] = seed.t2con
						ref.sfr[SFR_TL0-0x80] = seed.tl0
						ref.sfr[SFR_TH0-0x80] = seed.th0
						ref.sfr[SFR_TL1-0x80] = seed.tl1
						ref.sfr[SFR_TH1-0x80] = seed.th1
						ref.sfr[SFR_TL2-0x80] = seed.tl2
						ref.sfr[SFR_TH2-0x80] = seed.th2
						ref.sfr[SFR_RCAP2L-0x80] = seed.rcap2l
						ref.sfr[SFR_RCAP2H-0x80] = seed.rcap2h
						ref.sfr[SFR_SCON-0x80] = seed.scon
						if seed.serialRem > 0 || serialRem == 0 {
							ref.serial0TXRemaining = serialRem
						}

						gotCPU := newFlatCPU(nil)
						syncState(gotCPU, ref)
						gotEarly := gotCPU.advanceTimers(cycles, true)

						var wantEarly uint16
						for range cycles - 1 {
							wantEarly |= ref.advanceOneCycle(false)
						}
						ref.advanceOneCycle(false)

						if gotEarly != wantEarly {
							t.Fatalf("%s ckcon=0x%02X clk12=%d cyc=%d rem=%d: earlyFlags=0x%04X, want 0x%04X",
								seed.name, ckcon, clk12, cycles, serialRem, gotEarly, wantEarly)
						}
						if gotCPU.clk12 != ref.clk12 || gotCPU.serial0TXRemaining != ref.serial0TXRemaining {
							t.Fatalf("%s ckcon=0x%02X clk12=%d cyc=%d rem=%d: state clk12=%d/%d rem=%d/%d",
								seed.name, ckcon, clk12, cycles, serialRem,
								gotCPU.clk12, ref.clk12, gotCPU.serial0TXRemaining, ref.serial0TXRemaining)
						}
						for _, sfr := range sfrWatch {
							if gotCPU.RawSFR(sfr) != ref.sfr[sfr-0x80] {
								t.Fatalf("%s ckcon=0x%02X clk12=%d cyc=%d rem=%d SFR 0x%02X: got=0x%02X, want 0x%02X",
									seed.name, ckcon, clk12, cycles, serialRem, sfr, gotCPU.RawSFR(sfr), ref.sfr[sfr-0x80])
							}
						}
					}
				}
			}
		}
	}
}

func TestInterruptLatencyClk12PrescalerAndMasking(t *testing.T) {
	// 1. Verify 5-cycle interrupt latency under clk/12 (CKCON=0x01) across clk12 phases 0..2
	// for 2-cycle (MOV A, #0), 3-cycle (SJMP $+2), 4-cycle (LJMP), 5-cycle (MUL AB), and 9-cycle (MOVX stretch 7).
	instrs := []struct {
		name   string
		code   []byte
		cycles uint32
		ckcon  byte
	}{
		{name: "MOV_A_imm_2cyc", code: []byte{0x74, 0x00, 0x00}, cycles: 2},
		{name: "SJMP_3cyc", code: []byte{0x80, 0x00, 0x00}, cycles: 3},
		{name: "LJMP_4cyc", code: []byte{0x02, 0x00, 0x83, 0x00}, cycles: 4},
		{name: "MUL_AB_5cyc", code: []byte{0xA4, 0x00}, cycles: 5},
		{name: "MOVX_stretch7_9cyc", code: []byte{0xE0, 0x00}, cycles: 9, ckcon: 0x07},
	}

	for _, ins := range instrs {
		ckcon := ins.ckcon
		if ckcon == 0 {
			ckcon = ckconReset
		}
		for clk12 := range uint32(3) {
			cpu := newIRQTestCPU(ins.code...)
			cpu.clk12 = clk12
			cpu.SetRawSFR(SFR_CKCON, ckcon) // clk/12
			cpu.SetRawSFR(SFR_IE, 0x82)     // EA=1, ET0=1
			cpu.SetRawSFR(SFR_TMOD, 0x01)   // Timer 0 Mode 1
			cpu.SetRawSFR(SFR_TH0, 0xFF)
			cpu.SetRawSFR(SFR_TL0, 0xFF) // overflows on first clk/12 tick
			cpu.SetRawSFR(SFR_TCON, 0x10)

			ticksAfter := (clk12 + ins.cycles) / cyclesPerClk12
			cyclesToOverflow := cyclesPerClk12 - clk12
			dt := cpu.Step()

			var totalCycles uint32
			var wantCount uint16
			switch {
			case ticksAfter == 0:
				if dt != ins.cycles || cpu.PC == VecTimer0 || cpu.RawSFR(SFR_TCON)&(1<<5) != 0 {
					t.Fatalf("%s clk12=%d: unexpected overflow/vector dt=%d PC=0x%04X TCON=0x%02X",
						ins.name, clk12, dt, cpu.PC, cpu.RawSFR(SFR_TCON))
				}
				totalCycles = ins.cycles
				wantCount = 0xFFFF
			case cyclesToOverflow < ins.cycles:
				if dt != ins.cycles+vectorCycles || cpu.PC != VecTimer0 {
					t.Fatalf("%s clk12=%d: early clk/12 overflow dt=%d PC=0x%04X, want dt=%d PC=0x%04X",
						ins.name, clk12, dt, cpu.PC, ins.cycles+vectorCycles, VecTimer0)
				}
				totalCycles = ins.cycles + vectorCycles
				wantCount = uint16((clk12+totalCycles)/cyclesPerClk12 - 1)
			default: // overflow happened on the final cycle -> 1-cycle detect occurs on the next NOP
				if dt != ins.cycles || cpu.PC == VecTimer0 || cpu.RawSFR(SFR_TCON)&(1<<5) == 0 {
					t.Fatalf("%s clk12=%d: last-cycle overflow should defer vector: dt=%d PC=0x%04X TCON=0x%02X",
						ins.name, clk12, dt, cpu.PC, cpu.RawSFR(SFR_TCON))
				}
				dt2 := cpu.Step()
				if dt2 != 1+vectorCycles || cpu.PC != VecTimer0 {
					t.Fatalf("%s clk12=%d: follow-up NOP dt=%d PC=0x%04X, want dt=%d PC=0x%04X",
						ins.name, clk12, dt2, cpu.PC, 1+vectorCycles, VecTimer0)
				}
				totalCycles = ins.cycles + 1 + vectorCycles
				wantCount = uint16((clk12+totalCycles)/cyclesPerClk12 - 1)
			}
			wantClk12 := (clk12 + totalCycles) % cyclesPerClk12
			gotCount := (uint16(cpu.RawSFR(SFR_TH0)) << 8) | uint16(cpu.RawSFR(SFR_TL0))
			if cpu.clk12 != wantClk12 || gotCount != wantCount {
				t.Fatalf("%s clk12=%d: clk12=%d TH0:TL0=0x%04X, want clk12=%d TH0:TL0=0x%04X",
					ins.name, clk12, cpu.clk12, gotCount, wantClk12, wantCount)
			}
		}
	}

	// 2. Pending masked flag (SCON.TI=1, ES0=0) does not suppress or corrupt ET0 5-cycle latency.
	cpu := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles), NOP
	cpu.SetRawSFR(SFR_CKCON, ckconReset|ckconT0M)
	cpu.SetRawSFR(SFR_SCON, sconTI) // TI=1 while ES0=0
	cpu.SetRawSFR(SFR_IE, 0x82)     // EA=1, ET0=1, ES0=0
	cpu.SetRawSFR(SFR_TMOD, 0x01)
	cpu.SetRawSFR(SFR_TH0, 0xFF)
	cpu.SetRawSFR(SFR_TL0, 0xFC) // overflows on cycle 4 of MUL AB
	cpu.SetRawSFR(SFR_TCON, 0x10)
	if dt := cpu.Step(); dt != 5+vectorCycles || cpu.PC != VecTimer0 {
		t.Fatalf("masked TI=1 disrupted ET0 early vector: dt=%d PC=0x%04X, want dt=%d PC=0x%04X",
			dt, cpu.PC, 5+vectorCycles, VecTimer0)
	}

	// 3. Inside a low-priority ISR, a low-priority Timer 0 overflow is ignored while high-priority Timer 1 preempts.
	cpu = newIRQTestCPU(0xA4, 0xA4)
	cpu.irqActiveMask = irqPrioLow
	cpu.SetRawSFR(SFR_CKCON, ckconReset|ckconT0M|ckconT1M)
	cpu.SetRawSFR(SFR_IE, 0x8A)   // EA=1, ET1=1, ET0=1
	cpu.SetRawSFR(SFR_IP, 0x08)   // PT1=1 (high), PT0=0 (low)
	cpu.SetRawSFR(SFR_TMOD, 0x11) // T0 & T1 Mode 1
	cpu.SetRawSFR(SFR_TH0, 0xFF)
	cpu.SetRawSFR(SFR_TL0, 0xFE) // T0 overflows in 2 cycles (low prio)
	cpu.SetRawSFR(SFR_TH1, 0xFF)
	cpu.SetRawSFR(SFR_TL1, 0xF9) // T1 overflows in 7 cycles (cycle 2 of second MUL AB)
	cpu.SetRawSFR(SFR_TCON, 0x50)
	if dt := cpu.Step(); dt != 5 || cpu.PC != 0x81 || cpu.RawSFR(SFR_TCON)&(1<<5) == 0 {
		t.Fatalf("low-priority T0 preempted active low-priority ISR: dt=%d PC=0x%04X TCON=0x%02X",
			dt, cpu.PC, cpu.RawSFR(SFR_TCON))
	}
	if dt := cpu.Step(); dt != 5+vectorCycles || cpu.PC != VecTimer1 {
		t.Fatalf("high-priority T1 did not preempt active low-priority ISR: dt=%d PC=0x%04X, want dt=%d PC=0x%04X",
			dt, cpu.PC, 5+vectorCycles, VecTimer1)
	}

	// 4. PFI (EICON.5 EPFI) vectors even when EA=0.
	cpu = newIRQTestCPU(0x00, 0x00)
	cpu.SetRawSFR(SFR_IE, 0x00) // EA=0
	cpu.SetRawSFR(SFR_EICON, eiconReset|eiconEPFI)
	cpu.SetPFI(true)
	if dt := cpu.Step(); dt != 1+vectorCycles || cpu.PC != VecPFI {
		t.Fatalf("PFI with EA=0: dt=%d PC=0x%04X, want dt=%d PC=0x%04X", dt, cpu.PC, 1+vectorCycles, VecPFI)
	}

	t.Run("simultaneous_and_staggered_overflows", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			run  func(t *testing.T)
		}{
			{
				name: "t0_and_t1_simultaneous_clk12_equal_prio",
				run: func(t *testing.T) {
					c := newIRQTestCPU(0xA4, 0x00) // MUL AB (5 cycles); NOP
					c.SetRawSFR(SFR_CKCON, ckconReset)
					c.SetRawSFR(SFR_TMOD, 0x11)
					c.SetRawSFR(SFR_TH0, 0xFF)
					c.SetRawSFR(SFR_TL0, 0xFF)
					c.SetRawSFR(SFR_TH1, 0xFF)
					c.SetRawSFR(SFR_TL1, 0xFF)
					c.SetRawSFR(SFR_TCON, 0x50)
					c.SetRawSFR(SFR_IE, 0x8A)
					if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_TCON)&0xA0 != 0x80 {
						t.Fatalf("first vector: dt=%d PC=0x%04X TCON=0x%02X; want VecTimer0 with TF0=0 TF1=1", dt, c.PC, c.RawSFR(SFR_TCON))
					}
					c.Step() // INC 0x31
					c.Step() // RETI -> 0x81
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer1 || c.RawSFR(SFR_TCON)&0x80 != 0 {
						t.Fatalf("second vector: dt=%d PC=0x%04X TCON=0x%02X; want VecTimer1 with TF1=0", dt, c.PC, c.RawSFR(SFR_TCON))
					}
				},
			},
			{
				name: "t0_and_t1_simultaneous_clk12_high_t1_wins",
				run: func(t *testing.T) {
					c := newIRQTestCPU(0xA4, 0x00)
					c.SetRawSFR(SFR_CKCON, ckconReset)
					c.SetRawSFR(SFR_TMOD, 0x11)
					c.SetRawSFR(SFR_TH0, 0xFF)
					c.SetRawSFR(SFR_TL0, 0xFF)
					c.SetRawSFR(SFR_TH1, 0xFF)
					c.SetRawSFR(SFR_TL1, 0xFF)
					c.SetRawSFR(SFR_TCON, 0x50)
					c.SetRawSFR(SFR_IE, 0x8A)
					c.SetRawSFR(SFR_IP, 0x08) // PT1=1
					if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer1 || c.RawSFR(SFR_TCON)&0xA0 != 0x20 {
						t.Fatalf("first vector: dt=%d PC=0x%04X TCON=0x%02X; want VecTimer1 with TF1=0 TF0=1", dt, c.PC, c.RawSFR(SFR_TCON))
					}
					c.Step() // INC 0x33
					c.Step() // RETI -> 0x81
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_TCON)&0x20 != 0 {
						t.Fatalf("second vector: dt=%d PC=0x%04X TCON=0x%02X; want VecTimer0 with TF0=0", dt, c.PC, c.RawSFR(SFR_TCON))
					}
				},
			},
			{
				name: "staggered_early_t1_beats_final_t0_equal_prio",
				run: func(t *testing.T) {
					c := newIRQTestCPU(0xA4, 0x00)
					c.SetRawSFR(SFR_CKCON, ckconT0M|ckconT1M|0x01)
					c.SetRawSFR(SFR_TMOD, 0x11)
					c.SetRawSFR(SFR_TH1, 0xFF)
					c.SetRawSFR(SFR_TL1, 0xFE) // cycle 2 (early)
					c.SetRawSFR(SFR_TH0, 0xFF)
					c.SetRawSFR(SFR_TL0, 0xFB) // cycle 5 (final)
					c.SetRawSFR(SFR_TCON, 0x50)
					c.SetRawSFR(SFR_IE, 0x8A)
					if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer1 || c.RawSFR(SFR_TCON)&0xA0 != 0x20 {
						t.Fatalf("first vector: dt=%d PC=0x%04X TCON=0x%02X; want VecTimer1 with TF1=0 TF0=1", dt, c.PC, c.RawSFR(SFR_TCON))
					}
					c.Step() // INC 0x33
					c.Step() // RETI -> 0x81
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecTimer0 {
						t.Fatalf("second vector: dt=%d PC=0x%04X; want VecTimer0", dt, c.PC)
					}
				},
			},
			{
				name: "staggered_early_low_t1_then_final_high_t0_preempts_in_isr",
				run: func(t *testing.T) {
					c := newIRQTestCPU(0xA4, 0x00)
					c.SetRawSFR(SFR_CKCON, ckconT0M|ckconT1M|0x01)
					c.SetRawSFR(SFR_TMOD, 0x11)
					c.SetRawSFR(SFR_TH1, 0xFF)
					c.SetRawSFR(SFR_TL1, 0xFE) // cycle 2 (early, Low)
					c.SetRawSFR(SFR_TH0, 0xFF)
					c.SetRawSFR(SFR_TL0, 0xFB) // cycle 5 (final, High)
					c.SetRawSFR(SFR_TCON, 0x50)
					c.SetRawSFR(SFR_IE, 0x8A)
					c.SetRawSFR(SFR_IP, 0x02) // PT0=1
					if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer1 || c.irqActiveMask != irqPrioLow || c.RawSFR(SFR_TCON)&0x20 == 0 {
						t.Fatalf("first vector: dt=%d PC=0x%04X active=0x%02X TCON=0x%02X", dt, c.PC, c.irqActiveMask, c.RawSFR(SFR_TCON))
					}
					c.Step() // INC 0x33 inside VecTimer1 -> preempted by High ET0
					if c.PC != VecTimer0 || c.irqActiveMask != (irqPrioLow|irqPrioHigh) {
						t.Fatalf("expected High ET0 preemption: PC=0x%04X active=0x%02X", c.PC, c.irqActiveMask)
					}
				},
			},
			{
				name: "t0_and_uart0_t2_tx_simultaneous_and_staggered",
				run: func(t *testing.T) {
					// Simultaneous early on cycle 4 of MUL AB -> ET0 wins natural priority.
					c := newIRQTestCPU(0xA4, 0x00)
					c.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
					c.SetRawSFR(SFR_TMOD, 0x01)
					c.SetRawSFR(SFR_TH0, 0xFF)
					c.SetRawSFR(SFR_TL0, 0xFC) // cycle 4
					c.SetRawSFR(SFR_TCON, 0x10)
					c.SetRawSFR(SFR_SCON, 0x50)
					c.SetRawSFR(SFR_T2CON, 0x34)
					c.SetRawSFR(SFR_IE, 0x92) // EA | ES0 | ET0
					c.StartSerial0TX(4)       // cycle 4
					if dt := c.Step(); dt != 5+vectorCycles || c.PC != VecTimer0 || c.RawSFR(SFR_SCON)&sconTI == 0 {
						t.Fatalf("simultaneous: dt=%d PC=0x%04X SCON=0x%02X; want VecTimer0 with TI=1", dt, c.PC, c.RawSFR(SFR_SCON))
					}
					c.Step() // INC 0x31
					c.Step() // RETI -> 0x81
					if dt := c.Step(); dt != 1+vectorCycles || c.PC != VecSerial {
						t.Fatalf("after ET0 RETI+1: dt=%d PC=0x%04X; want VecSerial", dt, c.PC)
					}

					// Staggered: TX expires early on cycle 2, T0 overflows on final cycle 5 -> ES0 vectors first.
					cs := newIRQTestCPU(0xA4, 0x00)
					cs.SetRawSFR(SFR_CKCON, ckconT0M|0x01)
					cs.SetRawSFR(SFR_TMOD, 0x01)
					cs.SetRawSFR(SFR_TH0, 0xFF)
					cs.SetRawSFR(SFR_TL0, 0xFB) // cycle 5 (final)
					cs.SetRawSFR(SFR_TCON, 0x10)
					cs.SetRawSFR(SFR_SCON, 0x50)
					cs.SetRawSFR(SFR_T2CON, 0x34)
					cs.SetRawSFR(SFR_IE, 0x92)
					cs.StartSerial0TX(2) // cycle 2 (early)
					if dt := cs.Step(); dt != 5+vectorCycles || cs.PC != VecSerial || cs.RawSFR(SFR_SCON)&sconTI == 0 || cs.RawSFR(SFR_TCON)&0x20 == 0 {
						t.Fatalf("staggered: dt=%d PC=0x%04X SCON=0x%02X TCON=0x%02X; want VecSerial with TI=1 TF0=1",
							dt, cs.PC, cs.RawSFR(SFR_SCON), cs.RawSFR(SFR_TCON))
					}
				},
			},
		} {
			t.Run(tc.name, tc.run)
		}
	})
}

func TestCPUHaltAndReset(t *testing.T) {
	cpu := newIRQTestCPU(0x04, 0x04, 0x04) // INC A
	cpu.SetRawSFR(SFR_CKCON, ckconReset|ckconT0M)
	cpu.SetRawSFR(SFR_TMOD, 0x01)
	cpu.SetRawSFR(SFR_TL0, 0x10)
	cpu.SetRawSFR(SFR_TCON, 0x10) // TR0=1

	cpu.Step() // PC: 0x80 -> 0x81, A=1, TL0=0x11
	pcBeforeHalt := cpu.PC
	tl0BeforeHalt := cpu.RawSFR(SFR_TL0)

	cpu.Halt()
	if !cpu.Halted() || cpu.RawSFR(SFR_PCON)&pconStop != 0 {
		t.Fatalf("after Halt(): Halted=%v PCON=0x%02X", cpu.Halted(), cpu.RawSFR(SFR_PCON))
	}

	cyclesBefore := cpu.Cycles
	for range 5 {
		if dt := cpu.Step(); dt != 1 {
			t.Fatalf("halted Step() dt = %d, want 1", dt)
		}
	}
	if cpu.PC != pcBeforeHalt || cpu.A() != 1 || cpu.RawSFR(SFR_TL0) != tl0BeforeHalt {
		t.Fatalf("halted CPU advanced state: PC=0x%04X A=%d TL0=0x%02X", cpu.PC, cpu.A(), cpu.RawSFR(SFR_TL0))
	}
	if cpu.Cycles != cyclesBefore+5 {
		t.Fatalf("halted Cycles = %d, want %d", cpu.Cycles, cyclesBefore+5)
	}

	cpu.Reset()
	if cpu.Halted() || cpu.PC != VecReset {
		t.Fatalf("after Reset(): Halted=%v PC=0x%04X", cpu.Halted(), cpu.PC)
	}
}

func TestCPUXDATAHooks(t *testing.T) {
	code := []byte{
		0x90, 0x40, 0x00, // MOV DPTR, #0x4000
		0xE0,       // MOVX A, @DPTR (intercepted -> 0xAB)
		0x74, 0x55, // MOV A, #0x55
		0xF0,             // MOVX @DPTR, A (suppressed)
		0x90, 0x10, 0x00, // MOV DPTR, #0x1000
		0xE0,       // MOVX A, @DPTR (fallthrough -> 0x12)
		0x74, 0x34, // MOV A, #0x34
		0xF0,             // MOVX @DPTR, A (fallthrough write)
		0x75, 0x92, 0x40, // MOV MPAGE, #0x40
		0x78, 0x01, // MOV R0, #0x01
		0xE2,       // MOVX A, @R0 (intercepted at 0x4001 -> 0xCD)
		0x80, 0xFE, // SJMP $
	}
	cpu := NewCPU(func(pc uint16) byte {
		if int(pc) < len(code) {
			return code[pc]
		}
		return 0
	})
	cpu.XDATA[0x1000] = 0x12
	cpu.XDATA[0x4000] = 0x99
	cpu.XDATA[0x5000] = 0x77

	cpu.AddXDATAHooks(func(_ *CPU, addr uint16) (byte, bool) {
		switch addr {
		case 0x4000:
			return 0xAB, true
		case 0x4001:
			return 0xCD, true
		}
		return 0, false
	}, func(_ *CPU, addr uint16, _ byte) bool {
		return addr == 0x4000
	})
	var secondWrote5000 bool
	cpu.AddXDATAHooks(func(_ *CPU, addr uint16) (byte, bool) {
		switch addr {
		case 0x4000:
			return 0xEE, true // must not override first hook
		case 0x5000:
			return 0xEF, true
		}
		return 0, false
	}, func(_ *CPU, addr uint16, val byte) bool {
		if addr == 0x5000 && val == 0x42 {
			secondWrote5000 = true
			return true
		}
		return false
	})

	cpu.Step() // MOV DPTR, #0x4000
	cpu.Step() // MOVX A, @DPTR
	if cpu.A() != 0xAB {
		t.Fatalf("intercepted MOVX @DPTR = 0x%02X, want 0xAB", cpu.A())
	}
	cpu.Step() // MOV A, #0x55
	cpu.Step() // MOVX @DPTR, A (suppressed)
	if cpu.XDATA[0x4000] != 0x99 {
		t.Fatalf("suppressed write mutated XDATA[0x4000] to 0x%02X, want 0x99", cpu.XDATA[0x4000])
	}
	cpu.Step() // MOV DPTR, #0x1000
	cpu.Step() // MOVX A, @DPTR (fallthrough)
	if cpu.A() != 0x12 {
		t.Fatalf("fallthrough MOVX @DPTR = 0x%02X, want 0x12", cpu.A())
	}
	cpu.Step() // MOV A, #0x34
	cpu.Step() // MOVX @DPTR, A (fallthrough)
	if cpu.XDATA[0x1000] != 0x34 {
		t.Fatalf("fallthrough write XDATA[0x1000] = 0x%02X, want 0x34", cpu.XDATA[0x1000])
	}
	cpu.Step() // MOV MPAGE, #0x40
	cpu.Step() // MOV R0, #0x01
	cpu.Step() // MOVX A, @R0 (intercepted at 0x4001)
	if cpu.A() != 0xCD {
		t.Fatalf("intercepted MOVX @R0 = 0x%02X, want 0xCD", cpu.A())
	}
	if got := cpu.ReadX(0x5000); got != 0xEF {
		t.Fatalf("chained hook ReadX(0x5000) = 0x%02X, want 0xEF", got)
	}
	cpu.WriteX(0x5000, 0x42)
	if !secondWrote5000 || cpu.XDATA[0x5000] != 0x77 {
		t.Fatalf("chained hook WriteX(0x5000): called=%v backing=0x%02X", secondWrote5000, cpu.XDATA[0x5000])
	}
}

func TestCPUResetHooks(t *testing.T) {
	cpu := NewCPU(func(uint16) byte { return 0 })
	var sawPSBANK byte
	var calls int
	cpu.AddResetHook(func(c *CPU) {
		calls++
		sawPSBANK = c.RawSFR(SFR_PSBANK)
		c.SetRawSFR(0x97, 0x01)
	})
	cpu.AddResetHook(nil)
	cpu.SetRawSFR(SFR_PSBANK, 0x05)
	cpu.SetRawSFR(0x97, 0x00)
	cpu.Reset()
	if calls != 1 || sawPSBANK != 0x01 || cpu.RawSFR(0x97) != 0x01 {
		t.Fatalf("after Reset(): calls=%d sawPSBANK=0x%02X sfr97=0x%02X", calls, sawPSBANK, cpu.RawSFR(0x97))
	}
}

func TestResetPreservesPinsAndDefersInsideStep(t *testing.T) {
	t.Run("preserves_external_pins", func(t *testing.T) {
		cpu := newFlatCPU(nil)
		cpu.SetINT0Pin(false)
		cpu.SetINT1Pin(false)
		cpu.SetPFI(true)
		cpu.Reset()
		if !cpu.int0Low || !cpu.int1Low || !cpu.pfiPin {
			t.Fatalf("Reset cleared external pins: int0Low=%v int1Low=%v pfiPin=%v", cpu.int0Low, cpu.int1Low, cpu.pfiPin)
		}
		if got := cpu.ReadDirect(SFR_TCON); got&(tconIE0|tconIE1) != (tconIE0 | tconIE1) {
			t.Fatalf("Reset did not reflect held int0_n/int1_n in TCON: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_EICON); got&eiconPFI == 0 {
			t.Fatalf("Reset did not reflect held pfiPin in EICON: 0x%02X", got)
		}
		cpu.SetINT0Pin(true)
		cpu.SetINT1Pin(true)
		cpu.SetPFI(false)
	})

	t.Run("deferred_inside_step_opcodes", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code []byte
			prep func(*CPU)
		}{
			{"MOV_direct_imm", []byte{0x75, SFR_P2, 0x01}, nil},
			{"DJNZ_direct_rel", []byte{0xD5, SFR_P2, 0x10}, func(c *CPU) { c.SetRawSFR(SFR_P2, 0x02) }},
			{"JBC_bit_rel", []byte{0x10, 0xA0, 0x10}, func(c *CPU) { c.SetRawSFR(SFR_P2, 0x01) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rom := make([]byte, 0x40)
				copy(rom[0x10:], tc.code)
				copy(rom[VecTimer0:], []byte{0x05, 0x30, 0x32})
				c := newFlatCPU(rom)
				c.SetSFRHooks(SFR_P2, nil, func(cpu *CPU, _, _ byte) {
					cpu.Reset()
				})
				if tc.prep != nil {
					tc.prep(c)
				}
				c.clk12 = 2
				c.SetRawSFR(SFR_IE, 0x82)   // EA=1, ET0=1
				c.SetRawSFR(SFR_TCON, 0x20) // TF0=1 pending pre-reset
				c.SetRawSFR(SFR_SP, 0x40)
				c.PC = 0x10

				c.Step()
				if c.PC != VecReset || c.clk12 != 0 || c.irqActiveMask != 0 || c.SP() != 0x07 || c.IRAM[0x30] != 0 {
					t.Fatalf("after in-step Reset on %s: PC=0x%04X clk12=%d active=0x%02X SP=0x%02X [0x30]=%d",
						tc.name, c.PC, c.clk12, c.irqActiveMask, c.SP(), c.IRAM[0x30])
				}
			})
		}
	})
}

func TestLivenessPredicatesStoppedHaltedIdleNoWake(t *testing.T) {
	c := newFlatCPU(nil)
	if c.Halted() || c.Stopped() || c.IdleNoWake() {
		t.Fatalf("initial liveness: halted=%v stopped=%v idleNoWake=%v", c.Halted(), c.Stopped(), c.IdleNoWake())
	}

	// Idle with EA=0, EPFI=0 -> IdleNoWake is true.
	c.WriteDirect(SFR_PCON, pconIdle)
	if !c.IdleNoWake() || c.Stopped() || c.Halted() {
		t.Fatalf("idle with no wake: halted=%v stopped=%v idleNoWake=%v", c.Halted(), c.Stopped(), c.IdleNoWake())
	}

	// Idle with EA=1 but IE[6:0]=0 and EIE[4:0]=0 -> still IdleNoWake.
	c.WriteDirect(SFR_IE, 0x80)
	c.WriteDirect(SFR_EIE, 0x00)
	if !c.IdleNoWake() {
		t.Fatal("idle with EA=1 and no enabled sources should report IdleNoWake")
	}

	// Enabling any standard IRQ (e.g., EX1) clears IdleNoWake.
	c.WriteDirect(SFR_IE, 0x84)
	if c.IdleNoWake() {
		t.Fatal("idle with EX1 enabled should not report IdleNoWake")
	}

	// Enabling only an extended IRQ (e.g., EX2) clears IdleNoWake.
	c.WriteDirect(SFR_IE, 0x80)
	c.WriteDirect(SFR_EIE, 0x01)
	if c.IdleNoWake() {
		t.Fatal("idle with EX2 enabled should not report IdleNoWake")
	}

	// Inside a low-priority ISR, low-priority EX2 cannot wake Idle -> IdleNoWake is true.
	c.irqActiveMask = irqPrioLow
	if !c.IdleNoWake() {
		t.Fatal("idle inside low-prio ISR with only low-prio EX2 should report IdleNoWake")
	}
	// Promoting EX2 to high priority allows wakeup.
	c.WriteDirect(SFR_EIP, 0x01)
	if c.IdleNoWake() {
		t.Fatal("idle inside low-prio ISR with high-prio EX2 should not report IdleNoWake")
	}

	// Inside a high-priority ISR, only EPFI can wake Idle.
	c.irqActiveMask = irqPrioHigh
	if !c.IdleNoWake() {
		t.Fatal("idle inside high-prio ISR without EPFI should report IdleNoWake")
	}
	c.WriteDirect(SFR_EICON, eiconEPFI)
	if c.IdleNoWake() {
		t.Fatal("idle inside high-prio ISR with EPFI enabled should not report IdleNoWake")
	}

	// Inside PFI ISR, nothing can wake Idle even with EPFI=1.
	c.irqActiveMask = irqPrioHighest
	if !c.IdleNoWake() {
		t.Fatal("idle inside PFI ISR should report IdleNoWake")
	}

	// Mainline with EPFI=1 and EA=0 wakes on PFI.
	c.irqActiveMask = 0
	c.WriteDirect(SFR_IE, 0x00)
	c.WriteDirect(SFR_EIE, 0x00)
	if c.IdleNoWake() {
		t.Fatal("idle with EPFI=1 and EA=0 should not report IdleNoWake")
	}

	// Stop Mode and external Halt take precedence over Idle.
	c.WriteDirect(SFR_EICON, 0x00)
	c.WriteDirect(SFR_PCON, pconIdle|pconStop)
	if !c.Stopped() || c.IdleNoWake() || c.Halted() {
		t.Fatalf("stop+idle: halted=%v stopped=%v idleNoWake=%v", c.Halted(), c.Stopped(), c.IdleNoWake())
	}
	c.Reset()
	if c.Stopped() || c.IdleNoWake() || c.Halted() {
		t.Fatalf("after Reset: halted=%v stopped=%v idleNoWake=%v", c.Halted(), c.Stopped(), c.IdleNoWake())
	}
	c.WriteDirect(SFR_PCON, pconIdle)
	c.Halt()
	if !c.Halted() || c.Stopped() || c.IdleNoWake() {
		t.Fatalf("halt+idle: halted=%v stopped=%v idleNoWake=%v", c.Halted(), c.Stopped(), c.IdleNoWake())
	}
}

func TestStepResultFaultsAndIRQReporting(t *testing.T) {
	t.Run("fault_string", func(t *testing.T) {
		if got := StepFault(0).String(); got != "none" {
			t.Fatalf("StepFault(0).String() = %q, want none", got)
		}
		if got := (FaultReservedOpcode | FaultStrayRETI).String(); got != "reserved-opcode|stray-reti" {
			t.Fatalf("String() = %q, want reserved-opcode|stray-reti", got)
		}
	})

	t.Run("reserved_opcode_and_stray_reti", func(t *testing.T) {
		rom := make([]byte, 0x40)
		rom[0x10] = 0xA5 // reserved opcode
		rom[0x11] = 0x32 // RETI (with irqActiveMask == 0 -> stray)
		rom[0x12] = 0x32 // RETI (with irqActiveMask != 0 -> valid)
		c := newFlatCPU(rom)
		c.PC = 0x10
		res := c.StepWithResult()
		if !res.Executed || res.Opcode != 0xA5 || res.Faults != FaultReservedOpcode || res.PC != 0x10 {
			t.Fatalf("reserved opcode StepResult = %+v", res)
		}
		c.SetSP(0x20)
		c.IRAM[0x1F], c.IRAM[0x20] = 0x12, 0x00
		res = c.StepWithResult()
		if res.Faults != FaultStrayRETI || res.Opcode != 0x32 {
			t.Fatalf("stray RETI StepResult = %+v", res)
		}
		c.irqActiveMask = irqPrioLow
		res = c.StepWithResult()
		if res.Faults != 0 {
			t.Fatalf("valid RETI unexpected fault: %+v", res)
		}
	})

	t.Run("sp_overflow_underflow_and_active_bank_collision", func(t *testing.T) {
		rom := make([]byte, 0x40)
		rom[0x10], rom[0x11] = 0xC0, SFR_ACC // PUSH ACC
		rom[0x12], rom[0x13] = 0xD0, SFR_ACC // POP ACC
		rom[0x14], rom[0x15], rom[0x16] = 0x12, 0x00, 0x20
		rom[0x20] = 0x22 // RET
		rom[0x21] = 0x00 // NOP (IRQ entry test)
		c := newFlatCPU(rom)

		// Keil C51 puts stack at 0x08+ while Bank 0 is active -> must NOT fault.
		c.SetSP(0x07)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != 0 {
			t.Fatalf("Keil Bank-0 SP=0x07->0x08 push falsely faulted: %+v", res)
		}

		// Active Bank 1 (0x08..0x0F): pushing into 0x08 must fault.
		c.SetRawSFR(SFR_PSW, PSW_RS0)
		c.SetSP(0x07)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != FaultSPBankCollision {
			t.Fatalf("Bank-1 collision push = %+v, want FaultSPBankCollision", res)
		}

		// Active Bank 3 (0x18..0x1F): pushing into 0x1F must fault.
		c.SetRawSFR(SFR_PSW, PSW_RS1|PSW_RS0)
		c.SetSP(0x1E)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != FaultSPBankCollision {
			t.Fatalf("Bank-3 collision push = %+v, want FaultSPBankCollision", res)
		}

		// PUSH overflow 0xFF -> 0x00 with Bank 0 active triggers both FaultSPOverflow and FaultSPBankCollision.
		c.SetRawSFR(SFR_PSW, 0x00)
		c.SetSP(0xFF)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != (FaultSPOverflow | FaultSPBankCollision) {
			t.Fatalf("SP overflow push = %+v, want sp-overflow|sp-bank-collision", res)
		}

		// POP underflow 0x00 -> 0xFF.
		c.SetSP(0x00)
		c.PC = 0x12
		if res := c.StepWithResult(); res.Faults != FaultSPUnderflow {
			t.Fatalf("SP underflow pop = %+v, want FaultSPUnderflow", res)
		}

		// LCALL overflow 0xFF -> 0x00 -> 0x01.
		c.SetSP(0xFF)
		c.PC = 0x14
		if res := c.StepWithResult(); res.Faults != (FaultSPOverflow | FaultSPBankCollision) {
			t.Fatalf("LCALL SP overflow = %+v", res)
		}

		// RET underflow 0x01 -> 0x00 -> 0xFF.
		c.SetSP(0x01)
		c.PC = 0x20
		if res := c.StepWithResult(); res.Faults != FaultSPUnderflow {
			t.Fatalf("RET SP underflow = %+v", res)
		}

		// dispatchISR overflow 0xFF -> 0x00 -> 0x01 and IRQ vector reporting.
		c.SetSP(0xFF)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, tconTF0)
		c.PC = 0x21
		res := c.StepWithResult()
		if !res.IRQTaken || res.IRQVector != VecTimer0 || res.Faults&(FaultSPOverflow|FaultSPBankCollision) != (FaultSPOverflow|FaultSPBankCollision) {
			t.Fatalf("dispatchISR overflow/IRQ = %+v", res)
		}
	})

	t.Run("unmapped_fetch_provenance_not_opcode_ff", func(t *testing.T) {
		rom := make([]byte, 0x5000)
		rom[0x10] = 0xFF // MOV R7, A (valid opcode byte 0xFF!)
		rom[0x4000] = 0x00
		c := newFlatCPU(rom)
		c.SetRawSFR(SFR_PSBANK, 1)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != 0 || res.Opcode != 0xFF {
			t.Fatalf("valid MOV R7, A (0xFF) faulted: %+v", res)
		}

		// Default provenance check rejects pc >= 0x4000 && PSBANK == 0.
		c.SetRawSFR(SFR_PSBANK, 0)
		c.PC = 0x4000
		if res := c.StepWithResult(); res.Faults != FaultUnmappedFetch {
			t.Fatalf("PSBANK==0 fetch = %+v, want FaultUnmappedFetch", res)
		}

		// Custom CodeFetchValid callback overrides default check.
		c.CodeFetchValid = func(pc uint16, bank byte) bool {
			return pc == 0x10 && bank == 1
		}
		c.SetRawSFR(SFR_PSBANK, 2)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != FaultUnmappedFetch {
			t.Fatalf("custom CodeFetchValid reject = %+v, want FaultUnmappedFetch", res)
		}
		c.SetRawSFR(SFR_PSBANK, 1)
		c.PC = 0x10
		if res := c.StepWithResult(); res.Faults != 0 {
			t.Fatalf("custom CodeFetchValid allow = %+v, want no fault", res)
		}
	})

	t.Run("idle_wakeup_irq_hook_filtering_and_deferred_reset", func(t *testing.T) {
		rom := make([]byte, 0x40)
		rom[0x10] = 0xA5                                     // reserved opcode
		rom[0x11] = 0x00                                     // NOP
		rom[0x12], rom[0x13], rom[0x14] = 0x75, SFR_P2, 0x01 // MOV P2, #1 -> triggers Reset()
		rom[0x15] = 0x00
		rom[VecTimer0] = 0x32
		c := newFlatCPU(rom)
		c.SetSFRHooks(SFR_P2, nil, func(cpu *CPU, _, _ byte) {
			cpu.ReportFault(FaultBankStackRange)
			cpu.Reset()
		})

		// Idle wakeup reports Executed=false, IRQTaken=true, IRQVector=VecTimer0.
		c.SetRawSFR(SFR_PCON, pconIdle)
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, tconTF0)
		c.PC = 0x11
		res := c.StepWithResult()
		if res.Executed || !res.IRQTaken || res.IRQVector != VecTimer0 || res.Faults != 0 {
			t.Fatalf("idle wakeup StepResult = %+v", res)
		}

		// StepNotifyFaults filters out clean steps.
		var got []StepResult
		c.Reset()
		c.SetStepHook(StepNotifyFaults, func(r StepResult) { got = append(got, r) })
		c.PC = 0x11
		c.Step() // clean NOP -> filtered
		c.PC = 0x10
		c.Step() // 0xA5 -> reported
		if len(got) != 1 || got[0].Faults != FaultReservedOpcode {
			t.Fatalf("StepNotifyFaults got %+v", got)
		}

		// Deferred Reset() inside Step() preserves the faulting step's StepResult and hook.
		got = got[:0]
		c.PC = 0x12
		c.Step()
		if c.PC != VecReset || len(got) != 1 || got[0].Faults != FaultBankStackRange || got[0].PC != 0x12 {
			t.Fatalf("deferred reset StepResult: PC=0x%04X got=%+v", c.PC, got)
		}

		// StepNotifyIRQ reports only IRQ entries.
		got = got[:0]
		c.SetStepHook(StepNotifyIRQ, func(r StepResult) { got = append(got, r) })
		c.PC = 0x10
		c.Step() // fault only -> filtered
		c.SetRawSFR(SFR_IE, 0x82)
		c.SetRawSFR(SFR_TCON, tconTF0)
		c.PC = 0x11
		c.Step() // IRQ taken -> reported
		if len(got) != 1 || !got[0].IRQTaken || got[0].IRQVector != VecTimer0 {
			t.Fatalf("StepNotifyIRQ got %+v", got)
		}

		// StepNotifyAll reports every step; nil disables.
		got = got[:0]
		c.SetStepHook(StepNotifyAll, func(r StepResult) { got = append(got, r) })
		c.PC = 0x11
		c.Step()
		if len(got) != 1 || !got[0].Executed || got[0].Opcode != 0x00 {
			t.Fatalf("StepNotifyAll got %+v", got)
		}
		got = got[:0]
		c.SetStepHook(StepNotifyAll, nil)
		c.PC = 0x10
		c.Step()
		if len(got) != 0 || c.trackStep {
			t.Fatalf("SetStepHook(nil) did not disable tracking: got=%+v track=%v", got, c.trackStep)
		}
	})
}
