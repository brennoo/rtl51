package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json/v2"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/netbridge"
	"github.com/brennoo/rtl51/pkg/soc"
)

func buildTaggedFrame(dst, src [6]byte, vid uint16, innerType uint16, payloadLen int) []byte {
	f := make([]byte, 18+payloadLen)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], 0x8100)
	binary.BigEndian.PutUint16(f[14:16], vid&0x0FFF)
	binary.BigEndian.PutUint16(f[16:18], innerType)
	for i := range payloadLen {
		f[18+i] = byte(i + 1)
	}
	return f
}

func makeIdleMachine(t *testing.T, family chip.Family, chipID uint32, traceBuf *bytes.Buffer) *machine.Machine {
	t.Helper()
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], []byte{0x80, 0xFE}) // SJMP $
	tr := soc.NewTracer(traceBuf, soc.TraceSwitch, soc.TraceJSONL)
	m, err := machine.New(raw, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     family,
		ExpectedChipID: chipID,
	}, machine.Options{Tracer: tr})
	if err != nil {
		t.Fatalf("machine.New(%q): %v", family, err)
	}
	return m
}

func recvWithin(t *testing.T, att *soc.Attachment, wait time.Duration) ([]byte, bool) {
	t.Helper()
	select {
	case pkt := <-att.RX:
		return pkt, true
	case <-time.After(wait):
		return nil, false
	}
}

func decodeSwitchExplains(t *testing.T, raw []byte) []fabric.Explain {
	t.Helper()
	var out []fabric.Explain
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var rec struct {
			Category string         `json:"category"`
			Fields   fabric.Explain `json:"fields"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("json.Unmarshal(%q): %v", line, err)
		}
		if rec.Category != "switch" {
			t.Fatalf("unexpected category %q in %q", rec.Category, line)
		}
		out = append(out, rec.Fields)
	}
	return out
}

func TestMixedFamilyLabRTL837xToRTL8367(t *testing.T) {
	macA := [6]byte{0x02, 0xAA, 0x00, 0x00, 0x00, 0x01}
	macB := [6]byte{0x02, 0xBB, 0x00, 0x00, 0x00, 0x02}
	frameAB := buildTaggedFrame(macB, macA, 100, 0x0800, 42)
	frameBA := buildTaggedFrame(macA, macB, 100, 0x0800, 42)

	for _, mode := range []string{"in_memory_connect_ports", "udp_port_links"} {
		t.Run(mode, func(t *testing.T) {
			var trace837x, trace8367 bytes.Buffer
			m837x := makeIdleMachine(t, chip.FamilyRTL837x, chip.IDRTL8373, &trace837x)
			m8367 := makeIdleMachine(t, chip.FamilyRTL8367, uint32(chip.IDRTL8370B), &trace8367)

			// Configure VLAN 100 on RTL837x with ports 0, 1, and CPU port 9 tagged (untag mask = 0).
			m837x.InspectFabric(func(f fabric.Fabric) {
				f.(*rtl837x.Fabric).ASIC.VLANTable[100] = (1 << 0) | (1 << 1) | (1 << rtl837x.CPUPort)
			})

			hostA := m837x.Attach(1)
			defer m837x.Detach(1)
			hostB := m8367.Attach(1)
			defer m8367.Detach(1)
			obsC := m8367.Attach(2)
			defer m8367.Detach(2)

			var cleanup func()
			ctx := t.Context()
			if mode == "in_memory_connect_ports" {
				cleanup = netbridge.ConnectPorts(ctx, m837x, 0, m8367, 0)
			} else {
				// Pick two ephemeral localhost UDP ports and cross-connect them.
				probeA, err := net.ListenPacket("udp", "127.0.0.1:0")
				if err != nil {
					t.Fatalf("ListenPacket A: %v", err)
				}
				addrA := probeA.LocalAddr().String()
				_ = probeA.Close()

				probeB, err := net.ListenPacket("udp", "127.0.0.1:0")
				if err != nil {
					t.Fatalf("ListenPacket B: %v", err)
				}
				addrB := probeB.LocalAddr().String()
				_ = probeB.Close()

				linkA, err := netbridge.StartUDPLink(ctx, m837x, 0, addrA, addrB)
				if err != nil {
					t.Fatalf("StartUDPLink A: %v", err)
				}
				linkB, err := netbridge.StartUDPLink(ctx, m8367, 0, addrB, addrA)
				if err != nil {
					linkA.Close()
					t.Fatalf("StartUDPLink B: %v", err)
				}
				cleanup = func() {
					linkA.Close()
					linkB.Close()
				}
			}
			defer cleanup()

			stepBoth := func() {
				m837x.StepBatch(16)
				m8367.StepBatch(16)
			}

			// 1. A -> B on VID 100: floods across trunk port 0 to B (and initial flood hits C).
			m837x.IngressFrame(1, frameAB)
			for range 20 {
				stepBoth()
				if len(hostB.RX) > 0 && len(obsC.RX) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			gotB, ok := recvWithin(t, hostB, time.Second)
			if !ok || !bytes.Equal(gotB, frameAB) {
				t.Fatalf("hostB initial VID-100 frame = (%x, %v), want %x", gotB, ok, frameAB)
			}
			if _, ok := recvWithin(t, obsC, time.Second); !ok {
				t.Fatal("observer C did not see initial unknown-unicast flood")
			}

			// 2. B -> A reply on VID 100: m8367 learned MAC_A on trunk port 0 so C must NOT see it,
			// while m837x learned MAC_B on trunk port 0 so A receives it.
			m8367.IngressFrame(1, frameBA)
			for range 20 {
				stepBoth()
				if len(hostA.RX) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			gotA, ok := recvWithin(t, hostA, time.Second)
			if !ok || !bytes.Equal(gotA, frameBA) {
				t.Fatalf("hostA VID-100 reply = (%x, %v), want %x", gotA, ok, frameBA)
			}
			if extra, leaked := recvWithin(t, obsC, 30*time.Millisecond); leaked {
				t.Fatalf("observer C unexpectedly saw unicast B->A reply: %x", extra)
			}

			// 3. Second A -> B on VID 100: m8367 now knows MAC_B -> port 1, so C must NOT see it.
			m837x.IngressFrame(1, frameAB)
			for range 20 {
				stepBoth()
				if len(hostB.RX) > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			gotB2, ok := recvWithin(t, hostB, time.Second)
			if !ok || !bytes.Equal(gotB2, frameAB) {
				t.Fatalf("hostB known-unicast VID-100 = (%x, %v), want %x", gotB2, ok, frameAB)
			}
			if extra, leaked := recvWithin(t, obsC, 30*time.Millisecond); leaked {
				t.Fatalf("observer C unexpectedly saw known-unicast A->B: %x", extra)
			}

			exp837x := decodeSwitchExplains(t, trace837x.Bytes())
			exp8367 := decodeSwitchExplains(t, trace8367.Bytes())
			if len(exp837x) < 3 || exp837x[0].Family != "rtl837x" || exp837x[0].Classified != 100 ||
				exp837x[0].Action != fabric.ActionFlood || exp837x[1].Action != fabric.ActionForward {
				t.Fatalf("unexpected rtl837x explain trace: %+v", exp837x)
			}
			if len(exp8367) < 3 || exp8367[0].Family != "rtl8367" || exp8367[0].OuterVID != 100 ||
				exp8367[0].Action != fabric.ActionFlood || exp8367[1].Action != fabric.ActionForward || exp8367[2].Action != fabric.ActionForward {
				t.Fatalf("unexpected rtl8367 explain trace: %+v", exp8367)
			}
		})
	}
}
