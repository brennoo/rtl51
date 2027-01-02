package machine

import (
	"bytes"
	"slices"
	"sync"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

func TestMachineSnapshotRestoreSynthetic(t *testing.T) {
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	replayEvents := []InputEvent{
		{Cycle: 2, Kind: InputAttach, Port: 1},
		{Cycle: 5, Kind: InputAttach, Port: 2},
		{Cycle: 8, Kind: InputSpeed, Port: 2, Speed: soc.Speed1000M},
		{Cycle: 12, Kind: InputFrame, Port: 1, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x11}, 0x0806)},
		{Cycle: 18, Kind: InputSerial, Data: []byte("hi")},
		{Cycle: 25, Kind: InputFrame, Port: 2, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x22}, 0x0800)},
		{Cycle: 33, Kind: InputDetach, Port: 2},
	}

	families := []struct {
		name   string
		ctor   func(*bytes.Buffer, *soc.UnsupportedTracker, bool) *Machine
		mutate func(*Machine)
	}{
		{
			name: "rtl837x",
			ctor: func(serial *bytes.Buffer, ut *soc.UnsupportedTracker, strict bool) *Machine {
				m, err := New(minimalLoopImage(), firmware.ImageInfo{
					Kind:           firmware.ImageKindFullUnmanaged,
					ChipFamily:     chip.FamilyRTL837x,
					ExpectedChipID: chip.IDRTL8373,
				}, Options{SerialOut: serial, Unsupported: ut, StrictUnsupported: strict})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				programRTL837xVendorRegs(m.Fabric.(*rtl837x.Fabric).ASIC)
				return m
			},
			mutate: func(m *Machine) {
				f := m.Fabric.(*rtl837x.Fabric)
				f.ASIC.Regs[0x1234] = 0xDEADBEEF
				f.ASIC.VLANTable[10] = 0x000123
				f.ASIC.L2Table[3] = [3]uint32{1, 2, 3}
				f.ASIC.SDSRegs[7] = 0x1111
				f.ASIC.PHYRegs[8] = 0x2222
				f.ASIC.PHYSRAM[9] = 0x3333
				f.ASIC.PSERegs[4] = 0x44
				f.ASIC.MIB[1][0] = 555
				f.ASIC.Consumed[1] = 7
				f.SetPortSpeed(1, soc.Speed100M)
				f.SetSwitchMAC([6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE})
				f.NIC.Core().SetRingBounds(128, 0, 16)
			},
		},
		{
			name: "rtl8367",
			ctor: func(serial *bytes.Buffer, ut *soc.UnsupportedTracker, strict bool) *Machine {
				m, err := New(minimalLoopImage(), firmware.ImageInfo{
					Profile:        firmware.ProfileTPLinkEasySmart,
					Kind:           firmware.ImageKindFullManaged,
					ChipFamily:     chip.FamilyRTL8367,
					ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
				}, Options{SerialOut: serial, Unsupported: ut, StrictUnsupported: strict})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				return m
			},
			mutate: func(m *Machine) {
				f := m.Fabric.(*rtl8367.Fabric)
				f.ASIC.Regs[0x0890] = 0x0123
				f.ASIC.CVLAN[5] = [4]uint16{1, 2, 3, 4}
				f.ASIC.L2Table[2] = [6]uint16{1, 2, 3, 4, 5, 6}
				f.ASIC.PHYOCP[10] = 0x4444
				f.ASIC.PHYRTCTSRAM[11] = 0x5555
				f.ASIC.MIB[1][0] = 999
				f.SetPortSpeed(1, soc.Speed100M)
				f.SetSwitchMAC([6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
				f.NIC.Core().SetRingBounds(128, 0, 16)
			},
		},
	}

	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			var serial bytes.Buffer
			ut := soc.NewUnsupportedTracker(nil)
			m := fam.ctor(&serial, ut, true)
			var egress []egressRecord
			m.SetEgressSink(func(port uint8, frame []byte) {
				egress = append(egress, egressRecord{port: port, frame: bytes.Clone(frame)})
			})
			m.StepBatch(10)
			snap := m.Snapshot()
			baseDigest := m.StateDigest()

			// Fresh replay from snapshot point (baseline).
			m.Schedule(replayEvents...)
			m.StepBatch(60)
			wantDigest := m.StateDigest()
			wantSerial := bytes.Clone(serial.Bytes())
			wantEgress := slices.Clone(egress)

			// Mutate every subsystem, dirty flash page 3, record unsupported hit, and leave pending schedule.
			m.CPU.SetINT0Pin(false)
			m.CPU.SetINT1Pin(false)
			m.CPU.SetPFI(true)
			m.CPU.StartSerial0TX(99)
			m.CPU.Halt()
			m.Flash.StatusReg = 0x02 // WEL
			m.CPU.SetRawSFR(soc.SFR_FLASH_TCONF, 0x09)
			m.CPU.SetRawSFR(soc.SFR_FLASH_CMD, soc.SPICmdPageProgram)
			m.CPU.SetRawSFR(soc.SFR_FLASH_ADDR0, 0x00)
			m.CPU.SetRawSFR(soc.SFR_FLASH_ADDR8, 0x30)
			m.CPU.SetRawSFR(soc.SFR_FLASH_ADDR16, 0x00)
			m.CPU.SetRawSFR(soc.SFR_FLASH_DATA0, 0x5A)
			m.CPU.WriteDirect(soc.SFR_FLASH_EXEC, 0x04)
			if got := m.DirtyFlashPages(); !slices.Equal(got, []int{3}) {
				t.Fatalf("DirtyFlashPages = %v, want [3]", got)
			}
			m.Banker.CommonCode[0x100] ^= 0xFF
			m.UART.Send([]byte("stale"))
			m.Attach(4)
			m.IngressFrame(4, makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x99}, 0x0806))
			m.resetCount.Add(5)
			m.secCycleAccum = 777
			m.emuTimeUs = 888
			fam.mutate(m)
			ut.ReportUnsupported("test", "enabling-hit", "boom", m.CPU)
			m.Schedule(InputEvent{Cycle: m.Cycles() + 1, Kind: InputSerial, Data: []byte("leaked")})

			if m.StateDigest() == baseDigest {
				t.Fatal("expected mutated StateDigest to differ from snapshot")
			}

			// Verify StrictUnsupported halts before Restore.
			beforeCycles := m.Cycles()
			m.StepBatch(10)
			if m.Cycles() != beforeCycles {
				t.Fatal("expected StrictUnsupported to halt before Restore")
			}

			if err := m.Restore(snap); err != nil {
				t.Fatalf("Restore: %v", err)
			}
			if got := m.StateDigest(); got != baseDigest {
				t.Fatalf("post-Restore digest mismatch:\n  got:  %x\n  want: %x", got, baseDigest)
			}
			if m.DirtyFlashPages() != nil {
				t.Fatalf("DirtyFlashPages after Restore = %v, want nil", m.DirtyFlashPages())
			}
			if m.InputPending() {
				t.Fatal("expected Restore to clear pending Schedule events")
			}
			if _, hit := ut.FirstEnabling(); hit {
				t.Fatal("expected Restore to reset UnsupportedTracker")
			}

			// Replay from restored state must match baseline and not be halted by prior StrictUnsupported.
			serial.Reset()
			egress = egress[:0]
			m.Schedule(replayEvents...)
			m.StepBatch(60)
			if m.StateDigest() != wantDigest || !bytes.Equal(serial.Bytes(), wantSerial) || !equalEgress(egress, wantEgress) {
				t.Fatalf("replay after Restore diverged from baseline (digestMatch=%v serialMatch=%v egressMatch=%v)",
					m.StateDigest() == wantDigest, bytes.Equal(serial.Bytes(), wantSerial), equalEgress(egress, wantEgress))
			}

			// Verify ClearSchedule directly from clean restored state (without buffered UART RX from replay).
			if err := m.Restore(snap); err != nil {
				t.Fatalf("Restore before ClearSchedule: %v", err)
			}
			m.Schedule(InputEvent{Cycle: m.Cycles(), Kind: InputSerial, Data: []byte("x")})
			if !m.InputPending() {
				t.Fatal("expected scheduled event to be pending")
			}
			m.ClearSchedule()
			if m.InputPending() {
				t.Fatal("ClearSchedule left pending events")
			}
		})
	}
}

func TestMachineSnapshotRestoreErrors(t *testing.T) {
	newRTL837x := func(chipID uint32, flashBytes int) *Machine {
		raw := bytes.Repeat([]byte{0xFF}, flashBytes)
		raw[0], raw[1] = 0x00, 0x40
		raw[2], raw[3] = 0x80, 0xFE // SJMP $
		m, err := New(raw, firmware.ImageInfo{
			Kind:           firmware.ImageKindFullUnmanaged,
			ChipFamily:     chip.FamilyRTL837x,
			ExpectedChipID: chipID,
		}, Options{})
		if err != nil {
			t.Fatalf("New(0x%08X, %d): %v", chipID, flashBytes, err)
		}
		return m
	}
	newRTL8367 := func(chipID uint16) *Machine {
		m, err := New(minimalLoopImage(), firmware.ImageInfo{
			Profile:        firmware.ProfileTPLinkEasySmart,
			Kind:           firmware.ImageKindFullManaged,
			ChipFamily:     chip.FamilyRTL8367,
			ExpectedChipID: uint32(chipID),
		}, Options{})
		if err != nil {
			t.Fatalf("New(0x%04X): %v", chipID, err)
		}
		return m
	}

	m73 := newRTL837x(chip.IDRTL8373, 0x80000)
	snap73 := m73.Snapshot()
	d73 := m73.StateDigest()
	if err := m73.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
	if m73.StateDigest() != d73 {
		t.Fatal("Restore(nil) mutated state")
	}

	m72 := newRTL837x(chip.IDRTL8372, 0x80000)
	d72 := m72.StateDigest()
	if err := m72.Restore(snap73); err == nil {
		t.Fatal("chipID mismatch (8373 -> 8372) succeeded, want error")
	}
	if m72.StateDigest() != d72 {
		t.Fatal("failed chipID Restore mutated state")
	}

	mBig := newRTL837x(chip.IDRTL8373, 0x100000)
	dBig := mBig.StateDigest()
	if err := mBig.Restore(snap73); err == nil {
		t.Fatal("flash length mismatch succeeded, want error")
	}
	if mBig.StateDigest() != dBig {
		t.Fatal("failed flash length Restore mutated state")
	}

	m67 := newRTL8367(rtl8367.ChipIDRTL8370B)
	d67 := m67.StateDigest()
	if err := m67.Restore(snap73); err == nil {
		t.Fatal("family mismatch (837x -> 8367) succeeded, want error")
	}
	if m67.StateDigest() != d67 {
		t.Fatal("failed family Restore mutated state")
	}

	m67c := newRTL8367(rtl8367.ChipIDRTL8367C)
	d67c := m67c.StateDigest()
	if err := m67c.Restore(m67.Snapshot()); err == nil {
		t.Fatal("chipID mismatch (8370B -> 8367C) succeeded, want error")
	}
	if m67c.StateDigest() != d67c {
		t.Fatal("failed 8367 chipID Restore mutated state")
	}
}

func TestMachineSnapshotConcurrentWorkers(t *testing.T) {
	newWorker := func() *Machine {
		m, err := New(minimalLoopImage(), firmware.ImageInfo{
			Kind:           firmware.ImageKindFullUnmanaged,
			ChipFamily:     chip.FamilyRTL837x,
			ExpectedChipID: chip.IDRTL8373,
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		return m
	}

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	refEvents := []InputEvent{
		{Cycle: 2, Kind: InputAttach, Port: 1},
		{Cycle: 5, Kind: InputAttach, Port: 2},
		{Cycle: 10, Kind: InputFrame, Port: 1, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x01}, 0x0806)},
	}

	base := newWorker()
	programRTL837xVendorRegs(base.Fabric.(*rtl837x.Fabric).ASIC)
	base.StepBatch(10)
	baseSnap := base.Snapshot()
	base.Schedule(refEvents...)
	base.StepBatch(40)
	wantDigest := base.StateDigest()

	const workers = 4
	const iters = 8
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for id := range workers {
		wg.Go(func() {
			w := newWorker()
			for i := range iters {
				if err := w.Restore(baseSnap); err != nil {
					errs <- err.Error()
					return
				}
				// Perturb flash and run a worker-specific schedule first.
				w.Flash.StatusReg = 0x02
				w.CPU.SetRawSFR(soc.SFR_FLASH_TCONF, 0x09)
				w.CPU.SetRawSFR(soc.SFR_FLASH_CMD, soc.SPICmdPageProgram)
				w.CPU.SetRawSFR(soc.SFR_FLASH_ADDR8, byte((id+i+1)<<4))
				w.CPU.SetRawSFR(soc.SFR_FLASH_DATA0, byte(id))
				w.CPU.WriteDirect(soc.SFR_FLASH_EXEC, 0x04)
				w.StepBatch(5 + id + i)

				if err := w.Restore(baseSnap); err != nil {
					errs <- err.Error()
					return
				}
				w.Schedule(refEvents...)
				w.StepBatch(40)
				if w.StateDigest() != wantDigest {
					errs <- "worker digest mismatch"
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}

func TestFirmwareSnapshotRestoreDeterminism(t *testing.T) {
	if testing.Short() {
		t.Skip("replays real firmware")
	}

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	images := []string{
		"../../firmwares/SWTG118AS-v2.0.bin",
		"../../firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin",
	}

	for _, path := range images {
		t.Run(path, func(t *testing.T) {
			testfw.Require(t, path)
			raw, info, err := firmware.LoadReadOnly(path)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}
			newM := func(serial *bytes.Buffer) *Machine {
				m, err := New(raw, info, Options{SerialOut: serial})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				return m
			}

			var s0 bytes.Buffer
			m := newM(&s0)
			var e0 []egressRecord
			m.SetEgressSink(func(port uint8, frame []byte) {
				e0 = append(e0, egressRecord{port: port, frame: bytes.Clone(frame)})
			})
			m.StepBatch(10_000_000)
			snap := m.Snapshot()
			startCycle := m.Cycles()

			events := []InputEvent{
				{Cycle: startCycle + 123_456, Kind: InputAttach, Port: 4},
				{Cycle: startCycle + 234_567, Kind: InputAttach, Port: 5},
				{Cycle: startCycle + 345_678, Kind: InputSpeed, Port: 4, Speed: soc.Speed1000M},
				{Cycle: startCycle + 567_890, Kind: InputFrame, Port: 4, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0xA1}, 0x0806)},
				{Cycle: startCycle + 987_654, Kind: InputSerial, Data: []byte("stat\r")},
				{Cycle: startCycle + 1_234_567, Kind: InputFrame, Port: 5, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0xB2}, 0x0806)},
				{Cycle: startCycle + 2_345_678, Kind: InputDetach, Port: 5},
			}

			s0.Reset()
			m.Schedule(events...)
			m.StepBatch(10_000_000)
			wantDigest := m.StateDigest()
			wantSerial := bytes.Clone(s0.Bytes())
			wantEgress := slices.Clone(e0)

			// Same-machine Restore + replay.
			if err := m.Restore(snap); err != nil {
				t.Fatalf("same-machine Restore: %v", err)
			}
			s0.Reset()
			e0 = e0[:0]
			m.Schedule(events...)
			m.StepBatch(10_000_000)
			if m.StateDigest() != wantDigest || !bytes.Equal(s0.Bytes(), wantSerial) || !equalEgress(e0, wantEgress) {
				t.Fatalf("same-machine restore diverged (digest=%v serial=%v egress=%v)",
					m.StateDigest() == wantDigest, bytes.Equal(s0.Bytes(), wantSerial), equalEgress(e0, wantEgress))
			}

			// Fresh unbooted worker Machine Restore + replay.
			var sw bytes.Buffer
			worker := newM(&sw)
			var ew []egressRecord
			worker.SetEgressSink(func(port uint8, frame []byte) {
				ew = append(ew, egressRecord{port: port, frame: bytes.Clone(frame)})
			})
			if err := worker.Restore(snap); err != nil {
				t.Fatalf("fresh-worker Restore: %v", err)
			}
			worker.Schedule(events...)
			worker.StepBatch(10_000_000)
			if worker.StateDigest() != wantDigest || !bytes.Equal(sw.Bytes(), wantSerial) || !equalEgress(ew, wantEgress) {
				t.Fatalf("fresh-worker restore diverged (digest=%v serial=%v egress=%v)",
					worker.StateDigest() == wantDigest, bytes.Equal(sw.Bytes(), wantSerial), equalEgress(ew, wantEgress))
			}
		})
	}
}
