package soc

import (
	"bytes"
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func makeTestFrame(dst, src [6]byte, etype uint16, payloadLen int) []byte {
	f := make([]byte, 14+payloadLen)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], etype)
	return f
}

func makeUDPIPv4Frame(srcMAC, dstMAC [6]byte, udpPayloadLen int) []byte {
	totalLen := 20 + 8 + udpPayloadLen
	eth := make([]byte, 14+totalLen)
	copy(eth[0:6], dstMAC[:])
	copy(eth[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)

	ip := eth[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(totalLen))
	ip[8] = 64
	ip[9] = 17
	copy(ip[12:16], []byte{192, 168, 0, 1})
	copy(ip[16:20], []byte{192, 168, 0, 2})

	udp := ip[20:]
	binary.BigEndian.PutUint16(udp[0:2], 1000)
	binary.BigEndian.PutUint16(udp[2:4], 80)
	binary.BigEndian.PutUint16(udp[4:6], uint16(8+udpPayloadLen))
	return eth
}

func TestNICCoreLEAndBEModes(t *testing.T) {
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	shortFrame := makeTestFrame(bcast, src, 0x0806, 28) // 42 bytes; +8 tag = 50 -> padded

	t.Run("little_endian_837x", func(t *testing.T) {
		n := NewNICCore(NICConfig{
			RXRingBytes:      0x2800,
			TXRingBytes:      0x1000,
			DescLenOffset:    4,
			DescLenBigEndian: false,
			MinRXTaggedLen:   68,
			RXIntBit:         0x02,
		})
		if n.InjectRXFrameWithReason(make([]byte, 13), 1, 0) {
			t.Fatal("InjectRXFrameWithReason accepted undersized <14B frame")
		}
		if !n.InjectRXFrameWithReason(shortFrame, 3, 0) {
			t.Fatal("InjectRXFrameWithReason dropped valid frame on empty queue")
		}
		if got := n.RXAvailableBytes(); got != 8+68 {
			t.Fatalf("RXAvailableBytes = %d, want 76", got)
		}
		var ring [80]byte
		n.ReadRXDMA(0, ring[:], 0, 80)
		if got := binary.LittleEndian.Uint16(ring[4:6]); got != 68 {
			t.Fatalf("LE desc length = %d, want 68", got)
		}
		if ring[3] != 3 || binary.BigEndian.Uint16(ring[20:22]) != RTLTagEtherType {
			t.Fatalf("unexpected RX desc/tag header: port=%d etype=0x%04X", ring[3], binary.BigEndian.Uint16(ring[20:22]))
		}
	})

	t.Run("big_endian_8367_and_dynamic_min_len", func(t *testing.T) {
		minLen := 72
		n := NewNICCore(NICConfig{
			RXRingBytes:        0x1800,
			TXRingBytes:        0x1000,
			DescLenOffset:      6,
			DescLenBigEndian:   true,
			MinRXTaggedLen:     72,
			MinRXTaggedLenFunc: func() int { return minLen },
			RXIntBit:           0x80,
		})
		if !n.InjectRXFrameWithReason(shortFrame, 2, 0) {
			t.Fatal("InjectRXFrameWithReason(72) failed")
		}
		var ring [80]byte
		n.ReadRXDMA(0, ring[:], 0, 80)
		if got := binary.BigEndian.Uint16(ring[6:8]); got != 72 {
			t.Fatalf("BE desc length = %d, want 72", got)
		}
		n.ConsumeRX()
		minLen = 64
		if !n.InjectRXFrameWithReason(shortFrame, 4, 0) {
			t.Fatal("InjectRXFrameWithReason(64) failed")
		}
		n.ReadRXDMA(0, ring[:], 0, 72)
		if got := binary.BigEndian.Uint16(ring[6:8]); got != 64 {
			t.Fatalf("BE dynamic desc length = %d, want 64", got)
		}
	})
}

func TestNICCoreTXDrainResyncChecksumAndSFR(t *testing.T) {
	n := NewNICCore(NICConfig{
		RXRingBytes:      0x1800,
		TXRingBytes:      0x1000,
		DescLenOffset:    6,
		DescLenBigEndian: true,
		MinRXTaggedLen:   72,
		RXIntBit:         0x80,
	})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	n.AttachSFRs(cpu)

	eth1 := makeUDPIPv4Frame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 16)
	tagged := FormatCPUTaggedFrame(eth1, 0x0040, 0x000A)
	pkt := make([]byte, 8+len(tagged))
	pkt[1] = 0x07 // request checksum offload
	binary.BigEndian.PutUint16(pkt[6:8], uint16(len(tagged)))
	copy(pkt[8:], tagged)

	copy(cpu.XDATA[0x0200:], pkt)
	words8 := byte((len(pkt) + 7) / 8)
	cpu.SetRawSFR(SFR_NIC_DATA_H, 0x02)
	cpu.SetRawSFR(SFR_NIC_DATA_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_H, 0x80)
	cpu.SetRawSFR(SFR_NIC_RING_L, 0x00)
	cpu.WriteDirect(SFR_NIC_CTRL, words8)

	frames := n.DrainTX()
	if len(frames) != 1 || !frames[0].HasTag || frames[0].Tag.PortMask != 0x000A {
		t.Fatalf("DrainTX got %+v", frames)
	}
	if frames[0].Eth[14+10] == 0 && frames[0].Eth[14+11] == 0 {
		t.Fatal("IPv4 checksum not offloaded")
	}
	if frames[0].Eth[14+20+6] == 0 && frames[0].Eth[14+20+7] == 0 {
		t.Fatal("UDP checksum not offloaded")
	}
	if n.TXSlot() != uint16(words8) || n.TXResyncs() != 0 {
		t.Fatalf("txSlot=%d resyncs=%d, want (%d, 0)", n.TXSlot(), n.TXResyncs(), words8)
	}

	// Bad length descriptor must trigger resync without emitting a frame.
	bad := make([]byte, 16)
	binary.BigEndian.PutUint16(bad[6:8], 2000)
	copy(cpu.XDATA[0x0300:], bad)
	n.WriteTXDMA(int(words8)*8, cpu.XDATA[:], 0x0300, 16)
	if out := n.DrainTX(); len(out) != 0 || n.TXResyncs() != 1 {
		t.Fatalf("bad TX descriptor: out=%d resyncs=%d, want (0, 1)", len(out), n.TXResyncs())
	}
	// Write behind txSlot triggers resync without advancing txHead.
	n.WriteTXDMA(0, cpu.XDATA[:], 0x0300, 16)
	if n.TXResyncs() != 2 {
		t.Fatalf("write behind txSlot: resyncs=%d, want 2", n.TXResyncs())
	}
}

func TestNICCoreControlPreemptionAndIRQ(t *testing.T) {
	n := NewNICCore(NICConfig{
		RXRingBytes:      0x2800,
		TXRingBytes:      0x1000,
		DescLenOffset:    4,
		DescLenBigEndian: false,
		MinRXTaggedLen:   68,
		RXIntBit:         0x02,
	})
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	bpduMAC := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	flood := makeTestFrame(bcast, src, 0x0806, 46)
	bpdu := makeTestFrame(bpduMAC, src, 0x0026, 46)

	for range MaxNICRXQueueDepth - NICRXControlHeadroom {
		if !n.InjectRXFrameWithReason(flood, 1, 0) {
			t.Fatal("unexpected drop before data cap")
		}
	}
	if n.InjectRXFrameWithReason(flood, 1, 0) {
		t.Fatal("expected data drop past control headroom cap")
	}
	if !n.InjectRXFrameWithReason(bpdu, 2, 0) {
		t.Fatal("expected control frame to use reserved headroom")
	}

	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	// IE1 reflects RXIE && RXIS on the int1_n pin even when IE.EX1 == 0 (polling).
	n.PumpIRQ(cpu, false)
	if cpu.ReadDirect(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 asserted while RXIE disabled")
	}
	n.PumpIRQ(cpu, true)
	if cpu.ReadDirect(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 not asserted while RXIE and RXIS set with IE.EX1=0")
	}
	// Masking RXIE de-asserts int1_n / IE1 immediately.
	n.PumpIRQ(cpu, false)
	if cpu.ReadDirect(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 stayed asserted after RXIE disabled")
	}
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // EX1=1
	n.PumpIRQ(cpu, true)
	if cpu.ReadDirect(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 not asserted when RXIE and EX1 enabled")
	}

	// W1C clears RXIS, PumpIRQ de-asserts IE1, ConsumeRX re-arms while frames remain,
	// and stages the prioritized BPDU next.
	n.ClearIntStatus(0x02)
	if n.IntStatus()&0x02 != 0 {
		t.Fatal("RXIS not cleared after ClearIntStatus")
	}
	n.PumpIRQ(cpu, true)
	if cpu.ReadDirect(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 stayed asserted after RXIS cleared")
	}
	n.ConsumeRX()
	if n.IntStatus()&0x02 == 0 {
		t.Fatal("RXIS not re-armed while frames remain")
	}
	var staged [16]byte
	n.ReadRXDMA(8, staged[:], 0, 6)
	if !bytes.Equal(staged[:6], bpduMAC[:]) {
		t.Fatalf("next staged dst = %x, want BPDU %x", staged[:6], bpduMAC)
	}

	n.Reset()
	if n.RXQueueLen() != 0 || n.IntStatus() != 0 || n.TXSlot() != 0 {
		t.Fatal("Reset did not clear NICCore state")
	}
}

func TestNICCoreRingWrapDMA(t *testing.T) {
	n := NewNICCore(NICConfig{
		RXRingBytes:      0x40, // 64 bytes
		TXRingBytes:      0x40, // 8 slots
		DescLenOffset:    6,
		DescLenBigEndian: true,
		MinRXTaggedLen:   14,
		RXIntBit:         0x80,
	})

	// 1. ReadRXDMA wraps across rxRing end and clamps to xdata end.
	for i := range n.rxRing {
		n.rxRing[i] = byte(i + 1)
	}
	xdata := make([]byte, 0x10000)
	n.ReadRXDMA(0x3C, xdata, 0xFFFA, 8)
	wantRX := []byte{0x3D, 0x3E, 0x3F, 0x40, 0x01, 0x02}
	if !bytes.Equal(xdata[0xFFFA:], wantRX) {
		t.Fatalf("ReadRXDMA wrap+clamp got %x, want %x", xdata[0xFFFA:], wantRX)
	}

	// 2. writeTXRingDMA wraps both across 64KB xdata end and TX ring end, then DrainTX unwraps.
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	eth := makeTestFrame(bcast, src, 0x0806, 6) // 20B frame
	pkt := make([]byte, 8+len(eth))             // 28B -> 4 slots = 32B
	binary.BigEndian.PutUint16(pkt[6:8], uint16(len(eth)))
	copy(pkt[8:], eth)

	// Advance txSlot & txHead to slot 6 (ringOff = 48), leaving 16 bytes to wrap across ring end.
	n.txSlot = 6
	n.txHead = 6
	copy(xdata[0xFFFA:], pkt[:6])
	copy(xdata[:len(pkt)-6], pkt[6:])
	n.WriteTXDMA(6*8, xdata, 0xFFFA, len(pkt))

	frames := n.DrainTX()
	if len(frames) != 1 || !bytes.Equal(frames[0].Eth, eth) {
		t.Fatalf("DrainTX after wrap got %+v, want %x", frames, eth)
	}
}

func TestNICCoreTraceNICAndIRQ(t *testing.T) {
	var buf bytes.Buffer
	tr := NewTracer(&buf, TraceNIC|TraceIRQ, TraceJSONL)

	n := NewNICCore(NICConfig{
		RXRingBytes:      0x400,
		TXRingBytes:      0x400,
		DescLenOffset:    4,
		DescLenBigEndian: false,
		MinRXTaggedLen:   64,
		RXIntBit:         0x02,
	})
	n.SetTracer(tr)

	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	n.AttachSFRs(cpu)
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // enable EX1

	// Undersized drop emits rx-drop.
	if n.InjectRXFrameWithReason(make([]byte, 8), 1, 0) {
		t.Fatal("expected undersized frame drop")
	}

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	eth := makeTestFrame(bcast, src, 0x0806, 28)
	if !n.InjectRXFrameWithReason(eth, 2, 0) {
		t.Fatal("InjectRXFrameWithReason failed")
	}

	// Level-driven IRQ emits assert once while held, deassert on drop, and assert again on re-drive.
	n.PumpIRQ(cpu, true)
	n.PumpIRQ(cpu, true)
	n.PumpIRQ(cpu, false)
	n.PumpIRQ(cpu, true)

	// DMA RX read via SFRs captures CPU context and dma-rx.
	cpu.SetRawSFR(SFR_NIC_DATA_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_DATA_H, 0x10)
	cpu.SetRawSFR(SFR_NIC_RING_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_H, 0x00)
	cpu.WriteDirect(SFR_NIC_CTRL, 8) // 64 bytes
	n.ConsumeRX()

	// DMA TX write via SFRs followed by DrainTX emits dma-tx and tx-drain.
	pkt := make([]byte, 8+len(eth))
	binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(eth)))
	copy(pkt[8:], eth)
	copy(cpu.XDATA[0x2000:], pkt)
	cpu.SetRawSFR(SFR_NIC_DATA_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_DATA_H, 0x20)
	cpu.SetRawSFR(SFR_NIC_RING_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_H, 0x80)
	cpu.WriteDirect(SFR_NIC_CTRL, byte((len(pkt)+7)/8))
	if out := n.DrainTX(); len(out) != 1 {
		t.Fatalf("DrainTX len = %d, want 1", len(out))
	}

	type traceLine struct {
		Category string `json:"category"`
		Op       string `json:"op"`
	}
	var irqAssertCount, irqDeassertCount int
	ops := make(map[string]int)
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var rec traceLine
		if err := jsonv2.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal trace line %q: %v", line, err)
		}
		if rec.Category == "irq" && rec.Op == "assert" {
			irqAssertCount++
		}
		if rec.Category == "irq" && rec.Op == "deassert" {
			irqDeassertCount++
		}
		ops[rec.Category+":"+rec.Op]++
	}
	if irqAssertCount != 2 || irqDeassertCount != 1 {
		t.Fatalf("irq assert=%d deassert=%d, want 2 and 1\nlog:\n%s", irqAssertCount, irqDeassertCount, buf.String())
	}
	for _, want := range []string{"nic:rx-drop", "nic:rx-inject", "nic:dma-rx", "nic:rx-consume", "nic:dma-tx", "nic:tx-drain"} {
		if ops[want] == 0 {
			t.Fatalf("missing expected trace event %q; ops=%v", want, ops)
		}
	}
}

func TestNICCoreIndependentTXOffloadFlags(t *testing.T) {
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	for _, tc := range []struct {
		name     string
		offload  byte
		wantIPv4 bool
		wantUDP  bool
	}{
		{"crc_only_bit8", TXOffloadCRC, false, false},
		{"ipv4_only_bit9", TXOffloadIPv4, true, false},
		{"l4_only_bit10", TXOffloadL4, false, true},
		{"all_bits", TXOffloadCRC | TXOffloadIPv4 | TXOffloadL4, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := NewNICCore(NICConfig{
				RXRingBytes:      0x400,
				TXRingBytes:      0x400,
				DescLenOffset:    4,
				DescLenBigEndian: false,
				MinRXTaggedLen:   68,
				RXIntBit:         0x02,
			})
			eth := makeUDPIPv4Frame(src, dst, 12)
			pkt := make([]byte, 8+len(eth))
			pkt[1] = tc.offload
			binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(eth)))
			copy(pkt[8:], eth)
			var xdata [0x1000]byte
			copy(xdata[:], pkt)
			n.WriteTXDMA(0, xdata[:], 0, ((len(pkt)+7)/8)*8)

			out := n.DrainTX()
			if len(out) != 1 {
				t.Fatalf("DrainTX len = %d, want 1", len(out))
			}
			gotIP := binary.BigEndian.Uint16(out[0].Eth[14+10:14+12]) != 0
			gotUDP := binary.BigEndian.Uint16(out[0].Eth[14+20+6:14+20+8]) != 0
			if gotIP != tc.wantIPv4 || gotUDP != tc.wantUDP {
				t.Fatalf("offload=0x%02X got (ipv4=%v, udp=%v), want (%v, %v)", tc.offload, gotIP, gotUDP, tc.wantIPv4, tc.wantUDP)
			}
		})
	}
}

func TestNICCoreNonPowerOfTwoTXRingWrap(t *testing.T) {
	// 255 TX slots (0x300..0x3FE) matching Horaco RTL8372 runtime ring bounds.
	const txSlots = 255
	const txBase = 0x300
	n := NewNICCore(NICConfig{
		RXRingBytes:      txBase * 8,
		TXRingBytes:      txSlots * 8,
		TXBaseSlot:       txBase,
		DescLenOffset:    4,
		DescLenBigEndian: false,
		MinRXTaggedLen:   68,
		RXIntBit:         0x02,
	})
	if n.TXSlots() != txSlots || n.TXAvailableSlots() != txSlots || n.TXSlot() != txBase {
		t.Fatalf("init slots=(%d, avail=%d, cur=0x%X), want (%d, %d, 0x%X)",
			n.TXSlots(), n.TXAvailableSlots(), n.TXSlot(), txSlots, txSlots, txBase)
	}

	var xdata [0x2000]byte
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	eth := makeTestFrame(dst, src, 0x0806, 46) // 60B -> 68B with desc -> 9 slots
	pkt := make([]byte, 8+len(eth))
	binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(eth)))
	copy(pkt[8:], eth)
	copy(xdata[:], pkt)
	wordsBytes := ((len(pkt) + 7) / 8) * 8

	for i := range 40 {
		hwSlot := n.TXSlot()
		n.WriteTXDMA(int(hwSlot)*8, xdata[:], 0, wordsBytes)
		if avail := n.TXAvailableSlots(); avail != txSlots-9 {
			t.Fatalf("iter %d: TXAvailableSlots = %d, want %d", i, avail, txSlots-9)
		}
		out := n.DrainTX()
		if len(out) != 1 || !bytes.Equal(out[0].Eth, eth) {
			t.Fatalf("iter %d: DrainTX failed: %d frames", i, len(out))
		}
		if n.TXResyncs() != 0 {
			t.Fatalf("iter %d: unexpected resyncs=%d", i, n.TXResyncs())
		}
	}
}

func TestNICCoreRXDescFlagsAndCPUTagHooks(t *testing.T) {
	insertTag := false
	parseTag := false
	n := NewNICCore(NICConfig{
		RXRingBytes:         0x800,
		TXRingBytes:         0x800,
		DescLenOffset:       4,
		DescLenBigEndian:    false,
		MinRXTaggedLen:      68,
		RXIntBit:            0x02,
		PopulateRXDescFlags: true,
		InsertCPUTagFunc:    func(reason byte) bool { return insertTag },
		ParseCPUTagFunc:     func() bool { return parseTag },
	})
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0x02, 0, 0, 0, 0, 2}
	udp := makeUDPIPv4Frame(src, dst, 8)
	ComputeChecksums(udp)

	if !n.InjectRXFrameWithReason(udp, 3, 0x16) {
		t.Fatal("InjectRXFrameWithReason(no tag) failed")
	}
	var ring [128]byte
	n.ReadRXDMA(0, ring[:], 0, len(ring))
	if ring[2]&RXDescCPUTag != 0 || ring[2]&RXDescL34FmtMask != RXDescL34UDP {
		t.Fatalf("no-tag RX desc flags = (%02X, %02X)", ring[1], ring[2])
	}
	if binary.BigEndian.Uint16(ring[8+12:8+14]) != 0x0800 {
		t.Fatalf("expected untagged IPv4 ethertype at ring[20:22], got %04X", binary.BigEndian.Uint16(ring[20:22]))
	}
	n.ConsumeRX()

	insertTag = true
	if !n.InjectRXFrameWithReason(udp, 4, 0x1F) {
		t.Fatal("InjectRXFrameWithReason(with tag) failed")
	}
	n.ReadRXDMA(0, ring[:], 0, len(ring))
	if ring[2]&RXDescCPUTag == 0 || ring[2]&RXDescL34FmtMask != RXDescL34UDP {
		t.Fatalf("tagged RX desc flags = (%02X, %02X)", ring[1], ring[2])
	}
	if binary.BigEndian.Uint16(ring[20:22]) != RTLTagEtherType || ring[23] != 0x1F {
		t.Fatalf("CPU tag header = % X, want 88 99 04 1F", ring[20:24])
	}

	// TX with ParseCPUTagFunc=false preserves 0x8899 bytes verbatim.
	taggedTX := FormatCPUTaggedFrame(udp, 0, 0x0003)
	pkt := make([]byte, 8+len(taggedTX))
	binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(taggedTX)))
	copy(pkt[8:], taggedTX)
	var xdata [0x1000]byte
	copy(xdata[:], pkt)
	n.WriteTXDMA(0, xdata[:], 0, ((len(pkt)+7)/8)*8)
	out := n.DrainTX()
	if len(out) != 1 || out[0].HasTag || !bytes.Equal(out[0].Eth, taggedTX) {
		t.Fatalf("ParseCPUTagFunc=false got HasTag=%v len=%d", out[0].HasTag, len(out[0].Eth))
	}
}

func TestNICCoreTXBaseSlotBoundsAndAliasing(t *testing.T) {
	const (
		txBaseSlot = 0x10
		txSlots    = 0x40
		baseBytes  = txBaseSlot * 8
		ringBytes  = txSlots * 8
	)
	n := NewNICCore(NICConfig{
		RXRingBytes:      0x100,
		TXRingBytes:      ringBytes,
		TXBaseSlot:       txBaseSlot,
		DescLenOffset:    4,
		DescLenBigEndian: false,
		MinRXTaggedLen:   68,
		RXIntBit:         0x02,
	})
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	var xdata [0x1000]byte

	makePkt := func(id byte) ([]byte, int) {
		eth := makeTestFrame(dst, src, 0x0806, 28)
		eth[20] = id
		pkt := make([]byte, 8+len(eth))
		binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(eth)))
		copy(pkt[8:], eth)
		return pkt, ((len(pkt) + 7) / 8) * 8
	}

	// Out-of-bounds offsets (< baseBytes and >= baseBytes+ringBytes) trigger resync without mutating ring.
	badPkt, badCount := makePkt(0xEE)
	copy(xdata[:], badPkt)
	n.WriteTXDMA(0, xdata[:], 0, badCount)
	n.WriteTXDMA(baseBytes+ringBytes, xdata[:], 0, badCount)
	if n.TXResyncs() != 2 || n.TXSlot() != txBaseSlot || n.TXAvailableSlots() != txSlots {
		t.Fatalf("OOB writes: resyncs=%d slot=%d avail=%d, want 2, %d, %d",
			n.TXResyncs(), n.TXSlot(), n.TXAvailableSlots(), txBaseSlot, txSlots)
	}
	if out := n.DrainTX(); len(out) != 0 {
		t.Fatalf("OOB writes drained %d frames", len(out))
	}

	// Write enough packets sequentially so hardware ringOff advances past 2*baseBytes without aliasing.
	var wantIDs []byte
	for i := range byte(6) {
		pkt, count := makePkt(i + 1)
		copy(xdata[:], pkt)
		ringOff := int(n.TXSlot())*8 + int(txSlots-n.TXAvailableSlots())*8
		n.WriteTXDMA(ringOff, xdata[:], 0, count)
		wantIDs = append(wantIDs, i+1)
	}
	if hwEnd := int(n.TXSlot())*8 + int(txSlots-n.TXAvailableSlots())*8; hwEnd < 2*baseBytes {
		t.Fatalf("expected producer offset >= 2*baseBytes (%d), got %d", 2*baseBytes, hwEnd)
	}
	out := n.DrainTX()
	if len(out) != len(wantIDs) {
		t.Fatalf("DrainTX got %d frames, want %d", len(out), len(wantIDs))
	}
	for i, id := range wantIDs {
		if out[i].Eth[20] != id {
			t.Fatalf("frame %d id = %d, want %d", i, out[i].Eth[20], id)
		}
	}
	if n.TXResyncs() != 2 {
		t.Fatalf("unexpected resyncs after valid sequential writes: %d", n.TXResyncs())
	}
}

func TestNICCoreTXJumboFrames(t *testing.T) {
	n := NewNICCore(NICConfig{
		RXRingBytes:      0x1000,
		TXRingBytes:      0x1000, // 512 slots -> max 4088B frame
		DescLenOffset:    4,
		DescLenBigEndian: false,
		MinRXTaggedLen:   68,
		RXIntBit:         0x02,
	})
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	sendJumbo := func(frameLen int, ringOff int) []NICTXFrame {
		eth := makeTestFrame(dst, src, 0x88B5, frameLen-14)
		eth[len(eth)-1] = 0x5A
		pkt := make([]byte, 8+len(eth))
		binary.LittleEndian.PutUint16(pkt[4:6], uint16(len(eth)))
		copy(pkt[8:], eth)
		xdata := make([]byte, 0x2000)
		copy(xdata[:], pkt)
		n.WriteTXDMA(ringOff, xdata, 0, ((len(pkt)+7)/8)*8)
		return n.DrainTX()
	}

	// 2048B jumbo frame fits in 0x1000 ring.
	out := sendJumbo(2048, 0)
	if len(out) != 1 || len(out[0].Eth) != 2048 || out[0].Eth[2047] != 0x5A || n.TXResyncs() != 0 {
		t.Fatalf("2048B TX got len=%d resyncs=%d", len(out), n.TXResyncs())
	}

	// Expand ring to 0x1800 and transmit a 4096B jumbo frame.
	n.SetRingBounds(0x1000, 0x1800, 0)
	out = sendJumbo(4096, 0)
	if len(out) != 1 || len(out[0].Eth) != 4096 || out[0].Eth[4095] != 0x5A || n.TXResyncs() != 0 {
		t.Fatalf("4096B TX got len=%d resyncs=%d", len(out), n.TXResyncs())
	}

	// Descriptor claiming > len(txRing)-8 still triggers resync.
	bad := make([]byte, 16)
	binary.LittleEndian.PutUint16(bad[4:6], 0x1800)
	var xdata [0x100]byte
	copy(xdata[:], bad)
	n.WriteTXDMA(int(n.TXSlot())*8, xdata[:], 0, 16)
	if got := n.DrainTX(); len(got) != 0 || n.TXResyncs() != 1 {
		t.Fatalf("oversize desc got len=%d resyncs=%d, want 0, 1", len(got), n.TXResyncs())
	}
}

func TestNICCoreSetRingBoundsEdgeCases(t *testing.T) {
	src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	makeTXPkt := func(id byte, payloadLen int) ([]byte, int) {
		eth := makeTestFrame(dst, src, 0x88B5, payloadLen)
		eth[14] = id
		pkt := make([]byte, 8+len(eth))
		binary.BigEndian.PutUint16(pkt[6:8], uint16(len(eth)))
		copy(pkt[8:], eth)
		return pkt, ((len(pkt) + 7) / 8) * 8
	}

	t.Run("disable_and_reenable_tx", func(t *testing.T) {
		n := NewNICCore(NICConfig{
			RXRingBytes:      0x400,
			TXRingBytes:      0x200,
			TXBaseSlot:       0x80,
			DescLenOffset:    6,
			DescLenBigEndian: true,
			MinRXTaggedLen:   64,
			RXIntBit:         0x80,
		})
		n.SetRingBounds(0x400, 0, 0x90)
		if n.TXSlots() != 0 || n.TXAvailableSlots() != 0 || n.TXSlot() != 0x90 {
			t.Fatalf("disabled TX state: slots=%d avail=%d slot=0x%X, want (0, 0, 0x90)",
				n.TXSlots(), n.TXAvailableSlots(), n.TXSlot())
		}
		pkt, count := makeTXPkt(1, 20)
		var xdata [0x100]byte
		copy(xdata[:], pkt)
		n.WriteTXDMA(0x90*8, xdata[:], 0, count)
		if n.TXResyncs() != 1 {
			t.Fatalf("WriteTXDMA on disabled TX: resyncs=%d, want 1", n.TXResyncs())
		}
		if out := n.DrainTX(); len(out) != 0 {
			t.Fatalf("DrainTX on disabled TX returned %d frames, want 0", len(out))
		}
		n.SetRingBounds(0x400, 0x100, 0x80)
		if n.TXSlots() != 32 || n.TXAvailableSlots() != 32 || n.TXSlot() != 0x80 {
			t.Fatalf("re-enabled TX state: slots=%d avail=%d slot=0x%X, want (32, 32, 0x80)",
				n.TXSlots(), n.TXAvailableSlots(), n.TXSlot())
		}
		n.WriteTXDMA(0x80*8, xdata[:], 0, count)
		if out := n.DrainTX(); len(out) != 1 || out[0].Eth[14] != 1 || n.TXResyncs() != 1 {
			t.Fatalf("re-enabled TX drain got len=%d resyncs=%d, want (1, 1)", len(out), n.TXResyncs())
		}
	})

	t.Run("rx_ring_size_gate_and_shrink_drop", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceNIC, TraceJSONL)
		n := NewNICCore(NICConfig{
			RXRingBytes:      0x200, // 512B
			TXRingBytes:      0x200,
			DescLenOffset:    6,
			DescLenBigEndian: true,
			MinRXTaggedLen:   64,
			RXIntBit:         0x80,
		})
		n.SetTracer(tr)

		oversize := makeTestFrame(dst, src, 0x88B5, 500) // +8 tag +8 desc = 530B > 512B
		if n.InjectRXFrameWithReason(oversize, 1, 0) {
			t.Fatal("InjectRXFrameWithReason accepted frame larger than rxRing")
		}
		if !strings.Contains(buf.String(), `"ring-too-small"`) {
			t.Fatalf("missing ring-too-small rx-drop trace: %s", buf.String())
		}

		// Queue [small1 (76B), large (270B), small2 (76B)] so an oversized frame sits behind a smaller one.
		buf.Reset()
		large := makeTestFrame(dst, src, 0x88B5, 240) // 254 + 8 + 8 = 270B
		small1 := makeTestFrame(dst, src, 0x88B5, 46) // 60 + 8 + 8 = 76B
		small2 := makeTestFrame(dst, src, 0x88B5, 46) // 60 + 8 + 8 = 76B
		if !n.InjectRXFrameWithReason(small1, 1, 0) || !n.InjectRXFrameWithReason(large, 2, 0) || !n.InjectRXFrameWithReason(small2, 3, 0) {
			t.Fatal("failed to queue frames before shrink")
		}
		// Shrink to 128B: prunes the middle large frame immediately and preserves small1 & small2.
		buf.Reset()
		n.SetRingBounds(128, 0x200, 0)
		if got := n.RXQueueLen(); got != 2 {
			t.Fatalf("RXQueueLen after partial shrink = %d, want 2", got)
		}
		if got := n.RXAvailableBytes(); got != 76 {
			t.Fatalf("RXAvailableBytes after partial shrink = %d, want 76", got)
		}
		if n.IntStatus()&0x80 == 0 {
			t.Fatal("RXIS cleared even though small frames still fit")
		}
		var dropRec struct {
			Op     string `json:"op"`
			Detail string `json:"detail"`
			Value  uint32 `json:"value"`
		}
		line := strings.TrimSpace(buf.String())
		if err := jsonv2.Unmarshal([]byte(line), &dropRec); err != nil {
			t.Fatalf("unmarshal rx-drop trace %q: %v", line, err)
		}
		if dropRec.Op != "rx-drop" || dropRec.Detail != "ring-resize" || dropRec.Value != 1 {
			t.Fatalf("unexpected rx-drop trace: %+v", dropRec)
		}
		n.ConsumeRX()
		if n.RXQueueLen() != 1 || n.RXAvailableBytes() != 76 {
			t.Fatalf("after ConsumeRX post-shrink: qlen=%d avail=%d, want (1, 76)",
				n.RXQueueLen(), n.RXAvailableBytes())
		}

		// Shrink to 64B: drops small2 too, clears RXIS.
		buf.Reset()
		n.SetRingBounds(64, 0x200, 0)
		if n.RXQueueLen() != 0 || n.RXAvailableBytes() != 0 || n.IntStatus() != 0 {
			t.Fatalf("after full drop: qlen=%d avail=%d ims=0x%X, want (0, 0, 0)",
				n.RXQueueLen(), n.RXAvailableBytes(), n.IntStatus())
		}
		if !strings.Contains(buf.String(), `"ring-resize"`) {
			t.Fatalf("missing ring-resize rx-drop trace on full drop: %s", buf.String())
		}
	})

	t.Run("preserve_pending_tx_and_resync_cases", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceNIC, TraceJSONL)
		n := NewNICCore(NICConfig{
			RXRingBytes:      0x100,
			TXRingBytes:      0x80, // 16 slots
			TXBaseSlot:       0x20,
			DescLenOffset:    6,
			DescLenBigEndian: true,
			MinRXTaggedLen:   64,
			RXIntBit:         0x80,
		})
		n.SetTracer(tr)
		var xdata [0x100]byte

		// Non-wrapped pending frame at non-zero slot: grow ring in-place, then write pkt2 at
		// original producer offset before draining.
		pkt1, count1 := makeTXPkt(0xA1, 18) // 32+8=40B -> 5 slots
		pkt2, count2 := makeTXPkt(0xA2, 18) // 5 slots
		n.mu.Lock()
		n.txSlot = 2
		n.txHead = 2
		n.mu.Unlock()
		copy(xdata[:], pkt1)
		n.WriteTXDMA((0x20+2)*8, xdata[:], 0, count1) // 2 -> 7
		n.SetRingBounds(0x100, 0x100, 0x20)           // 16 -> 32 slots
		if n.TXSlot() != 0x22 || n.TXResyncs() != 0 {
			t.Fatalf("after non-wrapped grow: slot=0x%X resyncs=%d, want (0x22, 0)", n.TXSlot(), n.TXResyncs())
		}
		copy(xdata[:], pkt2)
		n.WriteTXDMA((0x20+7)*8, xdata[:], 0, count2) // post-resize write before drain
		if out := n.DrainTX(); len(out) != 2 || out[0].Eth[14] != 0xA1 || out[1].Eth[14] != 0xA2 || n.TXResyncs() != 0 {
			t.Fatalf("non-wrapped grow + post-resize write: len=%d resyncs=%d, want (2, 0)", len(out), n.TXResyncs())
		}

		// Wrapped pending frames: resync instead of silently relocating guest-visible DMA pointers.
		n.SetRingBounds(0x100, 0x80, 0x20)
		pktWrap1, cw1 := makeTXPkt(0xB1, 18) // 5 slots
		pktWrap2, cw2 := makeTXPkt(0xB2, 18) // 5 slots
		n.mu.Lock()
		n.txSlot = 13
		n.txHead = 13
		n.mu.Unlock()
		copy(xdata[:], pktWrap1)
		n.WriteTXDMA((0x20+13)*8, xdata[:], 0, cw1) // wraps 13 -> 2
		copy(xdata[:], pktWrap2)
		n.WriteTXDMA((0x20+2)*8, xdata[:], 0, cw2) // 2 -> 7 (10 slots pending)
		buf.Reset()
		n.SetRingBounds(0x100, 0xC0, 0x20) // 24 slots > 10 pending, but wrapped
		if n.TXResyncs() != 1 {
			t.Fatalf("wrapped grow TXResyncs = %d, want 1", n.TXResyncs())
		}
		if !strings.Contains(buf.String(), `"tx-resync"`) || !strings.Contains(buf.String(), `"ring-resize"`) {
			t.Fatalf("missing tx-resync ring-resize trace on wrapped grow: %s", buf.String())
		}
		if n.TXSlot() != 0x20 {
			t.Fatalf("wrapped grow TXSlot = 0x%X, want 0x20", n.TXSlot())
		}
		if out := n.DrainTX(); len(out) != 0 {
			t.Fatalf("DrainTX returned %d frames after wrapped resync, want 0", len(out))
		}
		copy(xdata[:], pkt1)
		n.WriteTXDMA(0x20*8, xdata[:], 0, count1)
		if out := n.DrainTX(); len(out) != 1 || out[0].Eth[14] != 0xA1 || n.TXResyncs() != 1 {
			t.Fatalf("post-wrapped-resync write: len=%d resyncs=%d, want (1, 1)", len(out), n.TXResyncs())
		}

		// Resizes that shrink below pending+1, clip txHead, change base, or disable TX all resync.
		wantResyncs := uint64(1)
		for _, tc := range []struct {
			name      string
			startSlot uint16
			txBytes   int
			txBase    uint16
		}{
			{"shrink_too_small", 0, 0x28, 0x20},  // 5 slots <= 5 pending
			{"shrink_past_head", 10, 0x60, 0x20}, // 12 slots > 5 pending, but txHead (15) >= 12
			{"base_changed", 0, 0x100, 0x30},     // txBaseSlot changed
			{"disabled", 0, 0, 0x30},             // txBytes == 0
		} {
			t.Run(tc.name, func(t *testing.T) {
				buf.Reset()
				n.SetRingBounds(0x100, 0x80, 0x20)
				n.mu.Lock()
				n.txSlot = tc.startSlot
				n.txHead = tc.startSlot
				n.mu.Unlock()
				copy(xdata[:], pkt1)
				n.WriteTXDMA((0x20+int(tc.startSlot))*8, xdata[:], 0, count1) // 5 slots pending
				n.SetRingBounds(0x100, tc.txBytes, tc.txBase)
				wantResyncs++
				if n.TXResyncs() != wantResyncs {
					t.Fatalf("TXResyncs = %d, want %d", n.TXResyncs(), wantResyncs)
				}
				if !strings.Contains(buf.String(), `"tx-resync"`) || !strings.Contains(buf.String(), `"ring-resize"`) {
					t.Fatalf("missing tx-resync ring-resize trace: %s", buf.String())
				}
				if got := n.DrainTX(); len(got) != 0 {
					t.Fatalf("DrainTX returned %d frames after resync, want 0", len(got))
				}
			})
		}
	})
}
