package mcs51

import (
	"math/bits"
	"math/rand/v2"
	"sort"
	"testing"
)

// ref8051 is a clean-room, independent MCS-51 / DW8051 reference interpreter written from the
// Synopsys DW8051 Databook and Intel MCS-51 Programmer's Guide for differential testing against CPU.
// It intentionally uses a different decoding structure (class/mode dispatch + textbook bit-level ALU
// helpers) so bugs in opcodes.go or cpu.go cannot be mirrored silently.
type ref8051 struct {
	pc                 uint16
	cycles             uint64
	iram               [256]byte
	sfr                [128]byte
	xdata              [65536]byte
	rom                *[65536]byte
	wroteX             bool
	lastXAddr          uint16
	clk12              uint32
	serial0TXRemaining uint64
	serial0TXSkipStep  bool
	inStep             bool
	irqActiveMask      byte
	irqInhibit         bool
	int0Low            bool
	int1Low            bool
	onSBUFWrite        func(r *ref8051, val byte)
}

func (r *ref8051) startSerial0TX(cycles uint64) {
	r.serial0TXRemaining = cycles
	r.serial0TXSkipStep = cycles > 0 && r.inStep
}

func newRef8051(rom *[65536]byte) *ref8051 {
	r := &ref8051{rom: rom}
	r.sfr[SFR_SP-0x80] = 0x07
	r.sfr[SFR_P0-0x80] = 0xFF
	r.sfr[SFR_P1-0x80] = 0xFF
	r.sfr[SFR_P2-0x80] = 0xFF
	r.sfr[SFR_P3-0x80] = 0xFF
	r.sfr[SFR_PCON-0x80] = pconReset
	r.sfr[SFR_CKCON-0x80] = ckconReset
	r.sfr[SFR_EXIF-0x80] = exifReset
	r.sfr[SFR_IP-0x80] = ipReset
	r.sfr[SFR_EICON-0x80] = eiconReset
	r.sfr[SFR_EIE-0x80] = eieReset
	r.sfr[SFR_EIP-0x80] = eipReset
	r.sfr[SFR_PSBANK-0x80] = 0x01
	return r
}

func (r *ref8051) parity() byte {
	return byte(bits.OnesCount8(r.sfr[SFR_ACC-0x80]) & 1)
}

func (r *ref8051) normSFR(addr, val byte) byte {
	switch addr {
	case SFR_DPS:
		return val & 0x01
	case SFR_SPC_FNC:
		return val & 0x01
	case SFR_PCON:
		return val | 0x30
	case SFR_EXIF:
		return (val &^ 0x07) | 0x08
	case SFR_IP:
		return val | 0x80
	case SFR_EICON:
		return (val &^ 0x07) | 0x40
	case SFR_EIE, SFR_EIP:
		return val | 0xE0
	}
	return val
}

func (r *ref8051) effectiveTCON() byte {
	tcon := r.sfr[SFR_TCON-0x80]
	if (tcon & tconIT0) == 0 {
		if r.int0Low {
			tcon |= tconIE0
		} else {
			tcon &^= tconIE0
		}
	}
	if (tcon & tconIT1) == 0 {
		if r.int1Low {
			tcon |= tconIE1
		} else {
			tcon &^= tconIE1
		}
	}
	return tcon
}

func (r *ref8051) rdDirect(addr byte) byte {
	if addr < 0x80 {
		return r.iram[addr]
	}
	if addr == SFR_PSW {
		r.sfr[SFR_PSW-0x80] = (r.sfr[SFR_PSW-0x80] &^ PSW_P) | r.parity()
	}
	if addr == SFR_TCON {
		return r.effectiveTCON()
	}
	return r.normSFR(addr, r.sfr[addr-0x80])
}

func (r *ref8051) wrDirect(addr, val byte) {
	if addr < 0x80 {
		r.iram[addr] = val
		return
	}
	v := r.normSFR(addr, val)
	if addr == SFR_TCON {
		if (v & tconIT0) == 0 {
			if r.int0Low {
				v |= tconIE0
			} else {
				v &^= tconIE0
			}
		}
		if (v & tconIT1) == 0 {
			if r.int1Low {
				v |= tconIE1
			} else {
				v &^= tconIE1
			}
		}
	}
	if addr == SFR_SBUF && r.onSBUFWrite != nil {
		r.onSBUFWrite(r, v)
		return
	}
	if addr == SFR_PSW {
		v = (v &^ PSW_P) | r.parity()
	}
	r.sfr[addr-0x80] = v
	if addr == SFR_ACC {
		r.sfr[SFR_PSW-0x80] = (r.sfr[SFR_PSW-0x80] &^ PSW_P) | r.parity()
	}
	if addr == SFR_IE || addr == SFR_IP {
		r.irqInhibit = true
	}
}

func (r *ref8051) rdBit(b byte) bool {
	if b < 0x80 {
		return (r.iram[0x20+(b>>3)] & (1 << (b & 7))) != 0
	}
	return (r.rdDirect(b&0xF8) & (1 << (b & 7))) != 0
}

func (r *ref8051) wrBit(b byte, set bool) {
	mask := byte(1 << (b & 7))
	if b < 0x80 {
		if set {
			r.iram[0x20+(b>>3)] |= mask
		} else {
			r.iram[0x20+(b>>3)] &^= mask
		}
		return
	}
	addr := b & 0xF8
	v := r.rdDirect(addr)
	if set {
		v |= mask
	} else {
		v &^= mask
	}
	r.wrDirect(addr, v)
}

func (r *ref8051) bankReg(i byte) byte {
	return (r.sfr[SFR_PSW-0x80] & 0x18) + (i & 7)
}

func (r *ref8051) dptrAddr() (lo, hi byte) {
	if (r.sfr[SFR_DPS-0x80] & 1) != 0 {
		return SFR_DPL1 - 0x80, SFR_DPH1 - 0x80
	}
	return SFR_DPL - 0x80, SFR_DPH - 0x80
}

func (r *ref8051) getDPTR() uint16 {
	lo, hi := r.dptrAddr()
	return uint16(r.sfr[lo]) | (uint16(r.sfr[hi]) << 8)
}

func (r *ref8051) setDPTR(v uint16) {
	lo, hi := r.dptrAddr()
	r.sfr[lo] = byte(v)
	r.sfr[hi] = byte(v >> 8)
}

func (r *ref8051) fetch() byte {
	b := r.rom[r.pc]
	r.pc++
	return b
}

func (r *ref8051) push(v byte) {
	sp := r.sfr[SFR_SP-0x80] + 1
	r.sfr[SFR_SP-0x80] = sp
	r.iram[sp] = v
}

func (r *ref8051) pop() byte {
	sp := r.sfr[SFR_SP-0x80]
	v := r.iram[sp]
	r.sfr[SFR_SP-0x80] = sp - 1
	return v
}

func (r *ref8051) refAdd(b byte, cin bool) {
	a := r.sfr[SFR_ACC-0x80]
	var c int
	if cin {
		c = 1
	}
	// Bit-level ripple carry to avoid mirroring add() expression.
	var res byte
	var c3, c6, c7 int
	carry := c
	for bit := range 8 {
		ai := int((a >> bit) & 1)
		bi := int((b >> bit) & 1)
		sum := ai + bi + carry
		res |= byte(sum&1) << bit
		carry = sum >> 1
		switch bit {
		case 3:
			c3 = carry
		case 6:
			c6 = carry
		case 7:
			c7 = carry
		}
	}
	psw := r.sfr[SFR_PSW-0x80] &^ (PSW_CY | PSW_AC | PSW_OV)
	if c7 == 1 {
		psw |= PSW_CY
	}
	if c3 == 1 {
		psw |= PSW_AC
	}
	if c6 != c7 {
		psw |= PSW_OV
	}
	r.sfr[SFR_PSW-0x80] = psw
	r.wrDirect(SFR_ACC, res)
}

func (r *ref8051) refSubb(b byte) {
	a := r.sfr[SFR_ACC-0x80]
	borrow := 0
	if (r.sfr[SFR_PSW-0x80] & PSW_CY) != 0 {
		borrow = 1
	}
	var res byte
	var b3, b6, b7 int
	for bit := range 8 {
		ai := int((a >> bit) & 1)
		bi := int((b >> bit) & 1)
		diff := ai - bi - borrow
		if diff < 0 {
			diff += 2
			borrow = 1
		} else {
			borrow = 0
		}
		res |= byte(diff&1) << bit
		switch bit {
		case 3:
			b3 = borrow
		case 6:
			b6 = borrow
		case 7:
			b7 = borrow
		}
	}
	psw := r.sfr[SFR_PSW-0x80] &^ (PSW_CY | PSW_AC | PSW_OV)
	if b7 == 1 {
		psw |= PSW_CY
	}
	if b3 == 1 {
		psw |= PSW_AC
	}
	if b6 != b7 {
		psw |= PSW_OV
	}
	r.sfr[SFR_PSW-0x80] = psw
	r.wrDirect(SFR_ACC, res)
}

func (r *ref8051) refCycleLen(op byte) uint64 {
	// Independent cycle count table matching Synopsys DW8051 Databook Table 2-4.
	switch op {
	case 0xE0, 0xE2, 0xE3, 0xF0, 0xF2, 0xF3:
		return 2 + uint64(r.sfr[SFR_CKCON-0x80]&7)
	case 0x84, 0xA4:
		return 5
	case 0x02, 0x10, 0x12, 0x20, 0x22, 0x30, 0x32, 0xD5:
		return 4
	case 0x43, 0x53, 0x63, 0x73, 0x75, 0x80, 0x83, 0x85, 0x90, 0x93, 0xA3, 0x40, 0x50, 0x60, 0x70:
		return 3
	case 0x05, 0x15, 0x42, 0x44, 0x45, 0x52, 0x54, 0x55, 0x62, 0x64, 0x65,
		0x24, 0x25, 0x34, 0x35, 0x94, 0x95, 0x72, 0x82, 0x92, 0xA0, 0xA2, 0xB0, 0xB2, 0xC2, 0xD2,
		0x74, 0xC0, 0xC5, 0xD0, 0xE5, 0xF5,
		0x76, 0x77, 0x78, 0x79, 0x7A, 0x7B, 0x7C, 0x7D, 0x7E, 0x7F,
		0x86, 0x87, 0x88, 0x89, 0x8A, 0x8B, 0x8C, 0x8D, 0x8E, 0x8F,
		0xA6, 0xA7, 0xA8, 0xA9, 0xAA, 0xAB, 0xAC, 0xAD, 0xAE, 0xAF:
		return 2
	}
	if op&0x0F == 0x01 { // AJMP / ACALL
		return 3
	}
	if op >= 0xB4 && op <= 0xBF { // CJNE
		return 4
	}
	if op >= 0xD8 && op <= 0xDF { // DJNZ Rn
		return 3
	}
	return 1
}

func (r *ref8051) advanceOneCycle(skipSerialTX bool) uint16 {
	var ovf uint16
	tcon := r.sfr[SFR_TCON-0x80]
	tmod := r.sfr[SFR_TMOD-0x80]
	ckcon := r.sfr[SFR_CKCON-0x80]

	r.clk12++
	var div12 uint32
	if r.clk12 >= cyclesPerClk12 {
		r.clk12 -= cyclesPerClk12
		div12 = 1
	}

	tick0 := div12
	if ckcon&ckconT0M != 0 {
		tick0 = 1
	}
	mode0 := tmod & 0x03
	if tick0 > 0 {
		if tcon&(1<<4) != 0 && tmod&tmodCounter0 == 0 && (tmod&tmodGate0 == 0 || !r.int0Low) {
			switch mode0 {
			case 0:
				val := ((uint32(r.sfr[SFR_TH0-0x80]) << 5) | uint32(r.sfr[SFR_TL0-0x80]&0x1F)) + 1
				if val == 0x2000 {
					val = 0
					r.sfr[SFR_TCON-0x80] |= 1 << 5
					ovf |= irqBitTimer0
				}
				r.sfr[SFR_TL0-0x80] = (r.sfr[SFR_TL0-0x80] & 0xE0) | byte(val&0x1F)
				r.sfr[SFR_TH0-0x80] = byte(val >> 5)
			case 1:
				val := ((uint32(r.sfr[SFR_TH0-0x80]) << 8) | uint32(r.sfr[SFR_TL0-0x80])) + 1
				if val == 0x10000 {
					val = 0
					r.sfr[SFR_TCON-0x80] |= 1 << 5
					ovf |= irqBitTimer0
				}
				r.sfr[SFR_TL0-0x80] = byte(val)
				r.sfr[SFR_TH0-0x80] = byte(val >> 8)
			case 2:
				tl0 := r.sfr[SFR_TL0-0x80] + 1
				if tl0 == 0 {
					r.sfr[SFR_TCON-0x80] |= 1 << 5
					ovf |= irqBitTimer0
					tl0 = r.sfr[SFR_TH0-0x80]
				}
				r.sfr[SFR_TL0-0x80] = tl0
			case 3:
				tl0 := r.sfr[SFR_TL0-0x80] + 1
				if tl0 == 0 {
					r.sfr[SFR_TCON-0x80] |= 1 << 5
					ovf |= irqBitTimer0
				}
				r.sfr[SFR_TL0-0x80] = tl0
			}
		}
		if mode0 == 3 && (tcon&(1<<6)) != 0 {
			th0 := r.sfr[SFR_TH0-0x80] + 1
			if th0 == 0 {
				r.sfr[SFR_TCON-0x80] |= 1 << 7
				ovf |= irqBitTimer1
			}
			r.sfr[SFR_TH0-0x80] = th0
		}
	}

	mode1 := (tmod >> 4) & 0x03
	t1Runs := mode1 != 3 && tmod&tmodCounter1 == 0 && (mode0 == 3 || (tcon&(1<<6) != 0 && (tmod&tmodGate1 == 0 || !r.int1Low)))
	tick1 := div12
	if ckcon&ckconT1M != 0 {
		tick1 = 1
	}
	if t1Runs && tick1 > 0 {
		setsTF1 := mode0 != 3
		switch mode1 {
		case 0:
			val := ((uint32(r.sfr[SFR_TH1-0x80]) << 5) | uint32(r.sfr[SFR_TL1-0x80]&0x1F)) + 1
			if val == 0x2000 {
				val = 0
				if setsTF1 {
					r.sfr[SFR_TCON-0x80] |= 1 << 7
					ovf |= irqBitTimer1
				}
			}
			r.sfr[SFR_TL1-0x80] = (r.sfr[SFR_TL1-0x80] & 0xE0) | byte(val&0x1F)
			r.sfr[SFR_TH1-0x80] = byte(val >> 5)
		case 1:
			val := ((uint32(r.sfr[SFR_TH1-0x80]) << 8) | uint32(r.sfr[SFR_TL1-0x80])) + 1
			if val == 0x10000 {
				val = 0
				if setsTF1 {
					r.sfr[SFR_TCON-0x80] |= 1 << 7
					ovf |= irqBitTimer1
				}
			}
			r.sfr[SFR_TL1-0x80] = byte(val)
			r.sfr[SFR_TH1-0x80] = byte(val >> 8)
		case 2:
			tl1 := r.sfr[SFR_TL1-0x80] + 1
			if tl1 == 0 {
				if setsTF1 {
					r.sfr[SFR_TCON-0x80] |= 1 << 7
					ovf |= irqBitTimer1
				}
				tl1 = r.sfr[SFR_TH1-0x80]
			}
			r.sfr[SFR_TL1-0x80] = tl1
		}
	}

	t2con := r.sfr[SFR_T2CON-0x80]
	t2Runs := t2con&t2conTR2 != 0 && t2con&t2conCounter == 0
	baudGen := (t2con & t2conBaudGen) != 0
	tick2 := div12
	if baudGen {
		tick2 = 2
	} else if ckcon&ckconT2M != 0 {
		tick2 = 1
	}
	if t2Runs && tick2 > 0 {
		var reload uint32
		if baudGen || t2con&t2conCapture == 0 {
			reload = (uint32(r.sfr[SFR_RCAP2H-0x80]) << 8) | uint32(r.sfr[SFR_RCAP2L-0x80])
		}
		val := (uint32(r.sfr[SFR_TH2-0x80]) << 8) | uint32(r.sfr[SFR_TL2-0x80])
		for range tick2 {
			val++
			if val == 0x10000 {
				if !baudGen {
					r.sfr[SFR_T2CON-0x80] |= t2conTF2
					ovf |= irqBitTimer2
				}
				val = reload
			}
		}
		r.sfr[SFR_TL2-0x80] = byte(val)
		r.sfr[SFR_TH2-0x80] = byte(val >> 8)
	}

	if !skipSerialTX && r.serial0TXRemaining > 0 {
		txClockRuns := true
		sconMode := r.sfr[SFR_SCON-0x80] >> 6
		if sconMode == 1 || sconMode == 3 {
			if t2con&t2conTCLK != 0 {
				txClockRuns = t2Runs
			} else {
				txClockRuns = t1Runs
			}
		}
		if txClockRuns {
			r.serial0TXRemaining--
			if r.serial0TXRemaining == 0 {
				r.sfr[SFR_SCON-0x80] |= sconTI
				ovf |= irqBitSerial
			}
		}
	}
	return ovf
}

func (r *ref8051) dispatchableIRQMask() uint16 {
	if (r.sfr[SFR_IE-0x80]&0x80) == 0 || (r.irqActiveMask&irqPrioHigh) != 0 {
		return 0
	}
	en := r.sfr[SFR_IE-0x80] & 0x3F // EX0, ET0, EX1, ET1, ES0, ET2 (excludes ES1 and extended IRQs)
	if r.irqActiveMask != 0 {       // irqPrioLow active: only high-priority sources may preempt
		en &= r.sfr[SFR_IP-0x80]
	}
	return uint16(en) << 1
}

func (r *ref8051) pendingIRQMaskFor(enMask uint16) uint16 {
	if enMask == 0 {
		return 0
	}
	var mask uint16
	tcon := r.effectiveTCON()
	if tcon&tconIE0 != 0 {
		mask |= irqBitExt0
	}
	if tcon&tconTF0 != 0 {
		mask |= irqBitTimer0
	}
	if tcon&tconIE1 != 0 {
		mask |= irqBitExt1
	}
	if tcon&tconTF1 != 0 {
		mask |= irqBitTimer1
	}
	if r.sfr[SFR_SCON-0x80]&(sconRI|sconTI) != 0 {
		mask |= irqBitSerial
	}
	if r.sfr[SFR_T2CON-0x80]&(t2conTF2|t2conEXF2) != 0 {
		mask |= irqBitTimer2
	}
	return mask & enMask
}

func (r *ref8051) stepTimersAndInterrupts(cycles uint32, preFlags, enMask uint16) {
	if cycles == 0 {
		return
	}
	skipSerialTX := r.serial0TXSkipStep
	r.serial0TXSkipStep = false
	if r.irqInhibit || enMask == 0 {
		for range cycles {
			r.advanceOneCycle(skipSerialTX)
		}
		return
	}
	if preFlags != 0 {
		preFlags = r.pendingIRQMaskFor(preFlags)
	}
	var earlyFlags uint16
	for i := range cycles {
		ovf := r.advanceOneCycle(skipSerialTX)
		if i+1 < cycles {
			earlyFlags |= ovf
		}
	}
	if candidates := preFlags | (earlyFlags & enMask); candidates != 0 {
		r.checkInterruptsMask(candidates)
	}
}

func (r *ref8051) checkInterruptsMask(detected uint16) {
	if detected == 0 || (r.sfr[SFR_IE-0x80]&0x80) == 0 || (r.irqActiveMask&irqPrioHigh) != 0 {
		return
	}
	ie := r.sfr[SFR_IE-0x80] & 0x3F
	ip := r.sfr[SFR_IP-0x80]
	if r.tryDispatchPriorityLevel(ie, ip, detected, irqPrioHigh) {
		return
	}
	if r.irqActiveMask == 0 {
		r.tryDispatchPriorityLevel(ie, ^ip, detected, irqPrioLow)
	}
}

func (r *ref8051) tryDispatchPriorityLevel(ie, prioMask byte, detected uint16, prioBit byte) bool {
	mask := ie & prioMask
	tcon := r.effectiveTCON()
	if (mask&(1<<0)) != 0 && (detected&irqBitExt0) != 0 && (tcon&tconIE0) != 0 {
		if (tcon & tconIT0) != 0 {
			r.sfr[SFR_TCON-0x80] &^= tconIE0
		}
		r.dispatchISR(VecExt0, prioBit)
		return true
	}
	if (mask&(1<<1)) != 0 && (detected&irqBitTimer0) != 0 && (tcon&tconTF0) != 0 {
		r.sfr[SFR_TCON-0x80] &^= tconTF0
		r.dispatchISR(VecTimer0, prioBit)
		return true
	}
	if (mask&(1<<2)) != 0 && (detected&irqBitExt1) != 0 && (tcon&tconIE1) != 0 {
		if (tcon & tconIT1) != 0 {
			r.sfr[SFR_TCON-0x80] &^= tconIE1
		}
		r.dispatchISR(VecExt1, prioBit)
		return true
	}
	if (mask&(1<<3)) != 0 && (detected&irqBitTimer1) != 0 && (tcon&tconTF1) != 0 {
		r.sfr[SFR_TCON-0x80] &^= tconTF1
		r.dispatchISR(VecTimer1, prioBit)
		return true
	}
	if (mask&(1<<4)) != 0 && (detected&irqBitSerial) != 0 && (r.sfr[SFR_SCON-0x80]&(sconRI|sconTI)) != 0 {
		r.dispatchISR(VecSerial, prioBit)
		return true
	}
	if (mask&(1<<5)) != 0 && (detected&irqBitTimer2) != 0 && (r.sfr[SFR_T2CON-0x80]&(t2conTF2|t2conEXF2)) != 0 {
		r.dispatchISR(VecTimer2, prioBit)
		return true
	}
	return false
}

func (r *ref8051) dispatchISR(vec uint16, prioBit byte) {
	r.irqActiveMask |= prioBit
	r.push(byte(r.pc))
	r.push(byte(r.pc >> 8))
	r.pc = vec
	r.cycles += vectorCycles
	for range vectorCycles {
		r.advanceOneCycle(false)
	}
}

func (r *ref8051) step() bool {
	r.irqInhibit = false
	enMask := r.dispatchableIRQMask()
	preFlags := r.pendingIRQMaskFor(enMask)
	op := r.fetch()
	cyc := r.refCycleLen(op)
	r.inStep = true
	divByZero := r.execOpcode(op)
	r.inStep = false
	r.cycles += cyc
	r.stepTimersAndInterrupts(uint32(cyc), preFlags, enMask)
	return divByZero
}

func (r *ref8051) execOpcode(op byte) bool {
	hi := op >> 4
	lo := op & 0x0F

	// Handle AJMP / ACALL uniformly by low nibble 0x1.
	if lo == 1 {
		target := (r.pc & 0xF800) | (uint16(op&0xE0) << 3) | uint16(r.fetch())
		if hi&1 == 1 { // ACALL
			r.push(byte(r.pc))
			r.push(byte(r.pc >> 8))
		}
		r.pc = target
		return false
	}

	// Read operand value for ALU/MOV rows using low nibble (4=#imm, 5=direct, 6/7=@Ri, 8..F=Rn).
	readSrc := func() byte {
		switch {
		case lo == 4:
			return r.fetch()
		case lo == 5:
			return r.rdDirect(r.fetch())
		case lo == 6 || lo == 7:
			return r.iram[r.iram[r.bankReg(lo&1)]]
		default:
			return r.iram[r.bankReg(lo&7)]
		}
	}

	switch hi {
	case 0x0:
		switch {
		case lo == 0: // NOP
		case lo == 2: // LJMP
			h := uint16(r.fetch())
			l := uint16(r.fetch())
			r.pc = (h << 8) | l
		case lo == 3: // RR A
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, (a>>1)|(a<<7))
		case lo == 4: // INC A
			r.wrDirect(SFR_ACC, r.sfr[SFR_ACC-0x80]+1)
		case lo == 5: // INC direct
			a := r.fetch()
			r.wrDirect(a, r.rdDirect(a)+1)
		case lo == 6 || lo == 7: // INC @Ri
			p := r.iram[r.bankReg(lo&1)]
			r.iram[p]++
		default: // INC Rn
			r.iram[r.bankReg(lo&7)]++
		}
	case 0x1:
		switch {
		case lo == 0: // JBC
			b := r.fetch()
			rel := int8(r.fetch())
			if r.rdBit(b) {
				r.wrBit(b, false)
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case lo == 2: // LCALL
			h := uint16(r.fetch())
			l := uint16(r.fetch())
			r.push(byte(r.pc))
			r.push(byte(r.pc >> 8))
			r.pc = (h << 8) | l
		case lo == 3: // RRC A
			a := r.sfr[SFR_ACC-0x80]
			c := (r.sfr[SFR_PSW-0x80] & PSW_CY) != 0
			if a&1 != 0 {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			} else {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
			v := a >> 1
			if c {
				v |= 0x80
			}
			r.wrDirect(SFR_ACC, v)
		case lo == 4: // DEC A
			r.wrDirect(SFR_ACC, r.sfr[SFR_ACC-0x80]-1)
		case lo == 5: // DEC direct
			a := r.fetch()
			r.wrDirect(a, r.rdDirect(a)-1)
		case lo == 6 || lo == 7: // DEC @Ri
			p := r.iram[r.bankReg(lo&1)]
			r.iram[p]--
		default: // DEC Rn
			r.iram[r.bankReg(lo&7)]--
		}
	case 0x2:
		switch lo {
		case 0: // JB
			b := r.fetch()
			rel := int8(r.fetch())
			if r.rdBit(b) {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case 2: // RET
			h := r.pop()
			l := r.pop()
			r.pc = (uint16(h) << 8) | uint16(l)
		case 3: // RL A
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, (a<<1)|(a>>7))
		default: // ADD
			r.refAdd(readSrc(), false)
		}
	case 0x3:
		switch lo {
		case 0: // JNB
			b := r.fetch()
			rel := int8(r.fetch())
			if !r.rdBit(b) {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case 2: // RETI
			r.irqInhibit = true
			h := r.pop()
			l := r.pop()
			r.pc = (uint16(h) << 8) | uint16(l)
			if (r.irqActiveMask & irqPrioHigh) != 0 {
				r.irqActiveMask &^= irqPrioHigh
			} else {
				r.irqActiveMask &^= irqPrioLow
			}
		case 3: // RLC A
			a := r.sfr[SFR_ACC-0x80]
			c := (r.sfr[SFR_PSW-0x80] & PSW_CY) != 0
			if a&0x80 != 0 {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			} else {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
			v := a << 1
			if c {
				v |= 1
			}
			r.wrDirect(SFR_ACC, v)
		default: // ADDC
			r.refAdd(readSrc(), (r.sfr[SFR_PSW-0x80]&PSW_CY) != 0)
		}
	case 0x4:
		switch lo {
		case 0: // JC
			rel := int8(r.fetch())
			if (r.sfr[SFR_PSW-0x80] & PSW_CY) != 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case 2: // ORL direct, A
			a := r.fetch()
			r.wrDirect(a, r.rdDirect(a)|r.sfr[SFR_ACC-0x80])
		case 3: // ORL direct, #imm
			a := r.fetch()
			imm := r.fetch()
			r.wrDirect(a, r.rdDirect(a)|imm)
		default: // ORL A, src
			r.wrDirect(SFR_ACC, r.sfr[SFR_ACC-0x80]|readSrc())
		}
	case 0x5:
		switch lo {
		case 0: // JNC
			rel := int8(r.fetch())
			if (r.sfr[SFR_PSW-0x80] & PSW_CY) == 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case 2: // ANL direct, A
			a := r.fetch()
			r.wrDirect(a, r.rdDirect(a)&r.sfr[SFR_ACC-0x80])
		case 3: // ANL direct, #imm
			a := r.fetch()
			imm := r.fetch()
			r.wrDirect(a, r.rdDirect(a)&imm)
		default: // ANL A, src
			r.wrDirect(SFR_ACC, r.sfr[SFR_ACC-0x80]&readSrc())
		}
	case 0x6:
		switch lo {
		case 0: // JZ
			rel := int8(r.fetch())
			if r.sfr[SFR_ACC-0x80] == 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case 2: // XRL direct, A
			a := r.fetch()
			r.wrDirect(a, r.rdDirect(a)^r.sfr[SFR_ACC-0x80])
		case 3: // XRL direct, #imm
			a := r.fetch()
			imm := r.fetch()
			r.wrDirect(a, r.rdDirect(a)^imm)
		default: // XRL A, src
			r.wrDirect(SFR_ACC, r.sfr[SFR_ACC-0x80]^readSrc())
		}
	case 0x7:
		switch {
		case lo == 0: // JNZ
			rel := int8(r.fetch())
			if r.sfr[SFR_ACC-0x80] != 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case lo == 2: // ORL C, bit
			if r.rdBit(r.fetch()) {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			}
		case lo == 3: // JMP @A+DPTR
			r.pc = uint16(r.sfr[SFR_ACC-0x80]) + r.getDPTR()
		case lo == 4: // MOV A, #imm
			r.wrDirect(SFR_ACC, r.fetch())
		case lo == 5: // MOV direct, #imm
			a := r.fetch()
			r.wrDirect(a, r.fetch())
		case lo == 6 || lo == 7: // MOV @Ri, #imm
			r.iram[r.iram[r.bankReg(lo&1)]] = r.fetch()
		default: // MOV Rn, #imm
			r.iram[r.bankReg(lo&7)] = r.fetch()
		}
	case 0x8:
		switch {
		case lo == 0: // SJMP
			rel := int8(r.fetch())
			r.pc = uint16(int32(r.pc) + int32(rel))
		case lo == 2: // ANL C, bit
			if !r.rdBit(r.fetch()) {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
		case lo == 3: // MOVC A, @A+PC
			r.wrDirect(SFR_ACC, r.rom[r.pc+uint16(r.sfr[SFR_ACC-0x80])])
		case lo == 4: // DIV AB
			b := r.sfr[SFR_B-0x80]
			r.sfr[SFR_PSW-0x80] &^= PSW_CY | PSW_OV
			if b == 0 {
				r.sfr[SFR_PSW-0x80] |= PSW_OV
				return true
			}
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, a/b)
			r.sfr[SFR_B-0x80] = a % b
		case lo == 5: // MOV dst, src (src fetched first)
			src := r.fetch()
			dst := r.fetch()
			r.wrDirect(dst, r.rdDirect(src))
		case lo == 6 || lo == 7: // MOV direct, @Ri
			a := r.fetch()
			r.wrDirect(a, r.iram[r.iram[r.bankReg(lo&1)]])
		default: // MOV direct, Rn
			a := r.fetch()
			r.wrDirect(a, r.iram[r.bankReg(lo&7)])
		}
	case 0x9:
		switch lo {
		case 0: // MOV DPTR, #imm16
			h := uint16(r.fetch())
			l := uint16(r.fetch())
			r.setDPTR((h << 8) | l)
		case 2: // MOV bit, C
			r.wrBit(r.fetch(), (r.sfr[SFR_PSW-0x80]&PSW_CY) != 0)
		case 3: // MOVC A, @A+DPTR
			r.wrDirect(SFR_ACC, r.rom[r.getDPTR()+uint16(r.sfr[SFR_ACC-0x80])])
		default: // SUBB
			r.refSubb(readSrc())
		}
	case 0xA:
		switch {
		case lo == 0: // ORL C, /bit
			if !r.rdBit(r.fetch()) {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			}
		case lo == 2: // MOV C, bit
			if r.rdBit(r.fetch()) {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			} else {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
		case lo == 3: // INC DPTR
			r.setDPTR(r.getDPTR() + 1)
		case lo == 4: // MUL AB
			p := uint16(r.sfr[SFR_ACC-0x80]) * uint16(r.sfr[SFR_B-0x80])
			r.wrDirect(SFR_ACC, byte(p))
			r.sfr[SFR_B-0x80] = byte(p >> 8)
			r.sfr[SFR_PSW-0x80] &^= PSW_CY | PSW_OV
			if p > 0xFF {
				r.sfr[SFR_PSW-0x80] |= PSW_OV
			}
		case lo == 5: // DW8051 reserved 0xA5: 1-byte, 1-cycle NOP
		case lo == 6 || lo == 7: // MOV @Ri, direct
			r.iram[r.iram[r.bankReg(lo&1)]] = r.rdDirect(r.fetch())
		default: // MOV Rn, direct
			r.iram[r.bankReg(lo&7)] = r.rdDirect(r.fetch())
		}
	case 0xB:
		switch {
		case lo == 0: // ANL C, /bit
			if r.rdBit(r.fetch()) {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
		case lo == 2: // CPL bit
			b := r.fetch()
			r.wrBit(b, !r.rdBit(b))
		case lo == 3: // CPL C
			r.sfr[SFR_PSW-0x80] ^= PSW_CY
		default: // CJNE
			var lhs, rhs byte
			switch {
			case lo == 4:
				lhs, rhs = r.sfr[SFR_ACC-0x80], r.fetch()
			case lo == 5:
				lhs, rhs = r.sfr[SFR_ACC-0x80], r.rdDirect(r.fetch())
			case lo == 6 || lo == 7:
				lhs, rhs = r.iram[r.iram[r.bankReg(lo&1)]], r.fetch()
			default:
				lhs, rhs = r.iram[r.bankReg(lo&7)], r.fetch()
			}
			rel := int8(r.fetch())
			if lhs < rhs {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			} else {
				r.sfr[SFR_PSW-0x80] &^= PSW_CY
			}
			if lhs != rhs {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		}
	case 0xC:
		switch {
		case lo == 0: // PUSH direct
			r.push(r.rdDirect(r.fetch()))
		case lo == 2: // CLR bit
			r.wrBit(r.fetch(), false)
		case lo == 3: // CLR C
			r.sfr[SFR_PSW-0x80] &^= PSW_CY
		case lo == 4: // SWAP A
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, (a<<4)|(a>>4))
		case lo == 5: // XCH A, direct
			addr := r.fetch()
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, r.rdDirect(addr))
			r.wrDirect(addr, a)
		case lo == 6 || lo == 7: // XCH A, @Ri
			p := r.iram[r.bankReg(lo&1)]
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, r.iram[p])
			r.iram[p] = a
		default: // XCH A, Rn
			idx := r.bankReg(lo & 7)
			a := r.sfr[SFR_ACC-0x80]
			r.wrDirect(SFR_ACC, r.iram[idx])
			r.iram[idx] = a
		}
	case 0xD:
		switch {
		case lo == 0: // POP direct
			r.wrDirect(r.fetch(), r.pop())
		case lo == 2: // SETB bit
			r.wrBit(r.fetch(), true)
		case lo == 3: // SETB C
			r.sfr[SFR_PSW-0x80] |= PSW_CY
		case lo == 4: // DA A
			a := uint16(r.sfr[SFR_ACC-0x80])
			cy := (r.sfr[SFR_PSW-0x80] & PSW_CY) != 0
			ac := (r.sfr[SFR_PSW-0x80] & PSW_AC) != 0
			if (a&0x0F) > 9 || ac {
				a += 0x06
				if a > 0xFF {
					cy = true
				}
			}
			if (byte(a)&0xF0) > 0x90 || cy {
				a += 0x60
				if a > 0xFF {
					cy = true
				}
			}
			if cy {
				r.sfr[SFR_PSW-0x80] |= PSW_CY
			}
			r.wrDirect(SFR_ACC, byte(a))
		case lo == 5: // DJNZ direct, rel
			addr := r.fetch()
			rel := int8(r.fetch())
			v := r.rdDirect(addr) - 1
			r.wrDirect(addr, v)
			if v != 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		case lo == 6 || lo == 7: // XCHD A, @Ri
			p := r.iram[r.bankReg(lo&1)]
			a := r.sfr[SFR_ACC-0x80]
			m := r.iram[p]
			r.wrDirect(SFR_ACC, (a&0xF0)|(m&0x0F))
			r.iram[p] = (m & 0xF0) | (a & 0x0F)
		default: // DJNZ Rn, rel
			idx := r.bankReg(lo & 7)
			rel := int8(r.fetch())
			r.iram[idx]--
			if r.iram[idx] != 0 {
				r.pc = uint16(int32(r.pc) + int32(rel))
			}
		}
	case 0xE:
		switch {
		case lo == 0: // MOVX A, @DPTR
			r.wrDirect(SFR_ACC, r.xdata[r.getDPTR()])
		case lo == 2 || lo == 3: // MOVX A, @Ri (DW8051 uses MPAGE)
			addr := (uint16(r.sfr[SFR_MPAGE-0x80]) << 8) | uint16(r.iram[r.bankReg(lo&1)])
			r.wrDirect(SFR_ACC, r.xdata[addr])
		case lo == 4: // CLR A
			r.wrDirect(SFR_ACC, 0)
		default: // MOV A, direct/@Ri/Rn
			r.wrDirect(SFR_ACC, readSrc())
		}
	case 0xF:
		switch {
		case lo == 0: // MOVX @DPTR, A
			addr := r.getDPTR()
			r.xdata[addr] = r.sfr[SFR_ACC-0x80]
			r.wroteX, r.lastXAddr = true, addr
		case lo == 2 || lo == 3: // MOVX @Ri, A (DW8051 uses MPAGE)
			addr := (uint16(r.sfr[SFR_MPAGE-0x80]) << 8) | uint16(r.iram[r.bankReg(lo&1)])
			r.xdata[addr] = r.sfr[SFR_ACC-0x80]
			r.wroteX, r.lastXAddr = true, addr
		case lo == 4: // CPL A
			r.wrDirect(SFR_ACC, ^r.sfr[SFR_ACC-0x80])
		case lo == 5: // MOV direct, A
			r.wrDirect(r.fetch(), r.sfr[SFR_ACC-0x80])
		case lo == 6 || lo == 7: // MOV @Ri, A
			r.iram[r.iram[r.bankReg(lo&1)]] = r.sfr[SFR_ACC-0x80]
		default: // MOV Rn, A
			r.iram[r.bankReg(lo&7)] = r.sfr[SFR_ACC-0x80]
		}
	}
	return false
}

var diffWatchedSFRs = []byte{
	SFR_ACC, SFR_B, SFR_PSW, SFR_SP,
	SFR_DPL, SFR_DPH, SFR_DPL1, SFR_DPH1, SFR_DPS,
	SFR_MPAGE, SFR_P0, SFR_P1, SFR_P2, SFR_P3,
	SFR_CKCON, SFR_PSBANK,
	SFR_TCON, SFR_TMOD, SFR_TL0, SFR_TL1, SFR_TH0, SFR_TH1,
	SFR_SCON, SFR_SBUF, SFR_IE, SFR_IP,
	SFR_T2CON, SFR_RCAP2L, SFR_RCAP2H, SFR_TL2, SFR_TH2,
}

func assertRefEqual(t *testing.T, label string, c *CPU, r *ref8051, divByZero bool) {
	t.Helper()
	if c.PC != r.pc {
		t.Fatalf("%s: PC got=0x%04X ref=0x%04X", label, c.PC, r.pc)
	}
	if c.Cycles != r.cycles {
		t.Fatalf("%s: Cycles got=%d ref=%d", label, c.Cycles, r.cycles)
	}
	if c.clk12 != r.clk12 {
		t.Fatalf("%s: clk12 got=%d ref=%d", label, c.clk12, r.clk12)
	}
	if c.serial0TXRemaining != r.serial0TXRemaining {
		t.Fatalf("%s: serial0TXRemaining got=%d ref=%d", label, c.serial0TXRemaining, r.serial0TXRemaining)
	}
	if c.serial0TXSkipStep != r.serial0TXSkipStep {
		t.Fatalf("%s: serial0TXSkipStep got=%v ref=%v", label, c.serial0TXSkipStep, r.serial0TXSkipStep)
	}
	if c.irqActiveMask != r.irqActiveMask {
		t.Fatalf("%s: irqActiveMask got=0x%02X ref=0x%02X", label, c.irqActiveMask, r.irqActiveMask)
	}
	if c.irqInhibit != r.irqInhibit {
		t.Fatalf("%s: irqInhibit got=%v ref=%v", label, c.irqInhibit, r.irqInhibit)
	}
	if divByZero {
		// Architectural DIV AB with B=0 leaves A and B undefined; verify CY=0, OV=1,
		// preserved PSW flags, parity consistency with A, and all unrelated state.
		gotPSW := c.PSW()
		wantPSW := r.rdDirect(SFR_PSW)
		if c.CY() || !c.OV() {
			t.Fatalf("%s: DIV/0 flags got PSW=0x%02X, want CY=0 OV=1", label, gotPSW)
		}
		const pswPreserved = PSW_AC | PSW_F0 | PSW_RS1 | PSW_RS0 | PSW_F1
		if (gotPSW & pswPreserved) != (wantPSW & pswPreserved) {
			t.Fatalf("%s: DIV/0 preserved PSW bits got=0x%02X ref=0x%02X", label, gotPSW&pswPreserved, wantPSW&pswPreserved)
		}
		wantP := byte(bits.OnesCount8(c.A()) & 1)
		if (gotPSW & PSW_P) != wantP {
			t.Fatalf("%s: DIV/0 parity got=%d want=%d (A=0x%02X PSW=0x%02X)", label, gotPSW&PSW_P, wantP, c.A(), gotPSW)
		}
	}
	if c.IRAM != r.iram {
		for i := range 256 {
			if c.IRAM[i] != r.iram[i] {
				t.Fatalf("%s: IRAM[0x%02X] got=0x%02X ref=0x%02X", label, i, c.IRAM[i], r.iram[i])
			}
		}
	}
	for _, sfr := range diffWatchedSFRs {
		if divByZero && (sfr == SFR_ACC || sfr == SFR_B || sfr == SFR_PSW) {
			continue
		}
		got := c.ReadDirect(sfr)
		want := r.rdDirect(sfr)
		if got != want {
			t.Fatalf("%s: SFR[0x%02X] got=0x%02X ref=0x%02X", label, sfr, got, want)
		}
	}
	if r.wroteX && c.XDATA[r.lastXAddr] != r.xdata[r.lastXAddr] {
		t.Fatalf("%s: XDATA[0x%04X] got=0x%02X ref=0x%02X", label, r.lastXAddr, c.XDATA[r.lastXAddr], r.xdata[r.lastXAddr])
	}
}

func assertRefXDATAEqual(t *testing.T, label string, c *CPU, r *ref8051) {
	t.Helper()
	if c.XDATA != r.xdata {
		for i := range 65536 {
			if c.XDATA[i] != r.xdata[i] {
				t.Fatalf("%s: XDATA[0x%04X] got=0x%02X ref=0x%02X", label, i, c.XDATA[i], r.xdata[i])
			}
		}
	}
}

func syncState(c *CPU, r *ref8051) {
	c.Reset()
	c.PC = r.pc
	c.Cycles = r.cycles
	c.IRAM = r.iram
	c.SFR = r.sfr
	c.XDATA = r.xdata
	c.clk12 = r.clk12
	c.serial0TXRemaining = r.serial0TXRemaining
	c.serial0TXSkipStep = r.serial0TXSkipStep
	c.irqActiveMask = r.irqActiveMask
	c.irqInhibit = r.irqInhibit
	c.int0Low = r.int0Low
	c.int1Low = r.int1Low
}

func isModeledDiffSFR(addr byte) bool {
	switch addr {
	case SFR_ACC, SFR_B, SFR_PSW, SFR_SP,
		SFR_DPL, SFR_DPH, SFR_DPL1, SFR_DPH1, SFR_DPS,
		SFR_MPAGE, SFR_P0, SFR_P1, SFR_P2, SFR_P3,
		SFR_CKCON, SFR_PSBANK,
		SFR_TCON, SFR_TMOD, SFR_TL0, SFR_TL1, SFR_TH0, SFR_TH1,
		SFR_SCON, SFR_SBUF, SFR_IE, SFR_IP,
		SFR_T2CON, SFR_RCAP2L, SFR_RCAP2H, SFR_TL2, SFR_TH2:
		return true
	}
	return false
}

func writesUnmodeledSFR(rom *[65536]byte, pc uint16) bool {
	op := rom[pc]
	switch op {
	case 0x05, 0x15, 0x42, 0x43, 0x52, 0x53, 0x62, 0x63, 0x75,
		0x86, 0x87, 0x88, 0x89, 0x8A, 0x8B, 0x8C, 0x8D, 0x8E, 0x8F,
		0xC5, 0xD0, 0xD5, 0xF5:
		addr := rom[pc+1]
		return addr >= 0x80 && !isModeledDiffSFR(addr)
	case 0x85: // MOV dst, src (dst is second operand)
		dst := rom[pc+2]
		return dst >= 0x80 && !isModeledDiffSFR(dst)
	case 0x10, 0x92, 0xB2, 0xC2, 0xD2:
		b := rom[pc+1]
		return b >= 0x80 && !isModeledDiffSFR(b&0xF8)
	}
	return false
}

func relBranchOffsetIdx(op byte) int {
	switch op {
	case 0x40, 0x50, 0x60, 0x70, 0x80, 0xD8, 0xD9, 0xDA, 0xDB, 0xDC, 0xDD, 0xDE, 0xDF:
		return 1
	case 0x10, 0x20, 0x30, 0xB4, 0xB5, 0xB6, 0xB7, 0xB8, 0xB9, 0xBA, 0xBB, 0xBC, 0xBD, 0xBE, 0xBF, 0xD5:
		return 2
	}
	return 0
}

func TestDifferentialAll256Opcodes(t *testing.T) {
	rom := new([65536]byte)
	cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
	ref := newRef8051(rom)

	// Distinct ROM bytes so MOVC observes meaningful values across wraps.
	for i := range rom {
		rom[i] = byte((i*29 + (i>>8)*17) & 0xFF)
	}

	edgeStates := []struct {
		name  string
		setup func(*ref8051)
	}{
		{
			name: "bank0_zero_flags",
			setup: func(r *ref8051) {
				r.pc = 0x1000
				r.sfr[SFR_ACC-0x80] = 0x00
				r.sfr[SFR_B-0x80] = 0x00
				r.sfr[SFR_PSW-0x80] = 0x00
				r.sfr[SFR_SP-0x80] = 0x07
				r.sfr[SFR_DPS-0x80] = 0x00
				r.sfr[SFR_CKCON-0x80] = 0x00
				r.sfr[SFR_MPAGE-0x80] = 0x02
			},
		},
		{
			name: "bank3_all_flags_upper_iram_dptr1_stretch7",
			setup: func(r *ref8051) {
				r.pc = 0x07FE // AJMP/ACALL page boundary
				r.sfr[SFR_ACC-0x80] = 0xFA
				r.sfr[SFR_B-0x80] = 0x07
				r.sfr[SFR_PSW-0x80] = PSW_CY | PSW_AC | PSW_OV | PSW_RS1 | PSW_RS0 | PSW_F0
				r.sfr[SFR_SP-0x80] = 0xFF // wraparound stack
				r.sfr[SFR_DPL1-0x80] = 0xF0
				r.sfr[SFR_DPH1-0x80] = 0xFF
				r.sfr[SFR_DPS-0x80] = 0x01
				r.sfr[SFR_CKCON-0x80] = 0x07
				r.sfr[SFR_MPAGE-0x80] = 0x81
				for reg := byte(0); reg < 8; reg++ {
					r.iram[0x18+reg] = 0x80 + reg*7
				}
			},
		},
		{
			name: "pc_ffff_wrap_dptr_wrap",
			setup: func(r *ref8051) {
				r.pc = 0xFFFF
				r.sfr[SFR_ACC-0x80] = 0x7F
				r.sfr[SFR_B-0x80] = 0x80
				r.sfr[SFR_PSW-0x80] = PSW_CY | PSW_RS0
				r.sfr[SFR_SP-0x80] = 0x7F
				r.sfr[SFR_DPL-0x80] = 0xFF
				r.sfr[SFR_DPH-0x80] = 0xFF
				r.sfr[SFR_DPS-0x80] = 0x00
				r.sfr[SFR_CKCON-0x80] = 0x03
				r.sfr[SFR_MPAGE-0x80] = 0xFF
			},
		},
	}

	operands := [][2]byte{
		{0x40, 0x05},
		{0x90, 0xFE},
		{SFR_ACC, 0x01},
		{SFR_PSW, 0x81},
		{SFR_SP, 0xFF},
		{0xD0, 0x04},
		{SFR_TCON, 0x50},
		{SFR_IE, 0x82},
		{SFR_IP, 0x02},
	}

	for _, st := range edgeStates {
		for op := range 256 {
			for _, ops := range operands {
				ref = newRef8051(rom)
				st.setup(ref)
				ref.iram[0x40] = 0x33
				ref.iram[0x80] = 0x99
				ref.iram[0x81] = 0x55
				ref.iram[0x90] = 0xA5
				ref.iram[0x28] = 0xAA
				ref.xdata[0x0280] = 0x6C
				ref.xdata[0xFFFF] = 0x4E
				ref.xdata[0x8180] = 0xD1
				rom[ref.pc] = byte(op)
				rom[ref.pc+1] = ops[0]
				rom[ref.pc+2] = ops[1]

				// Avoid targeting unmodeled SFRs (PCON, EIE/EIP/EXIF/EICON, Serial 1, unmapped slots).
				if ops[0] >= 0x80 && !isModeledDiffSFR(ops[0]) {
					continue
				}
				// For 0x85 (MOV dst, src), skip when dst is an unmodeled SFR.
				if op == 0x85 && ops[1] >= 0x80 && !isModeledDiffSFR(ops[1]) {
					continue
				}
				// For bit ops, restrict SFR bit targets to modeled bit-addressable SFRs.
				if (op == 0x10 || op == 0x20 || op == 0x30 || op == 0x72 || op == 0x82 || op == 0x92 || op == 0xA0 || op == 0xA2 || op == 0xB0 || op == 0xB2 || op == 0xC2 || op == 0xD2) && ops[0] >= 0x80 {
					if !isModeledDiffSFR(ops[0] & 0xF8) {
						continue
					}
				}

				syncState(cpu, ref)
				ref.wroteX = false
				div0 := ref.step()
				cpu.Step()
				label := st.name + " op=" + byteHex(byte(op)) + " ops=" + byteHex(ops[0]) + "," + byteHex(ops[1])
				assertRefEqual(t, label, cpu, ref, div0)
				assertRefXDATAEqual(t, label, cpu, ref)
			}
		}
	}
}

func byteHex(b byte) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[b>>4], digits[b&0x0F]})
}

type randomProgConfig struct {
	startPC     int
	region      int
	safeSFRs    []byte
	safeBitSFRs []byte
	forbidPSW0  bool // skip bit 0xD0 (PSW.0) for uCsim, where direct PSW writes don't recompute parity
	forbidA5    bool // skip undefined opcode 0xA5 for uCsim version independence
}

// generateAlignedRandomProgram lays out aligned instructions across all opcodes in [cfg.startPC, cfg.region),
// terminates the stream with an LJMP sentinel back to the first instruction, and patches all
// LJMP/LCALL, AJMP/ACALL, and relative branch targets onto valid instruction boundaries.
func generateAlignedRandomProgram(rng *rand.Rand, rom *[65536]byte, cfg randomProgConfig) []uint16 {
	pickDirect := func() byte {
		if rng.IntN(3) == 0 {
			return cfg.safeSFRs[rng.IntN(len(cfg.safeSFRs))]
		}
		return byte(rng.IntN(0x80))
	}
	pickBit := func() byte {
		if rng.IntN(3) == 0 {
			sfr := cfg.safeBitSFRs[rng.IntN(len(cfg.safeBitSFRs))]
			bit := byte(rng.IntN(8))
			if cfg.forbidPSW0 && sfr == SFR_PSW && bit == 0 {
				bit = byte(1 + rng.IntN(7))
			}
			return sfr | bit
		}
		return byte(rng.IntN(0x80))
	}

	var instPCs []uint16
	var blockPCs [8][]uint16

	// Pass 1: lay out aligned instructions in [cfg.startPC, cfg.region).
	pc := cfg.startPC
	for pc <= cfg.region-6 {
		op := byte(rng.IntN(256))
		if cfg.forbidA5 && op == 0xA5 {
			for op == 0xA5 {
				op = byte(rng.IntN(256))
			}
		}
		instPCs = append(instPCs, uint16(pc))
		blockPCs[pc>>8] = append(blockPCs[pc>>8], uint16(pc))
		rom[pc] = op
		switch op {
		case 0x02, 0x12: // LJMP, LCALL (target patched in pass 2)
			pc += 3
		case 0x90: // MOV DPTR, #imm16
			var target uint16
			if rng.IntN(2) == 0 {
				target = uint16(rng.IntN(cfg.region))
			} else {
				target = uint16(rng.IntN(65536))
			}
			rom[pc+1] = byte(target >> 8)
			rom[pc+2] = byte(target)
			pc += 3
		case 0x10, 0x20, 0x30: // JBC, JB, JNB (rel patched in pass 2)
			rom[pc+1] = pickBit()
			pc += 3
		case 0x72, 0x82, 0x92, 0xA0, 0xA2, 0xB0, 0xB2, 0xC2, 0xD2: // bit ops
			rom[pc+1] = pickBit()
			pc += 2
		case 0x05, 0x15, 0x25, 0x35, 0x42, 0x45, 0x52, 0x55, 0x62, 0x65, 0x86, 0x87,
			0x88, 0x89, 0x8A, 0x8B, 0x8C, 0x8D, 0x8E, 0x8F, 0x95, 0xA6, 0xA7,
			0xA8, 0xA9, 0xAA, 0xAB, 0xAC, 0xAD, 0xAE, 0xAF, 0xC0, 0xC5, 0xD0, 0xE5, 0xF5:
			rom[pc+1] = pickDirect()
			pc += 2
		case 0x43, 0x53, 0x63, 0x75: // op direct, #imm
			rom[pc+1] = pickDirect()
			rom[pc+2] = byte(rng.IntN(256))
			pc += 3
		case 0x85: // MOV dst, src (src first, dst second)
			rom[pc+1] = pickDirect()
			rom[pc+2] = pickDirect()
			pc += 3
		case 0xB5, 0xD5: // CJNE A, direct, rel / DJNZ direct, rel (rel patched in pass 2)
			rom[pc+1] = pickDirect()
			pc += 3
		default:
			l := InstructionLen(op)
			for i := 1; i < l; i++ {
				rom[pc+i] = byte(rng.IntN(256))
			}
			pc += l
		}
	}
	codeEnd := pc
	rom[codeEnd] = 0x02
	rom[codeEnd+1] = byte(instPCs[0] >> 8)
	rom[codeEnd+2] = byte(instPCs[0])
	instPCs = append(instPCs, uint16(codeEnd))
	blockPCs[codeEnd>>8] = append(blockPCs[codeEnd>>8], uint16(codeEnd))
	for i := codeEnd + 3; i < cfg.region; i++ {
		rom[i] = 0
	}

	// Pass 2: patch control-flow targets to valid aligned instruction boundaries.
	for _, ipc := range instPCs[:len(instPCs)-1] {
		op := rom[ipc]
		switch {
		case op == 0x02 || op == 0x12: // LJMP, LCALL
			target := instPCs[rng.IntN(len(instPCs))]
			rom[ipc+1] = byte(target >> 8)
			rom[ipc+2] = byte(target)
		case op&0x1F == 0x01 || op&0x1F == 0x11: // AJMP, ACALL
			cands := blockPCs[op>>5]
			target := cands[rng.IntN(len(cands))]
			rom[ipc+1] = byte(target)
		default:
			if relIdx := relBranchOffsetIdx(op); relIdx > 0 {
				base := int(ipc) + relIdx + 1
				lo := sort.Search(len(instPCs), func(i int) bool { return int(instPCs[i]) >= base-128 })
				hi := sort.Search(len(instPCs), func(i int) bool { return int(instPCs[i]) > base+127 })
				target := instPCs[lo+rng.IntN(hi-lo)]
				rom[ipc+uint16(relIdx)] = byte(int8(int(target) - base))
			}
		}
	}
	return instPCs
}

func diffSBUFDuration(val byte) uint64 {
	if val&0x1F == 0 {
		return 0
	}
	return 1 + uint64(val&0x0F)
}

func emitDiffVectorStubs(rng *rand.Rand, rom *[65536]byte, isrBase int, cfg randomProgConfig) {
	vecs := []uint16{VecExt0, VecTimer0, VecExt1, VecTimer1, VecSerial, VecTimer2}
	for i := range 0x40 {
		rom[i] = 0x00 // NOP
	}
	for i := isrBase; i < 2048; i++ {
		rom[i] = 0x32 // RETI
	}
	pos := isrBase
	for _, vec := range vecs {
		rom[vec] = 0x02 // LJMP isr
		rom[vec+1] = byte(pos >> 8)
		rom[vec+2] = byte(pos)
		bodyLen := 1 + rng.IntN(3)
		for range bodyLen {
			switch rng.IntN(6) {
			case 0:
				rom[pos] = 0x00 // NOP
				pos++
			case 1:
				rom[pos] = 0x04 // INC A
				pos++
			case 2:
				rom[pos] = 0x05 // INC direct
				rom[pos+1] = cfg.safeSFRs[rng.IntN(len(cfg.safeSFRs))]
				pos += 2
			case 3:
				rom[pos] = 0xC2 // CLR bit
				rom[pos+1] = cfg.safeBitSFRs[rng.IntN(len(cfg.safeBitSFRs))] | byte(rng.IntN(8))
				pos += 2
			case 4:
				rom[pos] = 0xD2 // SETB bit
				rom[pos+1] = cfg.safeBitSFRs[rng.IntN(len(cfg.safeBitSFRs))] | byte(rng.IntN(8))
				pos += 2
			default:
				rom[pos] = 0x75 // MOV direct, #imm
				rom[pos+1] = cfg.safeSFRs[rng.IntN(len(cfg.safeSFRs))]
				rom[pos+2] = byte(rng.IntN(256))
				pos += 3
			}
		}
		rom[pos] = 0x32 // RETI
		pos++
	}
}

func TestDifferentialRandomPrograms(t *testing.T) {
	numPrograms := 3000
	if testing.Short() {
		numPrograms = 1000
	}
	const stepsPerProgram = 64
	const progRegion = 2048 // 0x0000..0x07FF covers all eight 256-byte AJMP/ACALL blocks
	const isrBase = 0x07A0

	baseSafeSFRs := []byte{
		SFR_ACC, SFR_B, SFR_PSW, SFR_SP,
		SFR_DPL, SFR_DPH, SFR_DPL1, SFR_DPH1, SFR_DPS,
		SFR_MPAGE, SFR_P0, SFR_P1, SFR_P2, SFR_P3,
		SFR_CKCON, SFR_PSBANK,
		SFR_TCON, SFR_TMOD, SFR_TL0, SFR_TL1, SFR_TH0, SFR_TH1,
		SFR_SCON, SFR_SBUF, SFR_IE, SFR_IP,
		SFR_T2CON, SFR_RCAP2L, SFR_RCAP2H, SFR_TL2, SFR_TH2,
	}
	baseSafeBitSFRs := []byte{
		SFR_P0, SFR_P1, SFR_P2, SFR_P3, SFR_PSW, SFR_ACC, SFR_B,
		SFR_TCON, SFR_SCON, SFR_IE, SFR_IP, SFR_T2CON,
	}

	rng := rand.New(rand.NewPCG(0x8051_2026, 0xD8051_0001))
	rom := new([65536]byte)
	cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
	cpu.SetSFRHooks(SFR_SBUF, nil, func(c *CPU, addr, val byte) {
		c.StartSerial0TX(diffSBUFDuration(val))
	})

	totalSteps := 0
	var irqByVec [6]int // VecExt0, VecTimer0, VecExt1, VecTimer1, VecSerial, VecTimer2
	totalPreemptions := 0
	totalRETIUnwinds := 0
	totalSBUFWrites := 0
	totalTIExpiries := 0

	for prog := range numPrograms {
		irqBiased := prog%2 == 1
		cfg := randomProgConfig{
			region:      progRegion,
			safeSFRs:    baseSafeSFRs,
			safeBitSFRs: baseSafeBitSFRs,
		}
		if irqBiased {
			cfg.startPC = 0x0040
			cfg.region = isrBase
		}
		instPCs := generateAlignedRandomProgram(rng, rom, cfg)
		if irqBiased {
			emitDiffVectorStubs(rng, rom, isrBase, cfg)
		}

		sbufWrote := false
		ref := newRef8051(rom)
		ref.onSBUFWrite = func(r *ref8051, val byte) {
			sbufWrote = true
			totalSBUFWrites++
			r.startSerial0TX(diffSBUFDuration(val))
		}
		ref.pc = instPCs[rng.IntN(len(instPCs)-1)]
		ref.sfr[SFR_ACC-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_B-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_PSW-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_SP-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_DPL-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_DPH-0x80] = byte(rng.IntN(8))
		ref.sfr[SFR_DPL1-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_DPH1-0x80] = byte(rng.IntN(8))
		ref.sfr[SFR_DPS-0x80] = byte(rng.IntN(2))
		ref.sfr[SFR_MPAGE-0x80] = byte(rng.IntN(8))
		ref.clk12 = uint32(rng.IntN(cyclesPerClk12))
		ref.sfr[SFR_CKCON-0x80] = byte(rng.IntN(64)) // stretch + T0M/T1M/T2M
		ref.sfr[SFR_TMOD-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TCON-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_T2CON-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_SCON-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_SBUF-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_IE-0x80] = byte(rng.IntN(256)) & 0xBF // exclude ES1
		ref.sfr[SFR_IP-0x80] = ipReset | (byte(rng.IntN(256)) & 0x3F)
		ref.sfr[SFR_TL0-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TH0-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TL1-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TH1-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TL2-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_TH2-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_RCAP2L-0x80] = byte(rng.IntN(256))
		ref.sfr[SFR_RCAP2H-0x80] = byte(rng.IntN(256))
		ref.serial0TXRemaining = uint64(rng.IntN(16))
		ref.int0Low = rng.IntN(4) == 0
		ref.int1Low = rng.IntN(4) == 0
		if irqBiased {
			ref.sfr[SFR_TCON-0x80] |= 0x50 // TR0 | TR1
			ref.sfr[SFR_T2CON-0x80] |= t2conTR2
			ref.sfr[SFR_IE-0x80] |= 0x80 | byte(rng.IntN(0x40)) // EA + enabled standard sources
			ref.sfr[SFR_TL0-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_TH0-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_TL1-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_TH1-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_TL2-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_TH2-0x80] = 0xFF
			ref.sfr[SFR_RCAP2L-0x80] = 0xF0 | byte(rng.IntN(16))
			ref.sfr[SFR_RCAP2H-0x80] = 0xFF
			ref.serial0TXRemaining = uint64(1 + rng.IntN(8))
		}
		for i := range 256 {
			ref.iram[i] = byte(rng.IntN(256))
		}
		for i := range progRegion {
			ref.xdata[i] = byte(rng.IntN(256))
		}
		syncState(cpu, ref)

		for step := range stepsPerProgram {
			// Stop before stepping if RET/RETI/JMP @A+DPTR landed on an instruction that writes
			// an unmodeled control SFR; never clamp PC or reset SFRs between steps.
			if writesUnmodeledSFR(rom, ref.pc) {
				break
			}

			prevPC := ref.pc
			prevIRQMask := ref.irqActiveMask
			prevRem := ref.serial0TXRemaining
			sbufWrote = false
			op := rom[prevPC]
			op1 := rom[prevPC+1]
			op2 := rom[prevPC+2]
			label := "prog=" + itoa(prog) + " step=" + itoa(step) + " pc=" + byteHex(byte(prevPC>>8)) + byteHex(byte(prevPC)) + " op=" + byteHex(op) + " " + byteHex(op1) + " " + byteHex(op2)
			ref.wroteX = false
			div0 := ref.step()
			cpu.Step()
			totalSteps++
			if bits.OnesCount8(ref.irqActiveMask) > bits.OnesCount8(prevIRQMask) {
				switch ref.pc {
				case VecExt0:
					irqByVec[0]++
				case VecTimer0:
					irqByVec[1]++
				case VecExt1:
					irqByVec[2]++
				case VecTimer1:
					irqByVec[3]++
				case VecSerial:
					irqByVec[4]++
				case VecTimer2:
					irqByVec[5]++
				}
				if prevIRQMask == irqPrioLow && ref.irqActiveMask == irqPrioLow|irqPrioHigh {
					totalPreemptions++
				}
			} else if bits.OnesCount8(ref.irqActiveMask) < bits.OnesCount8(prevIRQMask) {
				totalRETIUnwinds++
			}
			if !sbufWrote && prevRem > 0 && ref.serial0TXRemaining == 0 && (ref.sfr[SFR_SCON-0x80]&sconTI) != 0 {
				totalTIExpiries++
			}
			if div0 {
				assertRefEqual(t, label, cpu, ref, true)
				break
			}
			assertRefEqual(t, label, cpu, ref, false)
		}
		assertRefXDATAEqual(t, "prog="+itoa(prog), cpu, ref)
	}

	if totalSteps < numPrograms*stepsPerProgram/2 {
		t.Fatalf("too few executed steps: got=%d want>=%d", totalSteps, numPrograms*stepsPerProgram/2)
	}
	for i, n := range irqByVec {
		if n == 0 {
			t.Fatalf("degenerate coverage: vector index %d never fired (ex0=%d et0=%d ex1=%d et1=%d es0=%d et2=%d)",
				i, irqByVec[0], irqByVec[1], irqByVec[2], irqByVec[3], irqByVec[4], irqByVec[5])
		}
	}
	if totalPreemptions == 0 || totalRETIUnwinds == 0 || totalSBUFWrites == 0 || totalTIExpiries == 0 {
		t.Fatalf("degenerate coverage: preemptions=%d retiUnwinds=%d sbufWrites=%d tiExpiries=%d",
			totalPreemptions, totalRETIUnwinds, totalSBUFWrites, totalTIExpiries)
	}
}

func TestDifferentialSerial0TXAndTimerEdgeCases(t *testing.T) {
	const codeBase = 0x0040
	newPair := func(code []byte, sbufDur func(byte) uint64) (*CPU, *ref8051) {
		rom := new([65536]byte)
		copy(rom[codeBase:], code)
		for _, vec := range []uint16{VecExt0, VecTimer0, VecExt1, VecTimer1, VecSerial, VecTimer2} {
			rom[vec] = 0x32 // RETI
		}
		cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
		ref := newRef8051(rom)
		ref.pc = codeBase
		if sbufDur != nil {
			cpu.SetSFRHooks(SFR_SBUF, nil, func(c *CPU, addr, val byte) {
				c.StartSerial0TX(sbufDur(val))
			})
			ref.onSBUFWrite = func(r *ref8051, val byte) {
				r.startSerial0TX(sbufDur(val))
			}
		}
		return cpu, ref
	}
	runSteps := func(t *testing.T, name string, cpu *CPU, ref *ref8051, n int) {
		t.Helper()
		for step := range n {
			div0 := ref.step()
			cpu.Step()
			assertRefEqual(t, name+" step="+itoa(step), cpu, ref, div0)
		}
	}

	t.Run("sbuf_write_with_stopped_timer1_and_timer2", func(t *testing.T) {
		// MOV SBUF, #5; NOP; SETB TR1; NOP*8
		code := []byte{
			0x75, SFR_SBUF, 0x05,
			0x00,
			0xD2, 0x8E, // SETB TR1
		}
		cpu, ref := newPair(code, func(v byte) uint64 { return uint64(v) })
		ref.sfr[SFR_SCON-0x80] = 0x50 // Mode 1, T1 baud
		ref.sfr[SFR_TMOD-0x80] = 0x20 // T1 Mode 2, TR1=0
		syncState(cpu, ref)
		runSteps(t, "t1_stopped", cpu, ref, 2)
		if ref.serial0TXRemaining != 5 || (ref.sfr[SFR_SCON-0x80]&sconTI) != 0 {
			t.Fatalf("t1_stopped after MOV SBUF + NOP: rem=%d SCON=0x%02X, want rem=5 TI=0",
				ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80])
		}
		runSteps(t, "t1_started", cpu, ref, 4)
		if ref.serial0TXRemaining != 0 || (ref.sfr[SFR_SCON-0x80]&sconTI) == 0 {
			t.Fatalf("t1_stopped after SETB TR1 + 3 NOP: rem=%d SCON=0x%02X, want rem=0 TI=1",
				ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80])
		}

		// MOV SBUF, #5; NOP; SETB TR2; NOP*8
		code2 := []byte{
			0x75, SFR_SBUF, 0x05,
			0x00,
			0xD2, 0xCA, // SETB TR2
		}
		cpu2, ref2 := newPair(code2, func(v byte) uint64 { return uint64(v) })
		ref2.sfr[SFR_SCON-0x80] = 0x50  // Mode 1
		ref2.sfr[SFR_T2CON-0x80] = 0x30 // RCLK|TCLK, TR2=0
		syncState(cpu2, ref2)
		runSteps(t, "t2_stopped", cpu2, ref2, 2)
		if ref2.serial0TXRemaining != 5 || (ref2.sfr[SFR_SCON-0x80]&sconTI) != 0 {
			t.Fatalf("t2_stopped after MOV SBUF + NOP: rem=%d SCON=0x%02X, want rem=5 TI=0",
				ref2.serial0TXRemaining, ref2.sfr[SFR_SCON-0x80])
		}
		runSteps(t, "t2_started", cpu2, ref2, 4)
		if ref2.serial0TXRemaining != 0 || (ref2.sfr[SFR_SCON-0x80]&sconTI) == 0 {
			t.Fatalf("t2_stopped after SETB TR2 + 3 NOP: rem=%d SCON=0x%02X, want rem=0 TI=1",
				ref2.serial0TXRemaining, ref2.sfr[SFR_SCON-0x80])
		}
	})

	t.Run("sbuf_write_gate1_frozen_vs_running", func(t *testing.T) {
		for _, int1Low := range []bool{true, false} {
			code := []byte{0x75, SFR_SBUF, 0x04} // MOV SBUF, #4 followed by NOPs
			cpu, ref := newPair(code, func(v byte) uint64 { return uint64(v) })
			ref.sfr[SFR_SCON-0x80] = 0x50
			ref.sfr[SFR_TMOD-0x80] = 0xA0 // GATE1 | Mode 2
			ref.sfr[SFR_TCON-0x80] = 0x40 // TR1=1
			ref.int1Low = int1Low
			name := "gate1_high"
			if int1Low {
				name = "gate1_low"
			}
			syncState(cpu, ref)
			runSteps(t, name, cpu, ref, 10)
			if int1Low {
				if ref.serial0TXRemaining != 4 || (ref.sfr[SFR_SCON-0x80]&sconTI) != 0 {
					t.Fatalf("%s: rem=%d SCON=0x%02X, want rem=4 TI=0",
						name, ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80])
				}
			} else if ref.serial0TXRemaining != 0 || (ref.sfr[SFR_SCON-0x80]&sconTI) == 0 {
				t.Fatalf("%s: rem=%d SCON=0x%02X, want rem=0 TI=1",
					name, ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80])
			}
		}
	})

	t.Run("sbuf_write_while_et0_pending_decrements_in_vector_lcall", func(t *testing.T) {
		code := []byte{0x75, SFR_SBUF, 0x06} // MOV SBUF, #6 -> vector to VecTimer0 (4 cycles)
		cpu, ref := newPair(code, func(v byte) uint64 { return uint64(v) })
		ref.sfr[SFR_SCON-0x80] = 0x00 // Mode 0: always ticks
		ref.sfr[SFR_IE-0x80] = 0x82   // EA | ET0
		ref.sfr[SFR_TCON-0x80] = 0x20 // TF0 already pending
		syncState(cpu, ref)
		// Step 0: MOV SBUF, #6 (3 cycles, TX skipped) + vector LCALL (4 cycles, TX 6 -> 2).
		ref.step()
		cpu.Step()
		assertRefEqual(t, "sbuf_pending_et0 step=0", cpu, ref, false)
		if ref.pc != VecTimer0 || ref.serial0TXRemaining != 2 || (ref.sfr[SFR_SCON-0x80]&sconTI) != 0 {
			t.Fatalf("after MOV SBUF + vector LCALL: PC=0x%04X rem=%d SCON=0x%02X, want PC=0x%04X rem=2 SCON=0x00",
				ref.pc, ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80], VecTimer0)
		}
		// Step 1: RETI at VecTimer0 (4 cycles, TX 2 -> 0, sets TI).
		ref.step()
		cpu.Step()
		assertRefEqual(t, "sbuf_pending_et0 step=1", cpu, ref, false)
		if ref.serial0TXRemaining != 0 || (ref.sfr[SFR_SCON-0x80]&sconTI) == 0 {
			t.Fatalf("after RETI: rem=%d SCON=0x%02X, want rem=0 TI=1",
				ref.serial0TXRemaining, ref.sfr[SFR_SCON-0x80])
		}
	})

	t.Run("clr_tf0_and_clr_ti_vs_early_and_final_overflow", func(t *testing.T) {
		// CLR TF0 (2 cycles) with TF0 already set and overflow on cycle 1 vs cycle 2.
		for _, tl0 := range []byte{0xFF, 0xFE} {
			code := []byte{0xC2, 0x8D, 0x00, 0x00} // CLR TF0; NOP; NOP
			cpu, ref := newPair(code, nil)
			ref.sfr[SFR_CKCON-0x80] = ckconReset | ckconT0M
			ref.sfr[SFR_TMOD-0x80] = 0x01
			ref.sfr[SFR_TH0-0x80] = 0xFF
			ref.sfr[SFR_TL0-0x80] = tl0
			ref.sfr[SFR_TCON-0x80] = 0x30 // TR0 | TF0
			ref.sfr[SFR_IE-0x80] = 0x82   // EA | ET0
			name := "clr_tf0_tl0_" + byteHex(tl0)
			syncState(cpu, ref)
			runSteps(t, name, cpu, ref, 1)
			if tl0 == 0xFF {
				if ref.pc != VecTimer0 {
					t.Fatalf("%s step=0: PC=0x%04X, want VecTimer0 (0x%04X)", name, ref.pc, VecTimer0)
				}
				runSteps(t, name+"_unwind", cpu, ref, 3)
			} else {
				if ref.pc != codeBase+2 || (ref.sfr[SFR_TCON-0x80]&(1<<5)) == 0 {
					t.Fatalf("%s step=0: PC=0x%04X TCON=0x%02X, want PC=0x%04X TF0=1",
						name, ref.pc, ref.sfr[SFR_TCON-0x80], codeBase+2)
				}
				runSteps(t, name+"_next", cpu, ref, 1)
				if ref.pc != VecTimer0 {
					t.Fatalf("%s step=1: PC=0x%04X, want VecTimer0 (0x%04X)", name, ref.pc, VecTimer0)
				}
				runSteps(t, name+"_unwind", cpu, ref, 2)
			}
		}

		// CLR TI (2 cycles) with TI already set and TX expiry on cycle 1 vs cycle 2.
		for _, rem := range []uint64{1, 2} {
			code := []byte{0xC2, 0x99, 0x00, 0x00} // CLR TI; NOP; NOP
			cpu, ref := newPair(code, nil)
			ref.sfr[SFR_SCON-0x80] = sconTI
			ref.sfr[SFR_IE-0x80] = 0x90 // EA | ES0
			ref.serial0TXRemaining = rem
			name := "clr_ti_rem_" + itoa(int(rem))
			syncState(cpu, ref)
			runSteps(t, name, cpu, ref, 1)
			if rem == 1 {
				if ref.pc != VecSerial {
					t.Fatalf("%s step=0: PC=0x%04X, want VecSerial (0x%04X)", name, ref.pc, VecSerial)
				}
				runSteps(t, name+"_unwind", cpu, ref, 3)
			} else {
				if ref.pc != codeBase+2 || (ref.sfr[SFR_SCON-0x80]&sconTI) == 0 {
					t.Fatalf("%s step=0: PC=0x%04X SCON=0x%02X, want PC=0x%04X TI=1",
						name, ref.pc, ref.sfr[SFR_SCON-0x80], codeBase+2)
				}
				runSteps(t, name+"_next", cpu, ref, 1)
				if ref.pc != VecSerial {
					t.Fatalf("%s step=1: PC=0x%04X, want VecSerial (0x%04X)", name, ref.pc, VecSerial)
				}
				runSteps(t, name+"_unwind", cpu, ref, 2)
			}
		}
	})

	t.Run("two_level_priority_preemption_equal_wait_and_holdoff", func(t *testing.T) {
		rom := new([65536]byte)
		// Main: MOV IE, #0xBE (EA|ET2|ES0|ET1|EX1|ET0); NOP; NOP
		copy(rom[codeBase:], []byte{0x75, SFR_IE, 0xBE, 0x00, 0x00})
		// Low-prio ET0 ISR at 0x000B: LJMP 0x0080
		copy(rom[VecTimer0:], []byte{0x02, 0x00, 0x80})
		// At 0x0080: MOV IP, #0x18 (PT1|PS0 high); NOP; RETI
		copy(rom[0x0080:], []byte{0x75, SFR_IP, 0x18, 0x00, 0x32})
		// High-prio ET1 ISR at 0x001B: NOP; RETI
		copy(rom[VecTimer1:], []byte{0x00, 0x32})
		// High-prio ES0 ISR at 0x0023: CLR TI; RETI
		copy(rom[VecSerial:], []byte{0xC2, 0x99, 0x32})
		// Low-prio ET2 ISR at 0x002B: CLR TF2; RETI
		copy(rom[VecTimer2:], []byte{0xC2, 0xCF, 0x32})

		cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
		ref := newRef8051(rom)
		ref.pc = codeBase
		ref.sfr[SFR_TCON-0x80] = 0xA0 // TF1 | TF0
		ref.sfr[SFR_SCON-0x80] = sconTI
		ref.sfr[SFR_T2CON-0x80] = t2conTF2
		syncState(cpu, ref)
		want := []struct {
			pc        uint16
			irqActive byte
		}{
			{codeBase + 3, 0},                         // step 0: MOV IE hold-off
			{VecTimer0, irqPrioLow},                   // step 1: NOP -> ET0 Low wins natural order
			{0x0080, irqPrioLow},                      // step 2: LJMP -> equal-priority Low sources wait
			{0x0083, irqPrioLow},                      // step 3: MOV IP hold-off
			{VecTimer1, irqPrioLow | irqPrioHigh},     // step 4: NOP -> ET1 High preempts ET0 ahead of ES0
			{VecTimer1 + 1, irqPrioLow | irqPrioHigh}, // step 5: NOP -> equal-priority High ES0 waits
			{0x0084, irqPrioLow},                      // step 6: RETI -> unwinds High + RETI hold-off
			{codeBase + 4, 0},                         // step 7: RETI -> unwinds Low + RETI hold-off
			{VecSerial, irqPrioHigh},                  // step 8: NOP -> ES0 High beats ET2 Low
			{VecSerial + 2, irqPrioHigh},              // step 9: CLR TI
			{codeBase + 5, 0},                         // step 10: RETI -> unwinds High + RETI hold-off
			{VecTimer2, irqPrioLow},                   // step 11: NOP -> ET2 Low dispatches
			{VecTimer2 + 2, irqPrioLow},               // step 12: CLR TF2
			{codeBase + 6, 0},                         // step 13: RETI -> unwinds Low
			{codeBase + 7, 0},                         // step 14: NOP -> quiet, no spurious re-entry
		}
		for step, w := range want {
			div0 := ref.step()
			cpu.Step()
			assertRefEqual(t, "priority_holdoff step="+itoa(step), cpu, ref, div0)
			if ref.pc != w.pc || ref.irqActiveMask != w.irqActive {
				t.Fatalf("priority_holdoff step=%d: PC=0x%04X irqActive=0x%02X, want PC=0x%04X irqActive=0x%02X",
					step, ref.pc, ref.irqActiveMask, w.pc, w.irqActive)
			}
		}
		if (ref.sfr[SFR_TCON-0x80]&0xA0) != 0 || (ref.sfr[SFR_SCON-0x80]&sconTI) != 0 || (ref.sfr[SFR_T2CON-0x80]&t2conTF2) != 0 {
			t.Fatalf("priority_holdoff flags not cleared: TCON=0x%02X SCON=0x%02X T2CON=0x%02X",
				ref.sfr[SFR_TCON-0x80], ref.sfr[SFR_SCON-0x80], ref.sfr[SFR_T2CON-0x80])
		}
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
