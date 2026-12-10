package soc

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

func execFlashRead(cpu *mcs51.CPU, tconf, cmdR, dummy byte, addr uint32) [4]byte {
	cpu.SetRawSFR(SFR_FLASH_TCONF, tconf)
	cpu.SetRawSFR(SFR_FLASH_CMD_R, cmdR)
	cpu.SetRawSFR(SFR_FLASH_DUMMYCYCLES, dummy)
	cpu.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
	cpu.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
	cpu.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
	cpu.WriteDirect(SFR_FLASH_EXEC, 0x04)
	return [4]byte{
		cpu.RawSFR(SFR_FLASH_DATA0),
		cpu.RawSFR(SFR_FLASH_DATA8),
		cpu.RawSFR(SFR_FLASH_DATA16),
		cpu.RawSFR(SFR_FLASH_DATA24),
	}
}

func TestFlashJEDECIDDefaultAndCustom(t *testing.T) {
	defaultCases := []struct {
		name string
		size int
		want [4]byte
	}{
		{name: "512KB", size: 0x80000, want: [4]byte{0xEF, 0x40, 0x13, 0x00}},
		{name: "2MB", size: 0x200000, want: [4]byte{0xEF, 0x40, 0x15, 0x00}},
		{name: "4MB", size: 0x400000, want: [4]byte{0xEF, 0x40, 0x16, 0x00}},
		{name: "fallback_other_size", size: 0x1000, want: [4]byte{0xEF, 0x40, 0x15, 0x00}},
	}
	for _, tc := range defaultCases {
		t.Run("default/"+tc.name, func(t *testing.T) {
			fc, err := NewFlashController(bytes.Repeat([]byte{0xFF}, tc.size), firmware.ImageInfo{})
			if err != nil {
				t.Fatalf("NewFlashController: %v", err)
			}
			cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
			fc.AttachSFRs(cpu)

			if got := execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0x00, 0); got != tc.want {
				t.Fatalf("JEDECID = %X, want %X", got, tc.want)
			}
		})
	}

	customID := [3]byte{0x1C, 0x70, 0x15} // EON EN25QH16
	img := firmware.FlashImage{
		Data:    make([]byte, 0x200000),
		JEDECID: &customID,
	}
	fc := NewFlashControllerFromImage(img)
	customID[0] = 0x99 // Verify NewFlashControllerFromImage copied *JEDECID rather than aliasing it.
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	want := [4]byte{0x1C, 0x70, 0x15, 0x00}
	if got := execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0x00, 0); got != want {
		t.Fatalf("custom JEDECID = %X, want %X", got, want)
	}
	fc.Reset()
	if got := execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0x00, 0); got != want {
		t.Fatalf("custom JEDECID after Reset = %X, want %X", got, want)
	}

	t.Run("explicit_all_zero", func(t *testing.T) {
		fcZero := NewFlashControllerFromImage(firmware.FlashImage{
			Data:    make([]byte, 0x200000),
			JEDECID: new([3]byte{}),
		})
		cpuZero := mcs51.NewCPU(func(uint16) byte { return 0 })
		fcZero.AttachSFRs(cpuZero)
		if got := execFlashRead(cpuZero, 0x13, SPICmdReadJEDECID, 0x00, 0); got != ([4]byte{}) {
			t.Fatalf("explicit zero JEDECID = %X, want 00000000", got)
		}
	})
}

func TestFlashReadSFDP(t *testing.T) {
	// Default provisioned FlashImage has an erased all-0xFF SFDP table.
	fcDefault, err := NewFlashController(make([]byte, 0x80000), firmware.ImageInfo{})
	if err != nil {
		t.Fatalf("NewFlashController: %v", err)
	}
	cpuDefault := mcs51.NewCPU(func(uint16) byte { return 0 })
	fcDefault.AttachSFRs(cpuDefault)
	if got := execFlashRead(cpuDefault, 0x04, SPICmdReadSFDP, 0x08, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("default SFDP = %X, want FF FF FF FF", got)
	}

	var img firmware.FlashImage
	img.Data = make([]byte, 0x200000)
	copy(img.SFDP[:], []byte{'S', 'F', 'D', 'P', 0x06, 0x01, 0x01, 0xFF})
	img.SFDP[0xFE] = 0xAA
	img.SFDP[0xFF] = 0x55

	fc := NewFlashControllerFromImage(img)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	for _, tc := range []struct {
		name  string
		dummy byte
		addr  uint32
		want  [4]byte
	}{
		{name: "8_dummy_header", dummy: 0x08, addr: 0x00, want: [4]byte{'S', 'F', 'D', 'P'}},
		{name: "8_dummy_offset4", dummy: 0x08, addr: 0x04, want: [4]byte{0x06, 0x01, 0x01, 0xFF}},
		{name: "8_dummy_wrap_256B", dummy: 0x08, addr: 0xFE, want: [4]byte{0xAA, 0x55, 'S', 'F'}},
		{name: "0_dummy_leading_ff", dummy: 0x00, addr: 0x00, want: [4]byte{0xFF, 'S', 'F', 'D'}},
		{name: "4_dummy_half_byte", dummy: 0x04, addr: 0x00, want: [4]byte{0xF5, 0x34, 0x64, 0x45}},
		{name: "16_dummy_skip_byte", dummy: 0x10, addr: 0x00, want: [4]byte{'F', 'D', 'P', 0x06}},
		{name: "14_dummy_skip_6bits", dummy: 0x0E, addr: 0x00, want: [4]byte{0xD1, 0x91, 0x14, 0x01}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := execFlashRead(cpu, 0x04, SPICmdReadSFDP, tc.dummy, tc.addr); got != tc.want {
				t.Fatalf("SFDP(addr=0x%02X, dummy=0x%02X) = %X, want %X", tc.addr, tc.dummy, got, tc.want)
			}
		})
	}

	fc.Reset()
	if got := execFlashRead(cpu, 0x04, SPICmdReadSFDP, 0x08, 0x00); got != [4]byte{'S', 'F', 'D', 'P'} {
		t.Fatalf("SFDP after Reset = %X, want 53464450", got)
	}
}
