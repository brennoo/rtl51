package rtl8367

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func makeEthFrame(dst, src [6]byte, etherType uint16) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	f[12] = byte(etherType >> 8)
	f[13] = byte(etherType)
	return f
}

func TestSwitchL2ForwardingAndTrapping(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}
	bpduMAC := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	mcastMAC := [6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	for _, tc := range []struct {
		name    string
		chipID  uint16
		cpuPort uint8
		frontA  uint8
		frontB  uint8
		frontC  uint8
	}{
		{"RTL8367C", ChipIDRTL8367C, 7, 0, 2, 4},
		{"RTL8370B", ChipIDRTL8370B, 10, 0, 3, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewASIC(tc.chipID)
			a.SetPortAttached(tc.frontA, true)
			a.SetPortAttached(tc.frontB, true)
			a.SetPortAttached(tc.frontC, true)

			sw := NewSwitch(a)
			sw.MAC = swMAC

			// 1. Unknown unicast floods to other attached front ports only.
			out := sw.Ingress(tc.frontA, makeEthFrame(macB, macA, 0x0800))
			if len(out) != 2 || out[0].Port != tc.frontB || out[1].Port != tc.frontC {
				t.Fatalf("unknown unicast flood = %+v", out)
			}

			// 2. macA learned on frontA: unicast from frontB -> macA forwards strictly to frontA.
			out = sw.Ingress(tc.frontB, makeEthFrame(macA, macB, 0x0800))
			if len(out) != 1 || out[0].Port != tc.frontA {
				t.Fatalf("directed unicast forward = %+v, want [%d]", out, tc.frontA)
			}

			// 3. Same-port hairpin is dropped.
			if out := sw.Ingress(tc.frontA, makeEthFrame(macA, macB, 0x0800)); len(out) != 0 {
				t.Fatalf("same-port hairpin not dropped: %+v", out)
			}

			// 4. Broadcast traps to CPU port AND floods attached front ports (excluding ingress port).
			out = sw.Ingress(tc.frontA, makeEthFrame(bcastMAC, macA, 0x0806))
			if len(out) != 3 || out[0].Port != tc.cpuPort || out[1].Port != tc.frontB || out[2].Port != tc.frontC {
				t.Fatalf("broadcast = %+v, want cpu=%d plus front=%d,%d", out, tc.cpuPort, tc.frontB, tc.frontC)
			}

			// 5. IEEE 01:80:C2:00:00:xx control frame traps ONLY to CPU port.
			out = sw.Ingress(tc.frontB, makeEthFrame(bpduMAC, macB, 0x0026))
			if len(out) != 1 || out[0].Port != tc.cpuPort {
				t.Fatalf("BPDU trap = %+v, want [cpu=%d]", out, tc.cpuPort)
			}

			// 6. SwitchMAC unicast traps ONLY to CPU port, and frames with SA==swMAC are not learned.
			out = sw.Ingress(tc.frontB, makeEthFrame(swMAC, macB, 0x0800))
			if len(out) != 1 || out[0].Port != tc.cpuPort {
				t.Fatalf("SwitchMAC trap = %+v, want [cpu=%d]", out, tc.cpuPort)
			}
			sw.Ingress(tc.frontA, makeEthFrame(macC, swMAC, 0x0800))
			if _, learned := a.LookupL2Unicast(swMAC, 0, 0, false); learned {
				t.Fatal("switch's own MAC unexpectedly learned into L2 LUT")
			}

			// 7. Non-link-local multicast floods front ports without trapping to CPU.
			out = sw.Ingress(tc.frontA, makeEthFrame(mcastMAC, macA, 0x0800))
			if len(out) != 2 || out[0].Port != tc.frontB || out[1].Port != tc.frontC {
				t.Fatalf("multicast flood = %+v", out)
			}

			// 8. CPUTX: explicit PortMask without Allow sends to masked attached ports.
			tx := sw.CPUTX(makeEthFrame(macC, swMAC, 0x0800), soc.CPUTag{PortMask: (1 << tc.frontC) | (1 << 6)}, true)
			if len(tx) != 1 || tx[0].Port != tc.frontC {
				t.Fatalf("CPUTX explicit mask = %+v, want [%d]", tx, tc.frontC)
			}

			// 9. CPUTX with Allow=true honors learned MAC inside allowed mask.
			tx = sw.CPUTX(makeEthFrame(macA, swMAC, 0x0800), soc.CPUTag{
				PortMask: (1 << tc.frontA) | (1 << tc.frontB),
				Allow:    true,
			}, true)
			if len(tx) != 1 || tx[0].Port != tc.frontA {
				t.Fatalf("CPUTX Allow learned = %+v, want [%d]", tx, tc.frontA)
			}

			// 9b. CPUTX with a CPU tag specifying PortMask == 0 must forward nowhere regardless of Allow.
			for _, allow := range []bool{false, true} {
				if tx := sw.CPUTX(makeEthFrame(macA, swMAC, 0x0800), soc.CPUTag{PortMask: 0, Allow: allow}, true); len(tx) != 0 {
					t.Fatalf("CPUTX PortMask=0 Allow=%v = %+v, want empty", allow, tx)
				}
			}

			// Verify Ingress and CPUTX incremented RX MIB counters on frontA and CPU port.
			if got := a.ReadMIB32(tc.frontA, MIBOffIfInUcastPkts); got == 0 {
				t.Fatalf("frontA ifInUcastPkts = %d, want > 0", got)
			}
			if got := a.ReadMIB32(tc.cpuPort, MIBOffIfInUcastPkts); got == 0 {
				t.Fatalf("cpuPort ifInUcastPkts = %d, want > 0", got)
			}

			// 10. Detaching learned dstPort falls back to flooding remaining attached ports.
			a.SetPortAttached(tc.frontB, false)
			out = sw.Ingress(tc.frontA, makeEthFrame(macB, macA, 0x0800))
			if len(out) != 1 || out[0].Port != tc.frontC {
				t.Fatalf("detached dstPort fallback flood = %+v, want [%d]", out, tc.frontC)
			}

			// 11. SwitchResetBit (0x0002) clears learned MAC table and NIC state without triggering soft reset.
			var softResets int
			f, err := New(fabric.Config{ChipID: uint32(tc.chipID), SwitchMAC: swMAC}, fabric.Callbacks{
				OnSoftReset: func() { softResets++ },
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			f.SetPortAttached(tc.frontB, true)
			f.Ingress(tc.frontB, makeEthFrame(macA, macB, 0x0800))
			f.InjectCPURX(makeEthFrame(bcastMAC, macB, 0x0806), tc.frontB, 0)
			if f.ASIC.PortLearnCount(tc.frontB) == 0 || f.NIC.Core().RXQueueLen() == 0 {
				t.Fatal("expected non-empty L2 LUT and rxQueue before SwitchResetBit")
			}
			f.ASIC.WriteReg16(RegChipReset, SwitchResetBit)
			if f.ASIC.PortLearnCount(tc.frontB) != 0 || f.NIC.Core().RXQueueLen() != 0 || softResets != 0 {
				t.Fatalf("SwitchResetBit state: macs=%d rxQueue=%d softResets=%d",
					f.ASIC.PortLearnCount(tc.frontB), f.NIC.Core().RXQueueLen(), softResets)
			}
		})
	}
}

func TestSwitchCPUTXExplainActions(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	swMAC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x99}

	var buf bytes.Buffer
	tr := soc.NewTracer(&buf, soc.TraceSwitch, soc.TraceJSONL)
	f, err := New(fabric.Config{
		ChipID:    uint32(ChipIDRTL8370B),
		SwitchMAC: swMAC,
		Tracer:    tr,
	}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f.SetPortAttached(0, true)
	f.SetPortAttached(1, true)
	// Learn macA on port 0 so Allow=true can forward directly to port 0.
	f.Ingress(0, makeEthFrame(swMAC, macA, 0x0800))
	buf.Reset()

	readAction := func() fabric.Action {
		var rec struct {
			Fields fabric.Explain `json:"fields"`
		}
		line := strings.TrimSpace(buf.String())
		buf.Reset()
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("json.Unmarshal(%q): %v", line, err)
		}
		return rec.Fields.Action
	}

	// 1. hasTag && !tag.Allow floods exact port mask -> must explain as flood.
	f.CPUTX(makeEthFrame(macA, swMAC, 0x0800), soc.CPUTag{PortMask: (1 << 0) | (1 << 1), Allow: false}, true)
	if got := readAction(); got != fabric.ActionFlood {
		t.Fatalf("CPUTX(!Allow) action = %q, want %q", got, fabric.ActionFlood)
	}

	// 2. hasTag && tag.Allow with unknown DA floods -> ActionFlood.
	f.CPUTX(makeEthFrame(macB, swMAC, 0x0800), soc.CPUTag{PortMask: (1 << 0) | (1 << 1), Allow: true}, true)
	if got := readAction(); got != fabric.ActionFlood {
		t.Fatalf("CPUTX(Allow, unknown) action = %q, want %q", got, fabric.ActionFlood)
	}

	// 3. hasTag && tag.Allow with learned DA forwards -> ActionForward.
	f.CPUTX(makeEthFrame(macA, swMAC, 0x0800), soc.CPUTag{PortMask: (1 << 0) | (1 << 1), Allow: true}, true)
	if got := readAction(); got != fabric.ActionForward {
		t.Fatalf("CPUTX(Allow, known) action = %q, want %q", got, fabric.ActionForward)
	}
}
