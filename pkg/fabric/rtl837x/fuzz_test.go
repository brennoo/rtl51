package rtl837x

import (
	"encoding/binary"
	"io"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func newFuzzFabric(t *testing.T, chipSel byte, switchMAC [6]byte, tracer *soc.Tracer) *Fabric {
	t.Helper()
	chipID := uint32(chip8373)
	if chipSel&1 != 0 {
		chipID = chip8372
	}
	fab := New(fabric.Config{
		ChipID:      chipID,
		SwitchMAC:   switchMAC,
		Tracer:      tracer,
		Unsupported: soc.NewUnsupportedTracker(nil),
	}, fabric.Callbacks{})
	return fab
}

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
		fab := newFuzzFabric(t, chipSel, [6]byte{0x02, 0x50, 0x45, 0, 0, 0x99}, nil)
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
				out := sw.CPUTX(frame, soc.CPUTag{Allow: allow, Flags: flags, PortMask: mask}, hasTag)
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
				regs := []uint16{RegVLANCtrl, RegVLANPortAFT, RegMSTPState, RegMSTPState + 4*3, RegTrkMbrCtrl, RegL2FlushCtrl, RegRLDPCtrl, RegRLDPTXPortMask, RegVLANPortEgrTag}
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

	// Independent test-owned expectations (do not reuse rtl837xRegAccess helpers).
	knownRO := map[uint16]bool{
		RegModelNameInfo: true, RegChipUUID: true, RegChipLotNo: true,
		RegGPIOIn0: true, RegGPIOIn1: true, RegTMResult: true,
		RegSDSIndacsRD: true, RegStatVHigh: true, RegStatVLow: true,
		RegRandNum0: true, RegRandNum1: true, RegRLDPLoopedState: true,
		RegL2LearnCnt: true, RegL2DataOutA: true, RegL2DataOutB: true, RegL2DataOutC: true,
		RegLinksSts: true, RegLinks: true, RegLinks89: true, RegLinksDuplex: true,
		RegLinksPause: true, RegLinksRXPause: true,
		RegNICRXBuffData: true, RegCPURXCurrPkt: true, RegNICTXBuffAvail: true,
		RegNICTXCurrPkt: true, RegCPUTXCurrPkt: true, RegBondInfo: true,
	}
	for p := range uint16(CPUPort + 1) {
		knownRO[RegL2PortLearnCnt+4*p] = true
	}
	knownUnmodeled := func(reg uint16) bool {
		if reg >= RegACLActCtrl && reg <= RegACLActCtrl+4*63 && (reg-RegACLActCtrl)%4 == 0 {
			rule := (reg - RegACLActCtrl) / 4
			return rule != aclRuleLACP && rule != aclRuleBPDU
		}
		switch reg {
		case 0x0040, 0x4321, 0x6520, 0x7124:
			return true
		}
		return false
	}

	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 1024 {
			return
		}
		tracker := soc.NewUnsupportedTracker(nil)
		fab := New(fabric.Config{ChipID: chip8373, Unsupported: tracker}, fabric.Callbacks{})
		if chipSel&1 != 0 {
			fab = New(fabric.Config{ChipID: chip8372, Unsupported: tracker}, fabric.Callbacks{})
		}
		initialTopo := fab.Topology()
		a := fab.ASIC
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		a.AttachSFRs(cpu)
		regs := []uint16{
			RegTblCtrl, RegTblDataInA, RegTblDataInB, RegTblDataInC,
			RegL2FlushCtrl, RegStatGet, RegStatReset, RegStatPortReset,
			RegI2CCtrl, RegI2CRegAddr, RegI2CData, RegRLDPCtrl,
			RegACLActCtrl, RegACLActCtrl + 4*3, RegACLActCtrl + 4*aclRuleLACP, RegACLActCtrl + 4*aclRuleBPDU,
			RegVLANPortPVID, RegMSTPState, RegMSTPState + 4*3,
			RegRLDPTXPortMask, RegVLANPortEgrTag,
			RegIntrLinkSts, RegIntrLinkMask, RegIntrGlbCtrl, RegIntrMiscCtrl,
			RegClkCtrl, RegReset,
			RegModelNameInfo, RegChipUUID, RegChipLotNo, RegL2LearnCnt,
			RegL2PortLearnCnt + 4*3, RegLinksSts, RegRLDPLoopedState, RegBondInfo,
			0x0040, 0x4321, 0x6520, 0x7124,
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
			beforeRaw := a.Regs[reg]
			var beforeRead uint32
			if isWrite && knownRO[reg] {
				beforeRead = a.ReadReg(reg)
			}
			beforeHits := tracker.TotalHits()
			beforeEnabling := tracker.EnablingLen()
			if isWrite {
				a.WriteReg(reg, val)
				if knownRO[reg] && (a.Regs[reg] != beforeRaw || a.ReadReg(reg) != beforeRead) {
					t.Fatalf("RO reg 0x%04X mutated: raw 0x%X->0x%X read 0x%X->0x%X",
						reg, beforeRaw, a.Regs[reg], beforeRead, a.ReadReg(reg))
				}
			} else {
				_ = a.ReadReg(reg)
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

func FuzzClockAndEX0State(f *testing.F) {
	// Seed 1: Exercise all four RegClkCtrl (0x6040[5:4]) clock dividers.
	f.Add(byte(0), []byte{
		0, 0x01, 0x11, 0x00,
		0, 0x11, 0x11, 0x00,
		0, 0x21, 0x11, 0x00,
		0, 0x31, 0x11, 0x00,
	})
	// Seed 2: Level-triggered (IT0=0) EX0 gating, W1C, and Reset.
	f.Add(byte(1), []byte{
		2, 0, 0x42, 0x00,
		2, 1, 0xFF, 0x03,
		1, 2, 0x01, 0x00,
		2, 0, 0x00, 0x00,
		2, 0, 0x42, 0x00,
		2, 2, 0x04, 0x00,
		4, 0, 0x00, 0x00,
	})
	// Seed 3: Edge-triggered (IT0=1) EX0 transitions + W1C clearing.
	f.Add(byte(0), []byte{
		3, 0x01, 0x00, 0x00,
		2, 0, 0x42, 0x00,
		2, 1, 0xFF, 0x03,
		1, 1, 0x01, 0x00,
		3, 0x01, 0x00, 0x00,
		2, 2, 0x02, 0x00,
		1, 1, 0x00, 0x00,
	})

	intrRegs := [...]uint16{RegIntrGlbCtrl, RegIntrLinkMask, RegIntrLinkSts, RegIntrMiscCtrl}

	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 512 {
			return
		}
		tracer := soc.NewTracer(io.Discard, soc.TraceReg|soc.TraceIRQ, soc.TraceText)
		fab := newFuzzFabric(t, chipSel, [6]byte{}, tracer)
		a := fab.ASIC
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		a.AttachSFRs(cpu)

		for i := 0; i+4 <= len(ops); i += 4 {
			switch ops[i] % 5 {
			case 0:
				val := uint32(ops[i+1]) | (uint32(ops[i+2]) << 8)
				a.WriteReg(RegClkCtrl, val)
				wantCPS := SystemClockHzFromClkCtrl(a.ReadReg(RegClkCtrl)) / clocksPerCycle
				if got := a.CyclesPerSecond(); got == 0 || got != wantCPS {
					t.Fatalf("CyclesPerSecond() = %d, want %d (clk=0x%08X)", got, wantCPS, a.ReadReg(RegClkCtrl))
				}
			case 1:
				a.SetPortAttached(ops[i+1]%numChipPorts, ops[i+2]&1 != 0)
				a.PumpEX0IRQ(cpu)
			case 2:
				reg := intrRegs[int(ops[i+1])%len(intrRegs)]
				val := uint32(ops[i+2]) | (uint32(ops[i+3]) << 8)
				a.WriteReg(reg, val)
				a.PumpEX0IRQ(cpu)
			case 3:
				cpu.SetRawSFR(mcs51.SFR_TCON, ops[i+1]&0x03)
				a.PumpEX0IRQ(cpu)
			case 4:
				a.Reset()
				a.PumpEX0IRQ(cpu)
				if got := a.CyclesPerSecond(); got != CyclesPerSecond {
					t.Fatalf("after Reset CyclesPerSecond() = %d, want %d", got, CyclesPerSecond)
				}
				if got := a.ReadReg(RegIntrLinkSts); got != 0 {
					t.Fatalf("after Reset RegIntrLinkSts = 0x%03X, want 0", got)
				}
				if a.EX0Pending() {
					t.Fatal("after Reset EX0Pending() = true, want false")
				}
			}

			wantPending := (a.ReadReg(RegIntrGlbCtrl)&IntrGlbLinkBit) != 0 &&
				(a.ReadReg(RegIntrLinkSts)&a.ReadReg(RegIntrLinkMask)&0x03FF) != 0
			if got := a.EX0Pending(); got != wantPending {
				t.Fatalf("EX0Pending() = %v, want %v (5F84=0x%X 5F30=0x%X 5F34=0x%X)",
					got, wantPending, a.ReadReg(RegIntrGlbCtrl), a.ReadReg(RegIntrLinkSts), a.ReadReg(RegIntrLinkMask))
			}
			tcon := cpu.ReadDirect(mcs51.SFR_TCON)
			if (tcon & 0x01) == 0 {
				ie0 := (tcon & 0x02) != 0
				if ie0 != wantPending {
					t.Fatalf("level mode IE0 = %v, want %v (TCON=0x%02X)", ie0, wantPending, tcon)
				}
			}
		}
	})
}
