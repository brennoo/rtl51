package soc

import (
	"encoding/binary"
	"hash"
	"math/bits"
	"slices"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// Realtek DW8051 code-banking and flash-to-XDATA mapping SFRs.
const (
	SFR_XDATA_BANK byte = 0x97 // Read-only flash-bank-to-XDATA (0x4000..0xBFFF) selector (0 = SRAM, 1..0x55 = bank, >=0x56 -> Bank 1)
	SFR_BANK_SP_L  byte = 0xB9 // Low byte of 16-bit LE full-descending XDATA stack pointer for SFR_BANK_RET
	SFR_BANK_SP_H  byte = 0xBA // High byte of 16-bit LE full-descending XDATA stack pointer for SFR_BANK_RET
	SFR_BANK_RET   byte = 0xBB // Hardware LIFO port for PSBANK (0x96), backed by XDATA[0xBA:0xB9] with 1-byte TOS latch
)

// Code banking and XDATA mapping parameters verified on RTL8372 silicon:
//   - PSBANK (0x96) decodes banks 1..0x55 (85 * 48 KB + 16 KB = 0x400000, the 4 MB code ceiling);
//     PSBANK == 0 returns 0x00, and PSBANK >= 0x56 clamps back to Bank 1 (0x004000).
//   - SFR_BANK_RET (0xBB) is backed by physical XDATA SRAM at 16-bit pointer 0xBA:0xB9 (bypassing 0x97),
//     with a 1-byte top-of-stack (TOS) cache latched on push and prefetched on pop.
//   - SFR_XDATA_BANK (0x97) maps flash bank [0x0000..0x7FFF] read-only into XDATA 0x4000..0xBFFF
//     independently of PSBANK; writes while 0x97 != 0 are dropped.
const (
	MaxCodeBank         = 0x55
	XDATASRAMLimit      = uint16(0xC000) // 48 KB physical SRAM ceiling on RTL8372 (0x0000..0xBFFF); 0xC000..0xFFFF unmapped
	DefaultBankStackTop = uint16(0x8000) // Inferred cold-reset pointer matching managed STARTUP.A51 (0xB9=0x00, 0xBA=0x80)
	DefaultXDATABank    = byte(0x01)     // Cold-reset default confirmed on RTL837x silicon (maps flash Bank 1 into XDATA 0x4000..0xBFFF)
)

// CodeBanker models the 16 KB common code SRAM (0x0000..0x3FFF), the 48 KB banked flash window
// (0x4000..0xFFFF via SFR_PSBANK 0x96), the XDATA-backed SFR_BANK_RET (0xBB) / 0xBA:0xB9 LIFO stack,
// and the SFR_XDATA_BANK (0x97) read-only flash-to-XDATA window (0x4000..0xBFFF).
type CodeBanker struct {
	CommonCode       [0x4000]byte
	flash            *FlashController
	cpu              *mcs51.CPU
	hookedCPUs       []*mcs51.CPU
	flashAddrMask    int      // enclosing power-of-two SPI NOR address mask (chipSize - 1), cached at init
	commonPageStatus [4]uint8 // lazy 4 KB cache: 0=unknown, 1=programmed, 2=erased (not hashed)
}

// NewCodeBanker initializes a CodeBanker backed by flash and loads the 16 KB CommonCode window.
func NewCodeBanker(flash *FlashController) *CodeBanker {
	b := &CodeBanker{flash: flash}
	if flash != nil {
		if n := len(flash.Data); n > 1 {
			b.flashAddrMask = (1 << bits.Len(uint(n-1))) - 1
		}
	}
	b.Reload()
	return b
}

func (b *CodeBanker) readBankedFlash(bankSel byte, bankOffset int) byte {
	if bankSel == 0 {
		return 0x00
	}
	bank := int(bankSel)
	if bank > MaxCodeBank {
		bank = 1
	}
	offset := (0x004000 + (bank-1)*0xC000 + bankOffset) & b.flashAddrMask
	if b.flash != nil && offset < len(b.flash.Data) {
		return b.flash.Data[offset]
	}
	return 0xFF
}

func (b *CodeBanker) buildBankWindows() [256]*[0xC000]byte {
	var windows [256]*[0xC000]byte
	if b.flash == nil || len(b.flash.Data) == 0 {
		return windows
	}
	limit := min(len(b.flash.Data), b.flashAddrMask+1)
	for psbank := 1; psbank < len(windows); psbank++ {
		bank := psbank
		if bank > MaxCodeBank {
			bank = 1
		}
		base := (0x004000 + (bank-1)*0xC000) & b.flashAddrMask
		if base+0xC000 <= limit {
			windows[psbank] = (*[0xC000]byte)(b.flash.Data[base : base+0xC000])
		}
	}
	return windows
}

func bankStackPtr(c *mcs51.CPU) uint16 {
	if c == nil {
		return 0
	}
	return uint16(c.RawSFR(SFR_BANK_SP_H))<<8 | uint16(c.RawSFR(SFR_BANK_SP_L))
}

func resetBankerSFRs(c *mcs51.CPU) {
	if c == nil {
		return
	}
	c.SetRawSFR(SFR_BANK_SP_L, byte(DefaultBankStackTop&0xFF))
	c.SetRawSFR(SFR_BANK_SP_H, byte(DefaultBankStackTop>>8))
	c.SetRawSFR(SFR_BANK_RET, 0)
	c.SetRawSFR(SFR_XDATA_BANK, DefaultXDATABank)
}

// AttachCPU stores cpu, installs direct code windows, hooks SFR_BANK_RET (0xBB) as an
// XDATA[0xBA:0xB9]-backed LIFO stack with a 1-byte TOS latch (clamped to XDATASRAMLimit),
// and hooks XDATA 0x4000..0xBFFF for read-only flash mapping via SFR_XDATA_BANK (0x97).
// SFR_BANK_SP_L (0xB9) and SFR_BANK_SP_H (0xBA) remain plain R/W backing bytes in CPU.SFR:
// writing them directly updates the pointer without refreshing SFR_BANK_RET's TOS latch.
func (b *CodeBanker) AttachCPU(cpu *mcs51.CPU) {
	b.cpu = cpu
	if cpu == nil {
		return
	}
	windows := b.buildBankWindows()
	cpu.SetCodeWindows(&b.CommonCode, &windows)
	cpu.CodeFetchValid = b.CodeFetchValid
	resetBankerSFRs(cpu)
	cpu.SetSFRHooks(SFR_BANK_RET, func(c *mcs51.CPU, addr byte) byte {
		val := c.RawSFR(SFR_BANK_RET)
		old := bankStackPtr(c)
		if old >= XDATASRAMLimit {
			c.ReportFault(mcs51.FaultBankStackRange)
		}
		ptr := old + 1
		c.SetRawSFR(SFR_BANK_SP_L, byte(ptr))
		c.SetRawSFR(SFR_BANK_SP_H, byte(ptr>>8))
		var next byte
		if ptr < XDATASRAMLimit {
			next = c.XDATA[ptr]
		}
		c.SetRawSFR(SFR_BANK_RET, next)
		return val
	}, func(c *mcs51.CPU, addr, val byte) {
		ptr := bankStackPtr(c) - 1
		c.SetRawSFR(SFR_BANK_SP_L, byte(ptr))
		c.SetRawSFR(SFR_BANK_SP_H, byte(ptr>>8))
		if ptr < XDATASRAMLimit {
			c.XDATA[ptr] = val // bypasses 0x97 flash-to-XDATA mapping (confirmed on silicon)
		} else {
			c.ReportFault(mcs51.FaultBankStackRange)
		}
		c.SetRawSFR(SFR_BANK_RET, val)
	})
	if !slices.Contains(b.hookedCPUs, cpu) {
		b.hookedCPUs = append(b.hookedCPUs, cpu)
		cpu.AddXDATAHooks(func(c *mcs51.CPU, addr uint16) (byte, bool) {
			if addr >= 0x4000 && addr <= 0xBFFF {
				if bank := c.RawSFR(SFR_XDATA_BANK); bank != 0 {
					return b.readBankedFlash(bank, int(addr-0x4000)), true
				}
			}
			return 0, false
		}, func(c *mcs51.CPU, addr uint16, _ byte) bool {
			return addr >= 0x4000 && addr <= 0xBFFF && c.RawSFR(SFR_XDATA_BANK) != 0
		})
		cpu.AddResetHook(resetBankerSFRs)
	}
}

// CodeFetchValid reports whether an instruction fetch at (pc, bank) targets a mapped,
// non-erased 4 KB code page. Used by CPU step tracking to detect FaultUnmappedFetch
// by address/bank provenance rather than opcode value 0xFF.
func (b *CodeBanker) CodeFetchValid(pc uint16, bank byte) bool {
	if pc < 0x4000 {
		page := pc >> 12
		if s := b.commonPageStatus[page]; s != 0 {
			return s == 1
		}
		start := int(page) << 12
		for _, v := range b.CommonCode[start : start+0x1000] {
			if v != 0xFF {
				b.commonPageStatus[page] = 1
				return true
			}
		}
		b.commonPageStatus[page] = 2
		return false
	}
	if bank == 0 || bank > MaxCodeBank || b.flash == nil {
		return false
	}
	off := 0x004000 + (int(bank)-1)*0xC000 + int(pc-0x4000)
	if off >= len(b.flash.Data) {
		return false
	}
	return !b.flash.PageErased(off >> 12)
}

// Reload copies the 16 KB CommonCode from flash offset 0x0002..0x4001.
func (b *CodeBanker) Reload() {
	if b.flash != nil && len(b.flash.Data) >= 2+len(b.CommonCode) {
		copy(b.CommonCode[:], b.flash.Data[2:2+len(b.CommonCode)])
	}
	clear(b.commonPageStatus[:])
}

// Reset reloads CommonCode from flash and restores SFR_BANK_SP_L/H, SFR_BANK_RET, and SFR_XDATA_BANK defaults.
func (b *CodeBanker) Reset() {
	b.Reload()
	resetBankerSFRs(b.cpu)
}

// BankStackPtr returns the current 16-bit XDATA stack pointer in SFR_BANK_SP_H:SFR_BANK_SP_L (0xBA:0xB9).
func (b *CodeBanker) BankStackPtr() uint16 {
	return bankStackPtr(b.cpu)
}

// ReadCode translates a 16-bit DW8051 PC into a code byte using CommonCode (< 0x4000) or banked flash.
func (b *CodeBanker) ReadCode(pc uint16) byte {
	if pc < 0x4000 {
		return b.CommonCode[pc]
	}
	psbank := byte(1)
	if b.cpu != nil {
		psbank = b.cpu.RawSFR(mcs51.SFR_PSBANK)
	}
	return b.readBankedFlash(psbank, int(pc-0x4000))
}

// WriteStateHash writes the deterministic serialized CodeBanker state to h.
func (b *CodeBanker) WriteStateHash(h hash.Hash) {
	_, _ = h.Write(b.CommonCode[:])
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(b.flashAddrMask))
	_, _ = h.Write(buf[:])
}
