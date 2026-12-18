package socconf

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/netbridge"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Instance holds a constructed SoC target and optional family-neutral test probes.
type Instance struct {
	SoC                soc.SoC
	PortA              uint8
	PortB              uint8
	MgmtChip           uint8
	MarkFlashByte      func(off int, val byte)
	TriggerSoftReset   func()
	ResetCount         func() uint64
	InjectCPUTXARP     func(srcMAC [6]byte)
	ArmAndClearEX1     func(arm bool)
	IsEX1Asserted      func() bool
	SetCPUIRAM         func(off uint16, val byte)
	CPUIRAM            func(off uint16) byte
	ReinitL2AfterReset func()
}

// Target parameterizes a SoC implementation under conformance testing.
type Target struct {
	Name                 string
	ExpectedNumChipPorts uint8
	ExpectedCPUPort      uint8
	ExpectedFrontMask    uint16
	ExpectedCyclesPerSec uint64
	New                  func(t *testing.T) Instance
}

// Run executes the cross-family DW8051/SoC conformance suite against target.
func Run(t *testing.T, target Target) {
	t.Run(target.Name, func(t *testing.T) {
		t.Run("TopologyAndBoard", func(t *testing.T) {
			inst := target.New(t)
			s := inst.SoC
			if got := s.NumChipPorts(); got != target.ExpectedNumChipPorts {
				t.Fatalf("NumChipPorts() = %d, want %d", got, target.ExpectedNumChipPorts)
			}
			if got := s.CPUPort(); got != target.ExpectedCPUPort {
				t.Fatalf("CPUPort() = %d, want %d", got, target.ExpectedCPUPort)
			}
			if got := s.ValidFrontPortMask(); got != target.ExpectedFrontMask {
				t.Fatalf("ValidFrontPortMask() = 0x%04X, want 0x%04X", got, target.ExpectedFrontMask)
			}
			if got := s.CyclesPerSecond(); got != target.ExpectedCyclesPerSec {
				t.Fatalf("CyclesPerSecond() = %d, want %d", got, target.ExpectedCyclesPerSec)
			}

			prof := s.BoardProfile()
			if len(prof.FrontToChip) == 0 {
				t.Fatal("BoardProfile().FrontToChip is empty")
			}
			cp, ok := prof.ChipPort(1)
			if !ok {
				t.Fatal("BoardProfile().ChipPort(1) returned false")
			}
			if fp, ok := prof.FrontPort(cp); !ok || fp != 1 {
				t.Fatalf("BoardProfile().FrontPort(%d) = (%d, %v), want (1, true)", cp, fp, ok)
			}

			orig := slices.Clone(prof.FrontToChip)
			prof.FrontToChip[0] ^= 0xFF
			if !slices.Equal(s.BoardProfile().FrontToChip, orig) {
				t.Fatal("mutating BoardProfile() return value aliased stored board state")
			}

			custom := board.Profile{Name: "custom-conf", FrontToChip: []uint8{inst.PortB, inst.PortA}}
			s.SetBoard(custom)
			if got := s.BoardProfile(); got.Name != "custom-conf" || !slices.Equal(got.FrontToChip, []uint8{inst.PortB, inst.PortA}) {
				t.Fatalf("SetBoard did not stick: %+v", got)
			}
		})

		t.Run("AttachDetachAndSpeed", func(t *testing.T) {
			inst := target.New(t)
			s := inst.SoC
			att := s.Attach(inst.PortA)
			if att == nil || att.Port != inst.PortA {
				t.Fatalf("Attach(%d) = %+v", inst.PortA, att)
			}
			for _, spd := range []soc.PortSpeed{soc.Speed10M, soc.Speed100M, soc.Speed1000M, soc.SpeedAuto} {
				s.SetPortSpeed(inst.PortA, spd)
			}
			s.Detach(inst.PortA)
			// Detaching or attaching CPUPort must never panic.
			s.Detach(s.CPUPort())
			s.Attach(s.CPUPort())
		})

		t.Run("CPUTXAndCPUMAC", func(t *testing.T) {
			inst := target.New(t)
			if inst.InjectCPUTXARP == nil {
				t.Skip("target has no InjectCPUTXARP hook")
			}
			srcMAC := [6]byte{0x02, 0xCA, 0xFE, 0x00, 0x00, 0x01}
			inst.InjectCPUTXARP(srcMAC)
			inst.SoC.StepBatch(64)

			gotMAC, ok := inst.SoC.CPUMAC()
			if !ok || gotMAC != srcMAC {
				t.Fatalf("CPUMAC() = (%x, %v), want (%x, true)", gotMAC, ok, srcMAC)
			}
			if sw := inst.SoC.SwitchMAC(); sw != srcMAC {
				t.Fatalf("SwitchMAC() = %x, want %x", sw, srcMAC)
			}
		})

		t.Run("EX1Interrupt", func(t *testing.T) {
			inst := target.New(t)
			if inst.ArmAndClearEX1 == nil || inst.IsEX1Asserted == nil {
				t.Skip("target has no EX1 hooks")
			}
			inst.SoC.Attach(inst.PortA)
			inst.ArmAndClearEX1(true)

			bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
			src := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
			inst.SoC.IngressFrame(inst.PortA, buildTestETH(bcast, src, 0x0806))
			inst.SoC.StepBatch(8)

			if !inst.IsEX1Asserted() {
				t.Fatal("EX1 (TCON.3 / IE1) was not asserted after ingress broadcast frame")
			}
			inst.ArmAndClearEX1(false)
			if inst.IsEX1Asserted() {
				t.Fatal("EX1 remained asserted after clear")
			}
		})

		t.Run("SoftResetPreservesFlashAttachmentsAndCycles", func(t *testing.T) {
			inst := target.New(t)
			if inst.TriggerSoftReset == nil || inst.ResetCount == nil || inst.MarkFlashByte == nil {
				t.Skip("target has no soft reset hooks")
			}
			s := inst.SoC
			attA := s.Attach(inst.PortA)
			s.SetPortSpeed(inst.PortA, soc.Speed1000M)
			s.Attach(inst.PortB)

			const markerOff = 0x30123
			const markerVal = 0x5C
			inst.MarkFlashByte(markerOff, markerVal)
			if inst.SetCPUIRAM != nil {
				inst.SetCPUIRAM(0x40, 0xA5)
			}

			s.StepBatch(32)
			cyclesBefore := s.Cycles()
			if cyclesBefore == 0 {
				t.Fatal("expected Cycles > 0 before soft reset")
			}

			inst.TriggerSoftReset()
			s.StepBatch(1)
			if inst.ReinitL2AfterReset != nil {
				inst.ReinitL2AfterReset()
			}

			if inst.ResetCount() != 1 {
				t.Fatalf("ResetCount = %d, want 1", inst.ResetCount())
			}
			if s.Cycles() <= cyclesBefore {
				t.Fatalf("Cycles did not remain monotonic: before=%d after=%d", cyclesBefore, s.Cycles())
			}
			if s.CyclesSinceReset() >= cyclesBefore {
				t.Fatalf("CyclesSinceReset = %d, want < %d", s.CyclesSinceReset(), cyclesBefore)
			}
			if inst.CPUIRAM != nil && inst.CPUIRAM(0x40) != 0 {
				t.Fatalf("IRAM[0x40] = 0x%02X after soft reset, want 0", inst.CPUIRAM(0x40))
			}
			if got := s.FlashBytes(); len(got) <= markerOff || got[markerOff] != markerVal {
				t.Fatal("FlashBytes did not preserve NVRAM edit across soft reset")
			}

			// Attachments must survive soft reset: PortB -> PortA traffic delivers to attA.
			for len(attA.RX) > 0 {
				<-attA.RX
			}
			s.IngressFrame(inst.PortB, buildTestETH([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 1, 2, 3, 4, 5}, 0x0806))
			s.StepBatch(4)
			select {
			case <-attA.RX:
			case <-time.After(time.Second):
				t.Fatal("PortA attachment stopped receiving frames after soft reset")
			}
		})

		t.Run("PcapCapture", func(t *testing.T) {
			inst := target.New(t)
			s := inst.SoC
			pcapPath := filepath.Join(t.TempDir(), "conf.pcapng")
			sink, err := soc.OpenPcap(pcapPath, s.BoardProfile(), s.NumChipPorts(), s.CPUPort())
			if err != nil {
				t.Fatalf("OpenPcap: %v", err)
			}
			s.SetPcap(sink)
			s.Attach(inst.PortA)
			s.Attach(inst.PortB)
			s.IngressFrame(inst.PortA, buildTestETH([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 0, 1}, 0x0806))
			s.StepBatch(8)
			s.SetPcap(nil)
			if err := sink.Close(); err != nil {
				t.Fatalf("sink.Close: %v", err)
			}

			raw, err := os.ReadFile(pcapPath)
			if err != nil {
				t.Fatalf("ReadFile(pcap): %v", err)
			}
			if len(raw) < 28 || binary.LittleEndian.Uint32(raw[:4]) != 0x0A0D0D0A {
				t.Fatal("pcap missing SHB")
			}
			var idbs, epbs int
			var prevTS uint64
			for off := 0; off+8 <= len(raw); {
				btype := binary.LittleEndian.Uint32(raw[off:])
				blen := int(binary.LittleEndian.Uint32(raw[off+4:]))
				if blen < 12 || off+blen > len(raw) {
					t.Fatalf("corrupt pcap block at %d", off)
				}
				switch btype {
				case 1:
					idbs++
				case 6:
					ts := uint64(binary.LittleEndian.Uint32(raw[off+12:]))<<32 | uint64(binary.LittleEndian.Uint32(raw[off+16:]))
					if ts >= 1_000_000_000 {
						t.Fatalf("EPB %d timestamp = %d us, expected emulated time (< 1000s)", epbs, ts)
					}
					if epbs > 0 && ts < prevTS {
						t.Fatalf("EPB %d timestamp %d < previous %d", epbs, ts, prevTS)
					}
					prevTS = ts
					epbs++
				}
				off += blen
			}
			if idbs != int(target.ExpectedNumChipPorts) || epbs == 0 {
				t.Fatalf("pcap blocks: idbs=%d (want %d) epbs=%d (want > 0)", idbs, target.ExpectedNumChipPorts, epbs)
			}
		})

		t.Run("NetbridgeAndPortLink", func(t *testing.T) {
			instA := target.New(t)
			instB := target.New(t)
			bridge, err := netbridge.NewBridge(instA.SoC, instA.MgmtChip)
			if err != nil {
				t.Fatalf("NewBridge: %v", err)
			}
			defer bridge.Close()

			disconnect := netbridge.ConnectPorts(t.Context(), instA.SoC, instA.PortB, instB.SoC, instB.PortA)
			defer disconnect()

			attB := instB.SoC.Attach(instB.PortB)
			instA.SoC.Attach(instA.PortA)
			bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
			src := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0x01}
			instA.SoC.IngressFrame(instA.PortA, buildTestETH(bcast, src, 0x0806))

			deadline := time.Now().Add(2 * time.Second)
			for {
				instA.SoC.StepBatch(4)
				instB.SoC.StepBatch(4)
				select {
				case got := <-attB.RX:
					if bytes.Equal(got[6:12], src[:]) {
						return
					}
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("frame did not cross ConnectPorts from instA -> instB")
				}
				time.Sleep(time.Millisecond)
			}
		})

		t.Run("RaceConcurrency", func(t *testing.T) {
			inst := target.New(t)
			s := inst.SoC
			s.Attach(inst.PortA)
			ctx := t.Context()

			var wg sync.WaitGroup
			wg.Go(func() {
				for range 40 {
					s.StepBatch(100)
				}
			})
			wg.Go(func() {
				pkt := buildTestETH([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 1, 2, 3, 4, 5}, 0x0806)
				for range 40 {
					s.Attach(inst.PortB)
					s.SetPortSpeed(inst.PortB, soc.Speed1000M)
					s.IngressFrame(inst.PortA, pkt)
					s.SendSerial([]byte{'a'})
					_ = s.InputPending()
					_ = s.Cycles()
					_ = s.CyclesSinceReset()
					_ = s.CyclesPerSecond()
					_ = s.SwitchMAC()
					_, _ = s.CPUMAC()
					_, _ = s.DefaultIP()
					_, _, _ = s.ReadConfigIP()
					_ = s.BoardProfile()
					_ = len(s.FlashBytes())
					_ = s.PreBootPatches()
					s.Detach(inst.PortB)
					if ctx.Err() != nil {
						return
					}
				}
			})
			wg.Wait()
		})
	})
}

func buildTestETH(dst, src [6]byte, etype uint16) []byte {
	f := make([]byte, 60)
	copy(f[0:6], dst[:])
	copy(f[6:12], src[:])
	binary.BigEndian.PutUint16(f[12:14], etype)
	return f
}
