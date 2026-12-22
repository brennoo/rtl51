package rtl8367

import (
	"bytes"
	"encoding/binary"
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
	binary.BigEndian.PutUint16(f[12:14], etherType)
	return f
}

func makeIPv4Frame(dst, src [6]byte, proto byte, sip, dip [4]byte, l4 []byte, minLen int) []byte {
	totalLen := 20 + len(l4)
	f := make([]byte, max(minLen, 14+totalLen))
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0800)
	ip := f[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(totalLen))
	ip[8] = 64
	ip[9] = proto
	copy(ip[12:16], sip[:])
	copy(ip[16:20], dip[:])
	copy(ip[20:], l4)
	return f
}

func makeIPv4UDP(dst, src [6]byte, sip, dip [4]byte, sport, dport uint16, payload []byte, minLen int) []byte {
	udp := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(udp[0:2], sport)
	binary.BigEndian.PutUint16(udp[2:4], dport)
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	copy(udp[8:], payload)
	return makeIPv4Frame(dst, src, 17, sip, dip, udp, minLen)
}

func TestSwitchL2ForwardingAndTrapping(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}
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

			// Learn macA on frontA and macB on frontB; verify non-link-local multicast floods front ports without CPU trap.
			sw.Ingress(tc.frontA, makeEthFrame(macB, macA, 0x0800))
			sw.Ingress(tc.frontB, makeEthFrame(macA, macB, 0x0800))
			out := sw.Ingress(tc.frontA, makeEthFrame(mcastMAC, macA, 0x0800))
			if len(out) != 2 || out[0].Port != tc.frontB || out[1].Port != tc.frontC {
				t.Fatalf("multicast flood = %+v", out)
			}

			// Verify Ingress and CPUTX incremented RX MIB counters on frontA and CPU port.
			sw.CPUTX(makeEthFrame(macC, swMAC, 0x0800), soc.CPUTag{PortMask: 1 << tc.frontC}, true)
			if got := a.ReadMIB32(tc.frontA, MIBOffIfInUcastPkts); got == 0 {
				t.Fatalf("frontA ifInUcastPkts = %d, want > 0", got)
			}
			if got := a.ReadMIB32(tc.cpuPort, MIBOffIfInUcastPkts); got == 0 {
				t.Fatalf("cpuPort ifInUcastPkts = %d, want > 0", got)
			}

			// Detaching learned dstPort falls back to flooding remaining attached ports.
			a.SetPortAttached(tc.frontB, false)
			out = sw.Ingress(tc.frontA, makeEthFrame(macB, macA, 0x0800))
			if len(out) != 1 || out[0].Port != tc.frontC {
				t.Fatalf("detached dstPort fallback flood = %+v, want [%d]", out, tc.frontC)
			}

			// SwitchResetBit (0x0002) clears learned MAC table and NIC state without triggering soft reset.
			var softResets int
			f := New(fabric.Config{ChipID: uint32(tc.chipID), SwitchMAC: swMAC}, fabric.Callbacks{
				OnSoftReset: func() { softResets++ },
			})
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
	f := New(fabric.Config{
		ChipID:    uint32(ChipIDRTL8370B),
		SwitchMAC: swMAC,
		Tracer:    tr,
	}, fabric.Callbacks{})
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
