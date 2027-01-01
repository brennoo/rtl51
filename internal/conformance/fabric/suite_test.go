package fabricconf_test

import (
	"bytes"
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"math/bits"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// portLinkState describes the normalized external link status observed from switchcore registers.
type portLinkState struct {
	Up         bool
	Speed      soc.PortSpeed
	FullDuplex bool
	TXPause    bool
	RXPause    bool
}

// portMIBSnapshot captures normalized per-port RX/TX/discard hardware MIB counters.
type portMIBSnapshot struct {
	InOctets    uint64
	InUcast     uint64
	InMcast     uint64
	InBcast     uint64
	OutOctets   uint64
	OutUcast    uint64
	OutMcast    uint64
	OutBcast    uint64
	InDiscards  uint32
	DropEvents  uint32
	OutDiscards uint32
}

// fabricTarget parameterizes a switchcore fabric implementation under conformance testing.
type fabricTarget struct {
	Name                string
	Family              chip.Family
	Model               chip.ModelSpec
	PortA               uint8
	PortB               uint8
	PortC               uint8
	New                 func(t *testing.T, switchMAC [6]byte) fabric.Fabric
	PrepareL2           func(f fabric.Fabric)
	SetPortAdmin        func(f fabric.Fabric, port uint8, enabled bool)
	ReadPortLink        func(f fabric.Fabric, port uint8) portLinkState
	ConfigureVLAN       func(f fabric.Fabric, vid, mbr, untag uint16)
	SetPortVLAN         func(f fabric.Fabric, port uint8, pvid uint16, aft fabric.AcceptFrameType, ingressFilter bool)
	SetPortIsolation    func(f fabric.Fabric, port uint8, allowedMask uint16)
	AddStaticMAC        func(f fabric.Fabric, mac [6]byte, vid uint16, port uint8)
	LookupMAC           func(f fabric.Fabric, mac [6]byte, vid uint16) (port uint8, ok bool)
	FlushMACs           func(f fabric.Fabric, portMask uint16, vid uint16, byVID, includeStatic bool)
	SetFastAging        func(f fabric.Fabric)
	SetPortLearnLimit   func(f fabric.Fabric, port uint8, limit uint16, dropOnOver bool)
	SetPortSTPState     func(f fabric.Fabric, port uint8, state fabric.STPState)
	SetRMAAction        func(f fabric.Fabric, index uint8, action fabric.RMAAction)
	SetLAGGroup         func(f fabric.Fabric, group uint8, memberMask uint16, hashSel uint8)
	SetIGMPAction       func(f fabric.Fabric, port uint8, proto fabric.IGMPProtocol, action fabric.IGMPAction)
	AddL2Multicast      func(f fabric.Fabric, mac [6]byte, vid uint16, memberMask uint16)
	AddIPv4Multicast    func(f fabric.Fabric, dip [4]byte, vid uint16, memberMask uint16)
	SetUnknownFloodMask func(f fabric.Fabric, unknownUC, unknownMC, broadcast uint16)
	ConfigureRLDP       func(f fabric.Fabric, enabled bool, periodMS uint16, magic [6]byte)
	ReadRLDPLoopedMask  func(f fabric.Fabric) uint16
	ReadPortMIB         func(f fabric.Fabric, port uint8) portMIBSnapshot
}

// runFabricConformance executes the cross-family L2 fabric conformance suite against target.
func runFabricConformance(t *testing.T, target fabricTarget) {
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x00, 0x00, 0x99}
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	bpdu := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}

	newPrepared := func(t *testing.T) fabric.Fabric {
		t.Helper()
		f := target.New(t, swMAC)
		if target.PrepareL2 != nil {
			target.PrepareL2(f)
		}
		return f
	}

	t.Run(target.Name, func(t *testing.T) {
		t.Run("TopologyMatchesChipSpec", func(t *testing.T) {
			f := newPrepared(t)
			topo := f.Topology()
			if topo.Family != target.Family {
				t.Fatalf("Topology.Family = %q, want %q", topo.Family, target.Family)
			}
			if !target.Model.Matches(topo.ChipID) {
				t.Fatalf("Topology.ChipID = 0x%08X does not match %s", topo.ChipID, target.Model.Name)
			}
			if topo.NumChipPorts != target.Model.NumChipPorts ||
				topo.CPUPort != target.Model.CPUPort ||
				topo.FrontPortMask != target.Model.FrontPortMask {
				t.Fatalf("Topology = %+v, want ports=%d cpu=%d mask=0x%04X",
					topo, target.Model.NumChipPorts, target.Model.CPUPort, target.Model.FrontPortMask)
			}
			if f.CyclesPerSecond() == 0 {
				t.Fatal("CyclesPerSecond() == 0")
			}
		})

		t.Run("SwitchMACAndIngressActive", func(t *testing.T) {
			f := newPrepared(t)
			if got := f.SwitchMAC(); got != swMAC {
				t.Fatalf("SwitchMAC() = %x, want %x", got, swMAC)
			}
			nextMAC := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}
			f.SetSwitchMAC(nextMAC)
			if got := f.SwitchMAC(); got != nextMAC {
				t.Fatalf("SwitchMAC() after SetSwitchMAC = %x, want %x", got, nextMAC)
			}
			if target.Family == chip.FamilyRTL837x {
				for _, p := range []uint8{target.PortA, target.PortB, target.PortC} {
					if f.IngressActive(p) {
						t.Fatalf("IngressActive(%d) = true before Attach", p)
					}
				}
			}
			for _, p := range []uint8{target.PortA, target.PortB, target.PortC} {
				f.SetPortAttached(p, true)
				if !f.IngressActive(p) {
					t.Fatalf("IngressActive(%d) = false, want true", p)
				}
			}
			if f.IngressActive(target.Model.CPUPort) {
				t.Fatalf("IngressActive(CPUPort=%d) = true, want false", target.Model.CPUPort)
			}
		})

		t.Run("MACLearningAndUnicastForwarding", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			// Unknown unicast floods to other attached front ports (may also copy CPU on families with CPU flood).
			out := f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			mask := egressPortMask(out)
			wantFront := uint16(1<<target.PortB) | uint16(1<<target.PortC)
			if mask&wantFront != wantFront || mask&(1<<target.PortA) != 0 {
				t.Fatalf("unknown unicast flood mask = 0x%04X, want front ports 0x%04X and not ingress port %d", mask, wantFront, target.PortA)
			}

			// macA is now learned on PortA; PortB -> macA forwards strictly to PortA.
			out = f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800))
			if len(out) != 1 || out[0].Port != target.PortA {
				t.Fatalf("known unicast forward = %+v, want [Port:%d]", out, target.PortA)
			}

			// Hairpin on same port drops (use macC as SA so macB stays on PortB).
			if out := f.Ingress(target.PortA, makeFrame(macA, macC, 0x0800)); len(out) != 0 {
				t.Fatalf("hairpin not dropped: %+v", out)
			}

			// Directed unicast from PortA to learned macB reaches PortB (even if C is also attached).
			out = f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			if len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("directed unicast PortA -> macB = %+v, want [Port:%d]", out, target.PortB)
			}
		})

		t.Run("BroadcastAndSwitchMACTrap", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			cpu := target.Model.CPUPort

			out := f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))
			wantMask := uint16(1<<cpu) | uint16(1<<target.PortB)
			if mask := egressPortMask(out); mask&wantMask != wantMask || mask&(1<<target.PortA) != 0 {
				t.Fatalf("broadcast egress mask = 0x%04X, want at least 0x%04X without ingress port %d", mask, wantMask, target.PortA)
			}

			// Frames to SwitchMAC trap to CPU port; SA == SwitchMAC is not learned on front port.
			out = f.Ingress(target.PortB, makeFrame(swMAC, macB, 0x0800))
			if len(out) != 1 || out[0].Port != cpu {
				t.Fatalf("SwitchMAC trap = %+v, want [CPU:%d]", out, cpu)
			}
			f.Ingress(target.PortA, makeFrame(macC, swMAC, 0x0800))
			out = f.Ingress(target.PortB, makeFrame(swMAC, macB, 0x0800))
			if len(out) != 1 || out[0].Port != cpu {
				t.Fatalf("SwitchMAC trap poisoned by SA=SwitchMAC: %+v", out)
			}
		})

		t.Run("ControlFrameTrapsToCPU", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			out := f.Ingress(target.PortA, makeFrame(bpdu, macA, 0x0026))
			if len(out) != 1 || out[0].Port != target.Model.CPUPort {
				t.Fatalf("BPDU control frame egress = %+v, want [CPU:%d]", out, target.Model.CPUPort)
			}
		})

		t.Run("CPUTXUntaggedAndTagged", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			// Learn macA on PortA.
			f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))

			// Explicit PortMask (Allow=false).
			tx := f.CPUTX(makeFrame(macC, swMAC, 0x0800), soc.CPUTag{PortMask: 1 << target.PortC}, true)
			if len(tx) != 1 || tx[0].Port != target.PortC {
				t.Fatalf("CPUTX explicit PortMask = %+v, want [Port:%d]", tx, target.PortC)
			}

			// Allow=true honors learned macA inside PortMask.
			tx = f.CPUTX(makeFrame(macA, swMAC, 0x0800), soc.CPUTag{
				PortMask: (1 << target.PortA) | (1 << target.PortB),
				Allow:    true,
			}, true)
			if len(tx) != 1 || tx[0].Port != target.PortA {
				t.Fatalf("CPUTX Allow learned = %+v, want [Port:%d]", tx, target.PortA)
			}

			// PortMask=0 forwards nowhere.
			for _, allow := range []bool{false, true} {
				if tx := f.CPUTX(makeFrame(macA, swMAC, 0x0800), soc.CPUTag{Allow: allow}, true); len(tx) != 0 {
					t.Fatalf("CPUTX PortMask=0 Allow=%v = %+v, want empty", allow, tx)
				}
			}

			// Untagged CPUTX honors learned MAC too.
			tx = f.CPUTX(makeFrame(macA, swMAC, 0x0800), soc.CPUTag{}, false)
			if len(tx) != 1 || tx[0].Port != target.PortA {
				t.Fatalf("CPUTX untagged learned = %+v, want [Port:%d]", tx, target.PortA)
			}
		})

		t.Run("CPURXDropAccounting", func(t *testing.T) {
			f := newPrepared(t)
			dataFrame := makeFrame(bcast, macA, 0x0806)
			for range soc.MaxNICRXQueueDepth - soc.NICRXControlHeadroom {
				if !f.InjectCPURX(dataFrame, target.PortA, 0) {
					t.Fatal("InjectCPURX dropped data before headroom threshold")
				}
			}
			if f.InjectCPURX(dataFrame, target.PortA, 0) {
				t.Fatal("InjectCPURX accepted data past headroom threshold")
			}
			if !f.InjectCPURX(makeFrame(bpdu, macA, 0x0026), target.PortA, 0) {
				t.Fatal("InjectCPURX rejected control frame despite reserved headroom")
			}
		})

		t.Run("ResetClearsLearnedMACsPreservesAttachments", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			if out := f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800)); len(out) != 1 || out[0].Port != target.PortA {
				t.Fatalf("pre-reset unicast forward = %+v", out)
			}

			f.Reset()
			if target.PrepareL2 != nil {
				target.PrepareL2(f)
			}

			// macA must no longer be in L2 table, so it floods to both attached ports A and C instead of unicasting only to A.
			out := f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800))
			wantMask := uint16(1<<target.PortA) | uint16(1<<target.PortC)
			if mask := egressPortMask(out); mask&wantMask != wantMask || mask&(1<<target.PortB) != 0 {
				t.Fatalf("post-reset unknown unicast flood = 0x%04X, want at least 0x%04X (preserves attachments, clears FDB)", mask, wantMask)
			}
		})

		t.Run("PortAdminDisableAndLinkSpeed", func(t *testing.T) {
			f := newPrepared(t)
			cpuBit := uint16(1) << target.Model.CPUPort
			allPorts := target.Model.FrontPortMask | cpuBit
			if got := f.PortAttachedMask(); got != 0 {
				t.Fatalf("initial PortAttachedMask() = %#x, want 0", got)
			}
			if got := f.LinkUpMask(); got != cpuBit {
				t.Fatalf("initial LinkUpMask() = %#x, want CPU only %#x", got, cpuBit)
			}
			if got := f.AdminEnabledMask(); got != allPorts {
				t.Fatalf("initial AdminEnabledMask() = %#x, want %#x", got, allPorts)
			}

			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)
			abcMask := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC)
			if got := f.PortAttachedMask(); got != abcMask {
				t.Fatalf("after attach PortAttachedMask() = %#x, want %#x", got, abcMask)
			}
			if got := f.LinkUpMask(); got != abcMask|cpuBit {
				t.Fatalf("after attach LinkUpMask() = %#x, want %#x", got, abcMask|cpuBit)
			}

			// Verify SetPortSpeed reflects in switchcore link status registers.
			for _, spd := range []soc.PortSpeed{soc.Speed10M, soc.Speed100M, soc.Speed1000M} {
				f.SetPortSpeed(target.PortA, spd)
				st := target.ReadPortLink(f, target.PortA)
				if !st.Up || st.Speed != spd {
					t.Fatalf("SetPortSpeed(%v): link state = %+v", spd, st)
				}
			}

			// Learn macA on PortA while enabled, then admin-disable PortA.
			f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))
			target.SetPortAdmin(f, target.PortA, false)

			if got := f.PortAttachedMask(); got != abcMask {
				t.Fatalf("admin-disabled PortAttachedMask() = %#x, want %#x", got, abcMask)
			}
			if got := f.AdminEnabledMask(); got != allPorts&^(1<<target.PortA) {
				t.Fatalf("admin-disabled AdminEnabledMask() = %#x, want %#x", got, allPorts&^(1<<target.PortA))
			}
			if got := f.LinkUpMask(); got != (abcMask|cpuBit)&^(1<<target.PortA) {
				t.Fatalf("admin-disabled LinkUpMask() = %#x, want %#x", got, (abcMask|cpuBit)&^(1<<target.PortA))
			}
			if f.IngressActive(target.PortA) {
				t.Fatalf("IngressActive(%d) = true while admin-disabled", target.PortA)
			}
			if st := target.ReadPortLink(f, target.PortA); st.Up {
				t.Fatalf("disabled port %d still reports link up: %+v", target.PortA, st)
			}
			if out := f.Ingress(target.PortA, makeFrame(bcast, macB, 0x0806)); len(out) != 0 {
				t.Fatalf("disabled port %d forwarded broadcast: %+v", target.PortA, out)
			}
			if out := f.Ingress(target.PortA, makeFrame(bpdu, macB, 0x0026)); len(out) != 0 {
				t.Fatalf("disabled port %d trapped BPDU: %+v", target.PortA, out)
			}
			if out := f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800)); len(out) != 0 {
				t.Fatalf("unicast to disabled port %d = %+v, want empty", target.PortA, out)
			}
			if mask := egressPortMask(f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806))); mask&(1<<target.PortA) != 0 {
				t.Fatalf("broadcast flooded to disabled port %d: mask=0x%04X", target.PortA, mask)
			}
			if out := f.CPUTX(makeFrame(macA, swMAC, 0x0800), soc.CPUTag{PortMask: 1 << target.PortA}, true); len(out) != 0 {
				t.Fatalf("CPUTX explicit mask egressed disabled port %d: %+v", target.PortA, out)
			}
			if mask := egressPortMask(f.CPUTX(makeFrame(bcast, swMAC, 0x0806), soc.CPUTag{}, false)); mask&(1<<target.PortA) != 0 {
				t.Fatalf("untagged CPUTX egressed disabled port %d: mask=0x%04X", target.PortA, mask)
			}

			// Re-enabling restores link and IngressActive.
			target.SetPortAdmin(f, target.PortA, true)
			if got := f.AdminEnabledMask(); got != allPorts {
				t.Fatalf("re-enabled AdminEnabledMask() = %#x, want %#x", got, allPorts)
			}
			if got := f.LinkUpMask(); got != abcMask|cpuBit {
				t.Fatalf("re-enabled LinkUpMask() = %#x, want %#x", got, abcMask|cpuBit)
			}
			if !f.IngressActive(target.PortA) {
				t.Fatalf("IngressActive(%d) = false after re-enable", target.PortA)
			}
			if st := target.ReadPortLink(f, target.PortA); !st.Up {
				t.Fatalf("re-enabled port %d link down: %+v", target.PortA, st)
			}

			// Detaching PortC clears it from PortAttachedMask and LinkUpMask while keeping AdminEnabledMask.
			f.SetPortAttached(target.PortC, false)
			abMask := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			if got := f.PortAttachedMask(); got != abMask {
				t.Fatalf("detached PortC PortAttachedMask() = %#x, want %#x", got, abMask)
			}
			if got := f.LinkUpMask(); got != abMask|cpuBit {
				t.Fatalf("detached PortC LinkUpMask() = %#x, want %#x", got, abMask|cpuBit)
			}
			if got := f.AdminEnabledMask(); got != allPorts {
				t.Fatalf("detached PortC AdminEnabledMask() = %#x, want %#x", got, allPorts)
			}

			// Reset clears admin-disable and preserves attachment + simulated peer speed.
			target.SetPortAdmin(f, target.PortA, false)
			f.SetPortSpeed(target.PortA, soc.Speed100M)
			f.Reset()
			if target.PrepareL2 != nil {
				target.PrepareL2(f)
			}
			if got := f.PortAttachedMask(); got != abMask {
				t.Fatalf("post-Reset PortAttachedMask() = %#x, want %#x", got, abMask)
			}
			if got := f.AdminEnabledMask(); got != allPorts {
				t.Fatalf("post-Reset AdminEnabledMask() = %#x, want %#x", got, allPorts)
			}
			if got := f.LinkUpMask(); got != abMask|cpuBit {
				t.Fatalf("post-Reset LinkUpMask() = %#x, want %#x", got, abMask|cpuBit)
			}
			if !f.IngressActive(target.PortA) {
				t.Fatalf("IngressActive(%d) = false after Reset", target.PortA)
			}
			if st := target.ReadPortLink(f, target.PortA); !st.Up || st.Speed != soc.Speed100M {
				t.Fatalf("post-Reset link state = %+v, want Up 100M", st)
			}
		})

		t.Run("VLANForwardingTaggingAndFiltering", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			// VID 100: members A, B; A untagged, B tagged, C excluded.
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			target.ConfigureVLAN(f, 100, mbr, 1<<target.PortA)
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 100, fabric.AcceptTaggedOnly, true)
			target.SetPortVLAN(f, target.PortC, 200, fabric.AcceptAll, true)

			// 1. Untagged frame on A classifies to PVID 100 -> forwards tagged VID 100 to B, excludes C.
			out := f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			if len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("VID 100 flood from A = %+v, want [Port:%d]", out, target.PortB)
			}
			if binary.BigEndian.Uint16(out[0].Frame[12:14]) != 0x8100 || binary.BigEndian.Uint16(out[0].Frame[14:16]) != 100 {
				t.Fatalf("tagged egress on B malformed: hdr=%x", out[0].Frame[:18])
			}

			// 2. Untagged frame on TaggedOnly port B is dropped before learning.
			if drop := f.Ingress(target.PortB, makeFrame(macA, macC, 0x0800)); len(drop) != 0 {
				t.Fatalf("AcceptTaggedOnly port %d forwarded untagged frame: %+v", target.PortB, drop)
			}

			// 3. Tagged VID 100 on non-member C is dropped by ingress filter.
			if drop := f.Ingress(target.PortC, makeTaggedFrame(macB, macC, 100, 0x0800)); len(drop) != 0 {
				t.Fatalf("ingress filter on port %d allowed non-member VID 100: %+v", target.PortC, drop)
			}

			// 4. Tagged VID 100 on B replies to A untagged (learned macA).
			out = f.Ingress(target.PortB, makeTaggedFrame(macA, macB, 100, 0x0800))
			if len(out) != 1 || out[0].Port != target.PortA {
				t.Fatalf("VID 100 unicast B -> A = %+v, want [Port:%d]", out, target.PortA)
			}
			if binary.BigEndian.Uint16(out[0].Frame[12:14]) == 0x8100 {
				t.Fatalf("untagged egress on A still has 0x8100 tag: %x", out[0].Frame[:18])
			}
		})

		t.Run("PortIsolation", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			// Isolate A <-> B while allowing both to communicate with uplink C and CPU.
			cpuBit := uint16(1 << target.Model.CPUPort)
			target.SetPortIsolation(f, target.PortA, (1<<target.PortC)|cpuBit)
			target.SetPortIsolation(f, target.PortB, (1<<target.PortC)|cpuBit)
			target.SetPortIsolation(f, target.PortC, (1<<target.PortA)|(1<<target.PortB)|cpuBit)

			f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806))
			out := f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))
			mask := egressPortMask(out)
			if mask&(1<<target.PortB) != 0 || mask&(1<<target.PortC) == 0 {
				t.Fatalf("isolated port A broadcast mask = 0x%04X, want port C without port B", mask)
			}

			// Known unicast A -> B (learned on B) must drop rather than leaking.
			if drop := f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800)); len(drop) != 0 {
				t.Fatalf("isolated unicast A -> B leaked: %+v", drop)
			}
			// Uplink C -> B succeeds.
			if up := f.Ingress(target.PortC, makeFrame(macB, macC, 0x0800)); len(up) != 1 || up[0].Port != target.PortB {
				t.Fatalf("uplink C -> B = %+v, want [Port:%d]", up, target.PortB)
			}
		})

		t.Run("FDBStaticLookupAgingAndFlush", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC)
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			target.AddStaticMAC(f, macC, 1, target.PortC)
			f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))

			if p, ok := target.LookupMAC(f, macA, 1); !ok || p != target.PortA {
				t.Fatalf("LookupMAC(macA, 1) = (%d, %v), want (%d, true)", p, ok, target.PortA)
			}
			if p, ok := target.LookupMAC(f, macC, 1); !ok || p != target.PortC {
				t.Fatalf("LookupMAC(macC, 1) = (%d, %v), want (%d, true)", p, ok, target.PortC)
			}

			// Port flush (dynamic only) clears macA while preserving static macC on PortC.
			target.FlushMACs(f, 1<<target.PortA, 1, true, false)
			if _, ok := target.LookupMAC(f, macA, 1); ok {
				t.Fatal("macA still present after FlushMACs")
			}
			if _, ok := target.LookupMAC(f, macC, 1); !ok {
				t.Fatal("static macC removed by dynamic-only flush on PortA")
			}

			// Re-learn macA, enable 1s fast aging, and tick until dynamic macA expires while static macC remains.
			f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))
			target.SetFastAging(f)
			for range 8 {
				f.SecondTick()
			}
			if _, ok := target.LookupMAC(f, macA, 1); ok {
				t.Fatal("dynamic macA survived fast aging")
			}
			if _, ok := target.LookupMAC(f, macC, 1); !ok {
				t.Fatal("static macC aged out")
			}

			// Flush with includeStatic=true removes static macC.
			target.FlushMACs(f, 1<<target.PortC, 1, true, true)
			if _, ok := target.LookupMAC(f, macC, 1); ok {
				t.Fatal("static macC survived includeStatic=true flush")
			}
		})

		t.Run("FDBPortLearnLimit", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)

			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)

			target.SetPortLearnLimit(f, target.PortA, 1, true)
			if out := f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806)); len(out) == 0 {
				t.Fatal("first frame under limit 1 was dropped")
			}
			if out := f.Ingress(target.PortA, makeFrame(bcast, macB, 0x0806)); len(out) != 0 {
				t.Fatalf("second MAC past limit 1 with dropOnOver=true was not dropped: %+v", out)
			}
			if _, ok := target.LookupMAC(f, macB, 1); ok {
				t.Fatal("macB was learned despite exceeding limit 1")
			}
		})

		t.Run("STPPortStatesAndBPDUBypass", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			for _, st := range []fabric.STPState{fabric.STPDisabled, fabric.STPBlocking} {
				target.SetPortSTPState(f, target.PortB, st)
				if out := f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806)); len(out) != 0 {
					t.Fatalf("%v port forwarded broadcast: %+v", st, out)
				}
				if _, ok := target.LookupMAC(f, macB, 1); ok {
					t.Fatalf("%v port learned macB", st)
				}
				if got := egressPortMask(f.Ingress(target.PortB, makeFrame(bpdu, macB, 0x0026))); got != cpuMask {
					t.Fatalf("%v BPDU egress = %#x, want CPU %#x", st, got, cpuMask)
				}
				wantFlood := cpuMask | uint16(1<<target.PortC)
				if got := egressPortMask(f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))); got != wantFlood {
					t.Fatalf("%v broadcast from PortA egress = %#x, want %#x", st, got, wantFlood)
				}
			}

			target.SetPortSTPState(f, target.PortB, fabric.STPLearning)
			if out := f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806)); len(out) != 0 {
				t.Fatalf("learning port forwarded broadcast: %+v", out)
			}
			if gotPort, ok := target.LookupMAC(f, macB, 1); !ok || gotPort != target.PortB {
				t.Fatalf("learning port LookupMAC(macB) = (%d, %v), want (%d, true)", gotPort, ok, target.PortB)
			}
			if got := egressPortMask(f.Ingress(target.PortB, makeFrame(bpdu, macB, 0x0026))); got != cpuMask {
				t.Fatalf("learning BPDU egress = %#x, want CPU %#x", got, cpuMask)
			}
			if out := f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800)); len(out) != 0 {
				t.Fatalf("unicast from PortA to learning PortB egressed/flooded: %+v", out)
			}

			if got := egressPortMask(f.CPUTX(makeFrame(bpdu, swMAC, 0x0026), soc.CPUTag{Allow: false, PortMask: 1 << target.PortB}, true)); got != 1<<target.PortB {
				t.Fatalf("CPUTX ALLOW=0 to learning PortB = %#x, want PortB", got)
			}
			if out := f.CPUTX(makeFrame(bpdu, swMAC, 0x0026), soc.CPUTag{Allow: true, PortMask: 1 << target.PortB}, true); len(out) != 0 {
				t.Fatalf("CPUTX ALLOW=1 to learning PortB should drop, got %+v", out)
			}

			target.SetPortSTPState(f, target.PortB, fabric.STPForwarding)
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))); got != 1<<target.PortB {
				t.Fatalf("forwarding PortB unicast egress = %#x, want %#x", got, 1<<target.PortB)
			}
		})

		t.Run("RMAActions", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			rmaMAC := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x03}
			frame := makeFrame(rmaMAC, macA, 0x8808)
			frontFlood := uint16(1<<target.PortB) | uint16(1<<target.PortC)

			target.SetRMAAction(f, 0x03, fabric.RMATrap)
			if got := egressPortMask(f.Ingress(target.PortA, frame)); got != cpuMask {
				t.Fatalf("RMATrap egress = %#x, want CPU %#x", got, cpuMask)
			}

			target.SetRMAAction(f, 0x03, fabric.RMADrop)
			if out := f.Ingress(target.PortA, frame); len(out) != 0 {
				t.Fatalf("RMADrop egress = %+v, want nil", out)
			}

			target.SetRMAAction(f, 0x03, fabric.RMAForward)
			if got := egressPortMask(f.Ingress(target.PortA, frame)); got != cpuMask|frontFlood {
				t.Fatalf("RMAForward egress = %#x, want %#x", got, cpuMask|frontFlood)
			}

			target.SetRMAAction(f, 0x03, fabric.RMAForwardNoCPU)
			if got := egressPortMask(f.Ingress(target.PortA, frame)); got != frontFlood {
				t.Fatalf("RMAForwardNoCPU egress = %#x, want %#x", got, frontFlood)
			}
		})

		t.Run("StaticLAGAndLACPTrap", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			lagMask := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			mbr := lagMask | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			target.SetLAGGroup(f, 0, lagMask, fabric.LAGHashSMAC)

			// Flood from external PortC hits one LAG member + CPU; flood from member PortA skips LAG.
			if got := egressPortMask(f.Ingress(target.PortC, makeFrame(bcast, macA, 0x0806))); bits.OnesCount16(got&lagMask) != 1 || got&cpuMask == 0 {
				t.Fatalf("flood into LAG from PortC = %#x, want 1 LAG member + CPU", got)
			}
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(bcast, macB, 0x0806))); got&lagMask != 0 {
				t.Fatalf("flood from LAG member PortA looped back into LAG: %#x", got)
			}
			if gotPort, ok := target.LookupMAC(f, macB, 1); !ok || gotPort != target.PortA {
				t.Fatalf("macB learned port = (%d, %v), want (%d, true)", gotPort, ok, target.PortA)
			}

			// Seeing macB again on sibling member PortB keeps it pinned on PortA (no flapping).
			f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806))
			if gotPort, ok := target.LookupMAC(f, macB, 1); !ok || gotPort != target.PortA {
				t.Fatalf("macB moved within LAG to port %d, want %d", gotPort, target.PortA)
			}
			if out := f.Ingress(target.PortB, makeFrame(macB, macC, 0x0800)); len(out) != 0 {
				t.Fatalf("unicast between LAG members should drop, got %+v", out)
			}

			// Deterministic SMAC hashing spreads across both LAG members.
			var used uint16
			for i := range uint8(32) {
				pkt := makeFrame(macB, [6]byte{0x02, 0, 0, 0, 1, i}, 0x0800)
				got := egressPortMask(f.Ingress(target.PortC, pkt))
				if bits.OnesCount16(got) != 1 || got&lagMask == 0 {
					t.Fatalf("unicast to LAG = %#x, want 1 member of %#x", got, lagMask)
				}
				if again := egressPortMask(f.Ingress(target.PortC, pkt)); again != got {
					t.Fatalf("LAG hash not deterministic: %#x vs %#x", got, again)
				}
				used |= got
			}
			if used != lagMask {
				t.Fatalf("32 SMACs covered %#x, want %#x", used, lagMask)
			}

			// Failover on member detach and admin-disable.
			f.SetPortAttached(target.PortA, false)
			for i := range uint8(16) {
				if got := egressPortMask(f.Ingress(target.PortC, makeFrame(macB, [6]byte{0x02, 0, 0, 0, 1, i}, 0x0800))); got != 1<<target.PortB {
					t.Fatalf("detach failover = %#x, want PortB %#x", got, 1<<target.PortB)
				}
			}
			f.SetPortAttached(target.PortA, true)
			target.SetPortAdmin(f, target.PortB, false)
			for i := range uint8(16) {
				if got := egressPortMask(f.Ingress(target.PortC, makeFrame(macB, [6]byte{0x02, 0, 0, 0, 1, i}, 0x0800))); got != 1<<target.PortA {
					t.Fatalf("admin-disable failover = %#x, want PortA %#x", got, 1<<target.PortA)
				}
			}
			target.SetPortAdmin(f, target.PortB, true)

			// LACP trap + ALLOW=0 CPU TX to both physical LAG members.
			lacpFrame := makeFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02}, macA, 0x8809)
			target.SetRMAAction(f, 0x02, fabric.RMATrap)
			if got := egressPortMask(f.Ingress(target.PortA, lacpFrame)); got != cpuMask {
				t.Fatalf("LACP trap egress = %#x, want CPU %#x", got, cpuMask)
			}
			if got := egressPortMask(f.CPUTX(lacpFrame, soc.CPUTag{Allow: false, PortMask: lagMask}, true)); got != lagMask {
				t.Fatalf("CPUTX ALLOW=0 LACP egress = %#x, want %#x", got, lagMask)
			}
		})

		t.Run("IGMPMLDPortActions", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			report := makeIGMPv2Report([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, macA, [4]byte{10, 0, 0, 1}, [4]byte{239, 1, 2, 3})
			mld := makeMLDv1Report([6]byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x01}, macA)

			target.SetIGMPAction(f, target.PortA, fabric.IGMPv2, fabric.IGMPActionTrap)
			target.SetIGMPAction(f, target.PortA, fabric.MLDv1, fabric.IGMPActionDrop)
			if got := egressPortMask(f.Ingress(target.PortA, report)); got != cpuMask {
				t.Fatalf("IGMPv2 trap egress = %#x, want CPU %#x", got, cpuMask)
			}
			if out := f.Ingress(target.PortA, mld); len(out) != 0 {
				t.Fatalf("MLDv1 drop = %+v, want nil", out)
			}

			target.SetIGMPAction(f, target.PortA, fabric.IGMPv2, fabric.IGMPActionFlood)
			wantFlood := uint16(1<<target.PortB) | uint16(1<<target.PortC)
			if got := egressPortMask(f.Ingress(target.PortA, report)) & target.Model.FrontPortMask; got != wantFlood {
				t.Fatalf("IGMPv2 flood front egress = %#x, want %#x", got, wantFlood)
			}
		})

		t.Run("MulticastLUTAndUnknownFloodMasks", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			l2MC := [6]byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55}
			target.AddL2Multicast(f, l2MC, 1, (1<<target.PortC)|cpuMask)
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(l2MC, macA, 0x88B5))); got != (1<<target.PortC)|cpuMask {
				t.Fatalf("L2MC hit = %#x, want PortC+CPU %#x", got, (1<<target.PortC)|cpuMask)
			}

			ipmcMAC := [6]byte{0x01, 0x00, 0x5E, 0x02, 0x03, 0x04}
			dip := [4]byte{239, 2, 3, 4}
			target.AddIPv4Multicast(f, dip, 1, 1<<target.PortB)
			if got := egressPortMask(f.Ingress(target.PortA, makeIPv4UDPFrame(ipmcMAC, macA, [4]byte{10, 0, 0, 1}, dip))); got != 1<<target.PortB {
				t.Fatalf("IPv4 multicast hit = %#x, want PortB %#x", got, 1<<target.PortB)
			}

			// Unknown flood masks restrict unknown UC, unknown MC, and broadcast.
			target.SetUnknownFloodMask(f, 1<<target.PortB, 1<<target.PortC, (1<<target.PortB)|cpuMask)
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(macC, macA, 0x0800))) & target.Model.FrontPortMask; got != 1<<target.PortB {
				t.Fatalf("unknownUC front flood = %#x, want PortB %#x", got, 1<<target.PortB)
			}
			if got := egressPortMask(f.Ingress(target.PortA, makeIPv4UDPFrame([6]byte{0x01, 0x00, 0x5E, 0x09, 0x09, 0x09}, macA, [4]byte{10, 0, 0, 1}, [4]byte{239, 9, 9, 9}))) & target.Model.FrontPortMask; got != 1<<target.PortC {
				t.Fatalf("unknownMC front flood = %#x, want PortC %#x", got, 1<<target.PortC)
			}
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))); got != (1<<target.PortB)|cpuMask {
				t.Fatalf("broadcast flood = %#x, want PortB+CPU %#x", got, (1<<target.PortB)|cpuMask)
			}
		})

		t.Run("RLDPLoopDetection", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)
			// Hardware RLDP probes ignore STP port states.
			target.SetPortSTPState(f, target.PortA, fabric.STPDisabled)

			if out := f.SecondTick(); len(out) != 0 {
				t.Fatalf("SecondTick while RLDP disabled = %+v, want nil", out)
			}

			magic := [6]byte{0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC}
			target.ConfigureRLDP(f, true, 2000, magic)

			if out := f.SecondTick(); len(out) != 0 {
				t.Fatalf("tick 1 before 2s period emitted %+v", out)
			}
			probes := f.SecondTick()
			var probeA []byte
			for _, e := range probes {
				if e.Port == target.PortA {
					probeA = e.Frame
					break
				}
			}
			if probeA == nil {
				t.Fatalf("no RLDP probe emitted on STP-disabled PortA (%d): %+v", target.PortA, probes)
			}

			if out := f.Ingress(target.PortB, probeA); len(out) != 0 {
				t.Fatalf("own RLDP probe forwarded: %+v", out)
			}
			wantMask := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			if got := target.ReadRLDPLoopedMask(f); got != wantMask {
				t.Fatalf("looped mask = %#04x, want %#04x", got, wantMask)
			}

			foreign := append([]byte(nil), probeA...)
			foreign[6] ^= 0x02
			if out := f.Ingress(target.PortC, foreign); len(out) == 0 {
				t.Fatalf("foreign RLDP probe was consumed instead of forwarded")
			}
			if got := target.ReadRLDPLoopedMask(f); got != wantMask {
				t.Fatalf("foreign probe altered looped mask = %#04x", got)
			}

			// Retained across one check period, cleared after a quiet period.
			f.SecondTick()
			f.SecondTick()
			if got := target.ReadRLDPLoopedMask(f); got != wantMask {
				t.Fatalf("looped mask after 1 period = %#04x, want retained %#04x", got, wantMask)
			}
			f.SecondTick()
			f.SecondTick()
			if got := target.ReadRLDPLoopedMask(f); got != 0 {
				t.Fatalf("looped mask after quiet period = %#04x, want 0", got)
			}

			// Disabling clears pending state.
			f.Ingress(target.PortB, probeA)
			target.ConfigureRLDP(f, false, 0, [6]byte{})
			f.SecondTick()
			if got := target.ReadRLDPLoopedMask(f); got != 0 {
				t.Fatalf("looped mask after disable = %#04x, want 0", got)
			}
		})

		t.Run("MIBAccountingAcrossPolicyDrops", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuPort := target.Model.CPUPort
			cpuBit := uint16(1) << cpuPort

			// Forwarded unicast (60B), multicast (96B), and broadcast (120B).
			bcastFrame := make([]byte, 120)
			copy(bcastFrame[0:6], bcast[:])
			copy(bcastFrame[6:12], macA[:])
			binary.BigEndian.PutUint16(bcastFrame[12:14], 0x0806)
			mcastFrame := make([]byte, 96)
			copy(mcastFrame[0:6], []byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x05})
			copy(mcastFrame[6:12], macA[:])
			binary.BigEndian.PutUint16(mcastFrame[12:14], 0x0800)
			ucastFrame := makeFrame(macB, macA, 0x0800)

			// Seed macB on PortB first so unicast is known to PortB.
			for _, e := range f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800)) {
				f.CountTX(e.Port, e.Frame)
			}
			for _, frm := range [][]byte{ucastFrame, mcastFrame, bcastFrame} {
				for _, e := range f.Ingress(target.PortA, frm) {
					f.CountTX(e.Port, e.Frame)
				}
			}

			mibA := target.ReadPortMIB(f, target.PortA)
			wantInOct := uint64((60 + 4) + (96 + 4) + (120 + 4))
			if mibA.InOctets != wantInOct || mibA.InUcast != 1 || mibA.InMcast != 1 || mibA.InBcast != 1 || mibA.InDiscards != 0 {
				t.Fatalf("PortA RX MIB = %+v, want InOctets=%d 1u/1m/1b InDiscards=0", mibA, wantInOct)
			}
			mibB := target.ReadPortMIB(f, target.PortB)
			if mibB.OutOctets < wantInOct || mibB.OutUcast < 1 || mibB.OutMcast < 1 || mibB.OutBcast < 1 {
				t.Fatalf("PortB TX MIB = %+v, want >=1u/1m/1b OutOctets>=%d", mibB, wantInOct)
			}

			// Policy drops increment dot1dTpPortInDiscards (InDiscards):
			// 1) VLAN AFT drop (untagged on TaggedOnly PortA)
			target.ConfigureVLAN(f, 100, (1<<target.PortA)|(1<<target.PortB), 0)
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptTaggedOnly, true)
			if out := f.Ingress(target.PortA, ucastFrame); len(out) != 0 {
				t.Fatalf("AFT drop expected, got %+v", out)
			}
			// 2) VLAN ingress filter drop (tagged VID 200 on non-member PortA)
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptAll, true)
			if out := f.Ingress(target.PortA, makeTaggedFrame(macB, macA, 200, 0x0800)); len(out) != 0 {
				t.Fatalf("VLAN ingress filter drop expected, got %+v", out)
			}
			// 3) Port isolation drop (PortA isolated from all targets for known unicast macB)
			target.SetPortIsolation(f, target.PortA, cpuBit)
			if out := f.Ingress(target.PortA, makeTaggedFrame(macB, macA, 100, 0x0800)); len(out) != 0 {
				t.Fatalf("port isolation drop expected, got %+v", out)
			}
			// 4) STP blocked drops non-BPDU (counts InDiscard) but traps BPDU (no InDiscard)
			target.SetPortSTPState(f, target.PortA, fabric.STPBlocking)
			if out := f.Ingress(target.PortA, ucastFrame); len(out) != 0 {
				t.Fatalf("STP blocking drop expected, got %+v", out)
			}
			if out := f.Ingress(target.PortA, makeFrame(bpdu, macA, 0x0026)); len(out) != 1 || out[0].Port != cpuPort {
				t.Fatalf("STP BPDU trap expected on blocking port, got %+v", out)
			}

			mibAAfter := target.ReadPortMIB(f, target.PortA)
			if got := mibAAfter.InDiscards; got != 4 {
				t.Fatalf("PortA InDiscards = %d, want 4 (AFT + igr-filter + isolation + STP)", got)
			}
			if mibAAfter.InMcast != 2 {
				t.Fatalf("PortA InMcast = %d, want 2 (+1 BPDU)", mibAAfter.InMcast)
			}

			// Runt frames (<14B) and admin-disabled ports skip RX and InDiscard counters.
			target.SetPortSTPState(f, target.PortA, fabric.STPForwarding)
			f.Ingress(target.PortA, ucastFrame[:13])
			target.SetPortAdmin(f, target.PortA, false)
			f.Ingress(target.PortA, ucastFrame)
			mibSkipped := target.ReadPortMIB(f, target.PortA)
			if mibSkipped.InOctets != mibAAfter.InOctets || mibSkipped.InDiscards != mibAAfter.InDiscards {
				t.Fatalf("runt/admin-disabled modified PortA MIB: before=%+v after=%+v", mibAAfter, mibSkipped)
			}

			// Explicit queue drop accounting: RXDrop -> DropEvents (+ InDiscards on 8367); TXDrop -> OutDiscards.
			f.CountRXDrop(target.PortC)
			f.CountTXDrop(target.PortC)
			f.CountTXDrop(cpuPort)
			mibC := target.ReadPortMIB(f, target.PortC)
			if mibC.DropEvents != 1 || mibC.OutDiscards != 1 {
				t.Fatalf("PortC queue drop MIB = %+v, want DropEvents=1 OutDiscards=1", mibC)
			}
			mibCPU := target.ReadPortMIB(f, cpuPort)
			if mibCPU.OutDiscards != 1 {
				t.Fatalf("CPU OutDiscards = %d, want 1", mibCPU.OutDiscards)
			}
		})

		t.Run("ExplainTraceCompleteness", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			var buf bytes.Buffer
			tr := soc.NewTracer(&buf, soc.TraceSwitch, soc.TraceJSONL)
			traceable, ok := f.(soc.Traceable)
			if !ok {
				t.Fatalf("%T does not implement soc.Traceable", f)
			}
			traceable.SetTracer(tr)

			cpuPort := target.Model.CPUPort
			cpuMask := uint16(1) << cpuPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			untag := uint16(1 << target.PortB) // PortB egresses untagged; PortA/PortC egress tagged
			target.ConfigureVLAN(f, 100, mbr, untag)
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 100, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 100, fabric.AcceptAll, true)

			type switchTraceLine struct {
				Category string         `json:"category"`
				Fields   fabric.Explain `json:"fields"`
			}
			lastExplain := func(t *testing.T) fabric.Explain {
				t.Helper()
				raw := strings.TrimSpace(buf.String())
				if raw == "" {
					t.Fatal("expected TraceSwitch output, got empty buffer")
				}
				lines := strings.Split(raw, "\n")
				var rec switchTraceLine
				if err := jsonv2.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
					t.Fatalf("unmarshal explain line %q: %v", lines[len(lines)-1], err)
				}
				if rec.Category != "switch" {
					t.Fatalf("category = %q, want %q", rec.Category, "switch")
				}
				buf.Reset()
				return rec.Fields
			}

			// 1. Unknown unicast floods (macA learned on PortA; PortB untagged, PortC tagged VID 100).
			f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			ex := lastExplain(t)
			if ex.Action != fabric.ActionFlood || ex.Classified != 100 || ex.SrcPort != target.PortA || len(ex.EgressPorts) == 0 {
				t.Fatalf("flood explain = %+v", ex)
			}
			var sawPortB, sawPortC bool
			for _, ed := range ex.EgressPorts {
				switch ed.Port {
				case target.PortB:
					sawPortB = true
					if ed.Tagged {
						t.Fatalf("PortB should egress untagged, got %+v", ed)
					}
				case target.PortC:
					sawPortC = true
					if !ed.Tagged || ed.VID != 100 {
						t.Fatalf("PortC should egress tagged VID 100, got %+v", ed)
					}
				}
			}
			if !sawPortB || !sawPortC {
				t.Fatalf("flood explain missing PortB/PortC in egress: %+v", ex.EgressPorts)
			}

			// 2. Learned unicast forwards to PortA (tagged VID 100).
			f.Ingress(target.PortB, makeFrame(macA, macB, 0x0800))
			ex = lastExplain(t)
			if ex.Action != fabric.ActionForward || ex.Classified != 100 || len(ex.EgressPorts) != 1 ||
				ex.EgressPorts[0].Port != target.PortA || !ex.EgressPorts[0].Tagged || ex.EgressPorts[0].VID != 100 {
				t.Fatalf("forward explain = %+v", ex)
			}

			// 3. BPDU traps to CPU port with TrapReason.
			f.Ingress(target.PortA, makeFrame(bpdu, macA, 0x0026))
			ex = lastExplain(t)
			if ex.Action != fabric.ActionTrap || ex.TrapReason == "" ||
				len(ex.EgressPorts) != 1 || ex.EgressPorts[0].Port != cpuPort {
				t.Fatalf("trap explain = %+v", ex)
			}

			// 4. LAG destination selects a single member port.
			if target.SetLAGGroup != nil {
				lagMask := uint16(1<<target.PortA) | uint16(1<<target.PortB)
				target.SetLAGGroup(f, 0, lagMask, fabric.LAGHashSMAC)
				f.Ingress(target.PortC, makeFrame(macA, macC, 0x0800))
				ex = lastExplain(t)
				if ex.Action != fabric.ActionForward || len(ex.EgressPorts) != 1 || (lagMask&(1<<ex.EgressPorts[0].Port)) == 0 {
					t.Fatalf("LAG forward explain = %+v (lagMask=%#x)", ex, lagMask)
				}
				target.SetLAGGroup(f, 0, 0, fabric.LAGHashSMAC)
			}

			// 5. Policy drop emits ActionDrop with empty EgressPorts and non-empty DropReason.
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptTaggedOnly, true)
			f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			ex = lastExplain(t)
			if ex.Action != fabric.ActionDrop || ex.DropReason == "" || len(ex.EgressPorts) != 0 {
				t.Fatalf("drop explain = %+v", ex)
			}

			// 6. Clearing tracer stops emitting explain lines.
			target.SetPortVLAN(f, target.PortA, 100, fabric.AcceptAll, true)
			buf.Reset()
			traceable.SetTracer(nil)
			f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800))
			if buf.Len() != 0 {
				t.Fatalf("expected zero explain output after SetTracer(nil), got %q", buf.String())
			}
		})

		t.Run("VLANEdgeCases", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			// VID 4095 (0x0FFF): learning, flooding, and tagging.
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB)
			target.ConfigureVLAN(f, 4095, mbr, 1<<target.PortA)
			target.SetPortVLAN(f, target.PortA, 4095, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 4095, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			out := f.Ingress(target.PortA, makeTaggedFrame(macB, macA, 4095, 0x0800))
			if len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("VID 4095 flood from A = %+v, want [Port:%d]", out, target.PortB)
			}
			if binary.BigEndian.Uint16(out[0].Frame[12:14]) != 0x8100 || binary.BigEndian.Uint16(out[0].Frame[14:16])&0x0FFF != 4095 {
				t.Fatalf("VID 4095 tagged egress malformed: %x", out[0].Frame[:18])
			}
			if p, ok := target.LookupMAC(f, macA, 4095); !ok || p != target.PortA {
				t.Fatalf("VID 4095 LookupMAC(macA) = (%d, %v), want (%d, true)", p, ok, target.PortA)
			}

			// 0x88A8/QinQ frame classifies to PVID and obeys AFT as untagged while preserving inner bytes.
			qinq := make([]byte, 64)
			copy(qinq[0:6], macB[:])
			copy(qinq[6:12], macC[:])
			binary.BigEndian.PutUint16(qinq[12:14], 0x88A8)
			binary.BigEndian.PutUint16(qinq[14:16], 100)
			binary.BigEndian.PutUint16(qinq[16:18], 0x8100)
			binary.BigEndian.PutUint16(qinq[18:20], 200)
			binary.BigEndian.PutUint16(qinq[20:22], 0x0800)

			target.SetPortVLAN(f, target.PortA, 4095, fabric.AcceptTaggedOnly, true)
			if drop := f.Ingress(target.PortA, qinq); len(drop) != 0 {
				t.Fatalf("AcceptTaggedOnly accepted 0x88A8 QinQ as C-tagged: %+v", drop)
			}
			target.SetPortVLAN(f, target.PortA, 4095, fabric.AcceptUntaggedOnly, true)
			out = f.Ingress(target.PortA, qinq)
			if len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("AcceptUntaggedOnly QinQ on PVID 4095 = %+v, want [Port:%d]", out, target.PortB)
			}
			if binary.BigEndian.Uint16(out[0].Frame[12:14]) != 0x8100 ||
				binary.BigEndian.Uint16(out[0].Frame[14:16])&0x0FFF != 4095 ||
				binary.BigEndian.Uint16(out[0].Frame[16:18]) != 0x88A8 ||
				binary.BigEndian.Uint16(out[0].Frame[20:22]) != 0x8100 {
				t.Fatalf("QinQ inner bytes altered on egress: %x", out[0].Frame[:24])
			}

			// AcceptFrameType(3) accepts both tagged and untagged frames.
			target.SetPortVLAN(f, target.PortA, 4095, fabric.AcceptFrameType(3), true)
			if out := f.Ingress(target.PortA, makeFrame(macB, macA, 0x0800)); len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("AFT(3) rejected untagged frame: %+v", out)
			}
			if out := f.Ingress(target.PortA, makeTaggedFrame(macB, macA, 4095, 0x0800)); len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("AFT(3) rejected tagged frame: %+v", out)
			}
		})

		t.Run("RMAOnNonForwardingPorts", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetRMAAction(f, 0x03, fabric.RMATrap)

			rma03 := makeFrame([6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x03}, macA, 0x888E)
			for _, st := range []fabric.STPState{fabric.STPDisabled, fabric.STPBlocking} {
				target.SetPortSTPState(f, target.PortA, st)
				if out := f.Ingress(target.PortA, rma03); len(out) != 0 {
					t.Fatalf("%v port trapped/forwarded RMA 0x03: %+v", st, out)
				}
				if _, ok := target.LookupMAC(f, macA, 1); ok {
					t.Fatalf("%v port learned SA of RMA 0x03", st)
				}
			}
			target.SetPortSTPState(f, target.PortA, fabric.STPLearning)
			if out := f.Ingress(target.PortA, rma03); len(out) != 0 {
				t.Fatalf("Learning port trapped/forwarded RMA 0x03: %+v", out)
			}
			if p, ok := target.LookupMAC(f, macA, 1); !ok || p != target.PortA {
				t.Fatalf("Learning port did not learn SA of RMA 0x03: (%d, %v)", p, ok)
			}
		})

		t.Run("L2TableEdgeCases", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC)
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			// Learn limit on station move: PortB already at limit 1 with macB.
			target.SetPortLearnLimit(f, target.PortB, 1, true)
			f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))
			f.Ingress(target.PortB, makeFrame(bcast, macB, 0x0806))
			if out := f.Ingress(target.PortB, makeFrame(bcast, macA, 0x0806)); len(out) != 0 {
				t.Fatalf("station move past learn limit with dropOnOver=true was not dropped: %+v", out)
			}
			if p, ok := target.LookupMAC(f, macA, 1); !ok || p != target.PortA {
				t.Fatalf("blocked station move altered macA port = (%d, %v), want (%d, true)", p, ok, target.PortA)
			}
			target.SetPortLearnLimit(f, target.PortB, 2, true)
			if out := f.Ingress(target.PortB, makeFrame(bcast, macA, 0x0806)); len(out) == 0 {
				t.Fatal("station move under raised limit was dropped")
			}
			if p, ok := target.LookupMAC(f, macA, 1); !ok || p != target.PortB {
				t.Fatalf("macA did not move to PortB after raising limit: (%d, %v)", p, ok)
			}

			// SA matching a static entry on another port keeps the static entry untouched and forwards normally.
			target.AddStaticMAC(f, macC, 1, target.PortC)
			if out := f.Ingress(target.PortA, makeFrame(macB, macC, 0x0800)); len(out) != 1 || out[0].Port != target.PortB {
				t.Fatalf("frame with SA matching static entry on PortC = %+v, want [Port:%d]", out, target.PortB)
			}
			if p, ok := target.LookupMAC(f, macC, 1); !ok || p != target.PortC {
				t.Fatalf("static entry overwritten by ingress SA on PortA: (%d, %v)", p, ok)
			}
		})

		t.Run("LAGAndCPUIsolationEdgeCases", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			f.SetPortAttached(target.PortC, true)

			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | uint16(1<<target.PortC) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortC, 1, fabric.AcceptAll, true)

			// CPU bit passed in trunk mask must be masked out so CPU still receives floods and CPUTX still works.
			target.SetLAGGroup(f, 0, uint16(1<<target.PortA)|uint16(1<<target.PortB)|cpuMask, fabric.LAGHashSMAC)
			if got := egressPortMask(f.Ingress(target.PortC, makeFrame(bcast, macA, 0x0806))); got&cpuMask == 0 {
				t.Fatalf("CPU bit in trunk mask suppressed CPU broadcast copy: mask=%#x", got)
			}
			if got := egressPortMask(f.CPUTX(makeFrame(bcast, swMAC, 0x0806), soc.CPUTag{Allow: false, PortMask: 1 << target.PortC}, true)); got != 1<<target.PortC {
				t.Fatalf("CPU bit in trunk mask blocked CPUTX: %#x", got)
			}
			target.SetLAGGroup(f, 0, 0, fabric.LAGHashSMAC)

			// Port isolation omitting CPU bit suppresses broadcast and SwitchMAC unicast to CPU.
			target.SetPortIsolation(f, target.PortA, uint16(1<<target.PortB)|uint16(1<<target.PortC))
			if got := egressPortMask(f.Ingress(target.PortA, makeFrame(bcast, macA, 0x0806))); got&cpuMask != 0 {
				t.Fatalf("isolation omitting CPU leaked broadcast to CPU: %#x", got)
			}
			if out := f.Ingress(target.PortA, makeFrame(swMAC, macA, 0x0800)); egressPortMask(out)&cpuMask != 0 {
				t.Fatalf("isolation omitting CPU leaked SwitchMAC unicast to CPU: %+v", out)
			}
		})

		t.Run("IGMPMLDEdgeCases", func(t *testing.T) {
			f := newPrepared(t)
			f.SetPortAttached(target.PortA, true)
			f.SetPortAttached(target.PortB, true)
			cpuMask := uint16(1) << target.Model.CPUPort
			mbr := uint16(1<<target.PortA) | uint16(1<<target.PortB) | cpuMask
			target.ConfigureVLAN(f, 1, mbr, mbr)
			target.SetPortVLAN(f, target.PortA, 1, fabric.AcceptAll, true)
			target.SetPortVLAN(f, target.PortB, 1, fabric.AcceptAll, true)

			for _, proto := range []fabric.IGMPProtocol{fabric.IGMPv1, fabric.IGMPv2, fabric.IGMPv3, fabric.MLDv1, fabric.MLDv2} {
				target.SetIGMPAction(f, target.PortA, proto, fabric.IGMPActionTrap)
			}

			// Truncated IPv4 IGMP (<8B payload) does not panic or trap as IGMP.
			truncIGMP := make([]byte, 38)
			copy(truncIGMP[0:6], []byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03})
			copy(truncIGMP[6:12], macA[:])
			binary.BigEndian.PutUint16(truncIGMP[12:14], 0x0800)
			truncIGMP[14] = 0x45
			binary.BigEndian.PutUint16(truncIGMP[16:18], 24)
			truncIGMP[23] = 2
			truncIGMP[34] = 0x16
			if got := egressPortMask(f.Ingress(target.PortA, truncIGMP)); got&(1<<target.PortB) == 0 {
				t.Fatalf("truncated IGMP was trapped instead of flooded/dropped gracefully: %#x", got)
			}

			// IPv4 IGMP with IHL > 5 (IHL=6 with 4B Router Alert option) is classified and trapped.
			ihl6 := make([]byte, 60)
			copy(ihl6[0:6], []byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03})
			copy(ihl6[6:12], macA[:])
			binary.BigEndian.PutUint16(ihl6[12:14], 0x0800)
			ihl6[14] = 0x46
			binary.BigEndian.PutUint16(ihl6[16:18], 32)
			ihl6[23] = 2
			copy(ihl6[34:38], []byte{0x94, 0x04, 0x00, 0x00}) // Router Alert option
			ihl6[38] = 0x16
			if got := egressPortMask(f.Ingress(target.PortA, ihl6)); got != cpuMask {
				t.Fatalf("IHL=6 IGMPv2 report egress = %#x, want CPU %#x", got, cpuMask)
			}

			// IPv6 MLDv2 with 8B and 16B Hop-by-Hop headers is trapped; truncated HbH does not panic or trap.
			for _, hbhLen := range []int{8, 16} {
				mld := make([]byte, 14+40+hbhLen+28)
				copy(mld[0:6], []byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x16})
				copy(mld[6:12], macA[:])
				binary.BigEndian.PutUint16(mld[12:14], 0x86DD)
				l3 := mld[14:]
				l3[0] = 0x60
				binary.BigEndian.PutUint16(l3[4:6], uint16(hbhLen+28))
				l3[6] = 0
				l3[40] = 58
				l3[41] = uint8(hbhLen/8 - 1)
				l3[40+hbhLen] = 143 // MLDv2 report
				if got := egressPortMask(f.Ingress(target.PortA, mld)); got != cpuMask {
					t.Fatalf("MLDv2 with %dB HbH egress = %#x, want CPU %#x", hbhLen, got, cpuMask)
				}
			}
			truncMLD := make([]byte, 14+40+4)
			copy(truncMLD[0:6], []byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x16})
			copy(truncMLD[6:12], macA[:])
			binary.BigEndian.PutUint16(truncMLD[12:14], 0x86DD)
			truncMLD[14] = 0x60
			truncMLD[20] = 0 // Hop-by-Hop, truncated
			if got := egressPortMask(f.Ingress(target.PortA, truncMLD)); got&(1<<target.PortB) == 0 {
				t.Fatalf("truncated MLDv2 HbH was trapped instead of forwarded gracefully: %#x", got)
			}
		})
	})
}

func makeFrame(dst, src [6]byte, etype uint16) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], etype)
	return f
}

func makeTaggedFrame(dst, src [6]byte, vid, innerEtype uint16) []byte {
	f := make([]byte, 64)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x8100)
	binary.BigEndian.PutUint16(f[14:16], vid&0x0FFF)
	binary.BigEndian.PutUint16(f[16:18], innerEtype)
	return f
}

func makeIPv4UDPFrame(dst, src [6]byte, sip, dip [4]byte) []byte {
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

func makeIGMPv2Report(dst, src [6]byte, sip, dip [4]byte) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	f[14] = 0x45
	binary.BigEndian.PutUint16(f[16:18], 28)
	f[23] = 2
	copy(f[26:30], sip[:])
	copy(f[30:34], dip[:])
	f[34] = 0x16
	copy(f[38:42], dip[:])
	return f
}

func makeMLDv1Report(dst, src [6]byte) []byte {
	f := make([]byte, 78)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x86DD)
	l3 := f[14:]
	l3[0] = 0x60
	binary.BigEndian.PutUint16(l3[4:6], 24)
	l3[6] = 58
	l3[40] = 131
	return f
}

func egressPortMask(out []soc.Egress) uint16 {
	var m uint16
	for _, e := range out {
		m |= 1 << e.Port
	}
	return m
}
