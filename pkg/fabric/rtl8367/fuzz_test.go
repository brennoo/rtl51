package rtl8367

import (
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func FuzzSwitchIngressAndCPUTX(f *testing.F) {
	f.Add(byte(0), []byte{0x0F, 0x01, 0xFF, 0x03}, []byte{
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
		chipID := ChipIDRTL8370B
		if chipSel&1 != 0 {
			chipID = ChipIDRTL8367C
		}
		fab := New(fabric.Config{
			ChipID:      uint32(chipID),
			SwitchMAC:   [6]byte{0x02, 0x50, 0x45, 0, 0, 0x99},
			Unsupported: soc.NewUnsupportedTracker(nil),
		}, fabric.Callbacks{})
		a, sw := fab.ASIC, fab.Switch
		for p := range uint8(maxFrontPorts) {
			attached := len(cfg) == 0 || (cfg[int(p)%len(cfg)]&(1<<(p&7))) != 0
			a.SetPortAttached(p, attached)
		}
		if len(cfg) >= 4 {
			a.SetTrunkMembers(0, uint16(cfg[0]&0x0F))
			a.WriteReg16(RegMSTI0Ctrl0, uint16(cfg[1])|0xFFF0)
			a.WriteReg16(RegUnknUCFloodMask, uint16(cfg[2])|0x07FF)
			a.WriteReg16(RegVLANCtrl, uint16(cfg[3]&1))
		}

		for i := 0; i+6 <= len(ops); {
			op := ops[i] & 3
			switch op {
			case 0: // Ingress
				port := ops[i+1] % mibMaxPorts
				flen := int(ops[i+2]) % 160
				if i+3+flen > len(ops) {
					flen = len(ops) - (i + 3)
				}
				frame := ops[i+3 : i+3+flen]
				i += 3 + flen
				out := sw.Ingress(port, frame)
				for _, e := range out {
					if e.Port >= mibMaxPorts || len(e.Frame) < 14 {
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
				out := sw.CPUTX(frame, soc.CPUTag{Allow: allow, Flags: flags, PortMask: mask}, hasTag)
				for _, e := range out {
					if e.Port >= mibMaxPorts || len(e.Frame) < 14 {
						t.Fatalf("invalid CPUTX egress %+v", e)
					}
				}
			case 2: // SecondTick
				i += 6
				out := fab.SecondTick()
				for _, e := range out {
					if e.Port >= mibMaxPorts || len(e.Frame) < 14 {
						t.Fatalf("invalid SecondTick egress %+v", e)
					}
				}
			default: // Tweak forwarding reg
				regIdx := int(ops[i+1])
				val := binary.LittleEndian.Uint16(ops[i+2 : i+4])
				i += 6
				regs := []uint16{RegVLANCtrl, RegVLANAcceptFrameType0, RegMSTI0Ctrl0, RegPortTrunkGroupMask, RegL2FlushCtrl2, RegRLDPCtrl0}
				a.WriteReg16(regs[regIdx%len(regs)], val)
			}
			if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
				t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
			}
		}
	})
}

func FuzzASICRegAndTableRW(f *testing.F) {
	f.Add(byte(0), []byte{
		0, 0x01, 0x0B, 0x00,
		1, 0x00, 0x01, 0x09,
		2, 0x05, 0x10, 0x00,
		3, 0x06, 0x00, 0x44,
	})

	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 1024 {
			return
		}
		chipID := ChipIDRTL8370B
		if chipSel&1 != 0 {
			chipID = ChipIDRTL8367C
		}
		tracker := soc.NewUnsupportedTracker(nil)
		fab := New(fabric.Config{
			ChipID:      uint32(chipID),
			Unsupported: tracker,
		}, fabric.Callbacks{})
		a := fab.ASIC
		regs := []uint16{
			RegTableAccessCtrl, RegTableAccessAddr, RegTableWriteData0, RegTableWriteData0 + 1, RegTableWriteData0 + 2,
			RegL2FlushCtrl0, RegL2FlushCtrl1, RegL2FlushCtrl2, RegL2FlushCtrl3,
			RegMIBAddress, RegMIBCtrl0, RegIntrCtrl, RegIntrStatus, RegPortLinkDownInd, RegPortLinkUpInd,
			RegIndrectAccessCtrl, RegIndrectAccessAddr,
			RegDW8051Rdy, 0x09DA, 0x0302, 0x0900, 0x1410, 0x000F, 0x038C,
			RegChipID, RegChipVer, RegPort0Status, RegRLDPLoopPortMask, RegTableAccessStatus, RegMIBCounter0, RegGPIOIn0,
		}
		for i := 0; i+4 <= len(ops); i += 4 {
			isWrite := ops[i]&1 != 0
			var reg uint16
			if ops[i]&2 != 0 {
				reg = binary.LittleEndian.Uint16(ops[i+1 : i+3])
			} else {
				reg = regs[int(ops[i+1])%len(regs)]
			}
			val := binary.LittleEndian.Uint16(ops[i+2 : i+4])
			ro := isRegReadOnly(reg)
			unmodeled := !isRegModeled(reg)
			beforeRaw := a.Regs[reg]
			beforeHits := tracker.TotalHits()
			if isWrite {
				a.WriteReg16(reg, val)
				if ro && a.Regs[reg] != beforeRaw {
					t.Fatalf("RO reg 0x%04X mutated from 0x%X to 0x%X", reg, beforeRaw, a.Regs[reg])
				}
			} else {
				_ = a.ReadReg16(reg)
			}
			if unmodeled && tracker.TotalHits() <= beforeHits {
				t.Fatalf("unmodeled reg 0x%04X (write=%v) not reported", reg, isWrite)
			}
			if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
				t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
			}
		}
	})
}
