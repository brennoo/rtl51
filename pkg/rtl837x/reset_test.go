package rtl837x

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

// assembleRegWrite emits 8051 code to write val to switchcore register reg via SFR_EXEC_GO.
func assembleRegWrite(reg uint16, val uint32) []byte {
	return []byte{
		0x75, SFR_REG_ADDRH, byte(reg >> 8),
		0x75, SFR_REG_ADDRL, byte(reg),
		0x75, SFR_DATA_24, byte(val >> 24),
		0x75, SFR_DATA_16, byte(val >> 16),
		0x75, SFR_DATA_8, byte(val >> 8),
		0x75, SFR_DATA_0, byte(val),
		0x75, SFR_EXEC_GO, ExecWriteReg,
	}
}

func newSyntheticSoC(t *testing.T, chipID uint32, code []byte) *SoC {
	t.Helper()
	raw := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)
	info := firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ExpectedChipID: chipID,
	}
	soc, err := NewSoC(raw, info, nil)
	if err != nil {
		t.Fatalf("NewSoC: %v", err)
	}
	return soc
}

func TestNICResetBitResetsOnlyNIC(t *testing.T) {
	// Write ResetNICBit (0x04) to RegReset (0x0024), then spin in SJMP $.
	code := append(assembleRegWrite(RegReset, ResetNICBit), 0x80, 0xFE)
	soc := newSyntheticSoC(t, chip8373, code)
	soc.Attach(1)
	soc.SetPortSpeed(1, Speed1000M)

	// Dirty CPU, Flash, ASIC, Switch, and NIC state before executing the NIC reset write.
	soc.CPU.XDATA[0x1234] = 0xAB
	soc.CPU.SetRawSFR(mcs51.SFR_PSBANK, 3)
	soc.CPU.WriteDirect(SFR_BANK_RET, 2)
	soc.Flash.StatusReg = 0x02
	soc.ASIC.VLANTable[10] = 0x0003FF
	soc.ASIC.putL2(5, EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 1}, 1, 1, false, 7))
	soc.ASIC.MIB[1][MIBRxGoodCnt] = 42
	soc.ASIC.Regs[RegSecCounter] = 99
	soc.Switch.ageTicks = 5
	soc.Switch.rldpTicks = 3
	soc.Switch.rldpSeen = 0x04

	// Dirty NIC RX queue/ring and advance TX ring slot/head.
	soc.NIC.InjectRXFrame(eth(bcast, macA, -1, 0x0806), 1)
	xdata := make([]byte, 0x10000)
	txDMA(soc.NIC, xdata, 0, txPacket(60, 0xAA))
	soc.NIC.HandleASICWrite(RegNICTXCmd, 1)
	if v, _ := soc.NIC.HandleASICRead(RegCPUTXCurrPkt); v == 0 {
		t.Fatal("expected non-zero TX slot before NIC reset")
	}
	if v, _ := soc.NIC.HandleASICRead(RegNICRXBuffData); v == 0 {
		t.Fatal("expected non-zero RX buffer before NIC reset")
	}

	// Execute the 7 MOV direct, #imm instructions that write RegReset = ResetNICBit.
	soc.StepBatch(10)

	if got := soc.ASIC.Regs[RegReset]; got != 0 {
		t.Fatalf("RegReset = 0x%08X, want self-cleared 0", got)
	}
	if got := soc.ResetCount(); got != 0 {
		t.Fatalf("ResetCount = %d after ResetNICBit, want 0", got)
	}

	// NIC state must be completely cleared.
	if v, _ := soc.NIC.HandleASICRead(RegNICRXBuffData); v != 0 {
		t.Fatalf("RegNICRXBuffData = %d after NIC reset, want 0", v)
	}
	if v, _ := soc.NIC.HandleASICRead(RegCPUTXCurrPkt); v != 0 {
		t.Fatalf("RegCPUTXCurrPkt = %d after NIC reset, want 0", v)
	}
	if len(soc.NIC.rxQueue) != 0 || soc.NIC.txSlot != 0 || soc.NIC.txHead != 0 || soc.NIC.rxSeq != 0 {
		t.Fatalf("NIC state not cleared: rxQueue=%d txSlot=%d txHead=%d rxSeq=%d",
			len(soc.NIC.rxQueue), soc.NIC.txSlot, soc.NIC.txHead, soc.NIC.rxSeq)
	}
	if bytes.ContainsFunc(soc.NIC.rxRing[:], func(r rune) bool { return r != 0 }) {
		t.Fatal("NIC rxRing not zeroed after NIC reset")
	}
	if bytes.ContainsFunc(soc.NIC.txRing[:], func(r rune) bool { return r != 0 }) {
		t.Fatal("NIC txRing not zeroed after NIC reset")
	}

	// CPU, Flash, ASIC, and Switch state must remain intact.
	if soc.CPU.PC == 0 {
		t.Fatal("CPU PC reset to 0 on ResetNICBit")
	}
	if soc.CPU.XDATA[0x1234] != 0xAB {
		t.Fatalf("CPU.XDATA[0x1234] = 0x%02X, want 0xAB", soc.CPU.XDATA[0x1234])
	}
	if soc.CPU.RawSFR(mcs51.SFR_PSBANK) != 3 || soc.Banker.StackDepth() != 1 {
		t.Fatalf("banking state disturbed: PSBANK=%d bankStack=%d", soc.CPU.RawSFR(mcs51.SFR_PSBANK), soc.Banker.StackDepth())
	}
	if soc.Flash.StatusReg != 0x02 {
		t.Fatalf("Flash.StatusReg = 0x%02X, want 0x02", soc.Flash.StatusReg)
	}
	if soc.ASIC.VLANTable[10] != 0x0003FF || soc.ASIC.MIB[1][MIBRxGoodCnt] != 42 || soc.ASIC.Regs[RegSecCounter] != 99 {
		t.Fatal("ASIC state disturbed on ResetNICBit")
	}
	if soc.Switch.ageTicks != 5 || soc.Switch.rldpTicks != 3 || soc.Switch.rldpSeen != 0x04 {
		t.Fatal("Switch state disturbed on ResetNICBit")
	}
}

func TestChipSoftResetClearsVolatileStateAndPreservesNVRAMAndAttachments(t *testing.T) {
	for _, tc := range []struct {
		name     string
		chipID   uint32
		wantBond uint32
		port     uint8
	}{
		{"RTL8373", chip8373, 0x00000003, 3},
		{"RTL8372", chip8372, 0x00000002, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Boot entry (0x0000): SJMP $ (so after soft reset the CPU parks cleanly at 0x0000).
			// Trigger code at 0x0010: write ResetChipBit to RegReset (0x0024).
			code := make([]byte, 0x40)
			code[0], code[1] = 0x80, 0xFE // 0x0000: SJMP $
			copy(code[0x10:], assembleRegWrite(RegReset, ResetChipBit))
			soc := newSyntheticSoC(t, tc.chipID, code)

			// Attach one front port with a custom simulated peer speed.
			soc.Attach(tc.port)
			soc.SetPortSpeed(tc.port, Speed1000M)

			// Simulate an NVRAM write in Flash.Data (must survive soft reset).
			nvramMarker := []byte{0x23, 0x79, 0x23, 0x79, 0x00, 10, 20, 30, 40}
			copy(soc.Flash.Data[firmware.ConfigUserOffset:], nvramMarker)

			// Advance CPU cycles so we verify monotonic Cycles and CyclesSinceReset re-arming.
			soc.StepBatch(500)
			cyclesBefore := soc.CPU.Cycles
			if cyclesBefore == 0 {
				t.Fatal("expected non-zero CPU.Cycles before reset")
			}

			// Dirty all volatile state.
			soc.CPU.PC = 0x0010
			soc.CPU.IRAM[0x40] = 0x77
			soc.CPU.XDATA[0x0000] = 0x23
			soc.CPU.XDATA[0x4321] = 0xEE
			soc.CPU.SetRawSFR(mcs51.SFR_PSBANK, 5)
			soc.CPU.WriteDirect(SFR_BANK_RET, 4)
			soc.CPU.WriteDirect(SFR_BANK_RET, 5)
			soc.Flash.StatusReg = 0x02

			soc.ASIC.VLANTable[1] = 0x0207FFFF
			soc.ASIC.putL2(12, EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 9}, 1, tc.port, false, 7))
			soc.ASIC.MIB[tc.port][MIBRxGoodCnt] = 100
			soc.ASIC.MIB[CPUPort][MIBTxGoodCnt] = 55
			soc.ASIC.Regs[RegSecCounter] = 777
			soc.ASIC.Regs[RegSMIPortMask] = 0xFF
			soc.ASIC.PHYSRAM[(uint32(tc.port)<<16)|0x100] = 0xBEEF
			soc.ASIC.PSERegs[0x14] = 0x01 // disable 3 PoE ports
			// Administratively disable the attached port via PHY power-down bit.
			soc.ASIC.writePHY(uint32(tc.port), 31, 0xA610, 0x2858)
			if soc.ASIC.AdminEnabledMask()>>tc.port&1 != 0 {
				t.Fatalf("port %d should be admin-disabled before reset", tc.port)
			}

			soc.NIC.InjectRXFrame(eth(bcast, macA, -1, 0x0806), tc.port)
			xdata := make([]byte, 0x10000)
			txDMA(soc.NIC, xdata, 0, txPacket(64, 0xCC))
			soc.NIC.HandleASICWrite(RegNICTXCmd, 1)

			soc.Switch.ageTicks = 12
			soc.Switch.rldpTicks = 9
			soc.Switch.rldpSeen = 0x0F

			soc.SendSerial([]byte("xstale"))
			soc.UART.PumpRX(soc.CPU)
			soc.CPU.WriteDirect(mcs51.SFR_SCON, 0x52) // CLR RI + TI=1 arms rxCooldown

			// Execute the 7 instructions at 0x0010 that write RegReset = ResetChipBit.
			soc.StepBatch(7)

			// Verify CPU reset, XDATA cleared, monotonic cycles, and re-armed CyclesSinceReset.
			if soc.CPU.PC != 0 {
				t.Fatalf("CPU.PC = 0x%04X after chip reset, want 0x0000", soc.CPU.PC)
			}
			if soc.CPU.RawSFR(mcs51.SFR_PSBANK) != 1 || soc.CPU.SP() != 0x07 || soc.CPU.RawSFR(mcs51.SFR_SCON) != 0x52 {
				t.Fatalf("CPU SFRs after reset: PSBANK=%d SP=0x%02X SCON=0x%02X",
					soc.CPU.RawSFR(mcs51.SFR_PSBANK), soc.CPU.SP(), soc.CPU.RawSFR(mcs51.SFR_SCON))
			}
			if soc.CPU.IRAM[0x40] != 0 || soc.CPU.XDATA[0x0000] != 0 || soc.CPU.XDATA[0x4321] != 0 {
				t.Fatal("CPU IRAM or XDATA not cleared on chip reset")
			}
			if soc.Banker.StackDepth() != 0 {
				t.Fatalf("bankStack depth = %d, want 0", soc.Banker.StackDepth())
			}
			if soc.CPU.Cycles <= cyclesBefore {
				t.Fatalf("CPU.Cycles went backward or stalled: before=%d after=%d", cyclesBefore, soc.CPU.Cycles)
			}
			if got := soc.ResetCount(); got != 1 {
				t.Fatalf("ResetCount = %d, want 1", got)
			}
			if got := soc.CyclesSinceReset(); got >= cyclesBefore {
				t.Fatalf("CyclesSinceReset = %d, expected reset well below %d", got, cyclesBefore)
			}

			// Verify Flash status cleared while NVRAM data is preserved.
			if soc.Flash.StatusReg != 0 {
				t.Fatalf("Flash.StatusReg = 0x%02X, want 0", soc.Flash.StatusReg)
			}
			if !bytes.Equal(soc.Flash.Data[firmware.ConfigUserOffset:firmware.ConfigUserOffset+len(nvramMarker)], nvramMarker) {
				t.Fatal("Flash.Data NVRAM edit was not preserved across chip reset")
			}

			// Verify volatile ASIC state cleared and silicon identity restored.
			if soc.ASIC.Regs[RegReset] != 0 {
				t.Fatalf("RegReset = 0x%08X, want 0", soc.ASIC.Regs[RegReset])
			}
			if soc.ASIC.Regs[RegModelNameInfo] != tc.chipID || soc.ASIC.Regs[RegBondInfo] != tc.wantBond {
				t.Fatalf("chip identity = (0x%08X, 0x%08X), want (0x%08X, 0x%08X)",
					soc.ASIC.Regs[RegModelNameInfo], soc.ASIC.Regs[RegBondInfo], tc.chipID, tc.wantBond)
			}
			if soc.ASIC.VLANTable[1] != 0 || soc.ASIC.highestL2Idx != 0 || soc.ASIC.Regs[RegL2LearnCnt] != 0 {
				t.Fatal("VLAN or L2 table not cleared on chip reset")
			}
			if soc.ASIC.MIB[tc.port][MIBRxGoodCnt] != 0 || soc.ASIC.MIB[CPUPort][MIBTxGoodCnt] != 0 {
				t.Fatal("MIB counters not cleared on chip reset")
			}
			if soc.ASIC.Regs[RegSecCounter] != 0 {
				t.Fatalf("RegSecCounter = %d, want 0", soc.ASIC.Regs[RegSecCounter])
			}
			if len(soc.ASIC.PHYSRAM) != 0 {
				t.Fatalf("PHYSRAM len = %d, want 0", len(soc.ASIC.PHYSRAM))
			}
			if soc.ASIC.PSERegs[0x0C] != 0x91 || soc.ASIC.PSERegs[0x14] != 0x0F {
				t.Fatalf("PSERegs defaults not restored: id=0x%02X en=0x%02X", soc.ASIC.PSERegs[0x0C], soc.ASIC.PSERegs[0x14])
			}

			// Verify active port attachment and peer speed survived while admin-disable cleared.
			if soc.ASIC.AdminEnabledMask()>>tc.port&1 == 0 {
				t.Fatalf("port %d still admin-disabled after chip reset", tc.port)
			}
			portBit := uint32(1) << tc.port
			cpuBit := uint32(1) << CPUPort
			wantLinksSts := portBit | portBit<<16 | cpuBit | cpuBit<<16
			if got := soc.ASIC.Regs[RegLinksSts]; got != wantLinksSts {
				t.Fatalf("RegLinksSts = 0x%08X, want 0x%08X", got, wantLinksSts)
			}
			if got := (soc.ASIC.Regs[RegLinks] >> (4 * tc.port)) & 0xF; got != linkSpeed1000M {
				t.Fatalf("port %d speed nibble = 0x%X, want 0x%X (1000M)", tc.port, got, linkSpeed1000M)
			}

			// Verify NIC, Switch, and UART volatile state cleared.
			if v, _ := soc.NIC.HandleASICRead(RegNICRXBuffData); v != 0 {
				t.Fatalf("NIC RX buffer = %d, want 0", v)
			}
			if v, _ := soc.NIC.HandleASICRead(RegCPUTXCurrPkt); v != 0 {
				t.Fatalf("NIC TX slot = %d, want 0", v)
			}
			if len(soc.NIC.rxQueue) != 0 || soc.NIC.txSlot != 0 || soc.NIC.txHead != 0 || soc.NIC.rxSeq != 0 {
				t.Fatal("NIC state not cleared on chip reset")
			}
			if soc.Switch.ageTicks != 0 || soc.Switch.rldpTicks != 0 || soc.Switch.rldpSeen != 0 {
				t.Fatal("Switch state not cleared on chip reset")
			}
			if soc.InputPending() {
				t.Fatal("UART rxBuf or ingress queue not cleared on chip reset")
			}
			soc.SendSerial([]byte{'A'})
			soc.UART.PumpRX(soc.CPU)
			if soc.CPU.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
				t.Fatal("UART rxCooldown was not cleared on chip reset")
			}
		})
	}
}

func TestStandaloneASICResetBits(t *testing.T) {
	a := NewASIC(chip8372)
	var nicResets int
	a.OnNICReset = func() { nicResets++ }

	a.VLANTable[2] = 0xFF
	a.MIB[3][MIBTxGoodCnt] = 10
	a.WriteReg(RegReset, ResetNICBit)
	if nicResets != 1 || a.VLANTable[2] != 0xFF || a.MIB[3][MIBTxGoodCnt] != 10 {
		t.Fatalf("standalone ResetNICBit: nicResets=%d vlan=%X mib=%d", nicResets, a.VLANTable[2], a.MIB[3][MIBTxGoodCnt])
	}

	a.WriteReg(RegReset, ResetChipBit)
	if nicResets != 2 || a.VLANTable[2] != 0 || a.MIB[3][MIBTxGoodCnt] != 0 || a.Regs[RegModelNameInfo] != chip8372 {
		t.Fatalf("standalone ResetChipBit: nicResets=%d vlan=%X mib=%d chip=0x%08X",
			nicResets, a.VLANTable[2], a.MIB[3][MIBTxGoodCnt], a.Regs[RegModelNameInfo])
	}
}

func TestSFRBankRetLIFOStack(t *testing.T) {
	// Exercise hardware LIFO bank stack behavior on SFR_BANK_RET (0xBB):
	// Sequence:
	// 1. MOV 0xBB, #2  (push 2)
	// 2. MOV 0xBB, #3  (push 3)
	// 3. MOV 0xBB, #5  (push 5)
	// 4. MOV R1, 0xBB  (pop -> 5)
	// 5. MOV R2, 0xBB  (pop -> 3)
	// 6. MOV R3, 0xBB  (pop -> 2)
	// 7. MOV R4, 0xBB  (empty pop -> returns raw SFR_BANK_RET fallback 2)
	// 8. SJMP $ (0x80 0xFE)
	code := []byte{
		0x75, SFR_BANK_RET, 0x02,
		0x75, SFR_BANK_RET, 0x03,
		0x75, SFR_BANK_RET, 0x05,
		0xAA, SFR_BANK_RET, // MOV R2 (bank 0 index 2) -> R2 holds 5
		0xAB, SFR_BANK_RET, // MOV R3 -> R3 holds 3
		0xAC, SFR_BANK_RET, // MOV R4 -> R4 holds 2
		0xAD, SFR_BANK_RET, // MOV R5 -> R5 holds 2 (fallback)
		0x80, 0xFE,
	}
	soc := newSyntheticSoC(t, chip8372, code)

	// Step instructions until SJMP
	soc.StepBatch(20)

	if got := soc.CPU.IRAM[2]; got != 0x05 {
		t.Fatalf("pop 1 = 0x%02X, want 0x05", got)
	}
	if got := soc.CPU.IRAM[3]; got != 0x03 {
		t.Fatalf("pop 2 = 0x%02X, want 0x03", got)
	}
	if got := soc.CPU.IRAM[4]; got != 0x02 {
		t.Fatalf("pop 3 = 0x%02X, want 0x02", got)
	}
	if got := soc.CPU.IRAM[5]; got != 0x02 {
		t.Fatalf("empty stack fallback = 0x%02X, want 0x02", got)
	}
	if soc.Banker.StackDepth() != 0 {
		t.Fatalf("expected empty bankStack, got %d entries", soc.Banker.StackDepth())
	}

	// Verify stack depth (>256 verified on silicon; capped at maxBankStackDepth = 512)
	for i := range maxBankStackDepth + 10 {
		soc.CPU.WriteDirect(SFR_BANK_RET, byte(i+1))
	}
	if got := soc.Banker.StackDepth(); got != maxBankStackDepth {
		t.Fatalf("bankStack depth = %d, want capped at %d", got, maxBankStackDepth)
	}

	// Verify chip soft reset clears the bankStack
	soc.softReset()
	if got := soc.Banker.StackDepth(); got != 0 {
		t.Fatalf("bankStack depth after softReset = %d, want 0", got)
	}

	// Test Keil C51 bank trampoline sequence:
	// MOV 0xBB, 0x96 (pushes caller bank)
	// MOV 0x96, #0x04 (switches to callee bank)
	// MOV 0x96, 0xBB (restores caller bank on return)
	soc.CPU.WriteDirect(mcs51.SFR_PSBANK, 0x01)
	soc.CPU.WriteDirect(SFR_BANK_RET, soc.CPU.ReadDirect(mcs51.SFR_PSBANK)) // push 1
	if got := soc.Banker.StackDepth(); got != 1 {
		t.Fatalf("expected bankStack depth 1, got %d", got)
	}
	soc.CPU.WriteDirect(mcs51.SFR_PSBANK, 0x04)                             // call into bank 4
	soc.CPU.WriteDirect(mcs51.SFR_PSBANK, soc.CPU.ReadDirect(SFR_BANK_RET)) // restore from 0xBB
	if got := soc.CPU.ReadDirect(mcs51.SFR_PSBANK); got != 0x01 {
		t.Fatalf("restored PSBANK = 0x%02X, want 0x01", got)
	}
	if soc.Banker.StackDepth() != 0 {
		t.Fatalf("bankStack after trampoline return = %d, want 0", soc.Banker.StackDepth())
	}
}

func TestPSBANKCodeBankingBounds(t *testing.T) {
	// 1. 2 MB power-of-two flash image matching physical RTL8372 silicon:
	// - PSBANK == 0 -> 0x00
	// - PSBANK == 1 -> Flash 0x004000
	// - PSBANK == 0x40 -> Flash 0x2F8000 & 0x1FFFFF = 0x0F8000
	// - PSBANK == 0x55 -> Flash 0x3F4000 & 0x1FFFFF = 0x1F4000 (last bank before 4 MB ceiling)
	// - PSBANK >= 0x56 (0x56..0xFF) -> clamps back to Bank 1 (Flash 0x004000)
	raw2M := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw2M[0], raw2M[1] = 0x00, 0x40
	raw2M[0x004000] = 0xB1
	raw2M[0x0F8000] = 0x40
	raw2M[0x1F4000] = 0x55

	soc2M, err := NewSoC(raw2M, firmware.ImageInfo{Kind: firmware.ImageKindFullUnmanaged, ExpectedChipID: chip8372}, nil)
	if err != nil {
		t.Fatalf("NewSoC(2M): %v", err)
	}
	for _, tc := range []struct {
		psbank byte
		want   byte
	}{
		{0x00, 0x00},
		{0x01, 0xB1},
		{0x40, 0x40},
		{0x55, 0x55},
		{0x56, 0xB1},
		{0x80, 0xB1},
		{0xFF, 0xB1},
	} {
		soc2M.CPU.SetRawSFR(mcs51.SFR_PSBANK, tc.psbank)
		if got := soc2M.readCode(0x4000); got != tc.want {
			t.Errorf("2M PSBANK=0x%02X: readCode(0x4000) = 0x%02X, want 0x%02X", tc.psbank, got, tc.want)
		}
	}

	// 2. Small (< 512 KB) power-of-two image (128 KB = 0x20000, mask 0x1FFFF):
	// Bank 5 -> 0x004000 + 4*0xC000 = 0x034000 & 0x1FFFF = 0x014000.
	raw128K := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw128K[0], raw128K[1] = 0x00, 0x40
	raw128K[0x014000] = 0x77
	soc128K, err := NewSoC(raw128K, firmware.ImageInfo{Kind: firmware.ImageKindFullUnmanaged, ExpectedChipID: chip8372}, nil)
	if err != nil {
		t.Fatalf("NewSoC(128K): %v", err)
	}
	soc128K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := soc128K.readCode(0x4000); got != 0x77 {
		t.Fatalf("128K PSBANK=0x05: readCode(0x4000) = 0x%02X, want 0x77", got)
	}

	// 3. Truncated non-power-of-two image (192 KB = 0x30000, enclosing 256 KB chip mask 0x3FFFF):
	// - Bank 5 -> 0x034000 & 0x3FFFF = 0x034000 (in unpopulated tail [0x30000, 0x40000) -> 0xFF)
	// - Bank 6 -> 0x040000 & 0x3FFFF = 0x000000 (wraps at 256 KB chip boundary -> raw[0] = 0x00)
	// - Bank 11 -> 0x07C000 & 0x3FFFF = 0x03C000 (-> 0xFF), PC=0xC000 -> 0x084000 & 0x3FFFF = 0x004000 (-> 0xA5)
	raw192K := bytes.Repeat([]byte{0xEE}, 0x30000)
	raw192K[0], raw192K[1] = 0x00, 0x40
	raw192K[0x004000] = 0xA5
	soc192K, err := NewSoC(raw192K, firmware.ImageInfo{Kind: firmware.ImageKindFullUnmanaged, ExpectedChipID: chip8372}, nil)
	if err != nil {
		t.Fatalf("NewSoC(192K): %v", err)
	}
	soc192K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := soc192K.readCode(0x4000); got != 0xFF {
		t.Fatalf("192K PSBANK=0x05 (unpopulated tail): readCode(0x4000) = 0x%02X, want 0xFF", got)
	}
	soc192K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x0B)
	if got := soc192K.readCode(0xC000); got != 0xA5 {
		t.Fatalf("192K PSBANK=0x0B PC=0xC000 (256K wrap to 0x004000): got 0x%02X, want 0xA5", got)
	}
}
