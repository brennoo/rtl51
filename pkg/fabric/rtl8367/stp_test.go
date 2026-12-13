package rtl8367

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func egressPortMask(out []soc.Egress) uint16 {
	var m uint16
	for _, e := range out {
		m |= 1 << e.Port
	}
	return m
}

func TestRMARegForIndexMapping(t *testing.T) {
	wantOffset := map[uint8]uint16{
		0x00: 0x00, 0x01: 0x01, 0x02: 0x02, 0x03: 0x03,
		0x04: 0x04, 0x05: 0x04, 0x06: 0x04, 0x07: 0x04,
		0x08: 0x08, 0x09: 0x04, 0x0A: 0x04, 0x0B: 0x04,
		0x0C: 0x04, 0x0D: 0x0D, 0x0E: 0x0E, 0x0F: 0x04,
		0x10: 0x10, 0x11: 0x11, 0x12: 0x12,
		0x13: 0x13, 0x14: 0x13, 0x15: 0x13, 0x16: 0x13, 0x17: 0x13,
		0x18: 0x18, 0x19: 0x13, 0x1A: 0x1A,
		0x1B: 0x13, 0x1C: 0x13, 0x1D: 0x13, 0x1E: 0x13, 0x1F: 0x13,
		0x20: 0x20, 0x21: 0x21,
	}
	for xx := uint8(0x22); xx <= 0x2F; xx++ {
		wantOffset[xx] = 0x22
	}
	for xx := range uint8(0x30) {
		got, ok := RMARegForIndex(xx)
		if !ok || got != RegRMACtrl00+wantOffset[xx] {
			t.Fatalf("RMARegForIndex(%#02x) = (%#04x, %v), want (%#04x, true)", xx, got, ok, RegRMACtrl00+wantOffset[xx])
		}
	}
	if got, ok := RMARegForIndex(0x30); ok {
		t.Fatalf("RMARegForIndex(0x30) = (%#04x, true), want false", got)
	}
}

func TestSTPStatesAndBPDUBypass(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	a := NewASIC(ChipIDRTL8370B)
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)
	a.SetPortAttached(7, true)
	sw := NewSwitch(a)

	// Default MSTI 0 puts all ports in STPForwarding and traps BPDUs.
	if got := a.STPState(0); got != fabric.STPForwarding {
		t.Fatalf("default STPState(0) = %v, want forwarding", got)
	}
	if reg, shift := MSTI0RegAndShift(8); reg != RegMSTI0Ctrl1 || shift != 0 {
		t.Fatalf("MSTI0RegAndShift(8) = (%#04x, %d), want (%#04x, 0)", reg, shift, RegMSTI0Ctrl1)
	}
	if got := a.STPState(8); got != fabric.STPForwarding {
		t.Fatalf("default STPState(8) = %v, want forwarding", got)
	}
	a.WriteReg16(RegMSTI0Ctrl1, (a.ReadReg16(RegMSTI0Ctrl1)&^0x3)|uint16(fabric.STPBlocking))
	if got := a.STPState(8); got != fabric.STPBlocking {
		t.Fatalf("RegMSTI0Ctrl1 STPState(8) = %v, want blocking", got)
	}
	bpdu := makeEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}, macB, 0x0026)
	if got := egressPortMask(sw.Ingress(1, bpdu)); got != 1<<a.cpuPort {
		t.Fatalf("default BPDU egress = %#x, want CPU", got)
	}

	// Disabled & Blocking drop traffic without learning, while trapping BPDUs and dropping LACP.
	lacp := makeEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02}, macB, 0x8809)
	a.WriteReg16(RegRMACtrl00+0x02, uint16(fabric.RMATrap)<<regmap.RTL8367RMAOpShift)
	for _, st := range []fabric.STPState{fabric.STPDisabled, fabric.STPBlocking} {
		a.SetSTPState(1, st)
		if out := sw.Ingress(1, makeEthFrame(bcastMAC, macB, 0x0806)); len(out) != 0 {
			t.Fatalf("%v port forwarded broadcast: %+v", st, out)
		}
		if _, ok := a.LookupL2Unicast(macB, 0, 0, false); ok {
			t.Fatalf("%v port must not learn SA", st)
		}
		if got := egressPortMask(sw.Ingress(1, bpdu)); got != 1<<a.cpuPort {
			t.Fatalf("%v BPDU egress = %#x, want CPU", st, got)
		}
		if out := sw.Ingress(1, lacp); len(out) != 0 {
			t.Fatalf("%v port did not drop non-BPDU LACP frame: %+v", st, out)
		}
	}

	// Learning state learns SA and traps BPDU, but drops data forwarding.
	a.SetSTPState(1, fabric.STPLearning)
	if out := sw.Ingress(1, makeEthFrame(bcastMAC, macB, 0x0806)); len(out) != 0 {
		t.Fatalf("learning port forwarded data: %+v", out)
	}
	if rec, ok := a.LookupL2Unicast(macB, 0, 0, false); !ok || l2EntryPort(rec) != 1 {
		t.Fatalf("learning port did not learn macB on port 1 (ok=%v)", ok)
	}
	if got := egressPortMask(sw.Ingress(1, bpdu)); got != 1<<a.cpuPort {
		t.Fatalf("learning BPDU egress = %#x, want CPU", got)
	}

	// Known unicast toward a non-forwarding destination (on port 1) must drop, not flood to port 7.
	if out := sw.Ingress(0, makeEthFrame(macB, macA, 0x0800)); len(out) != 0 {
		t.Fatalf("unicast to learning port 1 egressed/flooded: %+v", out)
	}

	// MSTI 0 control in RegMSTI0Ctrl0 gates front port 7 as well.
	a.SetSTPState(7, fabric.STPBlocking)
	if got := egressPortMask(sw.Ingress(0, makeEthFrame(bcastMAC, macA, 0x0806))); got != 1<<a.cpuPort {
		t.Fatalf("broadcast should skip blocked port 7 and only reach CPU, got %#x", got)
	}
	a.SetSTPState(7, fabric.STPForwarding)
	if got := egressPortMask(sw.Ingress(0, makeEthFrame(bcastMAC, macA, 0x0806))); got != (1<<a.cpuPort)|(1<<7) {
		t.Fatalf("broadcast after unblocking port 7 = %#x, want CPU+7", got)
	}

	// CPUTX ALLOW=0 transmits BPDUs out blocking port 1; ALLOW=1 & untagged gate by ForwardingMask.
	if got := egressPortMask(sw.CPUTX(bpdu, soc.CPUTag{Allow: false, PortMask: 1 << 1}, true)); got != 1<<1 {
		t.Fatalf("CPUTX ALLOW=0 to learning port 1 = %#x, want port 1", got)
	}
	if out := sw.CPUTX(bpdu, soc.CPUTag{Allow: true, PortMask: 1 << 1}, true); len(out) != 0 {
		t.Fatalf("CPUTX ALLOW=1 to learning port 1 should drop, got %+v", out)
	}
	if out := sw.CPUTX(makeEthFrame(macB, macA, 0x0800), soc.CPUTag{}, false); len(out) != 0 {
		t.Fatalf("untagged CPUTX unicast to learning port 1 should drop, got %+v", out)
	}
	if got := egressPortMask(sw.CPUTX(makeEthFrame(bcastMAC, macA, 0x0806), soc.CPUTag{}, false)); got != (1<<0)|(1<<7) {
		t.Fatalf("untagged CPUTX flood = %#x, want forwarding ports 0+7", got)
	}
}

func TestRMAActionsAndLeakyKeepFlags(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}

	a := NewASIC(ChipIDRTL8367C)
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)
	a.SetPortAttached(2, true)
	sw := NewSwitch(a)

	lacp := makeEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02}, macA, 0x8809)
	cdp := makeEthFrame([6]byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCC}, macA, 0x2000)
	csstp := makeEthFrame([6]byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCD}, macA, 0x010B)
	lldp := makeEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x0E}, macA, 0x88CC)

	// Trap (op=1 at bits [8:7]) sends only to CPU.
	a.WriteReg16(RegRMACtrl00+0x02, uint16(fabric.RMATrap)<<regmap.RTL8367RMAOpShift)
	if got := egressPortMask(sw.Ingress(0, lacp)); got != 1<<a.cpuPort {
		t.Fatalf("LACP RMATrap egress = %#x, want CPU", got)
	}

	// Drop (op=2 at bits [8:7]) drops cleanly.
	a.WriteReg16(RegRMACtrlCDP, uint16(fabric.RMADrop)<<regmap.RTL8367RMAOpShift)
	if out := sw.Ingress(0, cdp); len(out) != 0 {
		t.Fatalf("CDP RMADrop egress = %+v, want nil", out)
	}

	// Forward (op=0) floods front ports AND copies to CPU.
	a.WriteReg16(RegRMACtrlCSSTP, uint16(fabric.RMAForward)<<regmap.RTL8367RMAOpShift)
	if got := egressPortMask(sw.Ingress(0, csstp)); got != (1<<a.cpuPort)|(1<<1)|(1<<2) {
		t.Fatalf("CSSTP RMAForward egress = %#x, want CPU+1+2", got)
	}

	// ForwardNoCPU (op=3) floods front ports WITHOUT CPU copy.
	a.WriteReg16(RegRMACtrlCSSTP, uint16(fabric.RMAForwardNoCPU)<<regmap.RTL8367RMAOpShift)
	if got := egressPortMask(sw.Ingress(0, csstp)); got != (1<<1)|(1<<2) {
		t.Fatalf("CSSTP RMAForwardNoCPU egress = %#x, want 1+2 only", got)
	}

	// LLDP dedicated register vs 0x080E fallback toggled by RegRMALLDPEn bit 0.
	a.WriteReg16(RegRMACtrl00+0x0E, uint16(fabric.RMADrop)<<regmap.RTL8367RMAOpShift)
	a.WriteReg16(RegRMACtrlLLDP, uint16(fabric.RMATrap)<<regmap.RTL8367RMAOpShift)
	if out := sw.Ingress(0, lldp); len(out) != 0 {
		t.Fatalf("LLDP with LLDP_EN=0 should use 0x080E (drop), got %+v", out)
	}
	a.WriteReg16(RegRMALLDPEn, regmap.RTL8367RMALLDPEnBit)
	if got := egressPortMask(sw.Ingress(0, lldp)); got != 1<<a.cpuPort {
		t.Fatalf("LLDP with LLDP_EN=1 should use 0x0832 (trap), got %#x", got)
	}

	// portiso_leaky, vlan_leaky, and keep_format.
	a.WriteReg16(RegVLANCtrl, regmap.RTL8367VLANCtrlEnableBit)
	a.WriteReg16(RegVLANIngress, 1<<0)
	setCVLANViaRegBus(a, 1, (1<<0)|(1<<1), (1<<0)|(1<<1), 0, false) // port 2 not in VLAN 1; port 0..1 untag
	a.WriteReg16(RegPortIsolationBase+0, (1<<0)|(1<<a.cpuPort))     // port 0 isolated from front ports

	// Tagged RMA frame arriving on port 0: without leaky bits, isolation/VLAN restrict to CPU only.
	taggedRMA := makeTaggedEthFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x03}, macA, 1, 0x8808)
	a.WriteReg16(RegRMACtrl00+0x03, uint16(fabric.RMAForwardNoCPU)<<regmap.RTL8367RMAOpShift)
	if out := sw.Ingress(0, taggedRMA); len(out) != 0 {
		t.Fatalf("non-leaky RMAForwardNoCPU under isolation/VLAN should drop, got %+v", out)
	}

	// Enable portiso_leaky + vlan_leaky + keep_format: reaches ports 1+2 and preserves 802.1Q tag on untag port 1.
	a.WriteReg16(RegRMACtrl00+0x03,
		(uint16(fabric.RMAForwardNoCPU)<<regmap.RTL8367RMAOpShift)|
			regmap.RTL8367RMAPortIsoLeakyBit|
			regmap.RTL8367RMAVLANLeakyBit|
			regmap.RTL8367RMAKeepFormatBit)
	out := sw.Ingress(0, taggedRMA)
	if got := egressPortMask(out); got != (1<<1)|(1<<2) {
		t.Fatalf("leaky RMAForwardNoCPU egress = %#x, want 1+2", got)
	}
	for _, eg := range out {
		if len(eg.Frame) != len(taggedRMA) || eg.Frame[12] != 0x81 || eg.Frame[13] != 0x00 {
			t.Fatalf("keep_format port %d frame modified VLAN tag: %x", eg.Port, eg.Frame[:18])
		}
	}
}
