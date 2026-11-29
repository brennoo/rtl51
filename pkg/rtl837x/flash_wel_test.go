package rtl837x

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// flashOp drives the flash controller SFRs the way the firmware driver does.
func flashOp(s *SoC, tconf, cmd byte, addr uint32, data [4]byte) {
	c := s.CPU
	c.SetRawSFR(SFR_FLASH_TCONF, tconf)
	c.SetRawSFR(SFR_FLASH_CMD, cmd)
	c.SetRawSFR(SFR_FLASH_ADDR0, byte(addr))
	c.SetRawSFR(SFR_FLASH_ADDR8, byte(addr>>8))
	c.SetRawSFR(SFR_FLASH_ADDR16, byte(addr>>16))
	c.SetRawSFR(SFR_FLASH_DATA0, data[0])
	c.SetRawSFR(SFR_FLASH_DATA8, data[1])
	c.SetRawSFR(SFR_FLASH_DATA16, data[2])
	c.SetRawSFR(SFR_FLASH_DATA24, data[3])
	c.WriteDirect(mcs51.SFR_P0, 0x04) // SFR_FLASH_EXEC GO
}

func writeEnable(s *SoC) { flashOp(s, 0x18, SPICmdWriteEnable, 0, [4]byte{}) }

// SPI NOR ignores program, erase and status writes unless Write Enable set the WEL bit first, and
// clears WEL when the operation finishes.
func TestFlashWritesNeedWriteEnable(t *testing.T) {
	const addr = 0x30000
	s := newLoopSoC(t)
	fc := s.Flash
	fc.OTP[0] = 0xFF

	flashOp(s, 0x0C, SPICmdPageProgram, addr, [4]byte{0x11, 0x22, 0x33, 0x44})
	if fc.Data[addr] != 0xFF {
		t.Fatalf("page program without WEL changed flash: 0x%02X", fc.Data[addr])
	}
	writeEnable(s)
	if fc.StatusReg&0x02 == 0 {
		t.Fatal("Write Enable did not set WEL")
	}
	flashOp(s, 0x0C, SPICmdPageProgram, addr, [4]byte{0x11, 0x22, 0x33, 0x44})
	if got := [4]byte(fc.Data[addr : addr+4]); got != [4]byte{0x11, 0x22, 0x33, 0x44} {
		t.Fatalf("page program with WEL wrote %v", got)
	}
	if fc.StatusReg&0x02 != 0 {
		t.Fatal("WEL still set after page program")
	}

	flashOp(s, 0x08, SPICmdSectorErase, addr, [4]byte{})
	if fc.Data[addr] != 0x11 {
		t.Fatal("sector erase without WEL erased flash")
	}
	writeEnable(s)
	flashOp(s, 0x08, SPICmdSectorErase, addr, [4]byte{})
	if fc.Data[addr] != 0xFF || fc.StatusReg&0x02 != 0 {
		t.Fatalf("sector erase with WEL: data=0x%02X status=0x%02X", fc.Data[addr], fc.StatusReg)
	}

	flashOp(s, 0x0C, SPICmdProgSecReg, 0, [4]byte{0x00, 0x00, 0x00, 0x00})
	if fc.OTP[0] != 0xFF {
		t.Fatal("security register program without WEL changed OTP")
	}
	fc.OTP[0] = 0x55
	flashOp(s, 0x08, SPICmdEraseSecReg, 0, [4]byte{})
	if fc.OTP[0] != 0x55 {
		t.Fatal("security register erase without WEL erased OTP")
	}

	flashOp(s, 0x19, SPICmdWriteStatus, 0, [4]byte{0x7C})
	if fc.StatusReg != 0 {
		t.Fatalf("status write without WEL took effect: 0x%02X", fc.StatusReg)
	}
	writeEnable(s)
	flashOp(s, 0x19, SPICmdWriteStatus, 0, [4]byte{0x7C})
	if fc.StatusReg != 0x7C {
		t.Fatalf("status write with WEL = 0x%02X, want 0x7C with WEL cleared", fc.StatusReg)
	}
}
