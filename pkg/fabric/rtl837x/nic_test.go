package rtl837x

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func newEnabledNIC(chipID uint32) (*NIC, *ASIC) {
	a := NewASIC(chipID)
	a.Regs[RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
	a.Regs[RegNICTXCtrl] |= regmap.RTL837xNICTXCtrlEnBit
	a.Regs[RegCPUTagCtrl] = regmap.RTL837xCPUTagIntEnBit
	a.Regs[RegCPUTagAwareCtrl] = uint32(cpuMask)
	n := NewNIC(a)
	a.OnRegRead = n.HandleASICRead
	a.OnRegWrite = n.HandleASICWrite
	return n, a
}

// txPacket builds a TX descriptor plus an untagged frame of n bytes filled with fill.
func txPacket(n int, fill byte) []byte {
	pkt := make([]byte, 8+n)
	pkt[4], pkt[5] = byte(n), byte(n>>8)
	for i := range n {
		pkt[8+i] = fill
	}
	return pkt
}

// txDMA stages pkt at XDATA 0x1000 and DMAs it, rounded up to 8-byte words, to TX ring offset off.
// It returns the bytes written.
func txDMA(n *NIC, xdata []byte, off int, pkt []byte) int {
	copy(xdata[0x1000:], pkt)
	count := (len(pkt) + 7) / 8 * 8
	n.core.WriteTXDMA(off, xdata, 0x1000, count)
	return count
}

func TestNICTXDrainsAllQueuedPackets(t *testing.T) {
	n, _ := newEnabledNIC(chip8373)
	const txBase = int(regmap.RTL837xNICRXStopDefault + 1)
	var got [][]byte
	n.OnTXFrame = func(eth []byte, _ CPUTag, _ bool) { got = append(got, eth) }

	xdata := make([]byte, 0x10000)
	off := txBase * 8
	queue := func(pkt []byte) { off += txDMA(n, xdata, off, pkt) }

	queue(txPacket(60, 0xA1))
	queue(txPacket(70, 0xB2))
	n.HandleASICWrite(RegNICTXCmd, 1)
	if len(got) != 2 || got[0][0] != 0xA1 || got[1][0] != 0xB2 || len(got[1]) != 70 {
		t.Fatalf("one kick sent %d frames, want both", len(got))
	}
	if v, _ := n.HandleASICRead(RegCPUTXCurrPkt); int(v) != off/8 {
		t.Fatalf("txSlot = %d, want %d", v, off/8)
	}

	got = nil
	n.HandleASICWrite(RegNICTXCmd, 1)
	if len(got) != 0 {
		t.Fatalf("empty kick sent %d frames", len(got))
	}

	queue(txPacket(64, 0xC3))
	n.HandleASICWrite(RegNICTXCmd, 1)
	if len(got) != 1 || !bytes.Equal(got[0], bytes.Repeat([]byte{0xC3}, 64)) {
		t.Fatalf("third packet not sent: %d frames", len(got))
	}
	if r := n.TXResyncs(); r != 0 {
		t.Fatalf("TXResyncs = %d, want 0", r)
	}
}

func TestNICTXResyncs(t *testing.T) {
	n, _ := newEnabledNIC(chip8373)
	const txBase = uint32(regmap.RTL837xNICRXStopDefault + 1)
	var sent int
	n.OnTXFrame = func([]byte, CPUTag, bool) { sent++ }
	xdata := make([]byte, 0x10000)
	dma := func(off int, pkt []byte) { txDMA(n, xdata, off, pkt) }
	slot := func() uint32 { v, _ := n.HandleASICRead(RegCPUTXCurrPkt); return v }

	// A descriptor claiming more than was written: resync to the write end, nothing sent.
	pkt := txPacket(60, 0xA1)
	pkt[4] = 200
	dma(int(txBase)*8, pkt)
	n.HandleASICWrite(RegNICTXCmd, 1)
	if sent != 0 || n.TXResyncs() != 1 || slot() != txBase+9 {
		t.Fatalf("overlong descriptor: sent %d, resyncs %d, txSlot %d; want 0, 1, %d", sent, n.TXResyncs(), slot(), txBase+9)
	}

	// A write behind txSlot leaves the producer alone.
	dma(int(txBase)*8, txPacket(60, 0xB2))
	n.HandleASICWrite(RegNICTXCmd, 1)
	if sent != 0 || n.TXResyncs() != 2 || slot() != txBase+9 {
		t.Fatalf("write behind txSlot: sent %d, resyncs %d, txSlot %d; want 0, 2, %d", sent, n.TXResyncs(), slot(), txBase+9)
	}
	dma((int(txBase)+9)*8, txPacket(60, 0xC3))
	n.HandleASICWrite(RegNICTXCmd, 1)
	if sent != 1 || n.TXResyncs() != 2 {
		t.Fatalf("after resyncs: sent %d, resyncs %d; want 1, 2", sent, n.TXResyncs())
	}
}

func TestNICRXPrioritizesControlFramesUnderFlood(t *testing.T) {
	n, _ := newEnabledNIC(chip8373)
	flood := eth(bcast, macA, -1, 0x0806)
	for range soc.MaxNICRXQueueDepth - soc.NICRXControlHeadroom {
		if !n.InjectRXFrameWithReason(flood, 1, 0) {
			t.Fatal("InjectRXFrameWithReason dropped before reaching flood limit")
		}
	}
	if n.InjectRXFrameWithReason(flood, 1, 0) {
		t.Fatal("InjectRXFrameWithReason accepted data past flood limit")
	}
	if got := n.core.RXQueueLen(); got != soc.MaxNICRXQueueDepth-soc.NICRXControlHeadroom {
		t.Fatalf("data flood rxQueue len = %d, want %d", got, soc.MaxNICRXQueueDepth-soc.NICRXControlHeadroom)
	}

	bpduDA := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	bpdu := eth(bpduDA, macSw, -1, 0x0026)
	if !n.InjectRXFrameWithReason(bpdu, 2, 0) {
		t.Fatal("control frame should use reserved headroom")
	}
	var staged [16]byte
	n.core.ReadRXDMA(8, staged[:], 0, 6)
	if !bytes.Equal(staged[:6], bcast[:]) {
		t.Fatalf("rxRing[0] dst = %x, want staged flood frame untouched", staged[:6])
	}
	// Consuming the staged flood frame immediately stages the prioritized BPDU next.
	n.HandleASICWrite(RegNICRXCmd, 1)
	n.core.ReadRXDMA(8, staged[:], 0, 6)
	if !bytes.Equal(staged[:6], bpduDA[:]) {
		t.Fatalf("next staged dst = %x, want BPDU %x", staged[:6], bpduDA)
	}
}

func TestNICRXInterruptFlow(t *testing.T) {
	n, a := newEnabledNIC(chip8373)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })

	// Queue two frames before the CPU services the first interrupt.
	n.InjectRXFrameWithReason(eth(bcast, macA, -1, 0x0806), 1, 0)
	n.InjectRXFrameWithReason(eth(bcast, macB, -1, 0x0806), 2, 0)
	if got := a.ReadReg(RegNICIntSts); got&NICIntRXIS == 0 {
		t.Fatalf("RegNICIntSts = 0x%08X, want NICIntRXIS set", got)
	}
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 asserted while NIC_INT_MSK.RXIE and EX1 were disabled")
	}

	// Enabling NIC_INT_MSK.RXIE and IE.EX1 allows PumpIRQ to assert TCON.3 (IE1).
	a.WriteReg(RegNICIntMsk, NICIntRXIE)
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // EX1=1
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 not asserted when frames queued with RXIE and EX1 enabled")
	}

	// Simulate ISR disabling EX1, clearing IE1, W1C RegNICIntSts, and acking only the first frame.
	cpu.SetRawSFR(mcs51.SFR_IE, 0)
	cpu.SetRawSFR(mcs51.SFR_TCON, 0)
	a.WriteReg(RegNICIntSts, NICIntRXIS)
	if got := a.ReadReg(RegNICIntSts); got&NICIntRXIS != 0 {
		t.Fatalf("RegNICIntSts after W1C = 0x%08X, want RXIS cleared", got)
	}
	a.WriteReg(RegNICRXCmd, 1)

	// Because frame 2 is still queued, RegNICRXCmd must re-arm NICIntRXIS so re-enabling EX1 fires IE1.
	if got := a.ReadReg(RegNICIntSts); got&NICIntRXIS == 0 {
		t.Fatalf("RegNICIntSts after acking frame 1 with frame 2 queued = 0x%08X, want NICIntRXIS re-armed", got)
	}
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2) // EX1=1
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) == 0 {
		t.Fatal("IE1 stalled for queued frame 2 after acking frame 1")
	}

	// Acking the final frame clears NICIntRXIS; PumpIRQ must not re-assert IE1 once drained.
	cpu.SetRawSFR(mcs51.SFR_TCON, 0)
	a.WriteReg(RegNICRXCmd, 1)
	if got := a.ReadReg(RegNICIntSts); got&NICIntRXIS != 0 {
		t.Fatalf("RegNICIntSts after draining queue = 0x%08X, want RXIS cleared", got)
	}
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("IE1 asserted after RX queue drained")
	}
}

func makeValidIPv4UDP(dst, src [6]byte, udpLen int, badL3, badL4 bool) []byte {
	f := make([]byte, 14+20+8+udpLen)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	f[12], f[13] = 0x08, 0x00
	ip := f[14:]
	ip[0] = 0x45
	ip[2], ip[3] = byte((20+8+udpLen)>>8), byte(20+8+udpLen)
	ip[8], ip[9] = 64, 17
	copy(ip[12:16], []byte{192, 168, 1, 1})
	copy(ip[16:20], []byte{192, 168, 1, 2})
	ip[20+4], ip[20+5] = byte((8+udpLen)>>8), byte(8+udpLen)
	soc.ComputeChecksums(f)
	if badL3 {
		ip[10] ^= 0xFF
	}
	if badL4 {
		ip[20+6] ^= 0xFF
	}
	return f
}

func TestNICEnablesAndRXFilters(t *testing.T) {
	a := NewASIC(chip8373)
	n := NewNIC(a)
	a.OnRegRead = n.HandleASICRead
	a.OnRegWrite = n.HandleASICWrite
	n.SwitchMAC = func() [6]byte { return macSw }

	arp := eth(bcast, macA, -1, 0x0806)
	ucSw := eth(macSw, macA, -1, 0x88B5)
	ucOther := eth(macB, macA, -1, 0x88B5)
	mc := eth([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, macA, -1, 0x88B5)

	// Power-on defaults: RX_EN=0 and TX_EN=0 gate both directions.
	if n.InjectRXFrameWithReason(arp, 1, 0) {
		t.Fatal("InjectRXFrameWithReason accepted packet while RX_EN=0")
	}
	var sent int
	n.OnTXFrame = func([]byte, CPUTag, bool) { sent++ }
	xdata := make([]byte, 0x10000)
	txDMA(n, xdata, int(n.Core().TXSlot())*8, txPacket(60, 0xAA))
	a.WriteReg(RegNICTXCmd, 1)
	if sent != 0 {
		t.Fatal("RegNICTXCmd drained while TX_EN=0")
	}
	a.WriteReg(RegNICTXCtrl, regmap.RTL837xNICTXCtrlEnBit)
	a.WriteReg(RegNICTXCmd, 1)
	if sent != 1 {
		t.Fatalf("sent = %d after TX_EN=1, want 1", sent)
	}

	// Selective RX filters with RXAPE=0.
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlARPBit)
	if !n.InjectRXFrameWithReason(arp, 1, 0) || n.InjectRXFrameWithReason(ucSw, 1, 0) || n.InjectRXFrameWithReason(mc, 1, 0) {
		t.Fatal("ARPPE-only filter mismatch")
	}
	n.Reset()

	// RXPPS unicast filter modes 0..3.
	for _, tc := range []struct {
		pps     uint32
		wantSw  bool
		wantOth bool
	}{
		{0, false, false},
		{1, true, false},
		{2, false, true},
		{3, true, true},
	} {
		a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|(tc.pps<<regmap.RTL837xNICRXCtrlPPSShift))
		if got := n.InjectRXFrameWithReason(ucSw, 1, 0); got != tc.wantSw {
			t.Fatalf("PPS=%d ucSw=%v, want %v", tc.pps, got, tc.wantSw)
		}
		if got := n.InjectRXFrameWithReason(ucOther, 1, 0); got != tc.wantOth {
			t.Fatalf("PPS=%d ucOther=%v, want %v", tc.pps, got, tc.wantOth)
		}
		n.Reset()
	}

	// Multicast / Broadcast filters.
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlMCBit)
	if !n.InjectRXFrameWithReason(mc, 1, 0) || n.InjectRXFrameWithReason(arp, 1, 0) {
		t.Fatal("RXMPE filter mismatch")
	}
	n.Reset()
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlBCBit)
	if !n.InjectRXFrameWithReason(arp, 1, 0) || n.InjectRXFrameWithReason(mc, 1, 0) {
		t.Fatal("RXBPE filter mismatch")
	}
	n.Reset()

	// L3/L4 checksum error and truncated IPv4 header filters.
	badL3 := makeValidIPv4UDP(macSw, macA, 16, true, false)
	badL4 := makeValidIPv4UDP(macSw, macA, 16, false, true)
	truncL3 := make([]byte, 14+12)
	copy(truncL3[0:6], macSw[:])
	copy(truncL3[6:12], macA[:])
	truncL3[12], truncL3[13], truncL3[14] = 0x08, 0x00, 0x45
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlAllBit)
	if n.InjectRXFrameWithReason(badL3, 1, 0) || n.InjectRXFrameWithReason(badL4, 1, 0) || n.InjectRXFrameWithReason(truncL3, 1, 0) {
		t.Fatal("bad L3/L4 checksum or truncated IPv4 accepted with RL3CEPE=0/RL4CEPE=0")
	}
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlAllBit|regmap.RTL837xNICRXCtrlL3ErrBit|regmap.RTL837xNICRXCtrlL4ErrBit)
	if !n.InjectRXFrameWithReason(badL3, 1, 0) || !n.InjectRXFrameWithReason(badL4, 1, 0) {
		t.Fatal("bad L3/L4 checksum rejected despite RL3CEPE=1/RL4CEPE=1")
	}
	n.Reset()

	// RXMTU gating: 0->1534, 1->2048.
	jumbo := make([]byte, 1600)
	copy(jumbo[:12], append(macSw[:], macA[:]...))
	jumbo[12], jumbo[13] = 0x88, 0xB5
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlAllBit)
	if n.InjectRXFrameWithReason(jumbo, 1, 0) {
		t.Fatal("1600B frame accepted under RXMTU=0 (1534)")
	}
	a.WriteReg(RegNICRXCtrl, regmap.RTL837xNICRXCtrlEnBit|regmap.RTL837xNICRXCtrlAllBit|(1<<regmap.RTL837xNICRXCtrlMTUShift))
	if !n.InjectRXFrameWithReason(jumbo, 1, 0) {
		t.Fatal("1600B frame rejected under RXMTU=1 (2048)")
	}
	n.Reset()

	// TX loopback (0x7860 bit 1) feeds TX back into RX instead of OnTXFrame.
	a.WriteReg(RegCPUTagAwareCtrl, uint32(cpuMask))
	a.WriteReg(RegCPUTagCtrl, regmap.RTL837xCPUTagIntEnBit)
	a.WriteReg(RegNICTXCtrl, regmap.RTL837xNICTXCtrlEnBit|regmap.RTL837xNICTXCtrlLoopbackBit)
	sent = 0
	txDMA(n, xdata, int(n.Core().TXSlot())*8, txPacket(60, 0x5A))
	a.WriteReg(RegNICTXCmd, 1)
	if sent != 0 || n.Core().RXQueueLen() != 1 {
		t.Fatalf("loopback got sent=%d rxLen=%d, want 0, 1", sent, n.Core().RXQueueLen())
	}
}

func TestNICCPUTagControlAndAwareMask(t *testing.T) {
	n, a := newEnabledNIC(chip8373)
	frame := eth(bcast, macA, -1, 0x0806)

	// INT_CPUTAG_EN=0 omits tag.
	a.WriteReg(RegCPUTagCtrl, 0)
	n.InjectRXFrameWithReason(frame, 2, 0x1F)
	var ring [32]byte
	n.Core().ReadRXDMA(0, ring[:], 0, len(ring))
	if ring[2]&soc.RXDescCPUTag != 0 || ring[20] != 0x08 || ring[21] != 0x06 {
		t.Fatalf("INT_CPUTAG_EN=0 inserted tag: % X", ring[:24])
	}
	n.Reset()

	// INSERTMOD=1 (TRAPPING): inserts tag for reason != 0, omits for reason == 0.
	a.WriteReg(RegCPUTagCtrl, regmap.RTL837xCPUTagIntEnBit|(regmap.RTL837xCPUTagInsertTrap<<regmap.RTL837xCPUTagIntInsertShift))
	n.InjectRXFrameWithReason(frame, 2, 0)
	n.Core().ReadRXDMA(0, ring[:], 0, len(ring))
	if ring[2]&soc.RXDescCPUTag != 0 || ring[20] != 0x08 || ring[21] != 0x06 {
		t.Fatalf("INSERTMOD=1 reason=0 inserted tag: % X", ring[:24])
	}
	n.Core().ConsumeRX()
	n.InjectRXFrameWithReason(frame, 2, 0x1F)
	n.Core().ReadRXDMA(0, ring[:], 0, len(ring))
	if ring[2]&soc.RXDescCPUTag == 0 || ring[20] != 0x88 || ring[21] != 0x99 || ring[23] != 0x1F {
		t.Fatalf("INSERTMOD=1 reason=0x1F missing tag/reason: % X", ring[:28])
	}
	n.Reset()

	// 0x603C bit 9 = 0 disables TX CPU tag parsing.
	a.WriteReg(RegCPUTagAwareCtrl, 0)
	var gotHasTag bool
	var gotEth []byte
	n.OnTXFrame = func(e []byte, _ CPUTag, hasTag bool) { gotEth, gotHasTag = e, hasTag }
	tagged := soc.FormatCPUTaggedFrame(frame, 0, 0x0004)
	pkt := make([]byte, 8+len(tagged))
	pkt[4], pkt[5] = byte(len(tagged)), byte(len(tagged)>>8)
	copy(pkt[8:], tagged)
	xdata := make([]byte, 0x10000)
	txDMA(n, xdata, int(n.Core().TXSlot())*8, pkt)
	a.WriteReg(RegNICTXCmd, 1)
	if gotHasTag || !bytes.Equal(gotEth, tagged) {
		t.Fatalf("unaware TX parsed CPU tag: hasTag=%v len=%d", gotHasTag, len(gotEth))
	}
}

func TestNICDynamicRingBoundsAndReset(t *testing.T) {
	n, a := newEnabledNIC(chip8373)
	a.OnNICReset = n.SoftReset
	a.OnSwitchReset = n.Reset

	// Configure Horaco runtime bounds: RX 0x2FF (768 slots), TX 0x3FE (255 slots at base 0x300).
	a.WriteReg(RegNICRXBuffCtrl, 0x2FF)
	a.WriteReg(RegNICBuffSizeCtrl, 0x3FE)
	if v := a.ReadReg(RegNICTXBuffAvail); v != 0xFF {
		t.Fatalf("RegNICTXBuffAvail = 0x%X, want 0xFF", v)
	}
	if v := a.ReadReg(RegCPUTXCurrPkt); v != 0x300 {
		t.Fatalf("RegCPUTXCurrPkt = 0x%X, want 0x300", v)
	}

	var sent int
	n.OnTXFrame = func([]byte, CPUTag, bool) { sent++ }
	xdata := make([]byte, 0x10000)
	for range 35 {
		slot := a.ReadReg(RegCPUTXCurrPkt)
		txDMA(n, xdata, int(slot)*8, txPacket(60, 0x77))
		a.WriteReg(RegNICTXCmd, 1)
	}
	if sent != 35 || n.TXResyncs() != 0 {
		t.Fatalf("wrap TX sent=%d resyncs=%d, want 35, 0", sent, n.TXResyncs())
	}

	// Standalone SW_NIC_RST (ResetNICBit) preserves active NIC CSR bounds/controls and resets 0x7884/0x7890 to 0x400.
	rxCtrl := a.Regs[RegNICRXCtrl]
	txCtrl := a.Regs[RegNICTXCtrl]
	a.WriteReg(RegReset, ResetNICBit)
	if a.Regs[RegNICRXBuffCtrl] != 0x2FF ||
		a.Regs[RegNICBuffSizeCtrl] != 0x3FE ||
		a.Regs[RegNICRXCtrl] != rxCtrl ||
		a.Regs[RegNICTXCtrl] != txCtrl {
		t.Fatalf("SW_NIC_RST altered NIC CSRs: RXB=0x%X TXB=0x%X RXC=0x%X TXC=0x%X",
			a.Regs[RegNICRXBuffCtrl], a.Regs[RegNICBuffSizeCtrl], a.Regs[RegNICRXCtrl], a.Regs[RegNICTXCtrl])
	}
	if v := a.ReadReg(RegNICTXCurrPkt); v != regmap.RTL837xNICSoftResetTXSlot {
		t.Fatalf("RegNICTXCurrPkt after SW_NIC_RST = 0x%X, want 0x%X", v, regmap.RTL837xNICSoftResetTXSlot)
	}
	if v := a.ReadReg(RegCPUTXCurrPkt); v != regmap.RTL837xNICSoftResetTXSlot {
		t.Fatalf("RegCPUTXCurrPkt after SW_NIC_RST = 0x%X, want 0x%X", v, regmap.RTL837xNICSoftResetTXSlot)
	}
	if v := uint32(n.Core().TXSlot()); v != regmap.RTL837xNICSoftResetTXSlot {
		t.Fatalf("NICCore.TXSlot after SW_NIC_RST = 0x%X, want 0x%X", v, regmap.RTL837xNICSoftResetTXSlot)
	}
	if v := a.ReadReg(RegNICTXBuffAvail); v != 0xFF {
		t.Fatalf("RegNICTXBuffAvail after SW_NIC_RST = 0x%X, want 0xFF", v)
	}

	// TX DMA/kick before rewriting 0x7848 stays synchronized with NICCore at base 0x400.
	prevSent := sent
	txDMA(n, xdata, int(regmap.RTL837xNICSoftResetTXSlot)*8, txPacket(60, 0x88))
	a.WriteReg(RegNICTXCmd, 1)
	if sent != prevSent+1 || n.TXResyncs() != 0 {
		t.Fatalf("post-SW_NIC_RST TX sent=%d (want %d) resyncs=%d (want 0)", sent, prevSent+1, n.TXResyncs())
	}
	const wantPostTX = regmap.RTL837xNICSoftResetTXSlot + 9 // 8B desc + 60B frame = 9 slots
	if v := a.ReadReg(RegNICTXCurrPkt); v != wantPostTX {
		t.Fatalf("RegNICTXCurrPkt after post-SW_NIC_RST TX = 0x%X, want 0x%X", v, wantPostTX)
	}
	if v := a.ReadReg(RegCPUTXCurrPkt); v != wantPostTX {
		t.Fatalf("RegCPUTXCurrPkt after post-SW_NIC_RST TX = 0x%X, want 0x%X", v, wantPostTX)
	}
	if v := uint32(n.Core().TXSlot()); v != wantPostTX {
		t.Fatalf("NICCore.TXSlot after post-SW_NIC_RST TX = 0x%X, want 0x%X", v, wantPostTX)
	}

	// Writing 0x7848 re-latches 0x7884/0x7890 and NICCore.TXSlot to rxStop+1 (0x300).
	a.WriteReg(RegNICRXBuffCtrl, 0x2FF)
	if v := a.ReadReg(RegNICTXCurrPkt); v != 0x300 {
		t.Fatalf("RegNICTXCurrPkt after 0x7848 write = 0x%X, want 0x300", v)
	}
	if v := a.ReadReg(RegCPUTXCurrPkt); v != 0x300 {
		t.Fatalf("RegCPUTXCurrPkt after 0x7848 write = 0x%X, want 0x300", v)
	}
	if v := uint32(n.Core().TXSlot()); v != 0x300 {
		t.Fatalf("NICCore.TXSlot after 0x7848 write = 0x%X, want 0x300", v)
	}

	// Full switchcore reset restores defaults (0x4FF / 0x7FE -> base 0x500, avail 0x2FF).
	a.WriteReg(RegReset, ResetSwitchBit)
	if a.Regs[RegNICRXBuffCtrl] != regmap.RTL837xNICRXStopDefault ||
		a.Regs[RegNICBuffSizeCtrl] != regmap.RTL837xNICTXStopDefault ||
		a.Regs[RegNICRXCtrl] != regmap.RTL837xNICRXCtrlDefault ||
		a.Regs[RegNICTXCtrl] != 0 {
		t.Fatalf("switch reset did not restore NIC defaults: RXB=0x%X TXB=0x%X RXC=0x%X TXC=0x%X",
			a.Regs[RegNICRXBuffCtrl], a.Regs[RegNICBuffSizeCtrl], a.Regs[RegNICRXCtrl], a.Regs[RegNICTXCtrl])
	}
	if v := a.ReadReg(RegNICTXCurrPkt); v != 0x500 {
		t.Fatalf("RegNICTXCurrPkt after switch reset = 0x%X, want 0x500", v)
	}
	if v := a.ReadReg(RegCPUTXCurrPkt); v != 0x500 {
		t.Fatalf("RegCPUTXCurrPkt after switch reset = 0x%X, want 0x500", v)
	}
	if v := a.ReadReg(RegNICTXBuffAvail); v != 0x2FF {
		t.Fatalf("RegNICTXBuffAvail after switch reset = 0x%X, want 0x2FF", v)
	}
}

func TestNICNilASICGuards(t *testing.T) {
	n := NewNIC(nil)
	n.HandleASICWrite(RegNICRXCmd, 1)
	n.HandleASICWrite(RegNICTXCmd, 1)
	n.HandleASICWrite(RegNICIntSts, NICIntRXIS)
	n.HandleASICWrite(RegNICBuffSizeCtrl, 0x3FE)

	frame := eth(bcast, macA, -1, 0x0806)
	if !n.InjectRXFrameWithReason(frame, 1, 0) {
		t.Fatal("NewNIC(nil).InjectRXFrameWithReason dropped valid frame")
	}

	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.SetRawSFR(mcs51.SFR_IE, 1<<2)
	n.PumpIRQ(cpu)
	if cpu.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0 {
		t.Fatal("NewNIC(nil).PumpIRQ asserted IE1 with nil asic")
	}
}
