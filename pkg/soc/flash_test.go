package soc

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"testing"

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
			fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, tc.size)})
			cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
			fc.AttachSFRs(cpu)

			if got := execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0x00, 0); got != tc.want {
				t.Fatalf("JEDECID = %X, want %X", got, tc.want)
			}
		})
	}

	customID := [3]byte{0x1C, 0x70, 0x15} // EON EN25QH16
	media := FlashMedia{
		Data:    make([]byte, 0x200000),
		JEDECID: &customID,
	}
	fc := NewFlashController(media)
	customID[0] = 0x99 // Verify NewFlashController copied *JEDECID rather than aliasing it.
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
		fcZero := NewFlashController(FlashMedia{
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
	// Default FlashMedia with 0xFF SFDP table.
	var defaultSFDP [256]byte
	for i := range defaultSFDP {
		defaultSFDP[i] = 0xFF
	}
	fcDefault := NewFlashController(FlashMedia{
		Data: make([]byte, 0x80000),
		SFDP: defaultSFDP,
	})
	cpuDefault := mcs51.NewCPU(func(uint16) byte { return 0 })
	fcDefault.AttachSFRs(cpuDefault)
	if got := execFlashRead(cpuDefault, 0x04, SPICmdReadSFDP, 0x08, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("default SFDP = %X, want FF FF FF FF", got)
	}

	var media FlashMedia
	media.Data = make([]byte, 0x200000)
	copy(media.SFDP[:], []byte{'S', 'F', 'D', 'P', 0x06, 0x01, 0x01, 0xFF})
	media.SFDP[0xFE] = 0xAA
	media.SFDP[0xFF] = 0x55

	fc := NewFlashController(media)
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

func execFlashCmd(cpu *mcs51.CPU, tconf, cmd byte, addr uint32, data byte) {
	cpu.SetRawSFR(SFR_FLASH_TCONF, tconf)
	cpu.SetRawSFR(SFR_FLASH_CMD, cmd)
	cpu.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
	cpu.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
	cpu.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
	cpu.SetRawSFR(SFR_FLASH_DATA0, data)
	cpu.WriteDirect(SFR_FLASH_EXEC, 0x04)
}

func TestFlashWritesNeedWriteEnable(t *testing.T) {
	const addr = 0x30000
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)
	writeEnable := func() { execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0) }

	execFlashCmd(cpu, 0x09, SPICmdPageProgram, addr, 0x11)
	if fc.Data[addr] != 0xFF {
		t.Fatalf("page program without WEL wrote 0x%02X", fc.Data[addr])
	}
	writeEnable()
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, addr, 0x11)
	if fc.Data[addr] != 0x11 || fc.StatusReg&0x02 != 0 {
		t.Fatalf("page program with WEL: data = 0x%02X, status = 0x%02X", fc.Data[addr], fc.StatusReg)
	}

	execFlashCmd(cpu, 0x08, SPICmdSectorErase, addr, 0)
	if fc.Data[addr] != 0x11 {
		t.Fatal("sector erase without WEL erased flash")
	}
	writeEnable()
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, addr, 0)
	if fc.Data[addr] != 0xFF {
		t.Fatalf("sector erase with WEL left 0x%02X", fc.Data[addr])
	}

	execFlashCmd(cpu, 0x19, SPICmdWriteStatus, 0, 0x7C)
	if fc.StatusReg != 0 {
		t.Fatalf("status write without WEL: 0x%02X", fc.StatusReg)
	}
	writeEnable()
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus, 0, 0x7C)
	if fc.StatusReg != 0x7C {
		t.Fatalf("status write with WEL = 0x%02X, want 0x7C", fc.StatusReg)
	}
}

func TestFlashWritesReachCommonCodeOnlyAfterReset(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2], raw[3], raw[4] = 0x00, 0x80, 0xFE
	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)
	fc.AttachSFRs(cpu)

	running := banker.ReadCode(0)
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0, 0)
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 2, 0x12) // flash offset 2 is CODE 0x0000
	if got := banker.ReadCode(0); got != running {
		t.Fatalf("CODE 0x0000 = 0x%02X while running, want 0x%02X until reset", got, running)
	}
	banker.Reset()
	if got := banker.ReadCode(0); got != 0x12 {
		t.Fatalf("CODE 0x0000 = 0x%02X after reset, want 0x12 from flash", got)
	}
}

func TestFlashBlockAndChipErase(t *testing.T) {
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)
	erased := func(from, to int) bool {
		return bytes.Count(fc.Data[from:to], []byte{0xFF}) == to-from
	}
	dirty := func() {
		for i := range fc.Data {
			fc.Data[i] = 0x5A
		}
	}

	for _, tc := range []struct {
		name     string
		tconf    byte
		cmd      byte
		addr     uint32
		from, to int
	}{
		{"32 KB block", 0x08, SPICmdBlockErase32, 0x2A123, 0x28000, 0x30000},
		{"64 KB block", 0x08, SPICmdBlockErase64, 0x2A123, 0x20000, 0x30000},
		{"last 64 KB block", 0x08, SPICmdBlockErase64, 0x7FFFF, 0x70000, 0x80000},
		{"64 KB block past the flash", 0x08, SPICmdBlockErase64, 0x90000, len(fc.Data), len(fc.Data)},
		{"chip (0x60)", 0x08, SPICmdChipErase, 0, 0, len(fc.Data)},
		{"chip (0xC7)", 0x08, SPICmdChipErase2, 0, 0, len(fc.Data)},
		{"chip (0x60) without an address phase", 0x18, SPICmdChipErase, 0, 0, len(fc.Data)},
		{"chip (0xC7) without an address phase", 0x18, SPICmdChipErase2, 0, 0, len(fc.Data)},
	} {
		dirty()
		execFlashCmd(cpu, tc.tconf, tc.cmd, tc.addr, 0)
		if bytes.Count(fc.Data, []byte{0x5A}) != len(fc.Data) {
			t.Fatalf("%s erase ran without Write Enable", tc.name)
		}
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, tc.tconf, tc.cmd, tc.addr, 0)
		if !erased(tc.from, tc.to) {
			t.Errorf("%s erase left data in 0x%X..0x%X", tc.name, tc.from, tc.to)
		}
		if tc.from > 0 && fc.Data[tc.from-1] != 0x5A || tc.to < len(fc.Data) && fc.Data[tc.to] != 0x5A {
			t.Errorf("%s erase reached outside 0x%X..0x%X", tc.name, tc.from, tc.to)
		}
		if fc.StatusReg&0x02 != 0 {
			t.Errorf("%s erase left WEL set", tc.name)
		}
	}
}

func TestFlashLogsUnhandledCommandOnce(t *testing.T) {
	var out bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(prev) })

	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	for _, tconf := range []byte{0x08, 0x09, 0x18, 0x19} {
		for _, wel := range []bool{false, true, true} {
			if wel {
				execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
			}
			execFlashCmd(cpu, tconf, 0x99, 0, 0)
			if got := fc.StatusReg&0x02 != 0; got != wel {
				t.Fatalf("TCONF=0x%02X: unhandled command changed WEL to %v", tconf, got)
			}
		}
		want := fmt.Sprintf("unhandled flash command: TCONF=0x%02X CMD=0x99", tconf)
		if n := strings.Count(out.String(), want); n != 1 {
			t.Fatalf("%q logged %d times, want once: %q", want, n, out.String())
		}
		execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x30000, 0)
	}
}
