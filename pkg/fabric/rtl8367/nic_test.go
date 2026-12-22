package rtl8367

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip/regmap"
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
	n.core.WriteTXDMA(ringOff, xdata, 0x1000, count)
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
	eth1 := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 20)
	tagged1 := soc.FormatCPUTaggedFrame(eth1, 0x0040, 0x000A)
	pkt1 := txPacket16(tagged1, 0x07) // request IPv4/UDP checksum offload

	eth2 := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0x02, 0, 0, 0, 0, 2}, 24)
	pkt2 := txPacket16(eth2, 0x00) // no offload, no CPU tag

	const baseSlot = regmap.RTL8367NICRXStopDefault + 1 // cold-reset 0x0200
	const baseOff = int(baseSlot) * 8                   // 0x1000
	pkt1Bytes := ((len(pkt1) + 7) / 8) * 8
	pkt1Slots := pkt1Bytes / 8
	pkt2RingOff := baseOff + pkt1Bytes
	pkt2Bytes := ((len(pkt2) + 7) / 8) * 8
	totalSlots := uint16((pkt1Bytes + pkt2Bytes) / 8)

	var a asm8051
	a.movDirectImm(SFR_NIC_DATA_H, 0x02)
	a.movDirectImm(SFR_NIC_DATA_L, 0x00)
	a.movDirectImm(SFR_NIC_RING_H, 0x80|byte(baseOff>>8))
	a.movDirectImm(SFR_NIC_RING_L, byte(baseOff&0xFF))
	a.movDirectImm(SFR_NIC_CTRL, byte(pkt1Bytes/8))

	a.movDirectImm(SFR_NIC_DATA_H, 0x03)
	a.movDirectImm(SFR_NIC_DATA_L, 0x00)
	a.movDirectImm(SFR_NIC_RING_H, 0x80|byte(pkt2RingOff>>8))
	a.movDirectImm(SFR_NIC_RING_L, byte(pkt2RingOff))
	a.movDirectImm(SFR_NIC_CTRL, byte(pkt2Bytes/8))

	a.writeReg16(RegNICTXCMDR, 1)

	a.readReg16ToXDATA(RegNICCTXCPRH, 0x0040)
	a.readReg16ToXDATA(RegNICCTXCPRL, 0x0042)
	a.readReg16ToXDATA(RegNICSTXCURPKTRH, 0x0044)
	a.readReg16ToXDATA(RegNICSTXCURPKTRL, 0x0046)
	a.readReg16ToXDATA(RegNICTXASRH, 0x0048)
	a.readReg16ToXDATA(RegNICTXASRL, 0x004A)
	a.halt()

	h := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
	copy(h.CPU.XDATA[0x0200:], pkt1)
	copy(h.CPU.XDATA[0x0300:], pkt2)

	type capturedTX struct {
		eth    []byte
		tag    soc.CPUTag
		hasTag bool
	}
	var got []capturedTX
	h.NIC.OnTXFrame = func(eth []byte, tag soc.CPUTag, hasTag bool) {
		got = append(got, capturedTX{eth: bytes.Clone(eth), tag: tag, hasTag: hasTag})
	}

	h.step(256)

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
	if c := (binary.BigEndian.Uint16(h.CPU.XDATA[0x0040:]) << 8) | binary.BigEndian.Uint16(h.CPU.XDATA[0x0042:]); c != baseSlot+totalSlots {
		t.Fatalf("RegNICCTXCPRH:L = 0x%04X, want 0x%04X", c, baseSlot+totalSlots)
	}
	if c := (binary.BigEndian.Uint16(h.CPU.XDATA[0x0044:]) << 8) | binary.BigEndian.Uint16(h.CPU.XDATA[0x0046:]); c != baseSlot+totalSlots {
		t.Fatalf("RegNICSTXCURPKTRH:L = 0x%04X, want 0x%04X", c, baseSlot+totalSlots)
	}
	if c := (binary.BigEndian.Uint16(h.CPU.XDATA[0x0048:]) << 8) | binary.BigEndian.Uint16(h.CPU.XDATA[0x004A:]); c != h.NIC.core.TXSlots() {
		t.Fatalf("RegNICTXASRH:L = %d, want %d", c, h.NIC.core.TXSlots())
	}
	if h.NIC.TXResyncs() != 0 {
		t.Fatalf("TXResyncs = %d, want 0", h.NIC.TXResyncs())
	}

	// Verify TX descriptor error handling triggers resync without corrupting slot tracking.
	bad := txPacket16(eth2, 0)
	bad[6], bad[7] = 0x07, 0x00 // invalid >1600 length
	xdata := make([]byte, 0x10000)
	_ = txDMA16(h.NIC, xdata, int(baseSlot+totalSlots)*8, bad)
	h.NIC.HandleASICWrite(RegNICTXCMDR, 1)
	if h.NIC.TXResyncs() != 1 {
		t.Fatalf("TXResyncs after bad length = %d, want 1", h.NIC.TXResyncs())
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
	_ = txDMA16(n, xdata, baseOff, pkt3)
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

	shortEth := make([]byte, 42)
	copy(shortEth[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(shortEth[6:12], []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
	binary.BigEndian.PutUint16(shortEth[12:14], 0x0806)

	// CPU_CTRL bit 7 == 0 -> minimum 72-byte padded tagged RX length
	n.InjectRXFrameWithReason(shortEth, 2, 0)
	if got := a.ReadReg16(RegNICRXRDRL); got != 8+72 {
		t.Fatalf("RXRDRL (CPU_TAG_RXBYTECOUNT=0) = %d, want 80 (8+72)", got)
	}
	var desc [8]byte
	n.core.ReadRXDMA(0, desc[:], 0, 8)
	if gotBE := binary.BigEndian.Uint16(desc[6:8]); gotBE != 72 {
		t.Fatalf("rxRing[6:8] = %d, want 72", gotBE)
	}

	// Verify RX DMA via 8051 SFRs extracts the descriptor + tagged frame cleanly.
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	n.AttachSFRs(cpu)
	cpu.SetRawSFR(SFR_NIC_DATA_H, 0x04)
	cpu.SetRawSFR(SFR_NIC_DATA_L, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_H, 0x00)
	cpu.SetRawSFR(SFR_NIC_RING_L, 0x00)
	cpu.WriteDirect(SFR_NIC_CTRL, 10) // 80 bytes
	var rxSnap [80]byte
	n.core.ReadRXDMA(0, rxSnap[:], 0, 80)
	if !bytes.Equal(cpu.XDATA[0x0400:0x0400+80], rxSnap[:]) {
		t.Fatal("RX DMA into XDATA did not match rxRing")
	}

	// Ack first packet, enable CPU_CTRL bit 7 (64-byte min padding), and inject second packet.
	a.WriteReg16(RegNICRXCMDR, 1)
	if got := a.ReadReg16(RegNICIMS); got&NICIntRXIS != 0 {
		t.Fatalf("RegNICIMS after draining = 0x%04X, want 0", got)
	}
	a.WriteReg16(RegCPUCtrl, CPUCtrlTagRXByteCountBit)
	n.InjectRXFrameWithReason(shortEth, 3, 0)
	if got := a.ReadReg16(RegNICRXRDRL); got != 8+64 {
		t.Fatalf("RXRDRL (CPU_TAG_RXBYTECOUNT=1) = %d, want 72 (8+64)", got)
	}
	n.core.ReadRXDMA(0, desc[:], 0, 8)
	if gotBE := binary.BigEndian.Uint16(desc[6:8]); gotBE != 64 {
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
	for range soc.MaxNICRXQueueDepth - soc.NICRXControlHeadroom {
		if !n.InjectRXFrameWithReason(shortEth, 1, 0) {
			t.Fatal("InjectRXFrameWithReason unexpectedly failed before reaching headroom cap")
		}
	}
	if n.InjectRXFrameWithReason(shortEth, 1, 0) {
		t.Fatal("InjectRXFrameWithReason unexpectedly succeeded past headroom cap")
	}
	if n.core.RXQueueLen() != soc.MaxNICRXQueueDepth-soc.NICRXControlHeadroom {
		t.Fatalf("rxQueue flood cap = %d, want %d", n.core.RXQueueLen(), soc.MaxNICRXQueueDepth-soc.NICRXControlHeadroom)
	}
	bpdu := bytes.Clone(shortEth)
	copy(bpdu[0:6], []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00})
	if !n.InjectRXFrameWithReason(bpdu, 4, 0) {
		t.Fatal("control frame should bypass flood cap using reserved headroom")
	}
	a.WriteReg16(RegNICRXCMDR, 1) // consume slot 0 -> BPDU should now be staged!
	var staged [16]byte
	n.core.ReadRXDMA(8, staged[:], 0, 6)
	if !bytes.Equal(staged[:6], []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}) {
		t.Fatalf("next staged dst = %x, want BPDU", staged[:6])
	}

	// Drain queue and verify byte-split RegNICRXRDRH:L and 0x8899 v4 CPU tag / RX descriptor layout for >=256B frame.
	n.Reset()
	bigFrame := make([]byte, 300)
	copy(bigFrame[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(bigFrame[6:12], []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
	binary.BigEndian.PutUint16(bigFrame[12:14], 0x88B5)
	if !n.InjectRXFrameWithReason(bigFrame, 4, 0x12) {
		t.Fatal("InjectRXFrameWithReason(bigFrame) failed")
	}
	const wantAvail = 8 + 300 + 8
	if lo, hi := a.ReadReg16(RegNICRXRDRL), a.ReadReg16(RegNICRXRDRH); lo != wantAvail&0xFF || hi != (wantAvail>>8)&0xFF {
		t.Fatalf("RXRDRH:L = 0x%02X:0x%02X, want 0x%02X:0x%02X", hi, lo, (wantAvail>>8)&0xFF, wantAvail&0xFF)
	}
	var rxHdr [28]byte
	n.core.ReadRXDMA(0, rxHdr[:], 0, len(rxHdr))
	if rxHdr[0] != 1 || rxHdr[1]&0x01 != 0 || binary.BigEndian.Uint16(rxHdr[6:8]) != 308 {
		t.Fatalf("RX desc = % X, want seq=1 err=0 lenBE=308", rxHdr[:8])
	}
	wantTag := []byte{0x88, 0x99, 0x04, 0x12, 0x00, 0x00, 0x00, 0x04}
	if !bytes.Equal(rxHdr[20:28], wantTag) {
		t.Fatalf("RX 0x8899 v4 CPU tag = % X, want % X", rxHdr[20:28], wantTag)
	}
}

func TestNIC16BitRingBoundsAndNICReset(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceReset, soc.TraceText)
	a := NewASIC(ChipIDRTL8367C)
	a.SetTracer(tr)
	n := NewNIC(a)
	a.OnRegRead = n.HandleASICRead
	a.OnRegWrite = n.HandleASICWrite
	a.OnNICReset = n.Reset

	readPair := func(loReg, hiReg uint16) uint16 {
		return (a.ReadReg16(hiReg) << 8) | a.ReadReg16(loReg)
	}

	// 1. Cold-reset silicon defaults verified on physical RTL8367S (0x6367 rev 0x00A0).
	if got := readPair(RegNICRXBuffCtrlL, RegNICRXBuffCtrlH); got != 0x01FF {
		t.Fatalf("cold rxStop (0x1A47:46) = 0x%04X, want 0x01FF", got)
	}
	if got := readPair(RegNICTXBuffCtrlL, RegNICTXBuffCtrlH); got != 0x03FF {
		t.Fatalf("cold txStop (0x1A45:44) = 0x%04X, want 0x03FF", got)
	}
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0x0200 {
		t.Fatalf("cold TXASRH:L (0x1A09:08) = 0x%04X, want 0x0200 (512 slots)", got)
	}
	if got := readPair(RegNICCTXCPRL, RegNICCTXCPRH); got != 0x0200 {
		t.Fatalf("cold CTXCPRH:L (0x1A53:52) = 0x%04X, want 0x0200", got)
	}
	if got := readPair(RegNICSTXCURPKTRL, RegNICSTXCURPKTRH); got != 0x0200 {
		t.Fatalf("cold STXCURPKTRH:L (0x1A57:56) = 0x%04X, want 0x0200", got)
	}

	// 2. Stock TP-Link init (rxStop=0x02FF, txStop=0x03FE) -> 255 TX slots at base 0x0300, wrap cleanly.
	a.WriteReg16(RegNICRXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICRXBuffCtrlH, 0x02)
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFE)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x03)
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0x00FF {
		t.Fatalf("init TXASRH:L = 0x%04X, want 0x00FF (255 slots)", got)
	}
	if got := readPair(RegNICCTXCPRL, RegNICCTXCPRH); got != 0x0300 {
		t.Fatalf("init CTXCPRH:L = 0x%04X, want 0x0300", got)
	}
	if got := readPair(RegNICSTXCURPKTRL, RegNICSTXCURPKTRH); got != 0x0300 {
		t.Fatalf("init STXCURPKTRH:L = 0x%04X, want 0x0300", got)
	}

	eth := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 18) // 60B
	pkt := txPacket16(eth, 0x00)                                                                           // 68B -> 9 slots
	xdata := make([]byte, 0x2000)
	var txCount int
	n.OnTXFrame = func([]byte, soc.CPUTag, bool) { txCount++ }
	for range 35 {
		slot := readPair(RegNICCTXCPRL, RegNICCTXCPRH)
		txDMA16(n, xdata, int(slot)*8, pkt)
		a.WriteReg16(RegNICTXCMDR, 1)
	}
	if txCount != 35 || n.TXResyncs() != 0 {
		t.Fatalf("wrap TX: sent=%d resyncs=%d, want 35, 0", txCount, n.TXResyncs())
	}

	// 3. Dynamic txStop update (0x1A45:44 = 0x04FF) -> 0x04FF - 0x02FF = 0x0200 (512 slots).
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x04)
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0x0200 {
		t.Fatalf("dynamic TXASRH:L = 0x%04X, want 0x0200 (512 slots)", got)
	}

	// 4. Restore 0x03FE/0x02FF, dirty NIC + non-NIC switchcore state, pulse 0x1322 bit 5 (NICResetBit).
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFE)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x03)
	a.WriteReg16(RegVLANCtrl, VLANCtrlEnableBit)
	mac := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	rec := EncodeL2Unicast(mac, 1, 0, true, 1, true, 0)
	for i := range uint16(6) {
		a.WriteReg16(RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(RegTableAccessCtrl, TableCmdWrite|TableTypeL2)
	txDMA16(n, xdata, 0x0300*8, pkt)
	a.WriteReg16(RegNICTXCMDR, 1)
	if !n.InjectRXFrameWithReason(eth, 1, 0) {
		t.Fatal("InjectRXFrameWithReason before NICResetBit failed")
	}

	a.WriteReg16(RegChipReset, NICResetBit)
	if got := a.ReadReg16(RegChipReset); got != 0 {
		t.Fatalf("NICResetBit did not self-clear: 0x%04X", got)
	}
	if got := readPair(RegNICTXBuffCtrlL, RegNICTXBuffCtrlH); got != 0x03FE {
		t.Fatalf("NICResetBit clobbered txStop: 0x%04X, want 0x03FE", got)
	}
	if got := readPair(RegNICRXBuffCtrlL, RegNICRXBuffCtrlH); got != 0x02FF {
		t.Fatalf("NICResetBit clobbered rxStop: 0x%04X, want 0x02FF", got)
	}
	if got := readPair(RegNICCTXCPRL, RegNICCTXCPRH); got != 0x0300 {
		t.Fatalf("NICResetBit CTXCPRH:L = 0x%04X, want 0x0300", got)
	}
	if got := n.Core().RXQueueLen(); got != 0 {
		t.Fatalf("NICResetBit RXQueueLen = %d, want 0", got)
	}
	if got := a.ReadReg16(RegNICIMS); got != 0 {
		t.Fatalf("NICResetBit RegNICIMS = 0x%04X, want 0", got)
	}
	if !a.VLANEnabled() {
		t.Fatal("NICResetBit unexpectedly cleared RegVLANCtrl")
	}
	if _, ok := a.LookupL2Unicast(mac, 1, 0, true); !ok {
		t.Fatal("NICResetBit unexpectedly cleared L2 LUT entry")
	}
	if s := traceBuf.String(); !strings.Contains(s, "nic-reset") || !strings.Contains(s, "reg=0x1322") {
		t.Fatalf("missing nic-reset trace event: %q", s)
	}
}

func TestNIC16BitRingBoundsValidation(t *testing.T) {
	a := NewASIC(ChipIDRTL8367C)
	n := NewNIC(a)
	a.OnRegRead = n.HandleASICRead
	a.OnRegWrite = n.HandleASICWrite

	readPair := func(lo, hi uint16) uint16 {
		return (a.ReadReg16(hi) << 8) | a.ReadReg16(lo)
	}
	eth := makeIPv4UDPFrame([6]byte{0x02, 0, 0, 0, 0, 1}, [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 18) // 60B
	pkt := txPacket16(eth, 0x00)
	xdata := make([]byte, 0x2000)

	var gotTX int
	n.OnTXFrame = func([]byte, soc.CPUTag, bool) { gotTX++ }

	// 1. Invalid txStop <= rxStop disables TX and restoring txStop > rxStop re-enables it.
	a.WriteReg16(RegNICRXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICRXBuffCtrlH, 0x03) // rxStop = 0x03FF
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x02) // txStop = 0x02FF <= rxStop
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0 {
		t.Fatalf("invalid bounds TXASRH:L = 0x%04X, want 0", got)
	}
	txDMA16(n, xdata, 0x0400*8, pkt)
	a.WriteReg16(RegNICTXCMDR, 1)
	if gotTX != 0 || n.TXResyncs() != 1 {
		t.Fatalf("invalid bounds TX: sent=%d resyncs=%d, want (0, 1)", gotTX, n.TXResyncs())
	}

	a.WriteReg16(RegNICTXBuffCtrlL, 0xFE)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x04) // txStop = 0x04FE > 0x03FF
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0x00FF {
		t.Fatalf("restored bounds TXASRH:L = 0x%04X, want 0x00FF", got)
	}
	txDMA16(n, xdata, 0x0400*8, pkt)
	a.WriteReg16(RegNICTXCMDR, 1)
	if gotTX != 1 || n.TXResyncs() != 1 {
		t.Fatalf("restored bounds TX: sent=%d resyncs=%d, want (1, 1)", gotTX, n.TXResyncs())
	}

	// 2. Out-of-range stop registers are masked to DMA-addressable ranges (0x07FF / 0x0FFF).
	a.WriteReg16(RegNICRXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICRXBuffCtrlH, 0xFF) // masked to 0x07FF -> 0x4000 bytes
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICTXBuffCtrlH, 0xFF) // masked to 0x0FFF -> 2048 slots at 0x0800
	if got := readPair(RegNICCTXCPRL, RegNICCTXCPRH); got != 0x0800 {
		t.Fatalf("masked CTXCPRH:L = 0x%04X, want 0x0800", got)
	}
	if got := readPair(RegNICTXASRL, RegNICTXASRH); got != 0x0800 {
		t.Fatalf("masked TXASRH:L = 0x%04X, want 0x0800", got)
	}

	// 3. Pending TX packet at 0x0300 survives byte-split 0x1A44=0xFF then 0x1A45=0x04 resize,
	// and a second packet written at the original producer offset before draining also drains cleanly.
	a.WriteReg16(RegNICRXBuffCtrlL, 0xFF)
	a.WriteReg16(RegNICRXBuffCtrlH, 0x02) // rxStop = 0x02FF -> txBase = 0x0300
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFE)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x03) // txStop = 0x03FE (255 slots)
	pktBytes := txDMA16(n, xdata, 0x0300*8, pkt)
	a.WriteReg16(RegNICTXBuffCtrlL, 0xFF) // intermediate txStop = 0x03FF (256 slots)
	a.WriteReg16(RegNICTXBuffCtrlH, 0x04) // final txStop = 0x04FF (512 slots)
	txDMA16(n, xdata, 0x0300*8+pktBytes, pkt)
	a.WriteReg16(RegNICTXCMDR, 1)
	if gotTX != 3 || n.TXResyncs() != 1 {
		t.Fatalf("pending TX across L/H resize: sent=%d resyncs=%d, want (3, 1)", gotTX, n.TXResyncs())
	}
}
