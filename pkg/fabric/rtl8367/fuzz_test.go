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

	// Independent test-owned expectations (do not reuse rtl8367RegAccess helpers).
	knownRO := map[uint16]bool{
		RegTableAccessStatus: true, RegChipID: true, RegChipVer: true, RegRLDPLoopPortMask: true,
		RegNICRXRDRL: true, RegNICRXRDRH: true, RegNICTXASRL: true, RegNICTXASRH: true,
		RegNICCRXCPRL: true, RegNICCRXCPRH: true, RegNICCTXCPRL: true, RegNICCTXCPRH: true,
		RegNICSTXCURPKTRL: true, RegNICSTXCURPKTRH: true,
		RegGPIOIn0: true, RegGPIOIn1: true, RegGPIOIn2: true, RegGPIOIn3: true,
		RegIndrectAccessStatus: true, RegIndrectAccessReadData: true,
	}
	for r := uint16(RegTableReadData0); r <= RegTableReadData0+9; r++ {
		knownRO[r] = true
	}
	for r := uint16(RegMIBCounter0); r <= RegMIBCounter0+3; r++ {
		knownRO[r] = true
	}
	for r := uint16(RegPort0Status); r < RegPort0Status+mibMaxPorts; r++ {
		knownRO[r] = true
	}
	knownUnmodeled := func(reg uint16) bool {
		switch {
		case reg == RegQoSCtrl || (reg >= RegQoSPriSelBase && reg <= RegQoSPriSelEnd):
			return true
		case reg >= RegStormCtrlBase && reg <= RegStormCtrlEnd:
			return true
		case reg >= RegRateIngressBase && reg <= RegRateIngressEnd && (reg-RegRateIngressBase)%RateIngressStride == 0:
			return true
		case reg >= RegRateEgressBase && reg <= RegRateEgressEnd && (reg-RegRateEgressBase)%RateEgressStride == 0:
			return true
		case reg == RegMirrorCtrl2 || reg == RegSWC0 || reg == 0x1234 || reg == 0x1B00:
			return true
		}
		return false
	}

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
		initialTopo := fab.Topology()
		a := fab.ASIC
		regs := []uint16{
			RegTableAccessCtrl, RegTableAccessAddr, RegTableWriteData0, RegTableWriteData0 + 1, RegTableWriteData0 + 2,
			RegL2FlushCtrl0, RegL2FlushCtrl1, RegL2FlushCtrl2, RegL2FlushCtrl3,
			RegMIBAddress, RegMIBCtrl0, RegIntrCtrl, RegIntrStatus, RegPortLinkDownInd, RegPortLinkUpInd,
			RegIndrectAccessCtrl, RegIndrectAccessAddr,
			RegDW8051Rdy, 0x09DA, 0x0302, 0x0900, 0x1410, 0x000F, 0x038C, 0x1200, 0x1234, 0x1B00,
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
			beforeRaw := a.Regs[reg]
			var beforeRead uint16
			if isWrite && knownRO[reg] {
				beforeRead = a.ReadReg16(reg)
			}
			beforeHits := tracker.TotalHits()
			beforeEnabling := tracker.EnablingLen()
			if isWrite {
				a.WriteReg16(reg, val)
				if knownRO[reg] && (a.Regs[reg] != beforeRaw || a.ReadReg16(reg) != beforeRead) {
					t.Fatalf("RO reg 0x%04X mutated: raw 0x%X->0x%X read 0x%X->0x%X",
						reg, beforeRaw, a.Regs[reg], beforeRead, a.ReadReg16(reg))
				}
			} else {
				_ = a.ReadReg16(reg)
				if tracker.EnablingLen() != beforeEnabling {
					t.Fatalf("read of reg 0x%04X tripped EnablingLen", reg)
				}
			}
			if knownUnmodeled(reg) && tracker.TotalHits() <= beforeHits {
				t.Fatalf("unmodeled reg 0x%04X (write=%v) not reported", reg, isWrite)
			}
			if fab.Topology() != initialTopo {
				t.Fatalf("Topology mutated from %+v to %+v after reg 0x%04X", initialTopo, fab.Topology(), reg)
			}
			if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
				t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
			}
		}
	})
}
