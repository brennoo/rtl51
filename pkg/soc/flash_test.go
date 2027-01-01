package soc

import (
	"bytes"
	"fmt"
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
		{name: "1MB", size: 0x100000, want: [4]byte{0xEF, 0x40, 0x14, 0x00}},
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

func execFlashWrite4(cpu *mcs51.CPU, tconf, cmd byte, addr uint32, data [4]byte) {
	cpu.SetRawSFR(SFR_FLASH_TCONF, tconf)
	cpu.SetRawSFR(SFR_FLASH_CMD, cmd)
	cpu.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
	cpu.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
	cpu.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
	cpu.SetRawSFR(SFR_FLASH_DATA0, data[0])
	cpu.SetRawSFR(SFR_FLASH_DATA8, data[1])
	cpu.SetRawSFR(SFR_FLASH_DATA16, data[2])
	cpu.SetRawSFR(SFR_FLASH_DATA24, data[3])
	cpu.WriteDirect(SFR_FLASH_EXEC, 0x04)
}

func waitFlashReady(t *testing.T, cpu *mcs51.CPU) {
	t.Helper()
	for range 128 {
		sr1 := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]
		if sr1&sr1Busy == 0 {
			return
		}
		cpu.Cycles += 16
	}
	t.Fatalf("flash remained BUSY after 2048 cycles (SR1=0x%02X)", execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0])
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
	waitFlashReady(t, cpu)
	if fc.Data[addr] != 0x11 || fc.StatusReg&0x02 != 0 {
		t.Fatalf("page program with WEL: data = 0x%02X, status = 0x%02X", fc.Data[addr], fc.StatusReg)
	}

	execFlashCmd(cpu, 0x08, SPICmdSectorErase, addr, 0)
	if fc.Data[addr] != 0x11 {
		t.Fatal("sector erase without WEL erased flash")
	}
	writeEnable()
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, addr, 0)
	waitFlashReady(t, cpu)
	if fc.Data[addr] != 0xFF {
		t.Fatalf("sector erase with WEL left 0x%02X", fc.Data[addr])
	}

	execFlashCmd(cpu, 0x19, SPICmdWriteStatus, 0, 0x7C)
	if fc.StatusReg != 0 {
		t.Fatalf("status write without WEL: 0x%02X", fc.StatusReg)
	}
	writeEnable()
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus, 0, 0x7C)
	waitFlashReady(t, cpu)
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
	waitFlashReady(t, cpu)
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 2, 0x12) // flash offset 2 is CODE 0x0000
	waitFlashReady(t, cpu)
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
		{"64 KB block past the flash", 0x08, SPICmdBlockErase64, 0x90000, 0x10000, 0x20000},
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
		waitFlashReady(t, cpu)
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

func TestFlashReportsUnhandledCommandOnce(t *testing.T) {
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	// Without an Unsupported reporter, unhandled commands are a safe no-op that preserve WEL.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, 0x99, 0, 0)
	if fc.StatusReg&0x02 == 0 {
		t.Fatal("unhandled command with nil Unsupported cleared WEL")
	}
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x30000, 0)
	waitFlashReady(t, cpu)

	var out strings.Builder
	fc.Unsupported = NewUnsupportedTracker(func(ev UnsupportedEvent) {
		fmt.Fprintf(&out, "%s\n", ev.Detail)
	})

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
		want := fmt.Sprintf("tconf=0x%02X cmd=0x99", tconf)
		if n := strings.Count(out.String(), want); n != 1 {
			t.Fatalf("%q reported %d times, want once: %q", want, n, out.String())
		}
		execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x30000, 0)
		waitFlashReady(t, cpu)
	}
}

func TestFlashSecurityRegistersAddressingAndWrap(t *testing.T) {
	var media FlashMedia
	media.Data = bytes.Repeat([]byte{0xFF}, 0x80000)
	for r := range media.SecReg {
		for i := range media.SecReg[r] {
			media.SecReg[r][i] = 0xFF
		}
	}
	// Seed SecReg[0] (0x1000), SecReg[1] (0x2000), SecReg[2] (0x3000) with distinct markers.
	media.SecReg[0][0x00] = 0x00
	media.SecReg[0][0x01] = 0x01
	media.SecReg[0][0xFE] = 0xFE
	media.SecReg[0][0xFF] = 0xFF
	media.SecReg[1][0x10] = 0xB1
	media.SecReg[2][0x20] = 0xC2

	t.Run("strict_w25q16jv", func(t *testing.T) {
		fc := NewFlashController(media)
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		fc.AttachSFRs(cpu)

		if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, 0x0010FE); got != [4]byte{0xFE, 0xFF, 0x00, 0x01} {
			t.Fatalf("0x48 wrap at 0x10FE = %X, want FE FF 00 01", got)
		}
		if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, 0x002010); got[0] != 0xB1 {
			t.Fatalf("0x48 at 0x2010 = %X, want B1...", got)
		}
		if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, 0x003020); got[0] != 0xC2 {
			t.Fatalf("0x48 at 0x3020 = %X, want C2...", got)
		}
		for _, badAddr := range []uint32{0x000000, 0x000100, 0x004000, 0x011000} {
			if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, badAddr); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
				t.Fatalf("0x48 at invalid addr 0x%06X = %X, want FF FF FF FF", badAddr, got)
			}
			execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
			execFlashWrite4(cpu, 0x0C, SPICmdProgSecReg, badAddr, [4]byte{0x11, 0x22, 0x33, 0x44})
			waitFlashReady(t, cpu)
		}
		if fc.SecReg[0][0] != 0x00 || fc.SecReg[1][0x10] != 0xB1 || fc.SecReg[2][0x20] != 0xC2 {
			t.Fatal("invalid 0x42 addresses modified a security register")
		}

		// Program 0x42 at 0x20FE wraps at 256B page boundary and uses NOR AND semantics.
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashWrite4(cpu, 0x0C, SPICmdProgSecReg, 0x0020FE, [4]byte{0xAA, 0x55, 0x33, 0xCC})
		waitFlashReady(t, cpu)
		if fc.SecReg[1][0xFE] != 0xAA || fc.SecReg[1][0xFF] != 0x55 || fc.SecReg[1][0x00] != 0x33 || fc.SecReg[1][0x01] != 0xCC {
			t.Fatalf("0x42 wrap at 0x20FE wrote [%02X %02X %02X %02X], want AA 55 33 CC",
				fc.SecReg[1][0xFE], fc.SecReg[1][0xFF], fc.SecReg[1][0x00], fc.SecReg[1][0x01])
		}
		if fc.SecReg[2][0x00] != 0xFF || fc.SecReg[2][0x01] != 0xFF {
			t.Fatal("0x42 at 0x20FE spilled into SecReg[2]")
		}
		// NOR AND: programming 0xFF over 0xAA leaves 0xAA; programming 0x0F leaves 0x0A.
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, 0x09, SPICmdProgSecReg, 0x0020FE, 0x0F)
		waitFlashReady(t, cpu)
		if fc.SecReg[1][0xFE] != 0x0A {
			t.Fatalf("0x42 NOR AND = 0x%02X, want 0x0A", fc.SecReg[1][0xFE])
		}

		// Erase 0x44 requires WEL and erases only the addressed 256-byte register.
		execFlashCmd(cpu, 0x08, SPICmdEraseSecReg, 0x002000, 0)
		if fc.SecReg[1][0x10] != 0xB1 {
			t.Fatal("0x44 without WEL erased SecReg[1]")
		}
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, 0x08, SPICmdEraseSecReg, 0x0020AB, 0)
		waitFlashReady(t, cpu)
		if !bytes.Equal(fc.SecReg[1][:], bytes.Repeat([]byte{0xFF}, 256)) {
			t.Fatal("0x44 did not erase SecReg[1]")
		}
		if fc.SecReg[0][0xFE] != 0xFE || fc.SecReg[2][0x20] != 0xC2 {
			t.Fatal("0x44 on SecReg[1] modified SecReg[0] or SecReg[2]")
		}
	})

	t.Run("zero_alias_fm25q16a_mode", func(t *testing.T) {
		m := media
		m.SecRegZeroAlias = true
		fc := NewFlashController(m)
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		fc.AttachSFRs(cpu)

		if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, 0x0000FE); got != [4]byte{0xFE, 0xFF, 0x00, 0x01} {
			t.Fatalf("0x48 alias wrap at 0x0000FE = %X, want FE FF 00 01", got)
		}
		if got := execFlashRead(cpu, 0x04, SPICmdReadSecReg, 0x08, 0x000100); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
			t.Fatalf("0x48 at 0x000100 = %X, want FF FF FF FF", got)
		}
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, 0x09, SPICmdProgSecReg, 0x000010, 0x42)
		waitFlashReady(t, cpu)
		if fc.SecReg[0][0x10] != 0x42 {
			t.Fatalf("0x42 alias at 0x000010 wrote 0x%02X, want 0x42", fc.SecReg[0][0x10])
		}
		// LB1 locks both 0x001000 and the 0x000000 alias.
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, 0x19, SPICmdWriteStatus2, 0, sr2LockLB1)
		waitFlashReady(t, cpu)
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashCmd(cpu, 0x08, SPICmdEraseSecReg, 0x000000, 0)
		waitFlashReady(t, cpu)
		if fc.SecReg[0][0x10] != 0x42 {
			t.Fatal("LB1 failed to protect 0x000000 alias against 0x44 erase")
		}
	})
}

func TestFlashStatusRegistersAndLockBits(t *testing.T) {
	var media FlashMedia
	media.Data = bytes.Repeat([]byte{0xFF}, 0x80000)
	for r := range media.SecReg {
		for i := range media.SecReg[r] {
			media.SecReg[r][i] = 0xFF
		}
	}
	fc := NewFlashController(media)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	// Power-on defaults: SR1=0x00, SR2=0x00, SR3=0x60.
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]; got != 0x00 {
		t.Fatalf("default SR1 = 0x%02X, want 0x00", got)
	}
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus2, 0, 0)[0]; got != 0x00 {
		t.Fatalf("default SR2 = 0x%02X, want 0x00", got)
	}
	if got := execFlashRead(cpu, 0x01, SPICmdReadStatus3, 0, 0)[0]; got != 0x60 {
		t.Fatalf("default SR3 = 0x%02X, want 0x60", got)
	}

	// Writes without WREN (0x06) or VolSRWE (0x50) are ignored.
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus2, 0, 0xFF)
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus3, 0, 0x00)
	if fc.StatusReg2 != 0x00 || fc.StatusReg3 != 0x60 {
		t.Fatalf("status writes succeeded without WREN/VolSRWE: SR2=0x%02X SR3=0x%02X", fc.StatusReg2, fc.StatusReg3)
	}

	// 0x50 Volatile SR Write Enable does NOT set WEL, does NOT enable page program, and reverts on Reset.
	execFlashCmd(cpu, 0x18, SPICmdVolSRWriteEn, 0, 0)
	if fc.StatusReg&sr1WEL != 0 {
		t.Fatal("0x50 set WEL bit")
	}
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x100, 0x55)
	if fc.Data[0x100] != 0xFF {
		t.Fatal("0x50 enabled Page Program")
	}
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus3, 0, 0xFF) // masked to 0x64
	if fc.StatusReg&sr1Busy != 0 {
		t.Fatal("volatile status write entered BUSY")
	}
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus3, 0, 0)[0]; got != 0x64 {
		t.Fatalf("volatile SR3 = 0x%02X, want 0x64", got)
	}
	fc.Reset()
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus3, 0, 0)[0]; got != 0x60 {
		t.Fatalf("SR3 after Reset = 0x%02X, want NV default 0x60", got)
	}

	// 2-byte 0x01 (tconf=0x1A) writes SR1 (DATA0) and SR2 (DATA8), and masks RO/reserved bits.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashWrite4(cpu, 0x1A, SPICmdWriteStatus, 0, [4]byte{0x1C, 0x86 | sr2LockLB2, 0, 0}) // SUS(0x80) and bit2(0x04) masked out; QE(0x02)|LB2(0x10)=0x12 kept
	waitFlashReady(t, cpu)
	if fc.StatusReg != 0x1C || fc.StatusReg2 != (0x02|sr2LockLB2) {
		t.Fatalf("2-byte 0x01: SR1=0x%02X SR2=0x%02X, want 0x1C / 0x%02X", fc.StatusReg, fc.StatusReg2, 0x02|sr2LockLB2)
	}

	// OTP lock bit LB2 (for SecReg[1] at 0x2000) cannot be cleared by 0x06+0x31, 0x50+0x31, or 2-byte 0x01, and survives Reset.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus2, 0, 0x00)
	waitFlashReady(t, cpu)
	execFlashCmd(cpu, 0x18, SPICmdVolSRWriteEn, 0, 0)
	execFlashCmd(cpu, 0x19, SPICmdWriteStatus2, 0, 0x00)
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashWrite4(cpu, 0x1A, SPICmdWriteStatus, 0, [4]byte{0x00, 0x00, 0, 0})
	waitFlashReady(t, cpu)
	fc.Reset()
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus2, 0, 0)[0]; got != sr2LockLB2 {
		t.Fatalf("SR2 after attempted LB2 clear + Reset = 0x%02X, want 0x%02X", got, sr2LockLB2)
	}

	// Locked SecReg[1] rejects 0x42/0x44 while unlocked SecReg[0] and SecReg[2] remain writable/erasable.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdProgSecReg, 0x002000, 0x12)
	waitFlashReady(t, cpu)
	if fc.SecReg[1][0] != 0xFF {
		t.Fatalf("locked SecReg[1] programmed to 0x%02X", fc.SecReg[1][0])
	}
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdProgSecReg, 0x003000, 0x34)
	waitFlashReady(t, cpu)
	if fc.SecReg[2][0] != 0x34 {
		t.Fatalf("unlocked SecReg[2] = 0x%02X, want 0x34", fc.SecReg[2][0])
	}
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdEraseSecReg, 0x003000, 0)
	waitFlashReady(t, cpu)
	if fc.SecReg[2][0] != 0xFF {
		t.Fatalf("unlocked SecReg[2] after 0x44 = 0x%02X, want 0xFF", fc.SecReg[2][0])
	}
}

func TestFlashWriteDisableAndBusyWindow(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1], raw[2], raw[3] = 0x12, 0x34, 0x56, 0x78
	fc := NewFlashController(FlashMedia{Data: raw})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	// WRDI (0x04) clears WEL and VolSRWE.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x18, SPICmdVolSRWriteEn, 0, 0)
	execFlashCmd(cpu, 0x18, SPICmdWriteDisable, 0, 0)
	if fc.StatusReg&sr1WEL != 0 || fc.volSRWriteEn {
		t.Fatalf("WRDI left WEL/volSRWriteEn set: status=0x%02X vol=%v", fc.StatusReg, fc.volSRWriteEn)
	}
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x100, 0x55)
	if fc.Data[0x100] != 0xFF {
		t.Fatal("Page Program succeeded after WRDI")
	}

	// Page Program enters BUSY window: SR1.0==1, reads return 0xFF, writes ignored, status reads work.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x100, 0x55)
	if sr1 := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]; sr1 != sr1Busy {
		t.Fatalf("immediate SR1 after Page Program = 0x%02X, want 0x%02X", sr1, sr1Busy)
	}
	if got := execFlashRead(cpu, 0x11, SPICmdReadStatus3, 0, 0)[0]; got != sr3Default {
		t.Fatalf("SR3 while BUSY = 0x%02X, want 0x%02X", got, sr3Default)
	}
	if got := execFlashRead(cpu, 0x04, SPICmdReadData, 0, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("0x03 read while BUSY = %X, want FF FF FF FF", got)
	}
	if got := execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("0x9F JEDEC while BUSY = %X, want FF FF FF FF", got)
	}
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	if fc.StatusReg&sr1WEL != 0 {
		t.Fatal("WREN succeeded while BUSY")
	}

	// Still BUSY just before busyUntil; clears at busyUntil.
	cpu.Cycles += flashBusyProgramCycles - 1
	if sr1 := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]; sr1 != sr1Busy {
		t.Fatalf("SR1 1 cycle before completion = 0x%02X, want BUSY", sr1)
	}
	cpu.Cycles++
	if sr1 := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]; sr1 != 0x00 {
		t.Fatalf("SR1 at completion = 0x%02X, want 0x00", sr1)
	}
	if got := execFlashRead(cpu, 0x04, SPICmdReadData, 0, 0); got != [4]byte{0x12, 0x34, 0x56, 0x78} {
		t.Fatalf("0x03 read after BUSY = %X, want 12 34 56 78", got)
	}

	// Reset clears BUSY immediately.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x1000, 0)
	if execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]&sr1Busy == 0 {
		t.Fatal("Sector Erase did not enter BUSY")
	}
	fc.Reset()
	if sr1 := execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0]; sr1 != 0x00 {
		t.Fatalf("SR1 after Reset = 0x%02X, want 0x00", sr1)
	}
}

func TestFlashUnknownReadCmdDoesNotReadData(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1], raw[2], raw[3] = 0xDE, 0xAD, 0xBE, 0xEF
	tracker := NewUnsupportedTracker(nil)
	fc := NewFlashController(FlashMedia{Data: raw})
	fc.Unsupported = tracker
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	for _, tconf := range []byte{0x04, 0x11} {
		if got := execFlashRead(cpu, tconf, 0x99, 0x00, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
			t.Fatalf("unknown cmdR=0x99 (tconf=0x%02X) = %X, want FF FF FF FF", tconf, got)
		}
	}
	if got := execFlashRead(cpu, 0x04, 0x00, 0x00, 0); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("unknown cmdR=0x00 = %X, want FF FF FF FF", got)
	}
	if snap := tracker.Snapshot(); len(snap) != 2 || tracker.TotalHits() != 3 {
		t.Fatalf("Unsupported snapshot = %+v (totalHits=%d), want 2 unique / 3 hits", snap, tracker.TotalHits())
	}

	// 4096 distinct (tconf, cmd, cmd_r) combinations must stay bucketed into <= 6 class keys.
	tracker.Reset()
	for i := range 4096 {
		tconf := byte((i >> 8) & 0xFF)
		cmd := byte(i & 0xFF)
		execFlashCmd(cpu, tconf, cmd, 0, 0)
	}
	if tracker.Len() > 6 {
		t.Fatalf("flash unhandled keys unbounded: Len()=%d, want <= 6 (%+v)", tracker.Len(), tracker.Snapshot())
	}

	// Zero-allocation fast path when no UnsupportedReporter is attached.
	fc.Unsupported = nil
	allocs := testing.AllocsPerRun(50, func() {
		fc.logUnhandled(cpu, "single-cmd", 0x18, 0x99, 0x00)
	})
	if allocs != 0 {
		t.Fatalf("logUnhandled with nil reporter allocated %v", allocs)
	}
}

func TestFlashAddressAliasingAndTruncatedTail(t *testing.T) {
	// 512 KB image: addresses >= 0x080000 alias modulo 0x080000, matching CodeBanker.ReadCode.
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[0x005234:], []byte{0x11, 0x22, 0x33, 0x44})
	raw[0x07FFFE] = 0xAA
	raw[0x07FFFF] = 0xBB

	fc := NewFlashController(FlashMedia{Data: raw})
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)
	fc.AttachSFRs(cpu)

	// Read at 0x085234 matches 0x005234 and banked code fetch at Bank 1 PC 0x5234 (same aliased address).
	got := execFlashRead(cpu, 0x04, SPICmdReadData, 0, 0x085234)
	want := [4]byte{0x11, 0x22, 0x33, 0x44}
	if got != want {
		t.Fatalf("aliased read 0x085234 = %X, want %X", got, want)
	}
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x01)
	if bankerByte := banker.ReadCode(0x5234); bankerByte != got[0] {
		t.Fatalf("banker.ReadCode(0x5234) = 0x%02X, want aliased flash byte 0x%02X", bankerByte, got[0])
	}
	// Bank 0x0B wraps past 512 KB: 0x004000 + 10*0xC000 + 0x1234 = 0x07D234;
	// Bank 0x0C wraps past 512 KB: 0x004000 + 11*0xC000 + 0x1234 = 0x089234 & 0x7FFFF = 0x009234.
	raw[0x009234] = 0x77
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x0C)
	if gotBank, gotFlash := banker.ReadCode(0x4000+0x1234), execFlashRead(cpu, 0x04, SPICmdReadData, 0, 0x089234)[0]; gotBank != 0x77 || gotFlash != 0x77 {
		t.Fatalf("wrapped bank 0x0C parity: banker=0x%02X flash=0x%02X want=0x77", gotBank, gotFlash)
	}

	// 4-byte read wrapping past end of 512 KB wraps to 0x000000.
	if wrap := execFlashRead(cpu, 0x04, SPICmdReadData, 0, 0x07FFFE); wrap != [4]byte{0xAA, 0xBB, 0x00, 0x40} {
		t.Fatalf("wrapped read 0x07FFFE = %X, want AA BB 00 40", wrap)
	}

	// Page program at aliased 0x082000 writes 0x002000 and enters BUSY.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x082000, 0x55)
	if fc.StatusReg&sr1Busy == 0 {
		t.Fatal("aliased page program did not enter BUSY")
	}
	waitFlashReady(t, cpu)
	if fc.Data[0x002000] != 0x55 {
		t.Fatalf("aliased page program wrote Data[0x2000] = 0x%02X, want 0x55", fc.Data[0x002000])
	}

	// Sector erase at aliased 0x082000 erases 0x002000..0x002FFF.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x082345, 0)
	waitFlashReady(t, cpu)
	if fc.Data[0x002000] != 0xFF {
		t.Fatalf("aliased sector erase left Data[0x2000] = 0x%02X, want 0xFF", fc.Data[0x002000])
	}

	// Non-power-of-two 192 KB image (enclosing 256 KB mask 0x3FFFF):
	// tail [0x30000, 0x40000) reads 0xFF and drops program/erase without setting BUSY.
	trunc := bytes.Repeat([]byte{0x5A}, 0x30000)
	fcT := NewFlashController(FlashMedia{Data: trunc})
	cpuT := mcs51.NewCPU(func(uint16) byte { return 0 })
	fcT.AttachSFRs(cpuT)

	if got := execFlashRead(cpuT, 0x04, SPICmdReadData, 0, 0x031000); got != [4]byte{0xFF, 0xFF, 0xFF, 0xFF} {
		t.Fatalf("truncated tail read = %X, want FF FF FF FF", got)
	}
	if got := execFlashRead(cpuT, 0x04, SPICmdReadData, 0, 0x02FFFE); got != [4]byte{0x5A, 0x5A, 0xFF, 0xFF} {
		t.Fatalf("boundary tail read = %X, want 5A 5A FF FF", got)
	}
	execFlashCmd(cpuT, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpuT, 0x09, SPICmdPageProgram, 0x031000, 0x11)
	if fcT.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("truncated tail program left SR1 = 0x%02X, want 0x00", fcT.StatusReg)
	}
	execFlashCmd(cpuT, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpuT, 0x08, SPICmdSectorErase, 0x031000, 0)
	if fcT.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("truncated tail erase left SR1 = 0x%02X, want 0x00", fcT.StatusReg)
	}
}

func TestFlashPageProgramWrap256(t *testing.T) {
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashWrite4(cpu, 0x0C, SPICmdPageProgram, 0x0010FE, [4]byte{0xAA, 0x55, 0x12, 0x34})
	waitFlashReady(t, cpu)

	if fc.Data[0x10FE] != 0xAA || fc.Data[0x10FF] != 0x55 || fc.Data[0x1000] != 0x12 || fc.Data[0x1001] != 0x34 {
		t.Fatalf("page wrap bytes = [%02X %02X %02X %02X], want AA 55 12 34",
			fc.Data[0x10FE], fc.Data[0x10FF], fc.Data[0x1000], fc.Data[0x1001])
	}
	if fc.Data[0x1100] != 0xFF || fc.Data[0x1101] != 0xFF {
		t.Fatalf("page wrap spilled into next page: [%02X %02X]", fc.Data[0x1100], fc.Data[0x1101])
	}
}

func TestFlashBlockProtection(t *testing.T) {
	const size = 0x80000 // 512 KB
	setSR := func(cpu *mcs51.CPU, sr1, sr2 byte) {
		execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
		execFlashWrite4(cpu, 0x1A, SPICmdWriteStatus, 0, [4]byte{sr1, sr2, 0, 0})
		waitFlashReady(t, cpu)
	}

	cases := []struct {
		name      string
		sr1       byte
		sr2       byte
		wantStart int
		wantEnd   int
	}{
		{"none", 0x00, 0x00, 0, 0},
		{"cmp_all", 0x00, sr2CMP, 0, size},
		{"bp7_all", 0x1C, 0x00, 0, size},
		{"bp7_cmp_none", 0x1C, sr2CMP, 0, 0},
		{"top_64k", 0x04, 0x00, size - 0x10000, size},
		{"top_128k", 0x08, 0x00, size - 0x20000, size},
		{"bottom_64k", sr1TB | 0x04, 0x00, 0, 0x10000},
		{"bottom_256k", sr1TB | 0x0C, 0x00, 0, 0x40000},
		{"bottom_64k_cmp", sr1TB | 0x04, sr2CMP, 0x10000, size},
		{"top_64k_cmp", 0x04, sr2CMP, 0, size - 0x10000},
		{"sec_top_4k", sr1SEC | 0x04, 0x00, size - 0x1000, size},
		{"sec_top_8k", sr1SEC | 0x08, 0x00, size - 0x2000, size},
		{"sec_top_16k", sr1SEC | 0x0C, 0x00, size - 0x4000, size},
		{"sec_top_32k_bp4", sr1SEC | 0x10, 0x00, size - 0x8000, size},
		{"sec_top_32k_bp5", sr1SEC | 0x14, 0x00, size - 0x8000, size},
		{"sec_top_32k_bp6", sr1SEC | 0x18, 0x00, size - 0x8000, size},
		{"sec_bottom_4k", sr1SEC | sr1TB | 0x04, 0x00, 0, 0x1000},
		{"sec_bottom_32k_cmp", sr1SEC | sr1TB | 0x10, sr2CMP, 0x8000, size},
	}

	for _, tc := range cases {
		t.Run("range/"+tc.name, func(t *testing.T) {
			fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, size)})
			cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
			fc.AttachSFRs(cpu)
			setSR(cpu, tc.sr1, tc.sr2)
			gotStart, gotEnd := fc.protectedRange()
			if gotStart != tc.wantStart || gotEnd != tc.wantEnd {
				t.Fatalf("protectedRange(SR1=0x%02X, SR2=0x%02X) = [0x%X, 0x%X), want [0x%X, 0x%X)",
					tc.sr1, tc.sr2, gotStart, gotEnd, tc.wantStart, tc.wantEnd)
			}
		})
	}

	// Enforce rejection on PageProgram, SectorErase, partial-overlap BlockErase, and ChipErase,
	// while permitting unprotected regions.
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, size)})
	fc.Data[0x70000] = 0x5A
	fc.Data[0x6F000] = 0x5A
	fc.Data[0x10000] = 0x5A
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)
	setSR(cpu, 0x04, 0x00) // Top 64 KB protected: [0x70000, 0x80000)

	// Protected page program dropped without BUSY.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x70000, 0x11)
	if fc.Data[0x70000] != 0x5A || fc.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("protected page program: data=0x%02X SR1=0x%02X", fc.Data[0x70000], fc.StatusReg)
	}

	// Protected 4 KB sector erase dropped without BUSY.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdSectorErase, 0x70000, 0)
	if fc.Data[0x70000] != 0x5A || fc.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("protected sector erase: data=0x%02X SR1=0x%02X", fc.Data[0x70000], fc.StatusReg)
	}

	// Partial-overlap 32 KB block erase [0x68000, 0x70000) does NOT overlap [0x70000, 0x80000) -> succeeds.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdBlockErase32, 0x68000, 0)
	waitFlashReady(t, cpu)
	if fc.Data[0x6F000] != 0xFF || fc.Data[0x70000] != 0x5A {
		t.Fatalf("adjacent block erase: 0x6F000=0x%02X 0x70000=0x%02X", fc.Data[0x6F000], fc.Data[0x70000])
	}

	// Unprotected page program succeeds.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x10000, 0x0A)
	waitFlashReady(t, cpu)
	if fc.Data[0x10000] != 0x0A {
		t.Fatalf("unprotected page program wrote 0x%02X, want 0x0A", fc.Data[0x10000])
	}

	// Partial-overlap 64 KB block erase under Bottom 4 KB protection is rejected.
	setSR(cpu, sr1SEC|sr1TB|0x04, 0x00) // [0x00000, 0x01000) protected
	fc.Data[0x0F000] = 0x5A
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x08, SPICmdBlockErase64, 0x00000, 0)
	if fc.Data[0x0F000] != 0x5A || fc.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("overlapping 64 KB block erase: data=0x%02X SR1=0x%02X", fc.Data[0x0F000], fc.StatusReg)
	}

	// Chip erase rejected when any region is protected.
	execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
	execFlashCmd(cpu, 0x18, SPICmdChipErase, 0, 0)
	if fc.Data[0x10000] != 0x0A || fc.StatusReg&(sr1Busy|sr1WEL) != 0 {
		t.Fatalf("protected chip erase: data=0x%02X SR1=0x%02X", fc.Data[0x10000], fc.StatusReg)
	}
}

func TestFlashWRENPrecedenceOverVolSRWriteEn(t *testing.T) {
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	fc.AttachSFRs(cpu)

	// WREN (0x06) followed by 0x50 followed by 0x01/0x31/0x11 must perform a non-volatile write
	// that enters BUSY, clears WEL, and persists across Reset.
	for _, tc := range []struct {
		name string
		cmd  byte
		val  byte
		read func() byte
	}{
		{"SR1", SPICmdWriteStatus, 0x04, func() byte { return execFlashRead(cpu, 0x11, SPICmdReadStatus, 0, 0)[0] }},
		{"SR2", SPICmdWriteStatus2, 0x02, func() byte { return execFlashRead(cpu, 0x11, SPICmdReadStatus2, 0, 0)[0] }},
		{"SR3", SPICmdWriteStatus3, 0x64, func() byte { return execFlashRead(cpu, 0x11, SPICmdReadStatus3, 0, 0)[0] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
			execFlashCmd(cpu, 0x18, SPICmdVolSRWriteEn, 0, 0)
			if fc.volSRWriteEn {
				t.Fatal("0x50 armed volSRWriteEn while WEL was set")
			}
			execFlashCmd(cpu, 0x19, tc.cmd, 0, tc.val)
			if fc.StatusReg&sr1Busy == 0 {
				t.Fatalf("%s write after WREN+0x50 did not enter BUSY (treated as volatile)", tc.name)
			}
			if fc.StatusReg&sr1WEL != 0 {
				t.Fatalf("%s write after WREN+0x50 left WEL set", tc.name)
			}
			waitFlashReady(t, cpu)
			fc.Reset()
			if got := tc.read(); got != tc.val {
				t.Fatalf("%s after Reset = 0x%02X, want NV 0x%02X", tc.name, got, tc.val)
			}
		})
	}

	// Standalone 0x50 (without WREN) still performs a volatile write cleared by Reset or WRDI.
	execFlashCmd(cpu, 0x18, SPICmdVolSRWriteEn, 0, 0)
	if !fc.volSRWriteEn {
		t.Fatal("standalone 0x50 did not set volSRWriteEn")
	}
	execFlashCmd(cpu, 0x18, SPICmdWriteDisable, 0, 0)
	if fc.volSRWriteEn {
		t.Fatal("WRDI did not clear volSRWriteEn")
	}
}
