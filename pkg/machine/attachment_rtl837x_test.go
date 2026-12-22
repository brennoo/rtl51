package machine

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

func programRTL837xVendorRegs(a *rtl837x.ASIC) {
	chipID := a.Regs[rtl837x.RegModelNameInfo]
	ports := rtl837x.ChipPortMask(chipID)
	cpuMask := uint16(1) << rtl837x.CPUPort
	front := ports &^ cpuMask
	a.VLANTable[1] = 0x0207FFFF
	if chip.ModelRTL8372.Matches(chipID) {
		a.VLANTable[1] = 0x0207E3F8
	}
	a.Regs[rtl837x.RegVLANCtrl] = 1 << 2
	a.Regs[rtl837x.RegVLANPortIgrFltr] = uint32(ports)
	for p := range uint16(5) {
		a.Regs[rtl837x.RegVLANPortPVID+4*p] = 0x001001
	}
	for p := range uint16(rtl837x.CPUPort) {
		if front>>p&1 != 0 {
			a.Regs[rtl837x.RegPortIsolation+4*p] = uint32(ports)
			a.Regs[rtl837x.RegMSTPState] |= 3 << (2 * p)
			a.Regs[rtl837x.RegL2PortLearnLimit+4*p] = 0x1040
		}
	}
	for _, r := range []uint16{rtl837x.RegL2UnknUCFloodMsk, rtl837x.RegL2UnknMCFloodMsk, rtl837x.RegIPv4UnknMCFloodMsk, rtl837x.RegL2BCFloodMsk} {
		a.Regs[r] = uint32(front)
	}
	a.Regs[rtl837x.RegL2PortLimitAct] = 1
	a.Regs[rtl837x.RegACLActCtrl+4*58] = 0x24
	a.Regs[rtl837x.RegExtCPUCtrl] = rtl837x.CPUPort
	a.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
	a.Regs[rtl837x.RegNICTXCtrl] |= regmap.RTL837xNICTXCtrlEnBit
	a.Regs[rtl837x.RegCPUTagCtrl] = regmap.RTL837xCPUTagIntEnBit
	a.Regs[rtl837x.RegCPUTagAwareCtrl] = uint32(cpuMask)
	a.Regs[rtl837x.RegVLANPortEgrTag] = 0
}

func newAttachMachine(t *testing.T, chipID uint32) (*Machine, *rtl837x.Fabric) {
	t.Helper()
	m, err := New(minimalLoopImage(), firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chipID,
	}, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f := m.Fabric.(*rtl837x.Fabric)
	programRTL837xVendorRegs(f.ASIC)
	return m, f
}

func makeTestEth(dst, src [6]byte, etype uint16, payload ...byte) []byte {
	b := make([]byte, 0, 64)
	b = append(b, dst[:]...)
	b = append(b, src[:]...)
	b = binary.BigEndian.AppendUint16(b, etype)
	b = append(b, payload...)
	if len(b) < 60 {
		b = append(b, make([]byte, 60-len(b))...)
	}
	return b
}

func lookupL2Slot(a *rtl837x.ASIC, mac [6]byte, vid uint16) (int, uint8) {
	k := rtl837x.EncodeL2Unicast(mac, vid, 0, false, 0)
	a.Regs[rtl837x.RegTblDataInA] = k[0]
	a.Regs[rtl837x.RegTblDataInB] = k[1]
	a.Regs[rtl837x.RegTblData0] = 0
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x01)
	if a.Regs[rtl837x.RegTblData0]&(1<<12) == 0 {
		return -1, 0
	}
	port := uint8((a.Regs[rtl837x.RegL2DataOutB] >> 30) | ((a.Regs[rtl837x.RegL2DataOutC] & 0x03) << 2))
	return int(a.Regs[rtl837x.RegTblData0] & 0x0FFF), port
}

func TestAttachDetachLinkState(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	a := f.ASIC
	up := func(bit uint) bool { return a.Regs[rtl837x.RegLinksSts]>>bit&1 != 0 }
	const linkSpeed2500M = uint32(0x5)
	const linkSpeed10G = uint32(0x4)

	if a.Regs[rtl837x.RegLinksSts] != (1<<rtl837x.CPUPort|1<<(16+rtl837x.CPUPort)) ||
		a.Regs[rtl837x.RegLinks] != 0 ||
		a.Regs[rtl837x.RegLinks89] != linkSpeed10G<<4 ||
		a.Regs[rtl837x.RegLinksDuplex] != 1<<rtl837x.CPUPort ||
		a.Regs[rtl837x.RegLinksPause] != 1<<rtl837x.CPUPort ||
		a.Regs[rtl837x.RegLinksRXPause] != 1<<rtl837x.CPUPort {
		t.Fatalf("power-on link regs: Sts=0x%08X Links=0x%08X Links89=0x%08X Duplex=0x%08X TXPause=0x%08X RXPause=0x%08X",
			a.Regs[rtl837x.RegLinksSts], a.Regs[rtl837x.RegLinks], a.Regs[rtl837x.RegLinks89], a.Regs[rtl837x.RegLinksDuplex], a.Regs[rtl837x.RegLinksPause], a.Regs[rtl837x.RegLinksRXPause])
	}

	for _, p := range []uint8{4, 8} {
		m.Attach(p)
		if !up(uint(p)) || !up(16+uint(p)) {
			t.Fatalf("port %d link bit not set after Attach: 0x%08X", p, a.Regs[rtl837x.RegLinksSts])
		}
		m.Detach(p)
		if up(uint(p)) || up(16+uint(p)) {
			t.Fatalf("port %d link bit still set after Detach: 0x%08X", p, a.Regs[rtl837x.RegLinksSts])
		}
		if p < 8 && (a.Regs[rtl837x.RegLinks]>>(4*p))&0xF != 0 {
			t.Fatalf("port %d RegLinks nibble not cleared: 0x%08X", p, a.Regs[rtl837x.RegLinks])
		}
		if a.Regs[rtl837x.RegLinksDuplex]>>p&1 != 0 {
			t.Fatalf("port %d duplex bit not cleared: 0x%08X", p, a.Regs[rtl837x.RegLinksDuplex])
		}
		if p == 8 && a.Regs[rtl837x.RegLinks89]&0x0F != 0 {
			t.Fatalf("port 8 RegLinks89 nibble not cleared: 0x%08X", a.Regs[rtl837x.RegLinks89])
		}
		m.Attach(p)
		if !up(uint(p)) || !up(16+uint(p)) {
			t.Fatalf("port %d link bit not restored by a second Attach: 0x%08X", p, a.Regs[rtl837x.RegLinksSts])
		}
	}
	wantLinks := linkSpeed2500M << (4 * 4)
	wantLinks89 := linkSpeed10G | linkSpeed10G<<4
	wantDuplex := uint32(1<<4 | 1<<8 | 1<<rtl837x.CPUPort)
	if a.Regs[rtl837x.RegLinks] != wantLinks || a.Regs[rtl837x.RegLinks89]&0xFF != wantLinks89 || a.Regs[rtl837x.RegLinksDuplex] != wantDuplex {
		t.Fatalf("RegLinks = 0x%08X (want 0x%08X), RegLinks89 = 0x%08X (want 0x%02X), RegLinksDuplex = 0x%08X (want 0x%08X)",
			a.Regs[rtl837x.RegLinks], wantLinks, a.Regs[rtl837x.RegLinks89], wantLinks89, a.Regs[rtl837x.RegLinksDuplex], wantDuplex)
	}

	m.Detach(rtl837x.CPUPort)
	if !up(rtl837x.CPUPort) || !up(16+rtl837x.CPUPort) {
		t.Fatalf("Detach(CPUPort) cleared the CPU link bit: 0x%08X", a.Regs[rtl837x.RegLinksSts])
	}

	// Absent chip ports (0..2 on RTL8372) never report link up even when Attach is called.
	m72, f72 := newAttachMachine(t, chip.IDRTL8372)
	for _, p := range []uint8{0, 1, 2} {
		m72.Attach(p)
		if f72.ASIC.Regs[rtl837x.RegLinksSts]&(1<<p|1<<(16+p)) != 0 {
			t.Fatalf("RTL8372 absent port %d reported link up: 0x%08X", p, f72.ASIC.Regs[rtl837x.RegLinksSts])
		}
	}
	m72.Attach(4)
	if f72.ASIC.Regs[rtl837x.RegLinksSts]&(1<<4|1<<20) != (1<<4 | 1<<20) {
		t.Fatalf("RTL8372 valid port 4 did not link up: 0x%08X", f72.ASIC.Regs[rtl837x.RegLinksSts])
	}
}

func TestAttachIngressLearnsAndEgresses(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	att := m.Attach(4)
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0, 0, 0, 0, 0x55}

	m.IngressFrame(4, makeTestEth(bcast, src, 0x0806))
	m.StepBatch(10)

	k := rtl837x.EncodeL2Unicast(src, 1, 0, false, 0)
	wantIdx := rtl837x.L2HashBucket(k[0], k[1]) * 4
	if i, p := lookupL2Slot(f.ASIC, src, 1); i != wantIdx || p != 4 {
		t.Fatalf("source not learned on port 4 at hashed slot %d: idx=%d port=%d", wantIdx, i, p)
	}
	if f.NIC.Core().RXQueueLen() == 0 {
		t.Fatalf("CPU did not receive the flooded frame via NIC.InjectRXFrameWithReason")
	}

	other := [6]byte{0x02, 0, 0, 0, 0, 0x22}
	m.IngressFrame(2, makeTestEth(src, other, 0x0800))
	m.StepBatch(10)

	select {
	case got := <-att.RX:
		if len(got) == 0 {
			t.Fatalf("empty frame delivered to the attachment")
		}
	case <-time.After(time.Second):
		t.Fatalf("no frame delivered to the attachment")
	}

	for range soc.MaxPortQueueDepth + 5 {
		m.IngressFrame(4, makeTestEth(bcast, src, 0x0806))
	}
	if m.IngressDrops(4) != 5 {
		t.Fatalf("IngressDrops(4) = %d, want 5", m.IngressDrops(4))
	}
	m.StepBatch(10)
	for range 5 {
		m.IngressFrame(2, makeTestEth(src, other, 0x0800))
	}
	m.StepBatch(1)
	for range soc.MaxPortQueueDepth {
		m.IngressFrame(2, makeTestEth(src, other, 0x0800))
	}
	m.StepBatch(1)
	if got := att.RXDrops.Load(); got != 5 {
		t.Fatalf("RXDrops = %d, want 5", got)
	}
}

func TestAttachIngressConcurrentWithStepBatch(t *testing.T) {
	m, _ := newAttachMachine(t, chip.IDRTL8373)
	m.Attach(4)
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	macA := [6]byte{0x02, 0, 0, 0, 0, 0x0A}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 500 {
			m.IngressFrame(4, makeTestEth(bcast, macA, 0x0806))
		}
	}()
	for range 50 {
		m.StepBatch(1000)
	}
	<-done
}

func TestBoardProfilesAndParsePortMap(t *testing.T) {
	if got, ok := board.DefaultForChip(chip.FamilyRTL837x, chip.IDRTL8373); !ok || !slices.Equal(got.FrontToChip, board.HRUI8GT1SFP.FrontToChip) {
		t.Fatalf("RTL8373 default = (%+v, %v), want %v", got, ok, board.HRUI8GT1SFP.FrontToChip)
	}
	if got, ok := board.DefaultForChip(chip.FamilyRTL837x, chip.IDRTL8372); !ok || !slices.Equal(got.FrontToChip, board.HRUI4GT2SFP.FrontToChip) {
		t.Fatalf("RTL8372 default = (%+v, %v), want %v", got, ok, board.HRUI4GT2SFP.FrontToChip)
	}
	if got, ok := firmware.ResolveBoard(firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x04889A82}}); !ok || !slices.Equal(got.FrontToChip, board.HRUI4GT2XGT.FrontToChip) {
		t.Fatalf("HRRF board = (%+v, %v), want %v", got, ok, board.HRUI4GT2XGT.FrontToChip)
	}

	b, err := board.ParsePortMap("4,5,6,7,8,3", rtl837x.FrontPortMask(chip.IDRTL8372))
	if err != nil || !slices.Equal(b.FrontToChip, []uint8{4, 5, 6, 7, 8, 3}) {
		t.Fatalf("ParsePortMap valid = %+v, %v", b, err)
	}
	if cp, ok := b.ChipPort(1); !ok || cp != 4 {
		t.Fatalf("ChipPort(1) = %d, %v, want 4, true", cp, ok)
	}
	if fp, ok := b.FrontPort(3); !ok || fp != 6 {
		t.Fatalf("FrontPort(3) = %d, %v, want 6, true", fp, ok)
	}

	for _, bad := range []string{"", "0,4,5", "4,4", "9", "abc"} {
		if _, err := board.ParsePortMap(bad, rtl837x.FrontPortMask(chip.IDRTL8372)); err == nil {
			t.Fatalf("ParsePortMap(%q) succeeded on RTL8372", bad)
		}
	}
}

func TestCPUMACTracksARPAndIPv4Only(t *testing.T) {
	m, _ := newAttachMachine(t, chip.IDRTL8373)
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	rma02 := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02}
	macA := [6]byte{0x02, 0, 0, 0, 0, 0x0A}
	macSw := [6]byte{0x02, 0, 0, 0, 0, 0x99}

	m.handleCPUTX(makeTestEth(rma02, macA, 0x8809, 0x01), soc.CPUTag{Flags: 0x0020, PortMask: 1 << 2}, true)
	if mac, ok := m.CPUMAC(); ok {
		t.Fatalf("CPUMAC() learned %X from a slow-protocol frame", mac)
	}
	m.handleCPUTX(makeTestEth(bcast, macSw, 0x0806), soc.CPUTag{}, false)
	m.handleCPUTX(makeTestEth(rma02, macA, 0x8809, 0x01), soc.CPUTag{Flags: 0x0020, PortMask: 1 << 2}, true)
	if mac, ok := m.CPUMAC(); !ok || mac != macSw {
		t.Fatalf("CPUMAC() = %X, %v, want %X", mac, ok, macSw)
	}
}

func TestPcapSinkRecordsPortsAndCPUTag(t *testing.T) {
	m, _ := newAttachMachine(t, chip.IDRTL8373)
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	rma02 := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02}
	macA := [6]byte{0x02, 0, 0, 0, 0, 0x0A}
	macSw := [6]byte{0x02, 0, 0, 0, 0, 0x99}

	var buf bytes.Buffer
	sink, err := soc.NewPcapSink(&buf, nil, m.BoardProfile(), m.NumChipPorts(), m.CPUPort())
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}
	m.SetPcap(sink)
	m.Attach(2)

	m.IngressFrame(4, makeTestEth(bcast, macA, 0x0806))
	m.StepBatch(10)
	m.handleCPUTX(makeTestEth(rma02, macSw, 0x8809, 0x01), soc.CPUTag{Flags: 0x0020, PortMask: 1 << 2}, true)
	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}
	sink.Record(4, soc.PcapInbound, 0, makeTestEth(bcast, macA, 0x0806))

	raw := buf.Bytes()
	if len(raw) < 28 || binary.LittleEndian.Uint32(raw[0:4]) != 0x0A0D0D0A {
		t.Fatalf("missing pcapng SHB")
	}
	type epb struct {
		pkt []byte
		dir soc.PcapDirection
		ts  uint64
	}
	var idbs int
	var allTS []uint64
	epbByIf := make(map[uint32][]epb)
	for off := 0; off+8 <= len(raw); {
		btype := binary.LittleEndian.Uint32(raw[off : off+4])
		blen := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		if blen < 12 || off+blen > len(raw) || binary.LittleEndian.Uint32(raw[off+blen-4:off+blen]) != uint32(blen) {
			t.Fatalf("invalid block len %d at %d", blen, off)
		}
		switch btype {
		case 0x00000001:
			idbs++
		case 0x00000006:
			ifID := binary.LittleEndian.Uint32(raw[off+8 : off+12])
			ts := uint64(binary.LittleEndian.Uint32(raw[off+12:off+16]))<<32 | uint64(binary.LittleEndian.Uint32(raw[off+16:off+20]))
			allTS = append(allTS, ts)
			capLen := int(binary.LittleEndian.Uint32(raw[off+20 : off+24]))
			opt := off + 28 + (capLen+3)&^3
			if binary.LittleEndian.Uint16(raw[opt:]) != 2 || binary.LittleEndian.Uint16(raw[opt+2:]) != 4 {
				t.Fatalf("EPB at %d missing epb_flags option", off)
			}
			dir := soc.PcapDirection(binary.LittleEndian.Uint32(raw[opt+4:]))
			epbByIf[ifID] = append(epbByIf[ifID], epb{bytes.Clone(raw[off+28 : off+28+capLen]), dir, ts})
		}
		off += blen
	}
	for i, ts := range allTS {
		if ts >= 1_000_000 {
			t.Fatalf("EPB[%d] timestamp = %d us, expected emulated microseconds (< 1s)", i, ts)
		}
		if i > 0 && ts < allTS[i-1] {
			t.Fatalf("EPB[%d] timestamp %d < previous %d", i, ts, allTS[i-1])
		}
	}
	if idbs != int(m.NumChipPorts()) {
		t.Fatalf("IDB count = %d, want %d", idbs, m.NumChipPorts())
	}
	if len(epbByIf[4]) != 1 || epbByIf[4][0].dir != soc.PcapInbound {
		t.Fatalf("port 4 EPBs = %+v, want one inbound", epbByIf[4])
	}
	if len(epbByIf[3]) != 0 {
		t.Fatalf("unattached port 3 has %d EPBs", len(epbByIf[3]))
	}
	if len(epbByIf[2]) != 2 {
		t.Fatalf("port 2 EPBs = %d, want 2", len(epbByIf[2]))
	}
	for _, e := range epbByIf[2] {
		if e.dir != soc.PcapOutbound {
			t.Fatalf("port 2 EPB direction = %d, want outbound", e.dir)
		}
	}
	cpu := epbByIf[rtl837x.CPUPort]
	if len(cpu) != 2 || cpu[0].dir != soc.PcapOutbound || cpu[1].dir != soc.PcapInbound {
		t.Fatalf("CPU port EPBs = %+v, want outbound then inbound", cpu)
	}
	for i, e := range cpu {
		if binary.BigEndian.Uint16(e.pkt[12:14]) != soc.RTLTagEtherType {
			t.Fatalf("CPU EPB %d missing 0x8899 tag: %X", i, e.pkt[:20])
		}
	}
}

func TestPcapSinkHonorsCPUTagControlOnCPURX(t *testing.T) {
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	macA := [6]byte{0x02, 0, 0, 0, 0, 0x0A}

	recordCPURX := func(tagCtrl uint32) []byte {
		m, f := newAttachMachine(t, chip.IDRTL8373)
		f.ASIC.Regs[rtl837x.RegCPUTagCtrl] = tagCtrl
		var buf bytes.Buffer
		sink, err := soc.NewPcapSink(&buf, nil, m.BoardProfile(), m.NumChipPorts(), m.CPUPort())
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		m.SetPcap(sink)
		m.IngressFrame(4, makeTestEth(bcast, macA, 0x0806))
		m.StepBatch(10)
		if err := sink.Close(); err != nil {
			t.Fatalf("sink.Close: %v", err)
		}
		raw := buf.Bytes()
		for off := 0; off+8 <= len(raw); {
			btype := binary.LittleEndian.Uint32(raw[off : off+4])
			blen := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
			if btype == 0x00000006 {
				ifID := binary.LittleEndian.Uint32(raw[off+8 : off+12])
				if ifID == uint32(m.CPUPort()) {
					capLen := int(binary.LittleEndian.Uint32(raw[off+20 : off+24]))
					return bytes.Clone(raw[off+28 : off+28+capLen])
				}
			}
			off += blen
		}
		t.Fatalf("missing CPU port EPB for tagCtrl=0x%X", tagCtrl)
		return nil
	}

	untagged := recordCPURX(0)
	if et := binary.BigEndian.Uint16(untagged[12:14]); et != 0x8100 || binary.BigEndian.Uint16(untagged[16:18]) != 0x0806 {
		t.Fatalf("INT_CPUTAG_EN=0 pcap ethertype = 0x%04X / inner 0x%04X, want 0x8100 / 0x0806", et, binary.BigEndian.Uint16(untagged[16:18]))
	}
	tagged := recordCPURX(regmap.RTL837xCPUTagIntEnBit)
	if et := binary.BigEndian.Uint16(tagged[12:14]); et != rtl837x.RTLTagEtherType || binary.BigEndian.Uint16(tagged[20:22]) != 0x8100 {
		t.Fatalf("INT_CPUTAG_EN=1 pcap ethertype = 0x%04X / inner 0x%04X, want 0x%04X / 0x8100", et, binary.BigEndian.Uint16(tagged[20:22]), rtl837x.RTLTagEtherType)
	}
}

func TestInputPendingSeesSerialAndIngress(t *testing.T) {
	m, _ := newAttachMachine(t, chip.IDRTL8373)
	if m.InputPending() {
		t.Fatal("InputPending with nothing queued")
	}
	m.IngressFrame(4, make([]byte, 60))
	if !m.InputPending() {
		t.Fatal("InputPending missed a queued ingress frame")
	}
	m.StepBatch(1)
	if m.InputPending() {
		t.Fatal("InputPending after the ingress queue drained")
	}
	m.SendSerial([]byte{'x'})
	if !m.InputPending() {
		t.Fatal("InputPending missed queued serial input")
	}
}

func readRTL837xMIB(t *testing.T, a *rtl837x.ASIC, port, id uint32) uint64 {
	t.Helper()
	a.WriteReg(rtl837x.RegStatGet, id<<5|port<<1|1)
	if a.Regs[rtl837x.RegStatGet]&1 != 0 {
		t.Fatal("RegStatGet busy bit did not clear")
	}
	return uint64(a.Regs[rtl837x.RegStatVHigh])<<32 | uint64(a.Regs[rtl837x.RegStatVLow])
}

func TestPortMIBCountsForwardedFrames(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	a := f.ASIC
	m.Attach(4)
	m.Attach(5)
	frame := func(dst [6]byte, n int) []byte {
		f := make([]byte, n)
		copy(f, dst[:])
		f[11] = 1
		return f
	}
	m.IngressFrame(4, frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, 60))
	m.IngressFrame(4, frame([6]byte{0x01, 0x00, 0x5E, 0, 0, 1}, 96))
	m.IngressFrame(4, frame([6]byte{0x02, 0, 0, 0, 0, 9}, 196))
	m.StepBatch(1)

	for _, tc := range []struct {
		name string
		id   uint32
		want uint64
	}{
		{"ifInOctets", rtl837x.MIBIfInOctets, 64 + 100 + 200},
		{"ifInUcastPkts", rtl837x.MIBIfInUcastPkts, 1},
		{"ifInMulticastPkts", rtl837x.MIBIfInMulticastPkts, 1},
		{"ifInBroadcastPkts", rtl837x.MIBIfInBroadcastPkts, 1},
		{"RxGoodCnt", rtl837x.MIBRxGoodCnt, 3},
	} {
		if got := readRTL837xMIB(t, a, 4, tc.id); got != tc.want {
			t.Errorf("port 4 %s = %d, want %d", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		id   uint32
		want uint64
	}{
		{"TxGoodCnt", rtl837x.MIBTxGoodCnt, 3},
		{"ifOutOctets", rtl837x.MIBIfOutOctets, 64 + 100 + 200},
		{"ifOutUcastPkts", rtl837x.MIBIfOutUcastPkts, 1},
		{"ifOutMulticastPkts", rtl837x.MIBIfOutMulticastPkts, 1},
		{"ifOutBroadcastPkts", rtl837x.MIBIfOutBroadcastPkts, 1},
		{"RxErrorCnt/TxErrorCnt", rtl837x.MIBErrorCnt, 0},
	} {
		if got := readRTL837xMIB(t, a, 5, tc.id); got != tc.want {
			t.Errorf("port 5 %s = %d, want %d", tc.name, got, tc.want)
		}
	}

	a.MIB[4][rtl837x.MIBIfInOctets] = 0x1_0000_0005
	if got := readRTL837xMIB(t, a, 4, rtl837x.MIBIfInOctets); got != 0x1_0000_0005 {
		t.Errorf("64-bit counter read back as 0x%X", got)
	}
	a.WriteReg(rtl837x.RegStatPortReset, 0x10|4)
	if got := readRTL837xMIB(t, a, 4, rtl837x.MIBIfInOctets); got != 0 {
		t.Errorf("port 4 ifInOctets after port reset = %d", got)
	}
	if got := readRTL837xMIB(t, a, 5, rtl837x.MIBTxGoodCnt); got != 3 {
		t.Errorf("port 4 reset cleared port 5: TxGoodCnt = %d", got)
	}
	a.WriteReg(rtl837x.RegStatReset, 1)
	if got := readRTL837xMIB(t, a, 5, rtl837x.MIBTxGoodCnt); got != 0 {
		t.Errorf("port 5 TxGoodCnt after global reset = %d", got)
	}
}

func TestPortMIBSkipsFramesIngressRejects(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	a := f.ASIC
	m.Attach(4)
	m.Attach(5)
	frm := make([]byte, 60)
	frm[0], frm[11] = 0x02, 1

	m.IngressFrame(4, frm[:13])
	m.IngressFrame(rtl837x.CPUPort, frm)
	a.WriteSMI(1<<5, 31, 0xA610, 0x2858)
	for range soc.MaxPortQueueDepth + 2 {
		m.IngressFrame(5, frm)
	}
	m.StepBatch(1)

	for _, tc := range []struct {
		name     string
		port, id uint32
	}{
		{"runt frame RxGoodCnt", 4, rtl837x.MIBRxGoodCnt},
		{"runt frame ifInOctets", 4, rtl837x.MIBIfInOctets},
		{"CPU port RxGoodCnt", rtl837x.CPUPort, rtl837x.MIBRxGoodCnt},
		{"admin-disabled port RxGoodCnt", 5, rtl837x.MIBRxGoodCnt},
		{"admin-disabled port etherStatsDropEvents", 5, rtl837x.MIBDropEvents},
	} {
		if got := readRTL837xMIB(t, a, tc.port, tc.id); got != 0 {
			t.Errorf("%s = %d, want 0", tc.name, got)
		}
	}
}

func TestStatTriggerBitsSelfClear(t *testing.T) {
	a := rtl837x.NewASIC(0)
	a.MIB[4][rtl837x.MIBRxGoodCnt] = 7
	a.Regs[rtl837x.RegStatVLow] = 0xDEAD

	a.WriteReg(rtl837x.RegStatGet, rtl837x.MIBRxGoodCnt<<5|4<<1)
	if a.Regs[rtl837x.RegStatVLow] != 0xDEAD {
		t.Fatalf("RegStatGet without bit 0 ran a read: RegStatVLow = 0x%X", a.Regs[rtl837x.RegStatVLow])
	}
	if got := readRTL837xMIB(t, a, 4, rtl837x.MIBRxGoodCnt); got != 7 {
		t.Fatalf("RxGoodCnt = %d, want 7", got)
	}

	a.WriteReg(rtl837x.RegStatPortReset, 0x10|4)
	if got := a.Regs[rtl837x.RegStatPortReset]; got != 4 {
		t.Errorf("RegStatPortReset = 0x%X after reset, want 0x4 (RST_PORT_FLAG cleared)", got)
	}
	a.WriteReg(rtl837x.RegStatReset, 1)
	if got := a.Regs[rtl837x.RegStatReset]; got != 0 {
		t.Errorf("RegStatReset = 0x%X after reset, want 0", got)
	}
}

func TestPortMIBCountsQueueDrops(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	a := f.ASIC
	m.Attach(5)
	frm := make([]byte, 60)
	frm[0], frm[11] = 0x02, 1
	for range soc.MaxPortQueueDepth + 2 {
		m.IngressFrame(4, frm)
	}
	if got := readRTL837xMIB(t, a, 4, rtl837x.MIBDropEvents); got != 2 {
		t.Errorf("port 4 etherStatsDropEvents = %d, want 2", got)
	}
	for range soc.MaxPortQueueDepth + 3 {
		m.routeEgressLocked([]soc.Egress{{Port: 5, SrcPort: 4, Frame: frm}})
	}
	if got := readRTL837xMIB(t, a, 5, rtl837x.MIBOutDiscards); got != 3<<32 {
		t.Errorf("port 5 ifOutDiscards pair = 0x%X, want 3 in the high word", got)
	}
}
