package soc

import (
	"math/bits"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// Hardware LIFO stack SFR for PSBANK (0x96).
const (
	SFR_BANK_RET byte = 0xBB
)

// Code banking limits verified on silicon:
//   - SFR_BANK_RET (0xBB) held >256 consecutive pushes without loss; MaxBankStackDepth = 512 bounds memory growth.
//   - PSBANK (0x96) decodes banks 1..0x55 (85 * 48 KB + 16 KB = 0x400000, the 4 MB code ceiling);
//     PSBANK == 0 returns 0x00, and PSBANK >= 0x56 clamps back to Bank 1 (0x004000).
const (
	MaxBankStackDepth = 512
	MaxCodeBank       = 0x55
)

// CodeBanker models the 16 KB common code SRAM (0x0000..0x3FFF), the 48 KB banked flash window
// (0x4000..0xFFFF via SFR_PSBANK 0x96), and the hardware SFR_BANK_RET (0xBB) LIFO stack.
type CodeBanker struct {
	CommonCode    [0x4000]byte
	flash         *FlashController
	cpu           *mcs51.CPU
	bankStack     []byte
	flashAddrMask int // enclosing power-of-two SPI NOR address mask (chipSize - 1), cached at init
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

// AttachCPU stores cpu and hooks SFR_BANK_RET (0xBB) as a hardware LIFO stack for nested Keil C51 banked calls
// (85 96 bb = MOV 0xBB, PSBANK pushes; 85 bb 96 = MOV PSBANK, 0xBB pops).
func (b *CodeBanker) AttachCPU(cpu *mcs51.CPU) {
	b.cpu = cpu
	if cpu == nil {
		return
	}
	windows := b.buildBankWindows()
	cpu.SetCodeWindows(&b.CommonCode, &windows)
	cpu.SetSFRHooks(SFR_BANK_RET, func(c *mcs51.CPU, addr byte) byte {
		if n := len(b.bankStack); n > 0 {
			v := b.bankStack[n-1]
			b.bankStack = b.bankStack[:n-1]
			c.SetRawSFR(SFR_BANK_RET, v)
			return v
		}
		return c.RawSFR(SFR_BANK_RET)
	}, func(c *mcs51.CPU, addr, val byte) {
		if len(b.bankStack) < MaxBankStackDepth {
			b.bankStack = append(b.bankStack, val)
		}
		c.SetRawSFR(SFR_BANK_RET, val)
	})
}

// Reload copies the 16 KB CommonCode from flash offset 0x0002..0x4001.
func (b *CodeBanker) Reload() {
	if b.flash != nil && len(b.flash.Data) >= 2+len(b.CommonCode) {
		copy(b.CommonCode[:], b.flash.Data[2:2+len(b.CommonCode)])
	}
}

// Reset reloads CommonCode from flash and clears the hardware bank-return stack.
func (b *CodeBanker) Reset() {
	b.Reload()
	b.bankStack = b.bankStack[:0]
}

// StackDepth returns the current number of entries pushed onto the SFR_BANK_RET LIFO stack.
func (b *CodeBanker) StackDepth() int {
	return len(b.bankStack)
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
	if psbank == 0 {
		return 0x00
	}
	bank := int(psbank)
	if bank > MaxCodeBank {
		bank = 1
	}
	offset := (0x004000 + (bank-1)*0xC000 + int(pc-0x4000)) & b.flashAddrMask
	if b.flash != nil && offset < len(b.flash.Data) {
		return b.flash.Data[offset]
	}
	return 0xFF
}
