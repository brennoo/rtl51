package fabricconf

import (
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Target parameterizes a switchcore fabric implementation under conformance testing.
type Target struct {
	Name      string
	Family    chip.Family
	Model     chip.ModelSpec
	PortA     uint8
	PortB     uint8
	PortC     uint8
	New       func(t *testing.T, switchMAC [6]byte) fabric.Fabric
	PrepareL2 func(f fabric.Fabric)
}

// Run executes the cross-family L2 fabric conformance suite against target.
func Run(t *testing.T, target Target) {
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
			for _, p := range []uint8{target.PortA, target.PortB, target.PortC} {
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
				if !f.InjectCPURX(dataFrame, target.PortA) {
					t.Fatal("InjectCPURX dropped data before headroom threshold")
				}
			}
			if f.InjectCPURX(dataFrame, target.PortA) {
				t.Fatal("InjectCPURX accepted data past headroom threshold")
			}
			if !f.InjectCPURX(makeFrame(bpdu, macA, 0x0026), target.PortA) {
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
	})
}

func makeFrame(dst, src [6]byte, etype uint16) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], etype)
	return f
}

func egressPortMask(out []soc.Egress) uint16 {
	var m uint16
	for _, e := range out {
		m |= 1 << e.Port
	}
	return m
}
