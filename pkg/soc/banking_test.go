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
	banker := NewCodeBanker(nil)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	cpu.WriteDirect(SFR_BANK_RET, 0x02)
	cpu.WriteDirect(SFR_BANK_RET, 0x03)
	cpu.WriteDirect(SFR_BANK_RET, 0x05)
	if got := banker.StackDepth(); got != 3 {
		t.Fatalf("StackDepth = %d, want 3", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x05 {
		t.Fatalf("pop 1 = 0x%02X, want 0x05", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x03 {
		t.Fatalf("pop 2 = 0x%02X, want 0x03", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x02 {
		t.Fatalf("pop 3 = 0x%02X, want 0x02", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x02 {
		t.Fatalf("empty stack fallback = 0x%02X, want 0x02", got)
	}

	for i := range MaxBankStackDepth + 16 {
		cpu.WriteDirect(SFR_BANK_RET, byte(i+1))
	}
	if got := banker.StackDepth(); got != MaxBankStackDepth {
		t.Fatalf("StackDepth capped = %d, want %d", got, MaxBankStackDepth)
	}
	banker.Reset()
	if got := banker.StackDepth(); got != 0 {
		t.Fatalf("StackDepth after Reset = %d, want 0", got)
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
