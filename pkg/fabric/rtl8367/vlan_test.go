package rtl8367

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func makeTaggedEthFrame(dst, src [6]byte, tci, innerType uint16) []byte {
	f := make([]byte, 64)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x8100)
	binary.BigEndian.PutUint16(f[14:16], tci)
	binary.BigEndian.PutUint16(f[16:18], innerType)
	return f
}

func setCVLANViaRegBus(a *ASIC, vid, mbr, untag uint16, fid uint8, ivl bool) {
	w := EncodeCVLAN(mbr, untag, fid, ivl)
	for i := range uint16(4) {
		a.WriteReg16(RegTableWriteData0+i, w[i])
	}
	a.WriteReg16(RegTableAccessAddr, vid)
	a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeCVLAN)
}

func setPortPVIDViaRegBus(a *ASIC, port uint8, mcIdx uint16, pvid uint16) {
	a.WriteReg16(RegVLANMemberCfgBase+4*mcIdx+3, pvid&0x0FFF)
	reg := RegVLANPVIDCtrl0 + uint16(port>>1)
	shift := 8 * (port & 1)
	v := a.ReadReg16(reg) &^ (0x1F << shift)
	v |= (mcIdx & 0x1F) << shift
	a.WriteReg16(reg, v)
}

func setPortAFTViaRegBus(a *ASIC, port uint8, aft fabric.AcceptFrameType) {
	reg := RegVLANAcceptFrameType0 + uint16(port>>3)
	shift := 2 * (port & 7)
	v := a.ReadReg16(reg) &^ (0x3 << shift)
	v |= (uint16(aft) & 0x3) << shift
	a.WriteReg16(reg, v)
}

func TestIndirectTableCVLANAndUnsupportedVia8051(t *testing.T) {
	var a asm8051
	// Encode 11-port CVLAN entry for VID 0x123: ports 0, 2, 8, 10 (mbr=0x0505), untag 0, 8 (untag=0x0101), fid=5, ivl=true.
	wantW := EncodeCVLAN(0x0505, 0x0101, 5, true)
	for i := range uint16(4) {
		a.writeReg16(RegTableWriteData0+i, wantW[i])
	}
	a.writeReg16(RegTableAccessAddr, 0x0123)
	a.writeReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeCVLAN)

	// Clear write data registers and read back VID 0x123 via TABLE_ACCESS_CTRL (target=3, cmd=read).
	for i := range uint16(4) {
		a.writeReg16(RegTableWriteData0+i, 0)
	}
	a.writeReg16(RegTableAccessCtrl, TableTypeCVLAN)
	for i := range uint16(4) {
		a.readReg16ToXDATA(RegTableReadData0+i, 0x0010+2*i)
	}
	a.readReg16ToXDATA(RegTableAccessStatus, 0x0018)

	// Attempt an unmodeled indirect table read (ACL rule table type=1): must report unsupported and zero read data.
	a.writeReg16(RegTableAccessAddr, 0x0007)
	a.writeReg16(RegTableAccessCtrl, TableTypeACLRule)
	a.readReg16ToXDATA(RegTableReadData0, 0x001A)
	a.halt()

	tracker := soc.NewUnsupportedTracker(nil)
	h := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
	h.ASIC.unsupported = tracker
	h.step(2048)

	for i := range 4 {
		got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0010+2*i:])
		if got != wantW[i] {
			t.Fatalf("read data word %d = 0x%04X, want 0x%04X", i, got, wantW[i])
		}
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x0018:]); got != 0 {
		t.Fatalf("RegTableAccessStatus = 0x%04X, want 0", got)
	}
	if got := binary.BigEndian.Uint16(h.CPU.XDATA[0x001A:]); got != 0 {
		t.Fatalf("unmodeled table ReadData0 = 0x%04X, want 0", got)
	}
	mbr, untag, fid, ivl := h.ASIC.CVLANEntry(0x0123)
	if mbr != 0x0505 || untag != 0x0101 || fid != 5 || !ivl {
		t.Fatalf("CVLANEntry(0x123) = (0x%04X, 0x%04X, %d, %v)", mbr, untag, fid, ivl)
	}
	evs := tracker.Snapshot()
	if len(evs) != 1 || evs[0].Subsystem != "rtl8367-table" || !strings.Contains(evs[0].Key, "type=1") || !evs[0].HasCPU {
		t.Fatalf("unsupported tracker events = %+v", evs)
	}
}

func TestVLANForwardingFilteringAndEgressModes(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}

	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), SwitchMAC: swMAC}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := f.ASIC
	for p := range uint8(5) {
		f.SetPortAttached(p, true)
	}

	// Enable 802.1Q VLAN; configure:
	// - VID 100 (IVL=true): members = ports 0, 1, 2, 10(CPU); untag = port 1 only (ports 0, 2, CPU tagged)
	// - VID 200 (IVL=true): members = ports 1, 3, 10(CPU); untag = none
	a.WriteReg16(RegVLANCtrl, VLANCtrlEnableBit)
	a.WriteReg16(RegVLANIngress, 0x07FF)
	setCVLANViaRegBus(a, 100, (1<<0)|(1<<1)|(1<<2)|(1<<10), 1<<1, 1, true)
	setCVLANViaRegBus(a, 200, (1<<1)|(1<<3)|(1<<10), 0, 2, true)
	// Map port 0 -> MC[0]=100, port 1 -> MC[1]=100, port 2 -> MC[2]=100, port 3 -> MC[3]=200, CPU(10) -> MC[10]=100.
	setPortPVIDViaRegBus(a, 0, 0, 100)
	setPortPVIDViaRegBus(a, 1, 1, 100)
	setPortPVIDViaRegBus(a, 2, 2, 100)
	setPortPVIDViaRegBus(a, 3, 3, 200)
	setPortPVIDViaRegBus(a, 10, 10, 100)

	// 1. Untagged frame on port 0 classifies to PVID 100, floods to port 1 (untagged) and port 2 (tagged VID 100), not port 3/4.
	out := f.Ingress(0, makeEthFrame(macB, macA, 0x0800))
	if len(out) != 2 || out[0].Port != 1 || out[1].Port != 2 {
		t.Fatalf("VID 100 flood = %+v, want ports 1 and 2", out)
	}
	if binary.BigEndian.Uint16(out[0].Frame[12:14]) == 0x8100 {
		t.Fatalf("port 1 egress should be untagged, got ethertype=0x%04X", binary.BigEndian.Uint16(out[0].Frame[12:14]))
	}
	if binary.BigEndian.Uint16(out[1].Frame[12:14]) != 0x8100 || binary.BigEndian.Uint16(out[1].Frame[14:16]) != 100 {
		t.Fatalf("port 2 egress should be tagged VID 100, got hdr=%x", out[1].Frame[:18])
	}

	// 2. Priority-tagged frame (PCP=5, VID=0) on port 0 classifies to PVID 100 and preserves PCP bits on tagged egress port 2.
	out = f.Ingress(0, makeTaggedEthFrame(macB, macA, 0xA000, 0x0806))
	if len(out) != 2 || binary.BigEndian.Uint16(out[1].Frame[14:16]) != 0xA064 {
		t.Fatalf("priority-tag egress on port 2 TCI = 0x%04X, want 0xA064", binary.BigEndian.Uint16(out[1].Frame[14:16]))
	}

	// 3. Port 1 now tests all 3 AFT modes + ingress filtering before MAC learning:
	// - TaggedOnly rejects untagged frame without learning macC.
	setPortAFTViaRegBus(a, 1, fabric.AcceptTaggedOnly)
	if out := f.Ingress(1, makeEthFrame(macA, macC, 0x0800)); len(out) != 0 {
		t.Fatalf("AcceptTaggedOnly forwarded untagged frame: %+v", out)
	}
	if _, learned := f.Switch.macTable[fdbKey{mac: macC, scope: 100}]; learned {
		t.Fatal("AFT drop unexpectedly learned macC")
	}
	// - UntaggedOnly rejects tagged VID 200 frame without learning macC in VID 200.
	setPortAFTViaRegBus(a, 1, fabric.AcceptUntaggedOnly)
	if out := f.Ingress(1, makeTaggedEthFrame(macB, macC, 200, 0x0800)); len(out) != 0 {
		t.Fatalf("AcceptUntaggedOnly forwarded tagged frame: %+v", out)
	}
	if _, learned := f.Switch.macTable[fdbKey{mac: macC, scope: 200}]; learned {
		t.Fatal("AFT drop unexpectedly learned macC in VID 200")
	}
	// - AcceptAll accepts tagged VID 300 on port 4, but VLAN_INGRESS drops it because port 4 is not a member of VID 300.
	setPortAFTViaRegBus(a, 1, fabric.AcceptAll)
	if out := f.Ingress(4, makeTaggedEthFrame(macA, macC, 300, 0x0800)); len(out) != 0 {
		t.Fatalf("ingress filter allowed non-member VID 300: %+v", out)
	}
	if _, learned := f.Switch.macTable[fdbKey{mac: macC, scope: 300}]; learned {
		t.Fatal("ingress filter drop unexpectedly learned macC")
	}

	// 4. IVL separation: learning macA on port 3 in VID 200 leaves macA -> port 0 in VID 100 intact.
	f.Ingress(3, makeEthFrame(macB, macA, 0x0800))
	if out := f.Ingress(2, makeEthFrame(macA, macC, 0x0800)); len(out) != 1 || out[0].Port != 0 {
		t.Fatalf("IVL VID 100 unicast to macA = %+v, want [Port:0]", out)
	}

	// 5. Egress tag modes on port 2 (KeepFormat, Priority, RealKeepFormat, back to Original).
	// Untagged frame arrives on port 1 (PVID 100): KeepFormat keeps it untagged on port 2 despite untag=0.
	a.WriteReg16(RegPort0MiscCfg+(2<<5), uint16(EgressTagKeepFormat)<<PortMiscCfgEgressModeShift)
	out = f.Ingress(1, makeEthFrame(macA, macC, 0x0800))
	if len(out) != 1 || out[0].Port != 0 { // Known unicast goes to port 0; use unknown macB to hit port 2 flood
		t.Fatalf("expected forward to port 0, got %+v", out)
	}
	// Unicast macA is known on port 0, so temporarily set port 2 KeepFormat on known unicast from port 1 -> unknown macB -> port 0 + port 2.
	out = f.Ingress(1, makeEthFrame(macB, macC, 0x0800))
	if len(out) != 2 || binary.BigEndian.Uint16(out[1].Frame[12:14]) == 0x8100 {
		t.Fatalf("KeepFormat should keep untagged frame untagged on port 2: %+v", out)
	}
	// Priority mode emits VID 0 tag while preserving PCP=4.
	a.WriteReg16(RegPort0MiscCfg+(2<<5), uint16(EgressTagPriority)<<PortMiscCfgEgressModeShift)
	out = f.Ingress(0, makeTaggedEthFrame(macB, macA, 0x8064, 0x0800))
	if len(out) != 2 || binary.BigEndian.Uint16(out[1].Frame[14:16]) != 0x8000 {
		t.Fatalf("Priority mode TCI = 0x%04X, want 0x8000", binary.BigEndian.Uint16(out[1].Frame[14:16]))
	}
	// RealKeepFormat emits original ingress bytes verbatim (including VID 0 priority tag if incoming had it).
	a.WriteReg16(RegPort0MiscCfg+(2<<5), uint16(EgressTagRealKeepFormat)<<PortMiscCfgEgressModeShift)
	prioIn := makeTaggedEthFrame(macB, macA, 0xA000, 0x0800)
	out = f.Ingress(0, prioIn)
	if len(out) != 2 || binary.BigEndian.Uint16(out[1].Frame[14:16]) != 0xA000 {
		t.Fatalf("RealKeepFormat TCI = 0x%04X, want 0xA000", binary.BigEndian.Uint16(out[1].Frame[14:16]))
	}
	a.WriteReg16(RegPort0MiscCfg+(2<<5), 0)

	// 6. CPUTX honors untag/tag and soc.CPUTagKeep.
	taggedCPU := makeTaggedEthFrame(macA, swMAC, 100, 0x0800)
	// Without KEEP to port 1 (untag member): stripped.
	tx := f.CPUTX(taggedCPU, soc.CPUTag{PortMask: 1 << 1, Allow: false}, true)
	if len(tx) != 1 || binary.BigEndian.Uint16(tx[0].Frame[12:14]) == 0x8100 {
		t.Fatalf("CPUTX without KEEP to untag port 1 stayed tagged")
	}
	// With KEEP to port 1: stays tagged VID 100.
	tx = f.CPUTX(taggedCPU, soc.CPUTag{Flags: soc.CPUTagKeep, PortMask: 1 << 1, Allow: false}, true)
	if len(tx) != 1 || binary.BigEndian.Uint16(tx[0].Frame[14:16]) != 100 {
		t.Fatalf("CPUTX with KEEP did not preserve VID 100")
	}

	// 7. SVL test: two VLANs sharing fid=7 share one learned FDB scope.
	setCVLANViaRegBus(a, 10, (1<<0)|(1<<1)|(1<<2), 0, 7, false)
	setCVLANViaRegBus(a, 20, (1<<0)|(1<<1)|(1<<2), 0, 7, false)
	svlMAC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x77}
	f.Ingress(0, makeTaggedEthFrame(macB, svlMAC, 10, 0x0800))
	out = f.Ingress(2, makeTaggedEthFrame(svlMAC, macC, 20, 0x0800))
	if len(out) != 1 || out[0].Port != 0 {
		t.Fatalf("SVL cross-VID unicast = %+v, want [Port:0]", out)
	}
}

func TestPortIsolationAndReset(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), SwitchMAC: swMAC}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := f.ASIC
	for p := range uint8(3) {
		f.SetPortAttached(p, true)
		if got := a.PortIsolationMask(p); got != PortIsolationDefault {
			t.Fatalf("initial PortIsolationMask(%d) = 0x%04X, want 0x%04X", p, got, PortIsolationDefault)
		}
	}

	// MTU / Port-Based VLAN (VLAN_CTRL=0): port 0 and port 1 can only reach uplink port 2 + CPU (10), not each other.
	a.WriteReg16(RegPortIsolationBase+0, (1<<2)|(1<<10))
	a.WriteReg16(RegPortIsolationBase+1, (1<<2)|(1<<10))
	a.WriteReg16(RegPortIsolationBase+2, (1<<0)|(1<<1)|(1<<10))

	// Learn macA on port 0, macB on port 1.
	f.Ingress(1, makeEthFrame(bcastMAC, macB, 0x0806))
	out := f.Ingress(0, makeEthFrame(bcastMAC, macA, 0x0806))
	if len(out) != 2 || out[0].Port != 10 || out[1].Port != 2 {
		t.Fatalf("isolated port 0 broadcast = %+v, want [10, 2]", out)
	}
	// Known unicast from port 0 -> macB (port 1) must drop instead of flooding to port 2.
	if out := f.Ingress(0, makeEthFrame(macB, macA, 0x0800)); len(out) != 0 {
		t.Fatalf("isolated unicast 0 -> 1 leaked: %+v", out)
	}
	// Uplink port 2 -> macA (port 0) and macB (port 1) succeeds.
	if out := f.Ingress(2, makeEthFrame(macA, macC, 0x0800)); len(out) != 1 || out[0].Port != 0 {
		t.Fatalf("uplink 2 -> 0 failed: %+v", out)
	}
	// Isolating port 1 from CPU prevents SwitchMAC trap.
	a.WriteReg16(RegPortIsolationBase+1, 1<<2)
	if out := f.Ingress(1, makeEthFrame(swMAC, macB, 0x0800)); len(out) != 0 {
		t.Fatalf("CPU-isolated port 1 trapped SwitchMAC: %+v", out)
	}

	// Reset restores PortIsolationDefault (0x07FF) and clears CVLAN table + FDB.
	setCVLANViaRegBus(a, 50, 0x0003, 0, 0, true)
	f.Reset()
	if got := a.PortIsolationMask(0); got != PortIsolationDefault {
		t.Fatalf("post-Reset PortIsolationMask(0) = 0x%04X, want 0x%04X", got, PortIsolationDefault)
	}
	if mbr, _, _, _ := a.CVLANEntry(50); mbr != 0 {
		t.Fatalf("post-Reset CVLANEntry(50) mbr = 0x%04X, want 0", mbr)
	}
}
