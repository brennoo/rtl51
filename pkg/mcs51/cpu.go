package mcs51

import (
	"math/bits"
)

// Standard 8051 & DW8051 SFR addresses.
const (
	SFR_P0     byte = 0x80 // On RTL837x: SFR_FLASH_EXEC
	SFR_SP     byte = 0x81
	SFR_DPL    byte = 0x82
	SFR_DPH    byte = 0x83
	SFR_DPL1   byte = 0x84
	SFR_DPH1   byte = 0x85
	SFR_DPS    byte = 0x86 // bit 0 selects DPTR1; no other bit exists
	SFR_PCON   byte = 0x87
	SFR_TCON   byte = 0x88
	SFR_TMOD   byte = 0x89
	SFR_TL0    byte = 0x8A
	SFR_TL1    byte = 0x8B
	SFR_TH0    byte = 0x8C
	SFR_TH1    byte = 0x8D
	SFR_CKCON  byte = 0x8E
	SFR_P1     byte = 0x90
	SFR_EXIF   byte = 0x91
	SFR_MPAGE  byte = 0x92 // _XPAGE for MOVX @Ri
	SFR_PSBANK byte = 0x96 // Code bank selector on RTL837x
	SFR_SCON   byte = 0x98
	SFR_SBUF   byte = 0x99
	SFR_P2     byte = 0xA0 // On RTL837x: SFR_EXEC_GO
	SFR_IE     byte = 0xA8
	SFR_P3     byte = 0xB0
	SFR_IP     byte = 0xB8
	SFR_T2CON  byte = 0xC8
	SFR_RCAP2L byte = 0xCA
	SFR_RCAP2H byte = 0xCB
	SFR_TL2    byte = 0xCC
	SFR_TH2    byte = 0xCD
	SFR_PSW    byte = 0xD0
	SFR_ACC    byte = 0xE0
	SFR_EIE    byte = 0xE8
	SFR_B      byte = 0xF0
	SFR_EIP    byte = 0xF8
)

// PSW bit masks.
const (
	PSW_P   byte = 1 << 0
	PSW_F1  byte = 1 << 1
	PSW_OV  byte = 1 << 2
	PSW_RS0 byte = 1 << 3
	PSW_RS1 byte = 1 << 4
	PSW_F0  byte = 1 << 5
	PSW_AC  byte = 1 << 6
	PSW_CY  byte = 1 << 7
)

// Interrupt vector addresses.
const (
	VecReset  uint16 = 0x0000
	VecExt0   uint16 = 0x0003
	VecTimer0 uint16 = 0x000B
	VecExt1   uint16 = 0x0013
	VecTimer1 uint16 = 0x001B
	VecSerial uint16 = 0x0023
	VecTimer2 uint16 = 0x002B
	VecExt2   uint16 = 0x0043
	VecExt3   uint16 = 0x004B
	VecExt4   uint16 = 0x0053
	VecExt5   uint16 = 0x005B
)

// vectorCycles is the cost of the LCALL the core inserts to reach an interrupt vector.
const vectorCycles = 4

// SFRReadHook is invoked when the CPU reads an SFR in 0x80..0xFF.
type SFRReadHook func(cpu *CPU, addr byte) byte

// SFRWriteHook is invoked when the CPU writes an SFR in 0x80..0xFF.
type SFRWriteHook func(cpu *CPU, addr byte, val byte)

// CodeBankReader translates a 16-bit PC into a code byte.
type CodeBankReader func(pc uint16) byte

// CPU models a Synopsys DesignWare DW8051 core with 256B IRAM, 64KB XDATA, and hookable SFRs/code banking.
type CPU struct {
	PC     uint16
	Cycles uint64

	IRAM  [256]byte
	SFR   [128]byte // Mapped at direct addresses 0x80..0xFF (index = addr - 0x80)
	XDATA [65536]byte

	ReadCode CodeBankReader

	sfrReadHooks  [128]SFRReadHook
	sfrWriteHooks [128]SFRWriteHook

	// Interrupt service priority tracking (bit 0 = low prio active, bit 1 = high prio active)
	irqActiveMask byte
	// irqHoldoff is set by RETI and by writes to IE/IP/EIE/EIP: the core completes one more
	// instruction before it services an interrupt.
	irqHoldoff bool
	// idle is set by PCON.0: the core stops executing until an interrupt is serviced.
	idle bool
	// clk12Phase is the free-running clk/12 prescaler, in instruction cycles (0..2).
	clk12Phase uint32
}

// NewCPU creates and resets a DW8051 CPU instance.
func NewCPU(codeReader CodeBankReader) *CPU {
	c := &CPU{
		ReadCode: codeReader,
	}
	c.Reset()
	return c
}

// Reset initializes the CPU registers to hardware power-on defaults.
func (c *CPU) Reset() {
	c.PC = VecReset
	c.irqActiveMask = 0
	c.irqHoldoff = false
	c.idle = false
	c.clk12Phase = 0
	clear(c.IRAM[:])
	clear(c.SFR[:])
	c.SFR[SFR_SP-0x80] = 0x07
	c.SFR[SFR_P0-0x80] = 0xFF
	c.SFR[SFR_P1-0x80] = 0xFF
	c.SFR[SFR_P2-0x80] = 0xFF
	c.SFR[SFR_P3-0x80] = 0xFF
	c.SFR[SFR_PSBANK-0x80] = 0x01
	c.SFR[SFR_CKCON-0x80] = 0x01 // MOVX stretch 1, all timers on clk/12
}

// SetSFRHooks registers optional read and write callbacks for a specific SFR (0x80..0xFF).
func (c *CPU) SetSFRHooks(addr byte, onRead SFRReadHook, onWrite SFRWriteHook) {
	if addr < 0x80 {
		return
	}
	idx := addr - 0x80
	c.sfrReadHooks[idx] = onRead
	c.sfrWriteHooks[idx] = onWrite
}

// RawSFR returns the raw backing byte for an SFR without invoking read hooks.
func (c *CPU) RawSFR(addr byte) byte {
	return c.SFR[addr-0x80]
}

// SetRawSFR sets the raw backing byte for an SFR without invoking write hooks.
func (c *CPU) SetRawSFR(addr, val byte) {
	c.SFR[addr-0x80] = val
}

func (c *CPU) updateParity() {
	acc := c.SFR[SFR_ACC-0x80]
	if bits.OnesCount8(acc)&1 == 1 {
		c.SFR[SFR_PSW-0x80] |= PSW_P
	} else {
		c.SFR[SFR_PSW-0x80] &^= PSW_P
	}
}

// ReadDirect reads from direct address 0x00..0xFF (IRAM for 0x00..0x7F, SFR for 0x80..0xFF).
func (c *CPU) ReadDirect(addr byte) byte {
	if addr < 0x80 {
		return c.IRAM[addr]
	}
	if addr == SFR_PSW {
		c.updateParity()
	}
	idx := addr - 0x80
	if h := c.sfrReadHooks[idx]; h != nil {
		return h(c, addr)
	}
	return c.SFR[idx]
}

// WriteDirect writes to direct address 0x00..0xFF (IRAM for 0x00..0x7F, SFR for 0x80..0xFF).
func (c *CPU) WriteDirect(addr, val byte) {
	if addr < 0x80 {
		c.IRAM[addr] = val
		return
	}
	idx := addr - 0x80
	if h := c.sfrWriteHooks[idx]; h != nil {
		h(c, addr, val)
	} else {
		c.SFR[idx] = val
	}
	switch addr {
	case SFR_ACC, SFR_PSW:
		c.updateParity()
	case SFR_IE, SFR_IP, SFR_EIE, SFR_EIP:
		c.irqHoldoff = true
	case SFR_DPS:
		c.SFR[idx] &= 0x01
	case SFR_PCON:
		if c.SFR[idx]&0x01 != 0 {
			c.idle = true
		}
	}
}

// ReadIndirect reads from indirect IRAM address 0x00..0xFF (@R0, @R1, stack).
func (c *CPU) ReadIndirect(addr byte) byte {
	return c.IRAM[addr]
}

// WriteIndirect writes to indirect IRAM address 0x00..0xFF (@R0, @R1, stack).
func (c *CPU) WriteIndirect(addr, val byte) {
	c.IRAM[addr] = val
}

// ReadX reads from 16-bit XDATA memory.
func (c *CPU) ReadX(addr uint16) byte {
	return c.XDATA[addr]
}

// WriteX writes to 16-bit XDATA memory.
func (c *CPU) WriteX(addr uint16, val byte) {
	c.XDATA[addr] = val
}

// ReadBit reads a bit from bit-addressable IRAM (0x00..0x7F -> IRAM 0x20..0x2F) or SFR (0x80..0xFF).
func (c *CPU) ReadBit(bitAddr byte) bool {
	mask := byte(1 << (bitAddr & 7))
	if bitAddr < 0x80 {
		byteAddr := 0x20 + (bitAddr >> 3)
		return (c.IRAM[byteAddr] & mask) != 0
	}
	sfrAddr := bitAddr & 0xF8
	return (c.ReadDirect(sfrAddr) & mask) != 0
}

// WriteBit writes a bit to bit-addressable IRAM (0x00..0x7F) or SFR (0x80..0xFF), triggering SFR write hooks.
func (c *CPU) WriteBit(bitAddr byte, set bool) {
	mask := byte(1 << (bitAddr & 7))
	if bitAddr < 0x80 {
		byteAddr := 0x20 + (bitAddr >> 3)
		if set {
			c.IRAM[byteAddr] |= mask
		} else {
			c.IRAM[byteAddr] &^= mask
		}
		return
	}
	sfrAddr := bitAddr & 0xF8
	val := c.ReadDirect(sfrAddr)
	if set {
		val |= mask
	} else {
		val &^= mask
	}
	c.WriteDirect(sfrAddr, val)
}

// Convenience register accessors.
func (c *CPU) A() byte { return c.SFR[SFR_ACC-0x80] }
func (c *CPU) SetA(v byte) {
	c.SFR[SFR_ACC-0x80] = v
	c.updateParity()
}

func (c *CPU) B() byte     { return c.SFR[SFR_B-0x80] }
func (c *CPU) SetB(v byte) { c.SFR[SFR_B-0x80] = v }

func (c *CPU) SP() byte     { return c.SFR[SFR_SP-0x80] }
func (c *CPU) SetSP(v byte) { c.SFR[SFR_SP-0x80] = v }

func (c *CPU) PSW() byte {
	c.updateParity()
	return c.SFR[SFR_PSW-0x80]
}

// dptrLow is the SFR index of the low byte of the data pointer DPS selects; the high byte follows it.
func (c *CPU) dptrLow() byte {
	if c.SFR[SFR_DPS-0x80]&0x01 != 0 {
		return SFR_DPL1 - 0x80
	}
	return SFR_DPL - 0x80
}

func (c *CPU) DPTR() uint16 {
	lo := c.dptrLow()
	return (uint16(c.SFR[lo+1]) << 8) | uint16(c.SFR[lo])
}
func (c *CPU) SetDPTR(v uint16) {
	lo := c.dptrLow()
	c.SFR[lo+1] = byte(v >> 8)
	c.SFR[lo] = byte(v)
}

func (c *CPU) regBankBase() byte {
	return (c.SFR[SFR_PSW-0x80] & (PSW_RS1 | PSW_RS0))
}

func (c *CPU) R(idx byte) byte {
	return c.IRAM[c.regBankBase()+(idx&7)]
}

func (c *CPU) SetR(idx, val byte) {
	c.IRAM[c.regBankBase()+(idx&7)] = val
}

func (c *CPU) CY() bool     { return (c.SFR[SFR_PSW-0x80] & PSW_CY) != 0 }
func (c *CPU) SetCY(v bool) { c.setPSWFlag(PSW_CY, v) }

func (c *CPU) AC() bool     { return (c.SFR[SFR_PSW-0x80] & PSW_AC) != 0 }
func (c *CPU) SetAC(v bool) { c.setPSWFlag(PSW_AC, v) }

func (c *CPU) OV() bool     { return (c.SFR[SFR_PSW-0x80] & PSW_OV) != 0 }
func (c *CPU) SetOV(v bool) { c.setPSWFlag(PSW_OV, v) }

func (c *CPU) setPSWFlag(mask byte, v bool) {
	if v {
		c.SFR[SFR_PSW-0x80] |= mask
	} else {
		c.SFR[SFR_PSW-0x80] &^= mask
	}
}

func (c *CPU) PushByte(v byte) {
	sp := c.SP() + 1
	c.SetSP(sp)
	c.IRAM[sp] = v
}

func (c *CPU) PopByte() byte {
	sp := c.SP()
	v := c.IRAM[sp]
	c.SetSP(sp - 1)
	return v
}

func (c *CPU) PushPC() {
	c.PushByte(byte(c.PC))
	c.PushByte(byte(c.PC >> 8))
}

func (c *CPU) PopPC() {
	hi := c.PopByte()
	lo := c.PopByte()
	c.PC = (uint16(hi) << 8) | uint16(lo)
}

func (c *CPU) fetch8() byte {
	b := c.ReadCode(c.PC)
	c.PC++
	return b
}

func (c *CPU) fetch16() uint16 {
	hi := uint16(c.fetch8())
	lo := uint16(c.fetch8())
	return (hi << 8) | lo
}

// instructionCycles is the DW8051 instruction-cycle count per opcode (one cycle is four clocks).
// MOVX (0xE0, 0xE2, 0xE3, 0xF0, 0xF2, 0xF3) is listed at stretch 0; Step adds CKCON's stretch value.
var instructionCycles = [256]uint8{
	//       0  1  2  3  4  5  6  7  8  9  A  B  C  D  E  F
	/* 0 */ 1, 3, 4, 1, 1, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 1 */ 4, 3, 4, 1, 1, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 2 */ 4, 3, 4, 1, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 3 */ 4, 3, 4, 1, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 4 */ 3, 3, 2, 3, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 5 */ 3, 3, 2, 3, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 6 */ 3, 3, 2, 3, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* 7 */ 3, 3, 2, 3, 2, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
	/* 8 */ 3, 3, 2, 3, 5, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
	/* 9 */ 3, 3, 2, 3, 2, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* A */ 2, 3, 2, 3, 5, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
	/* B */ 2, 3, 2, 1, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4,
	/* C */ 2, 3, 2, 1, 1, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* D */ 2, 3, 2, 1, 1, 4, 1, 1, 3, 3, 3, 3, 3, 3, 3, 3,
	/* E */ 2, 3, 2, 2, 1, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	/* F */ 2, 3, 2, 2, 1, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
}

// CKCON bits.
const (
	ckconStretchMask byte = 0x07
	ckconT0M         byte = 1 << 3
	ckconT1M         byte = 1 << 4
	ckconT2M         byte = 1 << 5
)

func isMOVX(op byte) bool {
	return op == 0xE0 || op == 0xE2 || op == 0xE3 || op == 0xF0 || op == 0xF2 || op == 0xF3
}

// opcodeCycles returns the instruction cycles op takes with the current MOVX stretch.
func (c *CPU) opcodeCycles(op byte) uint32 {
	cyc := uint32(instructionCycles[op])
	if isMOVX(op) {
		cyc += uint32(c.SFR[SFR_CKCON-0x80] & ckconStretchMask)
	}
	return cyc
}

// finishCycles accounts for cyc elapsed instruction cycles: it advances the timers and, unless the
// instruction just executed holds interrupts off, vectors to a pending interrupt. It returns the
// total cycles consumed, vectoring included.
func (c *CPU) finishCycles(cyc uint32) uint32 {
	c.Cycles += uint64(cyc)
	c.advanceTimers(cyc)
	if c.irqHoldoff || !c.checkInterrupts() {
		return cyc
	}
	if c.idle {
		c.idle = false
		c.SFR[SFR_PCON-0x80] &^= 0x01
	}
	c.Cycles += vectorCycles
	c.advanceTimers(vectorCycles)
	return cyc + vectorCycles
}

// advanceTimers advances Timers 0, 1 and 2 by cycles instruction cycles. Timers count clk/12 (one
// tick per three cycles) unless their CKCON TxM bit selects clk/4 (one tick per cycle).
func (c *CPU) advanceTimers(cycles uint32) {
	c.clk12Phase += cycles
	ticks12 := c.clk12Phase / 3
	c.clk12Phase %= 3

	ckcon := c.SFR[SFR_CKCON-0x80]
	rate := func(fast byte) uint32 {
		if ckcon&fast != 0 {
			return cycles
		}
		return ticks12
	}
	tmod := c.SFR[SFR_TMOD-0x80]
	// A set C/T bit makes the timer count its external pin, which is not modelled.
	if t0 := rate(ckconT0M); t0 != 0 {
		c.advanceTimer0(t0, tmod)
	}
	if t1 := rate(ckconT1M); t1 != 0 && tmod&0x03 != 3 && tmod&0x40 == 0 {
		c.advanceTimer1(t1, tmod>>4&0x03)
	}
	c.advanceTimer2(cycles, rate(ckconT2M))
}

func (c *CPU) advanceTimer0(ticks uint32, tmod byte) {
	tcon := c.SFR[SFR_TCON-0x80]
	mode0 := tmod & 0x03
	if (tcon&(1<<4)) != 0 && tmod&0x04 == 0 {
		switch mode0 {
		case 0: // 13-bit timer (TL0[4:0] + TH0[7:0])
			tl0 := uint32(c.SFR[SFR_TL0-0x80] & 0x1F)
			th0 := uint32(c.SFR[SFR_TH0-0x80])
			val := (th0 << 5) | tl0
			if val+ticks >= 0x2000 {
				c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			}
			val = (val + ticks) & 0x1FFF
			c.SFR[SFR_TL0-0x80] = (c.SFR[SFR_TL0-0x80] & 0xE0) | byte(val&0x1F)
			c.SFR[SFR_TH0-0x80] = byte(val >> 5)
		case 1: // 16-bit timer
			tl0 := uint32(c.SFR[SFR_TL0-0x80])
			th0 := uint32(c.SFR[SFR_TH0-0x80])
			val := (th0 << 8) | tl0
			if val+ticks >= 0x10000 {
				c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			}
			val = (val + ticks) & 0xFFFF
			c.SFR[SFR_TL0-0x80] = byte(val)
			c.SFR[SFR_TH0-0x80] = byte(val >> 8)
		case 2: // 8-bit auto-reload
			tl0 := uint32(c.SFR[SFR_TL0-0x80]) + ticks
			if tl0 >= 0x100 {
				c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
				tl0 = uint32(c.SFR[SFR_TH0-0x80]) + (tl0 & 0xFF)
			}
			c.SFR[SFR_TL0-0x80] = byte(tl0)
		case 3: // Split timer mode: TL0 is an 8-bit timer controlled by TR0 -> TF0
			tl0 := uint32(c.SFR[SFR_TL0-0x80]) + ticks
			if tl0 >= 0x100 {
				c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			}
			c.SFR[SFR_TL0-0x80] = byte(tl0)
		}
	}
	if mode0 == 3 && (tcon&(1<<6)) != 0 {
		// In Timer 0 Mode 3, TH0 acts as an independent 8-bit timer controlled by TR1 (TCON.6) -> TF1 (TCON.7)
		th0 := uint32(c.SFR[SFR_TH0-0x80]) + ticks
		if th0 >= 0x100 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
		}
		c.SFR[SFR_TH0-0x80] = byte(th0)
	}
}

// advanceTimer1 runs Timer 1 (TR1 = TCON.6); the caller has excluded Timer 0 mode 3 and counter mode.
// Timer 1 holds its count in its own mode 3.
func (c *CPU) advanceTimer1(ticks uint32, mode1 byte) {
	if c.SFR[SFR_TCON-0x80]&(1<<6) == 0 {
		return
	}
	switch mode1 {
	case 0: // 13-bit timer (TL1[4:0] + TH1[7:0])
		tl1 := uint32(c.SFR[SFR_TL1-0x80] & 0x1F)
		th1 := uint32(c.SFR[SFR_TH1-0x80])
		val := (th1 << 5) | tl1
		if val+ticks >= 0x2000 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
		}
		val = (val + ticks) & 0x1FFF
		c.SFR[SFR_TL1-0x80] = (c.SFR[SFR_TL1-0x80] & 0xE0) | byte(val&0x1F)
		c.SFR[SFR_TH1-0x80] = byte(val >> 5)
	case 1: // 16-bit timer
		tl1 := uint32(c.SFR[SFR_TL1-0x80])
		th1 := uint32(c.SFR[SFR_TH1-0x80])
		val := (th1 << 8) | tl1
		if val+ticks >= 0x10000 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
		}
		val = (val + ticks) & 0xFFFF
		c.SFR[SFR_TL1-0x80] = byte(val)
		c.SFR[SFR_TH1-0x80] = byte(val >> 8)
	case 2: // 8-bit auto-reload
		tl1 := uint32(c.SFR[SFR_TL1-0x80]) + ticks
		if tl1 >= 0x100 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
			tl1 = uint32(c.SFR[SFR_TH1-0x80]) + (tl1 & 0xFF)
		}
		c.SFR[SFR_TL1-0x80] = byte(tl1)
	}
}

// advanceTimer2 runs Timer 2 (TR2 = T2CON.2). As a baud-rate generator (RCLK or TCLK) it counts clk/2
// whatever T2M says, always reloads from RCAP2 and never sets TF2. Otherwise it counts timerTicks,
// sets TF2 on overflow and reloads from RCAP2, or wraps to zero in capture mode (CP/RL2).
func (c *CPU) advanceTimer2(cycles, timerTicks uint32) {
	t2con := c.SFR[SFR_T2CON-0x80]
	if t2con&(1<<2) == 0 || t2con&(1<<1) != 0 { // stopped, or counting the T2 pin
		return
	}
	baudGenerator := t2con&0x30 != 0
	remaining := timerTicks
	reload := (uint32(c.SFR[SFR_RCAP2H-0x80]) << 8) | uint32(c.SFR[SFR_RCAP2L-0x80])
	switch {
	case baudGenerator:
		remaining = 2 * cycles
	case t2con&0x01 != 0:
		reload = 0
	}
	if remaining == 0 {
		return
	}
	val := (uint32(c.SFR[SFR_TH2-0x80]) << 8) | uint32(c.SFR[SFR_TL2-0x80])
	for remaining > 0 {
		room := 0x10000 - val
		if remaining < room {
			val += remaining
			break
		}
		if !baudGenerator {
			c.SFR[SFR_T2CON-0x80] |= (1 << 7) // TF2
		}
		remaining -= room
		val = reload
	}
	c.SFR[SFR_TL2-0x80] = byte(val)
	c.SFR[SFR_TH2-0x80] = byte(val >> 8)
}

// irqSources is the pending-and-enabled interrupt set of one priority level.
type irqSources struct {
	ie  byte // IE bits whose priority matches the level
	eie byte // EIE bits whose priority matches the level
}

// checkInterrupts vectors to the highest-priority pending interrupt that may preempt the current
// state and reports whether it did.
func (c *CPU) checkInterrupts() bool {
	ie := c.SFR[SFR_IE-0x80]
	if (ie & 0x80) == 0 { // EA == 0
		return false
	}
	// If a high-priority ISR (bit 1) is already active, nothing can preempt it.
	if (c.irqActiveMask & 0x02) != 0 {
		return false
	}
	ip := c.SFR[SFR_IP-0x80]
	eie := c.SFR[SFR_EIE-0x80]
	eip := c.SFR[SFR_EIP-0x80]

	// High-priority sources can preempt an active low-priority ISR (irqActiveMask == 0x01).
	if c.tryDispatchPriorityLevel(irqSources{ie: ie & ip, eie: eie & eip}, true) {
		return true
	}
	// Low-priority sources run only when no ISR is active.
	if c.irqActiveMask == 0 {
		return c.tryDispatchPriorityLevel(irqSources{ie: ie &^ ip, eie: eie &^ eip}, false)
	}
	return false
}

func (c *CPU) tryDispatchPriorityLevel(src irqSources, highPrio bool) bool {
	mask := src.ie
	tcon := c.SFR[SFR_TCON-0x80]
	scon := c.SFR[SFR_SCON-0x80]
	t2con := c.SFR[SFR_T2CON-0x80]

	// Sources in natural priority order.
	// EX0 (IE.0, TCON.1 IE0): the flag is cleared on vectoring only when edge-triggered (IT0 = TCON.0).
	if (mask&(1<<0)) != 0 && (tcon&(1<<1)) != 0 {
		if tcon&(1<<0) != 0 {
			c.SFR[SFR_TCON-0x80] &^= (1 << 1)
		}
		c.dispatchISR(VecExt0, highPrio)
		return true
	}
	// ET0 (IE.1, TCON.5 TF0)
	if (mask&(1<<1)) != 0 && (tcon&(1<<5)) != 0 {
		c.SFR[SFR_TCON-0x80] &^= (1 << 5)
		c.dispatchISR(VecTimer0, highPrio)
		return true
	}
	// EX1 (IE.2, TCON.3 IE1): as EX0, with IT1 = TCON.2.
	if (mask&(1<<2)) != 0 && (tcon&(1<<3)) != 0 {
		if tcon&(1<<2) != 0 {
			c.SFR[SFR_TCON-0x80] &^= (1 << 3)
		}
		c.dispatchISR(VecExt1, highPrio)
		return true
	}
	// ET1 (IE.3, TCON.7 TF1)
	if (mask&(1<<3)) != 0 && (tcon&(1<<7)) != 0 {
		c.SFR[SFR_TCON-0x80] &^= (1 << 7)
		c.dispatchISR(VecTimer1, highPrio)
		return true
	}
	// ES (IE.4, SCON.0 RI or SCON.1 TI); software clears both flags.
	if (mask&(1<<4)) != 0 && (scon&0x03) != 0 {
		c.dispatchISR(VecSerial, highPrio)
		return true
	}
	// ET2 (IE.5, T2CON.7 TF2 or T2CON.6 EXF2)
	if (mask&(1<<5)) != 0 && (t2con&0xC0) != 0 {
		c.dispatchISR(VecTimer2, highPrio)
		return true
	}
	// INT2..INT5 (EIE.0..3, EXIF.4..7); software clears the flags.
	if pending := src.eie & (c.SFR[SFR_EXIF-0x80] >> 4) & 0x0F; pending != 0 {
		for n, vec := range [...]uint16{VecExt2, VecExt3, VecExt4, VecExt5} {
			if pending>>n&1 != 0 {
				c.dispatchISR(vec, highPrio)
				return true
			}
		}
	}
	return false
}

func (c *CPU) dispatchISR(vec uint16, highPrio bool) {
	if highPrio {
		c.irqActiveMask |= 0x02
	} else {
		c.irqActiveMask |= 0x01
	}
	c.PushPC()
	c.PC = vec
}
