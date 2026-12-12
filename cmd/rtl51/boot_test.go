package main

import (
	"context"
	"encoding/binary"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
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
		0x75, rtl837x.SFR_REG_ADDRH, byte(rtl837x.RegReset >> 8),
		0x75, rtl837x.SFR_REG_ADDRL, byte(rtl837x.RegReset),
		0x75, rtl837x.SFR_DATA_24, 0,
		0x75, rtl837x.SFR_DATA_16, 0,
		0x75, rtl837x.SFR_DATA_8, 0,
		0x75, rtl837x.SFR_DATA_0, byte(rtl837x.ResetChipBit),
		0x75, rtl837x.SFR_EXEC_GO, rtl837x.ExecWriteReg,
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
