package machine

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func assembleRegWrite32(reg uint16, val uint32) []byte {
	return []byte{
		0x75, rtl837x.SFR_REG_ADDRH, byte(reg >> 8),
		0x75, rtl837x.SFR_REG_ADDRL, byte(reg),
		0x75, rtl837x.SFR_DATA_24, byte(val >> 24),
		0x75, rtl837x.SFR_DATA_16, byte(val >> 16),
		0x75, rtl837x.SFR_DATA_8, byte(val >> 8),
		0x75, rtl837x.SFR_DATA_0, byte(val),
		0x75, rtl837x.SFR_EXEC_GO, rtl837x.ExecWriteReg,
	}
}

func newSyntheticRTL837xMachine(t *testing.T, chipID uint32, code []byte) *Machine {
	t.Helper()
	raw := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)
	info := firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chipID,
	}
	m, err := New(raw, info, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return m
}

func txPacket32(n int, fill byte) []byte {
	pkt := make([]byte, 8+n)
	pkt[4], pkt[5] = byte(n), byte(n>>8)
	for i := range n {
		pkt[8+i] = fill
	}
	return pkt
}

func TestNICResetBitResetsOnlyNIC(t *testing.T) {
	code := append(assembleRegWrite32(rtl837x.RegReset, rtl837x.ResetNICBit), 0x80, 0xFE)
	m := newSyntheticRTL837xMachine(t, chip.IDRTL8373, code)
	f := m.Fabric.(*rtl837x.Fabric)
	m.Attach(1)
	m.SetPortSpeed(1, soc.Speed1000M)

	m.CPU.XDATA[0x1234] = 0xAB
	m.CPU.SetRawSFR(mcs51.SFR_PSBANK, 3)
	m.CPU.WriteDirect(soc.SFR_BANK_RET, 2)
	m.Flash.StatusReg = 0x02
	f.ASIC.VLANTable[10] = 0x0003FF
	rec := rtl837x.EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 1}, 1, 1, false, 7)
	f.ASIC.Regs[rtl837x.RegTblDataInA], f.ASIC.Regs[rtl837x.RegTblDataInB], f.ASIC.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
	f.ASIC.WriteReg(rtl837x.RegTblCtrl, (5<<16)|(0x04<<8)|0x03)
	l2Idx := f.ASIC.Regs[rtl837x.RegTblData0] & 0x0FFF
	f.ASIC.MIB[1][rtl837x.MIBRxGoodCnt] = 42
	f.ASIC.Regs[rtl837x.RegSecCounter] = 99

	bcast := bytes.Repeat([]byte{0xFF}, 60)
	copy(bcast[6:12], []byte{0x02, 0, 0, 0, 0, 0x0A})
	bcast[12], bcast[13] = 0x08, 0x06
	f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
	f.NIC.InjectRXFrameWithReason(bcast, 1, 0)

	xdata := make([]byte, 0x10000)
	pkt := txPacket32(64, 0xBB)
	copy(xdata[0x1000:], pkt)
	f.NIC.Core().WriteTXDMA(int(f.NIC.Core().TXSlot())*8, xdata, 0x1000, ((len(pkt)+7)/8)*8)

	// Step the 7 instructions of assembleRegWrite32; ResetNICBit clears NIC without resetting SoC.
	m.StepBatch(7)

	if m.ResetCount() != 0 {
		t.Fatalf("ResetCount = %d after NIC reset, want 0", m.ResetCount())
	}
	if m.CPU.XDATA[0x1234] != 0xAB || m.CPU.RawSFR(mcs51.SFR_PSBANK) != 3 || m.Banker.StackDepth() != 1 {
		t.Fatal("NIC reset altered CPU/Banker state")
	}
	if m.Flash.StatusReg != 0x02 {
		t.Fatal("NIC reset altered Flash status")
	}
	if f.ASIC.VLANTable[10] != 0x0003FF || f.ASIC.L2Table[l2Idx][0] == 0 ||
		f.ASIC.MIB[1][rtl837x.MIBRxGoodCnt] != 42 || f.ASIC.Regs[rtl837x.RegSecCounter] != 99 {
		t.Fatal("NIC reset altered ASIC switchcore state")
	}
	if v, _ := f.NIC.HandleASICRead(rtl837x.RegNICRXBuffData); v != 0 {
		t.Fatalf("NIC RX buffer = %d after NIC reset, want 0", v)
	}
	if v, _ := f.NIC.HandleASICRead(rtl837x.RegNICTXCurrPkt); v != regmap.RTL837xNICSoftResetTXSlot {
		t.Fatalf("RegNICTXCurrPkt = 0x%X after NIC reset, want 0x%X", v, regmap.RTL837xNICSoftResetTXSlot)
	}
	if v, _ := f.NIC.HandleASICRead(rtl837x.RegCPUTXCurrPkt); v != regmap.RTL837xNICSoftResetTXSlot {
		t.Fatalf("RegCPUTXCurrPkt = 0x%X after NIC reset, want 0x%X", v, regmap.RTL837xNICSoftResetTXSlot)
	}
	f.ASIC.WriteReg(rtl837x.RegNICRXBuffCtrl, regmap.RTL837xNICRXStopDefault)
	if v, _ := f.NIC.HandleASICRead(rtl837x.RegCPUTXCurrPkt); v != regmap.RTL837xNICRXStopDefault+1 {
		t.Fatalf("RegCPUTXCurrPkt after 0x7848 write = 0x%X, want 0x%X", v, regmap.RTL837xNICRXStopDefault+1)
	}
	if f.NIC.Core().RXQueueLen() != 0 || f.NIC.Core().IntStatus() != 0 {
		t.Fatal("NICCore queues/int status not cleared by NIC reset")
	}
}

func TestChipSoftResetClearsVolatileStateAndPreservesNVRAMAndAttachments(t *testing.T) {
	code := make([]byte, 0x40)
	code[0], code[1] = 0x80, 0xFE // 0x0000: SJMP $ so after soft reset CPU parks cleanly
	copy(code[0x10:], assembleRegWrite32(rtl837x.RegReset, rtl837x.ResetChipBit))

	for _, tc := range []struct {
		name     string
		chipID   uint32
		port     uint8
		wantBond uint32
	}{
		{"RTL8373", chip.IDRTL8373, 1, 0x00000003},
		{"RTL8372", chip.IDRTL8372, 4, 0x00000002},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newSyntheticRTL837xMachine(t, tc.chipID, code)
			f := m.Fabric.(*rtl837x.Fabric)
			m.Attach(tc.port)
			m.SetPortSpeed(tc.port, soc.Speed1000M)

			nvramMarker := []byte{0x23, 0x79, 0x23, 0x79, 0x00, 10, 20, 30, 40}
			copy(m.Flash.Data[firmware.ConfigUserOffset:], nvramMarker)

			m.StepBatch(500)
			cyclesBefore := m.Cycles()
			if cyclesBefore == 0 {
				t.Fatal("expected non-zero CPU.Cycles before reset")
			}

			m.CPU.PC = 0x0010
			m.CPU.IRAM[0x40] = 0x77
			m.CPU.XDATA[0x0000] = 0x23
			m.CPU.XDATA[0x4321] = 0xEE
			m.CPU.SetRawSFR(mcs51.SFR_PSBANK, 5)
			m.CPU.WriteDirect(soc.SFR_BANK_RET, 4)
			m.CPU.WriteDirect(soc.SFR_BANK_RET, 5)
			m.Flash.StatusReg = 0x02

			f.ASIC.VLANTable[1] = 0x0207FFFF
			rec := rtl837x.EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 9}, 1, tc.port, false, 7)
			f.ASIC.Regs[rtl837x.RegTblDataInA], f.ASIC.Regs[rtl837x.RegTblDataInB], f.ASIC.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
			f.ASIC.WriteReg(rtl837x.RegTblCtrl, (12<<16)|(0x04<<8)|0x03)
			f.ASIC.MIB[tc.port][rtl837x.MIBRxGoodCnt] = 100
			f.ASIC.MIB[rtl837x.CPUPort][rtl837x.MIBTxGoodCnt] = 55
			f.ASIC.Regs[rtl837x.RegSecCounter] = 777
			f.ASIC.Regs[rtl837x.RegSMIPortMask] = 0xFF
			f.ASIC.PHYSRAM[(uint32(tc.port)<<16)|0x100] = 0xBEEF
			f.ASIC.PSERegs[0x14] = 0x01
			f.ASIC.WriteSMI(1<<tc.port, 31, 0xA610, 0x2858)
			if f.ASIC.AdminEnabledMask()>>tc.port&1 != 0 {
				t.Fatalf("port %d should be admin-disabled before reset", tc.port)
			}

			bcast := bytes.Repeat([]byte{0xFF}, 60)
			copy(bcast[6:12], []byte{0x02, 0, 0, 0, 0, 0x0A})
			bcast[12], bcast[13] = 0x08, 0x06
			f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
			f.ASIC.Regs[rtl837x.RegNICTXCtrl] |= regmap.RTL837xNICTXCtrlEnBit
			f.NIC.InjectRXFrameWithReason(bcast, tc.port, 0)
			xdata := make([]byte, 0x10000)
			pkt := txPacket32(64, 0xCC)
			copy(xdata[0x1000:], pkt)
			f.NIC.Core().WriteTXDMA(int(f.NIC.Core().TXSlot())*8, xdata, 0x1000, ((len(pkt)+7)/8)*8)
			f.NIC.HandleASICWrite(rtl837x.RegNICTXCmd, 1)

			m.SendSerial([]byte("xstale"))
			m.UART.PumpRX(m.CPU)
			m.CPU.WriteDirect(mcs51.SFR_SCON, 0x52)

			m.StepBatch(7)

			if m.CPU.PC != 0 {
				t.Fatalf("CPU.PC = 0x%04X after chip reset, want 0x0000", m.CPU.PC)
			}
			if m.CPU.RawSFR(mcs51.SFR_PSBANK) != 1 || m.CPU.SP() != 0x07 || m.CPU.RawSFR(mcs51.SFR_SCON) != 0x00 {
				t.Fatalf("CPU SFRs after reset: PSBANK=%d SP=0x%02X SCON=0x%02X",
					m.CPU.RawSFR(mcs51.SFR_PSBANK), m.CPU.SP(), m.CPU.RawSFR(mcs51.SFR_SCON))
			}
			if m.CPU.IRAM[0x40] != 0 || m.CPU.XDATA[0x0000] != 0 || m.CPU.XDATA[0x4321] != 0 {
				t.Fatal("CPU IRAM or XDATA not cleared on chip reset")
			}
			if m.Banker.StackDepth() != 0 {
				t.Fatalf("bankStack depth = %d, want 0", m.Banker.StackDepth())
			}
			if m.CPU.Cycles <= cyclesBefore {
				t.Fatalf("CPU.Cycles went backward or stalled: before=%d after=%d", cyclesBefore, m.CPU.Cycles)
			}
			if got := m.ResetCount(); got != 1 {
				t.Fatalf("ResetCount = %d, want 1", got)
			}
			if got := m.CyclesSinceReset(); got >= cyclesBefore {
				t.Fatalf("CyclesSinceReset = %d, expected reset well below %d", got, cyclesBefore)
			}

			if m.Flash.StatusReg != 0 {
				t.Fatalf("Flash.StatusReg = 0x%02X, want 0", m.Flash.StatusReg)
			}
			if !bytes.Equal(m.Flash.Data[firmware.ConfigUserOffset:firmware.ConfigUserOffset+len(nvramMarker)], nvramMarker) {
				t.Fatal("Flash.Data NVRAM edit was not preserved across chip reset")
			}

			if f.ASIC.Regs[rtl837x.RegReset] != rtl837x.ResetDefault {
				t.Fatalf("RegReset = 0x%08X, want 0x%08X", f.ASIC.Regs[rtl837x.RegReset], rtl837x.ResetDefault)
			}
			if f.ASIC.Regs[rtl837x.RegModelNameInfo] != tc.chipID || f.ASIC.Regs[rtl837x.RegBondInfo] != tc.wantBond {
				t.Fatalf("chip identity = (0x%08X, 0x%08X), want (0x%08X, 0x%08X)",
					f.ASIC.Regs[rtl837x.RegModelNameInfo], f.ASIC.Regs[rtl837x.RegBondInfo], tc.chipID, tc.wantBond)
			}
			if f.ASIC.VLANTable[1] != 0 || f.ASIC.Regs[rtl837x.RegL2LearnCnt] != 0 {
				t.Fatal("VLAN or L2 table not cleared on chip reset")
			}
			if f.ASIC.MIB[tc.port][rtl837x.MIBRxGoodCnt] != 0 || f.ASIC.MIB[rtl837x.CPUPort][rtl837x.MIBTxGoodCnt] != 0 {
				t.Fatal("MIB counters not cleared on chip reset")
			}
			if f.ASIC.Regs[rtl837x.RegSecCounter] != 0 {
				t.Fatalf("RegSecCounter = %d, want 0", f.ASIC.Regs[rtl837x.RegSecCounter])
			}
			if len(f.ASIC.PHYSRAM) != 0 {
				t.Fatalf("PHYSRAM len = %d, want 0", len(f.ASIC.PHYSRAM))
			}
			if f.ASIC.PSERegs[0x0C] != 0x91 || f.ASIC.PSERegs[0x14] != 0x0F {
				t.Fatalf("PSERegs defaults not restored: id=0x%02X en=0x%02X", f.ASIC.PSERegs[0x0C], f.ASIC.PSERegs[0x14])
			}

			if f.ASIC.AdminEnabledMask()>>tc.port&1 == 0 {
				t.Fatalf("port %d still admin-disabled after chip reset", tc.port)
			}
			portBit := uint32(1) << tc.port
			cpuBit := uint32(1) << rtl837x.CPUPort
			wantLinksSts := portBit | portBit<<16 | cpuBit | cpuBit<<16
			if got := f.ASIC.Regs[rtl837x.RegLinksSts]; got != wantLinksSts {
				t.Fatalf("RegLinksSts = 0x%08X, want 0x%08X", got, wantLinksSts)
			}
			const linkSpeed1000M = 0x2
			if got := (f.ASIC.Regs[rtl837x.RegLinks] >> (4 * tc.port)) & 0xF; got != linkSpeed1000M {
				t.Fatalf("port %d speed nibble = 0x%X, want 0x%X (1000M)", tc.port, got, linkSpeed1000M)
			}

			if v, _ := f.NIC.HandleASICRead(rtl837x.RegNICRXBuffData); v != 0 {
				t.Fatalf("NIC RX buffer = %d, want 0", v)
			}
			if v, _ := f.NIC.HandleASICRead(rtl837x.RegCPUTXCurrPkt); v != regmap.RTL837xNICRXStopDefault+1 {
				t.Fatalf("NIC TX slot = %d, want %d", v, regmap.RTL837xNICRXStopDefault+1)
			}
			if f.NIC.Core().RXQueueLen() != 0 {
				t.Fatal("NIC rxQueue not cleared on chip reset")
			}
			if m.InputPending() {
				t.Fatal("UART rxBuf or ingress queue not cleared on chip reset")
			}
			m.SendSerial([]byte{'A'})
			m.UART.PumpRX(m.CPU)
			if m.CPU.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
				t.Fatal("UART rxCooldown was not cleared on chip reset")
			}
		})
	}
}

func TestSFRBankRetLIFOStack(t *testing.T) {
	code := []byte{
		0x75, soc.SFR_BANK_RET, 0x02,
		0x75, soc.SFR_BANK_RET, 0x03,
		0x75, soc.SFR_BANK_RET, 0x05,
		0xAA, soc.SFR_BANK_RET,
		0xAB, soc.SFR_BANK_RET,
		0xAC, soc.SFR_BANK_RET,
		0xAD, soc.SFR_BANK_RET,
		0x80, 0xFE,
	}
	m := newSyntheticRTL837xMachine(t, chip.IDRTL8372, code)
	m.StepBatch(20)

	if got := m.CPU.IRAM[2]; got != 0x05 {
		t.Fatalf("pop 1 = 0x%02X, want 0x05", got)
	}
	if got := m.CPU.IRAM[3]; got != 0x03 {
		t.Fatalf("pop 2 = 0x%02X, want 0x03", got)
	}
	if got := m.CPU.IRAM[4]; got != 0x02 {
		t.Fatalf("pop 3 = 0x%02X, want 0x02", got)
	}
	if got := m.CPU.IRAM[5]; got != 0x02 {
		t.Fatalf("empty stack fallback = 0x%02X, want 0x02", got)
	}
	if m.Banker.StackDepth() != 0 {
		t.Fatalf("expected empty bankStack, got %d entries", m.Banker.StackDepth())
	}

	for i := range soc.MaxBankStackDepth + 10 {
		m.CPU.WriteDirect(soc.SFR_BANK_RET, byte(i+1))
	}
	if got := m.Banker.StackDepth(); got != soc.MaxBankStackDepth {
		t.Fatalf("bankStack depth = %d, want capped at %d", got, soc.MaxBankStackDepth)
	}

	m.softReset()
	if got := m.Banker.StackDepth(); got != 0 {
		t.Fatalf("bankStack depth after softReset = %d, want 0", got)
	}

	m.CPU.WriteDirect(mcs51.SFR_PSBANK, 0x01)
	m.CPU.WriteDirect(soc.SFR_BANK_RET, m.CPU.ReadDirect(mcs51.SFR_PSBANK))
	if got := m.Banker.StackDepth(); got != 1 {
		t.Fatalf("expected bankStack depth 1, got %d", got)
	}
	m.CPU.WriteDirect(mcs51.SFR_PSBANK, 0x04)
	m.CPU.WriteDirect(mcs51.SFR_PSBANK, m.CPU.ReadDirect(soc.SFR_BANK_RET))
	if got := m.CPU.ReadDirect(mcs51.SFR_PSBANK); got != 0x01 {
		t.Fatalf("restored PSBANK = 0x%02X, want 0x01", got)
	}
	if m.Banker.StackDepth() != 0 {
		t.Fatalf("bankStack after trampoline return = %d, want 0", m.Banker.StackDepth())
	}
}

func TestRegResetBit4HaltsCPUAndBit5Reboots(t *testing.T) {
	// Program at 0x0010 writes RegReset followed by sentinel INC IRAM[0x40] (0x05 0x40) + SJMP $.
	// 0x0000 also parks in SJMP $ so post-reboot PC == 0 is clean.
	code := make([]byte, 0x40)
	code[0], code[1] = 0x80, 0xFE
	prog := append(assembleRegWrite32(rtl837x.RegReset, 0x0A80|rtl837x.Reset8051Bit), 0x05, 0x40, 0x80, 0xFE)
	copy(code[0x10:], prog)

	m := newSyntheticRTL837xMachine(t, chip.IDRTL8372, code)
	f := m.Fabric.(*rtl837x.Fabric)
	m.Attach(4)
	m.SetPortSpeed(4, soc.Speed1000M)

	// 1. Writing ResetNICBit with non-trigger bits 0x0A80 persists 0x0A80 and resets only NIC.
	f.ASIC.WriteReg(rtl837x.RegReset, 0x0A80|rtl837x.ResetNICBit)
	if got := f.ASIC.Regs[rtl837x.RegReset]; got != 0x0A80 {
		t.Fatalf("RegReset after NIC reset = 0x%08X, want 0x0A80", got)
	}

	// 2. Bit 4 (Reset8051Bit) halts the DW8051 until a full chip reset, preserving switchcore and NIC state.
	m.CPU.PC = 0x0010
	m.CPU.IRAM[0x40] = 0x5A
	m.CPU.XDATA[0x2222] = 0x7E
	m.CPU.SetRawSFR(mcs51.SFR_PSBANK, 4)
	m.CPU.WriteDirect(soc.SFR_BANK_RET, 3)

	f.ASIC.VLANTable[7] = 0x0207E3F8
	rec := rtl837x.EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 0x44}, 7, 4, false, 7)
	f.ASIC.Regs[rtl837x.RegTblDataInA], f.ASIC.Regs[rtl837x.RegTblDataInB], f.ASIC.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
	f.ASIC.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
	f.ASIC.MIB[4][rtl837x.MIBRxGoodCnt] = 17
	f.ASIC.Regs[rtl837x.RegSecCounter] = 33
	f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
	bcast := bytes.Repeat([]byte{0xFF}, 60)
	copy(bcast[6:12], []byte{0x02, 0, 0, 0, 0, 0x0A})
	bcast[12], bcast[13] = 0x08, 0x06
	f.NIC.InjectRXFrameWithReason(bcast, 4, 0)

	m.StepBatch(7) // executes the 7 instructions of assembleRegWrite32; bit 4 halts before INC IRAM[0x40]
	pcAtHalt := m.CPU.PC
	cyclesAtHalt := m.Cycles()

	// Stepping further must leave PC and IRAM[0x40] frozen while keeping Cycles monotonic.
	m.StepBatch(20)
	if !m.CPU.Halted() || m.CPU.RawSFR(mcs51.SFR_PCON)&0x02 != 0 || m.ResetCount() != 0 {
		t.Fatalf("bit 4 halt state wrong: halted=%v PCON=0x%02X resets=%d",
			m.CPU.Halted(), m.CPU.RawSFR(mcs51.SFR_PCON), m.ResetCount())
	}
	if m.CPU.PC != pcAtHalt || m.CPU.IRAM[0x40] != 0x5A || m.Cycles() != cyclesAtHalt+20 {
		t.Fatalf("halted CPU did not freeze PC/IRAM or advance Cycles: PC=0x%04X (want 0x%04X) IRAM=0x%02X Cycles=%d (want %d)",
			m.CPU.PC, pcAtHalt, m.CPU.IRAM[0x40], m.Cycles(), cyclesAtHalt+20)
	}
	if f.ASIC.Regs[rtl837x.RegReset] != 0x0A80 {
		t.Fatalf("bit 4 clobbered RegReset non-trigger bits: 0x%08X, want 0x0A80", f.ASIC.Regs[rtl837x.RegReset])
	}
	if f.ASIC.VLANTable[7] != 0x0207E3F8 || f.ASIC.Regs[rtl837x.RegL2LearnCnt] != 1 ||
		f.ASIC.MIB[4][rtl837x.MIBRxGoodCnt] != 17 || f.ASIC.Regs[rtl837x.RegSecCounter] != 33 ||
		f.NIC.Core().RXQueueLen() != 1 {
		t.Fatal("bit 4 altered switchcore or NIC state")
	}

	// Full chip reset (bit 0) clears the halt and reboots CPU + switchcore.
	f.ASIC.WriteReg(rtl837x.RegReset, rtl837x.ResetChipBit)
	if m.CPU.Halted() || m.CPU.PC != 0 || m.ResetCount() != 1 {
		t.Fatalf("chip reset after bit 4 halt: halted=%v PC=0x%04X resets=%d",
			m.CPU.Halted(), m.CPU.PC, m.ResetCount())
	}

	// 3. Bit 5 (ResetSwitchBit) triggers a full switchcore + DW8051 reboot through PC=0x0000.
	m.CPU.PC = 0x0010
	m.CPU.IRAM[0x40] = 0x6B
	m.CPU.XDATA[0x2222] = 0x8F
	m.CPU.SetRawSFR(mcs51.SFR_PSBANK, 6)
	m.CPU.WriteDirect(soc.SFR_BANK_RET, 2)
	f.ASIC.VLANTable[7] = 0x0207E3F8
	f.ASIC.Regs[rtl837x.RegTblDataInA], f.ASIC.Regs[rtl837x.RegTblDataInB], f.ASIC.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
	f.ASIC.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
	f.ASIC.MIB[4][rtl837x.MIBRxGoodCnt] = 29
	f.ASIC.Regs[rtl837x.RegSecCounter] = 44
	f.NIC.InjectRXFrameWithReason(bcast, 4, 0)

	rebootProg := append(assembleRegWrite32(rtl837x.RegReset, rtl837x.ResetSwitchBit), 0x05, 0x40, 0x80, 0xFE)
	copy(m.Flash.Data[2+0x10:], rebootProg)
	copy(m.Banker.CommonCode[0x10:], rebootProg)

	m.StepBatch(7)

	if m.CPU.Halted() || m.CPU.PC != 0 || m.CPU.IRAM[0x40] != 0 || m.CPU.XDATA[0x2222] != 0 ||
		m.CPU.RawSFR(mcs51.SFR_PSBANK) != 1 || m.Banker.StackDepth() != 0 || m.ResetCount() != 2 {
		t.Fatalf("bit 5 did not perform full CPU reboot: halted=%v PC=0x%04X IRAM=0x%02X XDATA=0x%02X PSBANK=%d stack=%d resets=%d",
			m.CPU.Halted(), m.CPU.PC, m.CPU.IRAM[0x40], m.CPU.XDATA[0x2222], m.CPU.RawSFR(mcs51.SFR_PSBANK), m.Banker.StackDepth(), m.ResetCount())
	}
	if f.ASIC.Regs[rtl837x.RegReset] != rtl837x.ResetDefault {
		t.Fatalf("RegReset after bit 5 = 0x%08X, want 0x%08X", f.ASIC.Regs[rtl837x.RegReset], rtl837x.ResetDefault)
	}
	if f.ASIC.VLANTable[7] != 0 || f.ASIC.Regs[rtl837x.RegL2LearnCnt] != 0 ||
		f.ASIC.MIB[4][rtl837x.MIBRxGoodCnt] != 0 || f.ASIC.Regs[rtl837x.RegSecCounter] != 0 ||
		f.NIC.Core().RXQueueLen() != 0 {
		t.Fatal("bit 5 did not reset switchcore and NIC state")
	}
}

func TestPSBANKCodeBankingBounds(t *testing.T) {
	raw2M := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw2M[0], raw2M[1] = 0x00, 0x40
	raw2M[0x004000] = 0xB1
	raw2M[0x0F8000] = 0x40
	raw2M[0x1F4000] = 0x55

	m2M, err := New(raw2M, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8372,
	}, Options{})
	if err != nil {
		t.Fatalf("New(2M): %v", err)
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
		m2M.CPU.SetRawSFR(mcs51.SFR_PSBANK, tc.psbank)
		if got := m2M.Banker.ReadCode(0x4000); got != tc.want {
			t.Errorf("2M PSBANK=0x%02X: ReadCode(0x4000) = 0x%02X, want 0x%02X", tc.psbank, got, tc.want)
		}
	}

	raw128K := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw128K[0], raw128K[1] = 0x00, 0x40
	raw128K[0x014000] = 0x77
	m128K, err := New(raw128K, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8372,
	}, Options{})
	if err != nil {
		t.Fatalf("New(128K): %v", err)
	}
	m128K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := m128K.Banker.ReadCode(0x4000); got != 0x77 {
		t.Fatalf("128K PSBANK=0x05: ReadCode(0x4000) = 0x%02X, want 0x77", got)
	}

	raw192K := bytes.Repeat([]byte{0xEE}, 0x30000)
	raw192K[0], raw192K[1] = 0x00, 0x40
	raw192K[0x004000] = 0xA5
	m192K, err := New(raw192K, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8372,
	}, Options{})
	if err != nil {
		t.Fatalf("New(192K): %v", err)
	}
	m192K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := m192K.Banker.ReadCode(0x4000); got != 0xFF {
		t.Fatalf("192K PSBANK=0x05 (unpopulated tail): ReadCode(0x4000) = 0x%02X, want 0xFF", got)
	}
	m192K.CPU.SetRawSFR(mcs51.SFR_PSBANK, 0x0B)
	if got := m192K.Banker.ReadCode(0xC000); got != 0xA5 {
		t.Fatalf("192K PSBANK=0x0B PC=0xC000 (256K wrap to 0x004000): got 0x%02X, want 0xA5", got)
	}
}
