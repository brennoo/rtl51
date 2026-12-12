package soc

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/board"
)

func testEthFrame(dst, src [6]byte, vid int, etype uint16) []byte {
	f := make([]byte, 0, 60)
	f = append(f, dst[:]...)
	f = append(f, src[:]...)
	if vid >= 0 {
		f = binary.BigEndian.AppendUint16(f, 0x8100)
		f = binary.BigEndian.AppendUint16(f, uint16(vid))
	}
	f = binary.BigEndian.AppendUint16(f, etype)
	for len(f) < 60 {
		f = append(f, 0)
	}
	return f
}

func TestPortMuxQueuesAndDrops(t *testing.T) {
	mux := NewPortMux(8, 7)
	if mux.NumChipPorts() != 8 || mux.CPUPort() != 7 {
		t.Fatalf("ports = (%d, %d), want (8, 7)", mux.NumChipPorts(), mux.CPUPort())
	}

	frame := make([]byte, 60)
	for range MaxPortQueueDepth {
		acc, drop := mux.EnqueueIngress(2, frame)
		if !acc || drop {
			t.Fatalf("EnqueueIngress within cap = (%v, %v), want (true, false)", acc, drop)
		}
	}
	if !mux.IngressPending() || mux.IngressQueueLen(2) != MaxPortQueueDepth {
		t.Fatalf("pending=%v len=%d", mux.IngressPending(), mux.IngressQueueLen(2))
	}
	for range 3 {
		acc, drop := mux.EnqueueIngress(2, frame)
		if acc || !drop {
			t.Fatalf("EnqueueIngress over cap = (%v, %v), want (false, true)", acc, drop)
		}
	}
	if got := mux.IngressDrops(2); got != 3 {
		t.Fatalf("IngressDrops(2) = %d, want 3", got)
	}
	// Out-of-range port is neither accepted nor counted as a drop.
	if acc, drop := mux.EnqueueIngress(8, frame); acc || drop {
		t.Fatalf("out-of-range EnqueueIngress = (%v, %v), want (false, false)", acc, drop)
	}

	att := mux.Attach(3)
	for range MaxPortQueueDepth {
		if sent, drop := mux.DeliverPort(3, frame); !sent || drop {
			t.Fatalf("DeliverPort within cap = (%v, %v), want (true, false)", sent, drop)
		}
	}
	for range 4 {
		if sent, drop := mux.DeliverPort(3, frame); sent || !drop {
			t.Fatalf("DeliverPort over cap = (%v, %v), want (false, true)", sent, drop)
		}
	}
	if att.RXDrops.Load() != 4 || mux.EgressDrops(3) != 4 {
		t.Fatalf("egress drops = (%d, %d), want (4, 4)", att.RXDrops.Load(), mux.EgressDrops(3))
	}

	// Reset clears queued ingress while keeping attachments intact.
	mux.Reset()
	if mux.IngressPending() || mux.Attachment(3) != att {
		t.Fatalf("after Reset: pending=%v att=%v", mux.IngressPending(), mux.Attachment(3))
	}
	mux.Detach(3)
	if mux.Attachment(3) != nil {
		t.Fatal("Detach did not clear port 3 attachment")
	}
}

func TestPortMuxCPUMACAndPcap(t *testing.T) {
	mux := NewPortMux(8, 7)
	var pcapBuf bytes.Buffer
	b := board.Profile{Name: "test", FrontToChip: []uint8{0, 1, 2, 3}}
	sink, err := NewPcapSink(&pcapBuf, nil, b, 8, 7)
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}
	mux.SetPcap(sink)

	slowSrc := [6]byte{0x02, 0, 0, 0, 0, 0x01}
	arpSrc := [6]byte{0x02, 0, 0, 0, 0, 0x02}
	v4Src := [6]byte{0x02, 0, 0, 0, 0, 0x03}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	if _, ok := mux.ObserveCPUTX(testEthFrame(dst, slowSrc, -1, 0x8809), CPUTag{Flags: 0x0020, PortMask: 1}, true); ok {
		t.Fatal("slow-protocol frame updated CPUMAC")
	}
	if _, ok := mux.CPUMAC(); ok {
		t.Fatal("CPUMAC set after slow-protocol frame")
	}

	if mac, ok := mux.ObserveCPUTX(testEthFrame(dst, arpSrc, -1, 0x0806), CPUTag{}, false); !ok || mac != arpSrc {
		t.Fatalf("ARP ObserveCPUTX = (%X, %v), want (%X, true)", mac, ok, arpSrc)
	}
	if mac, ok := mux.CPUMAC(); !ok || mac != arpSrc {
		t.Fatalf("CPUMAC = (%X, %v), want (%X, true)", mac, ok, arpSrc)
	}

	if mac, ok := mux.ObserveCPUTX(testEthFrame(dst, v4Src, 10, 0x0800), CPUTag{Allow: true, PortMask: 2}, true); !ok || mac != v4Src {
		t.Fatalf("VLAN IPv4 ObserveCPUTX = (%X, %v), want (%X, true)", mac, ok, v4Src)
	}
	mux.RecordCPURX(testEthFrame(dst, slowSrc, -1, 0x0806), 2)
	mux.EnqueueIngress(1, testEthFrame(dst, slowSrc, -1, 0x0806))
	var drained int
	mux.DrainIngress(func(port uint8, frame []byte) {
		if port == 1 {
			drained++
		}
	})
	if drained != 1 || mux.IngressPending() {
		t.Fatalf("DrainIngress drained=%d pending=%v", drained, mux.IngressPending())
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}
	if pcapBuf.Len() == 0 {
		t.Fatal("expected pcapng output")
	}
}
