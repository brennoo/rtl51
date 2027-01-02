package mcs51

import (
	"bytes"
	"testing"
)

func newTestCPU(rom []byte) *CPU {
	c := NewCPU(func(pc uint16) byte {
		if int(pc) < len(rom) {
			return rom[pc]
		}
		return 0x00
	})
	return c
}

func edgeMapNonZero(buf []byte) int {
	n := 0
	for _, b := range buf {
		if b != 0 {
			n++
		}
	}
	return n
}

func TestEdgeMapValidation(t *testing.T) {
	c := newTestCPU([]byte{0x80, 0xFE}) // SJMP $
	origMain := make([]byte, 64)
	origISR := make([]byte, 64)

	if err := c.SetEdgeMap(origMain); err != nil {
		t.Fatalf("SetEdgeMap(64): %v", err)
	}
	if err := c.SetISREdgeMap(origISR); err != nil {
		t.Fatalf("SetISREdgeMap(64): %v", err)
	}

	for _, bad := range []int{3, 5, 6, 48, 65, 1000, 65535} {
		b := make([]byte, bad)
		if err := c.SetEdgeMap(b); err == nil {
			t.Errorf("SetEdgeMap(%d) succeeded, want error", bad)
		}
		if err := c.SetISREdgeMap(b); err == nil {
			t.Errorf("SetISREdgeMap(%d) succeeded, want error", bad)
		}
	}

	// Failed validations must not disturb previously installed maps.
	c.Step()
	if edgeMapNonZero(origMain) != 1 {
		t.Fatalf("origMain non-zero = %d, want 1 after failed SetEdgeMap", edgeMapNonZero(origMain))
	}

	for _, size := range []int{1, 64, 65536, 131072} {
		b := make([]byte, size)
		if err := c.SetEdgeMap(b); err != nil {
			t.Errorf("SetEdgeMap(%d): %v", size, err)
		}
		if err := c.SetISREdgeMap(b); err != nil {
			t.Errorf("SetISREdgeMap(%d): %v", size, err)
		}
	}

	// nil and empty disable without error.
	if err := c.SetEdgeMap([]byte{}); err != nil {
		t.Fatalf("SetEdgeMap(empty): %v", err)
	}
	if err := c.SetISREdgeMap(nil); err != nil {
		t.Fatalf("SetISREdgeMap(nil): %v", err)
	}
	if (c.postStep & postStepEdge) != 0 {
		t.Fatal("postStepEdge should be false when both maps are disabled")
	}
}

func TestEdgeMapControlFlowOpcodeTable(t *testing.T) {
	if isControlFlow[0x32] {
		t.Fatal("RETI (0x32) must not be marked as control flow")
	}
	wantCount := 49
	gotCount := 0
	for _, v := range isControlFlow {
		if v {
			gotCount++
		}
	}
	if gotCount != wantCount {
		t.Fatalf("isControlFlow count = %d, want %d", gotCount, wantCount)
	}
}

func TestEdgeMapControlFlowTransitions(t *testing.T) {
	t.Run("non-control-flow ignored", func(t *testing.T) {
		rom := []byte{
			0x00,       // NOP
			0x74, 0x05, // MOV A, #5
			0x24, 0x03, // ADD A, #3
			0xF0, // MOVX @DPTR, A
			0xE0, // MOVX A, @DPTR
			0x00, // NOP
		}
		c := newTestCPU(rom)
		buf := make([]byte, 65536)
		if err := c.SetEdgeMap(buf); err != nil {
			t.Fatal(err)
		}
		for range 6 {
			c.Step()
		}
		if got := edgeMapNonZero(buf); got != 0 {
			t.Fatalf("non-control-flow steps wrote %d edges, want 0", got)
		}
	})

	t.Run("taken vs not-taken conditional branches", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*CPU)
			prog  []byte
		}{
			{"JZ", func(c *CPU) { c.SetA(0) }, []byte{0x60, 0x02, 0x00, 0x00, 0x00}},
			{"JNZ", func(c *CPU) { c.SetA(1) }, []byte{0x70, 0x02, 0x00, 0x00, 0x00}},
			{"JC", func(c *CPU) { c.SetCY(true) }, []byte{0x40, 0x02, 0x00, 0x00, 0x00}},
			{"JNC", func(c *CPU) { c.SetCY(false) }, []byte{0x50, 0x02, 0x00, 0x00, 0x00}},
			{"JB", func(c *CPU) { c.IRAM[0x20] = 0x01 }, []byte{0x20, 0x00, 0x02, 0x00, 0x00, 0x00}},
			{"JNB", func(c *CPU) { c.IRAM[0x20] = 0x00 }, []byte{0x30, 0x00, 0x02, 0x00, 0x00, 0x00}},
			{"JBC", func(c *CPU) { c.IRAM[0x20] = 0x01 }, []byte{0x10, 0x00, 0x02, 0x00, 0x00, 0x00}},
			{"CJNE_A_imm", func(c *CPU) { c.SetA(1) }, []byte{0xB4, 0x02, 0x02, 0x00, 0x00, 0x00}},
			{"DJNZ_R7", func(c *CPU) { c.SetR(7, 2) }, []byte{0xDF, 0x02, 0x00, 0x00, 0x00}},
			{"DJNZ_direct", func(c *CPU) { c.IRAM[0x30] = 2 }, []byte{0xD5, 0x30, 0x02, 0x00, 0x00, 0x00}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bufTaken := make([]byte, 65536)
				c1 := newTestCPU(tc.prog)
				tc.setup(c1)
				if err := c1.SetEdgeMap(bufTaken); err != nil {
					t.Fatal(err)
				}
				c1.Step()
				if edgeMapNonZero(bufTaken) != 1 {
					t.Fatalf("taken %s recorded %d edges, want 1", tc.name, edgeMapNonZero(bufTaken))
				}

				// Run with inverted condition (not-taken path).
				bufNotTaken := make([]byte, 65536)
				c2 := newTestCPU(tc.prog)
				switch tc.name {
				case "JZ":
					c2.SetA(1)
				case "JNZ":
					c2.SetA(0)
				case "JC":
					c2.SetCY(false)
				case "JNC":
					c2.SetCY(true)
				case "JB", "JBC":
					c2.IRAM[0x20] = 0x00
				case "JNB":
					c2.IRAM[0x20] = 0x01
				case "CJNE_A_imm":
					c2.SetA(2)
				case "DJNZ_R7":
					c2.SetR(7, 1)
				case "DJNZ_direct":
					c2.IRAM[0x30] = 1
				}
				if err := c2.SetEdgeMap(bufNotTaken); err != nil {
					t.Fatal(err)
				}
				c2.Step()
				if edgeMapNonZero(bufNotTaken) != 1 {
					t.Fatalf("not-taken %s recorded %d edges, want 1", tc.name, edgeMapNonZero(bufNotTaken))
				}
				if bytes.Equal(bufTaken, bufNotTaken) {
					t.Fatalf("%s taken and not-taken paths produced identical edge maps", tc.name)
				}
			})
		}
	})

	t.Run("unconditional jumps calls ret directionality and saturation", func(t *testing.T) {
		rom := make([]byte, 0x200)
		// 0x0000: LJMP 0x0020
		rom[0x00], rom[0x01], rom[0x02] = 0x02, 0x00, 0x20
		// 0x0020: LCALL 0x0040
		rom[0x20], rom[0x21], rom[0x22] = 0x12, 0x00, 0x40
		// 0x0023: ACALL 0x0050
		rom[0x23], rom[0x24] = 0x11, 0x50
		// 0x0025: AJMP 0x0060
		rom[0x25], rom[0x26] = 0x01, 0x60
		// 0x0040: RET
		rom[0x40] = 0x22
		// 0x0050: RET
		rom[0x50] = 0x22
		// 0x0060: MOV DPTR, #0x0070; CLR A; JMP @A+DPTR
		rom[0x60], rom[0x61], rom[0x62] = 0x90, 0x00, 0x70
		rom[0x63] = 0xE4
		rom[0x64] = 0x73
		// 0x0070: SJMP $ (self-loop)
		rom[0x70], rom[0x71] = 0x80, 0xFE

		c := newTestCPU(rom)
		buf := make([]byte, 65536)
		if err := c.SetEdgeMap(buf); err != nil {
			t.Fatal(err)
		}
		for range 300 {
			c.Step()
		}
		// 7 distinct transitions: LJMP, LCALL, RET, ACALL, RET, AJMP, JMP@A+DPTR, plus SJMP self-loop.
		if got := edgeMapNonZero(buf); got < 7 {
			t.Fatalf("recorded %d distinct edges, want >= 7", got)
		}
		// Self-loop at 0x0070 ran ~290 times and must saturate at 0xFF rather than wrap.
		idxSelf := uint((edgeLoc(0, 0x0070)>>1)^edgeLoc(0, 0x0070)) & uint(len(buf)-1)
		if got := buf[idxSelf]; got != 0xFF {
			t.Fatalf("self-loop counter = %d, want saturated 255", got)
		}

		// Verify directionality: (0x0010 -> 0x0020) != (0x0020 -> 0x0010).
		if ((edgeLoc(0, 0x0010) >> 1) ^ edgeLoc(0, 0x0020)) == ((edgeLoc(0, 0x0020) >> 1) ^ edgeLoc(0, 0x0010)) {
			t.Fatal("edge hash is not directional")
		}
	})
}

func TestEdgeMapBankCanonicalization(t *testing.T) {
	// Common code (< 0x4000): SJMP $ at 0x0100.
	runCommon := func(psbank byte) []byte {
		rom := make([]byte, 0x200)
		rom[0x0100], rom[0x0101] = 0x80, 0xFE
		c := newTestCPU(rom)
		c.PC = 0x0100
		c.SetRawSFR(SFR_PSBANK, psbank)
		buf := make([]byte, 65536)
		if err := c.SetEdgeMap(buf); err != nil {
			t.Fatal(err)
		}
		c.Step()
		return buf
	}
	b1 := runCommon(0x01)
	b2 := runCommon(0x05)
	if !bytes.Equal(b1, b2) {
		t.Fatal("common-code (< 0x4000) edges differed across PSBANK values")
	}

	// Banked code (>= 0x4000): SJMP $ at 0x5000 with different PSBANK values.
	runBanked := func(psbank byte) []byte {
		c := NewCPU(func(pc uint16) byte {
			if pc == 0x5000 {
				return 0x80
			}
			if pc == 0x5001 {
				return 0xFE
			}
			return 0x00
		})
		c.PC = 0x5000
		c.SetRawSFR(SFR_PSBANK, psbank)
		buf := make([]byte, 65536)
		if err := c.SetEdgeMap(buf); err != nil {
			t.Fatal(err)
		}
		c.Step()
		return buf
	}
	k1 := runBanked(0x01)
	k2 := runBanked(0x02)
	if bytes.Equal(k1, k2) {
		t.Fatal("banked-code (>= 0x4000) edges collided across distinct PSBANK values")
	}
}

func TestEdgeMapInterruptIsolation(t *testing.T) {
	rom := make([]byte, 0x100)
	// 0x0000: LJMP 0x0030
	rom[0x00], rom[0x01], rom[0x02] = 0x02, 0x00, 0x30
	// 0x000B: Timer 0 ISR: SJMP 0x000E; 0x000E: RETI
	rom[0x0B], rom[0x0C] = 0x80, 0x01
	rom[0x0E] = 0x32
	// 0x0030: MOV R7, #8; loop: LCALL 0x0050; DJNZ R7, loop; SJMP $
	copy(rom[0x30:], []byte{
		0x7F, 0x08,
		0x12, 0x00, 0x50,
		0xDF, 0xFB,
		0x80, 0xFE,
	})
	// 0x0050: NOP; RET
	rom[0x50], rom[0x51] = 0x00, 0x22

	// Baseline: interrupts disabled; stop as soon as main-line reaches SJMP $ (0x0037).
	base := newTestCPU(rom)
	baseMain := make([]byte, 65536)
	if err := base.SetEdgeMap(baseMain); err != nil {
		t.Fatal(err)
	}
	for steps := 0; base.PC != 0x0037; steps++ {
		if steps > 1000 {
			t.Fatal("base did not reach 0x0037")
		}
		base.Step()
	}

	// Timer 0 firing repeatedly with isrEdgeMap == nil must match baseMain byte-for-byte.
	withIRQNoISRMap := newTestCPU(rom)
	mainNoISR := make([]byte, 65536)
	if err := withIRQNoISRMap.SetEdgeMap(mainNoISR); err != nil {
		t.Fatal(err)
	}
	withIRQNoISRMap.WriteDirect(SFR_TMOD, 0x02)
	withIRQNoISRMap.WriteDirect(SFR_TH0, 0xFE)
	withIRQNoISRMap.WriteDirect(SFR_TL0, 0xFE)
	withIRQNoISRMap.WriteDirect(SFR_TCON, 0x10)
	withIRQNoISRMap.WriteDirect(SFR_IE, 0x82) // EA=1, ET0=1
	for steps := 0; withIRQNoISRMap.PC != 0x0037 || withIRQNoISRMap.irqActiveMask != 0; steps++ {
		if steps > 1000 {
			t.Fatal("withIRQNoISRMap did not reach 0x0037 outside ISR")
		}
		withIRQNoISRMap.Step()
	}
	if !bytes.Equal(mainNoISR, baseMain) {
		t.Fatal("ISR execution polluted main edge map or corrupted edgePrev[0]")
	}

	// With isrEdgeMap attached: main map still matches baseMain, and isrEdgeMap records ISR entry + branch.
	withISRMap := newTestCPU(rom)
	mainWithISR := make([]byte, 65536)
	isrBuf := make([]byte, 65536)
	if err := withISRMap.SetEdgeMap(mainWithISR); err != nil {
		t.Fatal(err)
	}
	if err := withISRMap.SetISREdgeMap(isrBuf); err != nil {
		t.Fatal(err)
	}
	withISRMap.WriteDirect(SFR_TMOD, 0x02)
	withISRMap.WriteDirect(SFR_TH0, 0xFE)
	withISRMap.WriteDirect(SFR_TL0, 0xFE)
	withISRMap.WriteDirect(SFR_TCON, 0x10)
	withISRMap.WriteDirect(SFR_IE, 0x82)
	for steps := 0; withISRMap.PC != 0x0037 || withISRMap.irqActiveMask != 0; steps++ {
		if steps > 1000 {
			t.Fatal("withISRMap did not reach 0x0037 outside ISR")
		}
		withISRMap.Step()
	}
	if !bytes.Equal(mainWithISR, baseMain) {
		t.Fatal("ISR execution with isrEdgeMap polluted main edge map")
	}
	if got := edgeMapNonZero(isrBuf); got < 2 {
		t.Fatalf("isrBuf non-zero = %d, want >= 2 (entry + SJMP)", got)
	}

	// Nested low (1) -> high (3) -> PFI (7) must never panic and must preserve each lower level's edgePrev.
	if got := irqPrioLevel(0); got != 0 {
		t.Fatalf("irqPrioLevel(0) = %d", got)
	}
	if got := irqPrioLevel(1); got != 1 {
		t.Fatalf("irqPrioLevel(1) = %d", got)
	}
	if got := irqPrioLevel(2); got != 2 {
		t.Fatalf("irqPrioLevel(2) = %d", got)
	}
	if got := irqPrioLevel(3); got != 2 {
		t.Fatalf("irqPrioLevel(3) = %d", got)
	}
	if got := irqPrioLevel(4); got != 3 {
		t.Fatalf("irqPrioLevel(4) = %d", got)
	}
	if got := irqPrioLevel(7); got != 3 {
		t.Fatalf("irqPrioLevel(7) = %d", got)
	}

	nestedROM := make([]byte, 0x100)
	// Low ISR at 0x000B: SJMP 0x000E; 0x000E: RETI
	nestedROM[0x0B], nestedROM[0x0C], nestedROM[0x0E] = 0x80, 0x01, 0x32
	// High ISR at 0x0013: SJMP 0x0016; 0x0016: RETI
	nestedROM[0x13], nestedROM[0x14], nestedROM[0x16] = 0x80, 0x01, 0x32
	// PFI ISR at 0x0033: SJMP 0x0036; 0x0036: RETI
	nestedROM[0x33], nestedROM[0x34], nestedROM[0x36] = 0x80, 0x01, 0x32
	nc := newTestCPU(nestedROM)
	nMain := make([]byte, 65536)
	nISR := make([]byte, 65536)
	_ = nc.SetEdgeMap(nMain)
	_ = nc.SetISREdgeMap(nISR)
	nc.edgePrev[0] = 0x12345678
	nc.dispatchISR(VecTimer0, irqPrioLow) // mask = 1 (level 1)
	nc.Step()                             // SJMP inside low
	prevLow := nc.edgePrev[1]
	nc.dispatchISR(VecExt1, irqPrioHigh) // mask = 3 (level 2)
	nc.Step()                            // SJMP inside high
	prevHigh := nc.edgePrev[2]
	nc.dispatchISR(VecPFI, irqPrioHighest) // mask = 7 (level 3)
	nc.Step()                              // SJMP inside PFI
	nc.Step()                              // RETI PFI
	if nc.edgePrev[2] != prevHigh {
		t.Fatal("PFI ISR corrupted high-priority edgePrev[2]")
	}
	nc.Step() // RETI high
	if nc.edgePrev[1] != prevLow {
		t.Fatal("high-priority ISR corrupted low-priority edgePrev[1]")
	}
	nc.Step() // RETI low
	if nc.edgePrev[0] != 0x12345678 {
		t.Fatal("nested ISRs corrupted main-line edgePrev[0]")
	}

	// Stray RETI (irqActiveMask == 0) must not write to edgeMap or alter edgePrev[0].
	stray := newTestCPU([]byte{0x32}) // RETI
	strayBuf := make([]byte, 65536)
	_ = stray.SetEdgeMap(strayBuf)
	stray.edgePrev[0] = 0xCAFEBABE
	stray.Step()
	if edgeMapNonZero(strayBuf) != 0 {
		t.Fatal("stray RETI wrote to edgeMap")
	}
	if stray.edgePrev[0] != 0xCAFEBABE {
		t.Fatal("stray RETI modified edgePrev[0]")
	}
}

func TestEdgeMapResetAndSnapshotRestore(t *testing.T) {
	rom := []byte{0x80, 0xFE} // SJMP $
	uninst := newTestCPU(rom)
	uninstDigest := cpuStateDigest(uninst)

	c := newTestCPU(rom)
	mainBuf := make([]byte, 65536)
	isrBuf := make([]byte, 65536)
	if err := c.SetEdgeMap(mainBuf); err != nil {
		t.Fatal(err)
	}
	if err := c.SetISREdgeMap(isrBuf); err != nil {
		t.Fatal(err)
	}
	if got := cpuStateDigest(c); got != uninstDigest {
		t.Fatal("attaching edge maps changed CPU WriteStateHash")
	}

	snap := c.Snapshot()
	c.Step()
	if c.edgePrev[0] == 0 {
		t.Fatal("expected non-zero edgePrev[0] after SJMP")
	}
	if edgeMapNonZero(mainBuf) != 1 {
		t.Fatalf("expected 1 edge before reset, got %d", edgeMapNonZero(mainBuf))
	}

	// ResetEdgeState clears edgePrev without zeroing or detaching mainBuf.
	c.ResetEdgeState()
	if c.edgePrev != ([4]uint32{}) {
		t.Fatal("ResetEdgeState did not clear edgePrev")
	}
	if edgeMapNonZero(mainBuf) != 1 {
		t.Fatal("ResetEdgeState modified caller-owned edgeMap")
	}

	// CPU.Reset clears edgePrev without zeroing or detaching.
	c.Step()
	c.Reset()
	if c.edgePrev != ([4]uint32{}) {
		t.Fatal("CPU.Reset did not clear edgePrev")
	}
	if (c.postStep & postStepEdge) == 0 {
		t.Fatal("CPU.Reset detached edge maps")
	}

	// Deferred Reset inside Step also clears edgePrev.
	c.edgePrev[0] = 0x55555555
	c.inStep = true
	c.Reset()
	c.inStep = false
	if c.edgePrev[0] == 0 {
		t.Fatal("deferred Reset cleared edgePrev early")
	}
	c.Step()
	if c.edgePrev != ([4]uint32{}) {
		t.Fatal("deferred Reset did not clear edgePrev at step boundary")
	}

	// CPU.Restore clears edgePrev while preserving wiring and caller slice contents.
	c.Step()
	if err := c.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if c.edgePrev != ([4]uint32{}) {
		t.Fatal("CPU.Restore did not clear edgePrev")
	}
	if (c.postStep&postStepEdge) == 0 || c.edgeMap == nil || c.isrEdgeMap == nil {
		t.Fatal("CPU.Restore detached edge maps")
	}
	if edgeMapNonZero(mainBuf) == 0 {
		t.Fatal("CPU.Restore cleared caller-owned edgeMap")
	}
}
