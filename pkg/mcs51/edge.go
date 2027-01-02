package mcs51

import (
	"fmt"
	"math/bits"
)

// isControlFlow marks all 49 non-RETI 8051 control-flow opcodes (both taken and not-taken
// conditional branches, unconditional jumps, calls, and RET).
// RETI (0x32) is intentionally excluded so returning from an ISR (or OEM double-RETI
// epilogues) never records asynchronous edges into the interrupted map or corrupts its edgePrev.
var isControlFlow = [256]bool{
	0x01: true, 0x21: true, 0x41: true, 0x61: true, 0x81: true, 0xA1: true, 0xC1: true, 0xE1: true, // AJMP
	0x02: true,                                                                                     // LJMP
	0x10: true,                                                                                     // JBC
	0x11: true, 0x31: true, 0x51: true, 0x71: true, 0x91: true, 0xB1: true, 0xD1: true, 0xF1: true, // ACALL
	0x12: true,                                     // LCALL
	0x20: true,                                     // JB
	0x22: true,                                     // RET
	0x30: true,                                     // JNB
	0x40: true,                                     // JC
	0x50: true,                                     // JNC
	0x60: true,                                     // JZ
	0x70: true,                                     // JNZ
	0x73: true,                                     // JMP @A+DPTR
	0x80: true,                                     // SJMP
	0xB4: true, 0xB5: true, 0xB6: true, 0xB7: true, // CJNE A/#imm, A/direct, @Ri/#imm
	0xB8: true, 0xB9: true, 0xBA: true, 0xBB: true, // CJNE R0..R3, #imm
	0xBC: true, 0xBD: true, 0xBE: true, 0xBF: true, // CJNE R4..R7, #imm
	0xD5: true,                                                                                     // DJNZ direct
	0xD8: true, 0xD9: true, 0xDA: true, 0xDB: true, 0xDC: true, 0xDD: true, 0xDE: true, 0xDF: true, // DJNZ Rn
}

func validateEdgeMap(buf []byte) error {
	n := len(buf)
	if n == 0 {
		return nil
	}
	if n&(n-1) != 0 {
		return fmt.Errorf("mcs51: edge map length %d must be a power of two", n)
	}
	if uint64(n) > 1<<32 {
		return fmt.Errorf("mcs51: edge map length %d exceeds 32-bit index range", n)
	}
	return nil
}

// SetEdgeMap installs a caller-owned power-of-two byte slice for main-line (irqActiveMask == 0)
// control-flow edge coverage. Passing nil or an empty slice disables main-line recording.
// Returns an error without mutating CPU state if len(buf) is not a power of two or exceeds 2^32.
func (c *CPU) SetEdgeMap(buf []byte) error {
	if err := validateEdgeMap(buf); err != nil {
		return err
	}
	if len(buf) == 0 {
		c.edgeMap = nil
		c.edgeMask = 0
	} else {
		c.edgeMap = buf
		c.edgeMask = uint(len(buf) - 1)
	}
	c.edgePrev[0] = 0
	c.syncPostStepEdge()
	return nil
}

func (c *CPU) syncPostStepEdge() {
	if len(c.edgeMap) != 0 || len(c.isrEdgeMap) != 0 {
		c.postStep |= postStepEdge
	} else {
		c.postStep &^= postStepEdge
	}
}

// SetISREdgeMap installs a caller-owned power-of-two byte slice for ISR (irqActiveMask != 0)
// control-flow edge coverage. Passing nil or an empty slice suppresses ISR edge writes without
// polluting the main-line edge map. Returns an error without mutating CPU state if len(buf) is
// not a power of two or exceeds 2^32.
func (c *CPU) SetISREdgeMap(buf []byte) error {
	if err := validateEdgeMap(buf); err != nil {
		return err
	}
	if len(buf) == 0 {
		c.isrEdgeMap = nil
		c.isrEdgeMask = 0
	} else {
		c.isrEdgeMap = buf
		c.isrEdgeMask = uint(len(buf) - 1)
	}
	c.edgePrev[1] = 0
	c.edgePrev[2] = 0
	c.edgePrev[3] = 0
	c.syncPostStepEdge()
	return nil
}

// ResetEdgeState clears internal per-priority previous-location tracking without modifying
// caller-owned edge map slices or detaching them.
func (c *CPU) ResetEdgeState() {
	c.edgePrev = [4]uint32{}
}

// irqPrioLevel maps the irqActiveMask bitmask (0..7) to a 0..3 slot index:
// 0 = base, 1 = low (0x01), 2 = high (0x02|0x03), 3 = PFI (0x04..0x07).
func irqPrioLevel(mask byte) int {
	return bits.Len8(mask & 0x07)
}

func edgeLoc(bank byte, pc uint16) uint32 {
	x := (uint32(bank)<<16 | uint32(pc)) + 1
	x ^= x >> 16
	x *= 0x7FEB352D
	x ^= x >> 15
	x *= 0x846CA68B
	x ^= x >> 16
	return x
}

//go:noinline
func (c *CPU) recordEdgeOp(op byte) {
	if !isControlFlow[op] {
		return
	}
	var bank byte
	if c.PC >= 0x4000 {
		bank = c.SFR[SFR_PSBANK-0x80]
	}
	if c.irqActiveMask == 0 {
		if len(c.edgeMap) == 0 {
			return
		}
		cur := edgeLoc(bank, c.PC)
		idx := uint(c.edgePrev[0]^cur) & c.edgeMask
		if v := c.edgeMap[idx]; v < 0xFF {
			c.edgeMap[idx] = v + 1
		}
		c.edgePrev[0] = cur >> 1
		return
	}
	if len(c.isrEdgeMap) == 0 {
		return
	}
	lvl := irqPrioLevel(c.irqActiveMask)
	cur := edgeLoc(bank, c.PC)
	idx := uint(c.edgePrev[lvl]^cur) & c.isrEdgeMask
	if v := c.isrEdgeMap[idx]; v < 0xFF {
		c.isrEdgeMap[idx] = v + 1
	}
	c.edgePrev[lvl] = cur >> 1
}

func (c *CPU) recordISREntry(vec uint16) {
	lvl := irqPrioLevel(c.irqActiveMask)
	cur := edgeLoc(0, vec)
	idx := uint(cur) & c.isrEdgeMask
	if v := c.isrEdgeMap[idx]; v < 0xFF {
		c.isrEdgeMap[idx] = v + 1
	}
	c.edgePrev[lvl] = cur >> 1
}
