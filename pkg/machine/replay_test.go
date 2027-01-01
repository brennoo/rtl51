package machine

import (
	"bytes"
	"slices"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

type egressRecord struct {
	port  uint8
	frame []byte
}

func equalEgress(a, b []egressRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].port != b[i].port || !bytes.Equal(a[i].frame, b[i].frame) {
			return false
		}
	}
	return true
}

func TestSynchronousEgressSinkEliminatesDropDivergence(t *testing.T) {
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	const burst = 400

	buildBurstEvents := func() []InputEvent {
		evs := make([]InputEvent, burst)
		for i := range burst {
			src := [6]byte{0x02, 0, 0, 0, byte(i >> 8), byte(i)}
			evs[i] = InputEvent{
				Cycle: 0,
				Kind:  InputFrame,
				Port:  4,
				Data:  makeTestEth(bcast, src, 0x0806),
			}
		}
		return evs
	}

	// (a) Undrained attachment channel overflows and records TX drops in guest-visible MIB.
	mUndrained, _ := newAttachMachine(t, chip.IDRTL8373)
	mUndrained.Attach(4)
	attUndrained := mUndrained.Attach(5)
	mUndrained.Schedule(buildBurstEvents()...)
	mUndrained.StepBatch(1)
	if mUndrained.EgressDrops(5) == 0 {
		t.Fatal("expected egress drops with undrained attachment channel")
	}
	if len(attUndrained.RX) != soc.MaxPortQueueDepth {
		t.Fatalf("undrained RX len = %d, want %d", len(attUndrained.RX), soc.MaxPortQueueDepth)
	}
	digestUndrained := mUndrained.StateDigest()

	// (b) Drained attachment avoids drops by consuming frames as each burst item runs.
	mDrained, _ := newAttachMachine(t, chip.IDRTL8373)
	mDrained.Attach(4)
	attDrained := mDrained.Attach(5)
	var drainedFrames int
	for _, ev := range buildBurstEvents() {
		mDrained.Schedule(ev)
		mDrained.StepBatch(0)
		for {
			select {
			case <-attDrained.RX:
				drainedFrames++
			default:
				goto drained
			}
		}
	drained:
	}
	mDrained.StepBatch(1)
	if mDrained.EgressDrops(5) != 0 || drainedFrames != burst {
		t.Fatalf("drained drops=%d frames=%d, want (0, %d)", mDrained.EgressDrops(5), drainedFrames, burst)
	}
	digestDrained := mDrained.StateDigest()
	if digestUndrained == digestDrained {
		t.Fatal("expected undrained drop MIB to diverge from drained StateDigest")
	}

	// (c) Synchronous egress sink avoids drops completely without touching Attachment.RX.
	mSink, _ := newAttachMachine(t, chip.IDRTL8373)
	mSink.Attach(4)
	attSink := mSink.Attach(5)
	var sinkFrames int
	mSink.SetEgressSink(func(port uint8, _ []byte) {
		if port == 5 {
			sinkFrames++
		}
	})
	mSink.Schedule(buildBurstEvents()...)
	mSink.StepBatch(1)
	if mSink.EgressDrops(5) != 0 || attSink.RXDrops.Load() != 0 || len(attSink.RX) != 0 || sinkFrames != burst {
		t.Fatalf("sink drops=%d rxDrops=%d rxLen=%d frames=%d, want (0, 0, 0, %d)",
			mSink.EgressDrops(5), attSink.RXDrops.Load(), len(attSink.RX), sinkFrames, burst)
	}
	if digestSink := mSink.StateDigest(); digestSink != digestDrained {
		t.Fatalf("sink StateDigest differed from drained StateDigest:\nsink:    %x\ndrained: %x", digestSink, digestDrained)
	}
}

func TestScheduleAndStepUntilCycle(t *testing.T) {
	m, f := newAttachMachine(t, chip.IDRTL8373)
	m.Attach(4)
	var got []egressRecord
	m.SetEgressSink(func(port uint8, frame []byte) {
		got = append(got, egressRecord{port: port, frame: bytes.Clone(frame)})
	})

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	frameA := makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x0A}, 0x0806)
	frameB := makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x0B}, 0x0806)

	// Schedule out of order, with equal-cycle FIFO ordering and all 5 InputKinds.
	m.Schedule(
		InputEvent{Cycle: 20, Kind: InputDetach, Port: 5},
		InputEvent{Cycle: 10, Kind: InputFrame, Port: 4, Data: frameA},
		InputEvent{Cycle: 10, Kind: InputFrame, Port: 4, Data: frameB},
		InputEvent{Cycle: 10, Kind: InputSerial, Data: []byte("hi")},
		InputEvent{Cycle: 4, Kind: InputSpeed, Port: 5, Speed: soc.Speed1000M},
		InputEvent{Cycle: 2, Kind: InputAttach, Port: 5},
	)

	// Mutating caller's slice must not affect scheduled copy.
	frameA[11] = 0xEE

	m.StepUntilCycle(10)
	if m.Cycles() < 10 {
		t.Fatalf("Cycles = %d, want >= 10", m.Cycles())
	}
	if len(got) != 2 || got[0].port != 5 || got[1].port != 5 {
		t.Fatalf("egress at cycle 10 = %d frames, want 2 on port 5", len(got))
	}
	if got[0].frame[11] != 0x0A || got[1].frame[11] != 0x0B {
		t.Fatalf("equal-cycle FIFO / clone violated: tags = (0x%02X, 0x%02X), want (0x0A, 0x0B)",
			got[0].frame[11], got[1].frame[11])
	}
	if f.ASIC.Regs[rtl837x.RegLinksSts]&(1<<5) == 0 {
		t.Fatal("port 5 should be attached and linked up at cycle 10")
	}
	if gotSpd := (f.ASIC.Regs[rtl837x.RegLinks] >> (4 * 5)) & 0xF; gotSpd != 0x2 {
		t.Fatalf("port 5 speed nibble = 0x%X, want 0x2 (1000M)", gotSpd)
	}
	if !m.UART.Pending() && (m.CPU.RawSFR(mcs51.SFR_SCON)&0x01) == 0 {
		t.Fatal("InputSerial bytes did not reach UART or SBUF/RI")
	}

	m.StepUntilCycle(20)
	if f.ASIC.Regs[rtl837x.RegLinksSts]&(1<<5) != 0 {
		t.Fatal("port 5 should be detached at cycle 20")
	}

	// Scheduled burst > MaxPortQueueDepth (256) bypasses PortMux ingress cap with 0 drops.
	got = got[:0]
	const burst = 300
	burstCycle := m.Cycles() + 2
	for i := range burst {
		src := [6]byte{0x02, 0, 0, 0, byte(i >> 8), byte(i)}
		m.Schedule(InputEvent{
			Cycle: burstCycle,
			Kind:  InputFrame,
			Port:  4,
			Data:  makeTestEth(bcast, src, 0x0806),
		})
	}
	m.Schedule(InputEvent{Cycle: burstCycle - 1, Kind: InputAttach, Port: 5})
	m.StepUntilCycle(burstCycle)
	if m.IngressDrops(4) != 0 {
		t.Fatalf("IngressDrops(4) = %d, want 0 for scheduled burst", m.IngressDrops(4))
	}
	if len(got) != burst {
		t.Fatalf("scheduled burst delivered %d frames, want %d", len(got), burst)
	}
}

func TestStateDigestCoversHiddenStateAndNormalizesPSWParity(t *testing.T) {
	newClean := func() *Machine {
		m, _ := newAttachMachine(t, chip.IDRTL8373)
		return m
	}

	// Stale PSW_P must not alter digest or mutate CPU.SFR.
	m := newClean()
	m.CPU.SetRawSFR(mcs51.SFR_ACC, 0x03) // even parity -> P should be 0
	m.CPU.SetRawSFR(mcs51.SFR_PSW, 0x00)
	base := m.StateDigest()
	m.CPU.SetRawSFR(mcs51.SFR_PSW, mcs51.PSW_P) // stale P=1
	if got := m.StateDigest(); got != base {
		t.Fatalf("StateDigest varied with stale PSW_P: got %x, want %x", got, base)
	}
	if m.CPU.RawSFR(mcs51.SFR_PSW)&mcs51.PSW_P == 0 {
		t.Fatal("StateDigest mutated CPU.SFR[SFR_PSW]")
	}

	// Isolate Flash.busyUntil from StatusReg and SFR_FLASH_* registers.
	mBusy := newClean()
	mBusy.Flash.StatusReg = 0x02 // WEL
	mBusy.CPU.SetRawSFR(soc.SFR_FLASH_TCONF, 0x19)
	mBusy.CPU.SetRawSFR(soc.SFR_FLASH_CMD, soc.SPICmdWriteStatus)
	mBusy.CPU.SetRawSFR(soc.SFR_FLASH_DATA0, 0x00)
	mBusy.CPU.WriteDirect(soc.SFR_FLASH_EXEC, 0x04) // sets StatusReg=0x01, busyUntil=32
	if mBusy.Flash.StatusReg != 0x01 {
		t.Fatalf("expected StatusReg=0x01 (BUSY) after WriteStatus, got 0x%02X", mBusy.Flash.StatusReg)
	}
	mNoBusy := newClean()
	mNoBusy.CPU.SFR = mBusy.CPU.SFR
	mNoBusy.Flash.StatusReg = mBusy.Flash.StatusReg
	if mBusy.StateDigest() == mNoBusy.StateDigest() {
		t.Fatal("StateDigest did not distinguish Flash.busyUntil=32 from busyUntil=0")
	}

	cases := []struct {
		name   string
		mutate func(m *Machine)
	}{
		{"CPU.int0Low", func(m *Machine) { m.CPU.SetINT0Pin(false) }},
		{"CPU.int1Low", func(m *Machine) { m.CPU.SetINT1Pin(false) }},
		{"CPU.pfiPin", func(m *Machine) { m.CPU.SetPFI(true) }},
		{"CPU.halted", func(m *Machine) { m.CPU.Halt() }},
		{"CPU.serial0TXRemaining", func(m *Machine) { m.CPU.StartSerial0TX(55) }},
		{"Flash.StatusReg", func(m *Machine) { m.Flash.StatusReg = 0x02 }},
		{"UART.rxBuf", func(m *Machine) { m.UART.Send([]byte{'z'}) }},
		{"UART.rxReadyCycle", func(m *Machine) {
			m.CPU.SetRawSFR(mcs51.SFR_SCON, 0x01)
			m.CPU.WriteDirect(mcs51.SFR_SCON, 0x00)
		}},
		{"NIC.rxQueue", func(m *Machine) {
			f := m.Fabric.(*rtl837x.Fabric)
			f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= rtl837x.NICRXCtrlEnBit
			f.NIC.InjectRXFrameWithReason(make([]byte, 60), 4, 0)
		}},
		{"Machine.resetCount", func(m *Machine) { m.resetCount.Add(1) }},
		{"Machine.secCycleAccum", func(m *Machine) { m.secCycleAccum = 123 }},
		{"Machine.emuTimeUs", func(m *Machine) { m.emuTimeUs = 456 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m2 := newClean()
			before := m2.StateDigest()
			tc.mutate(m2)
			if after := m2.StateDigest(); after == before {
				t.Fatalf("StateDigest did not change after mutating %s", tc.name)
			}
		})
	}
}

func runReplaySchedule(t *testing.T, newMachine func(*bytes.Buffer) *Machine, events []InputEvent, steps []int, useUntilCycle bool, targetCycles []uint64) ([32]byte, []byte, []egressRecord, uint64) {
	t.Helper()
	var serial bytes.Buffer
	m := newMachine(&serial)
	var egress []egressRecord
	m.SetEgressSink(func(port uint8, frame []byte) {
		egress = append(egress, egressRecord{port: port, frame: bytes.Clone(frame)})
	})
	m.Schedule(events...)
	if useUntilCycle {
		for _, tc := range targetCycles {
			m.StepUntilCycle(tc)
		}
	} else {
		for _, s := range steps {
			m.StepBatch(s)
		}
	}
	for p := range m.NumChipPorts() {
		if drops := m.EgressDrops(p); drops != 0 {
			t.Fatalf("EgressDrops(%d) = %d, want 0", p, drops)
		}
	}
	return m.StateDigest(), serial.Bytes(), egress, m.Cycles()
}

func TestSyntheticReplayBatchInvariance(t *testing.T) {
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	events := []InputEvent{
		{Cycle: 3, Kind: InputAttach, Port: 1},
		{Cycle: 7, Kind: InputAttach, Port: 2},
		{Cycle: 11, Kind: InputSpeed, Port: 2, Speed: soc.Speed1000M},
		{Cycle: 17, Kind: InputFrame, Port: 1, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x11}, 0x0806)},
		{Cycle: 23, Kind: InputSerial, Data: []byte("abc")},
		{Cycle: 31, Kind: InputFrame, Port: 2, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x22}, 0x0800)},
		{Cycle: 47, Kind: InputDetach, Port: 2},
		{Cycle: 53, Kind: InputFrame, Port: 1, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0x33}, 0x0806)},
	}
	const totalSteps = 100
	uniform := []int{20, 20, 20, 20, 20}
	irregular := []int{1, 13, 7, 29, 3, 19, 11, 17} // sums to 100; events fall mid-batch

	families := []struct {
		name string
		ctor func(*bytes.Buffer) *Machine
	}{
		{
			name: "rtl837x",
			ctor: func(serial *bytes.Buffer) *Machine {
				m, err := New(minimalLoopImage(), firmware.ImageInfo{
					Kind:           firmware.ImageKindFullUnmanaged,
					ChipFamily:     chip.FamilyRTL837x,
					ExpectedChipID: chip.IDRTL8373,
				}, Options{SerialOut: serial})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				programRTL837xVendorRegs(m.Fabric.(*rtl837x.Fabric).ASIC)
				return m
			},
		},
		{
			name: "rtl8367",
			ctor: func(serial *bytes.Buffer) *Machine {
				m, err := New(minimalLoopImage(), firmware.ImageInfo{
					Profile:        firmware.ProfileTPLinkEasySmart,
					Kind:           firmware.ImageKindFullManaged,
					ChipFamily:     chip.FamilyRTL8367,
					ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
				}, Options{SerialOut: serial})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				return m
			},
		},
	}

	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			d0, s0, e0, finalCycle := runReplaySchedule(t, fam.ctor, events, uniform, false, nil)
			if sum := 0; true {
				for _, x := range irregular {
					sum += x
				}
				if sum != totalSteps {
					t.Fatalf("irregular sum = %d, want %d", sum, totalSteps)
				}
			}
			d1, s1, e1, _ := runReplaySchedule(t, fam.ctor, events, uniform, false, nil)
			d2, s2, e2, _ := runReplaySchedule(t, fam.ctor, events, irregular, false, nil)
			cycleSplits := []uint64{5, 19, 37, 61, 103, finalCycle}
			d3, s3, e3, _ := runReplaySchedule(t, fam.ctor, events, nil, true, cycleSplits)

			for name, res := range map[string]struct {
				d [32]byte
				s []byte
				e []egressRecord
			}{
				"repeat":    {d1, s1, e1},
				"irregular": {d2, s2, e2},
				"until":     {d3, s3, e3},
			} {
				if res.d != d0 || !bytes.Equal(res.s, s0) || !equalEgress(res.e, e0) {
					t.Fatalf("%s diverged from baseline:\n  digest match=%v (got %x want %x)\n  serial match=%v\n  egress match=%v (got %d want %d)",
						name, res.d == d0, res.d, d0, bytes.Equal(res.s, s0), equalEgress(res.e, e0), len(res.e), len(e0))
				}
			}
		})
	}
}

func TestFirmwareReplayDeterminism(t *testing.T) {
	if testing.Short() {
		t.Skip("replays real firmware")
	}

	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	events := []InputEvent{
		{Cycle: 1_234_567, Kind: InputAttach, Port: 4},
		{Cycle: 2_345_679, Kind: InputAttach, Port: 5},
		{Cycle: 3_456_781, Kind: InputSpeed, Port: 4, Speed: soc.Speed1000M},
		{Cycle: 5_678_903, Kind: InputFrame, Port: 4, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0xA1}, 0x0806)},
		{Cycle: 9_876_541, Kind: InputSerial, Data: []byte("stat\r")},
		{Cycle: 12_345_679, Kind: InputFrame, Port: 5, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0xB2}, 0x0806)},
		{Cycle: 15_432_109, Kind: InputDetach, Port: 5},
		{Cycle: 18_765_431, Kind: InputFrame, Port: 4, Data: makeTestEth(bcast, [6]byte{0x02, 0, 0, 0, 0, 0xC3}, 0x0800)},
	}

	// 20M instructions in uniform 100k batches vs irregular prime-sized batches summing to 20M.
	const totalSteps = 20_000_000
	uniform := slices.Repeat([]int{100_000}, totalSteps/100_000)
	irregular := []int{
		137_029, 251_003, 99_991, 412_337, 17_389,
		503_221, 77_773, 311_119, 1_000_003, 63_199,
		888_887, 45_673, 721_997, 293_117, 199_999,
	}
	var sum int
	for _, s := range irregular {
		sum += s
	}
	irregular = append(irregular, totalSteps-sum)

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
			ctor := func(serial *bytes.Buffer) *Machine {
				m, err := New(raw, info, Options{SerialOut: serial})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				return m
			}

			d0, s0, e0, finalCycle := runReplaySchedule(t, ctor, events, uniform, false, nil)
			d1, s1, e1, _ := runReplaySchedule(t, ctor, events, uniform, false, nil)
			d2, s2, e2, _ := runReplaySchedule(t, ctor, events, irregular, false, nil)
			cycleSplits := []uint64{
				1_111_111, 2_500_003, 5_678_903, 10_000_019,
				15_432_109, 19_123_457, finalCycle,
			}
			d3, s3, e3, _ := runReplaySchedule(t, ctor, events, nil, true, cycleSplits)

			for name, res := range map[string]struct {
				d [32]byte
				s []byte
				e []egressRecord
			}{
				"repeat":    {d1, s1, e1},
				"irregular": {d2, s2, e2},
				"until":     {d3, s3, e3},
			} {
				if res.d != d0 || !bytes.Equal(res.s, s0) || !equalEgress(res.e, e0) {
					t.Fatalf("%s diverged from baseline (finalCycle=%d):\n  digest match=%v (got %x want %x)\n  serial match=%v (got %d want %d bytes)\n  egress match=%v (got %d want %d frames)",
						name, finalCycle, res.d == d0, res.d, d0, bytes.Equal(res.s, s0), len(res.s), len(s0), equalEgress(res.e, e0), len(res.e), len(e0))
				}
			}
		})
	}
}
