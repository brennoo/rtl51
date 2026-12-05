package rtl837x

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// flashOp runs one flash controller command the way the firmware driver does.
func flashOp(s *SoC, tconf, cmd byte, addr uint32, data byte) {
	c := s.CPU
	c.SetRawSFR(SFR_FLASH_TCONF, tconf)
	c.SetRawSFR(SFR_FLASH_CMD, cmd)
	c.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
	c.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
	c.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
	c.SetRawSFR(SFR_FLASH_DATA0, data)
	c.WriteDirect(mcs51.SFR_P0, 0x04) // SFR_FLASH_EXEC GO
}

func TestFlashWritesNeedWriteEnable(t *testing.T) {
	const addr = 0x30000
	s := newLoopSoC(t)
	fc := s.Flash
	writeEnable := func() { flashOp(s, 0x18, SPICmdWriteEnable, 0, 0) }

	flashOp(s, 0x09, SPICmdPageProgram, addr, 0x11)
	if fc.Data[addr] != 0xFF {
		t.Fatalf("page program without WEL wrote 0x%02X", fc.Data[addr])
	}
	writeEnable()
	flashOp(s, 0x09, SPICmdPageProgram, addr, 0x11)
	if fc.Data[addr] != 0x11 || fc.StatusReg&0x02 != 0 {
		t.Fatalf("page program with WEL: data = 0x%02X, status = 0x%02X", fc.Data[addr], fc.StatusReg)
	}

	flashOp(s, 0x08, SPICmdSectorErase, addr, 0)
	if fc.Data[addr] != 0x11 {
		t.Fatal("sector erase without WEL erased flash")
	}
	writeEnable()
	flashOp(s, 0x08, SPICmdSectorErase, addr, 0)
	if fc.Data[addr] != 0xFF {
		t.Fatalf("sector erase with WEL left 0x%02X", fc.Data[addr])
	}

	flashOp(s, 0x19, SPICmdWriteStatus, 0, 0x7C)
	if fc.StatusReg != 0 {
		t.Fatalf("status write without WEL: 0x%02X", fc.StatusReg)
	}
	writeEnable()
	flashOp(s, 0x19, SPICmdWriteStatus, 0, 0x7C)
	if fc.StatusReg != 0x7C {
		t.Fatalf("status write with WEL = 0x%02X, want 0x7C", fc.StatusReg)
	}
}

func TestFlashBlockAndChipErase(t *testing.T) {
	s := newLoopSoC(t)
	fc := s.Flash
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
		cmd      byte
		addr     uint32
		from, to int
	}{
		{"32 KB block", SPICmdBlockErase32, 0x2A123, 0x28000, 0x30000},
		{"64 KB block", SPICmdBlockErase64, 0x2A123, 0x20000, 0x30000},
		{"last 64 KB block", SPICmdBlockErase64, 0x7FFFF, 0x70000, 0x80000}, // ends at the flash size
		{"chip (0x60)", SPICmdChipErase, 0, 0, len(fc.Data)},
		{"chip (0xC7)", SPICmdChipErase2, 0, 0, len(fc.Data)},
	} {
		dirty()
		flashOp(s, 0x08, tc.cmd, tc.addr, 0)
		if fc.Data[tc.from] != 0x5A {
			t.Fatalf("%s erase ran without Write Enable", tc.name)
		}
		flashOp(s, 0x18, SPICmdWriteEnable, 0, 0)
		flashOp(s, 0x08, tc.cmd, tc.addr, 0)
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
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(log.Default().Writer()) })
	s := newLoopSoC(t)
	for range 3 {
		flashOp(s, 0x18, SPICmdWriteEnable, 0, 0)
		flashOp(s, 0x08, 0x99, 0, 0) // not an erase opcode
	}
	if n := strings.Count(out.String(), "unhandled flash command: TCONF=0x08 CMD=0x99"); n != 1 {
		t.Fatalf("unhandled command logged %d times, want once: %q", n, out.String())
	}
}
