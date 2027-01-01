package rtl837x

import (
	"bytes"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

const (
	tblExec  = 0x01
	tblWrite = 0x02
)

func tblCmd(entry, tblType uint32, write bool) uint32 {
	cmd := (entry << 16) | (tblType << 8) | tblExec
	if write {
		cmd |= tblWrite
	}
	return cmd
}

func writeL2(t *testing.T, a *ASIC, entry uint32, rec [3]uint32) uint32 {
	t.Helper()
	a.Regs[RegTblDataInA], a.Regs[RegTblDataInB], a.Regs[RegTblDataInC] = rec[0], rec[1], rec[2]
	a.WriteReg(RegTblCtrl, tblCmd(entry, 0x04, true))
	out := a.Regs[RegTblData0]
	if out&(1<<12) == 0 {
		t.Fatalf("L2 write to %d not acknowledged: RegTblData0 = 0x%08X", entry, out)
	}
	return ((out & (1 << 13)) >> 1) | (out & 0x0FFF)
}

// readL2 issues an L2 read with the given LUT read method and returns RegTblData0.
func readL2(a *ASIC, method, entry uint32) uint32 {
	a.Regs[RegTblData0] = method << 14
	a.WriteReg(RegTblCtrl, tblCmd(entry, 0x04, false))
	return a.Regs[RegTblData0]
}

func TestVLANTableWriteReadUsesDataRegisters(t *testing.T) {
	a := NewASIC(0)
	const l2Ctrl = 3 << 14 // L2 READ_MTHD left in 0x5CB0 by an earlier LUT access
	a.Regs[RegTblData0] = l2Ctrl
	a.Regs[RegTblDataInA] = 0x0207FFFF
	a.WriteReg(RegTblCtrl, tblCmd(1, 0x03, true))
	if got := a.VLANTable[1]; got != 0x0207FFFF {
		t.Fatalf("VLANTable[1] = 0x%08X, want 0x0207FFFF", got)
	}

	a.Regs[RegL2DataOutA] = 0
	a.WriteReg(RegTblCtrl, tblCmd(1, 0x03, false))
	if got := a.Regs[RegL2DataOutA]; got != 0x0207FFFF {
		t.Fatalf("READ_DATA0 = 0x%08X, want 0x0207FFFF", got)
	}
	if got := a.Regs[RegTblData0]; got != l2Ctrl {
		t.Fatalf("VLAN access clobbered 0x5CB0: 0x%08X, want 0x%08X", got, l2Ctrl)
	}
}

func TestL2ReadByAddressCAMAlwaysMisses(t *testing.T) {
	a := NewASIC(0)
	// Fill the SRAM slots that CAM indexes alias to under a 12-bit mask.
	for i := uint32(1); i < 64; i++ {
		mac := [6]byte{0x02, 0, 0, 0, 0, byte(i)}
		writeL2(t, a, i, EncodeL2Unicast(mac, 1, 2, false, 7))
	}
	for idx := uint32(4096); idx < 4160; idx++ {
		out := readL2(a, 1, idx)
		if out&(1<<12) != 0 {
			t.Fatalf("read of CAM index %d reported a hit: RegTblData0 = 0x%08X", idx, out)
		}
		if out&(1<<13) == 0 || out&0x0FFF != idx&0x0FFF {
			t.Fatalf("read of CAM index %d = 0x%08X, want TBL_TYPE=1 addr=0x%03X", idx, out, idx&0x0FFF)
		}
		if a.Regs[RegL2DataOutA]|a.Regs[RegL2DataOutB]|a.Regs[RegL2DataOutC] != 0 {
			t.Fatalf("read of CAM index %d returned data", idx)
		}
	}
}

func TestL2EntryFieldIs13Bits(t *testing.T) {
	a := NewASIC(0)
	rec := EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 0x05}, 1, 2, false, 7)
	idx := writeL2(t, a, 0, rec)
	// Bit 29 lies outside TBL_ADDR (28:16) and must be ignored.
	out := readL2(a, 1, 0x2000|idx)
	if out&(1<<12) == 0 || out&0x0FFF != idx {
		t.Fatalf("read of entry 0x%X = 0x%08X, want hit at %d", 0x2000|idx, out, idx)
	}
}

func TestL2WriteToCAMLandsInSRAM(t *testing.T) {
	a := NewASIC(0)
	for i, entry := range []uint32{4096, 4159} {
		rec := EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0x10, byte(i)}, 1, 2, false, 7)
		idx := writeL2(t, a, entry, rec)
		if a.L2Table[idx] != rec {
			t.Fatalf("CAM write %d: L2Table[%d] = %08X, want %08X", entry, idx, a.L2Table[idx], rec)
		}
		if got := a.Regs[RegL2LearnCnt]; got != uint32(i+1) {
			t.Fatalf("CAM write %d: RegL2LearnCnt = %d, want %d", entry, got, i+1)
		}
		if out := readL2(a, 1, entry); out&(1<<12) != 0 {
			t.Fatalf("CAM index %d readable after write: RegTblData0 = 0x%08X", entry, out)
		}
	}
}

// The firmware's NEXT_L2UC walk restarts at (index+1) and stops once the returned index drops below it.
func TestL2NextAddressWrapsAtEndOfTable(t *testing.T) {
	a := NewASIC(0)
	idxA := writeL2(t, a, 0, EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 5}, 1, 2, false, 7))
	idxB := writeL2(t, a, 0, EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 1, 44}, 1, 2, false, 7))
	lo, hi := min(idxA, idxB), max(idxA, idxB)
	for _, method := range []uint32{2, 3} {
		var walked []uint32
		start := uint32(0)
		for range 10 {
			out := readL2(a, method, start)
			if out&(1<<12) == 0 {
				t.Fatalf("method %d: unexpected miss from %d", method, start)
			}
			idx := out & 0x0FFF
			if idx < start {
				break
			}
			walked = append(walked, idx)
			start = idx + 1
		}
		if len(walked) != 2 || walked[0] != lo || walked[1] != hi {
			t.Fatalf("method %d: walk = %v, want [%d %d]", method, walked, lo, hi)
		}
		if start != hi+1 {
			t.Fatalf("method %d: walk ended at %d, want %d", method, start, hi+1)
		}
	}
	// A start inside CAM wraps to the first valid SRAM entry.
	if out := readL2(a, 3, 4096); out&(1<<12) == 0 || out&0x0FFF != lo {
		t.Fatalf("NEXT_L2UC from 4096 = 0x%08X, want hit at %d", out, lo)
	}
}

// findL2's key must include the L3MC kind bit (28), or an L3MC entry can alias and overwrite an
// unrelated unicast entry whose word A and low 28 bits of word B happen to coincide.
func TestFindL2DistinguishesL3MCFromUnicastByKind(t *testing.T) {
	a := NewASIC(0)
	uc := EncodeL2Unicast([6]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}, 1, 2, false, 7)
	ucIdx := writeL2(t, a, 0, uc)

	mc := [3]uint32{uc[0], uc[1]&0x0FFFFFFF | 1<<28, 0} // same A and low 28 bits of B, bit 28 set (L3MC)
	mcIdx := writeL2(t, a, 0, mc)
	if mcIdx == ucIdx {
		t.Fatalf("L3MC write clobbered unicast slot %d", ucIdx)
	}

	if a.L2Table[ucIdx] != uc {
		t.Fatalf("L3MC write at %d clobbered the unicast entry at %d: %08X, want %08X", mcIdx, ucIdx, a.L2Table[ucIdx], uc)
	}
	if got := a.findL2(uc[0], uc[1]); got != int(ucIdx) {
		t.Fatalf("findL2(unicast key) = %d, want %d", got, ucIdx)
	}
	if got := a.findL2(mc[0], mc[1]); got != int(mcIdx) {
		t.Fatalf("findL2(L3MC key) = %d, want %d", got, mcIdx)
	}
}

// i2cRead reads PSE-style register reg from 7-bit slave dev (I2C_MST1_CTRL1 DEV_ADDR bits 9:3) and
// returns the data byte and the I2C_FAIL bit.
func i2cRead(a *ASIC, dev, reg uint32) (data uint32, failed bool) {
	a.Regs[RegI2CRegAddr] = reg
	a.WriteReg(RegI2CCtrl, dev<<3|1)
	return a.Regs[RegI2CData], a.Regs[RegI2CCtrl]&0x02 != 0
}

func TestI2CAnswersOnlyAtPSEAddress(t *testing.T) {
	a := NewASIC(0)
	if got, failed := i2cRead(a, 0x0D, 0x0C); failed || got != 0x91 {
		t.Fatalf("PSE device ID at 0x0D = 0x%02X (failed=%v), want 0x91", got, failed)
	}
	// SWTG124AS and ZX310S firmware poll their SFP cages at 0x50, register 0x0C.
	if got, failed := i2cRead(a, 0x50, 0x0C); !failed || got != 0xFF {
		t.Fatalf("read at 0x50 = 0x%02X (failed=%v), want 0xFF with I2C_FAIL", got, failed)
	}
	if a.Regs[RegI2CCtrl]&1 != 0 {
		t.Fatal("I2C_TRIG did not self-clear on a failed transfer")
	}
	a.Regs[RegI2CRegAddr], a.Regs[RegI2CData] = 0x14, 0x00
	a.WriteReg(RegI2CCtrl, 0x50<<3|0x04|1)
	if a.PSERegs[0x14] != 0x0F {
		t.Fatalf("write to slave 0x50 reached the PSE: PSERegs[0x14] = 0x%02X", a.PSERegs[0x14])
	}
	if _, failed := i2cRead(a, 0x0D, 0x0C); failed {
		t.Fatal("I2C_FAIL not cleared by the next good transfer")
	}
}

// i2cReadBus is i2cRead on the bus selected by SDA line sda (I2C_MST1_CTRL1 bits 12:10).
func i2cReadBus(a *ASIC, dev, sda, reg uint32) (data uint32, failed bool) {
	a.Regs[RegI2CRegAddr] = reg
	// Firmware writes back the control register as it last read it, stale I2C_FAIL included.
	a.WriteReg(RegI2CCtrl, a.Regs[RegI2CCtrl]&0x02|sda<<10|dev<<3|1)
	return a.Regs[RegI2CData], a.Regs[RegI2CCtrl]&0x02 != 0
}

func TestSFPModuleAnswersWhileItsPortIsAttached(t *testing.T) {
	a := NewASIC(0)
	const port8Bus, port3Bus = 4, 3 // SDA4 serves SerDes 1 (chip port 8), SDA3 SerDes 0 (chip port 3)

	if _, failed := i2cReadBus(a, 0x50, port8Bus, 0); !failed {
		t.Fatal("empty cage answered at 0x50")
	}
	a.SetPortAttached(8, true)
	for _, tc := range []struct {
		name     string
		dev, reg uint32
		want     uint32
	}{
		{"identifier (SFP/SFP+)", 0x50, 0, 0x03},
		{"connector (LC)", 0x50, 2, 0x07},
		{"10GBASE-SR", 0x50, 3, 0x10},
		{"nominal bit rate", 0x50, 12, 0x67},
		{"diagnostic monitoring type", 0x50, 92, 0x68},
		{"temperature MSB (35 C)", 0x51, 96, 35},
	} {
		if got, failed := i2cReadBus(a, tc.dev, port8Bus, tc.reg); failed || got != tc.want {
			t.Errorf("%s: 0x%02X[%d] = 0x%02X (failed=%v), want 0x%02X", tc.name, tc.dev, tc.reg, got, failed, tc.want)
		}
	}
	// On RTL8373 chip port 3 is a copper PHY, so its bus has no cage; other slaves stay silent.
	a.SetPortAttached(3, true)
	if _, failed := i2cReadBus(a, 0x50, port3Bus, 0); !failed {
		t.Error("copper port 3 answered as an SFP cage")
	}
	if _, failed := i2cReadBus(a, 0x52, port8Bus, 0); !failed {
		t.Error("slave 0x52 answered in the SFP cage")
	}
	if got, failed := i2cReadBus(a, 0x50, port8Bus, 0); failed || got != 0x03 {
		t.Errorf("read after a failed transfer = 0x%02X (failed=%v), want 0x03 with I2C_FAIL cleared", got, failed)
	}
	a.SetPortAttached(8, false)
	if got, failed := i2cReadBus(a, 0x50, port8Bus, 0); !failed || got != 0xFF {
		t.Errorf("read after detach = 0x%02X (failed=%v), want 0xFF with I2C_FAIL", got, failed)
	}
}

func TestSFPPageChecksums(t *testing.T) {
	sum := func(b []byte) (s byte) {
		for _, v := range b {
			s += v
		}
		return s
	}
	if sfpID[63] != sum(sfpID[:63]) || sfpID[95] != sum(sfpID[64:95]) {
		t.Errorf("A0h checksums: CC_BASE = 0x%02X (want 0x%02X), CC_EXT = 0x%02X (want 0x%02X)",
			sfpID[63], sum(sfpID[:63]), sfpID[95], sum(sfpID[64:95]))
	}
	if sfpDiag[95] != sum(sfpDiag[:95]) {
		t.Errorf("A2h checksum = 0x%02X, want 0x%02X", sfpDiag[95], sum(sfpDiag[:95]))
	}
}

func TestASICPowerOnDefaultsAndRNG(t *testing.T) {
	a := NewASIC(chip8372)
	// RTL8372 valid ports are 3..9 (ChipPortMask = 0x3F8); ports 0..2 must remain uninitialized.
	for msti := range uint16(16) {
		if got := a.Regs[RegMSTPState+4*msti]; got != 0x000FFFC0 {
			t.Fatalf("RegMSTPState[msti=%d] = 0x%08X, want 0x000FFFC0", msti, got)
		}
	}
	if a.Regs[RegReset] != ResetDefault {
		t.Fatalf("RegReset = 0x%08X, want 0x%08X", a.Regs[RegReset], ResetDefault)
	}
	if got := a.ReadReg(RegChipInfo); got != ChipInfoDefault {
		t.Fatalf("locked RegChipInfo = 0x%08X, want 0x%08X", got, ChipInfoDefault)
	}
	if a.Regs[RegL2PortLimitAct] != L2LimitActDefault {
		t.Fatalf("RegL2PortLimitAct = %d, want %d", a.Regs[RegL2PortLimitAct], L2LimitActDefault)
	}
	if a.Regs[RegLinksPause] != 1<<CPUPort || a.Regs[RegLinksRXPause] != 1<<CPUPort {
		t.Fatalf("pause defaults = (TX=0x%08X, RX=0x%08X), want 0x%08X",
			a.Regs[RegLinksPause], a.Regs[RegLinksRXPause], uint32(1<<CPUPort))
	}
	if a.Regs[RegL2BCFloodMsk] != 0x3F8 {
		t.Fatalf("RegL2BCFloodMsk = 0x%08X, want 0x3F8", a.Regs[RegL2BCFloodMsk])
	}
	if a.Regs[RegL2PortLearnLimit+4*0] != 0 || a.Regs[RegMACL2PortMaxLen] != 0 {
		t.Fatalf("RTL8372 invalid port 0 initialized: learnLimit=0x%X maxLen=0x%X",
			a.Regs[RegL2PortLearnLimit], a.Regs[RegMACL2PortMaxLen])
	}
	if a.Regs[RegL2PortLearnLimit+4*4] != 0x1040 {
		t.Fatalf("RegL2PortLearnLimit[4] = 0x%08X, want 0x1040", a.Regs[RegL2PortLearnLimit+4*4])
	}
	if a.Regs[RegMACL2PortMaxLen+(4<<8)] != 0x0FFFFFFF {
		t.Fatalf("RegMACL2PortMaxLen[4] = 0x%08X, want 0x0FFFFFFF", a.Regs[RegMACL2PortMaxLen+(4<<8)])
	}
	if a.Regs[RegRLDPTXPortMask] != 0x03FF {
		t.Fatalf("RegRLDPTXPortMask = 0x%08X, want 0x03FF", a.Regs[RegRLDPTXPortMask])
	}
	if a.Regs[RegVLANPortEgrTag] != 0x000FFFFF {
		t.Fatalf("RegVLANPortEgrTag = 0x%08X, want 0x000FFFFF", a.Regs[RegVLANPortEgrTag])
	}
	if a.Regs[RegChipUUID] == 0 || a.Regs[RegChipLotNo] == 0 {
		t.Fatalf("expected non-zero UUID/LotNo, got 0x%08X / 0x%08X", a.Regs[RegChipUUID], a.Regs[RegChipLotNo])
	}

	// Hardware RNG refreshes RAND_NUM0/1 when RLDP_RND_EN (bit 3) is written to RegRLDPCtrl.
	r0 := a.Regs[RegRandNum0]
	a.WriteReg(RegRLDPCtrl, 1<<3)
	r1 := a.Regs[RegRandNum0]
	a.WriteReg(RegRLDPCtrl, 1<<3)
	r2 := a.Regs[RegRandNum0]
	if r1 == r0 || r2 == r1 || r1 == 0 || r2 == 0 {
		t.Fatalf("RNG did not advance: r0=0x%08X r1=0x%08X r2=0x%08X", r0, r1, r2)
	}

	// L2 miss on NEXT_L2UC must clear stale L2DataOut registers so empty-table walks terminate.
	a.Regs[RegL2DataOutA], a.Regs[RegL2DataOutB], a.Regs[RegL2DataOutC] = 1, 1<<29, 1
	out := readL2(a, 3, 0)
	if out&(1<<12) != 0 {
		t.Fatalf("empty table NEXT_L2UC hit: 0x%08X", out)
	}
	if a.Regs[RegL2DataOutA]|a.Regs[RegL2DataOutB]|a.Regs[RegL2DataOutC] != 0 {
		t.Fatalf("empty table NEXT_L2UC left stale output: %08X %08X %08X",
			a.Regs[RegL2DataOutA], a.Regs[RegL2DataOutB], a.Regs[RegL2DataOutC])
	}
}

func TestChipInfoUnlockSequence(t *testing.T) {
	a := NewASIC(chip8372)
	if got := a.ReadReg(RegChipInfo); got != 0x00200000 {
		t.Fatalf("initial RegChipInfo = 0x%08X, want 0x00200000", got)
	}
	// Non-0xA writes echo bits [19:16] while keeping chip ID bits masked.
	a.WriteReg(RegChipInfo, 0x00050000)
	if got := a.ReadReg(RegChipInfo); got != 0x00250000 {
		t.Fatalf("RegChipInfo after 0x50000 = 0x%08X, want 0x00250000", got)
	}
	// Writing 0xA to bits [19:16] unlocks 0x202A6818; clearing bits [19:16] relocks to 0x00200000.
	a.WriteReg(RegChipInfo, 0x000A0000)
	if got := a.ReadReg(RegChipInfo); got != 0x202A6818 {
		t.Fatalf("unlocked RegChipInfo = 0x%08X, want 0x202A6818", got)
	}
	a.WriteReg(RegChipInfo, 0x00000000)
	if got := a.ReadReg(RegChipInfo); got != 0x00200000 {
		t.Fatalf("relocked RegChipInfo = 0x%08X, want 0x00200000", got)
	}
}

func TestStandaloneASICResetBits(t *testing.T) {
	a := NewASIC(chip8372)
	raw := bytes.Repeat([]byte{0xFF}, 0x10000)
	raw[0], raw[1] = 0x00, 0x40
	banker := soc.NewCodeBanker(soc.NewFlashController(soc.FlashMedia{Data: raw}))
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)
	a.AttachSFRs(cpu)
	var nicResets, cpuHalts, swResets, softResets int
	a.OnNICReset = func() { nicResets++ }
	a.OnCPUHalt = func() { cpuHalts++ }
	a.OnSwitchReset = func() { swResets++ }

	a.VLANTable[2] = 0xFF
	a.MIB[3][MIBTxGoodCnt] = 10
	// Non-trigger bits (e.g., [11:7] = 0x0F80 or 0x0A80) persist while trigger bits self-clear.
	a.WriteReg(RegReset, 0x0A80|ResetNICBit)
	if a.Regs[RegReset] != 0x0A80 {
		t.Fatalf("RegReset after NIC reset = 0x%08X, want 0x0A80", a.Regs[RegReset])
	}
	if nicResets != 1 || cpuHalts != 0 || swResets != 0 || a.VLANTable[2] != 0xFF || a.MIB[3][MIBTxGoodCnt] != 10 {
		t.Fatalf("standalone ResetNICBit: nic=%d halt=%d sw=%d vlan=%X mib=%d",
			nicResets, cpuHalts, swResets, a.VLANTable[2], a.MIB[3][MIBTxGoodCnt])
	}

	// Bit 4 invokes OnCPUHalt without wiping switchcore state or bits [11:7].
	a.WriteReg(RegReset, 0x0A80|Reset8051Bit)
	if a.Regs[RegReset] != 0x0A80 || cpuHalts != 1 || swResets != 0 || a.VLANTable[2] != 0xFF {
		t.Fatalf("standalone Reset8051Bit: reg=0x%08X halt=%d sw=%d vlan=%X",
			a.Regs[RegReset], cpuHalts, swResets, a.VLANTable[2])
	}
	// With OnCPUHalt nil, standalone ASIC halts the attached CPU directly.
	a.OnCPUHalt = nil
	cpu.PC = 0x1234
	a.WriteReg(RegReset, 0x0A80|Reset8051Bit)
	if !cpu.Halted() || cpu.PC != 0x1234 {
		t.Fatalf("standalone Reset8051Bit nil OnCPUHalt: halted=%v PC=0x%04X", cpu.Halted(), cpu.PC)
	}

	// Bit 5 resets switchcore state, invokes OnSwitchReset, and resets attached CPU (clearing Halt and restoring banker SFRs).
	cpu.WriteDirect(soc.SFR_XDATA_BANK, 0x00)
	cpu.WriteDirect(soc.SFR_BANK_SP_L, 0x34)
	cpu.WriteDirect(soc.SFR_BANK_SP_H, 0x12)
	a.WriteReg(RegReset, 0x0A80|ResetSwitchBit)
	if a.Regs[RegReset] != ResetDefault || swResets != 1 || cpu.Halted() || cpu.PC != 0 ||
		a.VLANTable[2] != 0 || a.MIB[3][MIBTxGoodCnt] != 0 ||
		cpu.RawSFR(soc.SFR_XDATA_BANK) != soc.DefaultXDATABank || banker.BankStackPtr() != soc.DefaultBankStackTop {
		t.Fatalf("standalone ResetSwitchBit: reg=0x%08X sw=%d halted=%v PC=0x%04X vlan=%X mib=%d x97=0x%02X sp=0x%04X",
			a.Regs[RegReset], swResets, cpu.Halted(), cpu.PC, a.VLANTable[2], a.MIB[3][MIBTxGoodCnt],
			cpu.RawSFR(soc.SFR_XDATA_BANK), banker.BankStackPtr())
	}

	// When OnSoftReset is wired (as in Machine), both bit 0 and bit 5 delegate to full reboot.
	a.OnSoftReset = func() { softResets++ }
	a.WriteReg(RegReset, ResetSwitchBit)
	a.WriteReg(RegReset, ResetChipBit)
	if softResets != 2 {
		t.Fatalf("wired OnSoftReset count = %d, want 2", softResets)
	}
}

func TestClkCtrlDynamicCyclesPerSecond(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceReg, soc.TraceText)
	fab := New(fabric.Config{ChipID: chip8373, Tracer: tr}, fabric.Callbacks{})
	a := fab.ASIC

	if a.Regs[RegClkCtrl] != ClkCtrlDefault {
		t.Fatalf("power-on RegClkCtrl = 0x%08X, want 0x%08X", a.Regs[RegClkCtrl], ClkCtrlDefault)
	}
	if got := fab.CyclesPerSecond(); got != 31_250_000 {
		t.Fatalf("power-on CyclesPerSecond() = %d, want 31250000", got)
	}

	// Same selector (0 -> 125 MHz) is a no-op for rate-change tracing.
	a.WriteReg(RegClkCtrl, 0x00001001)
	if got := fab.CyclesPerSecond(); got != 31_250_000 {
		t.Fatalf("selector 0 CyclesPerSecond() = %d, want 31250000", got)
	}
	if traceBuf.Len() != 0 {
		t.Fatalf("expected silent no-op write for matching selector, got %q", traceBuf.String())
	}

	for _, tc := range []struct {
		name string
		val  uint32
		want uint64
		hz   string
	}{
		{"62.5MHz", 0x00001011, 15_625_000, "62500000Hz"},
		{"31.25MHz", 0x00001021, 7_812_500, "31250000Hz"},
		{"20.8MHz", 0x00001031, 5_200_000, "20800000Hz"},
		{"125MHz", 0x00001101, 31_250_000, "125000000Hz"},
	} {
		traceBuf.Reset()
		a.WriteReg(RegClkCtrl, tc.val)
		if got := fab.CyclesPerSecond(); got != tc.want {
			t.Fatalf("%s: CyclesPerSecond() = %d, want %d", tc.name, got, tc.want)
		}
		if a.ReadReg(RegClkCtrl) != tc.val {
			t.Fatalf("%s: ReadReg(0x6040) = 0x%08X, want 0x%08X", tc.name, a.ReadReg(RegClkCtrl), tc.val)
		}
		out := traceBuf.String()
		if !strings.Contains(out, "rtl837x-clk") || !strings.Contains(out, tc.hz) {
			t.Fatalf("%s: trace output %q missing rtl837x-clk / %s", tc.name, out, tc.hz)
		}
	}

	// Reset restores power-on ClkCtrlDefault and 125 MHz cycle rate.
	a.WriteReg(RegClkCtrl, 0x00001031)
	fab.Reset()
	if a.Regs[RegClkCtrl] != ClkCtrlDefault || fab.CyclesPerSecond() != 31_250_000 {
		t.Fatalf("after Reset: RegClkCtrl=0x%08X CyclesPerSecond=%d", a.Regs[RegClkCtrl], fab.CyclesPerSecond())
	}
}

func TestEX0PortLinkInterruptGating(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceIRQ, soc.TraceText)
	fab := New(fabric.Config{ChipID: chip8373, Tracer: tr}, fabric.Callbacks{})
	a := fab.ASIC
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	a.AttachSFRs(cpu)

	// Attaching/detaching port 2 latches bit 2 in RegIntrLinkSts (0x5F30); W1C clears only bit 2.
	a.SetPortAttached(2, true)
	a.SetPortAttached(4, true)
	if got := a.ReadReg(RegIntrLinkSts); got != (1<<2)|(1<<4) {
		t.Fatalf("after attach RegIntrLinkSts = 0x%03X, want 0x014", got)
	}
	a.WriteReg(RegIntrLinkSts, 1<<2)
	if got := a.ReadReg(RegIntrLinkSts); got != (1 << 4) {
		t.Fatalf("after W1C bit 2 RegIntrLinkSts = 0x%03X, want 0x010", got)
	}

	// Level-sensitive mode (IT0 = 0): silicon-probe gating via RegIntrGlbCtrl (0x5F84) and RegIntrLinkMask (0x5F34).
	cpu.SetRawSFR(mcs51.SFR_TCON, 0x20) // TF0=1, IT0=0
	a.WriteReg(RegIntrGlbCtrl, 0x42)
	a.WriteReg(RegIntrLinkMask, 0x03FF)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 {
		t.Fatalf("level assert TCON = 0x%02X, want 0x22", got)
	}
	if !strings.Contains(traceBuf.String(), "assert rtl837x-link") {
		t.Fatalf("missing EX0 assert trace: %q", traceBuf.String())
	}

	// Clearing 0x5F84 releases IE0 (0x22 -> 0x20); restoring it reasserts IE0 (0x20 -> 0x22).
	traceBuf.Reset()
	a.WriteReg(RegIntrGlbCtrl, 0)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x20 {
		t.Fatalf("after clearing 0x5F84 TCON = 0x%02X, want 0x20", got)
	}
	if !strings.Contains(traceBuf.String(), "deassert rtl837x-link") {
		t.Fatalf("missing EX0 deassert trace: %q", traceBuf.String())
	}
	a.WriteReg(RegIntrGlbCtrl, 0x42)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 {
		t.Fatalf("after restoring 0x5F84 TCON = 0x%02X, want 0x22", got)
	}

	// Clearing 0x5F34 releases IE0; restoring reasserts.
	a.WriteReg(RegIntrLinkMask, 0)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x20 {
		t.Fatalf("after clearing 0x5F34 TCON = 0x%02X, want 0x20", got)
	}
	a.WriteReg(RegIntrLinkMask, 0x03FF)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 {
		t.Fatalf("after restoring 0x5F34 TCON = 0x%02X, want 0x22", got)
	}

	// Edge-sensitive mode (IT0 = 1): clearing TCON.1 while 0x5F30 remains set does NOT re-trigger
	// until 0x5F30 is W1C-cleared and a new link transition occurs.
	a.WriteReg(RegIntrLinkSts, 0x03FF)
	cpu.SetRawSFR(mcs51.SFR_TCON, 0x01) // IT0 = 1
	fab.PumpIRQ(cpu)

	a.SetPortAttached(4, false)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x03 {
		t.Fatalf("edge assert TCON = 0x%02X, want 0x03", got)
	}
	cpu.SetRawSFR(mcs51.SFR_TCON, 0x01) // clear IE0 (simulates ISR vectoring)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x01 {
		t.Fatalf("edge mode re-latched while 0x5F30 stayed set: TCON = 0x%02X", got)
	}

	// Reset refreshes RegIntrLinkSts for attached link-up ports while keeping EX0 masked
	// (RegIntrGlbCtrl and RegIntrLinkMask reset to 0) until firmware enables interrupts.
	a.SetPortAttached(1, true)
	fab.Reset()
	if got := a.ReadReg(RegIntrLinkSts); got != (1<<1)|(1<<2) {
		t.Fatalf("Reset RegIntrLinkSts = 0x%03X, want 0x006 (attached ports 1 and 2)", got)
	}
	if a.EX0Pending() {
		t.Fatalf("Reset left EX0Pending=true with masked global/port enable")
	}
	a.WriteReg(RegIntrGlbCtrl, IntrGlbLinkBit)
	a.WriteReg(RegIntrLinkMask, IntrLinkPortMsk)
	if !a.EX0Pending() {
		t.Fatal("enabling EX0 after Reset did not see attached ports in RegIntrLinkSts")
	}
}

func TestStatTriggerBitsSelfClear(t *testing.T) {
	a := NewASIC(0)
	a.MIB[4][MIBRxGoodCnt] = 7
	a.Regs[RegStatVLow] = 0xDEAD

	a.WriteReg(RegStatGet, MIBRxGoodCnt<<5|4<<1)
	if a.Regs[RegStatVLow] != 0xDEAD {
		t.Fatalf("RegStatGet without bit 0 ran a read: RegStatVLow = 0x%X", a.Regs[RegStatVLow])
	}
	a.WriteReg(RegStatGet, MIBRxGoodCnt<<5|4<<1|1)
	if a.Regs[RegStatGet]&1 != 0 {
		t.Fatal("RegStatGet busy bit did not clear")
	}
	if got := uint64(a.Regs[RegStatVHigh])<<32 | uint64(a.Regs[RegStatVLow]); got != 7 {
		t.Fatalf("RxGoodCnt = %d, want 7", got)
	}

	a.WriteReg(RegStatPortReset, 0x10|4)
	if got := a.Regs[RegStatPortReset]; got != 4 {
		t.Errorf("RegStatPortReset = 0x%X after reset, want 0x4 (RST_PORT_FLAG cleared)", got)
	}
	a.WriteReg(RegStatReset, 1)
	if got := a.Regs[RegStatReset]; got != 0 {
		t.Errorf("RegStatReset = 0x%X after reset, want 0", got)
	}
}

func TestRegisterAccessMasksSaturateAndBoundedMaps(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	fab := New(fabric.Config{ChipID: chip8372, Unsupported: tracker}, fabric.Callbacks{})
	a := fab.ASIC

	// Read-only registers must ignore writes and topology must follow a.chipID.
	roRegs := []struct {
		reg uint16
		val uint32
	}{
		{RegModelNameInfo, chip8373},
		{RegChipUUID, 0x11223344},
		{RegChipLotNo, 0x55667788},
		{RegGPIOIn0, 0},
		{RegGPIOIn1, 0},
		{RegTMResult, 0},
		{RegSDSIndacsRD, 0xDEAD},
		{RegStatVHigh, 0xDEAD},
		{RegStatVLow, 0xBEEF},
		{RegRandNum0, 0},
		{RegRandNum1, 0},
		{RegRLDPLoopedState, 0x3FF},
		{RegL2LearnCnt, 999},
		{RegL2PortLearnCnt + 4*3, 999},
		{RegL2DataOutA, 0xDEAD},
		{RegL2DataOutB, 0xDEAD},
		{RegL2DataOutC, 0xDEAD},
		{RegLinksSts, 0x3FF},
		{RegLinks, 0x12345678},
		{RegLinks89, 0x99},
		{RegLinksDuplex, 0x3FF},
		{RegLinksPause, 0x3FF},
		{RegLinksRXPause, 0x3FF},
		{RegNICRXBuffData, 99},
		{RegCPURXCurrPkt, 99},
		{RegNICTXBuffAvail, 99},
		{RegNICTXCurrPkt, 99},
		{RegCPUTXCurrPkt, 99},
		{RegBondInfo, 0xFF},
	}
	for _, tc := range roRegs {
		beforeRaw := a.Regs[tc.reg]
		beforeRead := a.ReadReg(tc.reg)
		a.WriteReg(tc.reg, tc.val)
		if a.Regs[tc.reg] != beforeRaw || a.ReadReg(tc.reg) != beforeRead {
			t.Fatalf("RO reg 0x%04X mutated: raw 0x%X->0x%X read 0x%X->0x%X",
				tc.reg, beforeRaw, a.Regs[tc.reg], beforeRead, a.ReadReg(tc.reg))
		}
	}
	if topo := fab.Topology(); topo.FrontPortMask != FrontPortMask(chip8372) {
		t.Fatalf("Topology().FrontPortMask = 0x%03X, want 0x%03X", topo.FrontPortMask, FrontPortMask(chip8372))
	}

	// Masked registers preserve RO bits while updating writable control bits.
	a.Regs[RegTblData0] = 0x00001ABC
	a.WriteReg(RegTblData0, 0xFF7FCFFF)
	if got := a.Regs[RegTblData0]; got != 0x007FDABC {
		t.Fatalf("masked RegTblData0 = 0x%08X, want 0x007FDABC", got)
	}
	a.WriteReg(RegChipInfo, 0xDE0AFFFF)
	if got := a.Regs[RegChipInfo]; got != 0x002A0000 {
		t.Fatalf("masked RegChipInfo = 0x%08X, want 0x002A0000", got)
	}
	if got := a.ReadReg(RegChipInfo); got != ChipInfoUnlocked {
		t.Fatalf("unlocked RegChipInfo = 0x%08X, want 0x%08X", got, ChipInfoUnlocked)
	}

	// countL2 saturates at 0 and 0xFFFFFFFF.
	rec := EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 1}, 1, 3, false, 7)
	a.Regs[RegL2LearnCnt] = 0
	a.Regs[RegL2PortLearnCnt+4*3] = 0
	a.countL2(rec, -1)
	if a.Regs[RegL2LearnCnt] != 0 || a.Regs[RegL2PortLearnCnt+4*3] != 0 {
		t.Fatalf("countL2 underflowed: glb=%d port=%d", a.Regs[RegL2LearnCnt], a.Regs[RegL2PortLearnCnt+4*3])
	}
	a.Regs[RegL2LearnCnt] = ^uint32(0)
	a.Regs[RegL2PortLearnCnt+4*3] = ^uint32(0)
	a.countL2(rec, 1)
	if a.Regs[RegL2LearnCnt] != ^uint32(0) || a.Regs[RegL2PortLearnCnt+4*3] != ^uint32(0) {
		t.Fatalf("countL2 overflowed: glb=0x%X port=0x%X", a.Regs[RegL2LearnCnt], a.Regs[RegL2PortLearnCnt+4*3])
	}

	// PHY/SDS/SRAM maps are bounded and out-of-range phyID reads/writes are rejected.
	if got := a.readPHY(16, 1, 0); got != 0 {
		t.Fatalf("out-of-range readPHY returned 0x%04X, want 0", got)
	}
	if tracker.EnablingLen() != 0 {
		t.Fatalf("out-of-range readPHY tripped EnablingLen: %+v", tracker.Snapshot())
	}
	a.writePHY(16, 1, 0, 0x1234)
	for i := range maxSDSRegEntries + 10 {
		a.setSDSReg(uint32(i), uint16(i))
	}
	for i := range maxPHYRegEntries + 10 {
		a.setPHYReg(uint32(i), uint16(i))
	}
	for i := range maxPHYSRAMEntries + 10 {
		a.setPHYSRAM(uint32(i), uint16(i))
	}
	if len(a.SDSRegs) > maxSDSRegEntries || len(a.PHYRegs) > maxPHYRegEntries || len(a.PHYSRAM) > maxPHYSRAMEntries {
		t.Fatalf("map caps exceeded: sds=%d phy=%d sram=%d", len(a.SDSRegs), len(a.PHYRegs), len(a.PHYSRAM))
	}
	got := make(map[string]bool)
	for _, ev := range tracker.Snapshot() {
		got[string(ev.Kind)+":"+ev.Subsystem+":"+ev.Key] = true
	}
	for _, want := range []string{
		"read:rtl837x-phy:phy-out-of-range",
		"enabling:rtl837x-phy:phy-out-of-range",
		"enabling:rtl837x-phy:sds-reg-cap",
		"enabling:rtl837x-phy:phy-reg-cap",
		"enabling:rtl837x-phy:phy-sram-cap",
	} {
		if !got[want] {
			t.Fatalf("missing event %q; snapshot=%+v", want, tracker.Snapshot())
		}
	}

	// Zero-allocation fast path when no UnsupportedReporter is attached.
	a.unsupported = nil
	allocs := testing.AllocsPerRun(50, func() {
		_ = a.ReadReg(0x4321)
		a.WriteReg(0x4321, 0x1234)
		_ = a.readPHY(16, 1, 0)
		a.writePHY(16, 1, 0, 0x1234)
		a.setSDSReg(0xFFFFFF, 1)
		a.setPHYReg(0xFFFFFF, 1)
		a.setPHYSRAM(0xFFFFFF, 1)
	})
	if allocs != 0 {
		t.Fatalf("rtl837x unsupported paths with nil reporter allocated %v", allocs)
	}
}
