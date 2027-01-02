package machine_test

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func hotLoopFlashImage() []byte {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	// Code offset 0x0000 (file 0x0002): LJMP 0x0030
	raw[2+0x0000], raw[2+0x0001], raw[2+0x0002] = 0x02, 0x00, 0x30
	// Code offset 0x000B (file 0x000D): RETI (Timer 0 ISR)
	raw[2+0x000B] = 0x32
	// Code offset 0x0030: MOV DPTR, #0x0100; MOV R7, #0x40; loop: MOVX A, @DPTR; ADD A, R7; MOVX @DPTR, A; INC DPTR; DJNZ R7, loop; SJMP 0x0030
	prog := []byte{
		0x90, 0x01, 0x00,
		0x7F, 0x40,
		0xE0,
		0x2F,
		0xF0,
		0xA3,
		0xDF, 0xFA,
		0x80, 0xF3,
	}
	copy(raw[2+0x0030:], prog)
	return raw
}

func BenchmarkMachineStepBatch(b *testing.B) {
	raw := hotLoopFlashImage()
	cases := []struct {
		name string
		info firmware.ImageInfo
	}{
		{
			name: "rtl837x",
			info: firmware.ImageInfo{
				Kind:           firmware.ImageKindFullUnmanaged,
				ChipFamily:     chip.FamilyRTL837x,
				ExpectedChipID: chip.IDRTL8373,
			},
		},
		{
			name: "rtl8367",
			info: firmware.ImageInfo{
				Profile:        firmware.ProfileTPLinkEasySmart,
				Kind:           firmware.ImageKindFullManaged,
				ChipFamily:     chip.FamilyRTL8367,
				ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
			},
		},
	}

	const batchSteps = 1000
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			m, err := machine.New(raw, tc.info, machine.Options{})
			if err != nil {
				b.Fatalf("machine.New: %v", err)
			}
			m.CPU.WriteDirect(mcs51.SFR_TMOD, 0x11)
			m.CPU.WriteDirect(mcs51.SFR_TCON, 0x10)
			m.CPU.WriteDirect(mcs51.SFR_RCAP2H, 0xFF)
			m.CPU.WriteDirect(mcs51.SFR_RCAP2L, 0xBD)
			m.CPU.WriteDirect(mcs51.SFR_T2CON, 0x34)
			m.CPU.WriteDirect(mcs51.SFR_SCON, 0x52)
			m.CPU.WriteDirect(mcs51.SFR_IE, 0x82)

			for b.Loop() {
				m.StepBatch(batchSteps)
			}
			b.ReportMetric(float64(m.Cycles())/float64(b.N), "cycles/op")
		})
	}
}

func BenchmarkMachineRestore(b *testing.B) {
	cases := []struct {
		name      string
		flashSize int
		info      firmware.ImageInfo
	}{
		{
			name:      "rtl837x-2MB",
			flashSize: 0x200000,
			info: firmware.ImageInfo{
				Kind:           firmware.ImageKindFullUnmanaged,
				ChipFamily:     chip.FamilyRTL837x,
				ExpectedChipID: chip.IDRTL8373,
			},
		},
		{
			name:      "rtl8367-512KB",
			flashSize: 0x80000,
			info: firmware.ImageInfo{
				Profile:        firmware.ProfileTPLinkEasySmart,
				Kind:           firmware.ImageKindFullManaged,
				ChipFamily:     chip.FamilyRTL8367,
				ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
			},
		},
	}

	for _, tc := range cases {
		raw := bytes.Repeat([]byte{0xFF}, tc.flashSize)
		raw[0], raw[1] = 0x00, 0x40
		raw[2], raw[3] = 0x80, 0xFE

		b.Run(tc.name+"/clean", func(b *testing.B) {
			m, err := machine.New(raw, tc.info, machine.Options{})
			if err != nil {
				b.Fatalf("machine.New: %v", err)
			}
			snap := m.Snapshot()
			b.ReportAllocs()
			for b.Loop() {
				if err := m.Restore(snap); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(tc.name+"/dirty-1-page", func(b *testing.B) {
			m, err := machine.New(raw, tc.info, machine.Options{})
			if err != nil {
				b.Fatalf("machine.New: %v", err)
			}
			snap := m.Snapshot()
			b.ReportAllocs()
			for b.Loop() {
				m.Flash.StatusReg = 0x02 // WEL
				m.CPU.SetRawSFR(soc.SFR_FLASH_TCONF, 0x09)
				m.CPU.SetRawSFR(soc.SFR_FLASH_CMD, soc.SPICmdPageProgram)
				m.CPU.SetRawSFR(soc.SFR_FLASH_ADDR8, 0x50)
				m.CPU.SetRawSFR(soc.SFR_FLASH_DATA0, 0x5A)
				m.CPU.WriteDirect(soc.SFR_FLASH_EXEC, 0x04)
				if err := m.Restore(snap); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
