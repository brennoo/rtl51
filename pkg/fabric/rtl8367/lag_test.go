package rtl8367

import (
	"math/bits"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func TestTrunkRegisterSliceLayout(t *testing.T) {
	a67 := NewASIC(ChipIDRTL8367C) // front ports 0..4 (0x001F)
	a67.SetTrunkMembers(0, 0x000F)
	a67.SetTrunkMembers(1, 0x00F0) // only port 4 is valid on RTL8367C
	a67.SetTrunkMembers(2, 0x0F00) // no ports 8..10 on RTL8367C
	if got := a67.TrunkMembers(0); got != 0x000F {
		t.Fatalf("RTL8367C TrunkMembers(0) = %#x, want 0x000f", got)
	}
	if got := a67.TrunkMembers(1); got != 0x0010 {
		t.Fatalf("RTL8367C TrunkMembers(1) = %#x, want 0x0010", got)
	}
	if got := a67.TrunkMembers(2); got != 0 {
		t.Fatalf("RTL8367C TrunkMembers(2) = %#x, want 0", got)
	}
	if got := a67.TrunkMembers(3); got != 0 {
		t.Fatalf("TrunkMembers(3) = %#x, want 0", got)
	}

	a70 := NewASIC(ChipIDRTL8370B) // front ports 0..7 (0x00FF)
	a70.WriteReg16(RegPortTrunkGroupMask, 0x0765)
	if got := a70.TrunkMembers(0); got != 0x0005 {
		t.Fatalf("RTL8370B TrunkMembers(0) = %#x, want 0x0005", got)
	}
	if got := a70.TrunkMembers(1); got != 0x0060 {
		t.Fatalf("RTL8370B TrunkMembers(1) = %#x, want 0x0060", got)
	}
	if got := a70.TrunkMembers(2); got != 0 {
		t.Fatalf("RTL8370B TrunkMembers(2) = %#x, want 0", got)
	}
}

func TestStaticLAGAndLACP(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	a := NewASIC(ChipIDRTL8370B)
	for _, p := range []uint8{1, 2, 4, 5} {
		a.SetPortAttached(p, true)
	}
	sw := NewSwitch(a)

	// Configure dual trunk groups: Group 0 = {1, 2} and Group 1 = {4, 5}, hashing SMAC+DMAC+L3+L4.
	a.SetTrunkMembers(0, (1<<1)|(1<<2))
	a.SetTrunkMembers(1, (1<<4)|(1<<5))
	a.WriteReg16(RegPortTrunkCtrl, uint16(fabric.LAGHashAll&^fabric.LAGHashSPA))
	const lag0 = uint16((1 << 1) | (1 << 2))
	const lag1 = uint16((1 << 4) | (1 << 5))

	// Broadcast from group 1 collapses group 0 to 1 member, excludes group 1, includes CPU.
	out := sw.Ingress(4, makeEthFrame(bcastMAC, macA, 0x0806))
	got := egressPortMask(out)
	if bits.OnesCount16(got&lag0) != 1 || got&lag1 != 0 || got&(1<<a.cpuPort) == 0 {
		t.Fatalf("broadcast from trunk member 4 = %#x, want 1 of lag0 + CPU, no lag1", got)
	}
	// Learn macB on member 1 inside lag0.
	if got := egressPortMask(sw.Ingress(1, makeEthFrame(bcastMAC, macB, 0x0806))); got&lag0 != 0 || bits.OnesCount16(got&lag1) != 1 {
		t.Fatalf("broadcast from member 1 = %#x, want 1 of lag1 and no lag0", got)
	}

	// Hash selector SPORT spreads UDP flows across lag0 members.
	a.WriteReg16(RegPortTrunkCtrl, uint16(fabric.LAGHashSPORT))
	var usedUDP uint16
	for p := uint16(1000); p < 1016; p++ {
		f := makeIPv4UDP(macB, macA, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, p, 80, nil, 60)
		usedUDP |= egressPortMask(sw.Ingress(4, f))
	}
	if usedUDP != lag0 {
		t.Fatalf("LAGHashSPORT did not spread across lag0: %#x", usedUDP)
	}

	// Policy-blocked LAG (member 1 STP blocking, member 2 BMCR.PD) drops unicast.
	a.writePHYOCP(2, OCPMIIBMCR, 0x1940) // BMCRPowerDown
	a.SetSTPState(1, fabric.STPBlocking)
	a.SetPortAttached(7, true)
	if out := sw.Ingress(4, makeEthFrame(macB, macA, 0x0800)); len(out) != 0 {
		t.Fatalf("unicast to policy-blocked LAG should drop, got %+v", out)
	}
	a.writePHYOCP(2, OCPMIIBMCR, 0x1140)
	a.SetSTPState(1, fabric.STPForwarding)

	// When all policy-eligible LAG members are detached (with LINKDOWN_AGEOUT=0), known unicast
	// falls through to flood remaining attached ports, matching non-trunk destination semantics.
	a.SetPortAttached(1, false)
	a.SetPortAttached(2, false)
	if got := egressPortMask(sw.Ingress(4, makeEthFrame(macB, macA, 0x0800))); got != 1<<7 {
		t.Fatalf("Ingress unicast to all-detached lag0 fallback = %#x, want flood port 7 (excluding ingress lag1)", got)
	}
	if got := egressPortMask(sw.CPUTX(makeEthFrame(macB, macA, 0x0800), soc.CPUTag{}, false)); bits.OnesCount16(got&lag1) != 1 || got&^lag1 != 1<<7 {
		t.Fatalf("CPUTX unicast to all-detached lag0 fallback = %#x, want 1 of lag1 + port 7", got)
	}
	a.SetPortAttached(1, true)
	a.SetPortAttached(2, true)
	a.SetPortAttached(7, false)

	// Uneven VLAN membership: port 2 excluded from VLAN 5 forces all flows to member 1.
	a.WriteReg16(RegVLANCtrl, VLANCtrlEnableBit)
	a.WriteReg16(RegVLANIngress, (1<<1)|(1<<2)|(1<<4))
	setCVLANViaRegBus(a, 5, (1<<1)|(1<<4)|(1<<a.cpuPort), (1<<1)|(1<<4), 0, false)
	for i := range uint8(16) {
		f := makeTaggedEthFrame(bcastMAC, [6]byte{0x02, 0, 0, 0, 1, i}, 5, 0x0806)
		if got := egressPortMask(sw.Ingress(4, f)); got != (1<<1)|(1<<a.cpuPort) {
			t.Fatalf("uneven VLAN 5 flood = %#x, want member 1 + CPU", got)
		}
	}
	a.WriteReg16(RegVLANCtrl, 0)

	// CPUTX ALLOW=1 unicast to lag0 picks one member; untagged CPUTX flood hits 1 member of each trunk.
	a.WriteReg16(RegPortTrunkCtrl, uint16(fabric.LAGHashSMAC))
	if got := egressPortMask(sw.CPUTX(makeEthFrame(macB, macA, 0x0800), soc.CPUTag{Allow: true, PortMask: lag0}, true)); bits.OnesCount16(got) != 1 || got&lag0 == 0 {
		t.Fatalf("CPUTX ALLOW=1 unicast to lag0 = %#x, want 1 member of %#x", got, lag0)
	}
	if got := egressPortMask(sw.CPUTX(makeEthFrame(bcastMAC, macA, 0x0806), soc.CPUTag{}, false)); bits.OnesCount16(got&lag0) != 1 || bits.OnesCount16(got&lag1) != 1 {
		t.Fatalf("untagged CPUTX flood = %#x, want 1 from lag0 + 1 from lag1", got)
	}
}
