package rtl837x

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

const (
	chip8373 = 0x83730000
	chip8372 = 0x83720000
)

var (
	macA  = [6]byte{0x02, 0, 0, 0, 0, 0x0A}
	macB  = [6]byte{0x02, 0, 0, 0, 0, 0x0B}
	macC  = [6]byte{0x02, 0, 0, 0, 0, 0x0C}
	macD  = [6]byte{0x02, 0, 0, 0, 0, 0x0D}
	macSw = [6]byte{0x02, 0, 0, 0, 0, 0x99} // the switch's own MAC, on CPU TX
	bcast = [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
)

func rma(xx byte) [6]byte { return [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, xx} }

// programVendorRegs sets a's forwarding registers the way vendor firmware leaves them after boot [PROBE].
func programVendorRegs(a *ASIC) {
	chipID := a.Regs[RegModelNameInfo]
	ports := ChipPortMask(chipID)
	front := ports &^ cpuMask
	a.VLANTable[1] = 0x0207FFFF
	if chipID>>16 == 0x8372 {
		a.VLANTable[1] = 0x0207E3F8
	}
	a.Regs[RegVLANCtrl] = 1 << 2
	a.Regs[RegVLANPortIgrFltr] = uint32(ports)
	for p := range uint16(5) {
		a.Regs[RegVLANPortPVID+4*p] = 0x001001
	}
	for p := range uint16(CPUPort) {
		if front>>p&1 != 0 {
			a.Regs[RegPortIsolation+4*p] = uint32(ports) // port 9's mask is never written
			a.Regs[RegMSTPState] |= 3 << (2 * p)
			a.Regs[RegL2PortLearnLimit+4*p] = 0x1040
		}
	}
	for _, r := range []uint16{RegL2UnknUCFloodMsk, RegL2UnknMCFloodMsk, RegIPv4UnknMCFloodMsk, RegL2BCFloodMsk} {
		a.Regs[r] = uint32(front) // IPv6 (0x536C) is never written
	}
	a.Regs[RegL2PortLimitAct] = 1
	a.Regs[RegACLActCtrl+4*aclRuleLACP] = 0x24
	a.Regs[RegExtCPUCtrl] = CPUPort
	a.Regs[RegNICRXCtrl] |= NICRXCtrlEnBit
	a.Regs[RegNICTXCtrl] |= NICTXCtrlEnBit
	a.Regs[RegCPUTagCtrl] = CPUTagIntEnBit
	a.Regs[RegCPUTagAwareCtrl] = uint32(cpuMask)
	a.Regs[RegVLANPortEgrTag] = 0
}

// newVendorSwitch programs the forwarding registers as vendor firmware leaves them after boot [PROBE]
// and attaches all valid front ports with clean RegIntrLinkSts so forwarding tests start on live links.
func newVendorSwitch(t *testing.T, chipID uint32) (*Switch, *ASIC) {
	t.Helper()
	a := NewASIC(chipID)
	programVendorRegs(a)
	for p := range uint8(CPUPort) {
		if ChipPortMask(chipID)>>p&1 != 0 {
			a.SetPortAttached(p, true)
		}
	}
	a.Regs[RegIntrLinkSts] = 0
	return NewSwitch(a), a
}

// eth builds a frame padded to 60 bytes; tci < 0 means untagged, otherwise an 802.1Q tag with that TCI.
func eth(dst, src [6]byte, tci int, etype uint16, payload ...byte) []byte {
	b := make([]byte, 0, 64)
	b = append(b, dst[:]...)
	b = append(b, src[:]...)
	if tci >= 0 {
		b = binary.BigEndian.AppendUint16(b, 0x8100)
		b = binary.BigEndian.AppendUint16(b, uint16(tci))
	}
	b = binary.BigEndian.AppendUint16(b, etype)
	b = append(b, payload...)
	for len(b) < 60 {
		b = append(b, 0)
	}
	return b
}

// untag strips the 802.1Q tag eth added, keeping the 60-byte padded length.
func untag(b []byte) []byte {
	out := append(bytes.Clone(b[:12]), b[16:]...)
	for len(out) < 60 {
		out = append(out, 0)
	}
	return out
}

// withTag inserts an 802.1Q tag into an untagged frame, keeping its padding.
func withTag(b []byte, tci uint16) []byte {
	out := append(bytes.Clone(b[:12]), 0x81, 0x00, byte(tci>>8), byte(tci))
	return append(out, b[12:]...)
}

func egressMask(out []soc.Egress) uint16 {
	var m uint16
	for _, e := range out {
		m |= 1 << e.Port
	}
	return m
}

func egressTo(t *testing.T, out []soc.Egress, port uint8) soc.Egress {
	t.Helper()
	for _, e := range out {
		if e.Port == port {
			return e
		}
	}
	t.Fatalf("no egress on port %d in %v", port, out)
	return soc.Egress{}
}

func tagOf(b []byte) int {
	if binary.BigEndian.Uint16(b[12:14]) != 0x8100 {
		return -1
	}
	return int(binary.BigEndian.Uint16(b[14:16]))
}

func lookup(a *ASIC, mac [6]byte, vid uint16) (int, uint8) {
	k := EncodeL2Unicast(mac, vid, 0, false, 0)
	i := a.findL2(k[0], k[1])
	if i < 0 {
		return -1, 0
	}
	return i, l2EntryPort(a.L2Table[i])
}

// checkL2Counters recomputes highestL2Idx and the learn counters from L2Table and compares them.
func checkL2Counters(t *testing.T, a *ASIC) {
	t.Helper()
	var total uint32
	var per [16]uint32
	highest := 0
	for i := range a.L2Table {
		rec := a.L2Table[i]
		if !l2RecValid(rec) {
			if rec != ([3]uint32{}) {
				t.Errorf("L2Table[%d] holds invalid record %08X", i, rec)
			}
			continue
		}
		highest = i
		if p, ok := l2LearnPort(rec); ok {
			total++
			per[p]++
		}
	}
	if a.highestL2Idx != highest {
		t.Errorf("highestL2Idx = %d, want %d", a.highestL2Idx, highest)
	}
	if got := a.Regs[RegL2LearnCnt]; got != total {
		t.Errorf("RegL2LearnCnt = %d, want %d", got, total)
	}
	for p := range uint16(CPUPort + 1) {
		if got := a.Regs[RegL2PortLearnCnt+4*p]; got != per[p] {
			t.Errorf("port %d learn count = %d, want %d", p, got, per[p])
		}
	}
}

// wantLearnCounts checks the counters against the table and against explicit per-port values.
func wantLearnCounts(t *testing.T, a *ASIC, want map[uint16]uint32) {
	t.Helper()
	checkL2Counters(t, a)
	var total uint32
	for p := range uint16(CPUPort + 1) {
		total += want[p]
		if got := a.Regs[RegL2PortLearnCnt+4*p]; got != want[p] {
			t.Errorf("0x%04X = %d, want %d", RegL2PortLearnCnt+4*p, got, want[p])
		}
	}
	if got := a.Regs[RegL2LearnCnt]; got != total {
		t.Errorf("RegL2LearnCnt = %d, want %d", got, total)
	}
}

func TestSwitchClassifyAndIngressFilter(t *testing.T) {
	cases := []struct {
		name    string
		port    uint8
		tci     int
		setup   func(a *ASIC)
		want    uint16
		wantCPU int // TCI on the CPU copy
	}{
		{"untagged takes the PVID", 1, -1, nil, 0x204, 5},
		{"priority tag takes the PVID and keeps PCP", 1, 0xA000, nil, 0x204, 0xA005},
		{"tagged keeps its VID", 1, 0xA001, nil, 0x3FD, 0xA001},
		{"tagged-only drops untagged", 1, -1, aft(1, 1), 0, 0},
		{"tagged-only drops priority tag", 1, 0xA000, aft(1, 1), 0, 0},
		{"tagged-only accepts tagged", 1, 0xA001, aft(1, 1), 0x3FD, 0xA001},
		{"untagged-only drops tagged", 1, 0xA001, aft(1, 2), 0, 0},
		{"untagged-only accepts priority tag", 1, 0xA000, aft(1, 2), 0x204, 0xA005},
		{"filter drops VID without entry", 1, 0x0007, nil, 0, 0},
		{"filter drops non-member", 3, 0x0005, nil, 0, 0},
		{"port filter off forwards non-member", 3, 0x0005, func(a *ASIC) { a.Regs[RegVLANPortIgrFltr] &^= 1 << 3 }, 0x206, 5},
		{"global filter off forwards non-member", 3, 0x0005, func(a *ASIC) { a.Regs[RegVLANCtrl] = 0 }, 0x206, 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sw, a := newVendorSwitch(t, chip8373)
			a.VLANTable[5] = 1<<25 | 1<<(10+1) | 1<<1 | 1<<2 | 1<<9 // ports 1 (untagged), 2, CPU
			a.Regs[RegVLANPortPVID] = 0x005001                      // port 1 PVID 5
			if tc.setup != nil {
				tc.setup(a)
			}
			out := sw.Ingress(tc.port, eth(bcast, macA, tc.tci, 0x0806))
			if got := egressMask(out); got != tc.want {
				t.Fatalf("egress = 0x%03X, want 0x%03X", got, tc.want)
			}
			if tc.want != 0 {
				if got := tagOf(egressTo(t, out, CPUPort).Frame); got != tc.wantCPU {
					t.Fatalf("CPU copy TCI = 0x%04X, want 0x%04X", got, tc.wantCPU)
				}
			}
		})
	}
}

func aft(port uint8, mode uint32) func(a *ASIC) {
	return func(a *ASIC) { a.Regs[RegVLANPortAFT] = mode << (2 * port) }
}

func TestSwitchLearnStationMoveAndUnicast(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)

	if got := egressMask(sw.Ingress(1, eth(bcast, macA, -1, 0x0806))); got != 0x3FD {
		t.Fatalf("broadcast egress = 0x%03X, want 0x3FD", got)
	}
	if _, p := lookup(a, macA, 1); p != 1 {
		t.Fatalf("A learned on port %d, want 1", p)
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 1})

	in := eth(macA, macB, -1, 0x0800)
	out := sw.Ingress(2, in)
	if got := egressMask(out); got != 0x002 || !bytes.Equal(out[0].Frame, in) {
		t.Fatalf("known unicast egress = 0x%03X %X, want port 1 unchanged", got, out)
	}
	if got := egressMask(sw.Ingress(2, eth(macC, macB, -1, 0x0800))); got != 0x3FB {
		t.Fatalf("unknown unicast egress = 0x%03X, want 0x3FB", got)
	}

	// A moves from port 1 to port 3.
	if got := egressMask(sw.Ingress(3, eth(macB, macA, -1, 0x0800))); got != 0x004 {
		t.Fatalf("unicast to B = 0x%03X, want port 2", got)
	}
	if _, p := lookup(a, macA, 1); p != 3 {
		t.Fatalf("A on port %d after move, want 3", p)
	}
	wantLearnCounts(t, a, map[uint16]uint32{2: 1, 3: 1})
	if got := egressMask(sw.Ingress(2, eth(macA, macB, -1, 0x0800))); got != 0x008 {
		t.Fatalf("unicast to moved A = 0x%03X, want port 3", got)
	}
	if out := sw.Ingress(3, eth(macA, macC, -1, 0x0800)); out != nil {
		t.Fatalf("frame to A sent back out its ingress port: %v", out)
	}

	// Static entries are never overwritten, nor counted.
	staticD := EncodeL2Unicast(macD, 1, 5, true, 7)
	idx := a.freeL2SlotFor(staticD[0], staticD[1])
	a.putL2(idx, staticD)
	sw.Ingress(6, eth(bcast, macD, -1, 0x0806))
	if a.L2Table[idx] != staticD {
		t.Fatalf("static entry rewritten: %08X", a.L2Table[idx])
	}
	if got := egressMask(sw.Ingress(2, eth(macD, macB, -1, 0x0800))); got != 0x020 {
		t.Fatalf("unicast to static D = 0x%03X, want port 5", got)
	}
	wantLearnCounts(t, a, map[uint16]uint32{2: 1, 3: 2})
}

func TestSwitchNeverLearnsOwnMAC(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	sw.MAC = macSw

	// A CPU-sourced frame looping back onto a front port must not learn sw.MAC on that port,
	// otherwise unicast frames addressed to the switch CPU would be forwarded back out the front port.
	sw.Ingress(1, eth(bcast, macSw, -1, 0x0806))
	if idx, p := lookup(a, macSw, 1); idx >= 0 {
		t.Fatalf("sw.MAC learned on port %d at slot %d", p, idx)
	}
	if got := egressMask(sw.Ingress(0, eth(macSw, macA, -1, 0x0800))); got&cpuMask == 0 {
		t.Fatalf("unicast to sw.MAC egress = 0x%03X, missing CPU port", got)
	}
}

func TestStandaloneSwitchResetPreservesMACAndClearsRuntimeOverride(t *testing.T) {
	sw, _ := newVendorSwitch(t, chip8373)
	sw.MAC = macSw

	sw.Reset()
	if sw.MAC != macSw || sw.SwitchMAC() != macSw {
		t.Fatalf("standalone Reset altered configured MAC: field=%x active=%x want=%x", sw.MAC, sw.SwitchMAC(), macSw)
	}

	sw.SetSwitchMAC(macD)
	if sw.SwitchMAC() != macD || sw.MAC != macSw {
		t.Fatalf("SetSwitchMAC unexpected state: field=%x active=%x want field=%x active=%x", sw.MAC, sw.SwitchMAC(), macSw, macD)
	}

	sw.Reset()
	if sw.SwitchMAC() != macSw || sw.MAC != macSw {
		t.Fatalf("Reset did not clear runtime MAC override: field=%x active=%x want=%x", sw.MAC, sw.SwitchMAC(), macSw)
	}
}

func TestSwitchFloodTypeMasks(t *testing.T) {
	regs := []uint16{RegL2UnknUCFloodMsk, RegL2UnknMCFloodMsk, RegIPv4UnknMCFloodMsk, RegIPv6UnknMCFloodMsk, RegL2BCFloodMsk}
	cases := []struct {
		name  string
		reg   uint16
		dst   [6]byte
		etype uint16
	}{
		{"unknown unicast", RegL2UnknUCFloodMsk, macC, 0x0800},
		{"L2 multicast", RegL2UnknMCFloodMsk, [6]byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55}, 0x88B5},
		{"IPv4 multicast", RegIPv4UnknMCFloodMsk, [6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0xFB}, 0x0800},
		{"IPv6 multicast", RegIPv6UnknMCFloodMsk, [6]byte{0x33, 0x33, 0x00, 0x00, 0x00, 0xFB}, 0x86DD},
		{"broadcast", RegL2BCFloodMsk, bcast, 0x0806},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sw, a := newVendorSwitch(t, chip8373)
			for _, r := range regs {
				a.Regs[r] = 1 << 5
			}
			a.Regs[tc.reg] = 1<<2 | 1<<3
			if got := egressMask(sw.Ingress(1, eth(tc.dst, macA, -1, tc.etype))); got != 0x20C {
				t.Fatalf("egress = 0x%03X, want 0x20C", got)
			}
			a.Regs[tc.reg] = 0
			if got := egressMask(sw.Ingress(1, eth(tc.dst, macA, -1, tc.etype))); got != cpuMask {
				t.Fatalf("egress with empty mask = 0x%03X, want CPU only", got)
			}
		})
	}
}

// Vendor flood masks exclude the CPU, yet VLAN membership must still deliver floods to it.
func TestSwitchFloodReachesCPUDespiteVendorMasks(t *testing.T) {
	for _, tc := range []struct {
		chip     uint32
		port     uint8
		bcMask   uint32
		wantMask uint16
	}{
		{chip8373, 0, 0x1FF, 0x3FE},
		{chip8372, 3, 0x1F8, 0x3F0},
	} {
		sw, a := newVendorSwitch(t, tc.chip)
		if a.Regs[RegL2BCFloodMsk] != tc.bcMask || a.Regs[RegL2UnknUCFloodMsk]&uint32(cpuMask) != 0 {
			t.Fatalf("chip %08X: flood masks not vendor values", tc.chip)
		}
		out := sw.Ingress(tc.port, eth(bcast, macA, -1, 0x0806))
		if got := egressMask(out); got != tc.wantMask {
			t.Fatalf("chip %08X: broadcast egress = 0x%03X, want 0x%03X", tc.chip, got, tc.wantMask)
		}
		if got := tagOf(egressTo(t, out, CPUPort).Frame); got != 1 {
			t.Fatalf("chip %08X: CPU copy TCI = %d, want VID 1", tc.chip, got)
		}
		if got := egressMask(sw.Ingress(tc.port, eth(macSw, macA, -1, 0x0800))); got != tc.wantMask {
			t.Fatalf("chip %08X: unknown unicast egress = 0x%03X, want 0x%03X", tc.chip, got, tc.wantMask)
		}
	}
}

func TestSwitchRTL8372SkipsUnusedPorts(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8372)
	a.VLANTable[1] = 0x0207FFFF
	for _, r := range []uint16{RegL2BCFloodMsk, RegPortIsolation + 4*3} {
		a.Regs[r] = 0x3FF
	}
	a.Regs[RegMSTPState] = 0x3FFFF
	if got := egressMask(sw.Ingress(3, eth(bcast, macA, -1, 0x0806))); got != 0x3F0 {
		t.Fatalf("egress = 0x%03X, want 0x3F0 (ports 0-2 never used)", got)
	}
	if out := sw.Ingress(0, eth(bcast, macB, -1, 0x0806)); out != nil {
		t.Fatalf("ingress on unused port 0 forwarded: %v", out)
	}
	if got := egressMask(sw.CPUTX(eth(bcast, macSw, -1, 0x0806), soc.CPUTag{PortMask: 0x3FF}, true)); got != 0x1F8 {
		t.Fatalf("ALLOW=0 to every port = 0x%03X, want 0x1F8", got)
	}
}

func TestSwitchIsolation(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegPortIsolation+4*1] = 1<<2 | uint32(cpuMask)
	if got := egressMask(sw.Ingress(1, eth(bcast, macA, -1, 0x0806))); got != 0x204 {
		t.Fatalf("broadcast from isolated port = 0x%03X, want 0x204", got)
	}
	sw.Ingress(3, eth(bcast, macC, -1, 0x0806))
	if out := sw.Ingress(1, eth(macC, macA, -1, 0x0800)); out != nil {
		t.Fatalf("unicast to an isolated destination wasn't dropped: %v", out)
	}
	if got := egressMask(sw.Ingress(2, eth(macC, macB, -1, 0x0800))); got != 0x008 {
		t.Fatalf("unicast from port 2 = 0x%03X, want port 3", got)
	}
}

func TestSwitchSTP(t *testing.T) {
	bpdu := eth(rma(0x00), macA, -1, 0x0026, 0x42, 0x42, 0x03)
	for _, st := range []uint32{0, 1} { // disabled, blocking
		sw, a := newVendorSwitch(t, chip8373)
		a.Regs[RegMSTPState] = a.Regs[RegMSTPState]&^(3<<2) | st<<2
		for _, in := range [][]byte{bpdu, eth(rma(0x00), macA, 0x0001, 0x0026, 0x42, 0x42, 0x03)} {
			out := sw.Ingress(1, in)
			if len(out) != 1 || out[0].Port != CPUPort || out[0].SrcPort != 1 || !bytes.Equal(out[0].Frame, in) {
				t.Fatalf("state %d: BPDU egress = %v, want trapped to the CPU unchanged", st, out)
			}
		}
		for _, in := range [][]byte{eth(rma(0x02), macA, -1, 0x8809, 0x01), eth(bcast, macA, -1, 0x0806)} {
			if out := sw.Ingress(1, in); out != nil {
				t.Fatalf("state %d: frame passed a non-forwarding port: %v", st, out)
			}
		}
		if i, _ := lookup(a, macA, 1); i >= 0 {
			t.Fatalf("state %d: blocked port learned", st)
		}
		if got := egressMask(sw.Ingress(2, eth(bcast, macB, -1, 0x0806))); got != 0x3F9 {
			t.Fatalf("state %d: flood = 0x%03X, want 0x3F9 (no blocked port)", st, got)
		}
		staticD := EncodeL2Unicast(macD, 1, 1, true, 7)
		a.putL2(a.freeL2SlotFor(staticD[0], staticD[1]), staticD)
		if out := sw.Ingress(2, eth(macD, macB, -1, 0x0800)); out != nil {
			t.Fatalf("state %d: unicast egressed a blocked port: %v", st, out)
		}
	}

	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegMSTPState] = a.Regs[RegMSTPState]&^(3<<6) | uint32(fabric.STPLearning)<<6
	if out := sw.Ingress(3, eth(bcast, macB, -1, 0x0806)); out != nil {
		t.Fatalf("learning port forwarded: %v", out)
	}
	if _, p := lookup(a, macB, 1); p != 3 {
		t.Fatalf("learning port didn't learn B (port %d)", p)
	}
	wantLearnCounts(t, a, map[uint16]uint32{3: 1})
	if out := sw.Ingress(3, bpdu); egressMask(out) != cpuMask {
		t.Fatalf("BPDU on learning port = %v, want CPU", out)
	}
	if out := sw.Ingress(2, eth(macB, macA, -1, 0x0800)); out != nil {
		t.Fatalf("unicast egressed a learning port: %v", out)
	}
}

func TestSwitchRMA(t *testing.T) {
	cases := []struct {
		name  string
		regs  map[uint16]uint32
		dst   [6]byte
		etype uint16
		tci   int
		want  uint16
		trap  bool
	}{
		{"BPDU trapped in STP mode", map[uint16]uint32{RegRMACtrl00: 0x1F, RegRMACfg: 7}, rma(0x00), 0x0026, -1, cpuMask, true},
		{"trapped BPDU keeps its tag", map[uint16]uint32{RegRMACtrl00: 0x1F}, rma(0x00), 0x0026, 0x0001, cpuMask, true},
		{"BPDU floods with RMA0 forward", nil, rma(0x00), 0x0026, -1, 0x3FD, false},
		{"0E dropped", map[uint16]uint32{RegRMACtrl00 + 4*7: 0x20}, rma(0x0E), 0x88CC, -1, 0, false},
		{"03 forwarded excluding CPU", map[uint16]uint32{RegRMACtrl00 + 4*3: 0x30}, rma(0x03), 0x888E, -1, 0x1FD, false},
		{"05 shares RMA_OP_CTRL_04", map[uint16]uint32{RegRMACtrl00 + 4*4: 0x10}, rma(0x05), 0x0026, -1, cpuMask, true},
		{"LLDP_EN uses the LLDP register", map[uint16]uint32{RegRMACtrl00 + 4*7: 0x20, RegRMACfg: 8, RegRMACtrlLLDP: 0x10}, rma(0x0E), 0x88CC, -1, cpuMask, true},
		{"LACP trapped by ACL rule 58 over RMA2", map[uint16]uint32{RegRMACtrl00 + 4*2: 0x20}, rma(0x02), 0x8809, -1, cpuMask, true},
		{"LACP follows RMA2 without rule 58", map[uint16]uint32{RegACLActCtrl + 4*aclRuleLACP: 0, RegRMACtrl00 + 4*2: 0x20}, rma(0x02), 0x8809, -1, 0, false},
		{"LACP floods without rule 58 or RMA2", map[uint16]uint32{RegACLActCtrl + 4*aclRuleLACP: 0}, rma(0x02), 0x8809, -1, 0x3FD, false},
		{"CDP trapped", map[uint16]uint32{RegRMACtrlCDP: 0x10}, [6]byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCC}, 0x0026, -1, cpuMask, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sw, a := newVendorSwitch(t, chip8373)
			for r, v := range tc.regs {
				a.Regs[r] = v
			}
			in := eth(tc.dst, macA, tc.tci, tc.etype, 0x01)
			out := sw.Ingress(1, in)
			if got := egressMask(out); got != tc.want {
				t.Fatalf("egress = 0x%03X, want 0x%03X", got, tc.want)
			}
			if tc.want&cpuMask == 0 {
				return
			}
			cpu := egressTo(t, out, CPUPort).Frame
			if tc.trap && !bytes.Equal(cpu, in) {
				t.Fatalf("trapped frame changed: %X, want %X", cpu, in)
			}
			if !tc.trap && tagOf(cpu) != 1 {
				t.Fatalf("flooded CPU copy TCI = %d, want VID 1", tagOf(cpu))
			}
		})
	}
}

func TestSwitchCPUTXAllow0(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegMSTPState] = a.Regs[RegMSTPState]&^(3<<2) | 1<<2 // port 1 blocking
	for p := range uint16(CPUPort + 1) {
		a.Regs[RegPortIsolation+4*p] &^= 1 << 2 // port 2 isolated from every port
	}
	a.VLANTable[1] &^= 1 << 4 // port 4 not a member
	lacp := eth(rma(0x02), macSw, -1, 0x8809, 0x01)
	for _, tc := range []struct {
		name string
		mask uint16
		want uint16
	}{
		{"blocked port", 1 << 1, 1 << 1},
		{"isolated port", 1 << 2, 1 << 2},
		{"non-member port", 1 << 4, 1 << 4},
		{"mask 0 drops", 0, 0},
		{"CPU bit ignored", cpuMask | 1<<3, 1 << 3},
	} {
		out := sw.CPUTX(lacp, soc.CPUTag{Flags: 0x0020, PortMask: tc.mask}, true)
		if got := egressMask(out); got != tc.want {
			t.Fatalf("%s: egress = 0x%03X, want 0x%03X", tc.name, got, tc.want)
		}
		for _, e := range out {
			if !bytes.Equal(e.Frame, lacp) {
				t.Fatalf("%s: frame changed on port %d", tc.name, e.Port)
			}
		}
	}
	// Switched CPU TX honours STP and VLAN membership, but not port 9's (unprogrammed) isolation mask.
	if got := egressMask(sw.CPUTX(eth(bcast, macSw, -1, 0x0806), soc.CPUTag{}, false)); got != 0x1ED {
		t.Fatalf("untagged CPU broadcast = 0x%03X, want 0x1ED", got)
	}
	wantLearnCounts(t, a, nil)
}

func TestSwitchCPUTXAllow1(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegL2PortLearnLimit+4*CPUPort] = 0x1040 // only the CPU-port rule may stop learning
	sw.Ingress(2, eth(bcast, macA, -1, 0x0806))
	in := eth(macA, macSw, -1, 0x0800)
	if got := egressMask(sw.CPUTX(in, soc.CPUTag{Allow: true, PortMask: 1<<2 | 1<<3}, true)); got != 1<<2 {
		t.Fatalf("lookup within pmask = 0x%03X, want port 2", got)
	}
	if out := sw.CPUTX(in, soc.CPUTag{Allow: true, PortMask: 1 << 3}, true); out != nil {
		t.Fatalf("known unicast outside pmask wasn't dropped: %v", out)
	}
	a.Regs[RegMSTPState] = a.Regs[RegMSTPState]&^(3<<2) | 1<<2 // port 1 blocking
	if got := egressMask(sw.CPUTX(eth(bcast, macSw, -1, 0x0806), soc.CPUTag{Allow: true, PortMask: 0x20F}, true)); got != 0x00D {
		t.Fatalf("flood within pmask = 0x%03X, want 0x00D", got)
	}
	if i, _ := lookup(a, macSw, 1); i >= 0 {
		t.Fatalf("CPU TX learned its source")
	}
	wantLearnCounts(t, a, map[uint16]uint32{2: 1})
}

func TestSwitchUntaggedCPUTXLookupWithoutLearning(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegL2PortLearnLimit+4*CPUPort] = 0x1040 // only the CPU-port rule may stop learning
	sw.Ingress(2, eth(bcast, macA, -1, 0x0806))
	in := eth(macA, macSw, -1, 0x0800)
	out := sw.CPUTX(in, soc.CPUTag{}, false)
	if got := egressMask(out); got != 1<<2 || !bytes.Equal(out[0].Frame, in) {
		t.Fatalf("untagged CPU TX = %v, want port 2 unchanged", out)
	}
	// uIP tags its replies with the request's VID; the egress port is an untagged member.
	out = sw.CPUTX(eth(macA, macSw, 0x0001, 0x0800), soc.CPUTag{}, false)
	if got := egressMask(out); got != 1<<2 || !bytes.Equal(out[0].Frame, in) {
		t.Fatalf("VID 1 CPU TX = %v, want port 2 untagged", out)
	}
	// Boot-time ARP carries VID 0 and classifies to the CPU PVID.
	out = sw.CPUTX(eth(bcast, macSw, 0x0000, 0x0806), soc.CPUTag{}, false)
	if got := egressMask(out); got != 0x1FF {
		t.Fatalf("VID 0 broadcast = 0x%03X, want 0x1FF", got)
	}
	for _, e := range out {
		if tagOf(e.Frame) != -1 {
			t.Fatalf("port %d got a tagged frame", e.Port)
		}
	}
	for i := range a.L2Table {
		if a.isL2EntryValid(i) && (a.L2Table[i][0] == 0x00000099 || l2EntryPort(a.L2Table[i]) == CPUPort) {
			t.Fatalf("CPU TX created L2Table[%d] = %08X", i, a.L2Table[i])
		}
	}
	wantLearnCounts(t, a, map[uint16]uint32{2: 1})
}

func TestSwitchEgressTagging(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.VLANTable[5] = 1<<25 | 1<<(10+1) | 1<<1 | 1<<2 | 1<<9 // port 1 untagged, port 2 and CPU tagged
	a.Regs[RegVLANPortPVID] = 0x005001

	in := eth(bcast, macA, -1, 0x0800, 0xAB)
	out := sw.Ingress(1, in)
	for _, q := range []uint8{2, CPUPort} {
		if got, want := egressTo(t, out, q).Frame, withTag(in, 0x0005); !bytes.Equal(got, want) {
			t.Fatalf("untagged in, port %d out: %X, want %X", q, got, want)
		}
	}
	in = eth(bcast, macB, 0xA005, 0x0800, 0xAB)
	out = sw.Ingress(2, in)
	if got, want := egressTo(t, out, 1).Frame, untag(in); !bytes.Equal(got, want) {
		t.Fatalf("tagged in, untagged port out: %X, want %X", got, want)
	}
	if got := egressTo(t, out, CPUPort).Frame; !bytes.Equal(got, in) {
		t.Fatalf("tagged in, CPU out: %X, want %X", got, in)
	}

	// CPU TX KEEP sends the frame exactly as given, even to an untagged member.
	tagged := eth(bcast, macSw, 0x0001, 0x0806)
	if got := sw.CPUTX(tagged, soc.CPUTag{Flags: soc.CPUTagKeep | 0x0020, PortMask: 1 << 3}, true); !bytes.Equal(got[0].Frame, tagged) {
		t.Fatalf("KEEP egress = %X, want %X", got[0].Frame, tagged)
	}
	if got := sw.CPUTX(tagged, soc.CPUTag{Flags: 0x0020, PortMask: 1 << 3}, true); !bytes.Equal(got[0].Frame, untag(tagged)) {
		t.Fatalf("no-KEEP egress = %X, want untagged", got[0].Frame)
	}
}

func TestSwitchAging(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegL2AgeCtrl] = 3
	a.Regs[RegL2PortAgeCtrl] = 1 << 2 // DIS_AGE on port 2
	sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
	sw.Ingress(2, eth(bcast, macB, -1, 0x0806))
	static := EncodeL2Unicast(macD, 1, 3, true, 0)
	sIdx := a.freeL2SlotFor(static[0], static[1])
	a.putL2(sIdx, static)
	age := func(mac [6]byte) uint32 {
		i, _ := lookup(a, mac, 1)
		if i < 0 {
			return 0
		}
		return (a.L2Table[i][2] >> 2) & 7
	}

	for range 18 {
		sw.AgeTick()
	}
	if age(macA) != 1 || age(macB) != 7 {
		t.Fatalf("after 18 ticks: ages A=%d B=%d, want 1 and 7", age(macA), age(macB))
	}
	sw.Ingress(1, eth(bcast, macA, -1, 0x0806)) // refresh
	if age(macA) != 7 {
		t.Fatalf("refresh left A at age %d", age(macA))
	}
	for range 20 {
		sw.AgeTick()
	}
	if age(macA) != 1 {
		t.Fatalf("after 20 more ticks: A age %d, want 1", age(macA))
	}
	sw.AgeTick()
	if i, _ := lookup(a, macA, 1); i >= 0 {
		t.Fatalf("A not aged out")
	}
	wantLearnCounts(t, a, map[uint16]uint32{2: 1})
	if got := egressMask(sw.Ingress(2, eth(macA, macB, -1, 0x0800))); got != 0x3FB {
		t.Fatalf("unicast to aged-out A = 0x%03X, want flood 0x3FB", got)
	}
	for range 300 {
		sw.AgeTick()
	}
	if a.L2Table[sIdx] != static || age(macB) != 7 {
		t.Fatalf("static entry or DIS_AGE port aged: %08X, B age %d", a.L2Table[sIdx], age(macB))
	}

	a.Regs[RegL2AgeCtrl] = 0
	sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
	for range 100 {
		sw.AgeTick()
	}
	if age(macA) != 7 {
		t.Fatalf("AGE_UNIT 0 aged A to %d", age(macA))
	}
}

func TestSwitchL2Counters(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for _, l := range []struct {
		port uint8
		mac  [6]byte
	}{{1, macA}, {1, macB}, {2, macC}} {
		sw.Ingress(l.port, eth(bcast, l.mac, -1, 0x0806))
	}
	cIdx, _ := lookup(a, macC, 1)
	if a.highestL2Idx != cIdx {
		t.Fatalf("highestL2Idx = %d, want %d", a.highestL2Idx, cIdx)
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 2, 2: 1})

	sw.Ingress(3, eth(bcast, macA, -1, 0x0806)) // move
	wantLearnCounts(t, a, map[uint16]uint32{1: 1, 2: 1, 3: 1})

	// Age A out alone: B and C are refreshed before every pass.
	a.Regs[RegL2AgeCtrl] = 1
	for range 7 {
		sw.Ingress(1, eth(bcast, macB, -1, 0x0806))
		sw.Ingress(2, eth(bcast, macC, -1, 0x0806))
		sw.AgeTick()
	}
	if i, _ := lookup(a, macA, 1); i >= 0 {
		t.Fatalf("A not aged out")
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 1, 2: 1})
	a.Regs[RegL2AgeCtrl] = 0

	// Firmware table writes count too; static ones don't.
	writeL2(t, a, 0, EncodeL2Unicast(macD, 1, 2, false, 7))
	sIdx := writeL2(t, a, 0, EncodeL2Unicast(macSw, 1, 2, true, 7))
	wantLearnCounts(t, a, map[uint16]uint32{1: 1, 2: 2})
	if a.highestL2Idx < int(sIdx) {
		t.Fatalf("highestL2Idx = %d below written entry %d", a.highestL2Idx, sIdx)
	}

	// Flush port 2: dynamic only, then static too (FLUSH_TYPE).
	a.WriteReg(RegL2FlushCtrl, 0x10000|1<<2)
	if a.Regs[RegL2FlushCtrl]&0x10000 != 0 || !a.isL2EntryValid(int(sIdx)) {
		t.Fatalf("dynamic flush: FLUSH_ACT stuck or static entry removed")
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 1})
	a.Regs[RegL2FlushMode] = 1 << 2
	a.WriteReg(RegL2FlushCtrl, 0x10000|1<<2)
	if a.isL2EntryValid(int(sIdx)) {
		t.Fatalf("FLUSH_TYPE flush kept the static entry")
	}

	// Flush by VID only touches that VLAN.
	a.Regs[RegL2FlushMode] = 1
	a.Regs[RegL2FlushXID] = 7
	writeL2(t, a, 0, EncodeL2Unicast(macD, 7, 1, false, 7))
	a.WriteReg(RegL2FlushCtrl, 0x10000|1<<1)
	if i, _ := lookup(a, macD, 7); i >= 0 {
		t.Fatalf("VID 7 entry survived a VID 7 flush")
	}
	if i, _ := lookup(a, macB, 1); i < 0 {
		t.Fatalf("VID 1 entry removed by a VID 7 flush")
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 1})
	bIdx, _ := lookup(a, macB, 1)
	if a.highestL2Idx != bIdx {
		t.Fatalf("highestL2Idx = %d, want %d", a.highestL2Idx, bIdx)
	}
}

func TestSwitchLearnLimit(t *testing.T) {
	// RegL2PortLimitAct[1:0]: 0 = forward, 1 = drop, 2 = trap to CPU.
	for _, act := range []uint32{L2LimitActForward, L2LimitActDrop, L2LimitActTrap} {
		sw, a := newVendorSwitch(t, chip8373)
		a.Regs[RegL2PortLimitAct] = act
		a.Regs[RegL2PortLearnLimit+4*1] = 1
		sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
		out := sw.Ingress(1, eth(bcast, macB, -1, 0x0806))
		if i, _ := lookup(a, macB, 1); i >= 0 {
			t.Fatalf("act %d: learned past the port limit", act)
		}
		switch act {
		case L2LimitActForward:
			if egressMask(out) == 0 || egressMask(out) == cpuMask {
				t.Fatalf("act %d: over-limit frame not flooded, got %+v", act, out)
			}
		case L2LimitActDrop:
			if out != nil {
				t.Fatalf("act %d: over-limit frame not dropped, got %+v", act, out)
			}
		case L2LimitActTrap:
			if egressMask(out) != cpuMask {
				t.Fatalf("act %d: over-limit frame not trapped to CPU, got %+v", act, out)
			}
		}
		wantLearnCounts(t, a, map[uint16]uint32{1: 1})

		// SRAM + CAM full: honors RegL2PortLimitAct.
		for i := range a.L2Table {
			if !a.isL2EntryValid(i) {
				a.putL2(i, EncodeL2Unicast([6]byte{0x02, 0x10, 0, 0, byte(i >> 8), byte(i)}, 1, 5, true, 7))
			}
		}
		out = sw.Ingress(2, eth(bcast, macC, -1, 0x0806))
		if i, _ := lookup(a, macC, 1); i >= 0 {
			t.Fatalf("act %d: learned into a full table", act)
		}
		switch act {
		case L2LimitActForward:
			if egressMask(out) == 0 || egressMask(out) == cpuMask {
				t.Fatalf("act %d: full-table frame not flooded, got %+v", act, out)
			}
		case L2LimitActDrop:
			if out != nil {
				t.Fatalf("act %d: full-table frame not dropped, got %+v", act, out)
			}
		case L2LimitActTrap:
			if egressMask(out) != cpuMask {
				t.Fatalf("act %d: full-table frame not trapped to CPU, got %+v", act, out)
			}
		}
	}
}

// ipv4 builds an IPv4 header (no options) around l4.
func ipv4(dst [4]byte, proto byte, l4 ...byte) []byte {
	h := make([]byte, 20, 20+len(l4))
	h[0], h[8], h[9] = 0x45, 1, proto
	binary.BigEndian.PutUint16(h[2:4], uint16(20+len(l4)))
	copy(h[16:20], dst[:])
	return append(h, l4...)
}

func TestSwitchMulticastEntries(t *testing.T) {
	group := [6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}
	dip := [4]byte{239, 1, 2, 3}
	mcast := func(mask uint16, b uint32) [3]uint32 {
		return [3]uint32{0, uint32(mask&3)<<30 | b, uint32(mask >> 2)}
	}

	sw, a := newVendorSwitch(t, chip8373)
	a.VLANTable[1] &^= 1 << 7
	// No mask bit lands in the unicast age field (C[4:2]), so only multicast validity keeps the entry.
	l2mc := mcast(1<<2|1<<3|1<<7|cpuMask, 1<<29|1<<16|0x0100)
	l2mc[0] = 0x5E010203
	idx := writeL2(t, a, 0, l2mc)
	data := eth(group, macA, -1, 0x0800, ipv4(dip, 17, make([]byte, 8)...)...)
	if got := egressMask(sw.Ingress(1, data)); got != 0x20C {
		t.Fatalf("L2MC hit = 0x%03X, want 0x20C (entry mask within VLAN 1)", got)
	}
	if out := readL2(a, 3, idx); out&(1<<12) != 0 && out&0xFFF == idx {
		t.Fatalf("NEXT_L2UC returned multicast entry %d", idx)
	}
	if out := readL2(a, 2, idx); out&(1<<12) == 0 || out&0xFFF != idx {
		t.Fatalf("NEXT_ADDRESS = 0x%08X, want the L2MC entry at %d", out, idx)
	}
	if out := readL2(a, 4, 0); out&(1<<12) == 0 || out&0xFFF != idx {
		t.Fatalf("NEXT_L2MC = 0x%08X, want the L2MC entry at %d", out, idx)
	}
	checkL2Counters(t, a)

	// LUT_IPMC_HASH: IPv4 multicast is looked up by (SIP 0, DIP) in an L3MC entry instead.
	a.Regs[RegL2Ctrl] = 1 << 3
	if got := egressMask(sw.Ingress(1, data)); got != 0x37D {
		t.Fatalf("L3MC miss = 0x%03X, want flood 0x37D", got)
	}
	writeL2(t, a, 0, mcast(1<<5|1<<6, 1<<28|binary.BigEndian.Uint32(dip[:])&0x0FFFFFFF))
	if got := egressMask(sw.Ingress(1, data)); got != 0x060 {
		t.Fatalf("L3MC hit = 0x%03X, want 0x060", got)
	}
	// Non-01:00:5E multicast with an IPv4 payload still uses L2MC, not the DIP's L3MC entry.
	writeL2(t, a, 0, mcast(1<<4, 1<<29|1<<16|0x0300))
	nonIPMC := eth([6]byte{0x03, 0, 0, 0, 0, 0}, macA, -1, 0x0800, ipv4(dip, 17, make([]byte, 8)...)...)
	if got := egressMask(sw.Ingress(1, nonIPMC)); got != 1<<4 {
		t.Fatalf("non-01:00:5E L2MC hit = 0x%03X, want port 4", got)
	}
	checkL2Counters(t, a)

	// IGMP_PORT_CTRL trap sends reports to the CPU alone, as received; flood leaves them to the lookup.
	report := eth(group, macA, -1, 0x0800, ipv4(dip, 2, 0x16, 0, 0, 0, 239, 1, 2, 3)...)
	a.Regs[RegL2Ctrl] = 0
	a.Regs[RegIGMPPortCtrl+4*1] = 0x15
	if got := egressMask(sw.Ingress(1, report)); got != 0x20C {
		t.Fatalf("IGMP flood mode = 0x%03X, want the L2MC members 0x20C", got)
	}
	a.Regs[RegIGMPPortCtrl+4*1] = 0x2A
	if out := sw.Ingress(1, report); egressMask(out) != cpuMask || !bytes.Equal(out[0].Frame, report) {
		t.Fatalf("IGMPv2 report not trapped: %v", out)
	}
	a.Regs[RegIGMPPortCtrl+4*1] = 2 << 8 // MLDv2 trap
	mld := []byte{0x60, 0, 0, 0, 0, 16, 0, 1, 0xFE, 0x80, 15: 1, 24: 0xFF, 0x02, 39: 0x16,
		58, 0, 5, 2, 0, 0, 1, 0, 143, 0, 0, 0, 0, 0, 0, 0}
	if out := sw.Ingress(1, eth([6]byte{0x33, 0x33, 0, 0, 0, 0x16}, macA, -1, 0x86DD, mld...)); egressMask(out) != cpuMask {
		t.Fatalf("MLDv2 report not trapped: %v", out)
	}
}

// Port 9 egress feeds NIC.InjectRXFrameWithReason, which wraps it in the RX descriptor and 0x8899 tag.
func TestSwitchCPUEgressThroughNIC(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	nic := NewNIC(a)
	e := egressTo(t, sw.Ingress(2, eth(bcast, macA, -1, 0x0806)), CPUPort)
	nic.InjectRXFrameWithReason(e.Frame, e.SrcPort, e.Reason)
	pkt := make([]byte, 64)
	nic.Core().ReadRXDMA(0, pkt, 0, len(pkt))
	if pkt[3] != 2 || binary.BigEndian.Uint16(pkt[20:22]) != soc.RTLTagEtherType || binary.BigEndian.Uint16(pkt[26:28]) != 2 {
		t.Fatalf("RX descriptor/CPU tag don't carry source port 2: % X", pkt[:28])
	}
	if binary.BigEndian.Uint16(pkt[28:30]) != 0x8100 || binary.BigEndian.Uint16(pkt[30:32]) != 1 || binary.BigEndian.Uint16(pkt[32:34]) != 0x0806 {
		t.Fatalf("CPU RX frame lacks the VID 1 tag after the CPU tag: % X", pkt[28:34])
	}
}

func TestSwitchLAG(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.SetPortAttached(1, true)
	a.SetPortAttached(2, true)
	a.Regs[RegTrkMbrCtrl] = 1<<1 | 1<<2
	a.Regs[RegTrkHashCtrl] = 0x7E
	const lag = uint16(1<<1 | 1<<2)

	out := sw.Ingress(4, eth(bcast, macA, -1, 0x0806))
	if got := egressMask(out); bits.OnesCount16(got&lag) != 1 || got&^lag != 0x3FF&^lag&^(1<<4) {
		t.Fatalf("flood = 0x%03X, want one LAG member plus the other ports", got)
	}
	if got := egressMask(sw.Ingress(1, eth(bcast, macB, -1, 0x0806))); got&lag != 0 {
		t.Fatalf("flood from a member = 0x%03X, went back into the LAG", got)
	}
	if _, p := lookup(a, macB, 1); p != 1 {
		t.Fatalf("B learned on port %d, want member port 1", p)
	}
	sw.Ingress(2, eth(bcast, macB, -1, 0x0806))
	if _, p := lookup(a, macB, 1); p != 1 {
		t.Fatalf("B moved to port %d within the trunk, want it kept on port 1", p)
	}
	wantLearnCounts(t, a, map[uint16]uint32{1: 1, 4: 1})
	if out := sw.Ingress(2, eth(macB, macC, -1, 0x0800)); out != nil {
		t.Fatalf("unicast between members of one LAG egressed: %v", out)
	}

	var used uint16
	for i := range byte(32) {
		f := eth(macB, [6]byte{0x02, 0, 0, 0, 1, i}, -1, 0x0800)
		got := egressMask(sw.Ingress(4, f))
		if got != 1<<1 && got != 1<<2 {
			t.Fatalf("unicast to B = 0x%03X, want one LAG member", got)
		}
		if again := egressMask(sw.Ingress(4, f)); again != got {
			t.Fatalf("hash not deterministic: 0x%03X then 0x%03X", got, again)
		}
		used |= got
	}
	if used != lag {
		t.Fatalf("32 SMACs used members 0x%03X, want both", used)
	}

	a.SetPortAttached(1, false)
	for i := range byte(16) {
		if got := egressMask(sw.Ingress(4, eth(macB, [6]byte{0x02, 0, 0, 0, 1, i}, -1, 0x0800))); got != 1<<2 {
			t.Fatalf("link-down member: unicast to B = 0x%03X, want port 2", got)
		}
	}
	if got := egressMask(sw.CPUTX(eth(rma(0x02), macSw, -1, 0x8809), soc.CPUTag{PortMask: lag}, true)); got != 1<<2 {
		t.Fatalf("ALLOW=0 CPU TX with port 1 link-down = 0x%03X, want port 2 only", got)
	}
	a.SetPortAttached(1, true)
	if got := egressMask(sw.CPUTX(eth(rma(0x02), macSw, -1, 0x8809), soc.CPUTag{PortMask: lag}, true)); got != lag {
		t.Fatalf("ALLOW=0 CPU TX = 0x%03X, want both members", got)
	}
	sw.Ingress(4, eth(bcast, macB, -1, 0x0806))
	if _, p := lookup(a, macB, 1); p != 4 {
		t.Fatalf("B on port %d after moving off the trunk, want 4", p)
	}
}

func TestSwitchLAGUnevenVLAN(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegTrkMbrCtrl] = 1<<1 | 1<<2
	a.Regs[RegTrkHashCtrl] = 0x7E
	a.VLANTable[5] = 1<<1 | 1<<4 | 1<<9 // port 2 isn't in VLAN 5
	for i := range byte(32) {
		src := [6]byte{0x02, 0, 0, 0, 1, i}
		if got := egressMask(sw.Ingress(4, eth(bcast, src, 5, 0x0806))); got != 1<<1|cpuMask {
			t.Fatalf("VLAN 5 flood = 0x%03X, want member port 1 and the CPU only", got)
		}
	}
}

func TestSwitchLAGHashSelectors(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.Regs[RegTrkMbrCtrl] = 1<<1 | 1<<2
	const lag = uint16(1<<1 | 1<<2)
	sw.Ingress(1, eth(bcast, macB, -1, 0x0806))
	spread := func(sel uint32) (used uint16) {
		a.Regs[RegTrkHashCtrl] = sel
		for i := range byte(32) {
			used |= egressMask(sw.Ingress(4, eth(macB, [6]byte{0x02, 0, 0, 0, 1, i}, -1, 0x0800)))
		}
		return used
	}
	for _, c := range []struct {
		sel  uint32
		want int
	}{{0, 1}, {1 << 2, 1}, {1 << 1, 2}} {
		if got := spread(c.sel); got&^lag != 0 || bits.OnesCount16(got) != c.want {
			t.Fatalf("TRK_HASH_CTRL 0x%02X: 32 SMACs used 0x%03X, want %d member(s)", c.sel, got, c.want)
		}
	}
}

func TestSwitchRLDP(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}
	sw.MAC = macSw
	tick := func(n int) (out []soc.Egress) {
		for range n {
			out = append(out, sw.RLDPTick()...)
		}
		return out
	}
	if out := tick(5); out != nil {
		t.Fatalf("RLDP off sent %v", out)
	}
	a.Regs[RegRLDPCtrl] = 0x21
	a.Regs[RegRLDPTimeCtrl] = 0x07D007D0
	a.Regs[RegRLDPMagic0], a.Regs[RegRLDPMagic1] = 0xFFFFBBAA, 0xFFFFFFEE
	a.Regs[RegMSTPState] &^= 3 << 10 // port 5 disabled: probes ignore STP

	if out := tick(1); out != nil {
		t.Fatalf("probe before the 2 s period: %v", out)
	}
	probes := tick(1)
	if egressMask(probes) != 0x1FF || len(probes[3].Frame) != 60 {
		t.Fatalf("probes = %v, want one 60-byte probe per front port", probes)
	}
	if out := sw.Ingress(5, probes[3].Frame); out != nil {
		t.Fatalf("own probe forwarded: %v", out)
	}
	if got := a.Regs[RegRLDPLoopedState]; got != 1<<3|1<<5 {
		t.Fatalf("LOOPED_STATE = 0x%03X, want ports 3 and 5", got)
	}
	foreign := bytes.Clone(probes[3].Frame)
	foreign[17] ^= 1
	if out := sw.Ingress(4, foreign); out == nil || a.Regs[RegRLDPLoopedState] != 1<<3|1<<5 {
		t.Fatalf("foreign probe consumed or marked a loop: %v, 0x%03X", out, a.Regs[RegRLDPLoopedState])
	}
	tick(2)
	if got := a.Regs[RegRLDPLoopedState]; got != 1<<3|1<<5 {
		t.Fatalf("LOOPED_STATE after a period = 0x%03X, want it kept", got)
	}
	tick(2)
	if got := a.Regs[RegRLDPLoopedState]; got != 0 {
		t.Fatalf("LOOPED_STATE after a period without probes = 0x%03X, want 0", got)
	}
}

// enableRLDP turns RLDP on with a 1 s period and the magic firmware derives from AA:BB:CC:DD:EE:FF.
func enableRLDP(a *ASIC) {
	a.Regs[RegRLDPCtrl] = 0x21
	a.Regs[RegRLDPTimeCtrl] = 0x03E803E8
	a.Regs[RegRLDPMagic0], a.Regs[RegRLDPMagic1] = 0xFFFFBBAA, 0xFFFFFFEE
}

func TestSwitchRLDPLinkDownAndClones(t *testing.T) {
	swA, a := newVendorSwitch(t, chip8373)
	swB, b := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
		b.SetPortAttached(p, true)
	}
	swA.MAC, swB.MAC = macSw, macD
	enableRLDP(a)
	enableRLDP(b) // a clone: same magic, different MAC
	a.SetPortAttached(7, false)

	probes := swA.RLDPTick()
	if got := egressMask(probes); got != 0x17F {
		t.Fatalf("probes on 0x%03X, want every link-up front port (0x17F)", got)
	}
	for _, e := range probes {
		if [6]byte(e.Frame[6:12]) != macSw || tagOf(e.Frame) != -1 {
			t.Fatalf("probe on port %d: SA %X, tag %d; want switch MAC, untagged", e.Port, e.Frame[6:12], tagOf(e.Frame))
		}
	}
	// A's probe out of port 3 reaches B's port 1: B forwards it and marks nothing.
	if out := swB.Ingress(1, egressTo(t, probes, 3).Frame); out == nil {
		t.Fatalf("clone consumed a foreign probe")
	}
	swB.RLDPTick()
	if got := b.Regs[RegRLDPLoopedState]; got != 0 {
		t.Fatalf("clone LOOPED_STATE = 0x%03X, want 0", got)
	}
}

func TestExplainDisabledTracerNoOp(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)
	a.VLANTable[1] = 1<<0 | 1<<1
	f := eth(macB, macA, -1, 0x0800, 1, 2, 3, 4)

	// Disabled category (TraceReg only) and nil tracer must not panic or allocate in emitExplain.
	var out bytes.Buffer
	tr := soc.NewTracer(&out, soc.TraceReg, soc.TraceText)
	a.SetTracer(tr)
	if eg := sw.Ingress(0, f); len(eg) != 1 {
		t.Fatalf("expected flood egress, got %+v", eg)
	}
	allocs := testing.AllocsPerRun(50, func() {
		sw.emitExplain(0, f, nil, 1, 0, "forward", "", "", nil)
	})
	if allocs != 0 || out.Len() != 0 {
		t.Fatalf("disabled emitExplain allocated %v or wrote %q", allocs, out.String())
	}
}

func TestUnsupportedReporting(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	f := New(fabric.Config{ChipID: chip8373, Unsupported: tracker}, fabric.Callbacks{})
	a, sw := f.ASIC, f.Switch
	programVendorRegs(a)
	a.SetPortAttached(0, true)
	a.SetPortAttached(1, true)

	// Negative checks: modeled tables, LACP rule 58, and BPDU rule 60 stay completely silent;
	// passive reads and benign/init-cleared ACL/reg writes are recorded without tripping EnablingLen.
	a.WriteReg(RegTblCtrl, (1<<16)|(0x03<<8)|0x01)
	a.WriteReg(RegACLActCtrl+4*aclRuleLACP, 0x24)
	a.WriteReg(RegACLActCtrl+4*aclRuleBPDU, 0x24)
	if tracker.Len() != 0 {
		t.Fatalf("unexpected unsupported entries after modeled writes: %+v", tracker.Snapshot())
	}
	_ = a.ReadReg(RegACLActCtrl + 4*7)
	a.WriteReg(RegACLActCtrl+4*7, 0)
	a.WriteReg(RegACLActCtrl+4*7, 0xFF)
	_ = a.ReadReg(0x4321)
	a.WriteReg(0x4321, 0)
	if tracker.EnablingLen() != 0 {
		t.Fatalf("unexpected enabling entries for reads/benign writes: %+v", tracker.Snapshot())
	}
	if tracker.TotalHits() != 5 {
		t.Fatalf("TotalHits = %d, want 5 (%+v)", tracker.TotalHits(), tracker.Snapshot())
	}

	// Unmodeled table access, ACL rule != 58/60 enabling write, unmodeled reg enabling write, and IGMPActionASIC.
	a.WriteReg(RegTblCtrl, (5<<16)|(0x07<<8)|0x03)
	a.WriteReg(RegACLActCtrl+4*3, 0x20)
	a.WriteReg(0x4321, 0x1234)
	shift, _ := fabric.IGMPv2.Shift()
	a.WriteReg(RegIGMPPortCtrl, uint32(fabric.IGMPActionASIC)<<shift)
	igmp := eth([6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x16}, macA, -1, 0x0800,
		0x45, 0x00, 0x00, 0x1C, 0, 0, 0, 0, 1, 2, 0, 0, 192, 168, 1, 10, 224, 0, 0, 0x16,
		0x16, 0x00, 0x00, 0x00, 224, 0, 0, 1)
	sw.Ingress(0, igmp)

	got := make(map[string]bool)
	for _, ev := range tracker.Snapshot() {
		if ev.Kind == soc.UnsupportedEnabling {
			got[ev.Subsystem+":"+ev.Key] = true
		}
	}
	for _, want := range []string{
		"rtl837x-table:tbl-0x07",
		"rtl837x-acl:acl-rule-3",
		"rtl837x-reg:reg-0x4321",
		"rtl837x-igmp:igmp-asic-port-0",
	} {
		if !got[want] {
			t.Fatalf("missing enabling unsupported event %q; snapshot=%+v", want, tracker.Snapshot())
		}
	}
	if tracker.EnablingLen() != 4 {
		t.Fatalf("EnablingLen = %d, want 4 (%+v)", tracker.EnablingLen(), tracker.Snapshot())
	}
}

func TestSwitchTrapTargetAndReasons(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}

	// Default 0x6724 = 0xF drops RMA and STP-blocked BPDU traps.
	a.Regs[RegExtCPUCtrl] = ExtCPUDefault
	a.Regs[RegRMACtrl00] = 0x10
	bpdu := eth(rma(0x00), macA, -1, 0x0026, 0x01)
	if out := sw.Ingress(1, bpdu); out != nil {
		t.Fatalf("0x6724=0xF did not drop RMA trap: %+v", out)
	}
	a.Regs[RegMSTPState] &^= 3 << 2 // port 1 disabled
	if out := sw.Ingress(1, bpdu); out != nil {
		t.Fatalf("0x6724=0xF did not drop STP-disabled BPDU trap: %+v", out)
	}
	a.Regs[RegMSTPState] |= 3 << 2

	// 0x6724 = 9 routes RMA & LLDP traps to CPU port with expected reason codes.
	a.Regs[RegExtCPUCtrl] = CPUPort
	out := sw.Ingress(1, bpdu)
	if len(out) != 1 || out[0].Port != CPUPort || out[0].Reason != TrapReasonRMA {
		t.Fatalf("RMA trap = %+v, want Port=9 Reason=0x%02X", out, TrapReasonRMA)
	}
	a.Regs[RegRMACfg] = 8
	a.Regs[RegRMACtrlLLDP] = 0x10
	out = sw.Ingress(1, eth(rma(0x0E), macA, -1, 0x88CC, 0x01))
	if len(out) != 1 || out[0].Port != CPUPort || out[0].Reason != TrapReasonLLDP {
		t.Fatalf("LLDP trap = %+v, want Port=9 Reason=0x%02X", out, TrapReasonLLDP)
	}

	// 0x6724 = front port 5 routes traps to port 5 (with external CPU tag when EXT_CPUTAG_EN=1).
	a.Regs[RegExtCPUCtrl] = 5
	a.Regs[RegCPUTagCtrl] = CPUTagIntEnBit | CPUTagExtEnBit
	out = sw.Ingress(1, bpdu)
	if len(out) != 1 || out[0].Port != 5 || out[0].Reason != TrapReasonRMA {
		t.Fatalf("ext CPU trap = %+v, want Port=5 Reason=0x%02X", out, TrapReasonRMA)
	}
	if out[0].Frame[12] != 0x88 || out[0].Frame[13] != 0x99 || out[0].Frame[15] != TrapReasonRMA {
		t.Fatalf("ext CPU frame missing 0x8899 tag/reason: % X", out[0].Frame[:20])
	}

	// ACL rule 58 LACP always traps to internal CPU port 9 with TrapReasonACL when active (0x20/0x24),
	// and rejects NOT/reserved/unrelated action masks.
	lacp := eth(rma(0x02), macA, -1, 0x8809, 0x01)
	for _, v := range []uint32{0x20, 0x24} {
		a.Regs[RegACLActCtrl+4*aclRuleLACP] = v
		out = sw.Ingress(1, lacp)
		if len(out) != 1 || out[0].Port != CPUPort || out[0].Reason != TrapReasonACL {
			t.Fatalf("ACL LACP 0x%X trap = %+v, want Port=9 Reason=0x%02X", v, out, TrapReasonACL)
		}
	}
	for _, v := range []uint32{0xFF, 0x124, 0x1FF, 0x34, 0xFFFF0024} {
		a.Regs[RegACLActCtrl+4*aclRuleLACP] = v
		out = sw.Ingress(1, lacp)
		if len(out) == 1 && out[0].Port == CPUPort && out[0].Reason == TrapReasonACL {
			t.Fatalf("ACL LACP 0x%X unexpectedly trapped as ACL: %+v", v, out)
		}
	}
	a.Regs[RegACLActCtrl+4*aclRuleLACP] = 0x24

	// ACL rule 60 BPDU: rejects 0xFF, NOT (bit 8), reserved bits, and unrelated action bits when 0x6724=0xF,
	// whereas 0x20/0x24 traps BPDUs to internal CPU port 9 with TrapReasonACL on both forwarding and STP-blocked ports.
	a.Regs[RegExtCPUCtrl] = ExtCPUDefault
	for _, v := range []uint32{0xFF, 0x124, 0x1FF, 0x34, 0xFFFF0024} {
		a.Regs[RegACLActCtrl+4*aclRuleBPDU] = v
		if out = sw.Ingress(1, bpdu); out != nil {
			t.Fatalf("ACL BPDU 0x%X on forwarding port did not drop: %+v", v, out)
		}
		a.Regs[RegMSTPState] &^= 3 << 2 // port 1 disabled
		if out = sw.Ingress(1, bpdu); out != nil {
			t.Fatalf("ACL BPDU 0x%X on blocked port did not drop: %+v", v, out)
		}
		a.Regs[RegMSTPState] |= 3 << 2
	}

	for _, v := range []uint32{0x20, 0x24} {
		a.Regs[RegACLActCtrl+4*aclRuleBPDU] = v
		out = sw.Ingress(1, bpdu)
		if len(out) != 1 || out[0].Port != CPUPort || out[0].Reason != TrapReasonACL {
			t.Fatalf("ACL BPDU 0x%X forwarding trap = %+v, want Port=9 Reason=0x%02X", v, out, TrapReasonACL)
		}
		a.Regs[RegMSTPState] &^= 3 << 2 // port 1 disabled
		out = sw.Ingress(1, bpdu)
		if len(out) != 1 || out[0].Port != CPUPort || out[0].Reason != TrapReasonACL {
			t.Fatalf("ACL BPDU 0x%X blocked trap = %+v, want Port=9 Reason=0x%02X", v, out, TrapReasonACL)
		}
		a.Regs[RegMSTPState] |= 3 << 2
	}
	a.Regs[RegACLActCtrl+4*aclRuleBPDU] = 0
	a.Regs[RegExtCPUCtrl] = 5

	// 0x50BC IGMP_TRAP_CTRL controls internal/external CPU routing with TrapReasonIGMP.
	a.Regs[RegIGMPPortCtrl+4*1] = 0x2A
	report := eth([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, macA, -1, 0x0800, ipv4([4]byte{239, 1, 2, 3}, 2, 0x16, 0, 0, 0, 239, 1, 2, 3)...)
	a.Regs[RegIGMPTrapCtrl] = IGMPTrapIntCPUBit | IGMPTrapExtCPUBit
	out = sw.Ingress(1, report)
	if len(out) != 2 || out[0].Port != CPUPort || out[0].Reason != TrapReasonIGMP || out[1].Port != 5 || out[1].Reason != TrapReasonIGMP {
		t.Fatalf("IGMP dual CPU trap = %+v, want Port=9 and Port=5 with Reason=0x%02X", out, TrapReasonIGMP)
	}
	a.Regs[RegIGMPTrapCtrl] = 0
	if out := sw.Ingress(1, report); out != nil {
		t.Fatalf("IGMP with CPU_PMSK=0 should drop, got %+v", out)
	}
}

func TestL2HardwareHashAndBucketCollisions(t *testing.T) {
	// Verify all 8 silicon-measured hardware bucket placements (Horaco RTL8372 probe).
	for _, tc := range []struct {
		name string
		keyA uint32
		keyB uint32
		want int
	}{
		{"IVL UC 1", 0xDEADBEEF, (1 << 29) | (0x123 << 16) | 0x0211, 0xD9C >> 2},
		{"IVL UC 2", 0xCAFEBABE, (1 << 29) | (0xFFF << 16) | 0x5254, 0x104 >> 2},
		{"IVL UC 3", 0x00000055, (1 << 29) | (0x001 << 16) | 0x0200, 0x55C >> 2},
		{"SVL UC 1", 0x12345678, (0xAB5 << 16) | 0x02AA, 0x794 >> 2},
		{"L2MC IVL", 0x5E010203, (1 << 29) | (0x005 << 16) | 0x0100, 0xA88 >> 2},
		{"L2MC SVL", 0x5E010203, (0x037 << 16) | 0x0100, 0x288 >> 2},
		{"L3MC 1", 0xC0A8010A, (1 << 28) | 0x0F010203, 0x734 >> 2},
		{"L3MC 2", 0x00000000, (1 << 28) | 0x0E0000FB, 0x1B0 >> 2},
	} {
		if got := L2HashBucket(tc.keyA, tc.keyB); got != tc.want {
			t.Fatalf("%s: L2HashBucket(0x%08X, 0x%08X) = 0x%03X, want 0x%03X", tc.name, tc.keyA, tc.keyB, got, tc.want)
		}
	}

	// 4-way SRAM bucket collision fills ways 0..3, then spills into 64-slot CAM (4096..4159).
	sw, a := newVendorSwitch(t, chip8373)
	collMAC := func(n int) [6]byte {
		v := uint32(1) ^ uint32(n) ^ (uint32(n) << 10)
		return [6]byte{0x02, 0x00, byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
	}
	collRec := func(n int) [3]uint32 {
		return EncodeL2Unicast(collMAC(n), 1, uint8(1+(n%5)), false, 7)
	}
	base := uint32(L2HashBucket(collRec(0)[0], collRec(0)[1]) * l2Ways)
	for way := range l2Ways {
		idx := writeL2(t, a, 0, collRec(way))
		if idx != base+uint32(way) {
			t.Fatalf("collision way %d landed at 0x%03X, want 0x%03X", way, idx, base+uint32(way))
		}
	}
	// 5th and 6th colliding entries spill to CAM slots 4096 (0x3000) and 4097 (0x3001).
	for i := range 2 {
		idx := writeL2(t, a, 0, collRec(4+i))
		wantReg := uint32(0x3000 | i)
		if idx != uint32(l2SRAMSize+i) || a.Regs[RegTblData0] != wantReg {
			t.Fatalf("CAM spill %d: idx=%d RegTblData0=0x%08X, want idx=%d RegTblData0=0x%08X",
				i, idx, a.Regs[RegTblData0], l2SRAMSize+i, wantReg)
		}
	}
	// Direct read method 1: populated CAM 4096 -> 0x7000 with data, empty CAM 4098 -> 0x6002.
	if out := readL2(a, 1, l2SRAMSize); out != 0x7000 || a.Regs[RegL2DataOutA] != collRec(4)[0] {
		t.Fatalf("method 1 populated CAM 4096 = 0x%08X outA=0x%08X, want 0x7000 outA=0x%08X",
			out, a.Regs[RegL2DataOutA], collRec(4)[0])
	}
	if out := readL2(a, 1, l2SRAMSize+2); out != 0x6002 {
		t.Fatalf("method 1 empty CAM 4098 = 0x%08X, want 0x6002", out)
	}
	// Method 0 MAC read finds CAM entry 4096 with TBL_TYPE=1 (0x3000).
	c4 := collRec(4)
	a.Regs[RegTblDataInA], a.Regs[RegTblDataInB] = c4[0], c4[1]
	if out := readL2(a, 0, 0); out != 0x3000 || a.Regs[RegL2DataOutA] != c4[0] {
		t.Fatalf("method 0 CAM 4096 = 0x%08X outA=0x%08X, want 0x3000 outA=0x%08X",
			out, a.Regs[RegL2DataOutA], c4[0])
	}
	// Method 2 NEXT_ADDRESS walks from SRAM into CAM (0xB000, 0xB001) and wraps back to SRAM.
	if out := readL2(a, 2, l2SRAMSize); out != 0xB000 {
		t.Fatalf("method 2 at CAM 4096 = 0x%08X, want 0xB000", out)
	}
	if out := readL2(a, 2, l2SRAMSize+1); out != 0xB001 {
		t.Fatalf("method 2 at CAM 4097 = 0x%08X, want 0xB001", out)
	}
	if out := readL2(a, 2, l2SRAMSize+2); out&(1<<12) == 0 || out&0x0FFF != base {
		t.Fatalf("method 2 wrap from CAM 4098 = 0x%08X, want SRAM base 0x%03X", out, base)
	}

	// Fill remaining CAM slots (6..67); the 69th colliding entry must fail with ACT_STS=0.
	a.Regs[RegTblData0] = 0
	for n := 6; n < l2Ways+l2CAMSize; n++ {
		idx := writeL2(t, a, 0, collRec(n))
		if idx != uint32(l2SRAMSize+n-l2Ways) {
			t.Fatalf("CAM fill %d landed at %d, want %d", n, idx, l2SRAMSize+n-l2Ways)
		}
	}
	fullRec := collRec(l2Ways + l2CAMSize)
	a.Regs[RegTblDataInA], a.Regs[RegTblDataInB], a.Regs[RegTblDataInC] = fullRec[0], fullRec[1], fullRec[2]
	a.WriteReg(RegTblCtrl, tblCmd(0, 0x04, true))
	if a.Regs[RegTblData0]&(1<<12) != 0 {
		t.Fatalf("write after 4 SRAM + 64 CAM full unexpectedly succeeded: 0x%08X", a.Regs[RegTblData0])
	}
	// Frame ingress when SRAM bucket + all 64 CAM slots are full honors RegL2PortLimitAct (1 = drop, 0 = forward).
	macFull := collMAC(l2Ways + l2CAMSize)
	a.Regs[RegL2PortLimitAct] = L2LimitActDrop
	if out := sw.Ingress(5, eth(bcast, macFull, -1, 0x0806)); out != nil {
		t.Fatalf("bucket+CAM full with act=1 (drop) forwarded: %+v", out)
	}
	a.Regs[RegL2PortLimitAct] = L2LimitActForward
	if out := sw.Ingress(5, eth(bcast, macFull, -1, 0x0806)); out == nil {
		t.Fatal("bucket+CAM full with act=0 (forward) dropped")
	}

	// ENTRY_CLR (bit 18) clears CAM slot 4096 (0x43000) and SRAM way 1, allowing reclamation in order.
	a.Regs[RegTblData0] = TblData0EntryClrBit
	a.WriteReg(RegTblCtrl, tblCmd(l2SRAMSize, 0x04, true))
	if a.Regs[RegTblData0] != TblData0EntryClrBit|0x3000 {
		t.Fatalf("CAM ENTRY_CLR RegTblData0 = 0x%08X, want 0x%08X",
			a.Regs[RegTblData0], TblData0EntryClrBit|0x3000)
	}
	a.WriteReg(RegTblCtrl, tblCmd(base+1, 0x04, true))
	if a.Regs[RegTblData0]&(1<<12) == 0 || a.Regs[RegTblData0]&0xFFF != base+1 {
		t.Fatalf("SRAM ENTRY_CLR failed: RegTblData0=0x%08X", a.Regs[RegTblData0])
	}
	if a.isL2EntryValid(int(base + 1)) {
		t.Fatal("ENTRY_CLR did not invalidate SRAM slot")
	}
	a.Regs[RegTblData0] = 0
	if idx := writeL2(t, a, 0, collRec(4)); idx != base+1 {
		t.Fatalf("reclaim after SRAM+CAM ENTRY_CLR landed at 0x%04X, want SRAM 0x%04X", idx, base+1)
	}
	if idx := writeL2(t, a, 0, fullRec); idx != l2SRAMSize {
		t.Fatalf("reclaim into freed CAM slot landed at 0x%04X, want CAM 0x%04X", idx, l2SRAMSize)
	}

	// Verify LUT read methods 4..7 alongside 2..3.
	l2mc := [3]uint32{0x5E010203, (1 << 30) | (1 << 29) | (1 << 16) | 0x0100, 0}
	l3mc := [3]uint32{0x0A000001, (1 << 30) | (1 << 28) | 0x0F010203, 0}
	l2mcIdx := writeL2(t, a, 0, l2mc)
	l3mcIdx := writeL2(t, a, 0, l3mc)

	if out := readL2(a, 4, 0); out&(1<<12) == 0 || out&0xFFF != l2mcIdx {
		t.Fatalf("method 4 (NEXT_L2MC) = 0x%08X, want hit at %d", out, l2mcIdx)
	}
	if out := readL2(a, 5, 0); out&(1<<12) == 0 || out&0xFFF != l3mcIdx {
		t.Fatalf("method 5 (NEXT_L3MC) = 0x%08X, want hit at %d", out, l3mcIdx)
	}
	loMC, hiMC := min(l2mcIdx, l3mcIdx), max(l2mcIdx, l3mcIdx)
	if out := readL2(a, 6, 0); out&(1<<12) == 0 || out&0xFFF != loMC {
		t.Fatalf("method 6 (NEXT_L2L3MC) first = 0x%08X, want hit at %d", out, loMC)
	}
	if out := readL2(a, 6, loMC+1); out&(1<<12) == 0 || out&0xFFF != hiMC {
		t.Fatalf("method 6 (NEXT_L2L3MC) second = 0x%08X, want hit at %d", out, hiMC)
	}
	// Method 7 (NEXT_L2UCSPA) filters by PORT_NUM in RegTblData0[22:19].
	a.Regs[RegTblData0] = (7 << 14) | (3 << TblData0PortNumShift)
	a.WriteReg(RegTblCtrl, tblCmd(0, 0x04, false))
	if out := a.Regs[RegTblData0]; out&(1<<12) == 0 || out&0xFFF != base+2 {
		t.Fatalf("method 7 (SPA=3) = 0x%08X, want hit at %d", out, base+2)
	}
	a.Regs[RegTblData0] = (7 << 14) | (6 << TblData0PortNumShift)
	a.WriteReg(RegTblCtrl, tblCmd(0, 0x04, false))
	if out := a.Regs[RegTblData0]; out&(1<<12) != 0 {
		t.Fatalf("method 7 (SPA=6) unexpectedly hit: 0x%08X", out)
	}
}

func TestSwitchMaxFrameLengthEnforcement(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.WriteReg(RegSMIPortMask, 0xFF)
	a.SetPortAttached(1, true)
	a.SetPortAttached(2, true)

	// Port 1 at 2.5G (Giga bits [27:14] = 100, FE bits [13:0] = 70, TAG_INC bit 28 = 0).
	a.Regs[RegMACL2PortMaxLen+(1<<8)] = (100 << 14) | 70
	passUntagged := make([]byte, 96) // 96 + 4 FCS = 100
	copy(passUntagged[0:6], bcast[:])
	copy(passUntagged[6:12], macA[:])
	binary.BigEndian.PutUint16(passUntagged[12:14], 0x0800)
	if out := sw.Ingress(1, passUntagged); len(out) == 0 {
		t.Fatal("exact 100B wire-length untagged frame dropped")
	}

	dropUntagged := make([]byte, 97) // 97 + 4 FCS = 101 > 100
	copy(dropUntagged, passUntagged)
	if out := sw.Ingress(1, dropUntagged); out != nil {
		t.Fatalf("101B wire-length untagged frame forwarded: %+v", out)
	}
	if a.MIB[1][MIBRxGoodCnt] != 2 {
		t.Fatalf("port 1 MIBRxGoodCnt = %d, want 2 (1 passed + 1 oversize)", a.MIB[1][MIBRxGoodCnt])
	}
	if got := uint32(a.MIB[1][MIBOutDiscards]); got != 1 {
		t.Fatalf("oversize frame CountInDiscard = %d, want 1", got)
	}

	// TAG_INC=0 excludes 4-byte 802.1Q tag (100B raw + 4 FCS - 4 tag = 100 <= 100 passes); TAG_INC=1 drops (104 > 100).
	passTagged := make([]byte, 100)
	copy(passTagged[0:6], bcast[:])
	copy(passTagged[6:12], macA[:])
	binary.BigEndian.PutUint16(passTagged[12:14], 0x8100)
	binary.BigEndian.PutUint16(passTagged[14:16], 0x0001)
	binary.BigEndian.PutUint16(passTagged[16:18], 0x0800)
	if out := sw.Ingress(1, passTagged); len(out) == 0 {
		t.Fatal("104B wire-length tagged frame dropped with TAG_INC=0")
	}
	a.Regs[RegMACL2PortMaxLen+(1<<8)] |= MACL2PortMaxLenTagIncBit
	if out := sw.Ingress(1, passTagged); out != nil {
		t.Fatalf("104B wire-length tagged frame forwarded with TAG_INC=1: %+v", out)
	}

	// Dropping port 1 speed to 100M switches check to FE bits [13:0] (70B).
	a.SetPortPeerSpeed(1, soc.Speed100M)
	if out := sw.Ingress(1, passUntagged); out != nil {
		t.Fatalf("100B frame forwarded on 100M port with 70B FE limit: %+v", out)
	}
	passFE := make([]byte, 66) // 66 + 4 FCS = 70
	copy(passFE, passUntagged[:66])
	if out := sw.Ingress(1, passFE); len(out) == 0 {
		t.Fatal("70B wire-length frame dropped on 100M port with 70B FE limit")
	}

	// CPU port max length enforcement via 0x1B50.
	a.Regs[RegMACL2PortMaxLen+(CPUPort<<8)] = (80 << 14) | 80
	if out := sw.CPUTX(passUntagged, soc.CPUTag{}, false); out != nil {
		t.Fatalf("oversize CPUTX forwarded past 0x1B50 limit: %+v", out)
	}
	if a.MIB[CPUPort][MIBRxGoodCnt] != 1 {
		t.Fatalf("CPU oversize MIBRxGoodCnt = %d, want 1", a.MIB[CPUPort][MIBRxGoodCnt])
	}
	if got := uint32(a.MIB[CPUPort][MIBOutDiscards]); got != 1 {
		t.Fatalf("CPU oversize CountInDiscard = %d, want 1", got)
	}
}

func TestSwitchMSTPAll16Instances(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}
	allMbr := uint32(0x3FF)
	a.VLANTable[10] = VLANTableIVLBit | (3 << 20) | allMbr  // MSTI 3
	a.VLANTable[20] = VLANTableIVLBit | (15 << 20) | allMbr // MSTI 15
	a.Regs[RegMSTPState+4*3] &^= 3 << 2                     // port 1 Disabled on MSTI 3
	a.Regs[RegMSTPState+4*3] |= 1 << 2                      // port 1 Blocking on MSTI 3
	a.Regs[RegMSTPState+4*15] &^= 3 << 2                    // port 1 Disabled on MSTI 15
	a.Regs[RegMSTPState+4*15] |= 2 << 2                     // port 1 Learning on MSTI 15

	// Port 1 forwards on VLAN 1 (MSTI 0), blocks VLAN 10 (MSTI 3), and learns-only on VLAN 20 (MSTI 15).
	if out := sw.Ingress(1, eth(bcast, macA, 1, 0x0806)); len(out) == 0 {
		t.Fatal("port 1 blocked on MSTI 0")
	}
	if out := sw.Ingress(1, eth(bcast, macB, 10, 0x0806)); out != nil {
		t.Fatalf("port 1 forwarded on Blocking MSTI 3: %+v", out)
	}
	if i, _ := lookup(a, macB, 10); i >= 0 {
		t.Fatal("Blocking MSTI 3 learned macB")
	}
	if out := sw.Ingress(1, eth(bcast, macC, 20, 0x0806)); out != nil {
		t.Fatalf("port 1 forwarded on Learning MSTI 15: %+v", out)
	}
	if _, p := lookup(a, macC, 20); p != 1 {
		t.Fatalf("Learning MSTI 15 did not learn macC (got port %d)", p)
	}

	// BPDU bypasses Blocking MSTI 3; CPUTX ALLOW=1 honors MSTI 3 while ALLOW=0 bypasses it.
	if out := sw.Ingress(1, eth(rma(0x00), macB, 10, 0x0026, 0x42, 0x42, 0x03)); egressMask(out) != cpuMask {
		t.Fatalf("BPDU on Blocking MSTI 3 = %+v, want CPU trap", out)
	}
	if out := sw.CPUTX(eth(bcast, macSw, 10, 0x0806), soc.CPUTag{Allow: true, PortMask: 1 << 1}, true); out != nil {
		t.Fatalf("CPUTX ALLOW=1 leaked into Blocking MSTI 3: %+v", out)
	}
	if out := sw.CPUTX(eth(bcast, macSw, 10, 0x0806), soc.CPUTag{Allow: false, PortMask: 1 << 1}, true); egressMask(out) != 1<<1 {
		t.Fatalf("CPUTX ALLOW=0 failed to bypass Blocking MSTI 3: %+v", out)
	}
}

func TestSwitchEgressTagModes(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.VLANTable[5] = 1<<25 | (1 << 10) | 0x3FF // port 0 untagged, ports 1..4 tagged in VLAN 5
	a.Regs[RegVLANPortPVID] = 0x005005         // ports 0 & 1 PVID 5
	// Port 1 = Original (0), Port 2 = KeepFormat (1), Port 3 = Priority (2), Port 4 = RealKeepFormat (3).
	a.Regs[RegVLANPortEgrTag] = (uint32(fabric.EgressTagKeepFormat) << 4) |
		(uint32(fabric.EgressTagPriority) << 6) |
		(uint32(fabric.EgressTagRealKeepFormat) << 8)

	// 1. Untagged ingress on port 0 -> Original tagged VID 5, KeepFormat untagged, Priority VID 0, RealKeep untagged.
	untaggedIn := eth(bcast, macA, -1, 0x0800, 0x11)
	out := sw.Ingress(0, untaggedIn)
	if got := tagOf(egressTo(t, out, 1).Frame); got != 5 {
		t.Fatalf("untagged -> Original port 1 TCI = %d, want 5", got)
	}
	if got := tagOf(egressTo(t, out, 2).Frame); got != -1 {
		t.Fatalf("untagged -> KeepFormat port 2 TCI = %d, want untagged", got)
	}
	if got := tagOf(egressTo(t, out, 3).Frame); got != 0 {
		t.Fatalf("untagged -> Priority port 3 TCI = %d, want 0", got)
	}
	if got := egressTo(t, out, 4).Frame; !bytes.Equal(got, untaggedIn) {
		t.Fatalf("untagged -> RealKeep port 4 altered frame")
	}

	// 2. Tagged ingress (PCP=5, VID=5 -> TCI 0xA005) on port 1 -> KeepFormat keeps VID 5 + PCP, Priority keeps PCP with VID 0.
	taggedIn := eth(bcast, macB, 0xA005, 0x0800, 0x22)
	out = sw.Ingress(1, taggedIn)
	if got := tagOf(egressTo(t, out, 0).Frame); got != -1 {
		t.Fatalf("tagged -> Original untagged port 0 TCI = %d, want untagged", got)
	}
	if got := tagOf(egressTo(t, out, 2).Frame); got != 0xA005 {
		t.Fatalf("tagged -> KeepFormat port 2 TCI = 0x%04X, want 0xA005", got)
	}
	if got := tagOf(egressTo(t, out, 3).Frame); got != 0xA000 {
		t.Fatalf("tagged -> Priority port 3 TCI = 0x%04X, want 0xA000", got)
	}
	if got := egressTo(t, out, 4).Frame; !bytes.Equal(got, taggedIn) {
		t.Fatalf("tagged -> RealKeep port 4 altered frame")
	}

	// 3. Priority-tagged ingress (PCP=3, VID=0 -> TCI 0x6000) classifies to PVID 5 with VID0_TYPE=0.
	prioIn := eth(bcast, macC, 0x6000, 0x0800, 0x33)
	out = sw.Ingress(0, prioIn)
	if got := tagOf(egressTo(t, out, 1).Frame); got != 0x6005 {
		t.Fatalf("prio -> Original port 1 TCI = 0x%04X, want 0x6005", got)
	}
	if got := tagOf(egressTo(t, out, 2).Frame); got != 0x6005 {
		t.Fatalf("prio -> KeepFormat port 2 TCI = 0x%04X, want 0x6005", got)
	}
	if got := tagOf(egressTo(t, out, 3).Frame); got != 0x6000 {
		t.Fatalf("prio -> Priority port 3 TCI = 0x%04X, want 0x6000", got)
	}
	if got := egressTo(t, out, 4).Frame; !bytes.Equal(got, prioIn) {
		t.Fatalf("prio -> RealKeep port 4 altered frame")
	}

	// 4. CPUTX KEEP overrides Priority mode on port 3.
	if got := sw.CPUTX(taggedIn, soc.CPUTag{Flags: soc.CPUTagKeep, PortMask: 1 << 3}, true); !bytes.Equal(got[0].Frame, taggedIn) {
		t.Fatalf("CPUTX KEEP did not override Priority mode: %X", got[0].Frame)
	}
}

func TestSwitchRLDPTXPortMask(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}
	sw.MAC = macSw
	enableRLDP(a)

	if a.Regs[RegRLDPTXPortMask] != 0x03FF {
		t.Fatalf("default RegRLDPTXPortMask = 0x%08X, want 0x03FF", a.Regs[RegRLDPTXPortMask])
	}
	a.Regs[RegRLDPTXPortMask] = (1 << 1) | (1 << 3)
	if got := egressMask(sw.RLDPTick()); got != (1<<1)|(1<<3) {
		t.Fatalf("masked RLDP probes = 0x%03X, want 0x00A", got)
	}

	a.Regs[RegRLDPTXPortMask] = 0
	if out := sw.RLDPTick(); out != nil {
		t.Fatalf("RLDP_TX_PMSK=0 emitted probes: %+v", out)
	}
}

func TestSwitchLinkDownAgeout(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.WriteReg(RegSMIPortMask, 0xFF)
	a.SetPortAttached(1, true)
	a.SetPortAttached(2, true)
	// Seed stale RegL2FlushMode to prove link-down ageout does not depend on 0x53DC/0x53E0.
	a.Regs[RegL2FlushMode] = 0x05 // mode=ByPortVID, IncludeStatic=true
	a.Regs[RegL2FlushXID] = 999

	sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
	staticD := EncodeL2Unicast(macD, 1, 1, true, 7)
	a.putL2(a.freeL2SlotFor(staticD[0], staticD[1]), staticD)

	// Default LINKDOWN_AGEOUT (bit 4 == 0) flushes dynamic entries on detach, keeping static entries.
	a.SetPortAttached(1, false)
	if i, _ := lookup(a, macA, 1); i >= 0 {
		t.Fatalf("dynamic macA survived detach with LINKDOWN_AGEOUT=0 (slot %d)", i)
	}
	if i, _ := lookup(a, macD, 1); i < 0 {
		t.Fatal("static macD flushed on detach")
	}

	// PHY admin-disable also triggers link-down flush when bit 4 == 0.
	a.SetPortAttached(1, true)
	sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
	a.writePHY(1, 31, 0xA610, 0x2858)
	if i, _ := lookup(a, macA, 1); i >= 0 {
		t.Fatalf("dynamic macA survived PHY power-down with LINKDOWN_AGEOUT=0 (slot %d)", i)
	}
	a.writePHY(1, 31, 0xA610, 0x2058)

	// Bit 4 == 1 disables link-down flush.
	a.Regs[RegL2Ctrl] |= L2CtrlLinkDownAgeoutDisBit
	sw.Ingress(1, eth(bcast, macA, -1, 0x0806))
	a.SetPortAttached(1, false)
	if i, _ := lookup(a, macA, 1); i < 0 {
		t.Fatal("dynamic macA flushed despite RegL2Ctrl bit 4 = 1")
	}

	// LAG link-down behavior: keep dynamic entries while sibling member is up; flush on last member down.
	a.Regs[RegL2Ctrl] &^= L2CtrlLinkDownAgeoutDisBit
	a.SetPortAttached(1, true)
	a.Regs[RegTrkMbrCtrl] = (1 << 1) | (1 << 2)
	sw.Ingress(1, eth(bcast, macB, -1, 0x0806))
	a.SetPortAttached(1, false)
	if i, _ := lookup(a, macB, 1); i < 0 {
		t.Fatal("LAG dynamic macB flushed while sibling port 2 remained up")
	}
	a.SetPortAttached(2, false)
	if i, _ := lookup(a, macB, 1); i >= 0 {
		t.Fatal("LAG dynamic macB survived after last LAG member went down")
	}
}

func TestSwitchVID0Type(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	a.VLANTable[0] = (1 << 25) | (1 << 1) | (1 << 2) | (1 << 9)
	a.Regs[RegVLANPortPVID] = 0x005005
	a.VLANTable[5] = (1 << 25) | (1 << 1) | (1 << 2) | (1 << 9)

	prio := eth(bcast, macA, 0xA000, 0x0806)
	// VID0_TYPE=0: priority-tagged behaves as untagged (PVID=5, taggedVID=false).
	a.Regs[RegVLANPortAFT] = uint32(fabric.AcceptTaggedOnly) << 2
	if out := sw.Ingress(1, prio); out != nil {
		t.Fatalf("VID0_TYPE=0 TaggedOnly accepted priority-tagged frame: %+v", out)
	}
	a.Regs[RegVLANPortAFT] = uint32(fabric.AcceptUntaggedOnly) << 2
	if out := sw.Ingress(1, prio); len(out) == 0 {
		t.Fatal("VID0_TYPE=0 UntaggedOnly dropped priority-tagged frame")
	}
	if _, p := lookup(a, macA, 5); p != 1 {
		t.Fatalf("VID0_TYPE=0 did not learn under PVID 5 (port %d)", p)
	}

	// VID0_TYPE=1: priority-tagged behaves as tagged VID 0 (taggedVID=true).
	a.Regs[RegVLANCtrl] |= VLANCtrlVID0TypeBit
	if out := sw.Ingress(1, prio); out != nil {
		t.Fatalf("VID0_TYPE=1 UntaggedOnly accepted priority-tagged frame: %+v", out)
	}
	a.Regs[RegVLANPortAFT] = uint32(fabric.AcceptTaggedOnly) << 2
	out := sw.Ingress(1, prio)
	if len(out) == 0 {
		t.Fatal("VID0_TYPE=1 TaggedOnly dropped priority-tagged frame")
	}
	if got := tagOf(egressTo(t, out, 2).Frame); got != 0xA000 {
		t.Fatalf("VID0_TYPE=1 tagged egress TCI = 0x%04X, want 0xA000", got)
	}
	if _, p := lookup(a, macA, 0); p != 1 {
		t.Fatalf("VID0_TYPE=1 did not learn under VID 0 (port %d)", p)
	}
}

func TestSwitchL2SVLAndBit29(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}
	allMbr := uint32(0x3FF)
	// VLAN 10 & 20 share FID=3 with SVL (bit 25 = 0); VLAN 30 has FID=4 (SVL); VLAN 40 has IVL (bit 25 = 1).
	a.VLANTable[10] = (3 << 20) | allMbr
	a.VLANTable[20] = (3 << 20) | allMbr
	a.VLANTable[30] = (4 << 20) | allMbr
	a.VLANTable[40] = VLANTableIVLBit | (3 << 20) | allMbr

	// Learn macA on port 1 in SVL VLAN 10 (FID 3).
	sw.Ingress(1, eth(bcast, macA, 10, 0x0806))
	svlKey := EncodeL2UnicastSVL(macA, 3, 0, false, 0)
	if idx := a.findL2(svlKey[0], svlKey[1]); idx < 0 || a.L2Table[idx][1]&L2Word1IVLBit != 0 {
		t.Fatalf("SVL learning did not write bit29=0 entry: idx=%d rec=%08X", idx, a.L2Table[max(0, idx)])
	}
	if idx, p := lookup(a, macA, 10); idx >= 0 {
		t.Fatalf("IVL lookup unexpectedly matched SVL entry at idx=%d on port %d", idx, p)
	}

	// Unicast to macA in VLAN 20 (same FID 3, SVL) forwards directly to port 1 without flooding.
	if got := egressMask(sw.Ingress(2, eth(macA, macB, 20, 0x0800))); got != 1<<1 {
		t.Fatalf("SVL unicast across VLAN 10->20 (FID 3) = 0x%03X, want port 1 only", got)
	}
	// Different FID (VLAN 30, FID 4) and IVL VLAN (VLAN 40) miss FID 3's SVL entry and flood to all other VLAN members.
	wantFlood := uint16(allMbr) &^ (1 << 2)
	if got := egressMask(sw.Ingress(2, eth(macA, macB, 30, 0x0800))); got != wantFlood {
		t.Fatalf("FID 4 VLAN 30 egress = 0x%03X, want unknown-unicast flood 0x%03X", got, wantFlood)
	}
	if got := egressMask(sw.Ingress(2, eth(macA, macB, 40, 0x0800))); got != wantFlood {
		t.Fatalf("IVL VLAN 40 egress = 0x%03X, want unknown-unicast flood 0x%03X", got, wantFlood)
	}

	// LUT read method 0 (including nonzero bits [27:20] on SVL key), method 1, method 3, and method 7.
	svlIdx := a.findL2(svlKey[0], svlKey[1])
	a.Regs[RegTblDataInA] = svlKey[0]
	a.Regs[RegTblDataInB] = svlKey[1] | (0x10 << 16) // upper bits [27:20] ignored for SVL
	if out := readL2(a, 0, 0); out&(1<<12) == 0 || int(out&0xFFF) != svlIdx {
		t.Fatalf("SVL method 0 lookup = 0x%08X, want hit at %d", out, svlIdx)
	}
	if out := readL2(a, 1, uint32(svlIdx)); out&(1<<12) == 0 || int(out&0xFFF) != svlIdx {
		t.Fatalf("SVL method 1 lookup = 0x%08X, want hit at %d", out, svlIdx)
	}
	if out := readL2(a, 3, uint32(svlIdx)); out&(1<<12) == 0 || int(out&0xFFF) != svlIdx {
		t.Fatalf("SVL method 3 (NEXT_L2UC) = 0x%08X, want hit at %d", out, svlIdx)
	}
	a.Regs[RegTblData0] = (7 << 14) | (1 << TblData0PortNumShift)
	a.WriteReg(RegTblCtrl, tblCmd(uint32(svlIdx), 0x04, false))
	if out := a.Regs[RegTblData0]; out&(1<<12) == 0 || int(out&0xFFF) != svlIdx {
		t.Fatalf("SVL method 7 (SPA=1) = 0x%08X, want hit at %d", out, svlIdx)
	}

	// SVL L2MC entry (bit 29 = 0) is valid even with mask = 0 (dropping instead of flooding), forwards via Switch, and walks via methods 4 and 6.
	group := [6]byte{0x01, 0x00, 0x5E, 0x11, 0x22, 0x33}
	groupZero := [6]byte{0x01, 0x00, 0x5E, 0x11, 0x22, 0x34}
	groupUnknown := [6]byte{0x01, 0x00, 0x5E, 0x11, 0x22, 0x35}
	mcZero := EncodeL2Multicast(groupZero, 0, 3, false, 0)
	mcZeroIdx := writeL2(t, a, 0, mcZero)
	if out := readL2(a, 1, uint32(mcZeroIdx)); out&(1<<12) == 0 {
		t.Fatalf("SVL L2MC (bit29=0, mask=0) invalid on method 1: 0x%08X", out)
	}
	wantMCFlood := uint16(allMbr) &^ (1 << 1)
	if got := egressMask(sw.Ingress(1, eth(groupUnknown, macA, 20, 0x0800))); got != wantMCFlood {
		t.Fatalf("unknown multicast in VLAN 20 egress = 0x%03X, want flood 0x%03X", got, wantMCFlood)
	}
	if out := sw.Ingress(1, eth(groupZero, macA, 20, 0x0800)); len(out) != 0 {
		t.Fatalf("SVL L2MC (bit29=0, mask=0) in VLAN 20 egressed %+v, want drop (no flood fallback)", out)
	}
	mcRec := EncodeL2Multicast(group, 0, 3, false, (1<<5)|(1<<6))
	mcIdx := writeL2(t, a, 0, mcRec)
	if got := egressMask(sw.Ingress(1, eth(group, macA, 20, 0x0800))); got != (1<<5)|(1<<6) {
		t.Fatalf("SVL L2MC forward in VLAN 20 (FID 3) = 0x%03X, want 0x060", got)
	}
	if out := readL2(a, 4, uint32(mcIdx)); out&(1<<12) == 0 || out&0xFFF != mcIdx {
		t.Fatalf("SVL L2MC method 4 = 0x%08X, want hit at %d", out, mcIdx)
	}
	if out := readL2(a, 6, uint32(mcIdx)); out&(1<<12) == 0 || out&0xFFF != mcIdx {
		t.Fatalf("SVL L2MC method 6 = 0x%08X, want hit at %d", out, mcIdx)
	}

	// FlushByVID skips SVL entries; FlushByFID removes them.
	a.Regs[RegL2FlushMode] = 1 // ByPortVID
	a.Regs[RegL2FlushXID] = 3
	a.WriteReg(RegL2FlushCtrl, 0x10000|(1<<1))
	if !a.isL2EntryValid(svlIdx) {
		t.Fatal("FlushByVID removed SVL entry")
	}
	a.Regs[RegL2FlushMode] = 2 // ByPortFID
	a.Regs[RegL2FlushXID] = 3 << 16
	a.WriteReg(RegL2FlushCtrl, 0x10000|(1<<1))
	if a.isL2EntryValid(svlIdx) {
		t.Fatal("FlushByFID did not remove SVL entry")
	}
}
