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
	var emuMicros uint64
	mux.SetPcapClock(func() uint64 { return emuMicros })
	att3 := mux.Attach(3)

	slowSrc := [6]byte{0x02, 0, 0, 0, 0, 0x01}
	arpSrc := [6]byte{0x02, 0, 0, 0, 0, 0x02}
	v4Src := [6]byte{0x02, 0, 0, 0, 0, 0x03}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	emuMicros = 100
	if _, ok := mux.ObserveCPUTX(testEthFrame(dst, slowSrc, -1, 0x8809), CPUTag{Flags: 0x0020, PortMask: 1}, true); ok {
		t.Fatal("slow-protocol frame updated CPUMAC")
	}
	if _, ok := mux.CPUMAC(); ok {
		t.Fatal("CPUMAC set after slow-protocol frame")
	}

	emuMicros = 200
	if mac, ok := mux.ObserveCPUTX(testEthFrame(dst, arpSrc, -1, 0x0806), CPUTag{}, false); !ok || mac != arpSrc {
		t.Fatalf("ARP ObserveCPUTX = (%X, %v), want (%X, true)", mac, ok, arpSrc)
	}
	if mac, ok := mux.CPUMAC(); !ok || mac != arpSrc {
		t.Fatalf("CPUMAC = (%X, %v), want (%X, true)", mac, ok, arpSrc)
	}

	emuMicros = 300
	if mac, ok := mux.ObserveCPUTX(testEthFrame(dst, v4Src, 10, 0x0800), CPUTag{Allow: true, PortMask: 2}, true); !ok || mac != v4Src {
		t.Fatalf("VLAN IPv4 ObserveCPUTX = (%X, %v), want (%X, true)", mac, ok, v4Src)
	}
	emuMicros = 400
	mux.RecordCPURXWithReason(testEthFrame(dst, slowSrc, -1, 0x0806), 2, 0, true)
	mux.EnqueueIngress(1, testEthFrame(dst, slowSrc, -1, 0x0806))
	var drained int
	emuMicros = 500
	mux.DrainIngress(func(port uint8, frame []byte) {
		if port == 1 {
			drained++
		}
	})
	if drained != 1 || mux.IngressPending() {
		t.Fatalf("DrainIngress drained=%d pending=%v", drained, mux.IngressPending())
	}
	emuMicros = 600
	if sent, drop := mux.DeliverPort(3, testEthFrame(dst, slowSrc, -1, 0x0806)); !sent || drop {
		t.Fatalf("DeliverPort(3) = (%v, %v), want (true, false)", sent, drop)
	}
	if len(att3.RX) != 1 {
		t.Fatalf("att3.RX len = %d, want 1", len(att3.RX))
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}
	gotTS := extractEPBTimestamps(t, pcapBuf.Bytes())
	wantTS := []uint64{100, 200, 300, 400, 500, 600}
	if len(gotTS) != len(wantTS) {
		t.Fatalf("EPB timestamps = %v, want %v", gotTS, wantTS)
	}
	for i := range wantTS {
		if gotTS[i] != wantTS[i] {
			t.Fatalf("EPB[%d] timestamp = %d, want %d", i, gotTS[i], wantTS[i])
		}
	}
}

func TestPortMuxDrainIngressArrivalOrder(t *testing.T) {
	mux := NewPortMux(8, 7)
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	fA := testEthFrame(dst, [6]byte{0x02, 0, 0, 0, 0, 0x0A}, -1, 0x0806)
	fB := testEthFrame(dst, [6]byte{0x02, 0, 0, 0, 0, 0x0B}, -1, 0x0806)
	fC := testEthFrame(dst, [6]byte{0x02, 0, 0, 0, 0, 0x0C}, -1, 0x0806)

	mux.EnqueueIngress(2, fA)
	mux.EnqueueIngress(0, fB)
	mux.EnqueueIngress(2, fC)

	if mux.IngressQueueLen(2) != 2 || mux.IngressQueueLen(0) != 1 {
		t.Fatalf("queue lens = (p0:%d, p2:%d), want (1, 2)", mux.IngressQueueLen(0), mux.IngressQueueLen(2))
	}

	type seen struct {
		port uint8
		tag  byte
	}
	var got []seen
	mux.DrainIngress(func(port uint8, frame []byte) {
		got = append(got, seen{port: port, tag: frame[11]})
	})
	want := []seen{{2, 0x0A}, {0, 0x0B}, {2, 0x0C}}
	if len(got) != len(want) {
		t.Fatalf("drained = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("drained[%d] = %v, want %v (all=%v)", i, got[i], want[i], got)
		}
	}
	if mux.IngressPending() || mux.IngressQueueLen(2) != 0 || mux.IngressQueueLen(0) != 0 {
		t.Fatalf("queue not empty after drain: pending=%v p0=%d p2=%d",
			mux.IngressPending(), mux.IngressQueueLen(0), mux.IngressQueueLen(2))
	}
}

func TestPortMuxSynchronousEgressSink(t *testing.T) {
	mux := NewPortMux(8, 7)
	var pcapBuf bytes.Buffer
	b := board.Profile{Name: "test", FrontToChip: []uint8{0, 1, 2, 3}}
	sink, err := NewPcapSink(&pcapBuf, nil, b, 8, 7)
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}
	mux.SetPcap(sink)
	var ts uint64
	mux.SetPcapClock(func() uint64 { return ts })

	att := mux.Attach(3)
	var got []int
	mux.SetEgressSink(func(port uint8, frame []byte) {
		if port != 3 {
			t.Errorf("unexpected egress port %d", port)
		}
		got = append(got, int(frame[0])<<8|int(frame[1]))
	})

	const total = 400
	for i := range total {
		ts = uint64(i + 1)
		f := make([]byte, 60)
		f[0], f[1] = byte(i>>8), byte(i)
		sent, dropped := mux.DeliverPort(3, f)
		if !sent || dropped {
			t.Fatalf("DeliverPort(%d) = (%v, %v), want (true, false)", i, sent, dropped)
		}
	}
	if len(got) != total {
		t.Fatalf("sink received %d frames, want %d", len(got), total)
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("got[%d] = %d, want %d", i, v, i)
		}
	}
	if mux.EgressDrops(3) != 0 || att.RXDrops.Load() != 0 || len(att.RX) != 0 {
		t.Fatalf("egressDrops=%d att.RXDrops=%d len(att.RX)=%d, want all 0",
			mux.EgressDrops(3), att.RXDrops.Load(), len(att.RX))
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}
	gotTS := extractEPBTimestamps(t, pcapBuf.Bytes())
	if len(gotTS) != total {
		t.Fatalf("pcap recorded %d frames, want %d", len(gotTS), total)
	}
}

func TestPortMuxDeliverIngressIgnoresOutOfRangePort(t *testing.T) {
	mux := NewPortMux(8, 7)
	var pcapBuf bytes.Buffer
	b := board.Profile{Name: "test", FrontToChip: []uint8{0, 1, 2, 3}}
	sink, err := NewPcapSink(&pcapBuf, nil, b, 8, 7)
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}
	mux.SetPcap(sink)

	clockCalls := 0
	mux.SetPcapClock(func() uint64 {
		clockCalls++
		return 42
	})
	fnCalls := 0
	mux.DeliverIngress(8, make([]byte, 60), func(uint8, []byte) {
		fnCalls++
	})
	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}
	if clockCalls != 0 || fnCalls != 0 {
		t.Fatalf("out-of-range DeliverIngress invoked clock=%d fn=%d, want (0, 0)", clockCalls, fnCalls)
	}
}
