package rtl8367

import (
	"encoding/binary"
	"math/rand/v2"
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

func runRTL8367ForwardingInvariants(t *testing.T, chipSel byte, ops []byte) {
	t.Helper()
	chipID := ChipIDRTL8370B
	if chipSel&1 != 0 {
		chipID = ChipIDRTL8367C
	}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x00, 0x00, 0x99}
	fab := New(fabric.Config{ChipID: uint32(chipID), SwitchMAC: swMAC}, fabric.Callbacks{})
	a, sw := fab.ASIC, fab.Switch
	for p := range uint8(maxFrontPorts) {
		if a.frontPortMask>>p&1 != 0 {
			a.SetPortAttached(p, true)
		}
	}
	cpuMask := uint16(1) << a.cpuPort
	validMask := a.frontPortMask | cpuMask

	var shadowTotalEgress [mibMaxPorts]uint64
	var shadowTXDrop [mibMaxPorts]uint64

	checkMIBAndL2 := func() {
		for p := range uint8(mibMaxPorts) {
			if validMask>>p&1 == 0 {
				continue
			}
			inSum := uint64(a.ReadMIB32(p, MIBOffIfInUcastPkts)) +
				uint64(a.ReadMIB32(p, MIBOffIfInMulticastPkts)) +
				uint64(a.ReadMIB32(p, MIBOffIfInBroadcastPkts))
			outSum := uint64(a.ReadMIB32(p, MIBOffIfOutUcastPkts)) +
				uint64(a.ReadMIB32(p, MIBOffIfOutMulticastPkts)) +
				uint64(a.ReadMIB32(p, MIBOffIfOutBroadcastPkts))
			outDisc := uint64(a.ReadMIB32(p, MIBOffIfOutDiscards))
			if outSum+outDisc != shadowTotalEgress[p] {
				t.Fatalf("port %d egress conservation failed: tx=%d + txDrop=%d != totalEgress=%d",
					p, outSum, outDisc, shadowTotalEgress[p])
			}
			if outDisc != shadowTXDrop[p] {
				t.Fatalf("port %d outDisc=%d != shadow=%d", p, outDisc, shadowTXDrop[p])
			}
			_ = inSum
		}
		if a.highestL2Idx < 0 || a.highestL2Idx >= len(a.L2Table) {
			t.Fatalf("highestL2Idx out of range: %d", a.highestL2Idx)
		}
		var per [mibMaxPorts]uint16
		for i := range a.highestL2Idx + 1 {
			rec := a.L2Table[i]
			if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast {
				continue
			}
			if !l2EntryStatic(rec) {
				if p := l2EntryPort(rec); p < mibMaxPorts {
					per[p]++
				}
				mac, _, _, _, _, _, _ := DecodeL2Unicast(rec)
				if mac == sw.SwitchMAC() {
					t.Fatalf("SwitchMAC %x dynamically learned at slot %d", mac, i)
				}
			}
		}
		for p := range uint8(maxFrontPorts) {
			if a.PortLearnCount(p) != per[p] {
				t.Fatalf("port %d PortLearnCount=%d != table=%d", p, a.PortLearnCount(p), per[p])
			}
		}
	}

	checkEgress := func(srcPort uint8, out []soc.Egress, allow0 bool, tagMask uint16) {
		vlanEn := a.VLANEnabled()
		mirrorDst, mirrorRX, mirrorTX := a.MirrorConfig()
		mirrorActive := (mirrorRX | mirrorTX) != 0
		activeFront := a.frontPortMask & a.AdminEnabledMask() & a.PortAttachedMask()
		var seen uint16
		srcTrunk := a.TrunkOf(srcPort)
		for _, e := range out {
			if e.Port >= mibMaxPorts || validMask>>e.Port&1 == 0 {
				t.Fatalf("invalid egress port %d (validMask=%#x)", e.Port, validMask)
			}
			// rtl8367 trap paths to cpuPort clone raw bytes verbatim,
			// while VLAN-enabled front-port forwarding always pads to 60 bytes.
			minLen := 14
			if vlanEn && e.Port != a.cpuPort {
				minLen = 60
			}
			if len(e.Frame) < minLen {
				t.Fatalf("short egress frame len=%d (<%d) on port %d", len(e.Frame), minLen, e.Port)
			}
			if e.Port != a.cpuPort && activeFront>>e.Port&1 == 0 {
				t.Fatalf("egress to inactive/detached port %d (activeFront=%#x)", e.Port, activeFront)
			}
			if seen>>e.Port&1 != 0 {
				t.Fatalf("duplicate egress port %d in %+v", e.Port, out)
			}
			seen |= 1 << e.Port
			if e.Port == srcPort {
				t.Fatalf("hairpin egress on port %d", srcPort)
			}
			isMirror := mirrorActive && e.Port == mirrorDst
			if !isMirror && !allow0 {
				if srcPort < maxFrontPorts && srcTrunk>>e.Port&1 != 0 {
					t.Fatalf("same-trunk egress src=%d dst=%d (trunk=%#x)", srcPort, e.Port, srcTrunk)
				}
				if e.Port < maxFrontPorts && a.STPState(e.Port) != fabric.STPForwarding {
					t.Fatalf("non-mirror egress to non-forwarding port %d (st=%d)", e.Port, a.STPState(e.Port))
				}
			}
			if allow0 && !isMirror && (e.Port == a.cpuPort || (tagMask&activeFront)>>e.Port&1 == 0) {
				t.Fatalf("CPUTX ALLOW=0 escaped mask=%#x to port %d", tagMask, e.Port)
			}
			shadowTotalEgress[e.Port]++
			if (shadowTotalEgress[e.Port]+uint64(e.Port))%11 == 0 {
				a.CountTXDrop(e.Port)
				shadowTXDrop[e.Port]++
			} else {
				a.CountTX(e.Port, e.Frame)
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
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x03},
		{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03},
		swMAC,
	}
	vids := []uint16{0, 1, 10, 4095}

	buildFrame := func(b []byte) []byte {
		dst := macs[int(b[0])%len(macs)]
		src := macs[int(b[1])%len(macs)]
		tagged := b[2]&1 != 0
		flen := 60 + int(b[3]%40)
		if b[4]%5 == 0 {
			flen = int(b[3] % 18)
		}
		raw := make([]byte, max(flen, 14))
		copy(raw[0:6], dst[:])
		if len(raw) >= 12 {
			copy(raw[6:12], src[:])
		}
		if tagged && len(raw) >= 18 {
			binary.BigEndian.PutUint16(raw[12:14], 0x8100)
			binary.BigEndian.PutUint16(raw[14:16], vids[int(b[5])%len(vids)])
			binary.BigEndian.PutUint16(raw[16:18], 0x0800)
		} else if len(raw) >= 14 {
			binary.BigEndian.PutUint16(raw[12:14], 0x0806)
		}
		return raw[:flen]
	}

	for i := 0; i+8 <= len(ops); i += 8 {
		op := ops[i] % 10
		arg := ops[i+1 : i+8]
		switch {
		case op <= 4: // Ingress
			port := arg[0] % mibMaxPorts
			raw := buildFrame(arg[1:7])
			out := sw.Ingress(port, raw)
			if f, ok := fabric.ParseFrame(raw); ok && port < maxFrontPorts && (a.frontPortMask>>port)&1 != 0 && (a.AdminEnabledMask()>>port)&1 != 0 {
				st := a.STPState(port)
				if st != fabric.STPForwarding && st != fabric.STPLearning && !fabric.IsBPDU(f.Dst()) && len(out) != 0 {
					t.Fatalf("non-forwarding port %d (st=%d) emitted non-BPDU: %+v", port, st, out)
				}
			}
			checkEgress(port, out, false, 0)

		case op <= 6: // CPUTX
			allow0 := arg[0]&1 != 0
			hasTag := arg[0]&2 != 0
			tagMask := binary.LittleEndian.Uint16(arg[1:3]) & a.frontPortMask
			raw := buildFrame(append([]byte{arg[3], arg[4], arg[5], arg[6], arg[0], arg[1]}, arg[2]))
			out := sw.CPUTX(raw, soc.CPUTag{Allow: !allow0, PortMask: tagMask}, hasTag)
			checkEgress(a.cpuPort, out, hasTag && allow0, tagMask)

		case op == 7: // SecondTick
			out := fab.SecondTick()
			for _, e := range out {
				if e.Port >= maxFrontPorts || (a.frontPortMask&a.AdminEnabledMask()&a.PortAttachedMask())>>e.Port&1 == 0 || len(e.Frame) < 60 {
					t.Fatalf("invalid RLDP egress %+v", e)
				}
			}

		case op == 8: // Reconfigure
			switch arg[0] % 8 {
			case 0:
				p := arg[1] % maxFrontPorts
				a.SetPortAttached(p, arg[2]&1 != 0)
			case 1:
				p := arg[1] % maxFrontPorts
				a.WriteReg16(RegGPHYOCPMSB0, GPHYOCPMSB0Default)
				bmcr := GPHYDirectBase | (uint16(p) << 5)
				val := uint16(0x1140)
				if arg[2]&1 != 0 {
					val |= fabric.BMCRPowerDown
				}
				a.WriteReg16(bmcr, val)
			case 2:
				a.WriteReg16(RegVLANCtrl, uint16(arg[1]&1))
				v := vids[int(arg[2])%len(vids)]
				mbr := binary.LittleEndian.Uint16(arg[3:5]) & validMask
				untag := binary.LittleEndian.Uint16(arg[5:7]) & validMask
				w := EncodeCVLAN(mbr, untag, 0, true)
				for k := range uint16(4) {
					a.WriteReg16(RegTableWriteData0+k, w[k])
				}
				a.WriteReg16(RegTableAccessAddr, v)
				a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeCVLAN)
			case 3:
				p := arg[1] % maxFrontPorts
				a.SetSTPState(p, fabric.STPState(arg[2]&3))
			case 4:
				p := arg[1] % maxFrontPorts
				a.WriteReg16(RegPortIsolationBase+uint16(p), binary.LittleEndian.Uint16(arg[2:4])&validMask)
			case 5:
				g := arg[1] % trunkMaxGroups
				a.SetTrunkMembers(g, binary.LittleEndian.Uint16(arg[2:4])&a.frontPortMask)
			case 6:
				a.WriteReg16(RegMIBCtrl0, MIBCtrl0GlobalResetBit)
				clear(shadowTotalEgress[:])
				clear(shadowTXDrop[:])
			case 7:
				if reg, ok := RMARegForIndex(arg[1] % 4); ok {
					a.WriteReg16(reg, uint16(arg[2]&3)<<RMAOpShift)
				}
			}

		case op == 9: // Reset
			fab.Reset()
			clear(shadowTotalEgress[:])
			clear(shadowTXDrop[:])
		}

		checkMIBAndL2()
	}
}

func FuzzSwitchForwardingInvariants(f *testing.F) {
	f.Add(byte(0), []byte{
		0, 1, 0, 1, 0, 1, 2, 0,
		0, 2, 4, 0, 2, 0, 1, 0,
		8, 5, 0, 0x03, 0x00, 0, 0, 0,
		5, 1, 0xFF, 0x03, 0, 1, 2, 0,
		7, 0, 0, 0, 0, 0, 0, 0,
		9, 0, 0, 0, 0, 0, 0, 0,
	})
	f.Add(byte(1), []byte{
		8, 2, 1, 1, 0xFF, 0, 0xFF, 0,
		0, 0, 5, 0, 1, 0, 0, 0,
		8, 6, 0, 0, 0, 0, 0, 0,
	})
	f.Fuzz(func(t *testing.T, chipSel byte, ops []byte) {
		if len(ops) > 2048 {
			return
		}
		runRTL8367ForwardingInvariants(t, chipSel, ops)
	})
}

func TestSwitchForwardingInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x8367_4242, 0xCAFE_BABE))
	for _, chipSel := range []byte{0, 1} {
		ops := make([]byte, 2000*8)
		for i := range ops {
			ops[i] = byte(rng.UintN(256))
		}
		runRTL8367ForwardingInvariants(t, chipSel, ops)
	}
}
