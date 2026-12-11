package rtl8367

import (
	"bytes"
	"encoding/binary"
	"io"
	"slices"
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func makeSynthetic8051Image(code []byte) []byte {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)
	return raw
}

func newSyntheticSoC(t *testing.T, chipID uint16, code []byte, serialOut io.Writer) *SoC {
	t.Helper()
	info := firmware.ImageInfo{
		Kind:           firmware.ImageKindFullManaged,
		ExpectedChipID: uint32(chipID),
	}
	s, err := NewSoC(makeSynthetic8051Image(code), info, serialOut)
	if err != nil {
		t.Fatalf("NewSoC(0x%04X): %v", chipID, err)
	}
	return s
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

func (a *asm8051) readReg16WithSetbToXDATA(reg, xdataAddr uint16) {
	a.movDirectImm(soc.SFR_REG_ADDRH, byte(reg>>8))
	a.movDirectImm(soc.SFR_REG_ADDRL, byte(reg))
	a.emit(0xD2, soc.SFR_EXEC_GO) // SETB 0xA0 triggers ExecReadReg (0x01)
	a.storeDirectToXDATA(soc.SFR_REG_RD_H, xdataAddr)
	a.storeDirectToXDATA(soc.SFR_REG_RD_L, xdataAddr+1)
}

func (a *asm8051) storeDirectToXDATA(direct byte, xdataAddr uint16) {
	a.emit(0x90, byte(xdataAddr>>8), byte(xdataAddr)) // MOV DPTR, #xdataAddr
	a.emit(0xE5, direct)                              // MOV A, direct
	a.emit(0xF0)                                      // MOVX @DPTR, A
}

func (a *asm8051) sendSerialString(s string) {
	for i := range len(s) {
		a.movDirectImm(mcs51.SFR_SBUF, s[i])
	}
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

		s := newSyntheticSoC(t, chipID, a.b, nil)
		s.StepBatch(256)

		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0000:]); got != 0 {
			t.Fatalf("chip 0x%04X: locked RegChipID = 0x%04X, want 0", chipID, got)
		}
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0002:]); got != 0xDEAD {
			t.Fatalf("chip 0x%04X: read clobbered write staging = 0x%04X, want 0xDEAD", chipID, got)
		}
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0004:]); got != chipID {
			t.Fatalf("chip 0x%04X: unlocked RegChipID = 0x%04X, want 0x%04X", chipID, got, chipID)
		}
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0006:]); got != ChipVerDefault {
			t.Fatalf("chip 0x%04X: unlocked RegChipVer = 0x%04X, want 0x%04X", chipID, got, ChipVerDefault)
		}
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0008:]); got != MagicIDUnlock {
			t.Fatalf("chip 0x%04X: post-read write staging = 0x%04X, want 0x%04X", chipID, got, MagicIDUnlock)
		}
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x000A:]); got != 0 {
			t.Fatalf("chip 0x%04X: relocked RegChipID = 0x%04X, want 0", chipID, got)
		}
	}
}

func TestDW8051ClockStrapCyclesPerSecond(t *testing.T) {
	cases := []struct {
		strap uint16
		want  uint64
	}{
		{0x0041, 62_500_000 / 4},
		{0x0011, 125_000_000 / 4},
		{0x0021, 100_000_000 / 4},
		{0x0061, 200_000_000 / 4},
		{0x0001, 20_800_000 / 4},
		{0x0031, 20_800_000 / 4},
		{0x0051, 20_800_000 / 4},
		{0x0071, 20_800_000 / 4},
	}

	s := newSyntheticSoC(t, ChipIDRTL8370B, []byte{0x80, 0xFE}, nil)
	if got := s.CyclesPerSecond(); got != 62_500_000/4 {
		t.Fatalf("power-on CyclesPerSecond = %d, want %d", got, 62_500_000/4)
	}

	for _, tc := range cases {
		var a asm8051
		a.writeReg16(RegDW8051Rdy, tc.strap)
		a.halt()

		socCase := newSyntheticSoC(t, ChipIDRTL8370B, a.b, nil)
		socCase.StepBatch(64)
		if got := socCase.CyclesPerSecond(); got != tc.want {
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

	s := newSyntheticSoC(t, ChipIDRTL8370B, a.b, nil)
	s.StepBatch(1024)

	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0010:]); got != 0x001C {
		t.Fatalf("PHY2 ID1 = 0x%04X, want 0x001C", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0012:]); got != 0xC942 {
		t.Fatalf("PHY2 ID2 = 0x%04X, want 0xC942", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0014:]); got != 0x0003 {
		t.Fatalf("PHY2 STATUS = 0x%04X, want 0x0003", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0016:]); got&OCPPatchReadyBit != OCPPatchReadyBit {
		t.Fatalf("PHY2 OCP 0xB800 after set = 0x%04X, want bit 6 set", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0018:]); got&OCPPatchReadyBit != 0 {
		t.Fatalf("PHY1 OCP 0xB800 leaked patch_ready = 0x%04X", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x001A:]); got&OCPPatchReadyBit != 0 {
		t.Fatalf("PHY2 OCP 0xB800 after clear = 0x%04X, want bit 6 cleared", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x001C:]); got != 0 {
		t.Fatalf("RegIndrectAccessCtrl = 0x%04X, want 0", got)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x001E:]); got != 0 {
		t.Fatalf("RegIndrectAccessStatus = 0x%04X, want 0", got)
	}
}

func TestPortStatusAndTopology(t *testing.T) {
	s5 := newSyntheticSoC(t, ChipIDRTL8367C, []byte{0x80, 0xFE}, nil)
	if s5.Board.Name != "5GT" || !slices.Equal(s5.Board.FrontToChip, []uint8{0, 1, 2, 3, 4}) {
		t.Fatalf("RTL8367C Board = %+v, want 5GT", s5.Board)
	}
	if s5.NumChipPorts() != 8 || s5.CPUPort() != 7 || s5.ValidFrontPortMask() != 0x001F {
		t.Fatalf("RTL8367C topology = (num=%d, cpu=%d, mask=0x%04X)", s5.NumChipPorts(), s5.CPUPort(), s5.ValidFrontPortMask())
	}
	if got := s5.Reg(RegPort0Status + 7); got != (2 | PortStatusDuplexBit | PortStatusLinkBit) {
		t.Fatalf("RTL8367C CPU port status = 0x%04X", got)
	}
	// Invalid front port 5 on 5-port chip must not mark port status link up.
	s5.Attach(5)
	if got := s5.Reg(RegPort0Status + 5); got != 0 {
		t.Fatalf("out-of-range port 5 status = 0x%04X, want 0", got)
	}

	s8 := newSyntheticSoC(t, ChipIDRTL8370B, []byte{0x80, 0xFE}, nil)
	if s8.Board.Name != "8GT" || !slices.Equal(s8.Board.FrontToChip, []uint8{0, 1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("RTL8370B Board = %+v, want 8GT", s8.Board)
	}
	if s8.NumChipPorts() != 11 || s8.CPUPort() != 10 || s8.ValidFrontPortMask() != 0x00FF {
		t.Fatalf("RTL8370B topology = (num=%d, cpu=%d, mask=0x%04X)", s8.NumChipPorts(), s8.CPUPort(), s8.ValidFrontPortMask())
	}
	if got := s8.Reg(RegPort0Status + 10); got != (2 | PortStatusDuplexBit | PortStatusLinkBit) {
		t.Fatalf("RTL8370B CPU port status = 0x%04X", got)
	}

	s8.Attach(2)
	wantUp := func(speed uint16) uint16 {
		return speed | PortStatusDuplexBit | PortStatusNWayBit | PortStatusLinkBit
	}
	if got := s8.Reg(RegPort0Status + 2); got != wantUp(2) {
		t.Fatalf("port 2 attach status = 0x%04X, want 0x%04X", got, wantUp(2))
	}
	s8.SetPortSpeed(2, soc.Speed10M)
	if got := s8.Reg(RegPort0Status + 2); got != wantUp(0) {
		t.Fatalf("port 2 10M status = 0x%04X, want 0x%04X", got, wantUp(0))
	}
	s8.SetPortSpeed(2, soc.Speed100M)
	if got := s8.Reg(RegPort0Status + 2); got != wantUp(1) {
		t.Fatalf("port 2 100M status = 0x%04X, want 0x%04X", got, wantUp(1))
	}
	s8.Detach(2)
	if got := s8.Reg(RegPort0Status + 2); got != 0 {
		t.Fatalf("port 2 detach status = 0x%04X, want 0", got)
	}

	for _, rawID := range []uint16{0, 0x9999} {
		a := NewASIC(rawID)
		if a.ChipID() != ChipIDRTL8370B {
			t.Fatalf("NewASIC(0x%04X).ChipID() = 0x%04X, want 0x%04X", rawID, a.ChipID(), ChipIDRTL8370B)
		}
	}
}

func TestSoftResetViaReg1322(t *testing.T) {
	var prog asm8051
	prog.sendSerialString("BOOT\n")
	prog.writeReg16(RegMagicID, MagicIDUnlock)
	prog.readReg16WithSetbToXDATA(RegChipID, 0x0020)
	prog.readReg16ToXDATA(RegDW8051Rdy, 0x0022)
	prog.emit(0x90, 0x00, 0x30, 0x74, 0xA5, 0xF0) // XDATA[0x0030] = 0xA5
	prog.movDirectImm(0x40, 0x5A)                 // IRAM[0x40] = 0x5A
	prog.writeReg16(RegDW8051Rdy, 0x0011)
	prog.writeReg16(RegChipReset, SwitchResetBit)
	prog.readReg16ToXDATA(RegChipReset, 0x0024)
	for range 64 {
		prog.emit(0x00) // NOP window to inspect state after ResetCount == 1
	}
	prog.writeReg16(RegChipReset, DW8051ResetBit)
	prog.halt()

	var uart bytes.Buffer
	s := newSyntheticSoC(t, ChipIDRTL8367C, prog.b, &uart)
	switchResets := 0
	s.ASIC.OnSwitchReset = func() {
		switchResets++
	}
	s.Attach(1)
	s.Flash.Data[0x7FF00] = 0x77

	for s.ResetCount() == 0 && s.Cycles() < 5000 {
		s.StepBatch(1)
	}
	if s.ResetCount() != 1 || switchResets != 1 {
		t.Fatalf("ResetCount=%d switchResets=%d, want 1 and 1", s.ResetCount(), switchResets)
	}
	if got := s.CPU.IRAM[0x40]; got != 0 {
		t.Fatalf("IRAM[0x40] immediately after softReset = 0x%02X, want 0", got)
	}
	if got := s.CPU.XDATA[0x0030]; got != 0 {
		t.Fatalf("XDATA[0x0030] immediately after softReset = 0x%02X, want 0", got)
	}
	cyclesAtReset := s.Cycles()
	sinceResetAtTrigger := s.CyclesSinceReset()
	if sinceResetAtTrigger >= cyclesAtReset {
		t.Fatalf("CyclesSinceReset immediately after softReset = %d, want well below total %d", sinceResetAtTrigger, cyclesAtReset)
	}
	if got := s.Reg(RegDW8051Rdy); got != DW8051RdyDefault {
		t.Fatalf("RegDW8051Rdy after softReset = 0x%04X, want 0x%04X", got, DW8051RdyDefault)
	}
	if s.Flash.Data[0x7FF00] != 0x77 {
		t.Fatalf("Flash.Data[0x7FF00] lost across softReset: 0x%02X", s.Flash.Data[0x7FF00])
	}
	if got := s.Reg(RegPort0Status + 1); got&PortStatusLinkBit == 0 {
		t.Fatalf("port 1 link lost across softReset: status=0x%04X", got)
	}

	// Step through boot 2 prefix + SETB 0xA0 read before the second reset fires.
	s.StepBatch(80)
	if s.ResetCount() != 1 {
		t.Fatalf("unexpected second reset while stepping boot 2 (ResetCount=%d)", s.ResetCount())
	}
	if s.Cycles() <= cyclesAtReset || s.CyclesSinceReset() == 0 {
		t.Fatalf("cycles did not advance monotonically after reset: total=%d sinceReset=%d", s.Cycles(), s.CyclesSinceReset())
	}
	if uart.String() != "BOOT\nBOOT\n" {
		t.Fatalf("UART = %q, want %q", uart.String(), "BOOT\nBOOT\n")
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0020:]); got != ChipIDRTL8367C {
		t.Fatalf("post-reset SETB 0xA0 ChipID read = 0x%04X, want 0x%04X", got, ChipIDRTL8367C)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0022:]); got != DW8051RdyDefault {
		t.Fatalf("post-reset RegDW8051Rdy read = 0x%04X, want 0x%04X", got, DW8051RdyDefault)
	}
	if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0024:]); got != 0 {
		t.Fatalf("SwitchResetBit did not self-clear: 0x%04X", got)
	}
}

func TestGPIOInputDefaultsPulledHigh(t *testing.T) {
	var a asm8051
	for i, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		a.readReg16ToXDATA(reg, uint16(0x0010+2*i))
	}
	a.halt()

	s := newSyntheticSoC(t, ChipIDRTL8370B, a.b, nil)
	s.StepBatch(128)

	for i, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		if got := binary.BigEndian.Uint16(s.CPU.XDATA[0x0010+2*i:]); got != 0xFFFF {
			t.Fatalf("initial Reg 0x%04X = 0x%04X, want 0xFFFF", reg, got)
		}
		// RegGPIOIn0..3 are read-only hardware input registers; firmware writes must be ignored.
		s.ASIC.WriteReg16(reg, 0x0000)
		if got := s.ASIC.ReadReg16(reg); got != 0xFFFF {
			t.Fatalf("post-write Reg 0x%04X = 0x%04X, want 0xFFFF (read-only)", reg, got)
		}
	}

	s.ASIC.Reset()
	for _, reg := range []uint16{RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3} {
		if got := s.ASIC.ReadReg16(reg); got != 0xFFFF {
			t.Fatalf("post-Reset Reg 0x%04X = 0x%04X, want 0xFFFF", reg, got)
		}
	}
}

func readMIBCounter32ViaRegBus(a *ASIC, port uint8, wordOff int) uint32 {
	mibOff := int(port)*mibPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	base := mibOff & 3
	lo := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base)))
	hi := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base+1)))
	return (hi << 16) | lo
}

func readMIBCounter64ViaRegBus(a *ASIC, port uint8, wordOff int) uint64 {
	mibOff := int(port)*mibPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	var v uint64
	for i := range 4 {
		v |= uint64(a.ReadReg16(RegMIBCounter0+uint16(i))) << (16 * i)
	}
	return v
}

func TestMIBCountersReadAndReset(t *testing.T) {
	a := NewASIC(ChipIDRTL8370B)
	if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
		t.Fatalf("initial RegMIBCtrl0 = 0x%04X, want 0", got)
	}

	// Build a 60-byte unicast frame (64 bytes on wire with FCS) -> bucket 64,
	// a 100-byte multicast frame (104 bytes on wire) -> bucket 65..127,
	// and a 1500-byte broadcast frame (1504 bytes on wire) -> bucket 1024..max.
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

	// Verify 64-bit ifInOctets wraps cleanly across 32-bit boundaries via MIB_ADDRESS / MIB_COUNTER0..3.
	a.addMIB64(1, mibOffIfInOctets, (1<<32)-uint64(64+104)+7)
	if got := readMIBCounter64ViaRegBus(a, 1, mibOffIfInOctets); got != (1<<32)+7 {
		t.Fatalf("port 1 ifInOctets = 0x%X, want 0x%X", got, uint64(1<<32)+7)
	}
	if got := readMIBCounter64ViaRegBus(a, 1, mibOffEtherStatsOctets); got != 64+104 {
		t.Fatalf("port 1 etherStatsOctets = %d, want 168", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffIfInUcastPkts); got != 1 {
		t.Fatalf("port 1 ifInUcastPkts = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffIfInMulticastPkts); got != 1 {
		t.Fatalf("port 1 ifInMulticastPkts = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffEtherStatsPkts64); got != 1 {
		t.Fatalf("port 1 pkts64 = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffEtherStatsPkts65to127); got != 1 {
		t.Fatalf("port 1 pkts65to127 = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffEtherStatsDropEvents); got != 1 {
		t.Fatalf("port 1 dropEvents = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffDot1dTpPortInDiscards); got != 1 {
		t.Fatalf("port 1 dot1dTpPortInDiscards = %d, want 1", got)
	}
	if got := readMIBCounter64ViaRegBus(a, 1, mibOffIfOutOctets); got != 104 {
		t.Fatalf("port 1 ifOutOctets = %d, want 104", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffIfOutMulticastPkts); got != 1 {
		t.Fatalf("port 1 ifOutMulticastPkts = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffIfOutDiscards); got != 1 {
		t.Fatalf("port 1 ifOutDiscards = %d, want 1", got)
	}

	// Verify port 9 (mapped to RegMIBCtrl0 bit 13+(9-8) = 14) read before reset.
	if got := readMIBCounter32ViaRegBus(a, 9, mibOffIfInBroadcastPkts); got != 1 {
		t.Fatalf("port 9 ifInBroadcastPkts = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 9, mibOffEtherStatsPkts1024toMax); got != 1 {
		t.Fatalf("port 9 pkts1024toMax = %d, want 1", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 9, mibOffIfOutUcastPkts); got != 1 {
		t.Fatalf("port 9 ifOutUcastPkts = %d, want 1", got)
	}

	// Per-port reset for port 1 (bit 2+1 = 3): port 1 clears while port 9 stays intact.
	a.WriteReg16(RegMIBCtrl0, 1<<(2+1))
	if got := a.ReadReg16(RegMIBCtrl0); got != 0 {
		t.Fatalf("RegMIBCtrl0 after port reset = 0x%04X, want 0", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 1, mibOffIfInUcastPkts); got != 0 {
		t.Fatalf("port 1 ifInUcastPkts after reset = %d, want 0", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 9, mibOffIfInBroadcastPkts); got != 1 {
		t.Fatalf("port 9 ifInBroadcastPkts cleared by port 1 reset: %d", got)
	}

	// Per-port reset for port 9 (bit 13+(9-8) = 14).
	a.WriteReg16(RegMIBCtrl0, 1<<(13+1))
	if got := readMIBCounter32ViaRegBus(a, 9, mibOffIfInBroadcastPkts); got != 0 {
		t.Fatalf("port 9 ifInBroadcastPkts after port 9 reset = %d, want 0", got)
	}

	// Global reset (0x0002) clears every port.
	a.CountRX(2, ucast)
	a.CountRX(10, bcast)
	a.WriteReg16(RegMIBCtrl0, MIBCtrl0GlobalResetBit)
	if got := readMIBCounter32ViaRegBus(a, 2, mibOffIfInUcastPkts); got != 0 {
		t.Fatalf("port 2 after global reset = %d, want 0", got)
	}
	if got := readMIBCounter32ViaRegBus(a, 10, mibOffIfInBroadcastPkts); got != 0 {
		t.Fatalf("port 10 after global reset = %d, want 0", got)
	}
}
