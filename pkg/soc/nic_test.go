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
		if n.InjectRXFrame(make([]byte, 13), 1) {
			t.Fatal("InjectRXFrame accepted undersized <14B frame")
		}
		if !n.InjectRXFrame(shortFrame, 3) {
			t.Fatal("InjectRXFrame dropped valid frame on empty queue")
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
		if !n.InjectRXFrame(shortFrame, 2) {
			t.Fatal("InjectRXFrame(72) failed")
		}
		var ring [80]byte
		n.ReadRXDMA(0, ring[:], 0, 80)
		if got := binary.BigEndian.Uint16(ring[6:8]); got != 72 {
			t.Fatalf("BE desc length = %d, want 72", got)
		}
		n.ConsumeRX()
		minLen = 64
		if !n.InjectRXFrame(shortFrame, 4) {
			t.Fatal("InjectRXFrame(64) failed")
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
		if !n.InjectRXFrame(flood, 1) {
			t.Fatal("unexpected drop before data cap")
		}
	}
	if n.InjectRXFrame(flood, 1) {
		t.Fatal("expected data drop past control headroom cap")
	}
	if !n.InjectRXFrame(bpdu, 2) {
		t.Fatal("expected control frame to use reserved headroom")
	}

	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // EX1=1
	n.PumpIRQ(cpu, false)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 asserted while RXIE disabled")
	}
	n.PumpIRQ(cpu, true)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 not asserted when RXIE and EX1 enabled")
	}

	// W1C clears RXIS, ConsumeRX re-arms while frames remain, and stages the prioritized BPDU next.
	cpu.SetRawSFR(mcs51.SFR_TCON, 0)
	n.ClearIntStatus(0x02)
	if n.IntStatus()&0x02 != 0 {
		t.Fatal("RXIS not cleared after ClearIntStatus")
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

	// 2. WriteTXRingDMA wraps both across 64KB xdata end and TX ring end, then DrainTX unwraps.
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
	if n.InjectRXFrame(make([]byte, 8), 1) {
		t.Fatal("expected undersized frame drop")
	}

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	eth := makeTestFrame(bcast, src, 0x0806, 28)
	if !n.InjectRXFrame(eth, 2) {
		t.Fatal("InjectRXFrame failed")
	}

	// Rising-edge IRQ emits once across repeated PumpIRQ calls while TCON.3 stays set.
	n.PumpIRQ(cpu, true)
	n.PumpIRQ(cpu, true)
	cpu.SetRawSFR(mcs51.SFR_TCON, cpu.RawSFR(mcs51.SFR_TCON)&^byte(1<<3))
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
	var irqCount int
	ops := make(map[string]int)
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var rec traceLine
		if err := jsonv2.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal trace line %q: %v", line, err)
		}
		if rec.Category == "irq" && rec.Op == "assert" {
			irqCount++
		}
		ops[rec.Category+":"+rec.Op]++
	}
	if irqCount != 2 {
		t.Fatalf("irq assert count = %d, want 2 (rising-edge filtered)\nlog:\n%s", irqCount, buf.String())
	}
	for _, want := range []string{"nic:rx-drop", "nic:rx-inject", "nic:dma-rx", "nic:rx-consume", "nic:dma-tx", "nic:tx-drain"} {
		if ops[want] == 0 {
			t.Fatalf("missing expected trace event %q; ops=%v", want, ops)
		}
	}
}
