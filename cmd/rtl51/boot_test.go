package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/soc"
)

func TestBootEmulatorReturnsAtMaxCycles(t *testing.T) {
	// Minimal image running "SJMP $".
	raw := make([]byte, 0x80000)
	for i := range raw {
		raw[i] = 0xFF
	}
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], []byte{0x80, 0xFE})
	m, err := machine.New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}

	pcapPath := t.TempDir() + "/capture.pcapng"
	done := make(chan error, 1)
	go func() {
		done <- bootEmulator(m, bootOptions{
			httpAddr:  "127.0.0.1:0",
			maxCycles: 1_000_000,
			pcapPath:  pcapPath,
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bootEmulator: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("bootEmulator did not return after reaching -max-cycles")
	}

	raw, err = os.ReadFile(pcapPath)
	if err != nil {
		t.Fatalf("read pcap: %v", err)
	}
	if len(raw) < 28 || binary.LittleEndian.Uint32(raw) != 0x0A0D0D0A {
		t.Fatal("pcap missing SHB")
	}
	var idbs int
	for off := 0; off+8 <= len(raw); {
		blen := int(binary.LittleEndian.Uint32(raw[off+4:]))
		if blen < 12 || off+blen > len(raw) {
			t.Fatalf("invalid pcap block len %d at %d", blen, off)
		}
		if binary.LittleEndian.Uint32(raw[off:]) == 1 {
			idbs++
		}
		off += blen
	}
	if idbs != rtl837x.CPUPort+1 {
		t.Fatalf("pcap IDBs = %d, want %d", idbs, rtl837x.CPUPort+1)
	}

	// Verify -port with simulated link speed applies the configured speed to the attached port.
	img := make([]byte, 0x80000)
	for i := range img {
		img[i] = 0xFF
	}
	img[0], img[1] = 0x00, 0x40
	copy(img[2:], []byte{0x80, 0xFE})
	m2, err := machine.New(img, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	if err := bootEmulator(m2, bootOptions{
		mgmtFrontPort: 1,
		portSpecs:     []string{"2=127.0.0.1:0,speed=1G"},
		maxCycles:     100,
	}); err != nil {
		t.Fatalf("bootEmulator with -port speed: %v", err)
	}
	// After bootEmulator returns, its deferred link.Close() detached port 2, so re-attaching
	// chip port 1 should still reflect the configured 1000M simulated link speed.
	chip2, _ := m2.BoardProfile().ChipPort(2)
	m2.Attach(chip2)
	var nibble uint32
	m2.InspectFabric(func(f fabric.Fabric) {
		nibble = (f.(*rtl837x.Fabric).ASIC.Regs[rtl837x.RegLinks] >> (4 * chip2)) & 0xF
	})
	if nibble != 0x2 {
		t.Fatalf("port 2 speed nibble = 0x%X, want 0x2 (1000M)", nibble)
	}

	// Reject a -port tunnel on the same front port as -mgmt-port.
	if err := bootEmulator(m, bootOptions{
		mgmtFrontPort: 1,
		portSpecs:     []string{"1=127.0.0.1:0"},
		maxCycles:     100,
	}); err == nil {
		t.Fatal("expected error when -port collides with -mgmt-port")
	}
}

func TestBatchDurationIsEmulatedTime(t *testing.T) {
	if got := batchDuration(rtl837x.CyclesPerSecond, rtl837x.CyclesPerSecond); got != time.Second {
		t.Fatalf("one emulated second of cycles = %v, want 1s", got)
	}
	if got := batchDuration(rtl837x.CyclesPerSecond/4, rtl837x.CyclesPerSecond); got != 250*time.Millisecond {
		t.Fatalf("a quarter second of cycles = %v, want 250ms", got)
	}
	if got := batchDuration(15_625_000, 15_625_000); got != time.Second {
		t.Fatalf("one emulated second at 62.5MHz = %v, want 1s", got)
	}
}

func TestBootEmulatorRearmsFastBootAfterSoftReset(t *testing.T) {
	code := []byte{
		0x7A, 0x0A, // MOV R2, #10
		0x79, 0x64, // MOV R1, #100
		0x78, 0x00, // MOV R0, #0
		0xD8, 0xFE, // DJNZ R0, $
		0xD9, 0xFA, // DJNZ R1, 0x0004
		0xDA, 0xF6, // DJNZ R2, 0x0002
		0x75, soc.SFR_REG_ADDRH, byte(rtl837x.RegReset >> 8),
		0x75, soc.SFR_REG_ADDRL, byte(rtl837x.RegReset),
		0x75, soc.SFR_DATA_24, 0,
		0x75, soc.SFR_DATA_16, 0,
		0x75, soc.SFR_DATA_8, 0,
		0x75, soc.SFR_DATA_0, byte(rtl837x.ResetChipBit),
		0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
		0x80, 0xFE, // SJMP $
	}
	raw := make([]byte, 0x80000)
	for i := range raw {
		raw[i] = 0xFF
	}
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)

	m, err := machine.New(raw, firmware.ImageInfo{
		Kind:       firmware.ImageKindFullUnmanaged,
		ChipFamily: chip.FamilyRTL837x,
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	const fastBoot uint64 = 150_000
	var pacedBeforeReset, pacedDuringPostResetBoot, pacedAfterPostResetBoot atomic.Int64
	wall := time.Unix(0, 0)
	done := make(chan error, 1)
	go func() {
		done <- bootEmulatorWithContext(ctx, m, bootOptions{
			fastBootCycles: fastBoot,
			sleep: func(d time.Duration) {
				if m.ResetCount() == 0 {
					pacedBeforeReset.Add(1)
				} else if m.CyclesSinceReset() < fastBoot {
					pacedDuringPostResetBoot.Add(1)
				} else {
					pacedAfterPostResetBoot.Add(1)
				}
				wall = wall.Add(d)
			},
			now: func() time.Time { return wall },
		})
	}()

	deadline := time.Now().Add(10 * time.Second)
	for pacedAfterPostResetBoot.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for post-reset pacing (resets=%d before=%d during=%d after=%d)",
				m.ResetCount(), pacedBeforeReset.Load(), pacedDuringPostResetBoot.Load(), pacedAfterPostResetBoot.Load())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("bootEmulatorWithContext: %v", err)
	}
	if pacedBeforeReset.Load() == 0 {
		t.Fatal("expected pacing sleeps after initial fast-boot window before reset")
	}
	if got := pacedDuringPostResetBoot.Load(); got != 0 {
		t.Fatalf("paced %d times during post-reset fast-boot window, want 0", got)
	}
}

func TestMachineDispatchAndRTL8367Boot(t *testing.T) {
	raw := make([]byte, 0x80000)
	for i := range raw {
		raw[i] = 0xFF
	}
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], []byte{0x80, 0xFE})

	m837x, err := machine.New(raw, firmware.ImageInfo{ChipFamily: chip.FamilyRTL837x}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New(rtl837x): %v", err)
	}
	if _, ok := m837x.Fabric.(*rtl837x.Fabric); !ok {
		t.Fatalf("machine.New(rtl837x) Fabric type = %T, want *rtl837x.Fabric", m837x.Fabric)
	}

	m8367, err := machine.New(raw, firmware.ImageInfo{
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New(rtl8367): %v", err)
	}
	if _, err := machine.New(raw, firmware.ImageInfo{ChipFamily: chip.FamilyUnknown}, machine.Options{}); err == nil {
		t.Fatal("machine.New(FamilyUnknown) succeeded, want error")
	}
	if _, ok := m8367.Fabric.(*rtl8367.Fabric); !ok {
		t.Fatalf("machine.New(rtl8367) Fabric type = %T, want *rtl8367.Fabric", m8367.Fabric)
	}

	pcapPath := t.TempDir() + "/rtl8367.pcapng"
	if err := bootEmulator(m8367, bootOptions{
		mgmtFrontPort: 1,
		portSpecs:     []string{"2=127.0.0.1:0,speed=100M"},
		maxCycles:     1_000,
		pcapPath:      pcapPath,
	}); err != nil {
		t.Fatalf("bootEmulator(rtl8367): %v", err)
	}

	pcapRaw, err := os.ReadFile(pcapPath)
	if err != nil {
		t.Fatalf("read pcap: %v", err)
	}
	var idbs int
	for off := 0; off+8 <= len(pcapRaw); {
		blen := int(binary.LittleEndian.Uint32(pcapRaw[off+4:]))
		if blen < 12 || off+blen > len(pcapRaw) {
			t.Fatalf("invalid pcap block len %d at %d", blen, off)
		}
		if binary.LittleEndian.Uint32(pcapRaw[off:]) == 1 {
			idbs++
		}
		off += blen
	}
	if idbs != int(m8367.NumChipPorts()) || idbs != 11 {
		t.Fatalf("rtl8367 pcap IDBs = %d, want 11", idbs)
	}
}

func TestAllChipFamiliesHaveMachineDescriptor(t *testing.T) {
	count := 0
	for f := range chip.AllFamilies() {
		count++
		if desc, ok := machine.DescriptorForFamily(f); !ok || desc.FabricCtor == nil {
			t.Errorf("machine.DescriptorForFamily missing or nil FabricCtor for chip family %q", f)
		}
	}
	regCount := 0
	for range machine.FamilyDescriptors() {
		regCount++
	}
	if regCount != count {
		t.Errorf("len(machine.FamilyDescriptors) = %d, want %d matching chip.AllFamilies()", regCount, count)
	}
}

func TestBootEmulatorDynamicPacingSamplesClockPerBatch(t *testing.T) {
	// RTL8367 starts at 62.5 MHz (RegDW8051Rdy = 0x0041 -> 15_625_000 cycles/s).
	// After 50_000 steps we change RegDW8051Rdy (0x1336) to 0x0001 (200 MHz -> 50_000_000 cycles/s),
	// which must shrink the paced simulated sleep duration per 25_000-cycle chunk from 1.6 ms to 500 us.
	raw := bytes.Repeat([]byte{0x00}, 0x80000) // NOP loop: 1 cycle per instruction
	raw[0], raw[1] = 0x00, 0x40

	m, err := machine.New(raw, firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(chip.IDRTL8370B),
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	wall := time.Unix(0, 0)
	var switched atomic.Bool
	var slowSleeps, fastSleeps atomic.Int64
	done := make(chan error, 1)
	go func() {
		done <- bootEmulatorWithContext(ctx, m, bootOptions{
			fastBootCycles: 1,
			httpAddr:       "",
			sleep: func(d time.Duration) {
				if !switched.Load() {
					slowSleeps.Add(d.Nanoseconds())
					if slowSleeps.Load() >= int64(3*time.Millisecond) {
						m.InspectFabric(func(f fabric.Fabric) {
							f.(*rtl8367.Fabric).ASIC.WriteReg16(rtl8367.RegDW8051Rdy, 0x0001)
						})
						switched.Store(true)
					}
				} else {
					fastSleeps.Add(d.Nanoseconds())
					if fastSleeps.Load() >= int64(3*time.Millisecond) {
						cancel()
					}
				}
				wall = wall.Add(d)
			},
			now: func() time.Time { return wall },
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bootEmulatorWithContext: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for dynamic pacing clock transition")
	}
	// If cyclesPerSecond stayed cached at 15.625 MHz, advancing 3 ms after switching to 50 MHz
	// would take ~2 batches of 25_000 cycles (50k cycles), whereas live sampling at 50 MHz (500 us/batch)
	// requires 6 batches (~150k cycles). Check cycles advanced past the cached expectation.
	if got := m.Cycles(); got < 150_000 {
		t.Fatalf("total cycles = %d, want >= 150_000 after live 200 MHz speedup", got)
	}
}

func TestBootEmulatorWarnAndStrictUnsupported(t *testing.T) {
	unhandledProgram := func() []byte {
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		copy(raw[2:], []byte{
			0x75, soc.SFR_FLASH_TCONF, 0x18,
			0x75, soc.SFR_FLASH_CMD, 0x99, // unhandled flash command
			0x75, soc.SFR_FLASH_EXEC, 0x04,
			0x80, 0xFE, // SJMP $
		})
		return raw
	}

	t.Run("warn_unsupported_continues_and_summarizes", func(t *testing.T) {
		var errBuf bytes.Buffer
		_, tracker, _, err := buildObservability(obsOptions{warnUnsupported: true}, &errBuf)
		if err != nil {
			t.Fatalf("buildObservability: %v", err)
		}
		m, err := machine.New(unhandledProgram(), firmware.ImageInfo{
			Kind:       firmware.ImageKindFullUnmanaged,
			ChipFamily: chip.FamilyRTL837x,
		}, machine.Options{Unsupported: tracker})
		if err != nil {
			t.Fatalf("machine.New: %v", err)
		}
		if err := bootEmulator(m, bootOptions{
			maxCycles:   100,
			obs:         obsOptions{warnUnsupported: true},
			unsupported: tracker,
			errOut:      &errBuf,
		}); err != nil {
			t.Fatalf("bootEmulator(warn): %v", err)
		}
		out := errBuf.String()
		if !strings.Contains(out, "[rtl51] unsupported: spi-flash:") ||
			!strings.Contains(out, "unsupported features observed (1 unique, 1 total hits)") {
			t.Fatalf("unexpected warn stderr output:\n%s", out)
		}
	})

	t.Run("strict_unsupported_fails_fast", func(t *testing.T) {
		// Emit CMD=0x99 first, then CMD=0x11 immediately after (which sorts earlier alphabetically).
		// Strict mode must halt on the very instruction that triggers CMD=0x99 and never reach 0x11.
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		copy(raw[2:], []byte{
			0x75, soc.SFR_FLASH_TCONF, 0x18,
			0x75, soc.SFR_FLASH_CMD, 0x99, // first unsupported command in time
			0x75, soc.SFR_FLASH_EXEC, 0x04,
			0x75, soc.SFR_FLASH_CMD, 0x11, // second unsupported command (earlier alphabetically)
			0x75, soc.SFR_FLASH_EXEC, 0x04,
			0x80, 0xFE, // SJMP $
		})

		var errBuf bytes.Buffer
		_, tracker, _, err := buildObservability(obsOptions{strictUnsupported: true}, &errBuf)
		if err != nil {
			t.Fatalf("buildObservability: %v", err)
		}
		m, err := machine.New(raw, firmware.ImageInfo{
			Kind:       firmware.ImageKindFullUnmanaged,
			ChipFamily: chip.FamilyRTL837x,
		}, machine.Options{
			Unsupported:       tracker,
			StrictUnsupported: true,
		})
		if err != nil {
			t.Fatalf("machine.New: %v", err)
		}
		err = bootEmulator(m, bootOptions{
			maxCycles:   10_000_000,
			obs:         obsOptions{strictUnsupported: true},
			unsupported: tracker,
			errOut:      &errBuf,
		})
		if err == nil || !strings.Contains(err.Error(), "strict-unsupported triggered") || !strings.Contains(err.Error(), "cmd=0x99") {
			t.Fatalf("expected strict-unsupported error naming cmd=0x99, got %v", err)
		}
		if tracker.Len() != 1 {
			t.Fatalf("tracker.Len() = %d, want 1 (should halt before executing cmd=0x11)", tracker.Len())
		}
		if m.Cycles() >= 50 {
			t.Fatalf("expected immediate halt at first unsupported instruction, ran %d cycles", m.Cycles())
		}
		if !strings.Contains(errBuf.String(), "unsupported features observed (1 unique") {
			t.Fatalf("missing exit summary on strict abort:\n%s", errBuf.String())
		}
	})
}

func TestBuildObservabilityFlags(t *testing.T) {
	tracePath := filepath.Join(t.TempDir(), "trace.jsonl")
	var errBuf bytes.Buffer
	tr, tracker, closer, err := buildObservability(obsOptions{
		explainL2:       true,
		trace:           "reg",
		traceFile:       tracePath,
		traceJSON:       true,
		warnUnsupported: true,
	}, &errBuf)
	if err != nil {
		t.Fatalf("buildObservability: %v", err)
	}
	if tr == nil || !tr.Enabled(soc.TraceSwitch) || !tr.Enabled(soc.TraceReg) || tr.Enabled(soc.TraceFlash) {
		t.Fatalf("unexpected tracer mask: %v", tr.Mask())
	}
	if tracker == nil {
		t.Fatal("expected non-nil UnsupportedTracker")
	}
	tr.Emit(soc.TraceSwitch, soc.TraceEvent{Op: "flood", Target: "rtl8367"})
	_ = closer.Close()

	raw, err := os.ReadFile(tracePath)
	if err != nil || !strings.Contains(string(raw), `"category":"switch"`) {
		t.Fatalf("trace file content = %q (err=%v)", raw, err)
	}

	if _, _, _, err := buildObservability(obsOptions{trace: "not-a-category"}, &errBuf); err == nil {
		t.Fatal("expected invalid -trace error")
	}

	unusedPath := filepath.Join(t.TempDir(), "should_not_exist.log")
	if _, _, _, err := buildObservability(obsOptions{traceFile: unusedPath}, &errBuf); err == nil || !strings.Contains(err.Error(), "-trace-file") {
		t.Fatalf("expected -trace-file without trace category to fail, got %v", err)
	}
	if _, statErr := os.Stat(unusedPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected -trace-file error not to create %s", unusedPath)
	}
	if _, _, _, err := buildObservability(obsOptions{traceJSON: true}, &errBuf); err == nil || !strings.Contains(err.Error(), "-trace-json") {
		t.Fatalf("expected -trace-json without trace category to fail, got %v", err)
	}
}

func TestBootEmulatorTPLinkPatchNoticeAndWriteFlashWarning(t *testing.T) {
	// Construct a valid synthetic TP-Link update image embedding a donor RSA-1024 Microsoft PUBLICKEYBLOB.
	var rawBlob [148]byte
	copy(rawBlob[0:8], []byte{0x06, 0x02, 0x00, 0x00, 0x00, 0xA4, 0x00, 0x00})
	binary.LittleEndian.PutUint32(rawBlob[8:12], 0x31415352) // "RSA1"
	binary.LittleEndian.PutUint32(rawBlob[12:16], 1024)
	binary.LittleEndian.PutUint32(rawBlob[16:20], 65537)
	rawBlob[20] = 0x01  // odd LSB
	rawBlob[147] = 0x81 // 1024-bit MSB >= 0x80
	var b64Blob [200]byte
	base64.StdEncoding.Encode(b64Blob[:], rawBlob[:])

	total := firmware.UpdatePayloadBlock3Offset + firmware.HeaderLength + 0x200
	upd := bytes.Repeat([]byte{0xFF}, total)
	copy(upd[firmware.UpdatePayloadBlock1Offset:], []byte{0x80, 0xFE}) // SJMP $ at CODE 0x1000
	copy(upd[firmware.UpdatePayloadBlock3Offset+firmware.HeaderLength+0x20:], b64Blob[:])
	hdr := firmware.RuntimeHeader{
		Magic:    0x12341085,
		Length:   uint32(total - firmware.HeaderLength),
		Reserved: 0x332255FF,
	}.Encode()
	copy(upd[:firmware.HeaderLength], hdr[:])
	copy(upd[firmware.UpdatePayloadBlock3Offset:], hdr[:])
	sealed, _, err := firmware.UpdateChecksum(upd)
	if err != nil {
		t.Fatalf("UpdateChecksum: %v", err)
	}
	info, err := firmware.Inspect(sealed, "synthetic-tplink-up.bin")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}

	m, err := machine.New(sealed, info, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	if len(m.FlashPatches) != 3 {
		t.Fatalf("m.FlashPatches = %v, want 3 entries", m.FlashPatches)
	}

	outPath := filepath.Join(t.TempDir(), "persisted.bin")
	var errBuf bytes.Buffer
	if err := bootEmulator(m, bootOptions{
		info:           m.Info,
		writeFlashPath: outPath,
		maxCycles:      500,
		errOut:         &errBuf,
	}); err != nil {
		t.Fatalf("bootEmulator: %v", err)
	}

	stderr := errBuf.String()
	for _, want := range []string{
		"[rtl51] Notice: applied 3 in-memory pre-boot flash patch(es) (input file is unchanged):",
		"PUBLICKEYBLOB",
		"0x1FC026..0x1FC0A5",
		"runtime header checksum",
		"[rtl51] Persisted flash image to " + outPath,
		"[rtl51] WARNING: " + outPath + " contains emulator-injected pre-boot flash modifications",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr)
		}
	}

	// Re-booting from the persisted flash image (which already carries a valid emulator SignCheck signature)
	// must apply zero new pre-boot patches and emit neither the notice nor the modification warning.
	savedRaw, savedInfo, err := firmware.LoadReadOnly(outPath)
	if err != nil {
		t.Fatalf("LoadReadOnly(persisted): %v", err)
	}
	mSaved, err := machine.New(savedRaw, savedInfo, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New(persisted): %v", err)
	}
	if len(mSaved.FlashPatches) != 0 {
		t.Fatalf("expected zero FlashPatches on re-booted persisted image, got %v", mSaved.FlashPatches)
	}
	outPath2 := filepath.Join(t.TempDir(), "persisted2.bin")
	var errBuf2 bytes.Buffer
	if err := bootEmulator(mSaved, bootOptions{
		info:           mSaved.Info,
		writeFlashPath: outPath2,
		maxCycles:      500,
		errOut:         &errBuf2,
	}); err != nil {
		t.Fatalf("bootEmulator(persisted): %v", err)
	}
	stderr2 := errBuf2.String()
	if strings.Contains(stderr2, "pre-boot flash") || strings.Contains(stderr2, "WARNING:") {
		t.Fatalf("unexpected patch notice/warning on unpatched boot:\n%s", stderr2)
	}

	// Any non-*machine.Machine soc.SoC implementation also surfaces PreBootPatches() via the interface.
	wrapped := nonMachineSoC{SoC: mSaved, patches: []string{"synthetic interface patch"}}
	outPath3 := filepath.Join(t.TempDir(), "persisted3.bin")
	var errBuf3 bytes.Buffer
	if err := bootEmulator(wrapped, bootOptions{
		info:           mSaved.Info,
		writeFlashPath: outPath3,
		maxCycles:      1000,
		errOut:         &errBuf3,
	}); err != nil {
		t.Fatalf("bootEmulator(nonMachineSoC): %v", err)
	}
	if !strings.Contains(errBuf3.String(), "synthetic interface patch") ||
		!strings.Contains(errBuf3.String(), "WARNING: "+outPath3) {
		t.Fatalf("non-Machine SoC PreBootPatches did not surface:\n%s", errBuf3.String())
	}
}

type nonMachineSoC struct {
	soc.SoC
	patches []string
}

func (s nonMachineSoC) PreBootPatches() []string {
	return s.patches
}
