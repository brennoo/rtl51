package machine

import (
	"bytes"
	"encoding/binary"
	"hash"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func minimalLoopImage() []byte {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	// NOP; SJMP $-2 (keeps CPU.Cycles odd across steps)
	copy(raw[2:], []byte{0x00, 0x80, 0xFE})
	return raw
}

func TestConfigPrecedenceAndErrors(t *testing.T) {
	raw := minimalLoopImage()

	// 1. Unknown family fails loudly instead of silently picking a fallback.
	if _, err := New(raw, firmware.ImageInfo{}, Options{}); err == nil {
		t.Fatal("New with empty/unknown family succeeded, want error")
	}
	if _, err := New(raw, firmware.ImageInfo{ChipFamily: "unknown"}, Options{}); err == nil {
		t.Fatal("New with unknown ChipFamily succeeded, want error")
	}

	// 2. Options.PortMap > Options.Board > firmware.ResolveBoard > chip default.
	overrideBoard := board.Profile{
		Name:        "override-board",
		Family:      chip.FamilyRTL837x,
		FrontToChip: []uint8{8, 7, 6, 5},
	}
	fwInfo := firmware.ImageInfo{
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8372,
		BoardName:      "fw-board",
		BoardPortMap:   []uint8{3, 4, 5, 6},
	}

	mPortMap, err := New(raw, fwInfo, Options{
		Board:   &overrideBoard,
		PortMap: "4,5,6",
	})
	if err != nil {
		t.Fatalf("New(PortMap): %v", err)
	}
	if got := mPortMap.BoardProfile(); got.Name != "custom" || !slices.Equal(got.FrontToChip, []uint8{4, 5, 6}) {
		t.Fatalf("PortMap precedence failed: got %+v", got)
	}
	// Caller mutating returned BoardProfile must not mutate Machine's stored profile.
	cloned := mPortMap.BoardProfile()
	cloned.FrontToChip[0] = 99
	if mPortMap.BoardProfile().FrontToChip[0] != 4 {
		t.Fatal("mutating BoardProfile() leaked into Machine")
	}

	// Invalid PortMap fails loudly even if Board and firmware are valid.
	if _, err := New(raw, fwInfo, Options{Board: &overrideBoard, PortMap: "0,4,5"}); err == nil {
		t.Fatal("invalid RTL8372 PortMap succeeded, want error")
	}

	mBoard, err := New(raw, fwInfo, Options{Board: &overrideBoard})
	if err != nil {
		t.Fatalf("New(Board): %v", err)
	}
	if got := mBoard.BoardProfile(); got.Name != "override-board" || !slices.Equal(got.FrontToChip, []uint8{8, 7, 6, 5}) {
		t.Fatalf("Board precedence failed: got %+v", got)
	}

	mFW, err := New(raw, fwInfo, Options{})
	if err != nil {
		t.Fatalf("New(firmware board): %v", err)
	}
	if got := mFW.BoardProfile(); got.Name != "fw-board" || !slices.Equal(got.FrontToChip, []uint8{3, 4, 5, 6}) {
		t.Fatalf("firmware board precedence failed: got %+v", got)
	}

	mDefault, err := New(raw, firmware.ImageInfo{
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8372,
	}, Options{})
	if err != nil {
		t.Fatalf("New(chip default): %v", err)
	}
	if got := mDefault.BoardProfile(); got.Name != board.HRUI4GT2SFP.Name {
		t.Fatalf("chip default = %q, want %q", got.Name, board.HRUI4GT2SFP.Name)
	}

	// 3. Options.ChipFamily + Options.ChipID override ImageInfo.
	mOverrideFam, err := New(raw, firmware.ImageInfo{ChipFamily: chip.FamilyRTL837x}, Options{
		ChipFamily: chip.FamilyRTL8367,
		ChipID:     uint32(chip.IDRTL8367C),
	})
	if err != nil {
		t.Fatalf("New(ChipFamily override): %v", err)
	}
	if topo := mOverrideFam.Fabric.Topology(); topo.Family != chip.FamilyRTL8367 || topo.ChipID != uint32(chip.IDRTL8367C) {
		t.Fatalf("topology override = %+v", topo)
	}
	if got := mOverrideFam.BoardProfile(); got.Name != board.TPLink5GT.Name {
		t.Fatalf("RTL8367C default board = %q, want %q", got.Name, board.TPLink5GT.Name)
	}
}

func TestSecondTicksOnEveryPeriodBoundary(t *testing.T) {
	m, err := New(minimalLoopImage(), firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f := m.Fabric.(*rtl837x.Fabric)
	a := f.ASIC
	a.Regs[rtl837x.RegL2AgeCtrl] = 1
	rec := rtl837x.EncodeL2Unicast([6]byte{2, 0, 0, 0, 0, 1}, 1, 2, false, 7)
	a.Regs[rtl837x.RegTblDataInA], a.Regs[rtl837x.RegTblDataInB], a.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
	idx := a.Regs[rtl837x.RegTblData0] & 0x0FFF

	const periods = 3
	for m.Cycles() < periods*rtl837x.CyclesPerSecond {
		m.StepBatch(100_000)
	}
	want := 7 - uint32(m.Cycles()/rtl837x.CyclesPerSecond)
	if got := (a.L2Table[idx][2] >> 2) & 0x07; got != want {
		t.Fatalf("L2 entry age = %d after %d cycles, want %d", got, m.Cycles(), want)
	}
	if got := a.Regs[rtl837x.RegSecCounter]; got != 0 {
		t.Fatalf("RegSecCounter = %d, want 0: only firmware writes it", got)
	}
}

type fakeClockFabric struct {
	cps         uint64
	secondTicks int
	cpuPort     uint8
	onReset     func()
}

func (f *fakeClockFabric) Topology() fabric.Topology {
	return fabric.Topology{Family: "fake", NumChipPorts: 4, CPUPort: f.cpuPort, FrontPortMask: 0x7}
}
func (f *fakeClockFabric) AttachCPU(*mcs51.CPU)     {}
func (f *fakeClockFabric) PumpIRQ(*mcs51.CPU)       {}
func (f *fakeClockFabric) CyclesPerSecond() uint64  { return f.cps }
func (f *fakeClockFabric) SecondTick() []soc.Egress { f.secondTicks++; return nil }
func (f *fakeClockFabric) Reset() {
	if f.onReset != nil {
		f.onReset()
	}
}
func (f *fakeClockFabric) SetPortAttached(uint8, bool)                 {}
func (f *fakeClockFabric) SetPortSpeed(uint8, soc.PortSpeed)           {}
func (f *fakeClockFabric) PortAttachedMask() uint16                    { return 0 }
func (f *fakeClockFabric) LinkUpMask() uint16                          { return 1 << 3 }
func (f *fakeClockFabric) AdminEnabledMask() uint16                    { return 0xF }
func (f *fakeClockFabric) IngressActive(uint8) bool                    { return true }
func (f *fakeClockFabric) Ingress(uint8, []byte) []soc.Egress          { return nil }
func (f *fakeClockFabric) CPUTX([]byte, soc.CPUTag, bool) []soc.Egress { return nil }
func (f *fakeClockFabric) InjectCPURX([]byte, uint8, uint8) bool       { return true }
func (f *fakeClockFabric) CPURXTagged(uint8) bool                      { return true }
func (f *fakeClockFabric) SwitchMAC() [6]byte                          { return [6]byte{} }
func (f *fakeClockFabric) SetSwitchMAC([6]byte)                        {}
func (f *fakeClockFabric) CountTX(uint8, []byte)                       {}
func (f *fakeClockFabric) CountRXDrop(uint8)                           {}
func (f *fakeClockFabric) CountTXDrop(uint8)                           {}
func (f *fakeClockFabric) WriteStateHash(hash.Hash)                    {}
func (f *fakeClockFabric) Snapshot() fabric.Snapshot                   { return nil }
func (f *fakeClockFabric) Restore(fabric.Snapshot) error               { return nil }

func TestDynamicClockFractionalAccumulator(t *testing.T) {
	// NOP; NOP; SJMP $-2 -> cycles per Step() = 1, 1, 3 (or simple NOP loop: 0x00, 0x00, ...).
	raw := bytes.Repeat([]byte{0x00}, 0x80000) // all NOPs so each CPU.Step() takes 1 cycle
	raw[0], raw[1] = 0x00, 0x40
	fc := soc.NewFlashController(soc.FlashMedia{Data: raw})
	banker := soc.NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	fake := &fakeClockFabric{cps: 100, cpuPort: 3}
	m := &Machine{
		CPU:     cpu,
		Flash:   fc,
		Banker:  banker,
		UART:    soc.NewUARTConsole(nil),
		ports:   soc.NewPortMux(4, 3),
		Fabric:  fake,
		secRate: fake.CyclesPerSecond(),
	}

	// Half a second at 100 cycles/s (50 cycles -> 0 ticks), then switch to 200 cycles/s
	// and step 100 cycles (another 0.5 s -> should total exactly 1 tick).
	m.StepBatch(50)
	if fake.secondTicks != 0 {
		t.Fatalf("after 0.5 s: secondTicks = %d, want 0", fake.secondTicks)
	}
	fake.cps = 200
	m.StepBatch(100)
	if fake.secondTicks != 1 {
		t.Fatalf("after 0.5s@100Hz + 0.5s@200Hz: secondTicks = %d, want 1", fake.secondTicks)
	}

	// Drop to 40 cycles/s and step 120 cycles -> +3 ticks (total 4).
	fake.cps = 40
	m.StepBatch(120)
	if fake.secondTicks != 4 {
		t.Fatalf("after +3.0s@40Hz: secondTicks = %d, want 4", fake.secondTicks)
	}

	// Soft reset resets fractional accumulator.
	fake.cps = 100
	m.StepBatch(90) // 0.9 s accumulated
	m.softReset()
	m.StepBatch(20) // only 0.2 s since reset -> must NOT tick prematurely
	if fake.secondTicks != 4 {
		t.Fatalf("after softReset + 0.2s: secondTicks = %d, want 4", fake.secondTicks)
	}
}

func TestCPURXOverflowCountsTXDropAcrossFamilies(t *testing.T) {
	frame := bytes.Repeat([]byte{0xFF}, 60)
	copy(frame[6:12], []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
	frame[12], frame[13] = 0x08, 0x06

	t.Run("rtl837x", func(t *testing.T) {
		m, err := New(minimalLoopImage(), firmware.ImageInfo{
			Kind:           firmware.ImageKindFullUnmanaged,
			ChipFamily:     chip.FamilyRTL837x,
			ExpectedChipID: chip.IDRTL8373,
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		f := m.Fabric.(*rtl837x.Fabric)
		f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= rtl837x.NICRXCtrlEnBit
		cpuPort := m.CPUPort()
		limit := soc.MaxNICRXQueueDepth - soc.NICRXControlHeadroom
		for range limit + 3 {
			m.routeEgressLocked([]soc.Egress{{Port: cpuPort, SrcPort: 1, Frame: frame}})
		}
		if got := f.ASIC.MIB[cpuPort][rtl837x.MIBTxGoodCnt]; got != uint64(limit) {
			t.Fatalf("RTL837x CPU MIBTxGoodCnt = %d, want %d", got, limit)
		}
		if got := f.ASIC.MIB[cpuPort][rtl837x.MIBOutDiscards] >> 32; got != 3 {
			t.Fatalf("RTL837x CPU ifOutDiscards = %d, want 3", got)
		}
	})

	t.Run("rtl8367", func(t *testing.T) {
		m, err := New(minimalLoopImage(), firmware.ImageInfo{
			Profile:        firmware.ProfileTPLinkEasySmart,
			Kind:           firmware.ImageKindFullManaged,
			ChipFamily:     chip.FamilyRTL8367,
			ExpectedChipID: uint32(chip.IDRTL8367C),
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		f := m.Fabric.(*rtl8367.Fabric)
		cpuPort := m.CPUPort()
		limit := soc.MaxNICRXQueueDepth - soc.NICRXControlHeadroom
		for range limit + 2 {
			m.routeEgressLocked([]soc.Egress{{Port: cpuPort, SrcPort: 0, Frame: frame}})
		}
		if got := f.ASIC.ReadMIB32(cpuPort, rtl8367.MIBOffIfOutBroadcastPkts); got != uint32(limit) {
			t.Fatalf("RTL8367 CPU ifOutBroadcastPkts = %d, want %d", got, limit)
		}
		if got := f.ASIC.ReadMIB32(cpuPort, rtl8367.MIBOffIfOutDiscards); got != 2 {
			t.Fatalf("RTL8367 CPU ifOutDiscards = %d, want 2", got)
		}
	})
}

func TestNewWithMACOverrideOption(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	info := firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}
	mac, _ := net.ParseMAC("02:11:22:33:44:55")
	if _, err := New(raw, info, Options{MAC: mac}); err == nil || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("expected unmanaged MAC override error, got %v", err)
	}
}

func TestResolveBoardUnknownModelFallsBackToFamilyDefault(t *testing.T) {
	raw := minimalLoopImage()

	m837x, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{ChipID: 0x83790000})
	if err != nil {
		t.Fatalf("New(RTL837x unknown model): %v", err)
	}
	if got := m837x.BoardProfile(); got.Name != board.HRUI8GT1SFP.Name || !slices.Equal(got.FrontToChip, board.HRUI8GT1SFP.FrontToChip) {
		t.Fatalf("RTL837x fallback board = %+v, want %+v", got, board.HRUI8GT1SFP)
	}

	m8367, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL8367,
	}, Options{ChipID: 0x9999})
	if err != nil {
		t.Fatalf("New(RTL8367 unknown model): %v", err)
	}
	if got := m8367.BoardProfile(); got.Name != board.TPLink8GT.Name || !slices.Equal(got.FrontToChip, board.TPLink8GT.FrontToChip) {
		t.Fatalf("RTL8367 fallback board = %+v, want %+v", got, board.TPLink8GT)
	}

	if _, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.Family("rtl9999"),
	}, Options{}); err == nil || !strings.Contains(err.Error(), "unsupported chip family") {
		t.Fatalf("expected unsupported chip family error, got %v", err)
	}
}

func TestMachineWiringTracerAndUnsupportedTracker(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceReg|soc.TraceFlash|soc.TraceReset, soc.TraceText)
	tracker := soc.NewUnsupportedTracker(nil)

	// Program:
	// - Issue an unhandled flash command (TCONF=0x18, CMD=0x99) at PC=0x0010 -> UnsupportedTracker + TraceFlash
	// - Trigger RTL837x soft reset via RegReset (0x0024 = 0x00000001) -> TraceReg + TraceReset
	raw := minimalLoopImage()
	raw[2+0x0010], raw[2+0x0011], raw[2+0x0012] = 0x75, soc.SFR_FLASH_TCONF, 0x18 // MOV 0x9E, #0x18
	raw[2+0x0013], raw[2+0x0014], raw[2+0x0015] = 0x75, soc.SFR_FLASH_CMD, 0x99   // MOV 0xB2, #0x99
	raw[2+0x0016], raw[2+0x0017], raw[2+0x0018] = 0x75, soc.SFR_FLASH_EXEC, 0x04  // MOV 0x80, #0x04
	raw[2+0x0019], raw[2+0x001A], raw[2+0x001B] = 0x75, soc.SFR_REG_ADDRH, 0x00   // MOV 0xA2, #0x00
	raw[2+0x001C], raw[2+0x001D], raw[2+0x001E] = 0x75, soc.SFR_REG_ADDRL, 0x24   // MOV 0xA3, #0x24
	raw[2+0x001F], raw[2+0x0020], raw[2+0x0021] = 0x75, soc.SFR_DATA_0, 0x01      // MOV 0xA7, #0x01
	raw[2+0x0022], raw[2+0x0023], raw[2+0x0024] = 0x75, soc.SFR_EXEC_GO, 0x03     // MOV 0xA0, #0x03 (ExecWriteReg)
	raw[2+0x0025], raw[2+0x0026] = 0x80, 0xFE                                     // SJMP $

	m, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{
		Tracer:      tr,
		Unsupported: tracker,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.CPU.PC = 0x0010
	m.StepBatch(8)

	if m.ResetCount() != 1 {
		t.Fatalf("ResetCount = %d, want 1", m.ResetCount())
	}
	snap := tracker.Snapshot()
	if len(snap) != 1 || snap[0].Subsystem != "spi-flash" || snap[0].Count != 1 {
		t.Fatalf("UnsupportedTracker Snapshot = %+v", snap)
	}
	out := traceBuf.String()
	for _, want := range []string{"[flash]", "[reg]", "write reg32 addr=0x24 val=0x1", "[reset]", "soft-reset rtl837x reset_count=1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("trace output missing %q:\n%s", want, out)
		}
	}
}

func TestFabricSetTracerPostAttach(t *testing.T) {
	for _, fam := range []chip.Family{chip.FamilyRTL837x, chip.FamilyRTL8367} {
		t.Run(string(fam), func(t *testing.T) {
			raw := minimalLoopImage()
			m, err := New(raw, firmware.ImageInfo{
				Kind:       firmware.ImageKindFullUnmanaged,
				ChipFamily: fam,
			}, Options{})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			var buf bytes.Buffer
			tr := soc.NewTracer(&buf, soc.TraceReg, soc.TraceText)
			m.Fabric.(soc.Traceable).SetTracer(tr)

			m.CPU.SetRawSFR(soc.SFR_REG_ADDRH, 0x13)
			m.CPU.SetRawSFR(soc.SFR_REG_ADDRL, 0x00)
			m.CPU.WriteDirect(soc.SFR_EXEC_GO, soc.ExecReadReg)
			if buf.Len() == 0 || !strings.Contains(buf.String(), "[reg]") {
				t.Fatalf("SetTracer post-attach produced no TraceReg output: %q", buf.String())
			}

			m.Fabric.(soc.Traceable).SetTracer(nil)
			buf.Reset()
			m.CPU.WriteDirect(soc.SFR_EXEC_GO, soc.ExecReadReg)
			if buf.Len() != 0 {
				t.Fatalf("SetTracer(nil) still emitted trace output: %q", buf.String())
			}
		})
	}
}

func TestMachineCPUUnsupportedWiring(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	raw := minimalLoopImage()
	prog := []byte{
		0x75, mcs51.SFR_SPC_FNC, 0x01, // MOV SPC_FNC, #0x01 (WRS)
		0x75, mcs51.SFR_SCON1, 0x80, // MOV SCON1, #0x80
		0x75, mcs51.SFR_SBUF1, 0x55, // MOV SBUF1, #0x55
		0x75, mcs51.SFR_EICON, 0x20, // MOV EICON, #0x20 (EPFI)
		0x80, 0xFE, // SJMP $
	}
	copy(raw[2+0x0010:], prog)

	m, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{
		Unsupported: tracker,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.CPU.PC = 0x0010
	m.StepBatch(8)

	snap := tracker.Snapshot()
	got := make(map[string]soc.UnsupportedEvent, len(snap))
	for _, ev := range snap {
		got[ev.Subsystem+":"+ev.Key] = ev
	}
	for _, key := range []string{"dw8051:spc-fnc", "dw8051:sbuf1"} {
		ev, ok := got[key]
		if !ok {
			t.Fatalf("missing CPU unsupported event %q; snapshot=%+v", key, snap)
		}
		if !ev.HasCPU || ev.FirstPC < 0x0010 {
			t.Fatalf("event %q missing CPU context: %+v", key, ev)
		}
	}
	for _, modeled := range []string{"dw8051:scon1", "dw8051:eicon"} {
		if _, ok := got[modeled]; ok {
			t.Fatalf("modeled DW8051 feature %q unexpectedly reported unsupported: %+v", modeled, snap)
		}
	}
}

func TestRTL837xDynamicClockReg6040AgingAndReset(t *testing.T) {
	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceReg, soc.TraceText)

	raw := minimalLoopImage()
	// At PC=0x0010, write 0x00001031 (bits 5:4 = 3 -> 20.8 MHz) to RegClkCtrl (0x6040), then loop at 0x0000.
	prog := []byte{
		0x75, soc.SFR_REG_ADDRH, 0x60,
		0x75, soc.SFR_REG_ADDRL, 0x40,
		0x75, soc.SFR_DATA_24, 0x00,
		0x75, soc.SFR_DATA_16, 0x00,
		0x75, soc.SFR_DATA_8, 0x10,
		0x75, soc.SFR_DATA_0, 0x31,
		0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
		0x02, 0x00, 0x00, // LJMP 0x0000
	}
	copy(raw[2+0x0010:], prog)

	m, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{Tracer: tr})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if m.CyclesPerSecond() != rtl837x.CyclesPerSecond {
		t.Fatalf("initial CyclesPerSecond = %d, want %d", m.CyclesPerSecond(), rtl837x.CyclesPerSecond)
	}

	m.CPU.PC = 0x0010
	m.StepBatch(32)
	const cps20M8 = 5_200_000
	if got := m.CyclesPerSecond(); got != cps20M8 {
		t.Fatalf("after 0x6040=0x1031 CyclesPerSecond = %d, want %d", got, cps20M8)
	}
	out := traceBuf.String()
	if !strings.Contains(out, "addr=0x6040") || !strings.Contains(out, "rtl837x-clk") || !strings.Contains(out, "20800000Hz") {
		t.Fatalf("trace output missing 0x6040 clock transition:\n%s", out)
	}

	// Verify 1 Hz L2 aging tracks the 5.2M cycles/s rate instead of 31.25M.
	f := m.Fabric.(*rtl837x.Fabric)
	a := f.ASIC
	a.Regs[rtl837x.RegL2AgeCtrl] = 1
	rec := rtl837x.EncodeL2Unicast([6]byte{2, 0, 0, 0, 0, 1}, 1, 2, false, 7)
	a.Regs[rtl837x.RegTblDataInA], a.Regs[rtl837x.RegTblDataInB], a.Regs[rtl837x.RegTblDataInC] = rec[0], rec[1], rec[2]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
	idx := a.Regs[rtl837x.RegTblData0] & 0x0FFF

	base := m.Cycles()
	for m.Cycles()-base < cps20M8 {
		m.StepBatch(100_000)
	}
	if got := (a.L2Table[idx][2] >> 2) & 0x07; got != 6 {
		t.Fatalf("L2 entry age after 5.2M cycles @20.8MHz = %d, want 6", got)
	}

	// Soft reset restores default 125 MHz clock.
	a.WriteReg(rtl837x.RegReset, rtl837x.ResetChipBit)
	if got := m.CyclesPerSecond(); got != rtl837x.CyclesPerSecond {
		t.Fatalf("after soft reset CyclesPerSecond = %d, want %d", got, rtl837x.CyclesPerSecond)
	}
}

func TestRTL837xEX0LinkInterruptManagedVsUnmanaged(t *testing.T) {
	buildImage := func(enableEX0 bool) []byte {
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		// 0x0000: LJMP 0x0020
		copy(raw[2+0x0000:], []byte{0x02, 0x00, 0x20})
		// 0x0003 (VecExt0): INC IRAM[0x1D]; RETI
		copy(raw[2+0x0003:], []byte{0x05, 0x1D, 0x32})

		ieVal := byte(0x80) // EA=1, EX0=0
		if enableEX0 {
			ieVal = 0x81 // EA=1, EX0=1
		}
		initProg := []byte{
			// 0x5F84 = 0x42
			0x75, soc.SFR_REG_ADDRH, 0x5F,
			0x75, soc.SFR_REG_ADDRL, 0x84,
			0x75, soc.SFR_DATA_8, 0x00,
			0x75, soc.SFR_DATA_0, 0x42,
			0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
			// 0x5F34 = 0x03FF
			0x75, soc.SFR_REG_ADDRL, 0x34,
			0x75, soc.SFR_DATA_8, 0x03,
			0x75, soc.SFR_DATA_0, 0xFF,
			0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
			0xD2, 0x88, // SETB IT0 (edge-sensitive)
			0x75, mcs51.SFR_IE, ieVal,
			0x80, 0xFE, // SJMP $
		}
		copy(raw[2+0x0020:], initProg)
		return raw
	}

	t.Run("unmanaged_edge_fires_once_per_link_event", func(t *testing.T) {
		var traceBuf bytes.Buffer
		tr := soc.NewTracer(&traceBuf, soc.TraceIRQ, soc.TraceText)
		m, err := New(buildImage(true), firmware.ImageInfo{
			Kind:       firmware.ImageKindFullUnmanaged,
			ChipFamily: chip.FamilyRTL837x,
		}, Options{Tracer: tr})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		m.StepBatch(64)
		if m.CPU.IRAM[0x1D] != 0 {
			t.Fatalf("spurious EX0 before attach: IRAM[0x1D]=%d", m.CPU.IRAM[0x1D])
		}

		m.Attach(1)
		m.StepBatch(32)
		if got := m.CPU.IRAM[0x1D]; got != 1 {
			t.Fatalf("after Attach(1) IRAM[0x1D] = %d, want 1", got)
		}
		if !strings.Contains(traceBuf.String(), "assert rtl837x-link") {
			t.Fatalf("missing EX0 TraceIRQ event: %q", traceBuf.String())
		}
		// Must not re-trigger without another link transition.
		m.StepBatch(128)
		if got := m.CPU.IRAM[0x1D]; got != 1 {
			t.Fatalf("EX0 stormed: IRAM[0x1D] = %d, want 1", got)
		}
	})

	t.Run("managed_clr_ex0_latches_status_without_vectoring", func(t *testing.T) {
		m, err := New(buildImage(false), firmware.ImageInfo{
			Profile:    firmware.ProfileRealtekOEM,
			Kind:       firmware.ImageKindFullManaged,
			ChipFamily: chip.FamilyRTL837x,
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		m.StepBatch(64)
		m.Attach(2)
		m.StepBatch(64)
		if got := m.CPU.IRAM[0x1D]; got != 0 {
			t.Fatalf("managed CLR EX0 vectored to VecExt0: IRAM[0x1D]=%d", got)
		}
		a := m.Fabric.(*rtl837x.Fabric).ASIC
		if a.ReadReg(rtl837x.RegIntrLinkSts)&(1<<2) == 0 {
			t.Fatalf("RegIntrLinkSts did not latch bit 2: 0x%03X", a.ReadReg(rtl837x.RegIntrLinkSts))
		}
	})

	t.Run("swtg118as_unmanaged_live_attach", func(t *testing.T) {
		if testing.Short() {
			t.Skip("boots firmware")
		}
		m, _ := newFirmwareMachine(t, "../../firmwares/SWTG118AS-v1.0-unmanaged.bin")
		a := m.Fabric.(*rtl837x.Fabric).ASIC
		for range 50 {
			m.StepBatch(10_000)
			if a.ReadReg(rtl837x.RegIntrGlbCtrl) == 0x42 &&
				a.ReadReg(rtl837x.RegIntrLinkMask) == 0x03FF &&
				(m.CPU.RawSFR(mcs51.SFR_IE)&0x01) != 0 {
				break
			}
		}
		if a.ReadReg(rtl837x.RegIntrGlbCtrl) != 0x42 || a.ReadReg(rtl837x.RegIntrLinkMask) != 0x03FF || (m.CPU.RawSFR(mcs51.SFR_IE)&0x01) == 0 {
			t.Fatalf("unmanaged init did not arm EX0: 5F84=0x%X 5F34=0x%X IE=0x%02X",
				a.ReadReg(rtl837x.RegIntrGlbCtrl), a.ReadReg(rtl837x.RegIntrLinkMask), m.CPU.RawSFR(mcs51.SFR_IE))
		}
		if got := m.CPU.IRAM[0x1D]; got != 0 {
			t.Fatalf("pre-attach IRAM[0x1D] = %d, want 0", got)
		}

		m.Attach(1)
		m.StepBatch(10_000)
		if got := m.CPU.IRAM[0x1D]; got != 1 {
			t.Fatalf("post-Attach(1) IRAM[0x1D] = %d, want 1", got)
		}
	})
}

func TestStepBatchMultiSourceIRQArbitration(t *testing.T) {
	const (
		mainLoopAddr = 0x0080
		isrEX0Addr   = 0x0100
		isrET0Addr   = 0x0180
		isrEX1Addr   = 0x01C0
		isrES0Addr   = 0x0240

		logBase byte = 0x50

		slotEX0TCONBefore byte = 0x30
		slotEX0TCONAfter  byte = 0x31
		slotEX0SCON       byte = 0x32
		slotET0TCON       byte = 0x33
		slotEX1TCONBefore byte = 0x34
		slotEX1TCONAfter  byte = 0x35
		slotES0SCONBefore byte = 0x36
		slotES0SBUF       byte = 0x37
		slotES0SCONAfter  byte = 0x38
		slotES0TCON       byte = 0x39

		tagEX0Enter byte = 0x10
		tagEX0Exit  byte = 0x11
		tagET0Enter byte = 0x20
		tagET0Exit  byte = 0x21
		tagEX1Enter byte = 0x30
		tagEX1Exit  byte = 0x31
		tagES0Enter byte = 0x40
		tagES0Exit  byte = 0x41

		tconIE0 byte = 1 << 1
		tconIE1 byte = 1 << 3
		tconTR0 byte = 1 << 4
		tconTF0 byte = 1 << 5
		sconRI  byte = 1 << 0
	)

	type familySpec struct {
		name           string
		info           firmware.ImageInfo
		enablePeriphs  func(m *Machine)
		emitClearEX0   func(emit func(...byte))
		emitClearEX1   func(emit func(...byte))
		verifyCleanEnd func(t *testing.T, m *Machine)
	}

	writeReg32 := func(emit func(...byte), reg uint16, val uint32) {
		emit(
			0x75, soc.SFR_REG_ADDRH, byte(reg>>8),
			0x75, soc.SFR_REG_ADDRL, byte(reg),
			0x75, soc.SFR_DATA_24, byte(val>>24),
			0x75, soc.SFR_DATA_16, byte(val>>16),
			0x75, soc.SFR_DATA_8, byte(val>>8),
			0x75, soc.SFR_DATA_0, byte(val),
			0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
		)
	}
	writeReg16 := func(emit func(...byte), reg, val uint16) {
		emit(
			0x75, soc.SFR_REG_ADDRH, byte(reg>>8),
			0x75, soc.SFR_REG_ADDRL, byte(reg),
			0x75, soc.SFR_REG_WR_H, byte(val>>8),
			0x75, soc.SFR_REG_WR_L, byte(val),
			0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
		)
	}

	families := []familySpec{
		{
			name: "rtl837x",
			info: firmware.ImageInfo{
				Kind:           firmware.ImageKindFullUnmanaged,
				ChipFamily:     chip.FamilyRTL837x,
				ExpectedChipID: chip.IDRTL8373,
			},
			enablePeriphs: func(m *Machine) {
				a := m.Fabric.(*rtl837x.Fabric).ASIC
				a.VLANTable[0] = (1 << 1) | (1 << rtl837x.CPUPort)
				a.WriteReg(rtl837x.RegIntrGlbCtrl, 0x42)
				a.WriteReg(rtl837x.RegIntrLinkMask, rtl837x.IntrLinkPortMsk)
				a.Regs[rtl837x.RegNICRXCtrl] |= rtl837x.NICRXCtrlEnBit
				a.WriteReg(rtl837x.RegNICIntMsk, rtl837x.NICIntRXIE)
			},
			emitClearEX0: func(emit func(...byte)) {
				writeReg32(emit, rtl837x.RegIntrLinkSts, rtl837x.IntrLinkPortMsk)
			},
			emitClearEX1: func(emit func(...byte)) {
				writeReg32(emit, rtl837x.RegNICIntSts, rtl837x.NICIntRXIS)
				writeReg32(emit, rtl837x.RegNICRXCmd, 1)
			},
			verifyCleanEnd: func(t *testing.T, m *Machine) {
				t.Helper()
				f := m.Fabric.(*rtl837x.Fabric)
				a := f.ASIC
				if a.EX0Pending() {
					t.Fatal("RTL837x EX0Pending() = true after ISR")
				}
				if got := a.ReadReg(rtl837x.RegIntrLinkSts); got != 0 {
					t.Fatalf("RTL837x RegIntrLinkSts = 0x%X, want 0", got)
				}
				if got := f.NIC.Core().RXQueueLen(); got != 0 {
					t.Fatalf("RTL837x RXQueueLen = %d, want 0", got)
				}
				if got := a.ReadReg(rtl837x.RegNICIntSts); got != 0 {
					t.Fatalf("RTL837x RegNICIntSts = 0x%X, want 0", got)
				}
			},
		},
		{
			name: "rtl8367",
			info: firmware.ImageInfo{
				Profile:        firmware.ProfileTPLinkEasySmart,
				Kind:           firmware.ImageKindFullManaged,
				ChipFamily:     chip.FamilyRTL8367,
				ExpectedChipID: uint32(chip.IDRTL8370B),
			},
			enablePeriphs: func(m *Machine) {
				a := m.Fabric.(*rtl8367.Fabric).ASIC
				a.WriteReg16(rtl8367.RegIntrCtrl, rtl8367.IntrLinkChangeBit)
				a.WriteReg16(rtl8367.RegNICIMR, rtl8367.NICIntRXIE)
			},
			emitClearEX0: func(emit func(...byte)) {
				writeReg16(emit, rtl8367.RegIntrStatus, rtl8367.IntrLinkChangeBit)
			},
			emitClearEX1: func(emit func(...byte)) {
				writeReg16(emit, rtl8367.RegNICIMS, rtl8367.NICIntRXIS)
				writeReg16(emit, rtl8367.RegNICRXCMDR, 1)
			},
			verifyCleanEnd: func(t *testing.T, m *Machine) {
				t.Helper()
				f := m.Fabric.(*rtl8367.Fabric)
				a := f.ASIC
				if a.EX0Pending() {
					t.Fatal("RTL8367 EX0Pending() = true after ISR")
				}
				if got := a.ReadReg16(rtl8367.RegIntrStatus); got != 0 {
					t.Fatalf("RTL8367 RegIntrStatus = 0x%04X, want 0", got)
				}
				if got := f.NIC.Core().RXQueueLen(); got != 0 {
					t.Fatalf("RTL8367 RXQueueLen = %d, want 0", got)
				}
				if got := a.ReadReg16(rtl8367.RegNICIMS); got != 0 {
					t.Fatalf("RTL8367 RegNICIMS = 0x%04X, want 0", got)
				}
			},
		},
	}

	// Scenarios cover natural priority, high-priority simultaneous win, and edge-mode preemption.
	scenarios := []struct {
		name      string
		ip        byte
		it0       bool // TCON.0 (IT0): false = level-sensitive, true = edge-sensitive
		t0Init    uint16
		wantOrder []byte
	}{
		{
			name:   "natural_priority_level_ex0",
			ip:     0x00,
			it0:    false,
			t0Init: 0xFFFE,
			wantOrder: []byte{
				tagEX0Enter, tagEX0Exit,
				tagET0Enter, tagET0Exit,
				tagEX1Enter, tagEX1Exit,
				tagES0Enter, tagES0Exit,
			},
		},
		{
			name:   "high_priority_es0_wins_simultaneous",
			ip:     0x10, // PS0 = 1
			it0:    false,
			t0Init: 0xFFFE,
			wantOrder: []byte{
				tagES0Enter, tagES0Exit,
				tagEX0Enter, tagEX0Exit,
				tagET0Enter, tagET0Exit,
				tagEX1Enter, tagEX1Exit,
			},
		},
		{
			name: "high_priority_et0_preempts_edge_ex0",
			ip:   0x02, // PT0 = 1
			it0:  true,
			// 16-cycle window (SJMP 3 + LCALL 4 + LJMP 4 + MOV @R0 2 + INC R0 1 + 2 of MOV slotEX0TCONBefore, TCON);
			// must stay shorter than isrEX0's total cycle count so ET0 overflows and preempts mid-ISR.
			t0Init: 0xFFF0,
			wantOrder: []byte{
				tagEX0Enter,
				tagET0Enter, tagET0Exit,
				tagEX0Exit,
				tagEX1Enter, tagEX1Exit,
				tagES0Enter, tagES0Exit,
			},
		},
	}

	bcastARP := make([]byte, 60)
	copy(bcastARP[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(bcastARP[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	binary.BigEndian.PutUint16(bcastARP[12:14], 0x0806)

	buildImage := func(fam familySpec, ip byte, it0 bool) []byte {
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		put := func(addr uint16, code []byte) {
			copy(raw[2+int(addr):], code)
		}
		put(0x0000, []byte{0x02, 0x00, 0x60}) // LJMP init
		put(mcs51.VecExt0, []byte{0x02, byte(isrEX0Addr >> 8), byte(isrEX0Addr & 0xFF)})
		put(mcs51.VecTimer0, []byte{0x02, byte(isrET0Addr >> 8), byte(isrET0Addr & 0xFF)})
		put(mcs51.VecExt1, []byte{0x02, byte(isrEX1Addr >> 8), byte(isrEX1Addr & 0xFF)})
		put(mcs51.VecSerial, []byte{0x02, byte(isrES0Addr >> 8), byte(isrES0Addr & 0xFF)})

		tconInit := byte(0x00)
		if it0 {
			tconInit = 0x01 // IT0 = 1 (edge-sensitive)
		}
		initCode := []byte{
			0x78, logBase, // MOV R0, #logBase
			0x75, mcs51.SFR_SCON, 0x50, // Mode 1, REN=1
			0x75, mcs51.SFR_CKCON, 0x09, // T0M=1 (clk/4)
			0x75, mcs51.SFR_TMOD, 0x01, // Timer 0 Mode 1 (16-bit)
			0x75, mcs51.SFR_TCON, tconInit,
			0x75, mcs51.SFR_IP, ip,
			0x75, mcs51.SFR_IE, 0x97, // EA=1, ES0=1, EX1=1, ET0=1, EX0=1
		}
		put(0x0060, initCode)
		if 0x0060+len(initCode) > mainLoopAddr {
			t.Fatalf("initCode overlaps mainLoopAddr: end=0x%X", 0x0060+len(initCode))
		}
		put(mainLoopAddr, []byte{0x80, 0xFE}) // mainLoop: SJMP $
		// Pad between initCode end and mainLoopAddr with NOPs so warm-up reaches mainLoopAddr.
		for addr := 0x0060 + len(initCode); addr < mainLoopAddr; addr++ {
			raw[2+addr] = 0x00
		}

		// isrEX0: log enter, snapshot TCON & SCON, clear switchcore link status, NOP, snapshot TCON, log exit, RETI.
		var isrEX0 []byte
		emitEX0 := func(b ...byte) { isrEX0 = append(isrEX0, b...) }
		emitEX0(
			0x76, tagEX0Enter, // MOV @R0, #tagEX0Enter (2 cyc)
			0x08,                                    // INC R0 (1 cyc)
			0x85, mcs51.SFR_TCON, slotEX0TCONBefore, // MOV slotEX0TCONBefore, TCON (3 cyc; preemption point in edge test)
			0x85, mcs51.SFR_SCON, slotEX0SCON,
		)
		fam.emitClearEX0(emitEX0)
		emitEX0(
			0x00, // NOP (gives PumpEX0IRQ a step boundary to release level-sensitive IE0)
			0x85, mcs51.SFR_TCON, slotEX0TCONAfter,
			0x76, tagEX0Exit,
			0x08,
			0x32, // RETI
		)
		put(isrEX0Addr, isrEX0)
		if isrEX0Addr+len(isrEX0) > isrET0Addr {
			t.Fatalf("isrEX0 overlaps isrET0Addr: end=0x%X", isrEX0Addr+len(isrEX0))
		}

		// isrET0: log enter, snapshot TCON, CLR TR0, log exit, RETI.
		put(isrET0Addr, []byte{
			0x76, tagET0Enter,
			0x08,
			0x85, mcs51.SFR_TCON, slotET0TCON,
			0xC2, 0x8C, // CLR TR0 (TCON.4)
			0x76, tagET0Exit,
			0x08,
			0x32, // RETI
		})

		// isrEX1: log enter, snapshot TCON, clear NIC RXIS + ack RX + CLR IE1, NOP, snapshot TCON, log exit, RETI.
		var isrEX1 []byte
		emitEX1 := func(b ...byte) { isrEX1 = append(isrEX1, b...) }
		emitEX1(
			0x76, tagEX1Enter,
			0x08,
			0x85, mcs51.SFR_TCON, slotEX1TCONBefore,
		)
		fam.emitClearEX1(emitEX1)
		emitEX1(
			0xC2, 0x8B, // CLR IE1 (TCON.3)
			0x00, // NOP (verifies PumpIRQ does not re-assert IE1)
			0x85, mcs51.SFR_TCON, slotEX1TCONAfter,
			0x76, tagEX1Exit,
			0x08,
			0x32, // RETI
		)
		put(isrEX1Addr, isrEX1)
		if isrEX1Addr+len(isrEX1) > isrES0Addr {
			t.Fatalf("isrEX1 overlaps isrES0Addr: end=0x%X", isrEX1Addr+len(isrEX1))
		}

		// isrES0: log enter, snapshot SCON, SBUF, TCON, CLR RI, snapshot SCON, log exit, RETI.
		put(isrES0Addr, []byte{
			0x76, tagES0Enter,
			0x08,
			0x85, mcs51.SFR_SCON, slotES0SCONBefore,
			0x85, mcs51.SFR_SBUF, slotES0SBUF,
			0x85, mcs51.SFR_TCON, slotES0TCON,
			0xC2, 0x98, // CLR RI (SCON.0)
			0x85, mcs51.SFR_SCON, slotES0SCONAfter,
			0x76, tagES0Exit,
			0x08,
			0x32, // RETI
		})
		return raw
	}

	for _, fam := range families {
		for _, tc := range scenarios {
			t.Run(fam.name+"/"+tc.name, func(t *testing.T) {
				m, err := New(buildImage(fam, tc.ip, tc.it0), fam.info, Options{})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				fam.enablePeriphs(m)

				m.StepBatch(64)
				if m.CPU.PC != mainLoopAddr || m.CPU.R(0) != logBase {
					t.Fatalf("warm-up state: PC=0x%04X R0=0x%02X, want PC=0x%04X R0=0x%02X",
						m.CPU.PC, m.CPU.R(0), mainLoopAddr, logBase)
				}

				m.CPU.SetRawSFR(mcs51.SFR_TH0, byte(tc.t0Init>>8))
				m.CPU.SetRawSFR(mcs51.SFR_TL0, byte(tc.t0Init))
				m.CPU.SetRawSFR(mcs51.SFR_TCON, m.CPU.RawSFR(mcs51.SFR_TCON)|tconTR0)
				m.Attach(1)
				m.IngressFrame(1, bcastARP)
				m.SendSerial([]byte{'X'})

				m.StepBatch(256)

				gotCount := int(m.CPU.R(0) - logBase)
				if gotCount != len(tc.wantOrder) {
					t.Fatalf("event count = %d (log=% X), want %d (% X) [PC=0x%04X TCON=0x%02X SCON=0x%02X]",
						gotCount, m.CPU.IRAM[logBase:logBase+byte(max(gotCount, 0))], len(tc.wantOrder), tc.wantOrder,
						m.CPU.PC, m.CPU.RawSFR(mcs51.SFR_TCON), m.CPU.RawSFR(mcs51.SFR_SCON))
				}
				gotOrder := m.CPU.IRAM[logBase : logBase+byte(len(tc.wantOrder))]
				if !slices.Equal(gotOrder, tc.wantOrder) {
					t.Fatalf("ISR order = % X, want % X", gotOrder, tc.wantOrder)
				}

				ex0Before := m.CPU.IRAM[slotEX0TCONBefore]
				ex0After := m.CPU.IRAM[slotEX0TCONAfter]
				ex0SCON := m.CPU.IRAM[slotEX0SCON]
				et0TCON := m.CPU.IRAM[slotET0TCON]
				ex1Before := m.CPU.IRAM[slotEX1TCONBefore]
				ex1After := m.CPU.IRAM[slotEX1TCONAfter]
				es0Before := m.CPU.IRAM[slotES0SCONBefore]
				es0SBUF := m.CPU.IRAM[slotES0SBUF]
				es0After := m.CPU.IRAM[slotES0SCONAfter]
				es0TCON := m.CPU.IRAM[slotES0TCON]

				switch tc.name {
				case "natural_priority_level_ex0":
					if ex0Before&tconIE0 == 0 || ex0Before&tconTF0 == 0 || ex0Before&tconIE1 == 0 || ex0SCON&sconRI == 0 {
						t.Fatalf("natural EX0 entry flags: TCON=0x%02X SCON=0x%02X, want IE0=1 TF0=1 IE1=1 RI=1", ex0Before, ex0SCON)
					}
					if ex0After&tconIE0 != 0 {
						t.Fatalf("natural EX0 post-W1C TCON=0x%02X, want IE0 cleared", ex0After)
					}
				case "high_priority_es0_wins_simultaneous":
					if es0TCON&tconIE0 == 0 || es0TCON&tconTF0 == 0 || es0TCON&tconIE1 == 0 {
						t.Fatalf("high ES0 entry TCON=0x%02X, want IE0=1 TF0=1 IE1=1 kept pending", es0TCON)
					}
					if ex0Before&tconIE0 == 0 || ex0Before&tconTF0 == 0 || ex0Before&tconIE1 == 0 || ex0SCON&sconRI != 0 {
						t.Fatalf("level EX0 entry after ES0: TCON=0x%02X SCON=0x%02X, want IE0=1 TF0=1 IE1=1 RI=0", ex0Before, ex0SCON)
					}
					if ex0After&tconIE0 != 0 {
						t.Fatalf("level EX0 post-W1C TCON=0x%02X, want IE0 cleared", ex0After)
					}
				case "high_priority_et0_preempts_edge_ex0":
					if ex0Before&tconIE0 != 0 || ex0Before&tconTF0 != 0 || ex0Before&tconIE1 == 0 || ex0SCON&sconRI == 0 {
						t.Fatalf("edge EX0 entry flags: TCON=0x%02X SCON=0x%02X, want IE0=0 TF0=0 IE1=1 RI=1", ex0Before, ex0SCON)
					}
					if ex0After&tconIE0 != 0 {
						t.Fatalf("edge EX0 post-W1C TCON=0x%02X, want IE0=0", ex0After)
					}
				}

				if et0TCON&tconTF0 != 0 || et0TCON&tconIE1 == 0 {
					t.Fatalf("ET0 entry TCON=0x%02X, want TF0=0 IE1=1", et0TCON)
				}
				if ex1Before&tconIE1 == 0 {
					t.Fatalf("EX1 entry TCON=0x%02X, want IE1=1 (re-asserted by NIC.PumpIRQ)", ex1Before)
				}
				if ex1After&tconIE1 != 0 {
					t.Fatalf("EX1 post-ack TCON=0x%02X, want IE1=0", ex1After)
				}
				if es0Before&sconRI == 0 || es0SBUF != 'X' {
					t.Fatalf("ES0 entry SCON=0x%02X SBUF=0x%02X, want RI=1 SBUF='X'", es0Before, es0SBUF)
				}
				if es0After&sconRI != 0 {
					t.Fatalf("ES0 post-CLR RI SCON=0x%02X, want RI=0", es0After)
				}

				fam.verifyCleanEnd(t, m)

				// Confirm no spurious re-entry or dangling IRQ flags on subsequent batches.
				m.StepBatch(64)
				if got := m.CPU.R(0); got != logBase+byte(len(tc.wantOrder)) {
					t.Fatalf("spurious re-entry after quiet batch: R0=0x%02X, want 0x%02X", got, logBase+byte(len(tc.wantOrder)))
				}
				if got := m.CPU.RawSFR(mcs51.SFR_TCON) & (tconTF0 | tconIE1 | tconIE0); got != 0 {
					t.Fatalf("dangling TCON flags = 0x%02X, want 0", got)
				}
				if got := m.CPU.RawSFR(mcs51.SFR_SCON) & 0x03; got != 0 {
					t.Fatalf("dangling SCON flags = 0x%02X, want 0", got)
				}
			})
		}
	}
}

func TestExpandedUpdateForwardsAllModeledInterruptVectors(t *testing.T) {
	// Build a standalone OEM update image whose runtime vectors at CODE 0x1003..0x105B
	// each write a distinct marker into IRAM[0x30] and clear/return via RETI.
	total := firmware.UpdatePayloadBlock3Offset + firmware.HeaderLength + 0x100
	upd := bytes.Repeat([]byte{0xFF}, total)
	// CODE 0x1000: LJMP 0x1100 -> SJMP $
	copy(upd[firmware.UpdatePayloadBlock1Offset+0x00:], []byte{0x02, 0x11, 0x00})
	copy(upd[firmware.UpdatePayloadBlock1Offset+0x100:], []byte{0x80, 0xFE})

	cases := []struct {
		name    string
		vec     uint16
		tag     byte
		isrTail []byte // optional flag-clear instruction before RETI
		trigger func(c *mcs51.CPU)
	}{
		{
			name:    "INT0",
			vec:     mcs51.VecExt0,
			tag:     0xA0,
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_TCON, 0x03); c.WriteDirect(mcs51.SFR_IE, 0x81) },
		},
		{
			name:    "TF0",
			vec:     mcs51.VecTimer0,
			tag:     0xA1,
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_TCON, 0x20); c.WriteDirect(mcs51.SFR_IE, 0x82) },
		},
		{
			name:    "INT1",
			vec:     mcs51.VecExt1,
			tag:     0xA2,
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_TCON, 0x0C); c.WriteDirect(mcs51.SFR_IE, 0x84) },
		},
		{
			name:    "TF1",
			vec:     mcs51.VecTimer1,
			tag:     0xA3,
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_TCON, 0x80); c.WriteDirect(mcs51.SFR_IE, 0x88) },
		},
		{
			name:    "ES0",
			vec:     mcs51.VecSerial,
			tag:     0xA4,
			isrTail: []byte{0xC2, 0x98}, // CLR RI
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_SCON, 0x01); c.WriteDirect(mcs51.SFR_IE, 0x90) },
		},
		{
			name:    "TF2",
			vec:     mcs51.VecTimer2,
			tag:     0xA5,
			isrTail: []byte{0xC2, 0xCF}, // CLR TF2
			trigger: func(c *mcs51.CPU) { c.WriteDirect(mcs51.SFR_T2CON, 0x80); c.WriteDirect(mcs51.SFR_IE, 0xA0) },
		},
		{
			name:    "INT2",
			vec:     mcs51.VecExt2,
			tag:     0xA6,
			isrTail: []byte{0x53, mcs51.SFR_EXIF, 0xEF}, // ANL EXIF, #~0x10
			trigger: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_EXIF, 0x18)
				c.WriteDirect(mcs51.SFR_EIE, 0xE1)
				c.WriteDirect(mcs51.SFR_IE, 0x80)
			},
		},
		{
			name:    "INT3",
			vec:     mcs51.VecExt3,
			tag:     0xA7,
			isrTail: []byte{0x53, mcs51.SFR_EXIF, 0xDF}, // ANL EXIF, #~0x20
			trigger: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_EXIF, 0x28)
				c.WriteDirect(mcs51.SFR_EIE, 0xE2)
				c.WriteDirect(mcs51.SFR_IE, 0x80)
			},
		},
		{
			name:    "INT4",
			vec:     mcs51.VecExt4,
			tag:     0xA8,
			isrTail: []byte{0x53, mcs51.SFR_EXIF, 0xBF}, // ANL EXIF, #~0x40
			trigger: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_EXIF, 0x48)
				c.WriteDirect(mcs51.SFR_EIE, 0xE4)
				c.WriteDirect(mcs51.SFR_IE, 0x80)
			},
		},
		{
			name:    "INT5",
			vec:     mcs51.VecExt5,
			tag:     0xA9,
			isrTail: []byte{0x53, mcs51.SFR_EXIF, 0x7F}, // ANL EXIF, #~0x80
			trigger: func(c *mcs51.CPU) {
				c.WriteDirect(mcs51.SFR_EXIF, 0x88)
				c.WriteDirect(mcs51.SFR_EIE, 0xE8)
				c.WriteDirect(mcs51.SFR_IE, 0x80)
			},
		},
	}

	// Place compact LJMP trampolines at 0x10xx -> 0x1200 + idx*16 so 8-byte vector slots never overflow.
	for i, tc := range cases {
		isrPC := uint16(0x1200 + i*16)
		slotOff := firmware.UpdatePayloadBlock1Offset + int(tc.vec)
		copy(upd[slotOff:], []byte{0x02, byte(isrPC >> 8), byte(isrPC)})

		bodyOff := firmware.UpdatePayloadBlock1Offset + int(isrPC-0x1000)
		var body []byte
		body = append(body, 0x75, 0x30, tc.tag) // MOV 0x30, #tag
		body = append(body, tc.isrTail...)
		body = append(body, 0x32) // RETI
		copy(upd[bodyOff:], body)
	}

	hdr := firmware.RuntimeHeader{
		Magic:    firmware.HeaderMagic,
		Length:   uint32(total - firmware.HeaderLength),
		Reserved: firmware.HeaderReserved,
	}.Encode()
	copy(upd[:firmware.HeaderLength], hdr[:])
	copy(upd[firmware.UpdatePayloadBlock3Offset:], hdr[:])
	sealed, _, err := firmware.UpdateChecksum(upd)
	if err != nil {
		t.Fatalf("UpdateChecksum: %v", err)
	}
	info, err := firmware.Inspect(sealed, "vectors.bin")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	m, err := New(sealed, info, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Advance out of reset vector 0x0000 -> 0x1000 -> 0x1100 (SJMP $).
	m.StepBatch(4)
	for _, tc := range cases {
		m.CPU.IRAM[0x30] = 0
		m.CPU.WriteDirect(mcs51.SFR_IE, 0)
		m.CPU.WriteDirect(mcs51.SFR_EIE, 0xE0)
		tc.trigger(m.CPU)
		m.StepBatch(8)
		if got := m.CPU.IRAM[0x30]; got != tc.tag {
			t.Fatalf("%s (vec 0x%04X): IRAM[0x30] = 0x%02X, want 0x%02X (PC=0x%04X)",
				tc.name, tc.vec, got, tc.tag, m.CPU.PC)
		}
	}
}

func TestMachineStopModeStepBatchTermination(t *testing.T) {
	tracker := soc.NewUnsupportedTracker(nil)
	raw := minimalLoopImage()
	prog := []byte{
		0x75, mcs51.SFR_PCON, 0x02, // MOV PCON, #0x02 (Stop mode)
		0x05, 0x30, // INC 0x30 (must never run)
		0x80, 0xFE, // SJMP $
	}
	copy(raw[2+0x0010:], prog)

	m, err := New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, Options{
		Unsupported: tracker,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.CPU.PC = 0x0010
	m.CPU.SetRawSFR(mcs51.SFR_CKCON, 0x09) // T0M=1 (clk/4)
	m.CPU.SetRawSFR(mcs51.SFR_TMOD, 0x01)
	m.CPU.SetRawSFR(mcs51.SFR_TCON, 0x10) // TR0=1

	m.StepBatch(100)

	if m.Cycles() < 100 {
		t.Fatalf("Cycles() = %d, want >= 100", m.Cycles())
	}
	if m.CPU.PC != 0x0013 {
		t.Fatalf("PC = 0x%04X, want 0x0013 (halted after MOV PCON, #0x02)", m.CPU.PC)
	}
	if m.CPU.IRAM[0x30] != 0 {
		t.Fatalf("IRAM[0x30] = %d, want 0", m.CPU.IRAM[0x30])
	}
	// Timer 0 advanced only for the 3 cycles of MOV PCON, #0x02 and stayed frozen afterward.
	if got := m.CPU.RawSFR(mcs51.SFR_TL0); got != 0x03 {
		t.Fatalf("TL0 = 0x%02X, want 0x03 (frozen after Stop Mode)", got)
	}
	if snap := tracker.Snapshot(); len(snap) != 0 {
		t.Fatalf("unexpected unsupported events in Stop Mode: %+v", snap)
	}
}

type pcapEPB struct {
	ifID     uint32
	ts       uint64
	dir      soc.PcapDirection
	hasFlags bool
	pkt      []byte
}

func parsePcapng(t *testing.T, raw []byte) (idbs int, epbs []pcapEPB) {
	t.Helper()
	if len(raw) < 28 || binary.LittleEndian.Uint32(raw[0:4]) != 0x0A0D0D0A {
		t.Fatal("missing pcapng SHB")
	}
	for off := 0; off+8 <= len(raw); {
		btype := binary.LittleEndian.Uint32(raw[off : off+4])
		blen := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		if blen < 12 || off+blen > len(raw) || binary.LittleEndian.Uint32(raw[off+blen-4:off+blen]) != uint32(blen) {
			t.Fatalf("invalid pcap block len %d at %d", blen, off)
		}
		switch btype {
		case 0x00000001:
			idbs++
		case 0x00000006:
			ifID := binary.LittleEndian.Uint32(raw[off+8 : off+12])
			ts := uint64(binary.LittleEndian.Uint32(raw[off+12:off+16]))<<32 | uint64(binary.LittleEndian.Uint32(raw[off+16:off+20]))
			capLen := int(binary.LittleEndian.Uint32(raw[off+20 : off+24]))
			opt := off + 28 + (capLen+3)&^3
			var dir soc.PcapDirection
			hasFlags := opt+8 <= off+blen-4 && binary.LittleEndian.Uint16(raw[opt:]) == 2 && binary.LittleEndian.Uint16(raw[opt+2:]) == 4
			if hasFlags {
				dir = soc.PcapDirection(binary.LittleEndian.Uint32(raw[opt+4:]))
			}
			epbs = append(epbs, pcapEPB{ifID: ifID, ts: ts, dir: dir, hasFlags: hasFlags, pkt: bytes.Clone(raw[off+28 : off+28+capLen])})
		}
		off += blen
	}
	return idbs, epbs
}

func TestPcapEmulatedTimeDynamicClockAndSoftReset(t *testing.T) {
	raw := bytes.Repeat([]byte{0x00}, 0x80000) // all NOPs so each CPU.Step() takes 1 cycle
	raw[0], raw[1] = 0x00, 0x40
	fc := soc.NewFlashController(soc.FlashMedia{Data: raw})
	banker := soc.NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	fake := &fakeClockFabric{cps: 100, cpuPort: 3}
	m := &Machine{
		CPU:     cpu,
		Flash:   fc,
		Banker:  banker,
		UART:    soc.NewUARTConsole(nil),
		ports:   soc.NewPortMux(4, 3),
		Fabric:  fake,
		secRate: fake.CyclesPerSecond(),
	}
	m.ports.SetPcapClock(m.emulatedMicrosLocked)

	var pcapBuf bytes.Buffer
	b := board.Profile{Name: "test", FrontToChip: []uint8{0, 1, 2}}
	sink, err := soc.NewPcapSink(&pcapBuf, nil, b, 4, 3)
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}
	m.SetPcap(sink)

	frame := make([]byte, 60)

	// 50 cycles at 100 Hz -> 500_000 us. DrainIngress runs before StepBatch's CPU.Step().
	m.StepBatch(50)
	m.IngressFrame(0, frame)
	m.StepBatch(1) // records at 500_000 us, then steps cycle 51 at 100 Hz (510_000 us).

	// Switch to 200 Hz and step 100 cycles -> +500_000 us (total 1_010_000 us).
	fake.cps = 200
	m.StepBatch(100)
	m.IngressFrame(0, frame)
	m.StepBatch(1) // records at 1_010_000 us, then steps cycle 152 at 200 Hz (1_015_000 us).

	// Soft reset switches clock to 50 Hz; emulated time must keep advancing monotonically.
	fake.onReset = func() { fake.cps = 50 }
	m.stateMu.Lock()
	m.softReset()
	m.stateMu.Unlock()

	m.StepBatch(25) // +500_000 us -> 1_515_000 us.
	m.IngressFrame(0, frame)
	m.StepBatch(1) // records at 1_515_000 us.

	if err := sink.Close(); err != nil {
		t.Fatalf("sink.Close: %v", err)
	}

	_, epbs := parsePcapng(t, pcapBuf.Bytes())
	gotTS := make([]uint64, len(epbs))
	for i, e := range epbs {
		gotTS[i] = e.ts
	}

	wantTS := []uint64{500_000, 1_010_000, 1_515_000}
	if !slices.Equal(gotTS, wantTS) {
		t.Fatalf("EPB timestamps = %v, want %v", gotTS, wantTS)
	}
	m.stateMu.Lock()
	got := m.emulatedMicrosLocked()
	m.stateMu.Unlock()
	if got < 1_515_000 {
		t.Fatalf("emulatedMicrosLocked() = %d, want >= 1_515_000", got)
	}
}

func TestMachineRaceConcurrency(t *testing.T) {
	cases := []struct {
		name  string
		info  firmware.ImageInfo
		portA uint8
		portB uint8
	}{
		{
			name: "RTL8373",
			info: firmware.ImageInfo{
				Kind:           firmware.ImageKindFullUnmanaged,
				ChipFamily:     chip.FamilyRTL837x,
				ExpectedChipID: chip.IDRTL8373,
				IP:             []byte{192, 168, 0, 1},
			},
			portA: 0,
			portB: 4,
		},
		{
			name: "RTL8370B",
			info: firmware.ImageInfo{
				Profile:        firmware.ProfileTPLinkEasySmart,
				Kind:           firmware.ImageKindFullManaged,
				ChipFamily:     chip.FamilyRTL8367,
				ExpectedChipID: uint32(chip.IDRTL8370B),
				IP:             []byte{192, 168, 0, 1},
			},
			portA: 0,
			portB: 3,
		},
	}

	pkt := make([]byte, 60)
	copy(pkt[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(pkt[6:12], []byte{0x02, 1, 2, 3, 4, 5})
	binary.BigEndian.PutUint16(pkt[12:14], 0x0806)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := New(minimalLoopImage(), tc.info, Options{})
			if err != nil {
				t.Fatalf("New(%s): %v", tc.name, err)
			}
			m.Attach(tc.portA)
			ctx := t.Context()

			var wg sync.WaitGroup
			wg.Go(func() {
				for range 40 {
					m.StepBatch(100)
				}
			})
			wg.Go(func() {
				for range 40 {
					m.Attach(tc.portB)
					m.SetPortSpeed(tc.portB, soc.Speed1000M)
					m.IngressFrame(tc.portA, pkt)
					m.SendSerial([]byte{'a'})
					_ = m.InputPending()
					_ = m.Cycles()
					_ = m.CyclesSinceReset()
					_ = m.CyclesPerSecond()
					_ = m.SwitchMAC()
					_, _ = m.CPUMAC()
					_, _ = m.DefaultIP()
					_, _, _ = m.ReadConfigIP()
					_ = m.BoardProfile()
					_ = len(m.FlashBytes())
					_ = m.PreBootPatches()
					m.Detach(tc.portB)
					if ctx.Err() != nil {
						return
					}
				}
			})
			wg.Wait()
		})
	}
}

func TestMachineLivenessAndStepHook(t *testing.T) {
	makeImg := func() []byte {
		raw := minimalLoopImage()
		prog := []byte{
			0xA5,                       // 0x0010: reserved opcode
			0x00,                       // 0x0011: NOP (Timer 0 IRQ entry)
			0x75, mcs51.SFR_PCON, 0x01, // 0x0012: MOV PCON, #0x01 (Idle Mode)
			0x80, 0xFE, // 0x0015: SJMP $
		}
		copy(raw[2+0x0010:], prog)
		raw[2+mcs51.VecTimer0] = 0x32 // RETI
		return raw
	}
	info := firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}

	mPlain, err := New(makeImg(), info, Options{})
	if err != nil {
		t.Fatalf("New plain: %v", err)
	}
	mHooked, err := New(makeImg(), info, Options{})
	if err != nil {
		t.Fatalf("New hooked: %v", err)
	}

	var events []mcs51.StepResult
	mHooked.SetStepHook(mcs51.StepNotifyFaults|mcs51.StepNotifyIRQ, func(r mcs51.StepResult) {
		events = append(events, r)
	})

	for _, m := range []*Machine{mPlain, mHooked} {
		m.CPU.PC = 0x0010
		m.CPU.SetRawSFR(mcs51.SFR_IE, 0x82)
		m.CPU.SetRawSFR(mcs51.SFR_TCON, 0x20) // TF0=1
	}

	mPlain.StepBatch(3)
	mHooked.StepBatch(3)

	if mPlain.StateDigest() != mHooked.StateDigest() {
		t.Fatal("SetStepHook changed Machine.StateDigest")
	}
	if len(events) != 1 || events[0].PC != 0x0010 || events[0].Opcode != 0xA5 ||
		events[0].Faults != mcs51.FaultReservedOpcode || !events[0].IRQTaken || events[0].IRQVector != mcs51.VecTimer0 {
		t.Fatalf("unexpected StepHook events: %+v", events)
	}

	// Liveness queries: IdleNoWake, Stopped, Halted.
	mHooked.CPU.SetRawSFR(mcs51.SFR_IE, 0x00)
	mHooked.CPU.SetRawSFR(mcs51.SFR_PCON, 0x01)
	if !mHooked.IdleNoWake() || mHooked.Stopped() || mHooked.Halted() {
		t.Fatalf("liveness in dead idle: idle=%v stopped=%v halted=%v", mHooked.IdleNoWake(), mHooked.Stopped(), mHooked.Halted())
	}
	mHooked.CPU.SetRawSFR(mcs51.SFR_PCON, 0x02)
	if !mHooked.Stopped() || mHooked.IdleNoWake() || mHooked.Halted() {
		t.Fatalf("liveness in stop: idle=%v stopped=%v halted=%v", mHooked.IdleNoWake(), mHooked.Stopped(), mHooked.Halted())
	}
	mHooked.CPU.Reset()
	mHooked.CPU.Halt()
	if !mHooked.Halted() || mHooked.Stopped() || mHooked.IdleNoWake() {
		t.Fatalf("liveness in halt: idle=%v stopped=%v halted=%v", mHooked.IdleNoWake(), mHooked.Stopped(), mHooked.Halted())
	}
}

func makeSyntheticOEMUpdate(tb testing.TB) []byte {
	tb.Helper()
	b3Body := 0x100
	total := firmware.UpdatePayloadBlock3Offset + firmware.HeaderLength + b3Body
	upd := bytes.Repeat([]byte{0xFF}, total)
	copy(upd[firmware.UpdatePayloadBlock1Offset:], []byte{0x80, 0xFE}) // SJMP $ at CODE 0x1000
	hdr := firmware.RuntimeHeader{
		Magic:    firmware.HeaderMagic,
		Length:   uint32(total - firmware.HeaderLength),
		Reserved: firmware.HeaderReserved,
	}.Encode()
	copy(upd[:firmware.HeaderLength], hdr[:])
	copy(upd[firmware.UpdatePayloadBlock3Offset:], hdr[:])
	sealed, _, err := firmware.UpdateChecksum(upd)
	if err != nil {
		tb.Fatalf("UpdateChecksum: %v", err)
	}
	return sealed
}

func TestMachineErasedNVRAMMACAndCompleteFlashPatches(t *testing.T) {
	upd := makeSyntheticOEMUpdate(t)
	full, _, err := firmware.ExpandUpdateToFull(upd)
	if err != nil {
		t.Fatalf("ExpandUpdateToFull: %v", err)
	}
	// Erase NVRAM MAC to FFx6: Inspect must leave info.MAC nil and machine.New must not set broadcast SwitchMAC.
	copy(full[firmware.ConfigMACOffset:firmware.ConfigMACOffset+6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	info, err := firmware.Inspect(full, "erased-mac.bin")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.MAC != nil {
		t.Fatalf("Inspect accepted erased MAC: %v", info.MAC)
	}
	m, err := New(full, info, Options{})
	if err != nil {
		t.Fatalf("New(erased NVRAM MAC): %v", err)
	}
	if mac := m.SwitchMAC(); mac[0]&1 != 0 {
		t.Fatalf("SwitchMAC is multicast/broadcast: %x", mac)
	}

	// Defense-in-depth: direct ImageInfo with FFx6 MAC passed to machine.New is also ignored.
	badInfo := info
	badInfo.MAC = []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	m2, err := New(full, badInfo, Options{})
	if err != nil {
		t.Fatalf("New(badInfo): %v", err)
	}
	if mac := m2.SwitchMAC(); mac[0]&1 != 0 {
		t.Fatalf("SwitchMAC with direct FFx6 ImageInfo.MAC is multicast/broadcast: %x", mac)
	}

	// Update image + MAC override + OTP provisioning records every pre-boot modification in m.FlashPatches.
	updInfo, err := firmware.Inspect(upd, "oem-upd.bin")
	if err != nil {
		t.Fatalf("Inspect(upd): %v", err)
	}
	updInfo.OTPAlgo = firmware.OTPAlgoV1_1
	overrideMAC := []byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0x01}
	mUpd, err := New(upd, updInfo, Options{MAC: overrideMAC})
	if err != nil {
		t.Fatalf("New(upd): %v", err)
	}
	// Note: OverrideMAC re-Inspects the expanded full image, so OTPAlgo is recomputed (OTPAlgoNone for synthetic stub).
	wantKinds := []firmware.FlashPatchKind{
		firmware.FlashPatchVectorStubs,
		firmware.FlashPatchHandoffStub,
		firmware.FlashPatchSeededMAC,
		firmware.FlashPatchSeededPSE,
		firmware.FlashPatchMACOverride,
	}
	if len(mUpd.FlashPatches) != len(wantKinds) {
		t.Fatalf("mUpd.FlashPatches = %+v, want %v", mUpd.FlashPatches, wantKinds)
	}
	for i, kind := range wantKinds {
		if mUpd.FlashPatches[i].Kind != kind {
			t.Fatalf("mUpd.FlashPatches[%d].Kind = %s, want %s", i, mUpd.FlashPatches[i].Kind, kind)
		}
	}
	if !mUpd.FlashPatches[0].SyntheticCode || !mUpd.FlashPatches[1].SyntheticCode || mUpd.FlashPatches[4].SyntheticCode {
		t.Fatalf("unexpected SyntheticCode flags: %+v", mUpd.FlashPatches)
	}

	// Direct full image with OTPAlgoV1_1 records FlashPatchOTPProvision.
	fullOTPInfo := info
	fullOTPInfo.OTPAlgo = firmware.OTPAlgoV1_1
	mOTP, err := New(full, fullOTPInfo, Options{})
	if err != nil {
		t.Fatalf("New(fullOTP): %v", err)
	}
	if len(mOTP.FlashPatches) != 1 || mOTP.FlashPatches[0].Kind != firmware.FlashPatchOTPProvision {
		t.Fatalf("mOTP.FlashPatches = %+v, want single OTP patch", mOTP.FlashPatches)
	}
}
