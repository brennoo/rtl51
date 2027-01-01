package mcs51

import (
	"math/bits"
	"testing"
)

// newMutableROMCPU returns a CPU backed by a mutable 64 KB ROM buffer for fast reuse in exhaustive tests.
func newMutableROMCPU() (*CPU, *[65536]byte) {
	rom := new([65536]byte)
	cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
	return cpu, rom
}

func expectedParity(a byte) byte {
	if bits.OnesCount8(a)&1 == 1 {
		return PSW_P
	}
	return 0
}

func TestExhaustiveArithmeticFlags(t *testing.T) {
	cpu, rom := newMutableROMCPU()
	const preserveMask = PSW_F0 | PSW_RS1 | PSW_RS0 | PSW_F1
	const preserveVal = PSW_F0 | PSW_RS0 | PSW_F1 // odd-looking mix of non-ALU PSW bits

	t.Run("ADD_AllPairs", func(t *testing.T) {
		rom[0] = 0x24 // ADD A, #imm
		for _, cyIn := range []byte{0, PSW_CY} {
			for a := range 256 {
				for src := range 256 {
					cpu.PC = 0
					rom[1] = byte(src)
					cpu.SetRawSFR(SFR_ACC, byte(a))
					cpu.SetRawSFR(SFR_PSW, preserveVal|cyIn)
					cpu.Step()

					c3 := (a&0x0F)+(src&0x0F) > 0x0F
					c6 := (a&0x7F)+(src&0x7F) > 0x7F
					c7 := a+src > 0xFF
					wantA := byte(a + src)
					wantOV := c6 != c7
					sSum := int(int8(a)) + int(int8(src))
					if wantOV != (sSum < -128 || sSum > 127) {
						t.Fatalf("reference OV mismatch for %d+%d", a, src)
					}
					wantPSW := preserveVal | expectedParity(wantA)
					if c7 {
						wantPSW |= PSW_CY
					}
					if c3 {
						wantPSW |= PSW_AC
					}
					if wantOV {
						wantPSW |= PSW_OV
					}
					if cpu.A() != wantA || cpu.PSW() != wantPSW {
						t.Fatalf("ADD cyIn=%d a=0x%02X src=0x%02X: got A=0x%02X PSW=0x%02X, want A=0x%02X PSW=0x%02X",
							cyIn>>7, a, src, cpu.A(), cpu.PSW(), wantA, wantPSW)
					}
				}
			}
		}

		// Addressing modes & ADD A, ACC (0x25 0xE0)
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, 0x45)
		cpu.SetRawSFR(SFR_PSW, PSW_CY)
		rom[0], rom[1] = 0x25, SFR_ACC
		cpu.Step()
		if cpu.A() != 0x8A || cpu.CY() || !cpu.OV() || cpu.AC() {
			t.Fatalf("ADD A, ACC: got A=0x%02X PSW=0x%02X", cpu.A(), cpu.PSW())
		}
		cpu.IRAM[0x40] = 0x11
		cpu.IRAM[0x80] = 0x22
		cpu.SetR(0, 0x80)
		cpu.SetR(1, 0x40)
		cpu.SetR(7, 0x33)
		for _, tc := range []struct {
			op   []byte
			want byte
		}{
			{[]byte{0x25, 0x40}, 0x8A + 0x11},
			{[]byte{0x26}, 0x8A + 0x11 + 0x22},
			{[]byte{0x27}, 0x8A + 0x11 + 0x22 + 0x11},
			{[]byte{0x2F}, 0x01}, // (0x8A + 0x11 + 0x22 + 0x11 + 0x33) & 0xFF = 0x101 & 0xFF = 0x01
		} {
			cpu.PC = 0
			copy(rom[0:], tc.op)
			cpu.Step()
			if cpu.A() != tc.want {
				t.Fatalf("ADD op=0x%02X: A=0x%02X, want 0x%02X", tc.op[0], cpu.A(), tc.want)
			}
		}
	})

	t.Run("ADDC_AllTriples", func(t *testing.T) {
		rom[0] = 0x34 // ADDC A, #imm
		for cyIn := range 2 {
			var cyFlag byte
			if cyIn == 1 {
				cyFlag = PSW_CY
			}
			for a := range 256 {
				for src := range 256 {
					cpu.PC = 0
					rom[1] = byte(src)
					cpu.SetRawSFR(SFR_ACC, byte(a))
					cpu.SetRawSFR(SFR_PSW, preserveVal|cyFlag)
					cpu.Step()

					c3 := (a&0x0F)+(src&0x0F)+cyIn > 0x0F
					c6 := (a&0x7F)+(src&0x7F)+cyIn > 0x7F
					c7 := a+src+cyIn > 0xFF
					wantA := byte(a + src + cyIn)
					wantOV := c6 != c7
					sSum := int(int8(a)) + int(int8(src)) + cyIn
					if wantOV != (sSum < -128 || sSum > 127) {
						t.Fatalf("reference OV mismatch for %d+%d+%d", a, src, cyIn)
					}
					wantPSW := preserveVal | expectedParity(wantA)
					if c7 {
						wantPSW |= PSW_CY
					}
					if c3 {
						wantPSW |= PSW_AC
					}
					if wantOV {
						wantPSW |= PSW_OV
					}
					if cpu.A() != wantA || cpu.PSW() != wantPSW {
						t.Fatalf("ADDC cyIn=%d a=0x%02X src=0x%02X: got A=0x%02X PSW=0x%02X, want A=0x%02X PSW=0x%02X",
							cyIn, a, src, cpu.A(), cpu.PSW(), wantA, wantPSW)
					}
				}
			}
		}

		// ADDC addressing modes + self ADDC A, ACC
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, 0x7F)
		cpu.SetRawSFR(SFR_PSW, PSW_CY)
		rom[0], rom[1] = 0x35, SFR_ACC
		cpu.Step()
		if cpu.A() != 0xFF || cpu.CY() || !cpu.AC() || !cpu.OV() {
			t.Fatalf("ADDC A, ACC: got A=0x%02X PSW=0x%02X", cpu.A(), cpu.PSW())
		}
		cpu.IRAM[0x40] = 0x01
		cpu.IRAM[0x90] = 0x02
		cpu.SetR(0, 0x90)
		cpu.SetR(1, 0x40)
		cpu.SetR(5, 0x04)
		for _, tc := range []struct {
			op   []byte
			want byte
		}{
			{[]byte{0x35, 0x40}, 0x00},
			{[]byte{0x36}, 0x03},
			{[]byte{0x37}, 0x04},
			{[]byte{0x3D}, 0x08},
		} {
			cpu.PC = 0
			copy(rom[0:], tc.op)
			cpu.Step()
			if cpu.A() != tc.want {
				t.Fatalf("ADDC op=0x%02X: A=0x%02X, want 0x%02X", tc.op[0], cpu.A(), tc.want)
			}
		}
	})

	t.Run("SUBB_AllTriples", func(t *testing.T) {
		rom[0] = 0x94 // SUBB A, #imm
		for cyIn := range 2 {
			var cyFlag byte
			if cyIn == 1 {
				cyFlag = PSW_CY
			}
			for a := range 256 {
				for src := range 256 {
					cpu.PC = 0
					rom[1] = byte(src)
					cpu.SetRawSFR(SFR_ACC, byte(a))
					cpu.SetRawSFR(SFR_PSW, preserveVal|cyFlag)
					cpu.Step()

					b3 := (a & 0x0F) < (src&0x0F)+cyIn
					b6 := (a & 0x7F) < (src&0x7F)+cyIn
					b7 := a < src+cyIn
					wantA := byte(a - src - cyIn)
					wantOV := b6 != b7
					sDiff := int(int8(a)) - int(int8(src)) - cyIn
					if wantOV != (sDiff < -128 || sDiff > 127) {
						t.Fatalf("reference OV mismatch for %d-%d-%d", a, src, cyIn)
					}
					wantPSW := preserveVal | expectedParity(wantA)
					if b7 {
						wantPSW |= PSW_CY
					}
					if b3 {
						wantPSW |= PSW_AC
					}
					if wantOV {
						wantPSW |= PSW_OV
					}
					if cpu.A() != wantA || cpu.PSW() != wantPSW {
						t.Fatalf("SUBB cyIn=%d a=0x%02X src=0x%02X: got A=0x%02X PSW=0x%02X, want A=0x%02X PSW=0x%02X",
							cyIn, a, src, cpu.A(), cpu.PSW(), wantA, wantPSW)
					}
				}
			}
		}

		// SUBB A, ACC (0x95 0xE0) and SUBB A, PSW (0x95 0xD0)
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, 0x55)
		cpu.SetRawSFR(SFR_PSW, PSW_CY)
		rom[0], rom[1] = 0x95, SFR_ACC
		cpu.Step()
		if cpu.A() != 0xFF || !cpu.CY() || !cpu.AC() || cpu.OV() {
			t.Fatalf("SUBB A, ACC with CY=1: got A=0x%02X PSW=0x%02X", cpu.A(), cpu.PSW())
		}
		// SUBB A, PSW must observe updated parity bit in PSW before subtracting.
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, 0x01) // odd parity -> P=1 so PSW reads as 0x01
		cpu.SetRawSFR(SFR_PSW, 0x00) // stale P=0
		rom[0], rom[1] = 0x95, SFR_PSW
		cpu.Step()
		if cpu.A() != 0x00 || cpu.CY() || cpu.AC() || cpu.OV() {
			t.Fatalf("SUBB A, PSW (stale P): got A=0x%02X PSW=0x%02X, want A=0x00", cpu.A(), cpu.PSW())
		}
	})

	t.Run("MUL_AB_AllPairs", func(t *testing.T) {
		rom[0] = 0xA4 // MUL AB
		const keep = preserveVal | PSW_AC
		for a := range 256 {
			for b := range 256 {
				cpu.PC = 0
				cpu.SetRawSFR(SFR_ACC, byte(a))
				cpu.SetRawSFR(SFR_B, byte(b))
				cpu.SetRawSFR(SFR_PSW, keep|PSW_CY|PSW_OV)
				cpu.Step()

				prod := a * b
				wantA := byte(prod)
				wantB := byte(prod >> 8)
				wantPSW := keep | expectedParity(wantA)
				if prod > 0xFF {
					wantPSW |= PSW_OV
				}
				if cpu.A() != wantA || cpu.B() != wantB || cpu.PSW() != wantPSW {
					t.Fatalf("MUL %d*%d: got A=0x%02X B=0x%02X PSW=0x%02X, want A=0x%02X B=0x%02X PSW=0x%02X",
						a, b, cpu.A(), cpu.B(), cpu.PSW(), wantA, wantB, wantPSW)
				}
			}
		}
	})

	t.Run("DIV_AB_AllPairs", func(t *testing.T) {
		rom[0] = 0x84 // DIV AB
		const keep = preserveVal | PSW_AC
		for a := range 256 {
			for b := range 256 {
				cpu.PC = 0
				cpu.SetRawSFR(SFR_ACC, byte(a))
				cpu.SetRawSFR(SFR_B, byte(b))
				cpu.SetRawSFR(SFR_PSW, keep|PSW_CY)
				cpu.Step()

				if b == 0 {
					wantPSW := keep | PSW_OV | expectedParity(byte(a))
					if cpu.PSW() != wantPSW {
						t.Fatalf("DIV %d/0: got PSW=0x%02X, want 0x%02X", a, cpu.PSW(), wantPSW)
					}
					continue
				}
				wantA := byte(a / b)
				wantB := byte(a % b)
				wantPSW := keep | expectedParity(wantA)
				if cpu.A() != wantA || cpu.B() != wantB || cpu.PSW() != wantPSW {
					t.Fatalf("DIV %d/%d: got A=0x%02X B=0x%02X PSW=0x%02X, want A=0x%02X B=0x%02X PSW=0x%02X",
						a, b, cpu.A(), cpu.B(), cpu.PSW(), wantA, wantB, wantPSW)
				}
			}
		}
	})

	t.Run("CJNE_AllPairs", func(t *testing.T) {
		rom[0], rom[2] = 0xB4, 0x05 // CJNE A, #imm, +5
		for a := range 256 {
			for b := range 256 {
				cpu.PC = 0
				rom[1] = byte(b)
				cpu.SetRawSFR(SFR_ACC, byte(a))
				cpu.SetRawSFR(SFR_PSW, preserveVal|PSW_AC|PSW_OV)
				cpu.Step()

				wantPC := uint16(3)
				if a != b {
					wantPC = 8
				}
				wantPSW := preserveVal | PSW_AC | PSW_OV | expectedParity(byte(a))
				if a < b {
					wantPSW |= PSW_CY
				}
				if cpu.PC != wantPC || cpu.A() != byte(a) || cpu.PSW() != wantPSW {
					t.Fatalf("CJNE 0x%02X, 0x%02X: got PC=%d A=0x%02X PSW=0x%02X, want PC=%d A=0x%02X PSW=0x%02X",
						a, b, cpu.PC, cpu.A(), cpu.PSW(), wantPC, byte(a), wantPSW)
				}
			}
		}

		// Spot-check CJNE direct, @Ri, Rn variants
		cpu.IRAM[0x40] = 0x20
		cpu.IRAM[0x88] = 0x30
		cpu.SetR(0, 0x88)
		cpu.SetR(3, 0x40)
		for _, tc := range []struct {
			code   []byte
			a      byte
			wantPC uint16
			wantCY bool
		}{
			{[]byte{0xB5, 0x40, 0x04}, 0x10, 7, true},
			{[]byte{0xB5, 0x40, 0x04}, 0x20, 3, false},
			{[]byte{0xB6, 0x30, 0x04}, 0x00, 3, false},
			{[]byte{0xB6, 0x31, 0x04}, 0x00, 7, true},
			{[]byte{0xBB, 0x3F, 0x04}, 0x00, 7, false},
		} {
			cpu.PC = 0
			copy(rom[0:], tc.code)
			cpu.SetRawSFR(SFR_ACC, tc.a)
			cpu.Step()
			if cpu.PC != tc.wantPC || cpu.CY() != tc.wantCY {
				t.Fatalf("CJNE op=0x%02X: got PC=%d CY=%v, want PC=%d CY=%v", tc.code[0], cpu.PC, cpu.CY(), tc.wantPC, tc.wantCY)
			}
		}
	})
}

func TestExhaustiveDAA(t *testing.T) {
	cpu, rom := newMutableROMCPU()
	rom[0] = 0xD4 // DA A
	const keep = PSW_F0 | PSW_RS1 | PSW_RS0 | PSW_F1 | PSW_OV

	// 1. All 256 * 2 (AC) * 2 (CY) = 1,024 triples against the Intel MCS-51 / DW8051 2-step rule.
	for acIn := range 2 {
		for cyIn := range 2 {
			for aIn := range 256 {
				pswIn := keep
				if acIn == 1 {
					pswIn |= PSW_AC
				}
				if cyIn == 1 {
					pswIn |= PSW_CY
				}
				cpu.PC = 0
				cpu.SetRawSFR(SFR_ACC, byte(aIn))
				cpu.SetRawSFR(SFR_PSW, pswIn)
				cpu.Step()

				// Independent textbook 2-step DA A algorithm.
				tmp := uint16(aIn)
				wantCY := cyIn == 1
				if (tmp&0x0F) > 9 || acIn == 1 {
					tmp += 0x06
					if tmp > 0xFF {
						wantCY = true
					}
				}
				if (byte(tmp)&0xF0) > 0x90 || wantCY {
					tmp += 0x60
					if tmp > 0xFF {
						wantCY = true
					}
				}
				wantA := byte(tmp)
				wantPSW := keep | expectedParity(wantA)
				if acIn == 1 {
					wantPSW |= PSW_AC
				}
				if wantCY {
					wantPSW |= PSW_CY
				}
				if cpu.A() != wantA || cpu.PSW() != wantPSW {
					t.Fatalf("DA A a=0x%02X ac=%d cy=%d: got A=0x%02X PSW=0x%02X, want A=0x%02X PSW=0x%02X",
						aIn, acIn, cyIn, cpu.A(), cpu.PSW(), wantA, wantPSW)
				}
			}
		}
	}

	// Verify specific edge cases explicitly:
	// - 0xFA..0xFF with CY=0, AC=0: step-1 carry sets CY -> step-2 adds 0x60.
	for a := 0xFA; a <= 0xFF; a++ {
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, byte(a))
		cpu.SetRawSFR(SFR_PSW, 0)
		cpu.Step()
		if cpu.A() != byte(a+0x66) || !cpu.CY() {
			t.Fatalf("DA A 0x%02X: got A=0x%02X CY=%v, want A=0x%02X CY=true", a, cpu.A(), cpu.CY(), byte(a+0x66))
		}
	}
	// - 0x90..0x99 with AC=1, CY=0: must NOT add 0x60 (upper nibble stays 0x9, CY stays 0).
	for a := 0x90; a <= 0x99; a++ {
		cpu.PC = 0
		cpu.SetRawSFR(SFR_ACC, byte(a))
		cpu.SetRawSFR(SFR_PSW, PSW_AC)
		cpu.Step()
		if cpu.A() != byte(a+0x06) || cpu.CY() {
			t.Fatalf("DA A 0x%02X (AC=1): got A=0x%02X CY=%v, want A=0x%02X CY=false", a, cpu.A(), cpu.CY(), byte(a+0x06))
		}
	}

	// 2. All 100 * 100 * 2 = 20,000 packed BCD (x + y + c) sequences via ADDC + DA A.
	rom[0] = 0x34 // ADDC A, #imm
	rom[2] = 0xD4 // DA A
	for c := range 2 {
		var cyFlag byte
		if c == 1 {
			cyFlag = PSW_CY
		}
		for x := range 100 {
			bx := byte(((x / 10) << 4) | (x % 10))
			for y := range 100 {
				by := byte(((y / 10) << 4) | (y % 10))
				cpu.PC = 0
				rom[1] = by
				cpu.SetRawSFR(SFR_ACC, bx)
				cpu.SetRawSFR(SFR_PSW, cyFlag)
				cpu.Step() // ADDC
				cpu.Step() // DA A

				sum := x + y + c
				wantCY := sum >= 100
				rem := sum % 100
				wantBCD := byte(((rem / 10) << 4) | (rem % 10))
				if cpu.A() != wantBCD || cpu.CY() != wantCY || (cpu.PSW()&PSW_P) != expectedParity(wantBCD) {
					t.Fatalf("BCD %02d+%02d+%d: got A=0x%02X CY=%v, want A=0x%02X CY=%v",
						x, y, c, cpu.A(), cpu.CY(), wantBCD, wantCY)
				}
			}
		}
	}
}

func TestParityAfterEveryAccumulatorModification(t *testing.T) {
	checkAllParityObservers := func(t *testing.T, label string, cpu *CPU, rom *[65536]byte, wantA byte) {
		t.Helper()
		wantP := expectedParity(wantA) != 0
		if cpu.A() != wantA {
			t.Fatalf("%s: A=0x%02X, want 0x%02X", label, cpu.A(), wantA)
		}
		if ((cpu.PSW() & PSW_P) != 0) != wantP {
			t.Fatalf("%s: cpu.PSW() P mismatch for A=0x%02X (PSW=0x%02X)", label, wantA, cpu.PSW())
		}
		if ((cpu.ReadDirect(SFR_PSW) & PSW_P) != 0) != wantP {
			t.Fatalf("%s: ReadDirect(PSW) P mismatch for A=0x%02X", label, wantA)
		}
		if cpu.ReadBit(0xD0) != wantP {
			t.Fatalf("%s: ReadBit(0xD0) = %v, want %v (A=0x%02X)", label, cpu.ReadBit(0xD0), wantP, wantA)
		}

		// PUSH PSW
		savedSP := cpu.SP()
		savedPC := cpu.PC
		rom[0x7000], rom[0x7001] = 0xC0, SFR_PSW
		cpu.PC = 0x7000
		cpu.Step()
		pushed := cpu.IRAM[savedSP+1]
		cpu.SetSP(savedSP)
		if ((pushed & PSW_P) != 0) != wantP {
			t.Fatalf("%s: PUSH PSW wrote 0x%02X, P want %v", label, pushed, wantP)
		}

		// MOV C, 0xD0
		savedCY := cpu.CY()
		rom[0x7002], rom[0x7003] = 0xA2, 0xD0
		cpu.PC = 0x7002
		cpu.Step()
		if cpu.CY() != wantP {
			t.Fatalf("%s: MOV C, 0xD0 gave CY=%v, want %v", label, cpu.CY(), wantP)
		}
		cpu.SetCY(savedCY)

		// JB 0xD0, +2
		rom[0x7004], rom[0x7005], rom[0x7006] = 0x20, 0xD0, 0x02
		cpu.PC = 0x7004
		cpu.Step()
		wantJBPC := uint16(0x7007)
		if wantP {
			wantJBPC = 0x7009
		}
		if cpu.PC != wantJBPC {
			t.Fatalf("%s: JB 0xD0 PC=0x%04X, want 0x%04X", label, cpu.PC, wantJBPC)
		}

		// JNB 0xD0, +2
		rom[0x700A], rom[0x700B], rom[0x700C] = 0x30, 0xD0, 0x02
		cpu.PC = 0x700A
		cpu.Step()
		wantJNBPC := uint16(0x700D)
		if !wantP {
			wantJNBPC = 0x700F
		}
		if cpu.PC != wantJNBPC {
			t.Fatalf("%s: JNB 0xD0 PC=0x%04X, want 0x%04X", label, cpu.PC, wantJNBPC)
		}
		cpu.PC = savedPC
	}

	cases := []struct {
		name  string
		code  []byte
		setup func(*CPU, *[65536]byte)
		wantA byte
	}{
		{"RR_A", []byte{0x03}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03) }, 0x81},
		{"INC_A", []byte{0x04}, func(c *CPU, _ *[65536]byte) { c.SetA(0x02) }, 0x03},
		{"RRC_A", []byte{0x13}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00); c.SetCY(true) }, 0x80},
		{"DEC_A", []byte{0x14}, func(c *CPU, _ *[65536]byte) { c.SetA(0x02) }, 0x01},
		{"RL_A", []byte{0x23}, func(c *CPU, _ *[65536]byte) { c.SetA(0x80) }, 0x01},
		{"ADD_A_imm", []byte{0x24, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x02) }, 0x03},
		{"RLC_A", []byte{0x33}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00); c.SetCY(true) }, 0x01},
		{"ADDC_A_imm", []byte{0x34, 0x00}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00); c.SetCY(true) }, 0x01},
		{"ORL_A_imm", []byte{0x44, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00) }, 0x01},
		{"ANL_A_imm", []byte{0x54, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03) }, 0x01},
		{"XRL_A_imm", []byte{0x64, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00) }, 0x01},
		{"MOV_A_imm", []byte{0x74, 0x07}, nil, 0x07},
		{"MOV_A_direct", []byte{0xE5, 0x40}, func(c *CPU, _ *[65536]byte) { c.IRAM[0x40] = 0x07 }, 0x07},
		{"MOV_A_indirect", []byte{0xE6}, func(c *CPU, _ *[65536]byte) { c.SetR(0, 0x80); c.IRAM[0x80] = 0x07 }, 0x07},
		{"MOV_A_Rn", []byte{0xEF}, func(c *CPU, _ *[65536]byte) { c.SetR(7, 0x07) }, 0x07},
		{"MOVC_A_PC", []byte{0x83}, func(c *CPU, r *[65536]byte) { c.SetA(0x04); r[0x0005] = 0x07 }, 0x07},
		{"MOVC_A_DPTR", []byte{0x93}, func(c *CPU, r *[65536]byte) { c.SetDPTR(0x1200); c.SetA(0x03); r[0x1203] = 0x07 }, 0x07},
		{"DIV_AB", []byte{0x84}, func(c *CPU, _ *[65536]byte) { c.SetA(0x0E); c.SetB(0x02) }, 0x07},
		{"SUBB_A_imm", []byte{0x94, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x08); c.SetCY(false) }, 0x07},
		{"MUL_AB", []byte{0xA4}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03); c.SetB(0x05) }, 0x0F},
		{"SWAP_A", []byte{0xC4}, func(c *CPU, _ *[65536]byte) { c.SetA(0x10) }, 0x01},
		{"XCH_A_direct", []byte{0xC5, 0x40}, func(c *CPU, _ *[65536]byte) { c.IRAM[0x40] = 0x07 }, 0x07},
		{"XCH_A_indirect", []byte{0xC6}, func(c *CPU, _ *[65536]byte) { c.SetR(0, 0x80); c.IRAM[0x80] = 0x07 }, 0x07},
		{"XCH_A_Rn", []byte{0xC8}, func(c *CPU, _ *[65536]byte) { c.SetR(0, 0x07) }, 0x07},
		{"DA_A", []byte{0xD4}, func(c *CPU, _ *[65536]byte) { c.SetA(0x0A) }, 0x10},
		{"XCHD_A_indirect", []byte{0xD6}, func(c *CPU, _ *[65536]byte) { c.SetR(0, 0x80); c.IRAM[0x80] = 0x07 }, 0x07},
		{"MOVX_A_DPTR", []byte{0xE0}, func(c *CPU, _ *[65536]byte) { c.SetDPTR(0x0123); c.XDATA[0x0123] = 0x07 }, 0x07},
		{"MOVX_A_Ri", []byte{0xE2}, func(c *CPU, _ *[65536]byte) { c.WriteDirect(SFR_MPAGE, 0x02); c.SetR(0, 0x34); c.XDATA[0x0234] = 0x07 }, 0x07},
		{"CLR_A", []byte{0xE4}, func(c *CPU, _ *[65536]byte) { c.SetA(0x07) }, 0x00},
		{"CPL_A", []byte{0xF4}, func(c *CPU, _ *[65536]byte) { c.SetA(0xFE) }, 0x01},
		// Direct and bit writes targeting SFR_ACC (0xE0)
		{"INC_ACC_direct", []byte{0x05, SFR_ACC}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00) }, 0x01},
		{"DEC_ACC_direct", []byte{0x15, SFR_ACC}, func(c *CPU, _ *[65536]byte) { c.SetA(0x02) }, 0x01},
		{"ORL_ACC_imm", []byte{0x43, SFR_ACC, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00) }, 0x01},
		{"ANL_ACC_imm", []byte{0x53, SFR_ACC, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03) }, 0x01},
		{"XRL_ACC_imm", []byte{0x63, SFR_ACC, 0x01}, func(c *CPU, _ *[65536]byte) { c.SetA(0x00) }, 0x01},
		{"MOV_ACC_imm", []byte{0x75, SFR_ACC, 0x07}, nil, 0x07},
		{"POP_ACC", []byte{0xD0, SFR_ACC}, func(c *CPU, _ *[65536]byte) { c.PushByte(0x07) }, 0x07},
		{"DJNZ_ACC", []byte{0xD5, SFR_ACC, 0x02}, func(c *CPU, _ *[65536]byte) { c.SetA(0x02) }, 0x01},
		{"SETB_ACC_0", []byte{0xD2, 0xE0}, nil, 0x01},
		{"CLR_ACC_0", []byte{0xC2, 0xE0}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03) }, 0x02},
		{"CPL_ACC_0", []byte{0xB2, 0xE0}, nil, 0x01},
		{"JBC_ACC_0", []byte{0x10, 0xE0, 0x02}, func(c *CPU, _ *[65536]byte) { c.SetA(0x03) }, 0x02},
		{"MOV_ACC_0_C", []byte{0x92, 0xE0}, func(c *CPU, _ *[65536]byte) { c.SetCY(true) }, 0x01},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cpu, rom := newMutableROMCPU()
			copy(rom[0:], tc.code)
			if tc.setup != nil {
				tc.setup(cpu, rom)
			}
			// Flip PSW.P to the wrong value beforehand so we catch stale parity too.
			wrongP := PSW_P
			if expectedParity(tc.wantA) != 0 {
				wrongP = 0
			}
			cpu.SetRawSFR(SFR_PSW, (cpu.RawSFR(SFR_PSW)&^PSW_P)|wrongP)
			cpu.Step()
			checkAllParityObservers(t, tc.name, cpu, rom, tc.wantA)
		})
	}

	t.Run("PSW_P_ReadOnly", func(t *testing.T) {
		cpu, rom := newMutableROMCPU()
		cpu.SetA(0x01) // P must remain 1

		// MOV PSW, #0x00
		rom[0], rom[1], rom[2] = 0x75, SFR_PSW, 0x00
		cpu.Step()
		if cpu.PSW()&PSW_P == 0 {
			t.Fatal("MOV PSW, #0x00 cleared read-only P bit")
		}

		// POP PSW (0x00)
		cpu.PushByte(0x00)
		rom[3], rom[4] = 0xD0, SFR_PSW
		cpu.Step()
		if cpu.PSW()&PSW_P == 0 {
			t.Fatal("POP PSW cleared read-only P bit")
		}

		// CLR 0xD0
		rom[5], rom[6] = 0xC2, 0xD0
		cpu.Step()
		if cpu.PSW()&PSW_P == 0 {
			t.Fatal("CLR P cleared read-only P bit")
		}

		// CPL 0xD0
		rom[7], rom[8] = 0xB2, 0xD0
		cpu.Step()
		if cpu.PSW()&PSW_P == 0 {
			t.Fatal("CPL P cleared read-only P bit")
		}

		// MOV 0xD0, C (with C=0)
		cpu.SetCY(false)
		rom[9], rom[10] = 0x92, 0xD0
		cpu.Step()
		if cpu.PSW()&PSW_P == 0 {
			t.Fatal("MOV P, C cleared read-only P bit")
		}

		// JBC 0xD0, +3 (must jump when P==1, yet leave P==1)
		rom[11], rom[12], rom[13] = 0x10, 0xD0, 0x03
		cpu.Step()
		if cpu.PC != 17 || cpu.PSW()&PSW_P == 0 {
			t.Fatalf("JBC P, +3: PC=%d PSW=0x%02X, want PC=17 P=1", cpu.PC, cpu.PSW())
		}

		// SETB 0xD0 when A=0x03 (even parity -> P must remain 0)
		cpu.SetA(0x03)
		rom[17], rom[18] = 0xD2, 0xD0
		cpu.Step()
		if cpu.PSW()&PSW_P != 0 {
			t.Fatal("SETB P set read-only P bit for even parity A")
		}
	})
}

func TestDirectVsIndirectAbove0x7F(t *testing.T) {
	cpu, rom := newMutableROMCPU()
	for i := 0x80; i <= 0xFF; i++ {
		cpu.IRAM[i] = byte(0x100 - i)
		switch byte(i) {
		case SFR_PCON, SFR_IE, SFR_EICON, SFR_TCON, SFR_T2CON, SFR_SCON, SFR_SCON1:
			continue // keep CPU out of Idle/Stop mode and prevent unintended IRQs
		}
		cpu.SetRawSFR(byte(i), byte(i^0x5A))
	}

	var hookReads, hookWrites [128]int
	for _, sfr := range []byte{SFR_P1, SFR_P2, SFR_P3} {
		addr := sfr
		cpu.SetSFRHooks(addr, func(c *CPU, a byte) byte {
			hookReads[a-0x80]++
			return c.RawSFR(a)
		}, func(c *CPU, a, val byte) {
			hookWrites[a-0x80]++
			c.SetRawSFR(a, val)
		})
	}
	assertNoHooks := func(label string) {
		t.Helper()
		for _, sfr := range []byte{SFR_P1, SFR_P2, SFR_P3} {
			if hookReads[sfr-0x80] != 0 || hookWrites[sfr-0x80] != 0 {
				t.Fatalf("%s unexpectedly invoked SFR 0x%02X hook (r=%d w=%d)",
					label, sfr, hookReads[sfr-0x80], hookWrites[sfr-0x80])
			}
		}
	}

	// Indirect ops targeting 0x90/0xA0/0xB0 must only touch IRAM, never SFR hooks.
	cpu.SetR(0, 0x90)
	cpu.SetR(1, 0xA0)
	cpu.SetSP(0xAF) // next PUSH writes IRAM[0xB0]
	seq := []byte{
		0x76, 0x11, // MOV @R0, #0x11 -> IRAM[0x90]
		0x06,       // INC @R0 -> 0x12
		0x16,       // DEC @R0 -> 0x11
		0x74, 0x20, // MOV A, #0x20
		0x26, // ADD A, @R0 -> 0x31
		0x36, // ADDC A, @R0 -> 0x42
		0x96, // SUBB A, @R0 -> 0x31
		0x46, // ORL A, @R0 -> 0x31
		0x56, // ANL A, @R0 -> 0x11
		0x66, // XRL A, @R0 -> 0x00
		0x74, 0x5A,
		0xC6,             // XCH A, @R0 -> A=0x11, IRAM[0x90]=0x5A
		0xD7,             // XCHD A, @R1 -> swap low nibble with IRAM[0xA0]
		0xF7,             // MOV @R1, A
		0xE7,             // MOV A, @R1
		0xB6, 0x5A, 0x01, // CJNE @R0, #0x5A, +1 (equal, no branch)
		0xC0, 0x40, // PUSH 0x40 -> IRAM[0xB0]
		0xD0, 0x41, // POP 0x41 <- IRAM[0xB0]
	}
	cpu.IRAM[0x40] = 0xCE
	copy(rom[0:], seq)
	cpu.PC = 0
	for cpu.PC < uint16(len(seq)) {
		cpu.Step()
	}
	assertNoHooks("indirect ops >= 0x80")
	if cpu.IRAM[0x90] != 0x5A || cpu.IRAM[0xB0] != 0xCE || cpu.IRAM[0x41] != 0xCE {
		t.Fatalf("unexpected IRAM values: [90]=0x%02X [B0]=0x%02X [41]=0x%02X",
			cpu.IRAM[0x90], cpu.IRAM[0xB0], cpu.IRAM[0x41])
	}

	// Boundary-crossing dual-operand instructions:
	// MOV direct(0x90), @R0(IRAM[0x90]=0x5A) -> SFR_P1=0x5A, hook write count = 1
	cpu.PC = 0
	rom[0], rom[1] = 0x86, SFR_P1
	cpu.Step()
	if cpu.RawSFR(SFR_P1) != 0x5A || hookWrites[SFR_P1-0x80] != 1 {
		t.Fatalf("MOV P1, @R0 failed: P1=0x%02X writes=%d", cpu.RawSFR(SFR_P1), hookWrites[SFR_P1-0x80])
	}

	// MOV @R0(0x90), direct(0xA0) -> IRAM[0x90] gets SFR_P2, hook read on P2 = 1
	wantP2 := cpu.RawSFR(SFR_P2)
	cpu.PC = 0
	rom[0], rom[1] = 0xA6, SFR_P2
	cpu.Step()
	if cpu.IRAM[0x90] != wantP2 || hookReads[SFR_P2-0x80] != 1 {
		t.Fatalf("MOV @R0, P2 failed: IRAM[90]=0x%02X want=0x%02X reads=%d", cpu.IRAM[0x90], wantP2, hookReads[SFR_P2-0x80])
	}

	// MOV direct_dst(0xB0), direct_src(0x90) -> SFR_P3 gets SFR_P1 (IRAM[0xB0] untouched)
	prevIRAMB0 := cpu.IRAM[0xB0]
	cpu.PC = 0
	rom[0], rom[1], rom[2] = 0x85, SFR_P1, SFR_P3
	cpu.Step()
	if cpu.RawSFR(SFR_P3) != 0x5A || cpu.IRAM[0xB0] != prevIRAMB0 || hookReads[SFR_P1-0x80] != 1 || hookWrites[SFR_P3-0x80] != 1 {
		t.Fatalf("MOV P3, P1 failed: P3=0x%02X IRAM[B0]=0x%02X", cpu.RawSFR(SFR_P3), cpu.IRAM[0xB0])
	}

	// ACALL/LCALL/RET/RETI with SP >= 0x80 use upper IRAM, not SFRs.
	cpu.SetSP(0x9F) // pushes return PC to IRAM[0xA0..0xA1] (overlapping SFR_P2 addr numerically)
	savedP2 := cpu.RawSFR(SFR_P2)
	savedP2Reads := hookReads[SFR_P2-0x80]
	savedP2Writes := hookWrites[SFR_P2-0x80]
	cpu.PC = 0x0100
	rom[0x0100], rom[0x0101], rom[0x0102] = 0x12, 0x02, 0x00 // LCALL 0x0200
	rom[0x0200] = 0x22                                       // RET
	cpu.Step()
	if cpu.IRAM[0xA0] != 0x03 || cpu.IRAM[0xA1] != 0x01 {
		t.Fatalf("LCALL at SP=0x9F wrote wrong upper IRAM: [A0]=0x%02X [A1]=0x%02X", cpu.IRAM[0xA0], cpu.IRAM[0xA1])
	}
	cpu.Step()
	if cpu.PC != 0x0103 || cpu.RawSFR(SFR_P2) != savedP2 || hookReads[SFR_P2-0x80] != savedP2Reads || hookWrites[SFR_P2-0x80] != savedP2Writes {
		t.Fatalf("RET at SP>=0x80 touched SFR_P2 or bad PC=0x%04X", cpu.PC)
	}
}

func TestMOVXMOVCAndCodeWindows(t *testing.T) {
	cpu, rom := newMutableROMCPU()

	// MOVX @DPTR across DPS=0/1 and INC DPTR wraparound.
	cpu.XDATA[0xFFFF] = 0xA1
	cpu.XDATA[0x1234] = 0xB2
	cpu.WriteDirect(SFR_DPS, 0x00)
	cpu.SetDPTR(0xFFFF)
	cpu.WriteDirect(SFR_DPS, 0x01)
	cpu.SetDPTR(0x1234)

	cpu.WriteDirect(SFR_DPS, 0x00)
	rom[0] = 0xE0 // MOVX A, @DPTR0
	rom[1] = 0xA3 // INC DPTR0 -> 0x0000
	rom[2] = 0xF0 // MOVX @DPTR0, A -> XDATA[0x0000]=0xA1
	cpu.PC = 0
	cpu.Step()
	cpu.Step()
	cpu.Step()
	if cpu.XDATA[0x0000] != 0xA1 || cpu.DPTR() != 0x0000 {
		t.Fatalf("DPTR0 wraparound failed: XDATA[0]=0x%02X DPTR0=0x%04X", cpu.XDATA[0x0000], cpu.DPTR())
	}
	cpu.WriteDirect(SFR_DPS, 0x01)
	if cpu.DPTR() != 0x1234 {
		t.Fatalf("DPTR1 mutated by INC DPTR0: 0x%04X", cpu.DPTR())
	}

	// MOVX @R0/@R1 uses MPAGE (0x92), ignores P2 (0xA0), and honors CKCON[2:0] stretch = 0..7 (2..9 cycles).
	cpu.WriteDirect(SFR_P2, 0xAA)
	cpu.WriteDirect(SFR_MPAGE, 0x33)
	cpu.SetR(0, 0x44)
	cpu.SetR(1, 0x55)
	cpu.XDATA[0x3344] = 0x7E
	for stretch := range byte(8) {
		cpu.WriteDirect(SFR_CKCON, stretch)
		rom[0] = 0xE2 // MOVX A, @R0
		rom[1] = 0xF3 // MOVX @R1, A
		cpu.PC = 0
		dt1 := cpu.Step()
		dt2 := cpu.Step()
		want := uint32(2 + stretch)
		if dt1 != want || dt2 != want {
			t.Fatalf("CKCON stretch=%d: dt=(%d,%d), want (%d,%d)", stretch, dt1, dt2, want, want)
		}
		if cpu.A() != 0x7E || cpu.XDATA[0x3355] != 0x7E {
			t.Fatalf("MOVX @Ri with MPAGE failed: A=0x%02X XDATA[3355]=0x%02X", cpu.A(), cpu.XDATA[0x3355])
		}
	}

	// MOVC A, @A+DPTR (DPS=0/1, 16-bit wraparound) and MOVC A, @A+PC (post-fetch wraparound).
	rom[0x0002] = 0xC3
	rom[0x0004] = 0xD4
	cpu.WriteDirect(SFR_DPS, 0x00)
	cpu.SetDPTR(0xFFF0)
	cpu.SetA(0x12)
	rom[0] = 0x93 // MOVC A, @A+DPTR -> (0xFFF0+0x12)&0xFFFF = 0x0002
	cpu.PC = 0
	cpu.Step()
	if cpu.A() != 0xC3 {
		t.Fatalf("MOVC @A+DPTR wrap = 0x%02X, want 0xC3", cpu.A())
	}
	cpu.WriteDirect(SFR_DPS, 0x01)
	cpu.SetDPTR(0xFFFF)
	cpu.SetA(0x05)
	cpu.PC = 0
	cpu.Step()
	if cpu.A() != 0xD4 {
		t.Fatalf("MOVC @A+DPTR1 wrap = 0x%02X, want 0xD4", cpu.A())
	}
	rom[0xFFFF] = 0x83 // MOVC A, @A+PC -> post-fetch PC=0x0000
	rom[0x0002] = 0xE5
	cpu.SetA(0x02)
	cpu.PC = 0xFFFF
	cpu.Step()
	if cpu.A() != 0xE5 || cpu.PC != 0x0000 {
		t.Fatalf("MOVC @A+PC wrap: A=0x%02X PC=0x%04X, want A=0xE5 PC=0x0000", cpu.A(), cpu.PC)
	}

	// SetCodeWindows vs ReadCode fallback parity.
	var common [0x4000]byte
	var bank1 [0xC000]byte
	common[0x0100] = 0x1A
	bank1[0x0000] = 0x2B
	var banks [256]*[0xC000]byte
	banks[1] = &bank1
	cpu.ReadCode = func(pc uint16) byte {
		if pc < 0x4000 {
			return common[pc]
		}
		if cpu.RawSFR(SFR_PSBANK) == 1 {
			return bank1[pc-0x4000]
		}
		return 0xFF
	}
	cpu.SetCodeWindows(&common, &banks)
	cpu.SetRawSFR(SFR_PSBANK, 1)
	if cpu.readCode(0x0100) != 0x1A || cpu.readCode(0x4000) != 0x2B {
		t.Fatal("SetCodeWindows direct read mismatch")
	}
	cpu.SetRawSFR(SFR_PSBANK, 2) // nil window -> ReadCode fallback
	if cpu.readCode(0x4000) != 0xFF {
		t.Fatal("SetCodeWindows fallback mismatch")
	}
	cpu.SetCodeWindows(nil, nil)
	cpu.SetRawSFR(SFR_PSBANK, 1)
	if cpu.readCode(0x0100) != 0x1A || cpu.readCode(0x4000) != 0x2B {
		t.Fatal("cleared SetCodeWindows ReadCode mismatch")
	}
}

func TestStackAndPCWraparound(t *testing.T) {
	cpu, rom := newMutableROMCPU()

	// SP: 0x7F -> 0x80 (upper IRAM, not SFR_P0).
	cpu.SetRawSFR(SFR_P0, 0xAA)
	cpu.SetSP(0x7F)
	rom[0], rom[1], rom[2] = 0x75, 0x40, 0x55
	rom[3], rom[4] = 0xC0, 0x40 // PUSH 0x40
	cpu.Step()
	cpu.Step()
	if cpu.SP() != 0x80 || cpu.IRAM[0x80] != 0x55 || cpu.RawSFR(SFR_P0) != 0xAA {
		t.Fatalf("SP 0x7F->0x80 failed: SP=0x%02X IRAM[80]=0x%02X P0=0x%02X", cpu.SP(), cpu.IRAM[0x80], cpu.RawSFR(SFR_P0))
	}

	// SP: 0xFF -> 0x00 (Bank 0 R0) and POP 0x00 -> 0xFF.
	cpu.SetSP(0xFF)
	cpu.IRAM[0x40] = 0x77
	rom[5], rom[6] = 0xC0, 0x40
	cpu.Step()
	if cpu.SP() != 0x00 || cpu.IRAM[0x00] != 0x77 {
		t.Fatalf("SP 0xFF->0x00 PUSH failed: SP=0x%02X R0=0x%02X", cpu.SP(), cpu.IRAM[0x00])
	}
	rom[7], rom[8] = 0xD0, 0x41
	cpu.Step()
	if cpu.SP() != 0xFF || cpu.IRAM[0x41] != 0x77 {
		t.Fatalf("SP 0x00->0xFF POP failed: SP=0x%02X [41]=0x%02X", cpu.SP(), cpu.IRAM[0x41])
	}

	// POP SP (0xD0 0x81) sets SP to the popped byte (not poppedVal - 1).
	cpu.SetSP(0x50)
	cpu.IRAM[0x50] = 0x33
	rom[9], rom[10] = 0xD0, SFR_SP
	cpu.Step()
	if cpu.SP() != 0x33 {
		t.Fatalf("POP SP = 0x%02X, want 0x33", cpu.SP())
	}

	// LCALL/RET and hardware ISR dispatch split across SP=0xFE and SP=0xFF.
	for _, startSP := range []byte{0xFE, 0xFF} {
		cpu.SetSP(startSP)
		cpu.PC = 0x0200
		rom[0x0200], rom[0x0201], rom[0x0202] = 0x12, 0x03, 0x00 // LCALL 0x0300
		rom[0x0300] = 0x22                                       // RET
		cpu.Step()
		if cpu.PC != 0x0300 {
			t.Fatalf("LCALL SP=0x%02X: PC=0x%04X", startSP, cpu.PC)
		}
		cpu.Step()
		if cpu.PC != 0x0203 || cpu.SP() != startSP {
			t.Fatalf("LCALL/RET wrap SP=0x%02X: PC=0x%04X SP=0x%02X", startSP, cpu.PC, cpu.SP())
		}

		cpu.SetSP(startSP)
		cpu.PC = 0x0405
		cpu.irqActiveMask = 0
		cpu.dispatchISR(VecExt0, irqPrioLow)
		if cpu.PC != VecExt0 {
			t.Fatalf("dispatchISR SP=0x%02X: PC=0x%04X", startSP, cpu.PC)
		}
		rom[VecExt0] = 0x32 // RETI
		cpu.Step()
		if cpu.PC != 0x0405 || cpu.SP() != startSP {
			t.Fatalf("ISR/RETI wrap SP=0x%02X: PC=0x%04X SP=0x%02X", startSP, cpu.PC, cpu.SP())
		}
	}

	// PC wraparound across 0xFFFF -> 0x0000 for 1-, 2-, and 3-byte instructions.
	rom[0xFFFF] = 0x04 // INC A (1B)
	cpu.PC = 0xFFFF
	cpu.Step()
	if cpu.PC != 0x0000 {
		t.Fatalf("1B PC wrap = 0x%04X, want 0x0000", cpu.PC)
	}
	rom[0xFFFF], rom[0x0000] = 0x74, 0x99 // MOV A, #0x99 (2B)
	cpu.PC = 0xFFFF
	cpu.Step()
	if cpu.PC != 0x0001 || cpu.A() != 0x99 {
		t.Fatalf("2B PC wrap: PC=0x%04X A=0x%02X", cpu.PC, cpu.A())
	}
	rom[0xFFFE], rom[0xFFFF], rom[0x0000] = 0x75, 0x42, 0xAB // MOV 0x42, #0xAB (3B)
	cpu.PC = 0xFFFE
	cpu.Step()
	if cpu.PC != 0x0001 || cpu.IRAM[0x42] != 0xAB {
		t.Fatalf("3B PC wrap: PC=0x%04X [42]=0x%02X", cpu.PC, cpu.IRAM[0x42])
	}

	// AJMP/ACALL page boundary at 0x07FE, 0x07FF, 0xFFFE, 0xFFFF.
	for _, tc := range []struct {
		op     byte
		pc     uint16
		lo     byte
		wantPC uint16
	}{
		{0x01, 0x07FE, 0x34, 0x0834}, // next PC is 0x0800 -> page 0x0800
		{0x01, 0x07FF, 0x34, 0x0834}, // next PC is 0x0801 -> page 0x0800
		{0x01, 0xFFFE, 0x34, 0x0034}, // next PC is 0x0000 -> wraps to page 0x0000
		{0x01, 0xFFFF, 0x34, 0x0034}, // next PC is 0x0001 -> wraps to page 0x0000
		{0x11, 0x07FE, 0x56, 0x0856}, // ACALL at 0x07FE
		{0x11, 0xFFFF, 0x56, 0x0056}, // ACALL at 0xFFFF
	} {
		cpu.SetSP(0x07)
		cpu.PC = tc.pc
		rom[tc.pc] = tc.op
		rom[tc.pc+1] = tc.lo
		cpu.Step()
		if cpu.PC != tc.wantPC {
			t.Fatalf("op=0x%02X pc=0x%04X: got PC=0x%04X, want 0x%04X", tc.op, tc.pc, cpu.PC, tc.wantPC)
		}
	}

	// Relative branches wrapping backward from 0x0002 -> 0xFFFx and forward from 0xFFFC -> 0x000x.
	rom[0x0000], rom[0x0001] = 0x80, 0xF0 // SJMP -16 -> 0xFFF2
	cpu.PC = 0x0000
	cpu.Step()
	if cpu.PC != 0xFFF2 {
		t.Fatalf("SJMP backward wrap = 0x%04X, want 0xFFF2", cpu.PC)
	}
	rom[0xFFFC], rom[0xFFFD] = 0x80, 0x10 // SJMP +16 -> 0x000E
	cpu.PC = 0xFFFC
	cpu.Step()
	if cpu.PC != 0x000E {
		t.Fatalf("SJMP forward wrap = 0x%04X, want 0x000E", cpu.PC)
	}

	// JMP @A+DPTR wrapping 0xFFF0 + 0x20 -> 0x0010 for both DPS=0 and DPS=1.
	for _, dps := range []byte{0, 1} {
		cpu.WriteDirect(SFR_DPS, dps)
		cpu.SetDPTR(0xFFF0)
		cpu.SetA(0x20)
		rom[0x0000] = 0x73
		cpu.PC = 0x0000
		cpu.Step()
		if cpu.PC != 0x0010 {
			t.Fatalf("JMP @A+DPTR DPS=%d wrap = 0x%04X, want 0x0010", dps, cpu.PC)
		}
	}
}

func TestSFRReadModifyWriteSemantics(t *testing.T) {
	cpu, rom := newMutableROMCPU()

	var reads, writes int
	var readVal byte
	cpu.SetSFRHooks(SFR_P1, func(c *CPU, addr byte) byte {
		reads++
		return readVal
	}, func(c *CPU, addr, val byte) {
		writes++
		c.SetRawSFR(addr, val)
	})

	rmwCases := []struct {
		name       string
		code       []byte
		initRead   byte
		initA      byte
		initCY     bool
		wantReads  int
		wantWrites int
		wantVal    byte
		wantPC     uint16
	}{
		{"INC_direct", []byte{0x05, SFR_P1}, 0x10, 0, false, 1, 1, 0x11, 2},
		{"DEC_direct", []byte{0x15, SFR_P1}, 0x10, 0, false, 1, 1, 0x0F, 2},
		{"ORL_direct_A", []byte{0x42, SFR_P1}, 0x10, 0x05, false, 1, 1, 0x15, 2},
		{"ORL_direct_imm", []byte{0x43, SFR_P1, 0x06}, 0x10, 0, false, 1, 1, 0x16, 3},
		{"ANL_direct_A", []byte{0x52, SFR_P1}, 0x1F, 0x07, false, 1, 1, 0x07, 2},
		{"ANL_direct_imm", []byte{0x53, SFR_P1, 0x03}, 0x1F, 0, false, 1, 1, 0x03, 3},
		{"XRL_direct_A", []byte{0x62, SFR_P1}, 0xAA, 0x0F, false, 1, 1, 0xA5, 2},
		{"XRL_direct_imm", []byte{0x63, SFR_P1, 0xFF}, 0xAA, 0, false, 1, 1, 0x55, 3},
		{"DJNZ_direct_taken", []byte{0xD5, SFR_P1, 0x04}, 0x02, 0, false, 1, 1, 0x01, 7},
		{"DJNZ_direct_not_taken", []byte{0xD5, SFR_P1, 0x04}, 0x01, 0, false, 1, 1, 0x00, 3},
		{"JBC_taken", []byte{0x10, 0x92, 0x04}, 0x04, 0, false, 1, 1, 0x00, 7},
		{"JBC_not_taken", []byte{0x10, 0x92, 0x04}, 0x00, 0, false, 1, 0, 0x00, 3},
		{"MOV_bit_C", []byte{0x92, 0x92}, 0x01, 0, true, 1, 1, 0x05, 2},
		{"CPL_bit", []byte{0xB2, 0x92}, 0x05, 0, false, 1, 1, 0x01, 2},
		{"CLR_bit", []byte{0xC2, 0x92}, 0x05, 0, false, 1, 1, 0x01, 2},
		{"SETB_bit", []byte{0xD2, 0x92}, 0x01, 0, false, 1, 1, 0x05, 2},
	}

	for _, tc := range rmwCases {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes = 0, 0
			readVal = tc.initRead
			cpu.SetRawSFR(SFR_P1, 0xEE) // distinct from readVal to prove hook read is used
			cpu.SetA(tc.initA)
			cpu.SetCY(tc.initCY)
			cpu.PC = 0
			copy(rom[0:], tc.code)
			cpu.Step()
			if reads != tc.wantReads || writes != tc.wantWrites {
				t.Fatalf("hook counts: reads=%d writes=%d, want reads=%d writes=%d", reads, writes, tc.wantReads, tc.wantWrites)
			}
			if writes > 0 && cpu.RawSFR(SFR_P1) != tc.wantVal {
				t.Fatalf("written value = 0x%02X, want 0x%02X", cpu.RawSFR(SFR_P1), tc.wantVal)
			}
			if cpu.PC != tc.wantPC {
				t.Fatalf("PC = %d, want %d", cpu.PC, tc.wantPC)
			}
		})
	}

	// Stateful read-hook invariance: prove JBC and CPL bit only consume ONE pop from a stateful hook.
	t.Run("StatefulHookSingleRead", func(t *testing.T) {
		seq := []byte{0x04, 0x00}
		idx := 0
		cpu.SetSFRHooks(SFR_P2, func(c *CPU, addr byte) byte {
			var v byte
			if idx < len(seq) {
				v = seq[idx]
			}
			idx++
			return v
		}, func(c *CPU, addr, val byte) {
			c.SetRawSFR(addr, val)
		})

		// JBC 0xA2, +2 (bit 2 of SFR_P2): first read returns 0x04 -> clears bit 2 and jumps.
		idx = 0
		cpu.PC = 0
		rom[0], rom[1], rom[2] = 0x10, 0xA2, 0x02
		cpu.Step()
		if idx != 1 || cpu.PC != 5 || cpu.RawSFR(SFR_P2) != 0x00 {
			t.Fatalf("JBC stateful hook: reads=%d PC=%d P2=0x%02X, want reads=1 PC=5 P2=0x00", idx, cpu.PC, cpu.RawSFR(SFR_P2))
		}

		// CPL 0xA2: first read returns 0x04 -> writes 0x00 (double-read would have read 0x00 and written 0x04).
		idx = 0
		cpu.PC = 0
		rom[0], rom[1] = 0xB2, 0xA2
		cpu.Step()
		if idx != 1 || cpu.RawSFR(SFR_P2) != 0x00 {
			t.Fatalf("CPL stateful hook: reads=%d P2=0x%02X, want reads=1 P2=0x00", idx, cpu.RawSFR(SFR_P2))
		}
	})

	// INC DPS toggles DPTR0 <-> DPTR1 because bits 7:1 are hardwired 0.
	t.Run("INC_DPS_Toggle", func(t *testing.T) {
		cpu.WriteDirect(SFR_DPS, 0x00)
		cpu.SetDPTR(0x1111)
		cpu.WriteDirect(SFR_DPS, 0x01)
		cpu.SetDPTR(0x2222)
		cpu.WriteDirect(SFR_DPS, 0x00)

		rom[0], rom[1] = 0x05, SFR_DPS
		cpu.PC = 0
		cpu.Step()
		if cpu.ReadDirect(SFR_DPS) != 0x01 || cpu.DPTR() != 0x2222 {
			t.Fatalf("first INC DPS: DPS=0x%02X DPTR=0x%04X", cpu.ReadDirect(SFR_DPS), cpu.DPTR())
		}
		cpu.PC = 0
		cpu.Step()
		if cpu.ReadDirect(SFR_DPS) != 0x00 || cpu.DPTR() != 0x1111 {
			t.Fatalf("second INC DPS: DPS=0x%02X DPTR=0x%04X", cpu.ReadDirect(SFR_DPS), cpu.DPTR())
		}
	})

	// Bit RMW on IE (SETB EA, CPL EA, JBC EA) inhibits interrupt vectoring for 1 instruction.
	t.Run("BitRMW_IE_InhibitsIRQ", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code []byte
			ie   byte
		}{
			{"SETB_EA", []byte{0xD2, 0xAF, 0x00}, 0x01},
			{"CPL_EA", []byte{0xB2, 0xAF, 0x00}, 0x01},
			{"JBC_EX0_ClearsPending", []byte{0x10, 0xA8, 0x00}, 0x81}, // clears EX0 while EA & ET0 stay 1
		} {
			c, r := newMutableROMCPU()
			copy(r[0x0040:], tc.code)
			r[VecExt0] = 0x32
			r[VecTimer0] = 0x32
			c.SetRawSFR(SFR_IE, tc.ie)
			c.SetRawSFR(SFR_TCON, 0x23) // IT0=1, IE0=1, TF0=1
			c.SetRawSFR(SFR_IE, tc.ie|0x02)
			c.PC = 0x0040
			c.Step()
			if c.PC == VecExt0 || c.PC == VecTimer0 {
				t.Fatalf("%s failed to inhibit IRQ on same instruction: PC=0x%04X", tc.name, c.PC)
			}
		}
	})
}

func TestOpcodeMetadataConsistency(t *testing.T) {
	// Verify InstructionLen matches bytes fetched by CPU.Step() for every opcode 0x00..0xFF
	// (on non-branching / not-taken paths) and check dwCycles invariants.
	movxOps := map[byte]bool{0xE0: true, 0xE2: true, 0xE3: true, 0xF0: true, 0xF2: true, 0xF3: true}
	uncondJumpOps := map[byte]bool{
		0x01: true, 0x21: true, 0x41: true, 0x61: true, 0x81: true, 0xA1: true, 0xC1: true, 0xE1: true, // AJMP
		0x11: true, 0x31: true, 0x51: true, 0x71: true, 0x91: true, 0xB1: true, 0xD1: true, 0xF1: true, // ACALL
		0x02: true, 0x12: true, 0x22: true, 0x32: true, 0x73: true, 0x80: true, // LJMP, LCALL, RET, RETI, JMP, SJMP
	}

	cpu, rom := newMutableROMCPU()
	for op := range 256 {
		b := byte(op)
		l := InstructionLen(b)
		if l < 1 || l > 3 {
			t.Fatalf("opcode 0x%02X: invalid InstructionLen %d", b, l)
		}
		if movxOps[b] {
			if dwCycles[b] != 0 {
				t.Fatalf("MOVX opcode 0x%02X: dwCycles=%d, want 0", b, dwCycles[b])
			}
		} else if dwCycles[b] < 1 || dwCycles[b] > 5 {
			t.Fatalf("opcode 0x%02X: dwCycles=%d out of 1..5", b, dwCycles[b])
		}
		if uncondJumpOps[b] {
			continue
		}

		// Arrange state so all conditional branches are not taken.
		cpu.Reset()
		cpu.PC = 0x1000
		cpu.SetA(0)
		cpu.SetCY(false)
		cpu.IRAM[0x20] = 0x00 // bit 0x00 clear
		cpu.IRAM[0x40] = 0x01 // DJNZ direct: 1->0 not taken
		for r := range byte(8) {
			cpu.SetR(r, 1) // DJNZ Rn: 1->0 not taken
		}
		if b != 0xD8 && b != 0xD9 {
			cpu.SetR(0, 0x40)
			cpu.SetR(1, 0x40)
		}
		rom[0x1000] = b
		rom[0x1001] = 0x40 // direct/bit/imm
		rom[0x1002] = 0x05 // non-zero rel so a wrongly taken branch fails PC check
		switch {
		case b == 0x30: // JNB bit, rel -> set bit so not taken
			cpu.IRAM[0x28] = 0x01 // bit 0x40
		case b == 0x50: // JNC rel -> set CY so not taken
			cpu.SetCY(true)
		case b == 0x60: // JZ rel -> A=1 so not taken
			cpu.SetA(1)
		case b == 0xB4: // CJNE A, #0x40 -> A=0x40 so not taken
			cpu.SetA(0x40)
		case b == 0xB5: // CJNE A, 0x40 -> A=IRAM[0x40]=1 so not taken
			cpu.SetA(0x01)
		case b == 0xB6 || b == 0xB7: // CJNE @Ri, #0x40 -> IRAM[0x40]=0x40 so not taken
			cpu.IRAM[0x40] = 0x40
		case b >= 0xB8 && b <= 0xBF: // CJNE Rn, #0x40 -> Rn=0x40 so not taken
			cpu.SetR(b&7, 0x40)
		}
		cpu.Step()
		if got := int(cpu.PC - 0x1000); got != l {
			t.Fatalf("opcode 0x%02X: PC advanced %d bytes, want InstructionLen=%d", b, got, l)
		}
	}
}
