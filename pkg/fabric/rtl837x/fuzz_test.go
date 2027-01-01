package rtl837x

import (
	"encoding/binary"
	"io"
	"math/bits"
	"math/rand/v2"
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
				if wantSts := a.ReadReg(RegLinksSts) & uint32(frontPorts); a.ReadReg(RegIntrLinkSts) != wantSts {
					t.Fatalf("after Reset RegIntrLinkSts = 0x%03X, want 0x%03X", a.ReadReg(RegIntrLinkSts), wantSts)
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

func runRTL837xForwardingInvariants(t *testing.T, chipSel byte, ops []byte) {
	t.Helper()
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x00, 0x00, 0x99}
	fab := newFuzzFabric(t, chipSel, swMAC, nil)
	a, sw := fab.ASIC, fab.Switch
	programVendorRegs(a)
	a.WriteReg(RegSMIPortMask, 0xFF)
	chipMask := ChipPortMask(a.chipID)
	frontMask := FrontPortMask(a.chipID)
	for p := range uint8(CPUPort) {
		if frontMask>>p&1 != 0 {
			a.SetPortAttached(p, true)
		}
	}

	var shadowEmitted [numChipPorts]uint64
	var shadowRXErr [numChipPorts]uint64
	var shadowTotalEgress [numChipPorts]uint64
	var shadowConsumed [numChipPorts]uint64
	var shadowTXDrop [numChipPorts]uint64

	clearShadows := func() {
		clear(shadowEmitted[:])
		clear(shadowRXErr[:])
		clear(shadowTotalEgress[:])
		clear(shadowConsumed[:])
		clear(shadowTXDrop[:])
	}

	checkAllMIB := func() {
		for p := range uint8(numChipPorts) {
			m := &a.MIB[p]
			inSum := m[MIBIfInUcastPkts] + m[MIBIfInMulticastPkts] + m[MIBIfInBroadcastPkts]
			if m[MIBRxGoodCnt] != inSum {
				t.Fatalf("port %d MIBRxGoodCnt=%d != inSum=%d", p, m[MIBRxGoodCnt], inSum)
			}
			inDisc := uint64(uint32(m[MIBOutDiscards]))
			if m[MIBRxGoodCnt] != shadowEmitted[p]+a.Consumed[p]+inDisc {
				t.Fatalf("port %d ingress conservation failed: rx=%d != emitted=%d + consumed=%d + inDisc=%d",
					p, m[MIBRxGoodCnt], shadowEmitted[p], a.Consumed[p], inDisc)
			}
			if a.Consumed[p] != shadowConsumed[p] {
				t.Fatalf("port %d Consumed=%d != shadow=%d", p, a.Consumed[p], shadowConsumed[p])
			}
			if m[MIBErrorCnt]>>32 != shadowRXErr[p] {
				t.Fatalf("port %d RxErrorCnt=%d != shadow=%d", p, m[MIBErrorCnt]>>32, shadowRXErr[p])
			}
			outSum := m[MIBIfOutUcastPkts] + m[MIBIfOutMulticastPkts] + m[MIBIfOutBroadcastPkts]
			if m[MIBTxGoodCnt] != outSum {
				t.Fatalf("port %d MIBTxGoodCnt=%d != outSum=%d", p, m[MIBTxGoodCnt], outSum)
			}
			outDisc := m[MIBOutDiscards] >> 32
			if m[MIBTxGoodCnt]+outDisc != shadowTotalEgress[p] {
				t.Fatalf("port %d egress conservation failed: tx=%d + txDrop=%d != totalEgress=%d",
					p, m[MIBTxGoodCnt], outDisc, shadowTotalEgress[p])
			}
		}
	}

	checkNoOwnMACLearned := func() {
		for i := range a.highestL2Idx + 1 {
			rec := a.L2Table[i]
			if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || (rec[2]>>16)&1 != 0 {
				continue
			}
			mac := [6]byte{byte(rec[1] >> 8), byte(rec[1]), byte(rec[0] >> 24), byte(rec[0] >> 16), byte(rec[0] >> 8), byte(rec[0])}
			if mac == sw.MAC {
				t.Fatalf("switch MAC %x dynamically learned at slot %d", mac, i)
			}
		}
	}

	checkEgressCommon := func(srcPort uint8, out []soc.Egress, allow0 bool, tagMask uint16, isoMask uint16, vid uint16, isTrap bool) {
		var seen uint16
		active := sw.activePorts()
		msti := sw.vlanMSTI(vid)
		srcTrunk := a.trunkOf(srcPort)
		groups := a.lagGroups()
		for _, e := range out {
			if e.Port >= numChipPorts || chipMask>>e.Port&1 == 0 {
				t.Fatalf("invalid egress port %d (chipMask=%#x)", e.Port, chipMask)
			}
			if len(e.Frame) < 60 {
				t.Fatalf("short egress frame len=%d on port %d", len(e.Frame), e.Port)
			}
			if active>>e.Port&1 == 0 {
				t.Fatalf("egress to inactive/link-down port %d (active=%#x)", e.Port, active)
			}
			if seen>>e.Port&1 != 0 {
				t.Fatalf("duplicate egress port %d in %+v", e.Port, out)
			}
			seen |= 1 << e.Port
			if e.Port == srcPort {
				t.Fatalf("hairpin egress on port %d (reason=0x%02X)", srcPort, e.Reason)
			}
			if srcPort < CPUPort && srcTrunk>>e.Port&1 != 0 {
				t.Fatalf("same-trunk egress src=%d dst=%d (trunk=%#x reason=0x%02X)", srcPort, e.Port, srcTrunk, e.Reason)
			}
			if allow0 && (e.Port == CPUPort || tagMask>>e.Port&1 == 0) {
				t.Fatalf("CPUTX ALLOW=0 escaped mask=%#x to port %d", tagMask, e.Port)
			}
			if !allow0 && !isTrap && e.Port < CPUPort {
				if sw.stpState(e.Port, msti) != fabric.STPForwarding {
					t.Fatalf("non-trap egress to non-forwarding port %d on MSTI %d (state=%d)", e.Port, msti, sw.stpState(e.Port, msti))
				}
				if srcPort < CPUPort && isoMask>>e.Port&1 == 0 {
					t.Fatalf("non-trap egress violated isolation src=%d dst=%d (iso=%#x)", srcPort, e.Port, isoMask)
				}
			}
			shadowTotalEgress[e.Port]++
			if (shadowTotalEgress[e.Port]+uint64(e.Port))%11 == 0 {
				a.CountTXDrop(e.Port)
				shadowTXDrop[e.Port]++
			} else {
				a.CountTX(e.Port, e.Frame)
			}
		}
		if !allow0 && !isTrap && len(out) > 1 {
			for g := range trkGroups {
				m := groups[g].Members
				if m == 0 || (srcPort < CPUPort && m>>srcPort&1 != 0) {
					continue
				}
				overlap := false
				for h := range trkGroups {
					if h != g && groups[h].Members&m != 0 {
						overlap = true
						break
					}
				}
				if !overlap && bits.OnesCount16(seen&m) > 1 {
					t.Fatalf("disjoint trunk group %d (%#x) emitted multiple members in %#x", g, m, seen)
				}
			}
		}
	}

	macs := [][6]byte{
		{0x02, 0, 0, 0, 0, 0x01},
		{0x02, 0, 0, 0, 0, 0x02},
		{0x02, 0, 0, 0, 0, 0x03},
		{0x02, 0, 0, 0, 0, 0x04},
		{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00},
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02},
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x03},
		{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03},
		swMAC,
	}
	vids := []uint16{0, 1, 10, 20, 4095}

	buildFrame := func(b []byte) []byte {
		dst := macs[int(b[0])%len(macs)]
		src := macs[int(b[1])%len(macs)]
		tagged := b[2]&1 != 0
		var flen int
		switch b[3] % 5 {
		case 0:
			flen = int(b[4] % 18) // includes runts (<14B and truncated 16B tagged)
		case 1:
			flen = 14 + int(b[4]%46) // short 14..59B
		case 2:
			flen = 60
		case 3:
			flen = 60 + int(b[4]%64)
		default:
			flen = 1510 + int(b[4]%20)
		}
		if flen < 6 {
			return make([]byte, flen)
		}
		raw := make([]byte, max(flen, 14))
		copy(raw[0:6], dst[:])
		if len(raw) >= 12 {
			copy(raw[6:12], src[:])
		}
		if tagged && len(raw) >= 18 {
			binary.BigEndian.PutUint16(raw[12:14], 0x8100)
			binary.BigEndian.PutUint16(raw[14:16], vids[int(b[5])%len(vids)])
			etype := uint16(0x0800)
			if b[2]&2 != 0 {
				etype = 0x8809
			}
			binary.BigEndian.PutUint16(raw[16:18], etype)
			if etype == 0x0800 && len(raw) >= 42 && dst[0] == 0x01 && dst[1] == 0x00 && dst[2] == 0x5E {
				raw[18] = 0x45
				binary.BigEndian.PutUint16(raw[20:22], 28)
				raw[27] = 2
				raw[38] = 0x16
			}
		} else if len(raw) >= 14 {
			etype := uint16(0x0806)
			if b[2]&2 != 0 {
				etype = 0x0800
			}
			binary.BigEndian.PutUint16(raw[12:14], etype)
			if etype == 0x0800 && len(raw) >= 38 && dst[0] == 0x01 && dst[1] == 0x00 && dst[2] == 0x5E {
				raw[14] = 0x45
				binary.BigEndian.PutUint16(raw[16:18], 28)
				raw[23] = 2
				raw[34] = 0x16
			}
		}
		return raw[:flen]
	}

	for i := 0; i+8 <= len(ops); i += 8 {
		op := ops[i] % 10
		arg := ops[i+1 : i+8]
		switch {
		case op <= 4: // Ingress
			port := arg[0] % (numChipPorts + 1)
			raw := buildFrame(arg[1:7])
			activeBefore := fab.IngressActive(port)
			var rxBefore, errBefore, discBefore uint64
			if port <= CPUPort {
				rxBefore = a.MIB[port][MIBRxGoodCnt]
				errBefore = a.MIB[port][MIBErrorCnt] >> 32
				discBefore = uint64(uint32(a.MIB[port][MIBOutDiscards]))
			}
			consumedBefore := uint64(0)
			if port <= CPUPort {
				consumedBefore = a.Consumed[port]
			}

			out := sw.Ingress(port, raw)
			if !activeBefore {
				if len(out) != 0 {
					t.Fatalf("inactive port %d produced egress: %+v", port, out)
				}
				if port <= CPUPort && (a.MIB[port][MIBRxGoodCnt] != rxBefore || a.MIB[port][MIBErrorCnt]>>32 != errBefore || uint64(uint32(a.MIB[port][MIBOutDiscards])) != discBefore) {
					t.Fatalf("inactive port %d modified MIB", port)
				}
				break
			}
			f, parsed := fabric.ParseFrame(raw)
			if !parsed {
				if len(out) != 0 {
					t.Fatalf("runt on port %d produced egress: %+v", port, out)
				}
				shadowRXErr[port]++
				break
			}
			consumedDelta := a.Consumed[port] - consumedBefore
			shadowConsumed[port] += consumedDelta
			if len(out) > 0 {
				shadowEmitted[port]++
			}
			vid, _ := sw.frameVID(port, &f)
			st := sw.stpState(port, sw.vlanMSTI(vid))
			if st != fabric.STPForwarding && st != fabric.STPLearning && !fabric.IsBPDU(f.Dst()) && len(out) != 0 {
				t.Fatalf("non-forwarding port %d (st=%d) emitted non-BPDU: %+v", port, st, out)
			}
			extTarget := uint8(a.Regs[RegExtCPUCtrl] & ExtCPUPortMask)
			isTrap := false
			for _, e := range out {
				if e.Reason != 0 || (len(out) == 1 && (e.Port == CPUPort || e.Port == extTarget) && a.Regs[RegL2PortLimitAct]&L2LimitActMask == L2LimitActTrap) {
					isTrap = true
				}
			}
			isoMask := uint16(a.Regs[RegPortIsolation+4*uint16(port)])
			checkEgressCommon(port, out, false, 0, isoMask, vid, isTrap)

		case op <= 6: // CPUTX
			allow0 := arg[0]&1 != 0
			hasTag := arg[0]&2 != 0
			keep := arg[0]&4 != 0
			tagMask := binary.LittleEndian.Uint16(arg[1:3]) & allPorts
			var flags uint16
			if keep {
				flags = soc.CPUTagKeep
			}
			raw := buildFrame(append([]byte{arg[3], arg[4], arg[5], arg[6], arg[0], arg[1]}, arg[2]))
			out := sw.CPUTX(raw, soc.CPUTag{Allow: !allow0, Flags: flags, PortMask: tagMask}, hasTag)
			f, parsed := fabric.ParseFrame(raw)
			if !parsed {
				if len(out) != 0 {
					t.Fatalf("CPUTX runt produced egress: %+v", out)
				}
				shadowRXErr[CPUPort]++
				break
			}
			if len(out) > 0 {
				shadowEmitted[CPUPort]++
			}
			vid, _ := sw.frameVID(CPUPort, &f)
			checkEgressCommon(CPUPort, out, hasTag && allow0, tagMask, allPorts, vid, false)

		case op == 7: // SecondTick
			out := fab.SecondTick()
			for _, e := range out {
				if e.Port >= CPUPort || sw.activePorts()>>e.Port&1 == 0 || len(e.Frame) < 60 {
					t.Fatalf("invalid RLDP egress %+v (active=%#x)", e, sw.activePorts())
				}
			}

		case op == 8: // Reconfigure forwarding regs / port states
			switch arg[0] % 12 {
			case 0: // Attach/detach
				p := arg[1] % CPUPort
				a.SetPortAttached(p, arg[2]&1 != 0)
			case 1: // Admin enable/disable via PHY power-down
				p := arg[1] % CPUPort
				val := uint16(0x2058)
				if arg[2]&1 != 0 {
					val = 0x2858
				}
				a.WriteSMI(1<<p, 31, 0xA610, val)
			case 2: // VLAN table
				v := vids[int(arg[1])%len(vids)]
				mbr := uint32(binary.LittleEndian.Uint16(arg[2:4]) & allPorts)
				untag := uint32(binary.LittleEndian.Uint16(arg[4:6]) & allPorts)
				msti := uint32(arg[6]&3) << 20
				ivl := uint32(arg[2]&1) * VLANTableIVLBit
				a.VLANTable[v] = ivl | msti | (untag << 10) | mbr
			case 3: // STP state
				msti := uint16(arg[1] & 3)
				a.Regs[RegMSTPState+4*msti] = binary.LittleEndian.Uint32(arg[2:6])
			case 4: // Port isolation
				p := uint16(arg[1] % CPUPort)
				a.Regs[RegPortIsolation+4*p] = uint32(binary.LittleEndian.Uint16(arg[2:4]) & allPorts)
			case 5: // Trunk groups (including overlapping)
				g := uint16(arg[1] % trkGroups)
				a.Regs[RegTrkMbrCtrl+4*g] = uint32(binary.LittleEndian.Uint16(arg[2:4]) & frontPorts)
				a.Regs[RegTrkHashCtrl+4*g] = uint32(arg[4] & 0x7F)
			case 6: // Ext CPU trap target / tag ctrl
				a.Regs[RegExtCPUCtrl] = uint32(arg[1]) & ExtCPUPortMask
				a.Regs[RegCPUTagCtrl] = uint32(arg[2] & 0x3)
			case 7: // VLAN ctrl / AFT / EGR tag / PVID
				a.Regs[RegVLANCtrl] = uint32(arg[1] & 0x05)
				a.Regs[RegVLANPortAFT] = uint32(binary.LittleEndian.Uint16(arg[2:4]))
				a.Regs[RegVLANPortEgrTag] = uint32(binary.LittleEndian.Uint16(arg[4:6]))
			case 8: // RMA / IGMP / ACL
				if reg, ok := RMARegForIndex(arg[1] % 0x04); ok {
					a.Regs[reg] = uint32(arg[2]&3) << 4
				}
				p := uint16(arg[3] % CPUPort)
				a.Regs[RegIGMPPortCtrl+4*p] = uint32(arg[4])
				a.Regs[RegIGMPTrapCtrl] = uint32(arg[5]&3) << 16
				a.Regs[RegACLActCtrl+4*aclRuleBPDU] = uint32(arg[6]&1) * 0x24
			case 9: // RLDP / learn limit / max len
				a.Regs[RegRLDPCtrl] = uint32(arg[1] & 1)
				a.Regs[RegRLDPTimeCtrl] = 1000
				p := uint16(arg[2] % CPUPort)
				a.Regs[RegL2PortLearnLimit+4*p] = uint32(arg[3] % 8)
				a.Regs[RegL2PortLimitAct] = uint32(arg[4] % 3)
				a.Regs[RegMACL2PortMaxLen+(p<<8)] = (uint32(60+int(arg[5])*8) << 14) | uint32(60+int(arg[5])*8)
			case 10: // Stat reset
				if arg[1]&1 != 0 {
					a.WriteReg(RegStatReset, 1)
					clearShadows()
				} else {
					p := arg[2] % numChipPorts
					a.WriteReg(RegStatPortReset, 0x10|uint32(p))
					shadowEmitted[p] = 0
					shadowRXErr[p] = 0
					shadowTotalEgress[p] = 0
					shadowConsumed[p] = 0
					shadowTXDrop[p] = 0
				}
			case 11: // L2 flush
				a.Regs[RegL2FlushMode] = uint32(arg[1] & 7)
				a.WriteReg(RegL2FlushCtrl, 0x10000|uint32(binary.LittleEndian.Uint16(arg[2:4])&allPorts))
			}

		case op == 9: // Reset
			fab.Reset()
			clearShadows()
			programVendorRegs(a)
			if wantSts := a.ReadReg(RegLinksSts) & uint32(frontPorts); a.ReadReg(RegIntrLinkSts) != wantSts {
				t.Fatalf("post-reset RegIntrLinkSts = %#x, want %#x", a.ReadReg(RegIntrLinkSts), wantSts)
			}
			if sw.MAC != swMAC {
				t.Fatalf("post-reset Switch.MAC = %x, want %x", sw.MAC, swMAC)
			}
		}

		checkAllMIB()
		checkL2Counters(t, a)
		checkNoOwnMACLearned()
	}
}

func FuzzSwitchForwardingInvariants(f *testing.F) {
	f.Add(byte(0), []byte{
		0, 1, 0, 1, 0, 1, 2, 0,
		0, 2, 4, 0, 2, 0, 1, 0,
		8, 5, 0, 0x06, 0x00, 0x02, 0, 0,
		8, 5, 1, 0x0C, 0x00, 0x02, 0, 0,
		0, 1, 5, 1, 2, 0, 0, 0,
		5, 1, 0xFF, 0x03, 0, 1, 2, 0,
		7, 0, 0, 0, 0, 0, 0, 0,
		9, 0, 0, 0, 0, 0, 0, 0,
	})
	f.Add(byte(1), []byte{
		8, 6, 4, 0x03, 0, 0, 0, 0,
		0, 4, 5, 0, 1, 0, 0, 0,
		0, 4, 8, 1, 2, 10, 1, 0,
		8, 10, 1, 0, 0, 0, 0, 0,
	})
	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 2048 {
			return
		}
		runRTL837xForwardingInvariants(t, chipSel, ops)
	})
}

func TestSwitchForwardingInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x8373_4242, 0xDEAD_BEEF))
	for _, chipSel := range []byte{0, 1} {
		ops := make([]byte, 2000*8)
		for i := range ops {
			ops[i] = byte(rng.UintN(256))
		}
		runRTL837xForwardingInvariants(t, chipSel, ops)
	}
}
