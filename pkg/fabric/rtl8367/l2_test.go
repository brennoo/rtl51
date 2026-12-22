package rtl8367

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func writeL2ViaTableCtrl(a *ASIC, rec [6]uint16) uint16 {
	for i := range uint16(6) {
		a.WriteReg16(RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeL2)
	return a.ReadReg16(RegTableAccessStatus)
}

func readL2ViaTableCtrl(a *ASIC, method uint8, addr uint16, spa uint8, key [6]uint16) ([6]uint16, uint16, bool) {
	if method == LUTReadMethodMAC {
		for i := range uint16(6) {
			a.WriteReg16(RegTableWriteData0+i, key[i])
		}
	}
	a.WriteReg16(RegTableAccessAddr, addr)
	ctrl := TableTypeL2 | (uint16(method&0x7) << TableAccessMethodShift) | (uint16(spa&0xF) << TableAccessSPAShift)
	a.WriteReg16(RegTableAccessCtrl, ctrl)
	st := a.ReadReg16(RegTableAccessStatus)
	var out [6]uint16
	for i := range uint16(6) {
		out[i] = a.ReadReg16(RegTableReadData0 + i)
	}
	return out, st, st&TableStatusHitBit != 0
}

func statusAddr(st uint16) uint16 {
	addr := st & TableStatusAddrLowMask
	if st&TableStatusAddr11Bit != 0 {
		addr |= 1 << 11
	}
	if st&TableStatusAddr12Bit != 0 {
		addr |= 1 << 12
	}
	return addr
}

func TestL2EncodeDecodeAndStatus(t *testing.T) {
	mac := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0xAA}
	for _, tc := range []struct {
		name     string
		port     uint8
		vid      uint16
		fid      uint8
		ivl      bool
		isStatic bool
		age      uint8
	}{
		{name: "front_ivl_static", port: 5, vid: 100, fid: 3, ivl: true, isStatic: true, age: 0},
		{name: "cpu_svl_dynamic", port: 10, vid: 0, fid: 9, ivl: false, isStatic: false, age: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := EncodeL2Unicast(mac, tc.vid, tc.fid, tc.ivl, tc.port, tc.isStatic, tc.age)
			gMAC, gVID, gFID, gIVL, gPort, gStatic, gAge := DecodeL2Unicast(rec)
			if gMAC != mac || gVID != tc.vid || gFID != tc.fid || gIVL != tc.ivl || gPort != tc.port || gStatic != tc.isStatic || gAge != tc.age {
				t.Fatalf("DecodeL2Unicast = (%x, vid=%d, fid=%d, ivl=%v, port=%d, static=%v, age=%d), want (%x, %d, %d, %v, %d, %v, %d)",
					gMAC, gVID, gFID, gIVL, gPort, gStatic, gAge, mac, tc.vid, tc.fid, tc.ivl, tc.port, tc.isStatic, tc.age)
			}
		})
	}

	// Verify 13-bit address encoding in RegTableAccessStatus (0x0502): bit 11 in bit 14, bit 12 in bit 11.
	for _, idx := range []int{0, 0x07FF, 0x0800, 0x0FFF} {
		st := encodeTableStatus(idx, true)
		if st&TableStatusBusyBit != 0 || st&TableStatusHitBit == 0 {
			t.Fatalf("encodeTableStatus(0x%X) = 0x%04X, bad busy/hit bits", idx, st)
		}
		if got := statusAddr(st); got != uint16(idx) {
			t.Fatalf("statusAddr(0x%04X) = 0x%04X, want 0x%04X", st, got, idx)
		}
	}
}

func TestL2TableAccessMethods(t *testing.T) {
	a := NewASIC(ChipIDRTL8370B)
	macUC0 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	macUC1 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x02}
	macMC := [6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}

	recUC0 := EncodeL2Unicast(macUC0, 10, 0, true, 1, true, 0)
	recUC1 := EncodeL2Unicast(macUC1, 10, 0, true, 3, false, L2DefaultAge)
	recMC := EncodeL2Multicast(macMC, 10, 0, true, (1<<1)|(1<<2))
	recL3MC := EncodeIPMCv4([4]byte{0, 0, 0, 1}, [4]byte{224, 0, 10, 0}, 1<<2)

	for _, rec := range [][6]uint16{recUC0, recMC, recUC1, recL3MC} {
		if st := writeL2ViaTableCtrl(a, rec); st&TableStatusHitBit == 0 {
			t.Fatalf("writeL2ViaTableCtrl failed status=0x%04X", st)
		}
	}
	if a.PortLearnCount(3) != 1 || a.PortLearnCount(1) != 0 {
		t.Fatalf("PortLearnCount(3,1) = (%d,%d), want (1,0) (only dynamic recUC1 counts)", a.PortLearnCount(3), a.PortLearnCount(1))
	}

	// Read by MAC.
	got, st, ok := readL2ViaTableCtrl(a, LUTReadMethodMAC, 0, 0, EncodeL2Unicast(macUC1, 10, 0, true, 0, false, 0))
	if !ok || got != recUC1 || statusAddr(st) != 2 {
		t.Fatalf("MAC lookup = (%v, st=0x%04X, rec=%v), want hit at slot 2", ok, st, got)
	}

	// Read by Address (slot >= 0x0800 verifies split address bit 14).
	a.putL2(0x0805, EncodeL2Unicast([6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x99}, 20, 0, true, 4, true, 0))
	got, st, ok = readL2ViaTableCtrl(a, LUTReadMethodAddress, 0x0805, 0, [6]uint16{})
	if !ok || statusAddr(st) != 0x0805 || got[0] != 0x0099 {
		t.Fatalf("Address lookup slot 0x0805 = (%v, st=0x%04X, rec=%v)", ok, st, got)
	}

	// Walk via NEXT_L2UC from slot 0 should visit slot 0 -> slot 2 -> slot 0x0805 -> miss.
	var ucAddrs []uint16
	addr := uint16(0)
	for {
		_, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextL2UC, addr, 0, [6]uint16{})
		if !ok {
			break
		}
		aidx := statusAddr(st)
		ucAddrs = append(ucAddrs, aidx)
		addr = aidx + 1
	}
	if len(ucAddrs) != 3 || ucAddrs[0] != 0 || ucAddrs[1] != 2 || ucAddrs[2] != 0x0805 {
		t.Fatalf("NEXT_L2UC visited %v, want [0 2 2053]", ucAddrs)
	}

	// Verify NEXT_L2MC, NEXT_L3MC, NEXT_L2L3MC, and NEXT_L2UCSPA.
	if _, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextL2MC, 0, 0, [6]uint16{}); !ok || statusAddr(st) != 1 {
		t.Fatalf("NEXT_L2MC = (%v, st=0x%04X), want slot 1", ok, st)
	}
	if _, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextL3MC, 0, 0, [6]uint16{}); !ok || statusAddr(st) != 3 {
		t.Fatalf("NEXT_L3MC = (%v, st=0x%04X), want slot 3", ok, st)
	}
	if _, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextL2L3MC, 2, 0, [6]uint16{}); !ok || statusAddr(st) != 3 {
		t.Fatalf("NEXT_L2L3MC from 2 = (%v, st=0x%04X), want slot 3", ok, st)
	}
	if _, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextL2UCSPA, 0, 3, [6]uint16{}); !ok || statusAddr(st) != 2 {
		t.Fatalf("NEXT_L2UCSPA(spa=3) = (%v, st=0x%04X), want slot 2", ok, st)
	}
	if _, st, ok := readL2ViaTableCtrl(a, LUTReadMethodNextAddress, 0, 0, [6]uint16{}); !ok || statusAddr(st) != 0 {
		t.Fatalf("NEXT_ADDRESS(0) = (%v, st=0x%04X), want slot 0", ok, st)
	}

	// Delete recUC1 via invalid (age=0, static=0) write, then verify miss.
	del := EncodeL2Unicast(macUC1, 10, 0, true, 0, false, 0)
	if st := writeL2ViaTableCtrl(a, del); st&TableStatusHitBit == 0 || statusAddr(st) != 2 {
		t.Fatalf("delete status = 0x%04X, want hit at slot 2", st)
	}
	if _, _, ok := readL2ViaTableCtrl(a, LUTReadMethodMAC, 0, 0, del); ok || a.PortLearnCount(3) != 0 {
		t.Fatalf("deleted entry still found; portLearnCount(3)=%d", a.PortLearnCount(3))
	}

	// Deleting a non-existent entry must return HIT=0 (not falsely report slot 0 hit).
	missing := EncodeL2Unicast([6]byte{0x02, 0x99, 0x99, 0x99, 0x99, 0x99}, 10, 0, true, 0, false, 0)
	if st := writeL2ViaTableCtrl(a, missing); st != 0 {
		t.Fatalf("delete-miss status = 0x%04X, want 0 (HIT=0)", st)
	}

	// SVL L2MC upsert updating mbr bits [6:3] must overwrite the same slot in-place, not allocate a duplicate.
	svlMC0 := EncodeL2Multicast([6]byte{0x01, 0x00, 0x5E, 0x09, 0x09, 0x09}, 0, 2, false, (1<<1)|(1<<3))
	st0 := writeL2ViaTableCtrl(a, svlMC0)
	svlMC1 := EncodeL2Multicast([6]byte{0x01, 0x00, 0x5E, 0x09, 0x09, 0x09}, 0, 2, false, (1<<1)|(1<<4)|(1<<5))
	st1 := writeL2ViaTableCtrl(a, svlMC1)
	if st0&TableStatusHitBit == 0 || st1&TableStatusHitBit == 0 || statusAddr(st0) != statusAddr(st1) {
		t.Fatalf("SVL L2MC upsert moved slots: st0=0x%04X (addr=%d) st1=0x%04X (addr=%d)", st0, statusAddr(st0), st1, statusAddr(st1))
	}

	// Verify table-full write returns HIT=0.
	a.ResetL2Table()
	for i := range LUTSRAMSize {
		m := [6]byte{0x02, 0x00, 0x00, 0x00, byte(i >> 8), byte(i)}
		a.L2Table[i] = EncodeL2Unicast(m, 1, 0, true, 1, true, 0)
	}
	a.highestL2Idx = LUTSRAMSize - 1
	overflow := EncodeL2Unicast([6]byte{0x02, 0xFF, 0x00, 0x00, 0x00, 0x01}, 1, 0, true, 1, true, 0)
	if st := writeL2ViaTableCtrl(a, overflow); st&TableStatusHitBit != 0 {
		t.Fatalf("overflow write returned HIT=1 (st=0x%04X)", st)
	}
}

func TestL2AgingStaticAndLinkDownFlush(t *testing.T) {
	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for p := range uint8(4) {
		f.SetPortAttached(p, true)
	}
	macDyn := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x10}
	macStatic := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x20}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	// Add static entry on port 1, learn dynamic entry on port 0.
	writeL2ViaTableCtrl(f.ASIC, EncodeL2Unicast(macStatic, 0, 0, false, 1, true, 0))
	f.Ingress(0, makeEthFrame(bcast, macDyn, 0x0806))

	// Configure fast 1-second aging step (unit=3 -> 1s, timer=0 -> 1 tick/step).
	f.ASIC.WriteReg16(RegLUTCfg, 3<<LUTCfgAgeUnitShift)

	// Static frame hitting ingress must remain static; dynamic entry ticks from age 6 -> 0.
	f.Ingress(1, makeEthFrame(bcast, macStatic, 0x0806))
	if _, _, _, _, _, isStatic, _ := DecodeL2Unicast(f.ASIC.L2Table[0]); !isStatic {
		t.Fatal("ingress overwrote static entry")
	}

	// Refresh dynamic entry halfway through aging.
	for range 4 {
		f.SecondTick()
	}
	f.Ingress(0, makeEthFrame(macStatic, macDyn, 0x0800))
	rec, ok := f.ASIC.LookupL2Unicast(macDyn, 0, 0, false)
	if !ok || l2EntryAge(rec) != L2DefaultAge {
		t.Fatalf("expected refreshed age=%d, got ok=%v age=%d", L2DefaultAge, ok, l2EntryAge(rec))
	}

	// Advance 6 ticks to expire dynamic entry, keeping static intact.
	for range 6 {
		f.SecondTick()
	}
	if _, ok := f.ASIC.LookupL2Unicast(macDyn, 0, 0, false); ok {
		t.Fatal("dynamic entry survived full aging interval")
	}
	if _, ok := f.ASIC.LookupL2Unicast(macStatic, 0, 0, false); !ok {
		t.Fatal("static entry expired during aging")
	}

	// Disable aging via RegLUTCfg bit 0 and confirm dynamic entry persists across many ticks.
	f.ASIC.WriteReg16(RegLUTCfg, (3<<LUTCfgAgeUnitShift)|LUTCfgAutoAgeDisableBit|LUTCfgLinkDownAgeoutBit)
	f.Ingress(0, makeEthFrame(bcast, macDyn, 0x0806))
	for range 20 {
		f.SecondTick()
	}
	if _, ok := f.ASIC.LookupL2Unicast(macDyn, 0, 0, false); !ok {
		t.Fatal("dynamic entry aged out while AUTOAGE_DISABLE was set")
	}

	// Detach port 0 with LINKDOWN_AGEOUT enabled -> macDyn flushes; reattach port 0 and test admin-disable on port 1 (static stays).
	f.SetPortAttached(0, false)
	if _, ok := f.ASIC.LookupL2Unicast(macDyn, 0, 0, false); ok {
		t.Fatal("dynamic entry remained after link-down with LINKDOWN_AGEOUT=1")
	}
	_, bmcr1 := directPHYReg(1, OCPMIIBMCR)
	f.ASIC.WriteReg16(bmcr1, 0x1140|fabric.BMCRPowerDown)
	if _, ok := f.ASIC.LookupL2Unicast(macStatic, 0, 0, false); !ok {
		t.Fatal("link-down force aging flushed static entry on port 1")
	}
}

func TestL2FlushLearnLimitsAndBlocks(t *testing.T) {
	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cpu := CPUPortForChip(ChipIDRTL8370B)
	for p := range uint8(maxFrontPorts) {
		f.SetPortAttached(p, true)
	}

	// Program VID 100 (FID 1) and VID 200 (FID 2), both IVL enabled.
	f.ASIC.WriteReg16(RegVLANCtrl, VLANCtrlEnableBit)
	mbr := uint16(0x00FF) | (1 << cpu)
	setCVLANViaRegBus(f.ASIC, 100, mbr, 0, 1, true)
	setCVLANViaRegBus(f.ASIC, 200, mbr, 0, 2, true)
	setPortPVIDViaRegBus(f.ASIC, 0, 0, 100)
	setPortPVIDViaRegBus(f.ASIC, 1, 1, 200)

	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x0B}
	macStatic := [6]byte{0x02, 0x00, 0x00, 0x00, 0x01, 0x0C}

	f.Ingress(0, makeEthFrame(macB, macA, 0x0800))
	f.Ingress(1, makeEthFrame(macA, macB, 0x0800))
	writeL2ViaTableCtrl(f.ASIC, EncodeL2Unicast(macStatic, 100, 1, true, 0, true, 0))

	// Flush port 0 by VID 100 (dynamic only -> macA gone, macStatic + macB remain).
	f.ASIC.WriteReg16(RegL2FlushCtrl0, 100)
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPortVID))
	f.ASIC.WriteReg16(RegL2FlushCtrl2, 1<<0)
	if _, ok := f.ASIC.LookupL2Unicast(macA, 100, 1, true); ok {
		t.Fatal("macA not flushed by port+VID")
	}
	if _, ok := f.ASIC.LookupL2Unicast(macStatic, 100, 1, true); !ok {
		t.Fatal("static macStatic flushed despite FlushTypeBit=0")
	}
	if _, ok := f.ASIC.LookupL2Unicast(macB, 200, 2, true); !ok {
		t.Fatal("port 1 macB flushed by port 0 flush")
	}

	// Flush port 0 by FID 1 including static entries.
	f.ASIC.WriteReg16(RegL2FlushCtrl0, uint16(1)<<12)
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPortFID)|L2FlushTypeBit)
	f.ASIC.WriteReg16(RegL2FlushCtrl2, 1<<0)
	if _, ok := f.ASIC.LookupL2Unicast(macStatic, 100, 1, true); ok {
		t.Fatal("static macStatic not flushed with L2FlushTypeBit=1")
	}

	// Verify port >= 8 (CPU port 10) learn limit + high flush (0x0A35).
	if got := f.ASIC.PortLearnLimit(10); got != LUTMaxEntries {
		t.Fatalf("PortLearnLimit(10) = 0x%X, want 0x%X", got, LUTMaxEntries)
	}
	writeL2ViaTableCtrl(f.ASIC, EncodeL2Unicast(macA, 100, 1, true, 10, false, L2DefaultAge))
	if f.ASIC.PortLearnCount(10) != 1 {
		t.Fatalf("PortLearnCount(10) = %d, want 1", f.ASIC.PortLearnCount(10))
	}
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPort))
	f.ASIC.WriteReg16(RegL2FlushCtrl3, 1<<(10-8))
	if f.ASIC.PortLearnCount(10) != 0 {
		t.Fatalf("PortLearnCount(10) after RegL2FlushCtrl3 flush = %d, want 0", f.ASIC.PortLearnCount(10))
	}

	// Per-port learn limits and over-limit actions (Forward, Drop, Trap) on port 2.
	f.ASIC.WriteReg16(RegVLANCtrl, 0)
	f.ASIC.ResetL2Table()
	f.Switch.Reset()
	for p := range uint8(8) {
		if got := PortLearnLimitReg(p); got != RegLUTPort0LearnLimit+uint16(p) {
			t.Fatalf("PortLearnLimitReg(%d) = 0x%04X, want 0x%04X", p, got, RegLUTPort0LearnLimit+uint16(p))
		}
	}
	for p := uint8(8); p < mibMaxPorts; p++ {
		if got := PortLearnLimitReg(p); got != RegLUTPort8LearnLimit+uint16(p-8) {
			t.Fatalf("PortLearnLimitReg(%d) = 0x%04X, want 0x%04X", p, got, RegLUTPort8LearnLimit+uint16(p-8))
		}
	}
	f.ASIC.WriteReg16(PortLearnLimitReg(2), 1)

	mac1 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x02, 0x01}
	mac2 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x02, 0x02}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	f.Ingress(2, makeEthFrame(bcast, mac1, 0x0806))
	// Action = Forward (0): forwards without learning mac2.
	f.ASIC.WriteReg16(RegPortSecurityCtrl, uint16(fabric.LearnOverForward)<<PortSecurityLearnOverActShift)
	if out := f.Ingress(2, makeEthFrame(bcast, mac2, 0x0806)); len(out) == 0 {
		t.Fatal("LearnOverForward dropped frame")
	}
	if _, ok := f.ASIC.LookupL2Unicast(mac2, 0, 0, false); ok {
		t.Fatal("mac2 learned past port limit")
	}
	// Action = Drop (1).
	f.ASIC.WriteReg16(RegPortSecurityCtrl, uint16(fabric.LearnOverDrop)<<PortSecurityLearnOverActShift)
	if out := f.Ingress(2, makeEthFrame(bcast, mac2, 0x0806)); len(out) != 0 {
		t.Fatalf("LearnOverDrop forwarded frame: %+v", out)
	}
	// Action = Trap (2).
	f.ASIC.WriteReg16(RegPortSecurityCtrl, uint16(fabric.LearnOverTrap)<<PortSecurityLearnOverActShift)
	if out := f.Ingress(2, makeEthFrame(bcast, mac2, 0x0806)); len(out) != 1 || out[0].Port != cpu {
		t.Fatalf("LearnOverTrap egress = %+v, want [CPU:%d]", out, cpu)
	}

	// SA_BLOCK and DA_BLOCK.
	saBlk := EncodeL2Unicast(mac2, 0, 0, false, 3, true, 0)
	saBlk[4] |= L2Word4SABlockBit
	writeL2ViaTableCtrl(f.ASIC, saBlk)
	if out := f.Ingress(3, makeEthFrame(bcast, mac2, 0x0806)); len(out) != 0 {
		t.Fatalf("SA_BLOCK allowed frame: %+v", out)
	}
	daBlk := EncodeL2Unicast(mac1, 0, 0, false, 4, true, 0)
	daBlk[5] |= L2Word5DABlockBit
	writeL2ViaTableCtrl(f.ASIC, daBlk)
	if out := f.Ingress(3, makeEthFrame(mac1, [6]byte{0x02, 0, 0, 0, 0x03, 0x01}, 0x0800)); len(out) != 0 {
		t.Fatalf("DA_BLOCK allowed Ingress forward: %+v", out)
	}
	if out := f.CPUTX(makeEthFrame(mac1, [6]byte{0x02, 0, 0, 0, 0x03, 0x02}, 0x0800), soc.CPUTag{}, false); len(out) != 0 {
		t.Fatalf("DA_BLOCK allowed CPUTX forward: %+v", out)
	}
}

func TestL2FlushFIDUsesStoredFIDNotLiveCVLAN(t *testing.T) {
	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cpu := CPUPortForChip(ChipIDRTL8370B)
	f.SetPortAttached(0, true)
	f.SetPortAttached(1, true)
	f.ASIC.WriteReg16(RegVLANCtrl, VLANCtrlEnableBit)

	mbr := uint16(0x00FF) | (1 << cpu)
	setCVLANViaRegBus(f.ASIC, 100, mbr, 0, 0, true) // starts at FID=0
	setCVLANViaRegBus(f.ASIC, 200, mbr, 0, 1, true) // starts at FID=1
	setPortPVIDViaRegBus(f.ASIC, 0, 0, 100)
	setPortPVIDViaRegBus(f.ASIC, 1, 1, 200)

	macFID0 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x04, 0x01}
	macFID1 := [6]byte{0x02, 0x00, 0x00, 0x00, 0x04, 0x02}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	// Learn macFID0 on port 0 (stored FID=0) and macFID1 on port 1 (stored FID=1).
	f.Ingress(0, makeEthFrame(bcast, macFID0, 0x0806))
	f.Ingress(1, makeEthFrame(bcast, macFID1, 0x0806))

	// Reconfigure live CVLAN FIDs after learning.
	setCVLANViaRegBus(f.ASIC, 100, mbr, 0, 5, true)
	setCVLANViaRegBus(f.ASIC, 200, mbr, 0, 0, true)

	// Flush port 0 by FID=5 must NOT remove macFID0 (which was learned with FID=0).
	f.ASIC.WriteReg16(RegL2FlushCtrl0, uint16(5)<<12)
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPortFID))
	f.ASIC.WriteReg16(RegL2FlushCtrl2, 1<<0)
	if _, ok := f.ASIC.LookupL2Unicast(macFID0, 100, 0, true); !ok {
		t.Fatal("flush by reconfigured live FID=5 removed entry learned with FID=0")
	}

	// Flush port 0 by FID=0 MUST remove macFID0 despite live CVLAN FID=5.
	f.ASIC.WriteReg16(RegL2FlushCtrl0, 0)
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPortFID))
	f.ASIC.WriteReg16(RegL2FlushCtrl2, 1<<0)
	if _, ok := f.ASIC.LookupL2Unicast(macFID0, 100, 0, true); ok {
		t.Fatal("flush by stored FID=0 missed entry after live CVLAN changed to FID=5")
	}

	// Flush port 1 by FID=1 MUST still remove macFID1 despite live CVLAN changed to FID=0.
	f.ASIC.WriteReg16(RegL2FlushCtrl0, uint16(1)<<12)
	f.ASIC.WriteReg16(RegL2FlushCtrl1, uint16(fabric.FlushByPortFID))
	f.ASIC.WriteReg16(RegL2FlushCtrl2, 1<<1)
	if _, ok := f.ASIC.LookupL2Unicast(macFID1, 200, 1, true); ok {
		t.Fatal("flush by stored FID=1 missed entry after live CVLAN changed to FID=0")
	}
}
