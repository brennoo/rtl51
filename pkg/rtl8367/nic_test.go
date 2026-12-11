package rtl8367

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func txPacket16(frame []byte, offloadFlags byte) []byte {
	pkt := make([]byte, 8+len(frame))
	pkt[1] = offloadFlags
	pkt[6] = byte(len(frame) >> 8)
	pkt[7] = byte(len(frame))
	copy(pkt[8:], frame)
	return pkt
}

func txDMA16(n *NIC, xdata []byte, ringOff int, pkt []byte) int {
	copy(xdata[0x1000:], pkt)
	count := ((len(pkt) + 7) / 8) * 8
	n.mu.Lock()
	n.txDMALocked(ringOff, xdata, 0x1000, count)
	n.mu.Unlock()
	return count
}

func makeIPv4UDPFrame(srcMAC, dstMAC [6]byte, udpPayloadLen int) []byte {
	totalLen := 20 + 8 + udpPayloadLen
	eth := make([]byte, 14+totalLen)
	copy(eth[0:6], dstMAC[:])
	copy(eth[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(eth[12:14], 0x0800)

	ip := eth[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(totalLen))
	ip[8] = 64
	ip[9] = 17 // UDP
	copy(ip[12:16], []byte{192, 168, 0, 1})
	copy(ip[16:20], []byte{192, 168, 0, 100})

	udp := ip[20:]
	binary.BigEndian.PutUint16(udp[0:2], 1234)
	binary.BigEndian.PutUint16(udp[2:4], 80)
	binary.BigEndian.PutUint16(udp[4:6], uint16(8+udpPayloadLen))
	for i := range udpPayloadLen {
		udp[8+i] = byte(i + 1)
	}
	return eth
}

func TestNIC16BitTXAndSlotAdvance(t *testing.T) {
	// Drive TX DMA via actual DW8051 SFR writes (0xB3..0xB7) + 16-bit register writes (0x1A0D),
	// then read back CTXCPR (0x1A52), STXCURPKTR (0x1A56), and TXASR (0x1A08).
	eth1 := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 20)
	tagged1 := soc.FormatCPUTaggedFrame(eth1, 0x0040, 0x000A)
	pkt1 := txPacket16(tagged1, 0x07) // request IPv4/UDP checksum offload

	eth2 := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0x02, 0, 0, 0, 0, 2}, 24)
	pkt2 := txPacket16(eth2, 0x00) // no offload, no CPU tag

	// 8051 code transfers pkt1 at XDATA 0x0200 -> TX ring 0x0000 and pkt2 at XDATA 0x0300 -> TX ring 0x0048 (slot 9).
	pkt1Bytes := ((len(pkt1) + 7) / 8) * 8 // (8 + 50 + 7)/8 * 8 = 64 bytes -> 8 slots
	pkt1Slots := pkt1Bytes / 8
	pkt2RingOff := pkt1Bytes
	pkt2Bytes := ((len(pkt2) + 7) / 8) * 8
	totalSlots := uint16((pkt1Bytes + pkt2Bytes) / 8)

	var a asm8051
	// Copy pkt1 via SFR DMA: XDATA 0x0200 -> TX ring (bit 15 set: 0x8000)
	a.movDirectImm(SFR_NIC_DATA_H, 0x02)
	a.movDirectImm(SFR_NIC_DATA_L, 0x00)
	a.movDirectImm(SFR_NIC_RING_H, 0x80)
	a.movDirectImm(SFR_NIC_RING_L, 0x00)
	a.movDirectImm(SFR_NIC_CTRL, byte(pkt1Bytes/8))

	// Copy pkt2 via SFR DMA: XDATA 0x0300 -> TX ring (0x8000 | pkt2RingOff)
	a.movDirectImm(SFR_NIC_DATA_H, 0x03)
	a.movDirectImm(SFR_NIC_DATA_L, 0x00)
	a.movDirectImm(SFR_NIC_RING_H, 0x80|byte(pkt2RingOff>>8))
	a.movDirectImm(SFR_NIC_RING_L, byte(pkt2RingOff))
	a.movDirectImm(SFR_NIC_CTRL, byte(pkt2Bytes/8))

	// Kick TX via 16-bit RegNICTXCMDR (0x1A0D) = 1
	a.writeReg16(RegNICTXCMDR, 1)

	// Read back CTXCPR (0x1A52), STXCURPKTR (0x1A56), and TXASR (0x1A08)
	a.readReg16ToXDATA(RegNICCTXCPRL, 0x0040)
	a.readReg16ToXDATA(RegNICSTXCURPKTRL, 0x0042)
	a.readReg16ToXDATA(RegNICTXASRL, 0x0044)
	a.halt()

	s := newSyntheticSoC(t, ChipIDRTL8370B, a.b, nil)
	copy(s.CPU.XDATA[0x0200:], pkt1)
	copy(s.CPU.XDATA[0x0300:], pkt2)

	type capturedTX struct {
		eth    []byte
		tag    soc.CPUTag
		hasTag bool
	}
	var got []capturedTX
	s.NIC.OnTXFrame = func(eth []byte, tag soc.CPUTag, hasTag bool) {
		got = append(got, capturedTX{eth: bytes.Clone(eth), tag: tag, hasTag: hasTag})
	}

	s.StepBatch(256)

	if len(got) != 2 {
		t.Fatalf("transmitted %d frames, want 2 (pkt1Slots=%d)", len(got), pkt1Slots)
	}
	if !got[0].hasTag || got[0].tag.Flags != 0x0040 || got[0].tag.PortMask != 0x000A {
		t.Fatalf("frame 0 tag = (%+v, %v)", got[0].tag, got[0].hasTag)
	}
	if got[0].eth[14+10] == 0 && got[0].eth[14+11] == 0 {
		t.Fatal("frame 0 IPv4 checksum was not offloaded")
	}
	if got[0].eth[14+20+6] == 0 && got[0].eth[14+20+7] == 0 {
		t.Fatal("frame 0 UDP checksum was not offloaded")
	}
	if got[1].hasTag || len(got[1].eth) != len(eth2) {
		t.Fatalf("frame 1 untagged mismatch: hasTag=%v len=%d", got[1].hasTag, len(got[1].eth))
	}
	if got[1].eth[14+10] != 0 || got[1].eth[14+11] != 0 {
		t.Fatal("frame 1 IPv4 checksum changed without offload flag")
	}
	if c := binary.BigEndian.Uint16(s.CPU.XDATA[0x0040:]); c != totalSlots {
		t.Fatalf("RegNICCTXCPRL = %d, want %d", c, totalSlots)
	}
	if c := binary.BigEndian.Uint16(s.CPU.XDATA[0x0042:]); c != totalSlots {
		t.Fatalf("RegNICSTXCURPKTRL = %d, want %d", c, totalSlots)
	}
	if c := binary.BigEndian.Uint16(s.CPU.XDATA[0x0044:]); c != nicTXSlots {
		t.Fatalf("RegNICTXASRL = %d, want %d", c, nicTXSlots)
	}
	if s.NIC.TXResyncs() != 0 {
		t.Fatalf("TXResyncs = %d, want 0", s.NIC.TXResyncs())
	}

	// Verify TX descriptor error handling triggers resync without corrupting slot tracking.
	bad := txPacket16(eth2, 0)
	bad[6], bad[7] = 0x07, 0x00 // invalid >1600 length
	xdata := make([]byte, 0x10000)
	_ = txDMA16(s.NIC, xdata, int(totalSlots)*8, bad)
	s.NIC.HandleASICWrite(RegNICTXCMDR, 1)
	if s.NIC.TXResyncs() != 1 {
		t.Fatalf("TXResyncs after bad length = %d, want 1", s.NIC.TXResyncs())
	}

	// Verify TX checksum offload checks descriptor byte +1 only (byte +2 must not trigger offload).
	eth3 := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0x02, 0, 0, 0, 0, 2}, 16)
	pkt3 := txPacket16(eth3, 0x00)
	pkt3[2] = 0x07 // spurious bits in descriptor byte +2 only
	n := NewNIC(NewASIC(ChipIDRTL8370B))
	var offloaded []byte
	n.OnTXFrame = func(eth []byte, _ soc.CPUTag, _ bool) {
		offloaded = bytes.Clone(eth)
	}
	_ = txDMA16(n, xdata, 0, pkt3)
	n.HandleASICWrite(RegNICTXCMDR, 1)
	if offloaded[14+10] != 0 || offloaded[14+11] != 0 {
		t.Fatal("TX checksum offload unexpectedly triggered from descriptor byte +2")
	}
}

func TestNIC16BitRXPaddingAndIRQ(t *testing.T) {
	a := NewASIC(ChipIDRTL8367C)
	n := NewNIC(a)
	a.OnRegRead = n.HandleASICRead
	a.OnRegWrite = n.HandleASICWrite

	shortEth := make([]byte, 42) // 42 + 8-byte 0x8899 tag = 50 -> padded to minRXLen
	copy(shortEth[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(shortEth[6:12], []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
	binary.BigEndian.PutUint16(shortEth[12:14], 0x0806)

	// CPU_CTRL bit 7 == 0 -> minimum 72-byte padded tagged RX length
	n.InjectRXFrame(shortEth, 2)
	if got := a.ReadReg16(RegNICRXRDRL); got != 8+72 {
		t.Fatalf("RXRDRL (CPU_TAG_RXBYTECOUNT=0) = %d, want 80 (8+72)", got)
	}
	// Check big-endian length at descriptor [6:7] in rxRing
	if gotBE := binary.BigEndian.Uint16(n.rxRing[6:8]); gotBE != 72 {
		t.Fatalf("rxRing[6:8] = %d, want 72", gotBE)
	}
	// Verify RX DMA via 8051 SFRs extracts the descriptor + tagged frame cleanly
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	n.AttachSFRs(cpu)
	cpu.SetRawSFR(SFR_NIC_DATA_H, 0x04)
	cpu.SetRawSFR(SFR_NIC_DATA_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_H, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_L, 0x00)
	cpu.WriteDirect(SFR_NIC_CTRL, 10) // 80 bytes
	if !bytes.Equal(cpu.XDATA[0x0400:0x0400+80], n.rxRing[:80]) {
		t.Fatal("RX DMA into XDATA did not match rxRing")
	}

	// Ack first packet, enable CPU_CTRL bit 7 (64-byte min padding), and inject second packet.
	a.WriteReg16(RegNICRXCMDR, 1)
	if got := a.ReadReg16(RegNICIMS); got&NICIntRXIS != 0 {
		t.Fatalf("RegNICIMS after draining = 0x%04X, want 0", got)
	}
	a.WriteReg16(RegCPUCtrl, CPUCtrlTagRXByteCountBit)
	n.InjectRXFrame(shortEth, 3)
	if got := a.ReadReg16(RegNICRXRDRL); got != 8+64 {
		t.Fatalf("RXRDRL (CPU_TAG_RXBYTECOUNT=1) = %d, want 72 (8+64)", got)
	}
	if gotBE := binary.BigEndian.Uint16(n.rxRing[6:8]); gotBE != 64 {
		t.Fatalf("rxRing[6:8] = %d, want 64", gotBE)
	}

	// Verify EX1 IRQ gating via RegNICIMR (0x1A0F) and RegNICIMS (0x1A0E) bit 0x0080.
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 asserted while IMR and EX1 disabled")
	}
	a.WriteReg16(RegNICIMR, NICIntRXIE)
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // EX1=1
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 not asserted when RXIS, IMR.RXIE, and IE.EX1 are set")
	}
	// W1C clears NIC_IMS.RXIS
	cpu.SetRawSFR(mcs51.SFR_TCON, 0)
	a.WriteReg16(RegNICIMS, NICIntRXIS)
	if got := a.ReadReg16(RegNICIMS); got&NICIntRXIS != 0 {
		t.Fatalf("RegNICIMS after W1C = 0x%04X, want 0", got)
	}
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 re-asserted after W1C of RegNICIMS")
	}

	// Flood queue up to headroom and ensure control frame (01:80:C2:00:00:00) still preempts behind slot 0.
	a.WriteReg16(RegNICRXCMDR, 1)
	for range maxRXQueueDepth - rxControlHeadroom {
		if !n.InjectRXFrame(shortEth, 1) {
			t.Fatal("InjectRXFrame unexpectedly failed before reaching headroom cap")
		}
	}
	if n.InjectRXFrame(shortEth, 1) {
		t.Fatal("InjectRXFrame unexpectedly succeeded past headroom cap")
	}
	if len(n.rxQueue) != maxRXQueueDepth-rxControlHeadroom {
		t.Fatalf("rxQueue flood cap = %d, want %d", len(n.rxQueue), maxRXQueueDepth-rxControlHeadroom)
	}
	bpdu := bytes.Clone(shortEth)
	copy(bpdu[0:6], []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00})
	if !n.InjectRXFrame(bpdu, 4) {
		t.Fatal("control frame should bypass flood cap using reserved headroom")
	}
	a.WriteReg16(RegNICRXCMDR, 1) // consume slot 0 -> BPDU should now be staged!
	if !bytes.Equal(n.rxRing[8:14], []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}) {
		t.Fatalf("next staged dst = %x, want BPDU", n.rxRing[8:14])
	}

	// Verify routeEgressLocked counts CPU RX queue overflow as ifOutDiscards on CPUPort rather than ifOutBroadcastPkts.
	s := newSyntheticSoC(t, ChipIDRTL8367C, []byte{0x80, 0xFE}, nil)
	for range maxRXQueueDepth - rxControlHeadroom {
		s.routeEgressLocked([]soc.Egress{{Port: s.CPUPort(), SrcPort: 0, Frame: shortEth}})
	}
	s.routeEgressLocked([]soc.Egress{{Port: s.CPUPort(), SrcPort: 0, Frame: shortEth}})
	wantTX := uint32(maxRXQueueDepth - rxControlHeadroom)
	if got := readMIBCounter32ViaRegBus(s.ASIC, s.CPUPort(), mibOffIfOutBroadcastPkts); got != wantTX {
		t.Fatalf("CPUPort ifOutBroadcastPkts = %d, want %d", got, wantTX)
	}
	if got := readMIBCounter32ViaRegBus(s.ASIC, s.CPUPort(), mibOffIfOutDiscards); got != 1 {
		t.Fatalf("CPUPort ifOutDiscards = %d, want 1", got)
	}
}
