package soc

import (
	"encoding/binary"
	"fmt"
	"hash"
	"math/bits"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

var nextFlashSnapID atomic.Uint64

// DW8051 SPI Flash controller SFR addresses.
const (
	SFR_FLASH_EXEC        byte = 0x80 // bit 0: BUSY, bit 2: GO
	SFR_FLASH_MODEB       byte = 0x9A
	SFR_FLASH_CONF_DIV    byte = 0x9B
	SFR_FLASH_CONF_RCMD   byte = 0x9C
	SFR_FLASH_DUMMYCYCLES byte = 0x9D
	SFR_FLASH_TCONF       byte = 0x9E
	SFR_FLASH_ADDR0       byte = 0xA9
	SFR_FLASH_ADDR8       byte = 0xAA
	SFR_FLASH_ADDR16      byte = 0xAB
	SFR_FLASH_DATA0       byte = 0xAC
	SFR_FLASH_DATA8       byte = 0xAD
	SFR_FLASH_DATA16      byte = 0xAE
	SFR_FLASH_DATA24      byte = 0xAF
	SFR_FLASH_CMD_R       byte = 0xB1
	SFR_FLASH_CMD         byte = 0xB2
	SFR_FLASH_CONFIG      byte = 0xBC
)

// SPI Flash command opcodes.
const (
	SPICmdWriteStatus  byte = 0x01
	SPICmdPageProgram  byte = 0x02
	SPICmdReadData     byte = 0x03
	SPICmdWriteDisable byte = 0x04
	SPICmdReadStatus   byte = 0x05
	SPICmdWriteEnable  byte = 0x06
	SPICmdFastRead     byte = 0x0B
	SPICmdWriteStatus3 byte = 0x11
	SPICmdReadStatus3  byte = 0x15
	SPICmdSectorErase  byte = 0x20
	SPICmdWriteStatus2 byte = 0x31
	SPICmdReadStatus2  byte = 0x35
	SPICmdProgSecReg   byte = 0x42
	SPICmdEraseSecReg  byte = 0x44
	SPICmdReadSecReg   byte = 0x48
	SPICmdReadUniqueID byte = 0x4B
	SPICmdVolSRWriteEn byte = 0x50
	SPICmdBlockErase32 byte = 0x52
	SPICmdReadSFDP     byte = 0x5A
	SPICmdChipErase    byte = 0x60
	SPICmdReadJEDECID  byte = 0x9F
	SPICmdFastReadDIO  byte = 0xBB
	SPICmdChipErase2   byte = 0xC7
	SPICmdBlockErase64 byte = 0xD8
)

const (
	sr1Busy   byte = 0x01
	sr1WEL    byte = 0x02
	sr1BPMask byte = 0x1C // BP2:BP0 (bits 4..2)
	sr1TB     byte = 0x20 // TB (bit 5): 0 = Top, 1 = Bottom
	sr1SEC    byte = 0x40 // SEC (bit 6): 0 = 64 KB blocks, 1 = 4 KB sectors

	sr2LockLB1      byte = 0x08
	sr2LockLB2      byte = 0x10
	sr2LockLB3      byte = 0x20
	sr2LockMask     byte = sr2LockLB1 | sr2LockLB2 | sr2LockLB3
	sr2CMP          byte = 0x40 // CMP (bit 6): Complement Protect
	sr2WritableMask byte = 0x7B // CMP (bit 6), LB3..LB1 (bits 5..3), QE (bit 1), SRL (bit 0)

	sr3Default      byte = 0x60 // W25Q16JV default DRV1:DRV0 = 11b (25%)
	sr3WritableMask byte = 0x64 // DRV1 (bit 6), DRV0 (bit 5), WPS (bit 2)

	// Scaled BUSY durations in 4-clock DW8051 instruction cycles: long enough for real firmware
	// 0x05 polls (+20/+45 cycles) to observe SR1.0=1, while keeping 900KB+ Web UI upgrades fast.
	flashBusyWriteStatusCycles uint64 = 32
	flashBusyProgramCycles     uint64 = 64
	flashBusyEraseCycles       uint64 = 256
	flashBusyChipEraseCycles   uint64 = 1024
)

// FlashMedia holds raw physical SPI NOR flash chip contents (memory, UID, W25Q16JV security registers, JEDEC ID, SFDP).
// A nil JEDECID leaves FlashController to select its size-based Winbond default.
type FlashMedia struct {
	Data            []byte
	UID             [8]byte
	SecReg          [3][256]byte
	SecRegZeroAlias bool
	JEDECID         *[3]byte
	SFDP            [256]byte
}

// FlashController emulates the Realtek SPI NOR flash controller + 64-bit Unique ID + 3x256B Security Registers.
// All writes mutate only the in-memory copy-on-write buffer.
type FlashController struct {
	FlashMedia
	StatusReg    byte
	StatusReg2   byte
	StatusReg3   byte
	nvStatusReg1 byte
	nvStatusReg2 byte
	nvStatusReg3 byte
	volSRWriteEn bool
	busyUntil    uint64
	pageStatus   []uint8  // lazy 4 KB page cache: 0=unknown, 1=programmed, 2=erased (not hashed)
	dirtyPages   []uint64 // 1 bit per 4 KB page modified since Snapshot (not hashed)
	dirtyAny     bool
	baseSnapID   uint64
	Unsupported  UnsupportedReporter
	Tracer       *Tracer
}

// NewFlashController creates a copy-on-write FlashController taking ownership of media.Data.
// Callers must clone media.Data beforehand if aliasing with an input buffer is undesired.
func NewFlashController(media FlashMedia) *FlashController {
	if media.JEDECID != nil {
		media.JEDECID = new(*media.JEDECID)
	}
	return &FlashController{
		FlashMedia:   media,
		StatusReg3:   sr3Default,
		nvStatusReg3: sr3Default,
	}
}

// SetTracer attaches a Tracer for TraceFlash telemetry.
func (fc *FlashController) SetTracer(t *Tracer) {
	fc.Tracer = t
}

// Reset clears volatile SPI flash controller state while preserving flash contents, UID, Security Registers,
// non-volatile status registers (including OTP lock bits LB1-LB3), JEDEC ID, and SFDP.
// Program and erase commands commit atomically at command issue time (no partial state), and Reset drops
// BUSY, WEL, and volatile status bits. Whether an external SPI NOR chip physically resets during an SoC
// soft reset is Uncertain (unprobed on physical hardware).
func (fc *FlashController) Reset() {
	fc.StatusReg = fc.nvStatusReg1
	fc.StatusReg2 = fc.nvStatusReg2
	fc.StatusReg3 = fc.nvStatusReg3
	fc.volSRWriteEn = false
	fc.busyUntil = 0
}

// flashAddrMask returns the enclosing power-of-two SPI NOR address mask (chipSize - 1)
// for a buffer of length n.
func flashAddrMask(n int) uint32 {
	if n <= 1 {
		return 0
	}
	return uint32((uint64(1) << bits.Len(uint(n-1))) - 1)
}

func (fc *FlashController) addrMask() uint32 {
	return flashAddrMask(len(fc.Data))
}

func (fc *FlashController) chipSize() int {
	if len(fc.Data) == 0 {
		return 0
	}
	return int(fc.addrMask()) + 1
}

// protectedRange returns the byte range [start, end) currently write-protected by Winbond W25Qxx
// SR1 (BP2..BP0, TB, SEC) and SR2 (CMP) bits over the enclosing power-of-two chip capacity.
func (fc *FlashController) protectedRange() (start, end int) {
	size := fc.chipSize()
	if size == 0 {
		return 0, 0
	}
	bp := (fc.StatusReg & sr1BPMask) >> 2
	tb := (fc.StatusReg & sr1TB) != 0
	sec := (fc.StatusReg & sr1SEC) != 0
	cmp := (fc.StatusReg2 & sr2CMP) != 0

	var protSize int
	switch {
	case bp == 0:
		protSize = 0
	case bp == 7:
		protSize = size
	case sec:
		protSize = min(size, 0x1000<<min(bp-1, 3))
	default:
		protSize = min(size, 0x10000<<(bp-1))
	}

	if protSize == 0 {
		if cmp {
			return 0, size
		}
		return 0, 0
	}
	if protSize >= size {
		if cmp {
			return 0, 0
		}
		return 0, size
	}
	if tb {
		if cmp {
			return protSize, size
		}
		return 0, protSize
	}
	if cmp {
		return 0, size - protSize
	}
	return size - protSize, size
}

func (fc *FlashController) rangeProtected(base, n int) bool {
	protStart, protEnd := fc.protectedRange()
	return n > 0 && protStart < protEnd && base < protEnd && base+n > protStart
}

// AttachSFRs hooks the SPI flash SFRs (0x80) onto the DW8051 CPU.
func (fc *FlashController) AttachSFRs(cpu *mcs51.CPU) {
	cpu.SetSFRHooks(SFR_FLASH_EXEC, func(c *mcs51.CPU, addr byte) byte {
		// Always report not busy (bit 0 = 0).
		return c.RawSFR(addr) &^ 0x05
	}, func(c *mcs51.CPU, addr, val byte) {
		if (val & 0x04) != 0 { // SFR_FLASH_EXEC_GO (bit 2, 0x82)
			fc.execCommand(c)
		}
		c.SetRawSFR(addr, val&^0x05)
	})
}

func (fc *FlashController) flashAddr(cpu *mcs51.CPU) uint32 {
	a0 := uint32(cpu.RawSFR(SFR_FLASH_ADDR0))
	a8 := uint32(cpu.RawSFR(SFR_FLASH_ADDR8))
	a16 := uint32(cpu.RawSFR(SFR_FLASH_ADDR16))
	return (a16 << 16) | (a8 << 8) | a0
}

func (fc *FlashController) setData32(cpu *mcs51.CPU, b [4]byte) {
	cpu.SetRawSFR(SFR_FLASH_DATA0, b[0])
	cpu.SetRawSFR(SFR_FLASH_DATA8, b[1])
	cpu.SetRawSFR(SFR_FLASH_DATA16, b[2])
	cpu.SetRawSFR(SFR_FLASH_DATA24, b[3])
}

func (fc *FlashController) getDataBytes(cpu *mcs51.CPU) [4]byte {
	return [4]byte{
		cpu.RawSFR(SFR_FLASH_DATA0),
		cpu.RawSFR(SFR_FLASH_DATA8),
		cpu.RawSFR(SFR_FLASH_DATA16),
		cpu.RawSFR(SFR_FLASH_DATA24),
	}
}

func (fc *FlashController) secRegIndex(addr uint32) (int, bool) {
	switch addr & 0xFFFF00 {
	case 0x001000:
		return 0, true
	case 0x002000:
		return 1, true
	case 0x003000:
		return 2, true
	case 0x000000:
		if fc.SecRegZeroAlias {
			return 0, true
		}
	}
	return -1, false
}

func (fc *FlashController) secRegLocked(idx int) bool {
	return (fc.StatusReg2 & (sr2LockLB1 << idx)) != 0
}

func (fc *FlashController) refreshBusy(cpu *mcs51.CPU) bool {
	if fc.StatusReg&sr1Busy == 0 {
		return false
	}
	if cpu != nil && cpu.Cycles >= fc.busyUntil {
		fc.StatusReg &^= sr1Busy
		fc.busyUntil = 0
		return false
	}
	return true
}

func (fc *FlashController) startBusy(cpu *mcs51.CPU, cycles uint64) {
	fc.StatusReg &^= sr1WEL
	fc.volSRWriteEn = false
	if cpu == nil || cycles == 0 {
		fc.StatusReg &^= sr1Busy
		fc.busyUntil = 0
		return
	}
	fc.StatusReg |= sr1Busy
	fc.busyUntil = cpu.Cycles + cycles
}

func (fc *FlashController) writeStatus(cpu *mcs51.CPU, cmdW, tconf byte) {
	wel := (fc.StatusReg & sr1WEL) != 0
	if fc.refreshBusy(cpu) || (!wel && !fc.volSRWriteEn) {
		return
	}
	in := fc.getDataBytes(cpu)
	volatile := !wel
	fc.volSRWriteEn = false

	applySR2 := func(val byte) {
		// LB1-LB3 (bits 5..3) are OTP and can never be cleared once set.
		next := (val & sr2WritableMask) | (fc.StatusReg2 & sr2LockMask)
		fc.StatusReg2 = next
		if !volatile {
			fc.nvStatusReg2 = next
		}
	}

	switch cmdW {
	case SPICmdWriteStatus:
		nextSR1 := in[0] &^ (sr1Busy | sr1WEL)
		fc.StatusReg = nextSR1
		if !volatile {
			fc.nvStatusReg1 = nextSR1
		}
		if tconf == 0x1A {
			applySR2(in[1])
		}
	case SPICmdWriteStatus2:
		applySR2(in[0])
	case SPICmdWriteStatus3:
		nextSR3 := in[0] & sr3WritableMask
		fc.StatusReg3 = nextSR3
		if !volatile {
			fc.nvStatusReg3 = nextSR3
		}
	}

	if !volatile {
		fc.startBusy(cpu, flashBusyWriteStatusCycles)
	}
}

func (fc *FlashController) execCommand(cpu *mcs51.CPU) {
	tconf := cpu.RawSFR(SFR_FLASH_TCONF)
	cmdR := cpu.RawSFR(SFR_FLASH_CMD_R)
	cmdW := cpu.RawSFR(SFR_FLASH_CMD)
	addr := fc.flashAddr(cpu)
	busy := fc.refreshBusy(cpu)
	wel := (fc.StatusReg & sr1WEL) != 0 // Program, erase and non-volatile status writes require WEL

	op := "flash-cmd"
	hasAddr := tconf&0x10 == 0

	// In Realtek SPI flash controller (TCONF bit 4 suppresses the 24-bit address phase):
	// - TCONF == 0x11: Read Status Register via CMD_R (0x05/0x35/0x15)
	// - TCONF == 0x18: Single-byte command via CMD (0x04 WRDI, 0x06 WREN, 0x50 VolSRWE, 0x60/0xC7 Chip Erase)
	// - TCONF == 0x19 / 0x1A: Write Status Register via CMD (0x01 SR1/SR1+SR2, 0x31 SR2, 0x11 SR3)
	// - TCONF == 0x08: Erase command via CMD (0x20 Sector Erase, 0x52/0xD8 Block Erase, 0x60/0xC7 Chip Erase,
	//   0x44 Security Register Erase)
	// - TCONF == 0x09..0x0C or 0x48..0x4C: Write 1..4 bytes via CMD (0x02 Page Program, 0x42 Security Register Program)
	// - TCONF == 0x03 or 0x04: Read 3..4 bytes via CMD_R (0x03/0x0B/0xBB Flash Read, 0x4B UID Read,
	//   0x48 Security Register Read, 0x5A SFDP Read, 0x9F JEDEC ID)
	switch {
	case tconf == 0x11 || (tconf < 0x08 && (cmdR == SPICmdReadStatus || cmdR == SPICmdReadStatus2 || cmdR == SPICmdReadStatus3)):
		hasAddr = false
		switch cmdR {
		case SPICmdReadStatus:
			op = "read-status"
			fc.setData32(cpu, [4]byte{fc.StatusReg})
		case SPICmdReadStatus2:
			op = "read-status2"
			fc.setData32(cpu, [4]byte{fc.StatusReg2})
		case SPICmdReadStatus3:
			op = "read-status3"
			fc.setData32(cpu, [4]byte{fc.StatusReg3})
		default:
			fc.logUnhandled(cpu, "read-status", tconf, cmdW, cmdR)
			fc.setData32(cpu, [4]byte{0xFF, 0xFF, 0xFF, 0xFF})
		}

	case tconf == 0x18:
		switch cmdW {
		case SPICmdWriteEnable:
			op = "write-enable"
			if !busy {
				fc.StatusReg |= sr1WEL
				fc.volSRWriteEn = false
			}
		case SPICmdWriteDisable:
			op = "write-disable"
			if !busy {
				fc.StatusReg &^= sr1WEL
				fc.volSRWriteEn = false
			}
		case SPICmdVolSRWriteEn:
			op = "vol-sr-write-enable"
			if !busy && !wel {
				fc.volSRWriteEn = true
			}
		case SPICmdChipErase, SPICmdChipErase2:
			op = "chip-erase"
			if !busy {
				fc.erase(cpu, 0, fc.chipSize(), flashBusyChipEraseCycles)
			}
		default:
			fc.logUnhandled(cpu, "single-cmd", tconf, cmdW, cmdR)
		}

	case tconf == 0x19:
		switch cmdW {
		case SPICmdWriteStatus:
			op = "write-status"
			fc.writeStatus(cpu, cmdW, tconf)
		case SPICmdWriteStatus2:
			op = "write-status2"
			fc.writeStatus(cpu, cmdW, tconf)
		case SPICmdWriteStatus3:
			op = "write-status3"
			fc.writeStatus(cpu, cmdW, tconf)
		default:
			fc.logUnhandled(cpu, "write-status", tconf, cmdW, cmdR)
		}

	case tconf == 0x1A:
		if cmdW != SPICmdWriteStatus {
			fc.logUnhandled(cpu, "write-status", tconf, cmdW, cmdR)
			break
		}
		op = "write-status"
		fc.writeStatus(cpu, cmdW, tconf)

	case tconf == 0x08:
		masked := addr & fc.addrMask()
		switch cmdW {
		case SPICmdSectorErase: // 4 KB
			op = "sector-erase"
			if !busy {
				fc.erase(cpu, int(masked&^0xFFF), 0x1000, flashBusyEraseCycles)
			}
		case SPICmdBlockErase32: // 32 KB
			op = "block-erase-32k"
			if !busy {
				fc.erase(cpu, int(masked&^0x7FFF), 0x8000, flashBusyEraseCycles)
			}
		case SPICmdBlockErase64: // 64 KB
			op = "block-erase-64k"
			if !busy {
				fc.erase(cpu, int(masked&^0xFFFF), 0x10000, flashBusyEraseCycles)
			}
		case SPICmdChipErase, SPICmdChipErase2:
			op, hasAddr = "chip-erase", false
			if !busy {
				fc.erase(cpu, 0, fc.chipSize(), flashBusyChipEraseCycles)
			}
		case SPICmdEraseSecReg:
			op = "erase-secreg"
			if !busy && wel {
				fc.volSRWriteEn = false
				if idx, ok := fc.secRegIndex(addr); ok && !fc.secRegLocked(idx) {
					for i := range fc.SecReg[idx] {
						fc.SecReg[idx][i] = 0xFF
					}
					fc.startBusy(cpu, flashBusyEraseCycles)
				} else {
					fc.StatusReg &^= sr1WEL
				}
			}
		default:
			fc.logUnhandled(cpu, "erase", tconf, cmdW, cmdR)
		}

	case (tconf >= 0x09 && tconf <= 0x0C) || (tconf >= 0x48 && tconf <= 0x4C):
		switch cmdW {
		case SPICmdPageProgram:
			op = "page-program"
		case SPICmdProgSecReg:
			op = "prog-secreg"
		default:
			fc.logUnhandled(cpu, "program", tconf, cmdW, cmdR)
		}
		if op == "flash-cmd" || busy || !wel {
			break
		}
		fc.volSRWriteEn = false
		count := int(tconf & 0x07)
		if count == 0 {
			count = 4
		}
		in := fc.getDataBytes(cpu)
		switch cmdW {
		case SPICmdPageProgram:
			if len(fc.Data) == 0 {
				fc.StatusReg &^= sr1WEL
				break
			}
			mask := fc.addrMask()
			masked := addr & mask
			pageBase := masked &^ 0xFF
			if fc.rangeProtected(int(pageBase), 256) {
				fc.StatusReg &^= sr1WEL
				break
			}
			wrote := false
			for i := range count {
				idx := int((pageBase | ((masked + uint32(i)) & 0xFF)) & mask)
				if idx < len(fc.Data) {
					fc.Data[idx] &= in[i]
					wrote = true
				}
			}
			if wrote {
				fc.markPagesModified(int(pageBase), 256)
				fc.startBusy(cpu, flashBusyProgramCycles)
			} else {
				fc.StatusReg &^= sr1WEL
			}
		case SPICmdProgSecReg:
			if idx, ok := fc.secRegIndex(addr); ok && !fc.secRegLocked(idx) {
				pageOff := int(addr) & 0xFF
				for i := range count {
					fc.SecReg[idx][(pageOff+i)&0xFF] &= in[i]
				}
				fc.startBusy(cpu, flashBusyProgramCycles)
			} else {
				fc.StatusReg &^= sr1WEL
			}
		}

	default:
		// Read operation using CMD_R
		switch cmdR {
		case SPICmdReadUniqueID:
			op, hasAddr = "read-uid", false
			if !busy {
				// On Realtek SPI controller, DUMMYCYCLES (0x9D) == 0x08 (default) shifts 32 dummy bits -> uint32(uid64 >> 32).
				// DUMMYCYCLES (0x9D) == 0x0E (v100.x/v200.x) shifts 6 extra dummy bits -> uint32(uid64 >> 26).
				u64 := binary.BigEndian.Uint64(fc.UID[:])
				shr := uint(32)
				if cpu.RawSFR(SFR_FLASH_DUMMYCYCLES) == 0x0E {
					shr = 26
				}
				var out [4]byte
				binary.BigEndian.PutUint32(out[:], uint32(u64>>shr))
				fc.setData32(cpu, out)
			}

		case SPICmdReadSecReg:
			op = "read-secreg"
			if !busy {
				if idx, ok := fc.secRegIndex(addr); ok {
					var out [4]byte
					readWrapped(fc.SecReg[idx][:], addr, out[:])
					fc.setData32(cpu, out)
				} else {
					fc.setData32(cpu, [4]byte{0xFF, 0xFF, 0xFF, 0xFF})
				}
			}

		case SPICmdReadSFDP:
			op = "read-sfdp"
			if !busy {
				fc.setData32(cpu, fc.readSFDP(addr, cpu.RawSFR(SFR_FLASH_DUMMYCYCLES)))
			}

		case SPICmdReadJEDECID:
			op, hasAddr = "read-jedec-id", false
			if !busy {
				if fc.JEDECID != nil {
					fc.setData32(cpu, [4]byte{fc.JEDECID[0], fc.JEDECID[1], fc.JEDECID[2], 0x00})
					break
				}
				// Winbond W25Qxx (0xEF 0x40 0x13 for 512KB, 0x14 for 1MB, 0x15 for 2MB, 0x16 for 4MB)
				capCode := byte(0x15)
				switch len(fc.Data) {
				case 0x80000:
					capCode = 0x13
				case 0x100000:
					capCode = 0x14
				case 0x400000:
					capCode = 0x16
				}
				fc.setData32(cpu, [4]byte{0xEF, 0x40, capCode, 0x00})
			}

		case SPICmdReadData, SPICmdFastRead, SPICmdFastReadDIO:
			op = "read-data"
			if !busy {
				out := [4]byte{0xFF, 0xFF, 0xFF, 0xFF}
				if len(fc.Data) > 0 {
					mask := fc.addrMask()
					for i := range 4 {
						idx := int((addr + uint32(i)) & mask)
						if idx < len(fc.Data) {
							out[i] = fc.Data[idx]
						}
					}
				}
				fc.setData32(cpu, out)
			}

		default:
			if !busy {
				fc.logUnhandled(cpu, "read", tconf, cmdW, cmdR)
			}
		}
		if busy || op == "flash-cmd" {
			fc.setData32(cpu, [4]byte{0xFF, 0xFF, 0xFF, 0xFF})
		}
	}

	if fc.Tracer.Enabled(TraceFlash) {
		valBytes := fc.getDataBytes(cpu)
		fc.Tracer.EmitCPU(TraceFlash, cpu, TraceEvent{
			Op:       op,
			Target:   "spi-flash",
			Addr:     addr,
			HasAddr:  hasAddr,
			Value:    binary.BigEndian.Uint32(valBytes[:]),
			HasValue: true,
			Detail:   fmt.Sprintf("tconf=0x%02X cmd=0x%02X cmd_r=0x%02X status=0x%02X", tconf, cmdW, cmdR, fc.StatusReg),
		})
	}
}

// readWrapped copies len(dst) bytes from power-of-two buffer buf starting at addr with wraparound.
func readWrapped(buf []byte, addr uint32, dst []byte) {
	mask := len(buf) - 1
	for i := range dst {
		dst[i] = buf[(int(addr)+i)&mask]
	}
}

// readSFDP reads 4 bytes from the 256-byte SFDP parameter table, honoring JESD216's standard 8-dummy-cycle alignment.
func (fc *FlashController) readSFDP(addr uint32, dummyCycles byte) [4]byte {
	var val uint32
	switch {
	case dummyCycles == 8:
		var out [4]byte
		readWrapped(fc.SFDP[:], addr, out[:])
		return out
	case dummyCycles < 8:
		var b [4]byte
		readWrapped(fc.SFDP[:], addr, b[:])
		padBits := uint(8 - dummyCycles)
		val = (^uint32(0) << (32 - padBits)) | (binary.BigEndian.Uint32(b[:]) >> padBits)
	default:
		skipBits := uint(dummyCycles - 8)
		byteSkip := uint32(skipBits / 8)
		bitSkip := skipBits % 8
		var b [5]byte
		readWrapped(fc.SFDP[:], addr+byteSkip, b[:])
		w := uint64(b[0])<<32 |
			uint64(b[1])<<24 |
			uint64(b[2])<<16 |
			uint64(b[3])<<8 |
			uint64(b[4])
		val = uint32((w << bitSkip) >> 8)
	}
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], val)
	return out
}

// PageErased reports whether the 4 KB flash page consists entirely of 0xFF bytes
// (or lies past the end of flash media). Results are cached lazily and invalidated
// on program/erase commands.
func (fc *FlashController) PageErased(page int) bool {
	if fc == nil || page < 0 || (page<<12) >= len(fc.Data) {
		return true
	}
	numPages := (len(fc.Data) + 0xFFF) >> 12
	if len(fc.pageStatus) != numPages {
		fc.pageStatus = make([]uint8, numPages)
	}
	if s := fc.pageStatus[page]; s != 0 {
		return s == 2
	}
	start := page << 12
	end := min(start+0x1000, len(fc.Data))
	for _, b := range fc.Data[start:end] {
		if b != 0xFF {
			fc.pageStatus[page] = 1
			return false
		}
	}
	fc.pageStatus[page] = 2
	return true
}

func (fc *FlashController) markPagesModified(base, n int) {
	if n <= 0 || base >= len(fc.Data) {
		return
	}
	if base < 0 {
		n += base
		base = 0
		if n <= 0 {
			return
		}
	}
	first := base >> 12
	last := min(base+n-1, len(fc.Data)-1) >> 12
	if len(fc.pageStatus) > 0 && first < len(fc.pageStatus) {
		clear(fc.pageStatus[first:min(last+1, len(fc.pageStatus))])
	}
	numPages := (len(fc.Data) + 0xFFF) >> 12
	wantWords := (numPages + 63) >> 6
	if len(fc.dirtyPages) < wantWords {
		grown := make([]uint64, wantWords)
		copy(grown, fc.dirtyPages)
		fc.dirtyPages = grown
	}
	for p := first; p <= last; p++ {
		fc.dirtyPages[p>>6] |= 1 << (uint(p) & 63)
	}
	fc.dirtyAny = true
}

// DirtyPages returns the sorted 4 KB flash page indices modified since creation or the last Snapshot/Restore.
// Returns nil with zero allocations when no pages are dirty.
func (fc *FlashController) DirtyPages() []int {
	if fc == nil || !fc.dirtyAny {
		return nil
	}
	var pages []int
	for w, mask := range fc.dirtyPages {
		for mask != 0 {
			b := bits.TrailingZeros64(mask)
			pages = append(pages, (w<<6)+b)
			mask &= mask - 1
		}
	}
	return pages
}

// erase sets n bytes from base to 0xFF, clipped to the flash size. It needs Write Enable and enters BUSY.
func (fc *FlashController) erase(cpu *mcs51.CPU, base, n int, busyCycles uint64) {
	if (fc.StatusReg & sr1WEL) == 0 {
		return
	}
	fc.volSRWriteEn = false
	if len(fc.Data) == 0 || n <= 0 || fc.rangeProtected(base, n) {
		fc.StatusReg &^= sr1WEL
		return
	}
	end := min(base+n, len(fc.Data))
	if base >= end {
		fc.StatusReg &^= sr1WEL
		return
	}
	for idx := base; idx < end; idx++ {
		fc.Data[idx] = 0xFF
	}
	fc.markPagesModified(base, end-base)
	fc.startBusy(cpu, busyCycles)
}

// logUnhandled reports an unmodeled SPI flash command bucketed by transfer class so fuzzing
// cannot grow the UnsupportedTracker key space without bound.
func (fc *FlashController) logUnhandled(cpu *mcs51.CPU, class string, tconf, cmdW, cmdR byte) {
	if fc.Unsupported == nil {
		return
	}
	key := "unhandled-" + class
	detail := fmt.Sprintf("tconf=0x%02X cmd=0x%02X cmd_r=0x%02X", tconf, cmdW, cmdR)
	ReportUnsupported(fc.Unsupported, "spi-flash", key, detail, cpu)
}

// WriteStateHash writes the deterministic serialized FlashController state to h.
func (fc *FlashController) WriteStateHash(h hash.Hash) {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(len(fc.Data)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(fc.Data)
	_, _ = h.Write(fc.UID[:])
	for i := range fc.SecReg {
		_, _ = h.Write(fc.SecReg[i][:])
	}
	if fc.SecRegZeroAlias {
		buf[0] = 1
	} else {
		buf[0] = 0
	}
	if fc.JEDECID != nil {
		buf[1] = 1
		buf[2], buf[3], buf[4] = fc.JEDECID[0], fc.JEDECID[1], fc.JEDECID[2]
		_, _ = h.Write(buf[:5])
	} else {
		buf[1] = 0
		_, _ = h.Write(buf[:2])
	}
	_, _ = h.Write(fc.SFDP[:])
	buf[0] = fc.StatusReg
	buf[1] = fc.StatusReg2
	buf[2] = fc.StatusReg3
	buf[3] = fc.nvStatusReg1
	buf[4] = fc.nvStatusReg2
	buf[5] = fc.nvStatusReg3
	if fc.volSRWriteEn {
		buf[6] = 1
	} else {
		buf[6] = 0
	}
	_, _ = h.Write(buf[:7])
	binary.LittleEndian.PutUint64(buf[:], fc.busyUntil)
	_, _ = h.Write(buf[:])
}
