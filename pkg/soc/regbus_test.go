package soc

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

type fakeBackend32 struct {
	regs map[uint16]uint32
	sds  map[uint16]uint16
	smi  map[uint32]uint16
}

func (b *fakeBackend32) ReadReg(reg uint16) uint32         { return b.regs[reg] }
func (b *fakeBackend32) WriteReg(reg uint16, val uint32)   { b.regs[reg] = val }
func (b *fakeBackend32) ReadSDS(page, reg byte) uint16     { return b.sds[uint16(page)<<8|uint16(reg)] }
func (b *fakeBackend32) WriteSDS(page, reg byte, v uint16) { b.sds[uint16(page)<<8|uint16(reg)] = v }
func (b *fakeBackend32) ReadSMI(phy, dev uint8, reg uint16) uint16 {
	return b.smi[uint32(phy)<<24|uint32(dev)<<16|uint32(reg)]
}
func (b *fakeBackend32) WriteSMI(phyMask uint16, dev uint8, reg, v uint16) {
	for p := range uint8(16) {
		if phyMask>>p&1 != 0 {
			b.smi[uint32(p)<<24|uint32(dev)<<16|uint32(reg)] = v
		}
	}
}

type fakeBackend16 struct {
	regs map[uint16]uint16
}

func (b *fakeBackend16) ReadReg16(reg uint16) uint16       { return b.regs[reg] }
func (b *fakeBackend16) WriteReg16(reg uint16, val uint16) { b.regs[reg] = val }

func TestAttachRegBus32(t *testing.T) {
	b := &fakeBackend32{
		regs: map[uint16]uint32{0x1234: 0xAABBCCDD},
		sds:  make(map[uint16]uint16),
		smi:  make(map[uint32]uint16),
	}
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachRegBus32(cpu, b)

	// 32-bit ReadReg
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x12)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0x34)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadReg)
	if cpu.RawSFR(SFR_EXEC_GO) != 0 || cpu.ReadDirect(SFR_EXEC_STATUS) != 0 {
		t.Fatal("EXEC_GO or EXEC_STATUS non-zero after ReadReg")
	}
	got32 := uint32(cpu.RawSFR(SFR_DATA_24))<<24 | uint32(cpu.RawSFR(SFR_DATA_16))<<16 |
		uint32(cpu.RawSFR(SFR_DATA_8))<<8 | uint32(cpu.RawSFR(SFR_DATA_0))
	if got32 != 0xAABBCCDD {
		t.Fatalf("ReadReg(0x1234) = 0x%08X, want 0xAABBCCDD", got32)
	}

	// 32-bit WriteReg
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x56)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0x78)
	cpu.SetRawSFR(SFR_DATA_24, 0x11)
	cpu.SetRawSFR(SFR_DATA_16, 0x22)
	cpu.SetRawSFR(SFR_DATA_8, 0x33)
	cpu.SetRawSFR(SFR_DATA_0, 0x44)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteReg)
	if b.regs[0x5678] != 0x11223344 {
		t.Fatalf("WriteReg(0x5678) = 0x%08X, want 0x11223344", b.regs[0x5678])
	}

	// SDS write/read leaves 0xA4:0xA5 untouched.
	cpu.SetRawSFR(SFR_DATA_24, 0xDE)
	cpu.SetRawSFR(SFR_DATA_16, 0xAD)
	cpu.SetRawSFR(SFR_SDS_PAGE, 0x05)
	cpu.SetRawSFR(SFR_SDS_REG, 0x12)
	cpu.SetRawSFR(SFR_DATA_8, 0xCA)
	cpu.SetRawSFR(SFR_DATA_0, 0xFE)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteSDS)
	cpu.SetRawSFR(SFR_DATA_8, 0x00)
	cpu.SetRawSFR(SFR_DATA_0, 0x00)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadSDS)
	if got := uint16(cpu.RawSFR(SFR_DATA_8))<<8 | uint16(cpu.RawSFR(SFR_DATA_0)); got != 0xCAFE {
		t.Fatalf("ReadSDS = 0x%04X, want 0xCAFE", got)
	}
	if cpu.RawSFR(SFR_DATA_24) != 0xDE || cpu.RawSFR(SFR_DATA_16) != 0xAD {
		t.Fatal("ReadSDS clobbered 0xA4:0xA5")
	}

	// SMI write with port 8 bit in SFR_SMI_DEV bit 0 and read via DATA_16 & 0x1F.
	cpu.SetRawSFR(SFR_SMI_DEV, 31<<3|1) // MMD 31, port 8 bit set
	cpu.SetRawSFR(SFR_SMI_PHYMASK, 0x00)
	cpu.SetRawSFR(SFR_SMI_REG_H, 0xA6)
	cpu.SetRawSFR(SFR_SMI_REG_L, 0x10)
	cpu.SetRawSFR(SFR_DATA_8, 0x28)
	cpu.SetRawSFR(SFR_DATA_0, 0x58)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteSMI)

	cpu.SetRawSFR(SFR_DATA_24, 0x77)
	cpu.SetRawSFR(SFR_DATA_16, 8) // PHY 8
	cpu.SetRawSFR(SFR_DATA_8, 0)
	cpu.SetRawSFR(SFR_DATA_0, 0)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadSMI)
	if got := uint16(cpu.RawSFR(SFR_DATA_8))<<8 | uint16(cpu.RawSFR(SFR_DATA_0)); got != 0x2858 {
		t.Fatalf("ReadSMI(phy 8) = 0x%04X, want 0x2858", got)
	}
	if cpu.RawSFR(SFR_DATA_24) != 0x77 || cpu.RawSFR(SFR_DATA_16) != 8 {
		t.Fatal("ReadSMI clobbered 0xA4:0xA5")
	}
}

func TestAttachSplitRegBus16(t *testing.T) {
	b := &fakeBackend16{
		regs: map[uint16]uint16{0x1300: 0x6367},
	}
	var code [32]byte
	// SETB 0xA0 sets SFR_EXEC_GO bit 0 -> ReadDirect(0xA0) | 0x01 writes ExecReadReg (0x01)!
	copy(code[0:], []byte{
		0x75, SFR_REG_ADDRH, 0x13,
		0x75, SFR_REG_ADDRL, 0x00,
		0xD2, 0xA0, // SETB SFR_EXEC_GO.0 -> ExecReadReg
		0x80, 0xFE,
	})
	cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
	AttachSplitRegBus16(cpu, b)

	// Preload write staging (0xA4:0xA5) and verify ExecReadReg preserves it.
	cpu.SetRawSFR(SFR_REG_WR_H, 0xBE)
	cpu.SetRawSFR(SFR_REG_WR_L, 0xEF)
	cpu.Step() // MOV 0xA2, #0x13
	cpu.Step() // MOV 0xA3, #0x00
	cpu.Step() // SETB 0xA0
	if got := uint16(cpu.RawSFR(SFR_REG_RD_H))<<8 | uint16(cpu.RawSFR(SFR_REG_RD_L)); got != 0x6367 {
		t.Fatalf("SETB ReadReg16(0x1300) = 0x%04X, want 0x6367", got)
	}
	if cpu.RawSFR(SFR_REG_WR_H) != 0xBE || cpu.RawSFR(SFR_REG_WR_L) != 0xEF {
		t.Fatal("ExecReadReg modified write staging 0xA4:0xA5")
	}
	if cpu.RawSFR(SFR_EXEC_GO) != 0 || cpu.ReadDirect(SFR_EXEC_STATUS) != 0 {
		t.Fatal("EXEC_GO or EXEC_STATUS non-zero after SETB ReadReg16")
	}

	// ExecWriteReg reads 0xA4:0xA5 and leaves read staging (0xA6:0xA7) untouched.
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x13)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0xC2)
	cpu.SetRawSFR(SFR_REG_WR_H, 0x02)
	cpu.SetRawSFR(SFR_REG_WR_L, 0x49)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteReg)
	if b.regs[0x13C2] != 0x0249 {
		t.Fatalf("WriteReg16(0x13C2) = 0x%04X, want 0x0249", b.regs[0x13C2])
	}
	if cpu.RawSFR(SFR_REG_RD_H) != 0x63 || cpu.RawSFR(SFR_REG_RD_L) != 0x67 {
		t.Fatal("ExecWriteReg modified read staging 0xA6:0xA7")
	}
}
