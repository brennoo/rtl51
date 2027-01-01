package soc

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestCodeBankerCommonCodeIsolationAndReset(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2] = 0x11

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	if got := banker.ReadCode(0x0000); got != 0x11 {
		t.Fatalf("initial ReadCode(0x0000) = 0x%02X, want 0x11", got)
	}
	fc.Data[2] = 0x99
	if got := banker.ReadCode(0x0000); got != 0x11 {
		t.Fatalf("CommonCode mutated without Reset: got 0x%02X, want 0x11", got)
	}
	banker.Reset()
	if got := banker.ReadCode(0x0000); got != 0x99 {
		t.Fatalf("ReadCode(0x0000) after Reset = 0x%02X, want 0x99", got)
	}
}

func TestCodeBankerPSBANKBounds(t *testing.T) {
	raw2M := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw2M[0], raw2M[1] = 0x00, 0x40
	raw2M[0x004000] = 0xB1
	raw2M[0x0F8000] = 0x40
	raw2M[0x1F4000] = 0x55

	fc2M := NewFlashController(FlashMedia{Data: raw2M})
	b2M := NewCodeBanker(fc2M)
	c2M := mcs51.NewCPU(b2M.ReadCode)
	b2M.AttachCPU(c2M)

	for _, tc := range []struct {
		psbank byte
		want   byte
	}{
		{0x00, 0x00},
		{0x01, 0xB1},
		{0x40, 0x40},
		{0x55, 0x55},
		{0x56, 0xB1},
		{0xFF, 0xB1},
	} {
		c2M.SetRawSFR(mcs51.SFR_PSBANK, tc.psbank)
		if got := b2M.ReadCode(0x4000); got != tc.want {
			t.Errorf("2M PSBANK=0x%02X: ReadCode(0x4000) = 0x%02X, want 0x%02X", tc.psbank, got, tc.want)
		}
	}

	// Non-power-of-two image (192 KB -> enclosing 256 KB mask 0x3FFFF):
	// Bank 5 lands in unpopulated tail [0x30000, 0x40000) -> 0xFF.
	raw192K := bytes.Repeat([]byte{0xEE}, 0x30000)
	raw192K[0], raw192K[1] = 0x00, 0x40
	raw192K[0x004000] = 0xA5
	fc192K := NewFlashController(FlashMedia{Data: raw192K})
	b192K := NewCodeBanker(fc192K)
	c192K := mcs51.NewCPU(b192K.ReadCode)
	b192K.AttachCPU(c192K)

	c192K.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := b192K.ReadCode(0x4000); got != 0xFF {
		t.Fatalf("192K PSBANK=0x05 unpopulated tail = 0x%02X, want 0xFF", got)
	}
	c192K.SetRawSFR(mcs51.SFR_PSBANK, 0x0B)
	if got := b192K.ReadCode(0xC000); got != 0xA5 {
		t.Fatalf("192K PSBANK=0x0B PC=0xC000 wrap = 0x%02X, want 0xA5", got)
	}
}

func TestCodeBankerLIFOStack(t *testing.T) {
	raw := bytes.Repeat([]byte{0xAA}, 0x20000)
	raw[0], raw[1] = 0x00, 0x40
	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	// Cold-reset defaults: 0xBA:0xB9 = 0x8000, 0xBB = 0x00, 0x97 = 0x01.
	if got := banker.BankStackPtr(); got != DefaultBankStackTop {
		t.Fatalf("initial BankStackPtr = 0x%04X, want 0x%04X", got, DefaultBankStackTop)
	}
	if got := cpu.RawSFR(SFR_XDATA_BANK); got != DefaultXDATABank {
		t.Fatalf("initial SFR_XDATA_BANK = 0x%02X, want 0x%02X", got, DefaultXDATABank)
	}

	// Push 3 entries while SFR_XDATA_BANK=1: pointer decrements 0x8000 -> 0x7FFF -> 0x7FFE -> 0x7FFD
	// and writes hit physical XDATA SRAM directly (bypassing 0x97 flash mapping).
	cpu.WriteDirect(SFR_BANK_RET, 0x11)
	cpu.WriteDirect(SFR_BANK_RET, 0x22)
	cpu.WriteDirect(SFR_BANK_RET, 0x33)
	if got := banker.BankStackPtr(); got != 0x7FFD {
		t.Fatalf("BankStackPtr after 3 pushes = 0x%04X, want 0x7FFD", got)
	}
	if cpu.XDATA[0x7FFF] != 0x11 || cpu.XDATA[0x7FFE] != 0x22 || cpu.XDATA[0x7FFD] != 0x33 {
		t.Fatalf("XDATA[0x7FFD..0x7FFF] = %02X %02X %02X, want 33 22 11",
			cpu.XDATA[0x7FFD], cpu.XDATA[0x7FFE], cpu.XDATA[0x7FFF])
	}
	// Pop 3 entries back to 0x8000.
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x33 {
		t.Fatalf("pop 1 = 0x%02X, want 0x33", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x22 {
		t.Fatalf("pop 2 = 0x%02X, want 0x22", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x11 {
		t.Fatalf("pop 3 = 0x%02X, want 0x11", got)
	}
	if got := banker.BankStackPtr(); got != DefaultBankStackTop {
		t.Fatalf("BankStackPtr after 3 pops = 0x%04X, want 0x%04X", got, DefaultBankStackTop)
	}

	// Switch 0x97=0 to verify normal XDATA interactions with TOS latch.
	cpu.WriteDirect(SFR_XDATA_BANK, 0x00)
	for i := range 8 {
		cpu.WriteX(0x2000+uint16(i), byte(0x10+i))
	}
	// Push sentinel 0xEE at 0x2100, then move pointer to 0x2004 without pushing.
	cpu.WriteDirect(SFR_BANK_SP_L, 0x00)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x21)
	cpu.WriteDirect(SFR_BANK_RET, 0xEE)
	cpu.WriteDirect(SFR_BANK_SP_L, 0x04)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x20)
	// Silicon RD4: EE(2005) 15(2006) 16(2007) 17(2008).
	for _, want := range []struct {
		val byte
		ptr uint16
	}{
		{0xEE, 0x2005},
		{0x15, 0x2006},
		{0x16, 0x2007},
		{0x17, 0x2008},
	} {
		if got := cpu.ReadDirect(SFR_BANK_RET); got != want.val || banker.BankStackPtr() != want.ptr {
			t.Fatalf("RD4 pop = (0x%02X, 0x%04X), want (0x%02X, 0x%04X)",
				got, banker.BankStackPtr(), want.val, want.ptr)
		}
	}

	// Silicon OVP: overwriting XDATA at ptr does not affect cached TOS, but next pop sees the overwrite.
	cpu.WriteDirect(SFR_BANK_SP_L, 0x04)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x20)
	cpu.WriteDirect(SFR_BANK_RET, 0xE1)
	cpu.WriteDirect(SFR_BANK_RET, 0xE2)
	cpu.WriteX(0x2002, 0x99)
	cpu.WriteX(0x2003, 0x88)
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0xE2 || banker.BankStackPtr() != 0x2003 {
		t.Fatalf("OVP pop 1 = (0x%02X, 0x%04X), want (0xE2, 0x2003)", got, banker.BankStackPtr())
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x88 || banker.BankStackPtr() != 0x2004 {
		t.Fatalf("OVP pop 2 = (0x%02X, 0x%04X), want (0x88, 0x2004)", got, banker.BankStackPtr())
	}

	// Full 16-bit borrow/carry across mapped page boundary (0x2000 -> 0x1FFF -> 0x2000) and top of SRAM (0xC000 -> 0xBFFF -> 0xC000).
	for _, start := range []uint16{0x2000, XDATASRAMLimit} {
		cpu.WriteDirect(SFR_BANK_SP_L, byte(start))
		cpu.WriteDirect(SFR_BANK_SP_H, byte(start>>8))
		cpu.WriteDirect(SFR_BANK_RET, 0xF1)
		if got := banker.BankStackPtr(); got != start-1 {
			t.Fatalf("push from 0x%04X: ptr = 0x%04X, want 0x%04X", start, got, start-1)
		}
		if got := cpu.XDATA[start-1]; got != 0xF1 {
			t.Fatalf("push from 0x%04X: XDATA[0x%04X] = 0x%02X, want 0xF1", start, start-1, got)
		}
		if got := cpu.ReadDirect(SFR_BANK_RET); got != 0xF1 || banker.BankStackPtr() != start {
			t.Fatalf("pop back to 0x%04X: got (0x%02X, 0x%04X), want (0xF1, 0x%04X)",
				start, got, banker.BankStackPtr(), start)
		}
	}

	// Unmapped 0xC000..0xFFFF (matching RTL8372 silicon BA0_PP: A2 00):
	// push stores only in TOS latch without mutating XDATA, pop returns TOS then prefetches 0x00.
	cpu.XDATA[XDATASRAMLimit] = 0x5A
	cpu.WriteDirect(SFR_BANK_SP_L, byte((XDATASRAMLimit+1)&0xFF))
	cpu.WriteDirect(SFR_BANK_SP_H, byte((XDATASRAMLimit+1)>>8))
	cpu.WriteDirect(SFR_BANK_RET, 0xC3)
	if cpu.XDATA[XDATASRAMLimit] != 0x5A {
		t.Fatalf("push to 0x%04X mutated unmapped XDATA: got 0x%02X, want 0x5A", XDATASRAMLimit, cpu.XDATA[XDATASRAMLimit])
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0xC3 || banker.BankStackPtr() != XDATASRAMLimit+1 {
		t.Fatalf("unmapped 0xC000 pop = (0x%02X, 0x%04X), want (0xC3, 0x%04X)", got, banker.BankStackPtr(), XDATASRAMLimit+1)
	}
	cpu.XDATA[0xFFFF] = 0x77
	cpu.XDATA[0xFFFE] = 0x88
	cpu.WriteDirect(SFR_BANK_SP_L, 0x00)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x00)
	cpu.WriteDirect(SFR_BANK_RET, 0xA1)
	cpu.WriteDirect(SFR_BANK_RET, 0xA2)
	if banker.BankStackPtr() != 0xFFFE || cpu.XDATA[0xFFFF] != 0x77 || cpu.XDATA[0xFFFE] != 0x88 {
		t.Fatalf("wrap push mutated unmapped XDATA: ptr=0x%04X [FFFF]=0x%02X [FFFE]=0x%02X",
			banker.BankStackPtr(), cpu.XDATA[0xFFFF], cpu.XDATA[0xFFFE])
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0xA2 || banker.BankStackPtr() != 0xFFFF {
		t.Fatalf("BA0_PP pop 1 = (0x%02X, 0x%04X), want (0xA2, 0xFFFF)", got, banker.BankStackPtr())
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x00 || banker.BankStackPtr() != 0x0000 {
		t.Fatalf("BA0_PP pop 2 = (0x%02X, 0x%04X), want (0x00, 0x0000)", got, banker.BankStackPtr())
	}

	// Deep push (> 512 entries) succeeds without an artificial slice cap.
	cpu.WriteDirect(SFR_BANK_SP_L, 0x00)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x80)
	const depth = 600
	for i := range depth {
		cpu.WriteDirect(SFR_BANK_RET, byte(i+1))
	}
	if got := banker.BankStackPtr(); got != 0x8000-depth {
		t.Fatalf("BankStackPtr after %d pushes = 0x%04X, want 0x%04X", depth, got, 0x8000-depth)
	}
	for i := depth - 1; i >= 0; i-- {
		if got := cpu.ReadDirect(SFR_BANK_RET); got != byte(i+1) {
			t.Fatalf("deep pop %d = 0x%02X, want 0x%02X", i, got, byte(i+1))
		}
	}

	banker.Reset()
	if banker.BankStackPtr() != DefaultBankStackTop || cpu.RawSFR(SFR_BANK_RET) != 0 || cpu.RawSFR(SFR_XDATA_BANK) != DefaultXDATABank {
		t.Fatalf("after Reset: ptr=0x%04X bb=0x%02X x97=0x%02X",
			banker.BankStackPtr(), cpu.RawSFR(SFR_BANK_RET), cpu.RawSFR(SFR_XDATA_BANK))
	}

	// Direct cpu.Reset() (e.g., standalone ASIC fallback without Machine.softReset) also restores defaults.
	cpu.WriteDirect(SFR_XDATA_BANK, 0x00)
	cpu.WriteDirect(SFR_BANK_SP_L, 0x34)
	cpu.WriteDirect(SFR_BANK_SP_H, 0x12)
	cpu.WriteDirect(SFR_BANK_RET, 0x7E)
	cpu.Reset()
	if banker.BankStackPtr() != DefaultBankStackTop || cpu.RawSFR(SFR_BANK_RET) != 0 || cpu.RawSFR(SFR_XDATA_BANK) != DefaultXDATABank {
		t.Fatalf("after cpu.Reset: ptr=0x%04X bb=0x%02X x97=0x%02X",
			banker.BankStackPtr(), cpu.RawSFR(SFR_BANK_RET), cpu.RawSFR(SFR_XDATA_BANK))
	}
}

func TestCodeBankerXDATABankMapping(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x40000)
	raw[0], raw[1] = 0x00, 0x40
	// Populate distinct markers at offset +0x0000 (XDATA 0x4000) and +0x7FFF (XDATA 0xBFFF) for banks 1..4.
	for bank := 1; bank <= 4; bank++ {
		base := 0x004000 + (bank-1)*0xC000
		raw[base+0x0000] = byte(0x10 + bank)
		raw[base+0x4000] = byte(0x20 + bank)
		raw[base+0x7FFF] = byte(0x30 + bank)
	}

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	// Cold reset defaults SFR_XDATA_BANK (0x97) to 1.
	if got := cpu.RawSFR(SFR_XDATA_BANK); got != 1 {
		t.Fatalf("cold SFR_XDATA_BANK = 0x%02X, want 0x01", got)
	}
	// Seed SRAM with 0x97=0.
	cpu.WriteDirect(SFR_XDATA_BANK, 0x00)
	cpu.WriteX(0x3FFF, 0xA3)
	cpu.WriteX(0x4000, 0xA4)
	cpu.WriteX(0x8000, 0xA8)
	cpu.WriteX(0xBFFF, 0xAB)
	cpu.WriteX(0xC000, 0xAC)

	// 0x97=0 reads back SRAM.
	if cpu.ReadX(0x3FFF) != 0xA3 || cpu.ReadX(0x4000) != 0xA4 || cpu.ReadX(0x8000) != 0xA8 ||
		cpu.ReadX(0xBFFF) != 0xAB || cpu.ReadX(0xC000) != 0xAC {
		t.Fatal("SFR_XDATA_BANK=0 did not expose SRAM")
	}

	// Banks 1..4 map independently of PSBANK (0x96); 0x56, 0x80, 0xFF clamp to Bank 1.
	for _, tc := range []struct {
		sel    byte
		psbank byte
		want4  byte
		want8  byte
		wantB  byte
	}{
		{0x01, 0x03, 0x11, 0x21, 0x31},
		{0x02, 0x01, 0x12, 0x22, 0x32},
		{0x03, 0x02, 0x13, 0x23, 0x33},
		{0x04, 0x01, 0x14, 0x24, 0x34},
		{0x56, 0x03, 0x11, 0x21, 0x31},
		{0x80, 0x03, 0x11, 0x21, 0x31},
		{0xFF, 0x03, 0x11, 0x21, 0x31},
	} {
		cpu.WriteDirect(SFR_XDATA_BANK, tc.sel)
		cpu.SetRawSFR(mcs51.SFR_PSBANK, tc.psbank)
		if cpu.ReadX(0x3FFF) != 0xA3 || cpu.ReadX(0xC000) != 0xAC {
			t.Fatalf("0x97=0x%02X leaked outside 0x4000..0xBFFF", tc.sel)
		}
		if g4, g8, gB := cpu.ReadX(0x4000), cpu.ReadX(0x8000), cpu.ReadX(0xBFFF); g4 != tc.want4 || g8 != tc.want8 || gB != tc.wantB {
			t.Fatalf("0x97=0x%02X PSBANK=0x%02X: got (%02X,%02X,%02X), want (%02X,%02X,%02X)",
				tc.sel, tc.psbank, g4, g8, gB, tc.want4, tc.want8, tc.wantB)
		}
	}

	// MOVX writes to 0x4000..0xBFFF while 0x97!=0 are dropped (underlying SRAM unchanged).
	cpu.WriteDirect(SFR_XDATA_BANK, 0x01)
	cpu.WriteX(0x4000, 0x55)
	cpu.WriteX(0x3FFF, 0x66)
	cpu.WriteX(0xC000, 0x77)
	cpu.WriteDirect(SFR_XDATA_BANK, 0x00)
	if cpu.ReadX(0x4000) != 0xA4 || cpu.ReadX(0x3FFF) != 0x66 || cpu.ReadX(0xC000) != 0x77 {
		t.Fatalf("write gating failed: 3FFF=%02X 4000=%02X C000=%02X",
			cpu.ReadX(0x3FFF), cpu.ReadX(0x4000), cpu.ReadX(0xC000))
	}

	// MOVX @Ri via MPAGE also observes 0x97 mapping.
	copy(banker.CommonCode[:], []byte{
		0x75, 0x92, 0x40, // MOV MPAGE, #0x40
		0x78, 0x00, // MOV R0, #0x00
		0xE2,       // MOVX A, @R0
		0x80, 0xFE, // SJMP $
	})
	cpu.WriteDirect(SFR_XDATA_BANK, 0x03)
	cpu.PC = 0
	cpu.Step()
	cpu.Step()
	cpu.Step()
	if cpu.A() != 0x13 {
		t.Fatalf("MOVX @R0 with MPAGE=0x40, 0x97=3 got 0x%02X, want 0x13", cpu.A())
	}
}

func TestCodeBankerDirectWindowsMatchReadCode(t *testing.T) {
	// 192 KB flash (enclosing 256 KB mask 0x3FFFF) exercises common code, contiguous banks,
	// truncated tail fallback, wrap-around boundary banks, PSBANK=0, PSBANK>=0x56, and Reset.
	raw := bytes.Repeat([]byte{0xDD}, 0x30000)
	raw[0], raw[1] = 0x00, 0x40
	// Common code routine at 0x0000:
	//   90 40 00  MOV DPTR, #0x4000
	//   E4        CLR A
	//   93        MOVC A, @A+DPTR
	//   80 FE     SJMP $
	copy(raw[2:], []byte{0x90, 0x40, 0x00, 0xE4, 0x93, 0x80, 0xFE})
	// Bank 1 (0x004000..0x00FFFF): MOV A, #0x11; MOVC A, @A+DPTR at 0x4000
	raw[0x004000] = 0x74 // MOV A, #0x11
	raw[0x004001] = 0x11
	raw[0x004002] = 0xE4 // CLR A
	raw[0x004003] = 0x93 // MOVC A, @A+DPTR
	raw[0x004004] = 0x80 // SJMP $
	raw[0x004005] = 0xFE
	// Bank 2 (0x010000..0x01BFFF): data marker
	raw[0x010000] = 0xB2
	// Bank 4 (0x028000..0x033FFF): crosses 192 KB boundary mid-window (contiguous up to 0x02FFFF, 0xFF beyond)
	raw[0x028000] = 0x74 // MOV A, #0x44
	raw[0x028001] = 0x44
	raw[0x02FFFF] = 0x4F
	// Wrap-around bank 0x0B: start = 0x004000 + 10*0xC000 = 0x07C000 & 0x3FFFF = 0x03C000 -> PC=0xC000 wraps to 0x004000
	// (Already has raw[0x004000] = 0x74).

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	// Common code execution + MOVC from bank 2 (PSBANK=2).
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x02)
	cpu.Step() // MOV DPTR, #0x4000
	cpu.Step() // CLR A
	cpu.Step() // MOVC A, @A+DPTR
	if cpu.A() != 0xB2 {
		t.Fatalf("MOVC bank 2 = 0x%02X, want 0xB2", cpu.A())
	}

	// PSBANK=0 -> MOVC reads 0x00 via fallback.
	cpu.PC = 0x0003
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x00)
	cpu.Step() // CLR A
	cpu.Step() // MOVC A, @A+DPTR
	if cpu.A() != 0x00 {
		t.Fatalf("MOVC PSBANK=0 = 0x%02X, want 0x00", cpu.A())
	}

	// PSBANK >= 0x56 clamps to bank 1 and executes from banked window.
	cpu.PC = 0x4000
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x56)
	cpu.Step() // MOV A, #0x11
	if cpu.A() != 0x11 {
		t.Fatalf("PSBANK=0x56 MOV A = 0x%02X, want 0x11", cpu.A())
	}
	cpu.Step() // CLR A
	cpu.Step() // MOVC A, @A+DPTR -> reads 0x74 (first byte of bank 1)
	if cpu.A() != 0x74 {
		t.Fatalf("PSBANK=0x56 MOVC = 0x%02X, want 0x74", cpu.A())
	}

	// Truncated bank 4 crosses 192 KB boundary -> falls back cleanly to ReadCode.
	cpu.PC = 0x4000
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x04)
	cpu.Step() // MOV A, #0x44
	if cpu.A() != 0x44 {
		t.Fatalf("PSBANK=0x04 MOV A = 0x%02X, want 0x44", cpu.A())
	}
	cpu.SetDPTR(0xBFFF) // 0x028000 + 0x7FFF = 0x02FFFF -> 0x4F
	cpu.PC = 0x0003
	cpu.Step() // CLR A
	cpu.Step() // MOVC
	if cpu.A() != 0x4F {
		t.Fatalf("PSBANK=0x04 MOVC@0xBFFF = 0x%02X, want 0x4F", cpu.A())
	}
	cpu.SetDPTR(0xC000) // 0x030000 (unpopulated tail) -> 0xFF
	cpu.PC = 0x0003
	cpu.Step() // CLR A
	cpu.Step() // MOVC
	if cpu.A() != 0xFF {
		t.Fatalf("PSBANK=0x04 MOVC@0xC000 = 0x%02X, want 0xFF", cpu.A())
	}

	// Wrap-around bank 0x0B at PC=0xC000 maps to flash offset 0x004000.
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x0B)
	cpu.SetDPTR(0xC000)
	cpu.PC = 0x0003
	cpu.Step() // CLR A
	cpu.Step() // MOVC
	if cpu.A() != 0x74 {
		t.Fatalf("PSBANK=0x0B MOVC@0xC000 = 0x%02X, want 0x74", cpu.A())
	}

	// CommonCode Reload/Reset updates visible instructions through the direct window.
	fc.Data[2+4] = 0x00 // replace something? Let's patch 0x0000 to MOV A, #0x77 (74 77)
	fc.Data[2] = 0x74
	fc.Data[3] = 0x77
	banker.Reset()
	cpu.PC = 0x0000
	cpu.Step()
	if cpu.A() != 0x77 {
		t.Fatalf("CommonCode after Reset MOV A = 0x%02X, want 0x77", cpu.A())
	}
}

func TestCodeBankerMOVCWrapAndWindowsParity(t *testing.T) {
	// 192 KB flash (enclosing 256 KB mask 0x3FFFF) exercises common<->bank boundary,
	// truncated bank tail, wraparound bank, PSBANK=0x00, 0x01, 0x2B (maps to 0x3C000,
	// past the end of the 192 KB data, exercising out-of-range fallback), 0x55, 0x56, and 0xFF.
	raw := make([]byte, 0x30000)
	for i := range raw {
		raw[i] = byte((i*37 + (i>>8)*13 + (i>>16)*7) & 0xFF)
	}
	raw[0], raw[1] = 0x00, 0x40

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpuWin := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpuWin)

	// Give cpuSlow its own CodeBanker with direct code windows cleared so it always uses ReadCode.
	bankerSlow := NewCodeBanker(fc)
	cpuSlow := mcs51.NewCPU(bankerSlow.ReadCode)
	bankerSlow.AttachCPU(cpuSlow)
	cpuSlow.SetCodeWindows(nil, nil)

	// 1. Assert byte-for-byte parity across all 256 PSBANK values and boundary PCs.
	boundaryPCs := []uint16{0x0000, 0x0001, 0x3FFE, 0x3FFF, 0x4000, 0x4001, 0x7FFF, 0xBFFF, 0xC000, 0xFFFE, 0xFFFF}
	for psbank := range 256 {
		cpuWin.SetRawSFR(mcs51.SFR_PSBANK, byte(psbank))
		cpuSlow.SetRawSFR(mcs51.SFR_PSBANK, byte(psbank))
		for _, pc := range boundaryPCs {
			// Execute MOVC A, @A+DPTR at PC=0x0000 (common code) pointing at target pc.
			banker.CommonCode[0] = 0xE4 // CLR A
			banker.CommonCode[1] = 0x93 // MOVC A, @A+DPTR
			bankerSlow.CommonCode[0] = 0xE4
			bankerSlow.CommonCode[1] = 0x93
			cpuWin.PC, cpuSlow.PC = 0, 0
			cpuWin.SetDPTR(pc)
			cpuSlow.SetDPTR(pc)
			cpuWin.Step()
			cpuWin.Step()
			cpuSlow.Step()
			cpuSlow.Step()
			if cpuWin.A() != cpuSlow.A() {
				t.Fatalf("PSBANK=0x%02X pc=0x%04X: window MOVC=0x%02X, ReadCode MOVC=0x%02X",
					psbank, pc, cpuWin.A(), cpuSlow.A())
			}
		}
	}

	// 2. Execute MOVC A, @A+PC and PC wrap across 0x3FFF->0x4000 and 0xFFFF->0x0000 on both CPUs.
	for _, psbank := range []byte{0x00, 0x01, 0x2B, 0x55, 0x56, 0xFF} {
		// 0x3FFF -> 0x4000 (common code tail executes MOVC A, @A+PC with A=0 -> reads 0x4000)
		banker.CommonCode[0x3FFF] = 0x83
		bankerSlow.CommonCode[0x3FFF] = 0x83
		cpuWin.SetRawSFR(mcs51.SFR_PSBANK, psbank)
		cpuSlow.SetRawSFR(mcs51.SFR_PSBANK, psbank)
		cpuWin.PC, cpuSlow.PC = 0x3FFF, 0x3FFF
		cpuWin.SetA(0)
		cpuSlow.SetA(0)
		cpuWin.Step()
		cpuSlow.Step()
		if cpuWin.PC != 0x4000 || cpuSlow.PC != 0x4000 || cpuWin.A() != cpuSlow.A() {
			t.Fatalf("PSBANK=0x%02X 0x3FFF->0x4000: win=(PC=0x%04X A=0x%02X) slow=(PC=0x%04X A=0x%02X)",
				psbank, cpuWin.PC, cpuWin.A(), cpuSlow.PC, cpuSlow.A())
		}
	}
	// 0xFFFF -> 0x0000 (bank 1 tail executes MOVC A, @A+PC with A=2 -> reads CommonCode[2])
	raw[0x00FFFF] = 0x83 // bank 1 offset for PC=0xFFFF
	banker.CommonCode[2] = 0xAB
	bankerSlow.CommonCode[2] = 0xAB
	cpuWin.SetRawSFR(mcs51.SFR_PSBANK, 0x01)
	cpuSlow.SetRawSFR(mcs51.SFR_PSBANK, 0x01)
	cpuWin.PC, cpuSlow.PC = 0xFFFF, 0xFFFF
	cpuWin.SetA(2)
	cpuSlow.SetA(2)
	cpuWin.Step()
	cpuSlow.Step()
	if cpuWin.PC != 0x0000 || cpuSlow.PC != 0x0000 || cpuWin.A() != 0xAB || cpuSlow.A() != 0xAB {
		t.Fatalf("0xFFFF->0x0000 MOVC @A+PC: win=(PC=0x%04X A=0x%02X) slow=(PC=0x%04X A=0x%02X)",
			cpuWin.PC, cpuWin.A(), cpuSlow.PC, cpuSlow.A())
	}

	// 3. 2 MB flash wrap-boundary check for PSBANK=0x2B (base 0x1FC000, straddling the 2 MB end; both CPUs fall back to ReadCode).
	raw2M := make([]byte, 0x200000)
	raw2M[0], raw2M[1] = 0x00, 0x40
	raw2M[0x1FC000] = 0x7A // PC=0x4000 (start of bank 0x2B)
	raw2M[0x1FFFFF] = 0x7B // PC=0x7FFF (last byte of 2 MB)
	raw2M[0x000000] = 0x7C // PC=0x8000 (wrapped to 0x000000)
	raw2M[0x003FFF] = 0x7D // PC=0xBFFF
	fc2M := NewFlashController(FlashMedia{Data: raw2M})
	b2MWin := NewCodeBanker(fc2M)
	c2MWin := mcs51.NewCPU(b2MWin.ReadCode)
	b2MWin.AttachCPU(c2MWin)
	b2MSlow := NewCodeBanker(fc2M)
	c2MSlow := mcs51.NewCPU(b2MSlow.ReadCode)
	b2MSlow.AttachCPU(c2MSlow)
	c2MSlow.SetCodeWindows(nil, nil)

	b2MWin.CommonCode[0], b2MWin.CommonCode[1] = 0xE4, 0x93
	b2MSlow.CommonCode[0], b2MSlow.CommonCode[1] = 0xE4, 0x93
	c2MWin.SetRawSFR(mcs51.SFR_PSBANK, 0x2B)
	c2MSlow.SetRawSFR(mcs51.SFR_PSBANK, 0x2B)
	for _, tc := range []struct {
		pc   uint16
		want byte
	}{
		{0x4000, 0x7A},
		{0x7FFF, 0x7B},
		{0x8000, 0x7C},
		{0xBFFF, 0x7D},
	} {
		c2MWin.PC, c2MSlow.PC = 0, 0
		c2MWin.SetDPTR(tc.pc)
		c2MSlow.SetDPTR(tc.pc)
		c2MWin.Step()
		c2MWin.Step()
		c2MSlow.Step()
		c2MSlow.Step()
		if c2MWin.A() != tc.want || c2MSlow.A() != tc.want {
			t.Fatalf("2M PSBANK=0x2B pc=0x%04X: win=0x%02X slow=0x%02X want=0x%02X",
				tc.pc, c2MWin.A(), c2MSlow.A(), tc.want)
		}
	}
}

func TestCodeBankerAttachCPUIdempotentAndCPUScoped(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw[0], raw[1] = 0x00, 0x40
	raw[0x004000] = 0xB1

	banker := NewCodeBanker(NewFlashController(FlashMedia{Data: raw}))
	cpu1 := mcs51.NewCPU(banker.ReadCode)
	cpu2 := mcs51.NewCPU(banker.ReadCode)

	// Attach -> detach (nil) -> re-attach must not duplicate XDATA or reset hooks.
	banker.AttachCPU(cpu1)
	banker.AttachCPU(nil)
	banker.AttachCPU(cpu1)
	if got := len(banker.hookedCPUs); got != 1 {
		t.Fatalf("len(hookedCPUs) after re-attach via nil = %d, want 1", got)
	}
	if got := cpu1.ReadX(0x4000); got != 0xB1 {
		t.Fatalf("cpu1 ReadX(0x4000) = 0x%02X, want 0xB1", got)
	}

	// Switching banker.cpu to cpu2 must not break cpu1's SFR_BANK_RET hooks or reset hook.
	banker.AttachCPU(cpu2)
	if got := len(banker.hookedCPUs); got != 2 {
		t.Fatalf("len(hookedCPUs) after attaching cpu2 = %d, want 2", got)
	}
	cpu1.WriteDirect(SFR_BANK_SP_L, 0x00)
	cpu1.WriteDirect(SFR_BANK_SP_H, 0x20)
	cpu2.WriteDirect(SFR_BANK_SP_L, 0x00)
	cpu2.WriteDirect(SFR_BANK_SP_H, 0x30)
	cpu2.WriteDirect(SFR_XDATA_BANK, 0x00)

	cpu1.WriteDirect(SFR_BANK_RET, 0x44)
	if got := bankStackPtr(cpu1); got != 0x1FFF {
		t.Fatalf("cpu1 ptr after push = 0x%04X, want 0x1FFF", got)
	}
	if cpu1.XDATA[0x1FFF] != 0x44 {
		t.Fatalf("cpu1 XDATA[0x1FFF] = 0x%02X, want 0x44", cpu1.XDATA[0x1FFF])
	}
	if got := bankStackPtr(cpu2); got != 0x3000 {
		t.Fatalf("cpu2 ptr mutated by cpu1 push: got 0x%04X, want 0x3000", got)
	}
	if got := cpu1.ReadDirect(SFR_BANK_RET); got != 0x44 || bankStackPtr(cpu1) != 0x2000 {
		t.Fatalf("cpu1 pop = (0x%02X, 0x%04X), want (0x44, 0x2000)", got, bankStackPtr(cpu1))
	}

	// Resetting cpu1 restores cpu1's banker SFRs without touching cpu2.
	cpu1.WriteDirect(SFR_XDATA_BANK, 0x00)
	cpu1.Reset()
	if cpu1.RawSFR(SFR_XDATA_BANK) != DefaultXDATABank || bankStackPtr(cpu1) != DefaultBankStackTop {
		t.Fatalf("cpu1 after Reset: x97=0x%02X ptr=0x%04X", cpu1.RawSFR(SFR_XDATA_BANK), bankStackPtr(cpu1))
	}
	if cpu2.RawSFR(SFR_XDATA_BANK) != 0x00 || bankStackPtr(cpu2) != 0x3000 {
		t.Fatalf("cpu2 mutated by cpu1.Reset: x97=0x%02X ptr=0x%04X", cpu2.RawSFR(SFR_XDATA_BANK), bankStackPtr(cpu2))
	}
}

func TestCodeBankerCodeFetchValidAndBankStackRangeFault(t *testing.T) {
	// 128 KB flash, all erased (0xFF) except CommonCode page 0 (0x0002..0x0FFF) and bank 1 page at 0x4000.
	raw := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2+0x0010] = 0xFF // valid MOV R7, A inside programmed CommonCode page 0
	raw[2+0x0011] = 0x00 // NOP so page 0 is not erased
	raw[0x004000] = 0x00 // programmed bank 1 page 0x04

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)
	fc.AttachSFRs(cpu)

	// Valid opcode 0xFF inside a programmed page does NOT fault.
	cpu.PC = 0x0010
	if res := cpu.StepWithResult(); res.Faults != 0 || res.Opcode != 0xFF {
		t.Fatalf("valid 0xFF in programmed CommonCode page 0 faulted: %+v", res)
	}

	// Erased CommonCode page 1 (0x1000..0x1FFF) faults.
	cpu.PC = 0x1000
	if res := cpu.StepWithResult(); res.Faults != mcs51.FaultUnmappedFetch {
		t.Fatalf("erased CommonCode page 1 = %+v, want FaultUnmappedFetch", res)
	}

	// PSBANK == 0, PSBANK > MaxCodeBank, and offset past len(flash.Data) all fault.
	for _, tc := range []struct {
		name string
		bank byte
		pc   uint16
		want bool
	}{
		{"bank0", 0x00, 0x4000, false},
		{"bank1_programmed", 0x01, 0x4000, true},
		{"bank1_erased_page", 0x01, 0x6000, false},
		{"bank_over_max", MaxCodeBank + 1, 0x4000, false},
		{"past_flash_end", 0x04, 0x4000, false},
	} {
		if got := banker.CodeFetchValid(tc.pc, tc.bank); got != tc.want {
			t.Errorf("%s: CodeFetchValid(0x%04X, 0x%02X) = %v, want %v", tc.name, tc.pc, tc.bank, got, tc.want)
		}
	}

	// Verify SPI PageProgram and SectorErase invalidate FlashController's lazy erased-page cache.
	if banker.CodeFetchValid(0x6000, 0x01) {
		t.Fatal("bank 1 offset 0x6000 (flash 0x6000) should start erased")
	}
	writeFlashCmd := func(tconf, cmd byte, addr uint32, data byte) {
		cpu.SetRawSFR(SFR_FLASH_TCONF, tconf)
		cpu.SetRawSFR(SFR_FLASH_CMD, cmd)
		cpu.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
		cpu.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
		cpu.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
		cpu.SetRawSFR(SFR_FLASH_DATA0, data)
		fc.execCommand(cpu)
		cpu.Cycles += flashBusyEraseCycles
	}
	writeFlashCmd(0x18, SPICmdWriteEnable, 0, 0)
	writeFlashCmd(0x09, SPICmdPageProgram, 0x006000, 0x00)
	if !banker.CodeFetchValid(0x6000, 0x01) {
		t.Fatal("CodeFetchValid stayed stale after SPI PageProgram")
	}
	writeFlashCmd(0x18, SPICmdWriteEnable, 0, 0)
	writeFlashCmd(0x08, SPICmdSectorErase, 0x006000, 0)
	if banker.CodeFetchValid(0x6000, 0x01) {
		t.Fatal("CodeFetchValid stayed stale after SPI SectorErase")
	}

	// Reload clears CommonCode page cache.
	copy(fc.Data[2+0x1000:], []byte{0x00})
	if banker.CodeFetchValid(0x1000, 0x01) {
		t.Fatal("CommonCode page 1 should still be cached erased before Reload")
	}
	banker.Reload()
	if !banker.CodeFetchValid(0x1000, 0x01) {
		t.Fatal("CommonCode page 1 should become valid after Reload")
	}

	// Bank-stack (SFR_BANK_RET 0xBB) range checks:
	// Valid 0x8000 push/pop and boundary 0xC000 -> 0xBFFF -> 0xC000 must not fault.
	banker.CommonCode[0x0020], banker.CommonCode[0x0021], banker.CommonCode[0x0022] = 0x75, SFR_BANK_RET, 0x05 // MOV 0xBB, #5
	banker.CommonCode[0x0023], banker.CommonCode[0x0024] = 0xE5, SFR_BANK_RET                                  // MOV A, 0xBB
	banker.commonPageStatus[0] = 0

	cpu.SetRawSFR(SFR_BANK_SP_L, 0x00)
	cpu.SetRawSFR(SFR_BANK_SP_H, 0x80)
	cpu.PC = 0x0020
	if res := cpu.StepWithResult(); res.Faults != 0 {
		t.Fatalf("valid push from 0x8000 faulted: %+v", res)
	}
	if res := cpu.StepWithResult(); res.Faults != 0 {
		t.Fatalf("valid pop from 0x7FFF faulted: %+v", res)
	}

	cpu.SetRawSFR(SFR_BANK_SP_L, 0x00)
	cpu.SetRawSFR(SFR_BANK_SP_H, 0xC0)
	cpu.PC = 0x0020
	if res := cpu.StepWithResult(); res.Faults != 0 || bankStackPtr(cpu) != 0xBFFF {
		t.Fatalf("push 0xC000->0xBFFF faulted or wrong ptr: %+v ptr=0x%04X", res, bankStackPtr(cpu))
	}
	if res := cpu.StepWithResult(); res.Faults != 0 || bankStackPtr(cpu) != 0xC000 {
		t.Fatalf("pop 0xBFFF->0xC000 faulted or wrong ptr: %+v ptr=0x%04X", res, bankStackPtr(cpu))
	}

	// Pop at 0xC000 (old >= XDATASRAMLimit) faults.
	cpu.PC = 0x0023
	if res := cpu.StepWithResult(); res.Faults != mcs51.FaultBankStackRange {
		t.Fatalf("pop at 0xC000 = %+v, want FaultBankStackRange", res)
	}

	// Push from 0xC001 (ptr=0xC000 >= XDATASRAMLimit) faults.
	cpu.SetRawSFR(SFR_BANK_SP_L, 0x01)
	cpu.SetRawSFR(SFR_BANK_SP_H, 0xC0)
	cpu.PC = 0x0020
	if res := cpu.StepWithResult(); res.Faults != mcs51.FaultBankStackRange {
		t.Fatalf("push from 0xC001 = %+v, want FaultBankStackRange", res)
	}
}
