package machine

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
)

func countNonZero(buf []byte) int {
	n := 0
	for _, b := range buf {
		if b != 0 {
			n++
		}
	}
	return n
}

func TestMachineEdgeMapAndRestore(t *testing.T) {
	raw := hotLoopTestImage()
	info := firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8373,
	}

	// Uninstrumented baseline.
	var baseSerial bytes.Buffer
	base, err := New(raw, info, Options{SerialOut: &baseSerial})
	if err != nil {
		t.Fatalf("New base: %v", err)
	}
	var baseEgress []egressRecord
	base.SetEgressSink(func(port uint8, frame []byte) {
		baseEgress = append(baseEgress, egressRecord{port: port, frame: bytes.Clone(frame)})
	})
	base.StepBatch(200)
	base.StepUntilCycle(base.Cycles() + 200)
	wantDigest := base.StateDigest()

	// Instrumented machine.
	var instSerial bytes.Buffer
	m, err := New(raw, info, Options{SerialOut: &instSerial})
	if err != nil {
		t.Fatalf("New inst: %v", err)
	}
	var instEgress []egressRecord
	m.SetEgressSink(func(port uint8, frame []byte) {
		instEgress = append(instEgress, egressRecord{port: port, frame: bytes.Clone(frame)})
	})

	if err := m.SetEdgeMap(make([]byte, 30)); err == nil {
		t.Fatal("SetEdgeMap(30) succeeded, want error")
	}
	if err := m.SetISREdgeMap(make([]byte, 30)); err == nil {
		t.Fatal("SetISREdgeMap(30) succeeded, want error")
	}

	mainBuf := make([]byte, 65536)
	isrBuf := make([]byte, 65536)
	if err := m.SetEdgeMap(mainBuf); err != nil {
		t.Fatalf("SetEdgeMap: %v", err)
	}
	if err := m.SetISREdgeMap(isrBuf); err != nil {
		t.Fatalf("SetISREdgeMap: %v", err)
	}

	snap := m.Snapshot()
	m.StepBatch(200)
	m.StepUntilCycle(m.Cycles() + 200)

	if m.StateDigest() != wantDigest {
		t.Fatalf("StateDigest mismatch with edge maps attached")
	}
	if !bytes.Equal(instSerial.Bytes(), baseSerial.Bytes()) || !equalEgress(instEgress, baseEgress) {
		t.Fatalf("serial/egress mismatch with edge maps attached")
	}
	if countNonZero(mainBuf) == 0 {
		t.Fatal("expected non-zero edges in mainBuf")
	}

	wantMain := bytes.Clone(mainBuf)
	wantISR := bytes.Clone(isrBuf)

	// Restore resets edgePrev and keeps wiring; caller clears slices for identical replay.
	if err := m.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if countNonZero(mainBuf) == 0 {
		t.Fatal("Restore cleared caller-owned mainBuf")
	}
	clear(mainBuf)
	clear(isrBuf)
	m.ResetEdgeState()
	m.StepBatch(200)
	m.StepUntilCycle(m.Cycles() + 200)
	if !bytes.Equal(mainBuf, wantMain) || !bytes.Equal(isrBuf, wantISR) {
		t.Fatal("replay after Restore did not produce identical edge maps")
	}
}

func hotLoopTestImage() []byte {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	// Code 0x0000: LJMP 0x0030
	raw[2+0x0000], raw[2+0x0001], raw[2+0x0002] = 0x02, 0x00, 0x30
	// Code 0x0030: MOV R7, #8; loop: DJNZ R7, loop; SJMP 0x0030
	copy(raw[2+0x0030:], []byte{0x7F, 0x08, 0xDF, 0xFE, 0x80, 0xFA})
	return raw
}

func TestFirmwareEdgeMapDeterminism(t *testing.T) {
	if testing.Short() {
		t.Skip("replays real firmware")
	}

	cases := []struct {
		path       string
		waitPrompt string
		bootSteps  int
		runSteps   int
	}{
		{
			path:       "../../firmwares/SWTG118AS-v2.0.bin",
			waitPrompt: uBootPrompt,
			runSteps:   2_000_000,
		},
		{
			path:      "../../firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin",
			bootSteps: 5_000_000,
			runSteps:  2_000_000,
		},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			var m *Machine
			if tc.waitPrompt != "" {
				var serialLog *bytes.Buffer
				m, serialLog = newFirmwareMachine(t, tc.path)
				bootUntil(t, m, serialLog, tc.waitPrompt, 1500, 100_000)
			} else {
				testfw.Require(t, tc.path)
				raw, info, err := firmware.LoadReadOnly(tc.path)
				if err != nil {
					t.Fatalf("LoadReadOnly: %v", err)
				}
				m, err = New(raw, info, Options{})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				m.StepBatch(tc.bootSteps)
			}
			snap := m.Snapshot()

			// Uninstrumented baseline.
			m.StepBatch(tc.runSteps)
			wantDigest := m.StateDigest()

			// First instrumented run.
			if err := m.Restore(snap); err != nil {
				t.Fatalf("Restore 1: %v", err)
			}
			mainBuf := make([]byte, 65536)
			isrBuf := make([]byte, 65536)
			if err := m.SetEdgeMap(mainBuf); err != nil {
				t.Fatalf("SetEdgeMap: %v", err)
			}
			if err := m.SetISREdgeMap(isrBuf); err != nil {
				t.Fatalf("SetISREdgeMap: %v", err)
			}
			m.StepBatch(tc.runSteps)
			if m.StateDigest() != wantDigest {
				t.Fatal("instrumented StateDigest differed from baseline")
			}
			mainHits := countNonZero(mainBuf)
			isrHits := countNonZero(isrBuf)
			if mainHits == 0 {
				t.Fatal("expected non-zero main-line edges")
			}
			if isrHits == 0 {
				t.Fatal("expected non-zero ISR edges")
			}
			wantMain := bytes.Clone(mainBuf)
			wantISR := bytes.Clone(isrBuf)

			// Restore, clear caller maps, replay -> byte-identical edge maps.
			if err := m.Restore(snap); err != nil {
				t.Fatalf("Restore 2: %v", err)
			}
			clear(mainBuf)
			clear(isrBuf)
			m.StepBatch(tc.runSteps)
			if !bytes.Equal(mainBuf, wantMain) {
				t.Fatal("main edge map differed across deterministic replay")
			}
			if !bytes.Equal(isrBuf, wantISR) {
				t.Fatal("ISR edge map differed across deterministic replay")
			}
			t.Logf("%s: main_edges=%d isr_edges=%d", tc.path, mainHits, isrHits)
		})
	}
}
