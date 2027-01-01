package rtl8367

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

type testCPUHarness struct {
	CPU    *mcs51.CPU
	Fabric *Fabric
	ASIC   *ASIC
	NIC    *NIC
	Switch *Switch
}

func newTestCPUHarness(t *testing.T, chipID uint16, code []byte) *testCPUHarness {
	t.Helper()
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)

	fc := soc.NewFlashController(soc.FlashMedia{Data: raw})
	banker := soc.NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	f := New(fabric.Config{ChipID: uint32(chipID)}, fabric.Callbacks{})
	banker.AttachCPU(cpu)
	fc.AttachSFRs(cpu)
	f.AttachCPU(cpu)

	return &testCPUHarness{
		CPU:    cpu,
		Fabric: f,
		ASIC:   f.ASIC,
		NIC:    f.NIC,
		Switch: f.Switch,
	}
}

func (h *testCPUHarness) step(n int) {
	for range n {
		h.Fabric.PumpIRQ(h.CPU)
		h.CPU.Step()
	}
}

type asm8051 struct {
	b []byte
}

func (a *asm8051) emit(ops ...byte) {
	a.b = append(a.b, ops...)
}

func (a *asm8051) movDirectImm(addr, val byte) {
	a.emit(0x75, addr, val)
}

func (a *asm8051) writeReg16(reg, val uint16) {
	a.movDirectImm(soc.SFR_REG_ADDRH, byte(reg>>8))
	a.movDirectImm(soc.SFR_REG_ADDRL, byte(reg))
	a.movDirectImm(soc.SFR_REG_WR_H, byte(val>>8))
	a.movDirectImm(soc.SFR_REG_WR_L, byte(val))
	a.movDirectImm(soc.SFR_EXEC_GO, soc.ExecWriteReg)
}

func (a *asm8051) readReg16ToXDATA(reg, xdataAddr uint16) {
	a.movDirectImm(soc.SFR_REG_ADDRH, byte(reg>>8))
	a.movDirectImm(soc.SFR_REG_ADDRL, byte(reg))
	a.movDirectImm(soc.SFR_EXEC_GO, soc.ExecReadReg)
	a.storeDirectToXDATA(soc.SFR_REG_RD_H, xdataAddr)
	a.storeDirectToXDATA(soc.SFR_REG_RD_L, xdataAddr+1)
}

func (a *asm8051) storeDirectToXDATA(direct byte, xdataAddr uint16) {
	a.emit(0x90, byte(xdataAddr>>8), byte(xdataAddr)) // MOV DPTR, #xdataAddr
	a.emit(0xE5, direct)                              // MOV A, direct
	a.emit(0xF0)                                      // MOVX @DPTR, A
}

func (a *asm8051) halt() {
	a.emit(0x80, 0xFE) // SJMP $
}

func TestASICUnlockAndChipIDVia8051(t *testing.T) {
	for _, chipID := range []uint16{ChipIDRTL8367C, ChipIDRTL8370B} {
		var a asm8051
		// Read locked 0x1300 -> XDATA[0x0000:0x0001], preserving 0xA4:0xA5 sentinel.
		a.movDirectImm(soc.SFR_REG_WR_H, 0xDE)
		a.movDirectImm(soc.SFR_REG_WR_L, 0xAD)
		a.readReg16ToXDATA(RegChipID, 0x0000)
		a.storeDirectToXDATA(soc.SFR_REG_WR_H, 0x0002)
		a.storeDirectToXDATA(soc.SFR_REG_WR_L, 0x0003)

		// Unlock 0x13C2 = 0x0249, read 0x1300 -> XDATA[0x0004:0x0005] & 0x1301 -> XDATA[0x0006:0x0007].
		a.writeReg16(RegMagicID, MagicIDUnlock)
		a.readReg16ToXDATA(RegChipID, 0x0004)
		a.readReg16ToXDATA(RegChipVer, 0x0006)

		// Verify reads never clobber write staging (0xA4:0xA5 still holds 0x0249).
		a.storeDirectToXDATA(soc.SFR_REG_WR_H, 0x0008)
		a.storeDirectToXDATA(soc.SFR_REG_WR_L, 0x0009)

		// Relock 0x13C2 = 0x0000, read 0x1300 -> XDATA[0x000A:0x000B].
		a.writeReg16(RegMagicID, 0x0000)
		a.readReg16ToXDATA(RegChipID, 0x000A)
		a.halt()

		h := newTestCPUHarness(t, chipID, a.b)
		h.step(256)

		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0000:]); got != 0 {
			t.Fatalf("chip 0x%04X: locked RegChipID = 0x%04X, want 0", chipID, got)
		}
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0002:]); got != 0xDEAD {
			t.Fatalf("chip 0x%04X: read clobbered write staging = 0x%04X, want 0xDEAD", chipID, got)
		}
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0004:]); got != chipID {
			t.Fatalf("chip 0x%04X: unlocked RegChipID = 0x%04X, want 0x%04X", chipID, got, chipID)
		}
		wantVer := ChipVerDefault
		if chipID == ChipIDRTL8367C {
			wantVer = ChipVerRTL8367S
		}
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0006:]); got != wantVer {
			t.Fatalf("chip 0x%04X: unlocked RegChipVer = 0x%04X, want 0x%04X", chipID, got, wantVer)
		}
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0008:]); got != MagicIDUnlock {
			t.Fatalf("chip 0x%04X: post-read write staging = 0x%04X, want 0x%04X", chipID, got, MagicIDUnlock)
		}
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x000A:]); got != 0 {
			t.Fatalf("chip 0x%04X: relocked RegChipID = 0x%04X, want 0", chipID, got)
		}
	}
}

func TestDW8051ClockStrapCyclesPerSecond(t *testing.T) {
	cases := []struct {
		strap uint16
		want  uint64
	}{
		{0x0001, 200_000_000 / 4},
		{0x0011, 125_000_000 / 4},
		{0x0021, 100_000_000 / 4},
		{0x0031, 20_800_000 / 4},
		{0x0041, 62_500_000 / 4},
		{0x0051, 20_800_000 / 4},
		{0x0061, 20_800_000 / 4},
		{0x0071, 20_800_000 / 4},
	}

	h := newTestCPUHarness(t, ChipIDRTL8370B, []byte{0x80, 0xFE})
	if got := h.Fabric.CyclesPerSecond(); got != 62_500_000/4 {
		t.Fatalf("power-on CyclesPerSecond = %d, want %d", got, 62_500_000/4)
	}

	for _, tc := range cases {
		var a asm8051
		a.writeReg16(RegDW8051Rdy, tc.strap)
		a.halt()

		hCase := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
		hCase.step(64)
		if got := hCase.Fabric.CyclesPerSecond(); got != tc.want {
			t.Fatalf("strap 0x%04X: CyclesPerSecond = %d, want %d", tc.strap, got, tc.want)
		}
	}
}

func ocpIndrectAddr(phy uint8, ocpAddr uint16) uint16 {
	return IndrectAccessPHYBase |
		((ocpAddr << 2) & IndrectAccessOCP9_6Mask) |
		((uint16(phy) << 5) & IndrectAccessPHYNumMask) |
		((ocpAddr >> 1) & IndrectAccessOCP5_1Mask)
}

func ocpPrefix(ocpAddr uint16) uint16 {
	return (ocpAddr >> 4) & GPHYOCPMSB0Mask
}

func (a *asm8051) readPHYOCP(phy uint8, ocpAddr, xdataAddr uint16) {
	a.writeReg16(RegGPHYOCPMSB0, ocpPrefix(ocpAddr))
	a.writeReg16(RegIndrectAccessAddr, ocpIndrectAddr(phy, ocpAddr))
	a.writeReg16(RegIndrectAccessCtrl, IndrectAccessCmdBit)
	a.readReg16ToXDATA(RegIndrectAccessReadData, xdataAddr)
}

func (a *asm8051) writePHYOCP(phy uint8, ocpAddr, val uint16) {
	a.writeReg16(RegGPHYOCPMSB0, ocpPrefix(ocpAddr))
	a.writeReg16(RegIndrectAccessAddr, ocpIndrectAddr(phy, ocpAddr))
	a.writeReg16(RegIndrectAccessWriteData, val)
	a.writeReg16(RegIndrectAccessCtrl, IndrectAccessCmdBit|IndrectAccessRWBit)
}

func TestGPHYOCPPatchReadyHandshake(t *testing.T) {
	var a asm8051
	// Read power-on defaults for PHY 2: PHYID1, PHYID2, PHY_STATUS.
	a.readPHYOCP(2, OCPMIIPHYID1, 0x0010)
	a.readPHYOCP(2, OCPMIIPHYID2, 0x0012)
	a.readPHYOCP(2, OCPPHYStatus, 0x0014)

	// Request patch_ready on PHY 2 via OCP 0xB820 bit 4, then inspect 0xB800 on PHY 2 and PHY 1.
	a.writePHYOCP(2, OCPPatchCtrl, OCPPatchReqBit)
	a.readPHYOCP(2, OCPPatchStatus, 0x0016)
	a.readPHYOCP(1, OCPPatchStatus, 0x0018)

	// Clear patch request on PHY 2 and confirm 0xB800 bit 6 clears; also verify CTRL/STATUS read 0.
	a.writePHYOCP(2, OCPPatchCtrl, 0x0000)
	a.readPHYOCP(2, OCPPatchStatus, 0x001A)
	a.readReg16ToXDATA(RegIndrectAccessCtrl, 0x001C)
	a.readReg16ToXDATA(RegIndrectAccessStatus, 0x001E)
	a.halt()

	h := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
	h.step(1024)

	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0010:]); got != 0x001C {
		t.Fatalf("PHY2 ID1 = 0x%04X, want 0x001C", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0012:]); got != 0xC942 {
		t.Fatalf("PHY2 ID2 = 0x%04X, want 0xC942", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0014:]); got != 0x0003 {
		t.Fatalf("PHY2 STATUS = 0x%04X, want 0x0003", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0016:]); got&OCPPatchReadyBit != OCPPatchReadyBit {
		t.Fatalf("PHY2 OCP 0xB800 after set = 0x%04X, want bit 6 set", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0018:]); got&OCPPatchReadyBit != 0 {
		t.Fatalf("PHY1 OCP 0xB800 leaked patch_ready = 0x%04X", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x001A:]); got&OCPPatchReadyBit != 0 {
		t.Fatalf("PHY2 OCP 0xB800 after clear = 0x%04X, want bit 6 cleared", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x001C:]); got != 0 {
		t.Fatalf("RegIndrectAccessCtrl = 0x%04X, want 0", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x001E:]); got != 0 {
		t.Fatalf("RegIndrectAccessStatus = 0x%04X, want 0", got)
	}
}

func TestPortStatusAndTopology(t *testing.T) {
	f5 := New(fabric.Config{ChipID: uint32(ChipIDRTL8367C)}, fabric.Callbacks{})
	topo5 := f5.Topology()
	if topo5.NumChipPorts != 8 || topo5.CPUPort != 7 || topo5.FrontPortMask != 0x001F {
		t.Fatalf("RTL8367C topology = %+v", topo5)
	}
	if got := f5.ASIC.ReadReg16(RegPort0Status + 7); got != (2 | PortStatusDuplexBit | PortStatusLinkBit) {
		t.Fatalf("RTL8367C CPU port status = 0x%04X", got)
	}
	// Invalid front port 5 on 5-port chip must not mark port status link up.
	f5.SetPortAttached(5, true)
	if got := f5.ASIC.ReadReg16(RegPort0Status + 5); got != 0 {
		t.Fatalf("out-of-range port 5 status = 0x%04X, want 0", got)
	}

	f8 := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	topo8 := f8.Topology()
	if topo8.NumChipPorts != 11 || topo8.CPUPort != 10 || topo8.FrontPortMask != 0x00FF {
		t.Fatalf("RTL8370B topology = %+v", topo8)
	}
	if got := f8.ASIC.ReadReg16(RegPort0Status + 10); got != (2 | PortStatusDuplexBit | PortStatusLinkBit) {
		t.Fatalf("RTL8370B CPU port status = 0x%04X", got)
	}

	f8.SetPortAttached(2, true)
	wantUp := func(speed uint16) uint16 {
		return speed | PortStatusDuplexBit | PortStatusNWayBit | PortStatusLinkBit
	}
	if got := f8.ASIC.ReadReg16(RegPort0Status + 2); got != wantUp(2) {
		t.Fatalf("port 2 attach status = 0x%04X, want 0x%04X", got, wantUp(2))
	}
	f8.SetPortSpeed(2, soc.Speed10M)
	if got := f8.ASIC.ReadReg16(RegPort0Status + 2); got != wantUp(0) {
		t.Fatalf("port 2 10M status = 0x%04X, want 0x%04X", got, wantUp(0))
	}
	f8.SetPortSpeed(2, soc.Speed100M)
	if got := f8.ASIC.ReadReg16(RegPort0Status + 2); got != wantUp(1) {
		t.Fatalf("port 2 100M status = 0x%04X, want 0x%04X", got, wantUp(1))
	}
	f8.SetPortAttached(2, false)
	if got := f8.ASIC.ReadReg16(RegPort0Status + 2); got != 0 {
		t.Fatalf("port 2 detach status = 0x%04X, want 0", got)
	}

	for _, rawID := range []uint16{0, 0x9999} {
		a := NewASIC(rawID)
		if a.ChipID() != ChipIDRTL8370B {
			t.Fatalf("NewASIC(0x%04X).ChipID() = 0x%04X, want 0x%04X", rawID, a.ChipID(), ChipIDRTL8370B)
		}
	}
}

func TestGPIOInputDefaultsPulledHigh(t *testing.T) {
	var a asm8051
	for i, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		a.readReg16ToXDATA(reg, uint16(0x0010+2*i))
	}
	a.halt()

	h := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
	h.step(128)

	for i, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0010+2*i:]); got != 0xFFFF {
			t.Fatalf("initial Reg 0x%04X = 0x%04X, want 0xFFFF", reg, got)
		}
		// RegGPIOIn0..3 are read-only hardware input registers; firmware writes must be ignored.
		h.ASIC.WriteReg16(reg, 0x0000)
		if got := h.ASIC.ReadReg16(reg); got != 0xFFFF {
			t.Fatalf("post-write Reg 0x%04X = 0x%04X, want 0xFFFF (read-only)", reg, got)
		}
	}

	h.ASIC.Reset()
	for _, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		if got := h.ASIC.ReadReg16(reg); got != 0xFFFF {
			t.Fatalf("post-Reset Reg 0x%04X = 0x%04X, want 0xFFFF", reg, got)
		}
	}
}

func TestMIBCountersReadAndReset(t *testing.T) {
	a := NewASIC(ChipIDRTL8370B)
	if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
		t.Fatalf("initial RegMIBCtrl0 = 0x%04X, want 0", got)
	}

	ucast := make([]byte, 60)
	ucast[0] = 0x02
	mcast := make([]byte, 100)
	mcast[0] = 0x01
	bcast := make([]byte, 1500)
	copy(bcast[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})

	a.CountRX(1, ucast)
	a.CountRX(1, mcast)
	a.CountRX(9, bcast)
	a.CountTX(1, mcast)
	a.CountTX(9, ucast)
	a.CountRXDrop(1)
	a.CountTXDrop(1)

	a.addMIB64(1, MIBOffIfInOctets, (1<<32)-uint64(64+104)+7)
	if got := a.ReadMIB64(1, MIBOffIfInOctets); got != (1<<32)+7 {
		t.Fatalf("port 1 ifInOctets = 0x%X, want 0x%X", got, uint64(1<<32)+7)
	}
	if got := a.ReadMIB64(1, MIBOffEtherStatsOctets); got != 64+104 {
		t.Fatalf("port 1 etherStatsOctets = %d, want 168", got)
	}
	if got := a.ReadMIB32(1, MIBOffIfInUcastPkts); got != 1 {
		t.Fatalf("port 1 ifInUcastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffIfInMulticastPkts); got != 1 {
		t.Fatalf("port 1 ifInMulticastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffEtherStatsPkts64); got != 1 {
		t.Fatalf("port 1 pkts64 = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffEtherStatsPkts65to127); got != 1 {
		t.Fatalf("port 1 pkts65to127 = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffEtherStatsDropEvents); got != 1 {
		t.Fatalf("port 1 dropEvents = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffDot1dTpPortInDiscards); got != 1 {
		t.Fatalf("port 1 dot1dTpPortInDiscards = %d, want 1", got)
	}
	if got := a.ReadMIB64(1, MIBOffIfOutOctets); got != 104 {
		t.Fatalf("port 1 ifOutOctets = %d, want 104", got)
	}
	if got := a.ReadMIB32(1, MIBOffIfOutMulticastPkts); got != 1 {
		t.Fatalf("port 1 ifOutMulticastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, MIBOffIfOutDiscards); got != 1 {
		t.Fatalf("port 1 ifOutDiscards = %d, want 1", got)
	}

	if got := a.ReadMIB32(9, MIBOffIfInBroadcastPkts); got != 1 {
		t.Fatalf("port 9 ifInBroadcastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(9, MIBOffEtherStatsPkts1024toMax); got != 1 {
		t.Fatalf("port 9 pkts1024toMax = %d, want 1", got)
	}
	if got := a.ReadMIB32(9, MIBOffIfOutUcastPkts); got != 1 {
		t.Fatalf("port 9 ifOutUcastPkts = %d, want 1", got)
	}

	// Per-port reset for port 1 (bit 2+1 = 3): port 1 clears while port 9 stays intact.
	a.WriteReg16(RegMIBCtrl0, 1<<(2+1))
	if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
		t.Fatalf("RegMIBCtrl0 after port reset = 0x%04X, want 0", got)
	}
	if got := a.ReadMIB32(1, MIBOffIfInUcastPkts); got != 0 {
		t.Fatalf("port 1 ifInUcastPkts after reset = %d, want 0", got)
	}
	if got := a.ReadMIB32(9, MIBOffIfInBroadcastPkts); got != 1 {
		t.Fatalf("port 9 ifInBroadcastPkts cleared by port 1 reset: %d", got)
	}

	// Per-port reset for port 9 (bit 13+(9-8) = 14).
	a.WriteReg16(RegMIBCtrl0, 1<<(13+1))
	if got := a.ReadMIB32(9, MIBOffIfInBroadcastPkts); got != 0 {
		t.Fatalf("port 9 ifInBroadcastPkts after port 9 reset = %d, want 0", got)
	}

	// RO status bits (BUSY=0x0001, RESET_FLAG=0x0002) and unmodeled QM reset (0x0400) must not clear counters.
	a.CountRX(2, ucast)
	a.CountRX(10, bcast)
	for _, ctrl := range []uint16{MIBCtrl0ResetFlagBit, MIBCtrl0BusyBit | MIBCtrl0ResetFlagBit | MIBCtrl0QMResetBit} {
		a.WriteReg16(RegMIBCtrl0, ctrl)
		if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
			t.Fatalf("RegMIBCtrl0 after write 0x%04X = 0x%04X, want 0", ctrl, got)
		}
		if got := a.ReadMIB32(2, MIBOffIfInUcastPkts); got != 1 {
			t.Fatalf("port 2 cleared by non-global write 0x%04X: got %d, want 1", ctrl, got)
		}
		if got := a.ReadMIB32(10, MIBOffIfInBroadcastPkts); got != 1 {
			t.Fatalf("port 10 cleared by non-global write 0x%04X: got %d, want 1", ctrl, got)
		}
	}

	// Global reset (bit 11 = 0x0800) clears every port.
	if MIBCtrl0GlobalResetBit != 0x0800 {
		t.Fatalf("MIBCtrl0GlobalResetBit = 0x%04X, want 0x0800", MIBCtrl0GlobalResetBit)
	}
	a.WriteReg16(RegMIBCtrl0, MIBCtrl0GlobalResetBit)
	if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
		t.Fatalf("RegMIBCtrl0 after global reset = 0x%04X, want 0", got)
	}
	if got := a.ReadMIB32(2, MIBOffIfInUcastPkts); got != 0 {
		t.Fatalf("port 2 after global reset = %d, want 0", got)
	}
	if got := a.ReadMIB32(10, MIBOffIfInBroadcastPkts); got != 0 {
		t.Fatalf("port 10 after global reset = %d, want 0", got)
	}
}

func TestUnsupportedReporting(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	fab := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), Unsupported: tracker}, fabric.Callbacks{})
	a, sw := fab.ASIC, fab.Switch
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)

	// Negative checks: disabled/power-on defaults (0/0x0013 for mirror, 0/0x7FCB for SWC0,
	// 0 for QoS/storm, 0xFFFF/1 for rate limits) and passive reads must not trip EnablingLen.
	_ = a.ReadReg16(0x0302)
	_ = a.ReadReg16(0x1234)
	a.WriteReg16(0x09DA, 0x0000)
	a.WriteReg16(0x09DA, MirrorCtrl2SDefault)
	a.WriteReg16(0x1200, 0x0000)
	a.WriteReg16(0x1200, SWC0SDefault)
	a.WriteReg16(0x0302, 0x0000)
	a.WriteReg16(0x0901, 0x0000)
	a.WriteReg16(0x1411, 0x0000)
	a.WriteReg16(0x002F, 0xFFFF)
	a.WriteReg16(0x0030, 0x0001)
	a.WriteReg16(0x038E, 0xFFFF)
	a.WriteReg16(0x038F, 0x0001)
	a.WriteReg16(0x1234, 0x0000)
	if tracker.EnablingLen() != 0 {
		t.Fatalf("unexpected enabling events for reads/default-disabled writes: %+v", tracker.Snapshot())
	}
	if tracker.TotalHits() != 14 {
		t.Fatalf("TotalHits = %d, want 14 (%+v)", tracker.TotalHits(), tracker.Snapshot())
	}

	// Positive checks: active QoS, storm, ingress/egress rate limits, unmodeled reg, and IGMPActionASIC.
	a.WriteReg16(0x0302, 0x0F0F)
	a.WriteReg16(0x0900, 0x0044)
	a.WriteReg16(0x1410, 0x0010)
	a.WriteReg16(0x000F, 0x0100)
	a.WriteReg16(0x038C, 0x0100)
	a.WriteReg16(0x1234, 0xBEEF)

	a.SetIGMPAction(0, fabric.IGMPv2, fabric.IGMPActionASIC)
	igmp := makeIGMPPacket([6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x16}, [6]byte{0x02, 0, 0, 0, 0, 1},
		[4]byte{192, 168, 1, 10}, [4]byte{224, 0, 0, 0x16}, []byte{0x16, 0x00, 0x00, 0x00, 224, 0, 0, 1})
	sw.Ingress(0, igmp)

	got := make(map[string]bool)
	for _, ev := range tracker.Snapshot() {
		if ev.Kind == soc.UnsupportedEnabling {
			got[ev.Subsystem+":"+ev.Key] = true
		}
	}
	for _, want := range []string{
		"rtl8367-qos:qos-0x0302",
		"rtl8367-qos:qos-0x0900",
		"rtl8367-storm:storm-0x1410",
		"rtl8367-ratelimit:rate-0x000F",
		"rtl8367-ratelimit:rate-0x038C",
		"rtl8367-reg:reg-0x1234",
		"rtl8367-igmp:igmp-asic-port-0",
	} {
		if !got[want] {
			t.Fatalf("missing enabling unsupported event %q; snapshot=%+v", want, tracker.Snapshot())
		}
	}
}

func TestRegisterAccessMasksSaturateAndBoundedMaps(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	fab := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), Unsupported: tracker}, fabric.Callbacks{})
	a := fab.ASIC

	roRegs := []uint16{
		RegTableAccessStatus, RegTableReadData0, RegTableReadData0 + 9,
		RegMIBCounter0, RegMIBCounter0 + 3,
		RegChipID, RegChipVer,
		RegPort0Status, RegPort0Status + 10,
		RegRLDPLoopPortMask,
		RegNICRXRDRL, RegNICRXRDRH, RegNICTXASRL, RegNICTXASRH,
		RegNICCRXCPRL, RegNICCRXCPRH, RegNICCTXCPRL, RegNICCTXCPRH,
		RegNICSTXCURPKTRL, RegNICSTXCURPKTRH,
		RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3,
		RegIndrectAccessStatus, RegIndrectAccessReadData,
	}
	for _, reg := range roRegs {
		beforeRaw := a.Regs[reg]
		beforeRead := a.ReadReg16(reg)
		a.WriteReg16(reg, beforeRaw^0xFFFF)
		if a.Regs[reg] != beforeRaw || a.ReadReg16(reg) != beforeRead {
			t.Fatalf("RO reg 0x%04X mutated: raw 0x%X->0x%X read 0x%X->0x%X",
				reg, beforeRaw, a.Regs[reg], beforeRead, a.ReadReg16(reg))
		}
	}

	// countL2 saturates at 0 and 0xFFFF.
	rec := EncodeL2Unicast([6]byte{0x02, 0, 0, 0, 0, 1}, 1, 0, true, 2, false, 6)
	a.l2PortLearnCnt[2] = 0
	a.countL2(rec, -1)
	if a.l2PortLearnCnt[2] != 0 {
		t.Fatalf("countL2 underflowed: %d", a.l2PortLearnCnt[2])
	}
	a.l2PortLearnCnt[2] = ^uint16(0)
	a.countL2(rec, 1)
	if a.l2PortLearnCnt[2] != ^uint16(0) {
		t.Fatalf("countL2 overflowed: 0x%X", a.l2PortLearnCnt[2])
	}

	// PHY maps are bounded and out-of-range phy reads/writes are rejected.
	if got := a.readPHYOCP(maxFrontPorts, OCPMIIBMCR); got != 0 {
		t.Fatalf("out-of-range readPHYOCP returned 0x%04X, want 0", got)
	}
	if tracker.EnablingLen() != 0 {
		t.Fatalf("out-of-range readPHYOCP tripped EnablingLen: %+v", tracker.Snapshot())
	}
	a.writePHYOCP(maxFrontPorts, OCPMIIBMCR, 0x1234)
	for i := range maxPHYOCPEntries + 10 {
		a.setPHYOCP(uint32(i), uint16(i))
	}
	for i := range maxPHYRTCTSRAMEntries + 10 {
		a.setPHYRTCTSRAM(uint32(i), uint16(i))
	}
	if len(a.PHYOCP) > maxPHYOCPEntries || len(a.PHYRTCTSRAM) > maxPHYRTCTSRAMEntries {
		t.Fatalf("map caps exceeded: ocp=%d rtct=%d", len(a.PHYOCP), len(a.PHYRTCTSRAM))
	}
	got := make(map[string]bool)
	for _, ev := range tracker.Snapshot() {
		got[string(ev.Kind)+":"+ev.Subsystem+":"+ev.Key] = true
	}
	for _, want := range []string{
		"read:rtl8367-phy:phy-out-of-range",
		"enabling:rtl8367-phy:phy-out-of-range",
		"enabling:rtl8367-phy:phy-ocp-cap",
		"enabling:rtl8367-phy:phy-rtct-cap",
	} {
		if !got[want] {
			t.Fatalf("missing event %q; snapshot=%+v", want, tracker.Snapshot())
		}
	}

	// Zero-allocation fast path when no UnsupportedReporter is attached.
	a.unsupported = nil
	allocs := testing.AllocsPerRun(50, func() {
		_ = a.ReadReg16(0x1234)
		a.WriteReg16(0x1234, 0xBEEF)
		_ = a.readPHYOCP(maxFrontPorts, OCPMIIBMCR)
		a.writePHYOCP(maxFrontPorts, OCPMIIBMCR, 0x1234)
		a.setPHYOCP(0xFFFFFF, 1)
		a.setPHYRTCTSRAM(0xFFFFFF, 1)
	})
	if allocs != 0 {
		t.Fatalf("rtl8367 unsupported paths with nil reporter allocated %v", allocs)
	}
}

func TestRTL8367SSiliconDefaultsIPMCAndLUT(t *testing.T) {
	a := NewASIC(ChipIDRTL8367C)
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)
	sw := NewSwitch(a)

	// 1. Unlocked ChipVer and power-on defaults probed on physical RTL8367S silicon.
	a.WriteReg16(RegMagicID, MagicIDUnlock)
	if got := a.ReadReg16(RegChipVer); got != ChipVerRTL8367S {
		t.Fatalf("CHIP_VER = 0x%04X, want 0x%04X", got, ChipVerRTL8367S)
	}
	if got := a.ReadReg16(RegPort0MiscCfg); got != 0x48B0 {
		t.Fatalf("PORT0_MISC_CFG default = 0x%04X, want 0x48B0", got)
	}
	if got := a.ReadReg16(RegIGMPPort0Ctrl); got != 0x7C00 {
		t.Fatalf("IGMP_PORT0_CONTROL default = 0x%04X, want 0x7C00", got)
	}
	if got := a.ReadReg16(RegIGMPMLDCfg3); got != 0x0024 {
		t.Fatalf("IGMP_MLD_CFG3 default = 0x%04X, want 0x0024", got)
	}
	if got := a.ReadReg16(RegLUTCfg); got != 0x020E {
		t.Fatalf("LUT_CFG default = 0x%04X, want 0x020E", got)
	}
	if got := a.ReadReg16(0x000F); got != 0xFFFF {
		t.Fatalf("ingress rate default = 0x%04X, want 0xFFFF", got)
	}
	if got := a.ReadReg16(0x038C); got != 0xFFFF {
		t.Fatalf("egress rate default = 0x%04X, want 0xFFFF", got)
	}

	// 2. IPMC bit 10 gating: clearing bit 10 drops 239.1.2.3 while bypassing 224.0.0.251 (mDNS).
	mcData := make([]byte, 64)
	copy(mcData[0:6], []byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03})
	copy(mcData[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	mcData[12], mcData[13] = 0x08, 0x00
	mcData[14] = 0x45
	copy(mcData[30:34], []byte{239, 1, 2, 3})

	mdns := make([]byte, 64)
	copy(mdns[0:6], []byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0xFB})
	copy(mdns[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	mdns[12], mdns[13] = 0x08, 0x00
	mdns[14] = 0x45
	copy(mdns[30:34], []byte{224, 0, 0, 251})

	if out := sw.Ingress(0, mcData); len(out) == 0 {
		t.Fatalf("239.1.2.3 should flood with default 0x7C00")
	}
	a.WriteReg16(RegIGMPPort0Ctrl, 0x0055) // clobbers bits [14:10]
	if out := sw.Ingress(0, mcData); len(out) != 0 {
		t.Fatalf("239.1.2.3 should drop when 0x1C05 bit 10 is cleared, got %+v", out)
	}
	if out := sw.Ingress(0, mdns); len(out) == 0 {
		t.Fatalf("224.0.0.251 should bypass via 0x1C15 bit 2 even with 0x1C05=0x0055")
	}
	// IGMP control frames set to Flood must not be dropped by IPMC bit 10 gating.
	a.SetIGMPAction(0, fabric.IGMPv2, fabric.IGMPActionFlood)
	igmpFlood := makeIGMPPacket([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, [6]byte{0x02, 0, 0, 0, 0, 1},
		[4]byte{192, 168, 1, 10}, [4]byte{239, 1, 2, 3}, []byte{0x16, 0x00, 0x00, 0x00, 239, 1, 2, 3})
	if out := sw.Ingress(0, igmpFlood); len(out) == 0 {
		t.Fatalf("IGMP control frame with action Flood should not be dropped when 0x1C05 bit 10 is cleared")
	}
	// LUT-matched multicast groups still forward when bit 10 is cleared (bit 10 gates unknown multicast).
	mcLUT := EncodeIPMCv4([4]byte{}, [4]byte{239, 1, 2, 4}, 1<<1)
	for i := range uint16(6) {
		a.WriteReg16(RegTableWriteData0+i, mcLUT[i])
	}
	a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeL2)
	mcMatched := make([]byte, 64)
	copy(mcMatched[0:6], []byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x04})
	copy(mcMatched[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	mcMatched[12], mcMatched[13] = 0x08, 0x00
	mcMatched[14] = 0x45
	copy(mcMatched[30:34], []byte{239, 1, 2, 4})
	if out := sw.Ingress(0, mcMatched); len(out) == 0 {
		t.Fatalf("LUT-matched multicast group 239.1.2.4 should still forward when 0x1C05 bit 10 is cleared")
	}
	a.WriteReg16(RegIGMPPort0Ctrl, 0x7D55)
	if out := sw.Ingress(0, mcData); len(out) == 0 {
		t.Fatalf("239.1.2.3 should flood again with 0x1C05=0x7D55")
	}

	// 3. L2 LUT w[5] bit 5 (nosalearn) protects an entry from SA overwrite and dynamic flush,
	//    and LUT reads on RTL8367C/S set hardware valid bit 6 (0x0040) in w[5].
	mac := [6]byte{0x02, 0x83, 0x67, 0x00, 0x00, 0x07}
	rec := EncodeL2Unicast(mac, 1, 0, true, 7, false, 3)
	rec[5] = L2Word5NoSALearnBit
	for i := range uint16(6) {
		a.WriteReg16(RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeL2)

	spoof := make([]byte, 64)
	copy(spoof[0:6], []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x0E})
	copy(spoof[6:12], mac[:])
	spoof[12], spoof[13] = 0x88, 0xCC
	sw.Ingress(0, spoof)

	// Dynamic-only flush on all ports must keep w[5].nosalearn intact.
	a.WriteReg16(RegL2FlushCtrl1, 0)
	a.WriteReg16(RegL2FlushCtrl2, 0x00FF)

	gotRec, ok := a.LookupL2Unicast(mac, 1, 0, true)
	if !ok || l2EntryPort(gotRec) != 7 {
		t.Fatalf("nosalearn MAC moved or flushed (ok=%v, port=%d), want CPU port 7", ok, l2EntryPort(gotRec))
	}
	a.WriteReg16(RegTableAccessAddr, 0)
	a.WriteReg16(RegTableAccessCtrl, TableTypeL2|(uint16(LUTReadMethodNextL2UC)<<TableAccessMethodShift))
	if w5 := a.ReadReg16(RegTableReadData0 + 5); w5&(L2Word5NoSALearnBit|L2Word5ValidBit) != (L2Word5NoSALearnBit | L2Word5ValidBit) {
		t.Fatalf("LUT read w[5] = 0x%04X, want bits 5+6 (0x0060) set", w5)
	}

	// 4. Corrected MIB discard word offsets: ifOutDiscards=78, dot1dTpPortInDiscards=80.
	//    Step 2 already dropped 1 IPMC frame on port 0, incrementing dot1dTpPortInDiscards to 1.
	a.CountTXDrop(0)
	a.CountInDiscard(0)
	if got := a.ReadMIB32(0, 78); got != 1 {
		t.Fatalf("MIB word 78 (ifOutDiscards) = %d, want 1", got)
	}
	if got := a.ReadMIB32(0, 80); got != 2 {
		t.Fatalf("MIB word 80 (dot1dTpPortInDiscards) = %d, want 2", got)
	}
}

func TestMirroringSwitchMACAndRTCT(t *testing.T) {
	baseMAC := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	fab := New(fabric.Config{ChipID: uint32(ChipIDRTL8367C), SwitchMAC: baseMAC}, fabric.Callbacks{})
	a, sw := fab.ASIC, fab.Switch
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)
	a.SetPortAttached(4, true)

	// 1. SwitchMAC sync via 0x1209..0x120B (visible immediately before Ingress and cleared on Reset)
	//    + CPU-bound mirror exclusion.
	regMAC := [6]byte{0x06, 0x83, 0x67, 0x10, 0x5E, 0x05}
	a.WriteReg16(RegSwitchMAC0, 0x5E05)
	a.WriteReg16(RegSwitchMAC1, 0x6710)
	a.WriteReg16(RegSwitchMAC2, 0x0683)
	if got := fab.SwitchMAC(); got != regMAC {
		t.Fatalf("Fabric.SwitchMAC() before Ingress = %x, want %x", got, regMAC)
	}
	a.WriteReg16(RegMirrorSrcMask, 1<<0)
	a.WriteReg16(RegMirrorCtrl, (4<<4)|0x0200) // RX mirror port 0 -> port 4

	cpuFrame := make([]byte, 64)
	copy(cpuFrame[0:6], regMAC[:])
	copy(cpuFrame[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	cpuFrame[12], cpuFrame[13] = 0x08, 0x00
	out := sw.Ingress(0, cpuFrame)
	if len(out) != 1 || out[0].Port != sw.asic.cpuPort {
		t.Fatalf("CPU-bound frame should trap to CPU without mirror, got %+v", out)
	}

	// 2. Port-to-port RX mirror: port 0 -> port 1 mirrors to port 4 without double-counting TX MIB;
	//    detached mirror destination suppresses mirroring; dropped ingress frames are not mirrored.
	learnP1 := make([]byte, 64)
	copy(learnP1[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(learnP1[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x11})
	learnP1[12], learnP1[13] = 0x08, 0x00
	sw.Ingress(1, learnP1)

	p2p := make([]byte, 64)
	copy(p2p[0:6], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x11})
	copy(p2p[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	p2p[12], p2p[13] = 0x08, 0x00
	txBefore := a.ReadMIB32(4, 82)
	out = sw.Ingress(0, p2p)
	var hitP1, hitMirror bool
	for _, eg := range out {
		if eg.Port == 1 {
			hitP1 = true
		}
		if eg.Port == 4 {
			hitMirror = true
		}
	}
	if !hitP1 || !hitMirror {
		t.Fatalf("RX mirror: expected forward to port 1 + mirror to port 4, got %+v", out)
	}
	if got := a.ReadMIB32(4, 82); got != txBefore {
		t.Fatalf("appendMirror should not directly increment dstPort TX MIB (got %d, want %d)", got, txBefore)
	}

	// Detached mirror destination must not receive mirrored frames.
	a.SetPortAttached(4, false)
	out = sw.Ingress(0, p2p)
	for _, eg := range out {
		if eg.Port == 4 {
			t.Fatalf("detached mirror destination port 4 should not receive mirrored frame, got %+v", out)
		}
	}
	a.SetPortAttached(4, true)

	// STP-blocked ingress drops must not mirror and must increment dot1dTpPortInDiscards.
	discBefore := a.ReadMIB32(0, 80)
	a.WriteReg16(RegMSTI0Ctrl0, 0xFFFD) // port 0 = Blocking (1)
	if out = sw.Ingress(0, p2p); len(out) != 0 {
		t.Fatalf("STP-blocked frame should drop without mirror, got %+v", out)
	}
	if got := a.ReadMIB32(0, 80); got != discBefore+1 {
		t.Fatalf("STP-blocked frame did not increment InDiscards: got %d, want %d", got, discBefore+1)
	}
	a.WriteReg16(RegMSTI0Ctrl0, 0xFFFF)

	// 3. Port-to-port and CPUTX TX mirror: monitor TX on port 1 -> mirror to port 4.
	a.WriteReg16(RegMirrorSrcMask, 1<<1)
	a.WriteReg16(RegMirrorCtrl, (4<<4)|0x0400) // TX mirror port 1 -> port 4
	out = sw.Ingress(0, p2p)
	hitP1, hitMirror = false, false
	for _, eg := range out {
		if eg.Port == 1 {
			hitP1 = true
		}
		if eg.Port == 4 {
			hitMirror = true
		}
	}
	if !hitP1 || !hitMirror {
		t.Fatalf("TX mirror: expected forward to port 1 + mirror to port 4, got %+v", out)
	}
	out = sw.CPUTX(p2p, soc.CPUTag{PortMask: 1 << 1, Allow: false}, true)
	hitP1, hitMirror = false, false
	for _, eg := range out {
		if eg.Port == 1 {
			hitP1 = true
		}
		if eg.Port == 4 {
			hitMirror = true
		}
	}
	if !hitP1 || !hitMirror {
		t.Fatalf("CPUTX TX mirror: expected port 1 + mirror port 4, got %+v", out)
	}

	// 4. Hardware GPHY RTCT cable test + SRAM write/readback via 0xA436/0xA438.
	a.writePHYOCP(0, OCPRTCTCtrl, 0x00F1)
	if a.readPHYOCP(0, OCPRTCTCtrl)&0x8000 == 0 {
		t.Fatalf("RTCT_CTRL done bit 15 not set on port 0")
	}
	for pair := range uint16(4) {
		a.writePHYOCP(0, OCPRTCTSRAMAddr, 0x802A+pair*4)
		if st := a.readPHYOCP(0, OCPRTCTSRAMData); st != 0x0060 {
			t.Fatalf("attached port 0 pair %d status = 0x%04X, want 0x0060", pair, st)
		}
		a.writePHYOCP(0, OCPRTCTSRAMAddr, 0x802C+pair*4)
		if ln := a.readPHYOCP(0, OCPRTCTSRAMData); ln != 0x0000 {
			t.Fatalf("attached port 0 pair %d len = 0x%04X, want 0x0000", pair, ln)
		}
	}
	a.writePHYOCP(0, OCPRTCTSRAMAddr, 0x809A)
	a.writePHYOCP(0, OCPRTCTSRAMData, 0x8911)
	if got := a.readPHYOCP(0, OCPRTCTSRAMData); got != 0x8911 {
		t.Fatalf("PHY SRAM write/readback at 0x809A = 0x%04X, want 0x8911", got)
	}
	a.writePHYOCP(2, OCPRTCTCtrl, 0x00F1)
	a.writePHYOCP(2, OCPRTCTSRAMAddr, 0x802A)
	if st := a.readPHYOCP(2, OCPRTCTSRAMData); st != 0x0048 {
		t.Fatalf("detached port 2 pair A status = 0x%04X, want 0x0048", st)
	}
	a.writePHYOCP(2, OCPRTCTSRAMAddr, 0x802C)
	if ln := a.readPHYOCP(2, OCPRTCTSRAMData); ln != 0x0021 {
		t.Fatalf("detached port 2 pair A len = 0x%04X, want 0x0021", ln)
	}

	// 5. Reset clears SWITCH_MAC0..2 so Fabric.SwitchMAC() reverts to configured baseMAC.
	fab.Reset()
	if got := fab.SwitchMAC(); got != baseMAC {
		t.Fatalf("Fabric.SwitchMAC() after Reset = %x, want %x", got, baseMAC)
	}
}

func TestEX0PortLinkInterruptGatingAnd8051Vector(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceIRQ, soc.TraceText)
	fab := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), Tracer: tr}, fabric.Callbacks{})
	a := fab.ASIC
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fab.AttachCPU(cpu)

	// Attaching ports 1 & 3 sets RegPortLinkUpInd (0x1107) and RegIntrStatus (0x1102) bit 0; W1C clears individually.
	a.SetPortAttached(1, true)
	a.SetPortAttached(3, true)
	if got := a.ReadReg16(RegPortLinkUpInd); got != (1<<1)|(1<<3) {
		t.Fatalf("after attach RegPortLinkUpInd = 0x%04X, want 0x000A", got)
	}
	if got := a.ReadReg16(RegIntrStatus); got != IntrLinkChangeBit {
		t.Fatalf("after attach RegIntrStatus = 0x%04X, want 0x%04X", got, IntrLinkChangeBit)
	}
	a.WriteReg16(RegPortLinkUpInd, 1<<1)
	if got := a.ReadReg16(RegPortLinkUpInd); got != 1<<3 {
		t.Fatalf("after W1C bit 1 RegPortLinkUpInd = 0x%04X, want 0x0008", got)
	}
	a.SetPortAttached(3, false)
	if got := a.ReadReg16(RegPortLinkDownInd); got != 1<<3 {
		t.Fatalf("after detach RegPortLinkDownInd = 0x%04X, want 0x0008", got)
	}

	// Level-sensitive mode (IT0 = 0): gated by RegIntrCtrl (0x1101) & IntrLinkChangeBit.
	cpu.SetRawSFR(mcs51.SFR_TCON, 0x20) // TF0=1, IT0=0
	a.WriteReg16(RegIntrCtrl, IntrLinkChangeBit)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x22 {
		t.Fatalf("level assert TCON = 0x%02X, want 0x22", got)
	}
	if !strings.Contains(traceBuf.String(), "assert rtl8367-link") {
		t.Fatalf("missing EX0 assert trace: %q", traceBuf.String())
	}
	// While int0_n is asserted low by PumpEX0IRQ, Timer 0 with GATE0=1 must not count.
	cpu.SetRawSFR(mcs51.SFR_CKCON, 0x09)
	cpu.SetRawSFR(mcs51.SFR_TMOD, 0x09) // GATE0=1, Mode 1
	cpu.SetRawSFR(mcs51.SFR_TCON, 0x12) // TR0=1, IE0=1
	cpu.StepTimersAndInterrupts(1)
	if got := cpu.RawSFR(mcs51.SFR_TL0); got != 0 {
		t.Fatalf("Timer 0 counted while GATE0=1 and int0_n low: TL0=%d", got)
	}

	// Clearing RegIntrCtrl releases IE0 and releases int0_n high so Timer 0 GATE0 resumes.
	traceBuf.Reset()
	a.WriteReg16(RegIntrCtrl, 0)
	fab.PumpIRQ(cpu)
	if got := cpu.RawSFR(mcs51.SFR_TCON); got != 0x10 {
		t.Fatalf("after clearing RegIntrCtrl TCON = 0x%02X, want 0x10", got)
	}
	if !strings.Contains(traceBuf.String(), "deassert rtl8367-link") {
		t.Fatalf("missing EX0 deassert trace: %q", traceBuf.String())
	}
	cpu.StepTimersAndInterrupts(1)
	if got := cpu.RawSFR(mcs51.SFR_TL0); got != 1 {
		t.Fatalf("Timer 0 did not resume after int0_n deasserted: TL0=%d", got)
	}

	// Restoring RegIntrCtrl reasserts; W1C on RegIntrStatus clears EX0Pending.
	a.WriteReg16(RegIntrCtrl, IntrLinkChangeBit)
	fab.PumpIRQ(cpu)
	if !a.EX0Pending() || cpu.RawSFR(mcs51.SFR_TCON)&0x02 == 0 {
		t.Fatalf("restoring RegIntrCtrl did not reassert EX0: pending=%v TCON=0x%02X", a.EX0Pending(), cpu.RawSFR(mcs51.SFR_TCON))
	}
	a.WriteReg16(RegIntrStatus, IntrLinkChangeBit)
	fab.PumpIRQ(cpu)
	if a.EX0Pending() || cpu.RawSFR(mcs51.SFR_TCON)&0x02 != 0 {
		t.Fatalf("W1C RegIntrStatus did not deassert EX0: pending=%v TCON=0x%02X", a.EX0Pending(), cpu.RawSFR(mcs51.SFR_TCON))
	}

	// Edge-sensitive mode (IT0 = 1) end-to-end 8051 ISR vectoring to VecExt0 (0x0003).
	var a8 asm8051
	a8.emit(0x02, 0x00, 0x30) // 0x0000: LJMP 0x0030
	// Pad up to 0x0003 (already at offset 3): EX0 ISR clears 0x1102 and increments XDATA[0x0000].
	a8.emit(0x90, 0x00, 0x00, 0xE0, 0x04, 0xF0) // MOV DPTR,#0; MOVX A,@DPTR; INC A; MOVX @DPTR,A
	a8.writeReg16(RegIntrStatus, IntrLinkChangeBit)
	a8.writeReg16(RegPortLinkUpInd, 0x00FF)
	a8.emit(0x32) // RETI
	for len(a8.b) < 0x30 {
		a8.emit(0x00)
	}
	a8.writeReg16(RegIntrCtrl, IntrLinkChangeBit)
	a8.movDirectImm(mcs51.SFR_TCON, 0x01) // IT0=1
	a8.movDirectImm(mcs51.SFR_IE, 0x81)   // EA=1, EX0=1
	a8.halt()

	h := newTestCPUHarness(t, ChipIDRTL8370B, a8.b)
	h.step(64)
	if h.CPU.XDATA[0x0000] != 0 {
		t.Fatalf("spurious EX0 before link transition: XDATA[0]=%d", h.CPU.XDATA[0x0000])
	}
	h.Fabric.SetPortAttached(2, true)
	h.step(64)
	if got := h.CPU.XDATA[0x0000]; got != 1 {
		t.Fatalf("after link up XDATA[0] = %d, want 1", got)
	}
	if h.ASIC.EX0Pending() {
		t.Fatal("EX0 ISR did not clear RegIntrStatus")
	}

	// Reset clears pending EX0 status even with attached ports.
	h.Fabric.SetPortAttached(4, true)
	h.Fabric.Reset()
	if h.ASIC.EX0Pending() || h.ASIC.ReadReg16(RegIntrStatus) != 0 || h.ASIC.ReadReg16(RegPortLinkUpInd) != 0 {
		t.Fatalf("Reset left pending EX0 state: status=0x%04X up=0x%04X",
			h.ASIC.ReadReg16(RegIntrStatus), h.ASIC.ReadReg16(RegPortLinkUpInd))
	}
}
