package rtl837x

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
)

func linkUp(s *SoC, p uint8) bool { return s.ASIC.Regs[RegLinksSts]>>p&1 != 0 }

func TestFrontPortsStartWithLinkDown(t *testing.T) {
	s := newLoopSoC(t)
	for p := range uint8(CPUPort) {
		if linkUp(s, p) || s.ASIC.Regs[RegLinksSts]>>(16+p)&1 != 0 || s.ASIC.Regs[RegLinksDuplex]>>p&1 != 0 {
			t.Errorf("port %d has link before anything is attached (LinksSts=0x%08X)", p, s.ASIC.Regs[RegLinksSts])
		}
	}
	if s.ASIC.Regs[RegLinks] != 0 || s.ASIC.Regs[RegLinks89]&0x0F != 0 {
		t.Errorf("speed nibbles set on unattached ports: RegLinks=0x%08X RegLinks89=0x%08X", s.ASIC.Regs[RegLinks], s.ASIC.Regs[RegLinks89])
	}
	if !linkUp(s, CPUPort) || s.ASIC.Regs[RegLinks89]>>4&0x0F != 0x6 {
		t.Errorf("CPU port must stay up at 10G: LinksSts=0x%08X RegLinks89=0x%08X", s.ASIC.Regs[RegLinksSts], s.ASIC.Regs[RegLinks89])
	}
	s.Attach(3)
	if !linkUp(s, 3) || linkUp(s, 2) {
		t.Errorf("Attach(3): LinksSts=0x%08X, want only port 3 and the CPU up", s.ASIC.Regs[RegLinksSts])
	}
}

func TestLinkNeverComesUpOnPortsTheChipLacks(t *testing.T) {
	raw := make([]byte, 0x80000)
	raw[1] = 0x40
	s, err := NewSoC(raw, firmware.ImageInfo{Kind: firmware.ImageKindFullUnmanaged, ExpectedChipID: 0x83720000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(0) // RTL8372 has chip ports 3..8 only
	s.Attach(4)
	if linkUp(s, 0) || !linkUp(s, 4) {
		t.Fatalf("RTL8372 LinksSts = 0x%08X, want port 4 up and port 0 down", s.ASIC.Regs[RegLinksSts])
	}
}

// A chip software reset (RST_GLB_CTRL_0 bit 0, SW_CHIP_RST) restarts the CPU and returns the switch
// core and NIC to their power-on state; cabling is physical and survives it.
func TestChipResetRestoresPowerOnState(t *testing.T) {
	s := newLoopSoC(t)
	s.Attach(2)
	s.StepBatch(10)

	a := s.ASIC
	a.VLANTable[7] = 0x1234
	a.putL2(5, EncodeL2Unicast([6]byte{2, 0, 0, 0, 0, 1}, 1, 2, false, 7))
	a.Regs[RegMSTPState] = 0xFFFFF
	a.Regs[RegRLDPCtrl] = 1
	a.PSERegs[0x14] = 0x00
	a.SDSRegs[0x12345] = 0xBEEF
	s.Flash.StatusReg = 0x02
	s.NIC.InjectRXFrame(make([]byte, 60), 2)
	s.CPU.IRAM[0x30] = 0xAA
	chipInfo := a.Regs[RegModelNameInfo]

	a.WriteReg(RegReset, 1)

	if a.VLANTable[7] != 0 || a.isL2EntryValid(5) || a.Regs[RegL2LearnCnt] != 0 {
		t.Errorf("tables survived the reset: VLAN[7]=0x%X L2[5] valid=%v learnCnt=%d", a.VLANTable[7], a.isL2EntryValid(5), a.Regs[RegL2LearnCnt])
	}
	if a.Regs[RegMSTPState] != 0 || a.Regs[RegRLDPCtrl] != 0 {
		t.Errorf("registers survived the reset: MSTP=0x%X RLDP=0x%X", a.Regs[RegMSTPState], a.Regs[RegRLDPCtrl])
	}
	if a.PSERegs[0x14] != 0x0F || a.SDSRegs[0x12345] != 0 {
		t.Errorf("PSE/SerDes state survived the reset: PSE[0x14]=0x%02X SDS=0x%04X", a.PSERegs[0x14], a.SDSRegs[0x12345])
	}
	if a.Regs[RegModelNameInfo] != chipInfo || a.Regs[RegChipInfo] != 0x20006818 {
		t.Errorf("identity registers lost: model=0x%08X chip=0x%08X", a.Regs[RegModelNameInfo], a.Regs[RegChipInfo])
	}
	if s.Flash.StatusReg != 0 {
		t.Errorf("flash status = 0x%02X, want 0 (WEL cleared)", s.Flash.StatusReg)
	}
	if v, _ := s.NIC.HandleASICRead(RegNICRXBuffData); v != 0 {
		t.Errorf("NIC still holds a %d-byte RX frame after the reset", v)
	}
	if s.CPU.PC != 0 || s.CPU.IRAM[0x30] != 0 {
		t.Errorf("CPU not reset: PC=0x%04X IRAM[0x30]=0x%02X", s.CPU.PC, s.CPU.IRAM[0x30])
	}
	if !linkUp(s, 2) || linkUp(s, 3) || !linkUp(s, CPUPort) {
		t.Errorf("LinksSts after reset = 0x%08X, want the attached port 2 and the CPU up", a.Regs[RegLinksSts])
	}
	if a.OnReset == nil || a.OnRegRead == nil || a.OnRegWrite == nil {
		t.Error("ASIC hooks lost in the reset")
	}
}

func TestCPUOnlyResetKeepsSwitchState(t *testing.T) {
	s := newLoopSoC(t)
	s.StepBatch(10)
	s.ASIC.VLANTable[7] = 0x1234
	s.CPU.IRAM[0x30] = 0xAA
	s.ASIC.WriteReg(RegReset, 1<<4) // DW8051_RST
	if s.CPU.PC != 0 || s.CPU.IRAM[0x30] != 0 {
		t.Errorf("CPU not reset by DW8051_RST: PC=0x%04X", s.CPU.PC)
	}
	if s.ASIC.VLANTable[7] != 0x1234 {
		t.Error("DW8051_RST cleared the VLAN table")
	}
}

func TestNICResetDropsQueuedFrames(t *testing.T) {
	s := newLoopSoC(t)
	s.NIC.InjectRXFrame(make([]byte, 60), 2)
	s.ASIC.WriteReg(RegReset, 1<<2) // SW_NIC_RST
	if v, _ := s.NIC.HandleASICRead(RegNICRXBuffData); v != 0 {
		t.Errorf("NIC still holds a %d-byte RX frame after SW_NIC_RST", v)
	}
	if s.ASIC.Regs[RegReset] != 0 {
		t.Errorf("RegReset = 0x%X, want self-cleared", s.ASIC.Regs[RegReset])
	}
}
