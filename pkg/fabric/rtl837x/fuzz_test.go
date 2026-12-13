package rtl837x

import (
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func FuzzSwitchIngressAndCPUTX(f *testing.F) {
	f.Add(byte(0), []byte{0x0F, 0x01, 0x15, 0x03}, []byte{
		0, 1, 20, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x02, 0, 0, 0, 0, 1, 0x08, 0x00, 0x45, 0, 0, 28,
		1, 0, 20, 0x01, 0x80, 0xC2, 0, 0, 0, 0x02, 0, 0, 0, 0, 2, 0x00, 0x26,
		2, 0, 0, 0, 0,
	})
	f.Add(byte(1), []byte{0xFF, 0x03, 0x2A, 0x0C}, []byte{
		0, 2, 34, 0x01, 0x00, 0x5E, 0, 0, 0x16, 0x02, 0, 0, 0, 0, 3, 0x08, 0x00,
		0x45, 0, 0, 28, 0, 0, 0, 0, 1, 2, 0, 0, 10, 0, 0, 1, 224, 0, 0, 0x16, 0x16, 0, 0, 0,
	})

	f.Fuzz(func(t *testing.T, chipSel byte, cfg []byte, ops []byte) {
		if len(cfg) > 64 || len(ops) > 1024 {
			return
		}
		chipID := uint32(chip8373)
		if chipSel&1 != 0 {
			chipID = chip8372
		}
		fab, err := New(fabric.Config{
			ChipID:      chipID,
			SwitchMAC:   [6]byte{0x02, 0x50, 0x45, 0, 0, 0x99},
			Unsupported: soc.NewUnsupportedTracker(nil),
		}, fabric.Callbacks{})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		a, sw := fab.ASIC, fab.Switch
		programVendorRegs(a)
		for p := range uint8(CPUPort) {
			attached := len(cfg) == 0 || (cfg[int(p)%len(cfg)]&(1<<(p&7))) != 0
			a.SetPortAttached(p, attached)
		}
		if len(cfg) >= 4 {
			a.WriteReg(RegTrkMbrCtrl, uint32(cfg[0]&0x1F))
			a.WriteReg(RegIGMPPortCtrl, uint32(cfg[1]&0x3F))
			a.WriteReg(RegMSTPState, uint32(cfg[2])|0x0000FFFF)
			a.WriteReg(RegL2Ctrl, uint32(cfg[3]))
		}

		for i := 0; i+6 <= len(ops); {
			op := ops[i] & 3
			switch op {
			case 0: // Ingress
				port := ops[i+1] % (numChipPorts + 1)
				flen := int(ops[i+2]) % 160
				if i+3+flen > len(ops) {
					flen = len(ops) - (i + 3)
				}
				frame := ops[i+3 : i+3+flen]
				i += 3 + flen
				out := sw.Ingress(port, frame)
				for _, e := range out {
					if e.Port >= numChipPorts || len(e.Frame) < 14 {
						t.Fatalf("invalid Ingress egress %+v", e)
					}
				}
			case 1: // CPUTX
				allow := ops[i+1]&1 != 0
				hasTag := ops[i+1]&2 != 0
				flags := uint16(ops[i+2])
				mask := binary.BigEndian.Uint16(ops[i+3 : i+5])
				flen := int(ops[i+5]) % 160
				if i+6+flen > len(ops) {
					flen = len(ops) - (i + 6)
				}
				frame := ops[i+6 : i+6+flen]
				i += 6 + flen
				out := sw.CPUTX(frame, CPUTag{Allow: allow, Flags: flags, PortMask: mask}, hasTag)
				for _, e := range out {
					if e.Port >= numChipPorts || len(e.Frame) < 14 {
						t.Fatalf("invalid CPUTX egress %+v", e)
					}
				}
			case 2: // SecondTick
				i += 6
				out := fab.SecondTick()
				for _, e := range out {
					if e.Port >= numChipPorts || len(e.Frame) < 14 {
						t.Fatalf("invalid SecondTick egress %+v", e)
					}
				}
			default: // Tweak forwarding reg
				regIdx := int(ops[i+1])
				val := binary.LittleEndian.Uint32(ops[i+2 : i+6])
				i += 6
				regs := []uint16{RegVLANCtrl, RegVLANPortAFT, RegMSTPState, RegTrkMbrCtrl, RegL2FlushCtrl, RegRLDPCtrl}
				a.WriteReg(regs[regIdx%len(regs)], val)
			}
			if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
				t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
			}
		}
	})
}

func FuzzASICRegAndTableRW(f *testing.F) {
	f.Add(byte(0), []byte{
		0, 0x04, 0x00, 0x00, 0x01, 0x01,
		1, 0x03, 0x00, 0x01, 0x00, 0x0F,
		2, 0x07, 0x00, 0x02, 0x00, 0x01,
		3, 0x3A, 0x00, 0x00, 0x00, 0x24,
	})

	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 1024 {
			return
		}
		chipID := uint32(chip8373)
		if chipSel&1 != 0 {
			chipID = chip8372
		}
		fab, err := New(fabric.Config{
			ChipID:      chipID,
			Unsupported: soc.NewUnsupportedTracker(nil),
		}, fabric.Callbacks{})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		a := fab.ASIC
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		a.AttachSFRs(cpu)
		regs := []uint16{
			RegTblCtrl, RegTblDataInA, RegTblDataInB, RegTblDataInC,
			RegL2FlushCtrl, RegStatGet, RegStatReset, RegStatPortReset,
			RegI2CCtrl, RegI2CRegAddr, RegI2CData, RegRLDPCtrl,
			RegACLActCtrl, RegACLActCtrl + 4*3, RegACLActCtrl + 4*aclRuleLACP,
			RegVLANPortPVID, RegMSTPState,
			RegIntrLinkSts, RegIntrLinkMask, RegIntrGlbCtrl, RegIntrMiscCtrl,
			RegClkCtrl, RegReset,
		}
		for i := 0; i+6 <= len(ops); i += 6 {
			isWrite := ops[i]&1 != 0
			var reg uint16
			if ops[i]&2 != 0 {
				reg = binary.LittleEndian.Uint16(ops[i+1 : i+3])
			} else {
				reg = regs[int(ops[i+1])%len(regs)]
			}
			val := binary.LittleEndian.Uint32(ops[i+2 : i+6])
			if isWrite {
				a.WriteReg(reg, val)
			} else {
				_ = a.ReadReg(reg)
			}
			if ops[i]&4 != 0 {
				cpu.SetRawSFR(mcs51.SFR_TCON, ops[i+2]&0x01)
			}
			a.PumpEX0IRQ(cpu)
			if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
				t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
			}
			if a.CyclesPerSecond() == 0 {
				t.Fatal("CyclesPerSecond() == 0")
			}
		}
	})
}
