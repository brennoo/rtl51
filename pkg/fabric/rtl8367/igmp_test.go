package rtl8367

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func makeIGMPPacket(dst, src [6]byte, sip, dip [4]byte, igmpPayload []byte) []byte {
	f := make([]byte, max(60, 14+20+len(igmpPayload)))
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	f[14] = 0x45
	binary.BigEndian.PutUint16(f[16:18], uint16(20+len(igmpPayload)))
	f[23] = 2 // IGMP
	copy(f[26:30], sip[:])
	copy(f[30:34], dip[:])
	copy(f[34:], igmpPayload)
	return f
}

func makeUDPMCastPacket(dst, src [6]byte, sip, dip [4]byte) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	f[14] = 0x45
	f[23] = 17
	copy(f[26:30], sip[:])
	copy(f[30:34], dip[:])
	return f
}

func makeMLDReportPacket(dst, src [6]byte, hopByHop bool, icmpType byte) []byte {
	hdr := 40
	hbh := 0
	if hopByHop {
		hbh = 8
	}
	f := make([]byte, 14+hdr+hbh+24)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x86DD)
	l3 := f[14:]
	l3[0] = 0x60
	binary.BigEndian.PutUint16(l3[4:6], uint16(hbh+24))
	off := 40
	if hopByHop {
		l3[6] = 0
		l3[off] = 58
		off += 8
	} else {
		l3[6] = 58
	}
	l3[off] = icmpType
	return f
}

func TestIGMPPortCtrlRegAndActions(t *testing.T) {
	if got := IGMPPortCtrlReg(0); got != 0x1C05 {
		t.Fatalf("IGMPPortCtrlReg(0) = %#04x, want 0x1C05", got)
	}
	if got := IGMPPortCtrlReg(7); got != 0x1C0C {
		t.Fatalf("IGMPPortCtrlReg(7) = %#04x, want 0x1C0C", got)
	}
	if got := IGMPPortCtrlReg(8); got != 0x1CB0 {
		t.Fatalf("IGMPPortCtrlReg(8) = %#04x, want 0x1CB0", got)
	}
	if got := IGMPPortCtrlReg(10); got != 0x1CB2 {
		t.Fatalf("IGMPPortCtrlReg(10) = %#04x, want 0x1CB2", got)
	}

	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	mcastMAC := [6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}
	mldMAC := [6]byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x01}
	sip := [4]byte{192, 168, 0, 10}
	dip := [4]byte{239, 1, 2, 3}

	a := NewASIC(ChipIDRTL8370B)
	for _, p := range []uint8{0, 1, 2} {
		a.SetPortAttached(p, true)
	}
	sw := NewSwitch(a)

	igmpV2 := makeIGMPPacket(mcastMAC, macA, sip, dip, []byte{0x16, 0, 0, 0, 239, 1, 2, 3})
	igmpV3 := makeIGMPPacket(mcastMAC, macA, sip, dip, make([]byte, 12))
	igmpV3[34] = 0x22
	mldV1 := makeMLDReportPacket(mldMAC, macA, true, 131)

	// Firmware default 0x016A: IGMPv1/v2/v3 = Trap (2), MLDv1/v2 = Flood (1).
	a.WriteReg16(IGMPPortCtrlReg(0), 0x016A)
	out := sw.Ingress(0, igmpV2)
	if len(out) != 1 || out[0].Port != a.cpuPort || !bytes.Equal(out[0].Frame, igmpV2) {
		t.Fatalf("IGMPv2 trap under 0x016A = %+v, want CPU copy", out)
	}
	if got := egressPortMask(sw.Ingress(0, igmpV3)); got != 1<<a.cpuPort {
		t.Fatalf("IGMPv3 trap under 0x016A = %#x, want CPU", got)
	}
	if got := egressPortMask(sw.Ingress(0, mldV1)); got != (1<<1)|(1<<2) {
		t.Fatalf("MLDv1 flood under 0x016A = %#x, want 1+2", got)
	}

	// Set MLDv1 Drop, then Flood/ASIC on IGMPv2.
	a.SetIGMPAction(0, fabric.MLDv1, fabric.IGMPActionDrop)
	if out := sw.Ingress(0, mldV1); len(out) != 0 {
		t.Fatalf("MLDv1 drop = %+v, want nil", out)
	}
	a.SetIGMPAction(0, fabric.IGMPv2, fabric.IGMPActionDrop)
	if out := sw.Ingress(0, igmpV2); len(out) != 0 {
		t.Fatalf("IGMPv2 drop = %+v, want nil", out)
	}
	a.SetIGMPAction(0, fabric.IGMPv2, fabric.IGMPActionASIC)
	if got := egressPortMask(sw.Ingress(0, igmpV2)); got != (1<<1)|(1<<2) {
		t.Fatalf("IGMPv2 ASIC mode fallthrough = %#x, want flood 1+2", got)
	}
}

func TestIPMCv4L2MCLUTAndUnknownFloodControls(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	ipmcMAC := [6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}
	l2OnlyMAC := [6]byte{0x01, 0x00, 0x5E, 0x09, 0x09, 0x09}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	sip1 := [4]byte{10, 0, 0, 1}
	sip2 := [4]byte{10, 0, 0, 2}
	dip := [4]byte{239, 1, 2, 3}

	a := NewASIC(ChipIDRTL8370B)
	for _, p := range []uint8{0, 1, 2, 3} {
		a.SetPortAttached(p, true)
	}
	sw := NewSwitch(a)

	// Install wildcard (*, 239.1.2.3) -> ports {1, CPU} and exact (10.0.0.1, 239.1.2.3) -> {2, 3}.
	if st := writeL2ViaTableCtrl(a, EncodeIPMCv4([4]byte{}, dip, (1<<1)|(1<<a.cpuPort))); st&TableStatusHitBit == 0 {
		t.Fatalf("wildcard IPMCv4 write failed: %#04x", st)
	}
	if st := writeL2ViaTableCtrl(a, EncodeIPMCv4(sip1, dip, (1<<2)|(1<<3))); st&TableStatusHitBit == 0 {
		t.Fatalf("exact IPMCv4 write failed: %#04x", st)
	}
	if got := egressPortMask(sw.Ingress(0, makeUDPMCastPacket(ipmcMAC, macA, sip1, dip))); got != (1<<2)|(1<<3) {
		t.Fatalf("exact IPMCv4 hit = %#x, want 2+3", got)
	}
	if got := egressPortMask(sw.Ingress(0, makeUDPMCastPacket(ipmcMAC, macA, sip2, dip))); got != (1<<1)|(1<<a.cpuPort) {
		t.Fatalf("wildcard IPMCv4 hit = %#x, want 1+CPU", got)
	}
	// CPUTX ALLOW=1 honors IPMCv4 lookup.
	if got := egressPortMask(sw.CPUTX(makeUDPMCastPacket(ipmcMAC, macA, sip1, dip), soc.CPUTag{Allow: true, PortMask: 0x00FF}, true)); got != (1<<2)|(1<<3) {
		t.Fatalf("CPUTX ALLOW=1 IPMCv4 hit = %#x, want 2+3", got)
	}
	// Delete exact entry with mbr=0 -> falls back to wildcard.
	writeL2ViaTableCtrl(a, EncodeIPMCv4(sip1, dip, 0))
	if got := egressPortMask(sw.Ingress(0, makeUDPMCastPacket(ipmcMAC, macA, sip1, dip))); got != (1<<1)|(1<<a.cpuPort) {
		t.Fatalf("post-delete IPMCv4 fallback = %#x, want wildcard 1+CPU", got)
	}

	// L2MC LUT lookup (with SVL).
	writeL2ViaTableCtrl(a, EncodeL2Multicast(l2OnlyMAC, 0, 0, false, 1<<3))
	if got := egressPortMask(sw.Ingress(0, makeEthFrame(l2OnlyMAC, macA, 0x88B5))); got != 1<<3 {
		t.Fatalf("L2MC hit = %#x, want port 3", got)
	}

	// Unknown MC behaviors on non-LUT IPv4 MC / IPv6 MC / L2 MC (without breaking RMA).
	unknIP4 := makeUDPMCastPacket([6]byte{0x01, 0x00, 0x5E, 0x02, 0x02, 0x02}, macA, sip1, [4]byte{239, 2, 2, 2})
	unknIP6 := makeEthFrame([6]byte{0x33, 0x33, 0x00, 0x00, 0x00, 0xFB}, macA, 0x86DD)
	unknL2 := makeEthFrame([6]byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55}, macA, 0x88B5)

	a.WriteReg16(RegUnknIP4MCBehavior0, uint16(UnknMCDrop))
	if out := sw.Ingress(0, unknIP4); len(out) != 0 {
		t.Fatalf("UnknMCDrop IPv4 MC = %+v, want nil", out)
	}
	a.WriteReg16(RegUnknIP6MCBehavior0, uint16(UnknMCTrap))
	if got := egressPortMask(sw.Ingress(0, unknIP6)); got != 1<<a.cpuPort {
		t.Fatalf("UnknMCTrap IPv6 MC = %#x, want CPU", got)
	}
	a.WriteReg16(RegUnknL2MCBehavior0, uint16(UnknMCDropExcludeRMA))
	if out := sw.Ingress(0, unknL2); len(out) != 0 {
		t.Fatalf("UnknMCDropExcludeRMA L2 MC = %+v, want nil", out)
	}
	// RMA still obeys evalRMA even with unknown L2 MC dropped.
	if got := egressPortMask(sw.Ingress(0, makeEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}, macA, 0x0026))); got != 1<<a.cpuPort {
		t.Fatalf("RMA BPDU under UnknMCDropExcludeRMA = %#x, want CPU", got)
	}

	// Reset unknown behaviors to flood and test global unknown-UC, unknown-MC, and broadcast masks.
	a.WriteReg16(RegUnknIP4MCBehavior0, uint16(UnknMCFlood))
	a.WriteReg16(RegUnknUCFloodMask, 1<<1)
	a.WriteReg16(RegUnknMCFloodMask, 1<<2)
	a.WriteReg16(RegBCFloodMask, 1<<3) // CPU bit omitted (like firmware 0x00FF): CPU still receives via cpuAllowed.

	if got := egressPortMask(sw.Ingress(0, makeEthFrame([6]byte{0x02, 0, 0, 0, 0, 0x99}, macA, 0x0800))); got != 1<<1 {
		t.Fatalf("RegUnknUCFloodMask = %#x, want port 1 only", got)
	}
	if got := egressPortMask(sw.Ingress(0, unknIP4)); got != 1<<2 {
		t.Fatalf("RegUnknMCFloodMask = %#x, want port 2 only", got)
	}
	if got := egressPortMask(sw.Ingress(0, makeEthFrame(bcastMAC, macA, 0x0806))); got != (1<<3)|(1<<a.cpuPort) {
		t.Fatalf("RegBCFloodMask + cpuAllowed = %#x, want port 3 + CPU", got)
	}
}

func TestIPMCv4RouterAlertOptionsAndBadIHL(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	ipmcMAC := [6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}
	sip1 := [4]byte{10, 0, 0, 1}
	dip := [4]byte{239, 1, 2, 3}

	a := NewASIC(ChipIDRTL8370B)
	for _, p := range []uint8{0, 1, 2, 3} {
		a.SetPortAttached(p, true)
	}
	sw := NewSwitch(a)

	a.SetIGMPAction(0, fabric.IGMPv2, fabric.IGMPActionFlood)
	writeL2ViaTableCtrl(a, EncodeIPMCv4([4]byte{}, dip, 1<<1))
	writeL2ViaTableCtrl(a, EncodeIPMCv4(sip1, dip, 1<<2))

	// IHL=6 (24-byte IPv4 header with Router Alert option 94 04 00 00 before L4 IGMP payload).
	f := make([]byte, 60)
	copy(f[0:6], ipmcMAC[:])
	copy(f[6:12], macA[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	f[14] = 0x46
	binary.BigEndian.PutUint16(f[16:18], 32)
	f[23] = 2
	copy(f[26:30], sip1[:])
	copy(f[30:34], dip[:])
	copy(f[34:38], []byte{0x94, 0x04, 0x00, 0x00})
	f[38] = 0x16
	copy(f[42:46], dip[:])

	if got := egressPortMask(sw.Ingress(0, f)); got != 1<<2 {
		t.Fatalf("IHL=6 IGMPv2 IPMCv4 lookup = %#x, want port 2", got)
	}

	// Malformed IHL=4 must not match IPMCv4 (falls back to unknown multicast flood).
	bad := makeUDPMCastPacket(ipmcMAC, macA, sip1, dip)
	bad[14] = 0x44
	if got := egressPortMask(sw.Ingress(0, bad)); got != (1<<1)|(1<<2)|(1<<3) {
		t.Fatalf("IHL=4 malformed IPv4 packet = %#x, want unknown-MC flood 1+2+3", got)
	}
}

func TestCPUTXFloodMasksAndUnknownMCBehavior(t *testing.T) {
	macSw := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	unknUC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x99}
	unknIP4MAC := [6]byte{0x01, 0x00, 0x5E, 0x02, 0x02, 0x02}
	unknL2MAC := [6]byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55}
	rmaL2MAC := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x0E}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	a := NewASIC(ChipIDRTL8370B)
	for _, p := range []uint8{0, 1, 2} {
		a.SetPortAttached(p, true)
	}
	sw := NewSwitch(a)

	a.WriteReg16(RegUnknUCFloodMask, 1<<1)
	a.WriteReg16(RegUnknMCFloodMask, 1<<2)
	a.WriteReg16(RegBCFloodMask, 1<<0)

	ip4Pkt := makeUDPMCastPacket(unknIP4MAC, macSw, [4]byte{10, 0, 0, 1}, [4]byte{239, 2, 2, 2})
	ucPkt := makeEthFrame(unknUC, macSw, 0x0800)
	bcPkt := makeEthFrame(bcastMAC, macSw, 0x0806)
	allowAll := soc.CPUTag{Allow: true, PortMask: 0x00FF}

	for name, tagged := range map[string]bool{"untagged": false, "allow1": true} {
		tag := soc.CPUTag{}
		if tagged {
			tag = allowAll
		}
		if got := egressPortMask(sw.CPUTX(ucPkt, tag, tagged)); got != 1<<1 {
			t.Fatalf("%s CPUTX unknown UC = %#x, want port 1", name, got)
		}
		if got := egressPortMask(sw.CPUTX(ip4Pkt, tag, tagged)); got != 1<<2 {
			t.Fatalf("%s CPUTX unknown MC = %#x, want port 2", name, got)
		}
		if got := egressPortMask(sw.CPUTX(bcPkt, tag, tagged)); got != 1<<0 {
			t.Fatalf("%s CPUTX broadcast = %#x, want port 0", name, got)
		}
	}

	// ALLOW=0 bypasses FloodMask and UnknownMCBehavior.
	directTag := soc.CPUTag{Allow: false, PortMask: (1 << 0) | (1 << 2)}
	if got := egressPortMask(sw.CPUTX(ucPkt, directTag, true)); got != (1<<0)|(1<<2) {
		t.Fatalf("ALLOW=0 direct UC = %#x, want 0+2", got)
	}

	cpuShift := uint16(2 * (a.cpuPort & 7))
	a.WriteReg16(RegUnknIP4MCBehavior0+uint16(a.cpuPort>>3), uint16(UnknMCDrop)<<cpuShift)
	if out := sw.CPUTX(ip4Pkt, soc.CPUTag{}, false); len(out) != 0 {
		t.Fatalf("untagged CPUTX UnknMCDrop = %+v, want nil", out)
	}
	if out := sw.CPUTX(ip4Pkt, allowAll, true); len(out) != 0 {
		t.Fatalf("ALLOW=1 CPUTX UnknMCDrop = %+v, want nil", out)
	}
	if got := egressPortMask(sw.CPUTX(ip4Pkt, directTag, true)); got != (1<<0)|(1<<2) {
		t.Fatalf("ALLOW=0 direct MC under UnknMCDrop = %#x, want 0+2", got)
	}

	// UnknMCTrap on CPU port drops instead of looping back to CPU, while RMA still floods.
	l2Reg := uint16(RegUnknL2MCBehavior0)
	if a.cpuPort >= 8 {
		l2Reg = RegUnknL2MCBehavior1
	}
	a.WriteReg16(l2Reg, uint16(UnknMCTrap)<<cpuShift)
	if out := sw.CPUTX(makeEthFrame(unknL2MAC, macSw, 0x88B5), allowAll, true); len(out) != 0 {
		t.Fatalf("ALLOW=1 CPUTX UnknMCTrap = %+v, want nil", out)
	}
	a.WriteReg16(RegRMACtrlLLDP, 0) // Forward RMA
	if got := egressPortMask(sw.CPUTX(makeEthFrame(rmaL2MAC, macSw, 0x88CC), allowAll, true)); got != (1<<0)|(1<<1)|(1<<2) {
		t.Fatalf("ALLOW=1 CPUTX RMA under UnknMCTrap = %#x, want 0+1+2", got)
	}
}

func TestLookupIPMCv4SinglePassPrefersExactOverWildcard(t *testing.T) {
	sip1 := [4]byte{10, 0, 0, 1}
	sip2 := [4]byte{10, 0, 0, 2}
	dip := [4]byte{239, 5, 6, 7}

	// Order 1: wildcard in lower slot than exact.
	a := NewASIC(ChipIDRTL8370B)
	a.putL2(0, EncodeIPMCv4([4]byte{}, dip, 1<<1))
	a.putL2(1, EncodeIPMCv4(sip1, dip, 1<<2))
	if rec, ok := a.LookupIPMCv4(sip1, dip); !ok || l2McastMask(rec) != 1<<2 {
		t.Fatalf("LookupIPMCv4(exact, slot1) = (%#x, %v), want port 2", l2McastMask(rec), ok)
	}
	if rec, ok := a.LookupIPMCv4(sip2, dip); !ok || l2McastMask(rec) != 1<<1 {
		t.Fatalf("LookupIPMCv4(wild fallback) = (%#x, %v), want port 1", l2McastMask(rec), ok)
	}

	// Order 2: exact in lower slot than wildcard.
	b := NewASIC(ChipIDRTL8370B)
	b.putL2(0, EncodeIPMCv4(sip1, dip, 1<<2))
	b.putL2(1, EncodeIPMCv4([4]byte{}, dip, 1<<1))
	if rec, ok := b.LookupIPMCv4(sip1, dip); !ok || l2McastMask(rec) != 1<<2 {
		t.Fatalf("LookupIPMCv4(exact, slot0) = (%#x, %v), want port 2", l2McastMask(rec), ok)
	}
	if rec, ok := b.LookupIPMCv4(sip2, dip); !ok || l2McastMask(rec) != 1<<1 {
		t.Fatalf("LookupIPMCv4(wild fallback, slot1) = (%#x, %v), want port 1", l2McastMask(rec), ok)
	}
}
