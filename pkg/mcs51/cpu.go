package mcs51

import (
	"encoding/binary"
	"fmt"
	"hash"
	"math/bits"
	"strings"
)

// Standard 8051 & DW8051 SFR addresses.
const (
	SFR_P0      byte = 0x80 // On RTL837x: SFR_FLASH_EXEC
	SFR_SP      byte = 0x81
	SFR_DPL     byte = 0x82
	SFR_DPH     byte = 0x83
	SFR_DPL1    byte = 0x84
	SFR_DPH1    byte = 0x85
	SFR_DPS     byte = 0x86 // selects DPTR0 or DPTR1
	SFR_PCON    byte = 0x87
	SFR_TCON    byte = 0x88
	SFR_TMOD    byte = 0x89
	SFR_TL0     byte = 0x8A
	SFR_TL1     byte = 0x8B
	SFR_TH0     byte = 0x8C
	SFR_TH1     byte = 0x8D
	SFR_CKCON   byte = 0x8E
	SFR_SPC_FNC byte = 0x8F // Program-write strobe (WRS bit 0; bits 7:1 hardwired 0)
	SFR_P1      byte = 0x90
	SFR_EXIF    byte = 0x91
	SFR_MPAGE   byte = 0x92 // _XPAGE for MOVX @Ri
	SFR_PSBANK  byte = 0x96 // Code bank selector on RTL837x
	SFR_SCON    byte = 0x98
	SFR_SBUF    byte = 0x99
	SFR_P2      byte = 0xA0 // On RTL837x: SFR_EXEC_GO
	SFR_IE      byte = 0xA8
	SFR_P3      byte = 0xB0
	SFR_IP      byte = 0xB8
	SFR_SCON1   byte = 0xC0 // Serial Port 1 control
	SFR_SBUF1   byte = 0xC1 // Serial Port 1 buffer
	SFR_T2CON   byte = 0xC8
	SFR_RCAP2L  byte = 0xCA
	SFR_RCAP2H  byte = 0xCB
	SFR_TL2     byte = 0xCC
	SFR_TH2     byte = 0xCD
	SFR_PSW     byte = 0xD0
	SFR_EICON   byte = 0xD8 // Extended interrupt control (bit 6 hardwired 1, bits 2:0 = 0)
	SFR_ACC     byte = 0xE0
	SFR_EIE     byte = 0xE8
	SFR_B       byte = 0xF0
	SFR_EIP     byte = 0xF8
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
	VecReset   uint16 = 0x0000
	VecExt0    uint16 = 0x0003
	VecTimer0  uint16 = 0x000B
	VecExt1    uint16 = 0x0013
	VecTimer1  uint16 = 0x001B
	VecSerial  uint16 = 0x0023
	VecTimer2  uint16 = 0x002B
	VecPFI     uint16 = 0x0033
	VecSerial1 uint16 = 0x003B
	VecExt2    uint16 = 0x0043
	VecExt3    uint16 = 0x004B
	VecExt4    uint16 = 0x0053
	VecExt5    uint16 = 0x005B
	VecWDTI    uint16 = 0x0063
)

// DW8051 control bits and timing.
const (
	ckconStretch byte = 0x07   // CKCON MD2:0: cycles added to MOVX
	ckconT0M     byte = 1 << 3 // CKCON TxM: timer x counts clk/4 instead of clk/12
	ckconT1M     byte = 1 << 4
	ckconT2M     byte = 1 << 5
	ckconReset   byte = 0x01   // stretch 1, every timer on clk/12
	dpsSel       byte = 1 << 0 // DPS SEL: the only bit that exists
	pconIdle     byte = 1 << 0 // PCON.0: Idle Mode
	pconStop     byte = 1 << 1 // PCON.1: Stop Mode
	pconReset    byte = 0x30   // PCON bits 5:4 hardwired to 1 (Databook Table 2-6/2-7)
	exifReset    byte = 0x08   // EXIF bit 3 hardwired to 1, bits 2:0 hardwired 0
	ipReset      byte = 0x80   // IP bit 7 hardwired to 1
	eiconReset   byte = 0x40   // EICON bit 6 hardwired to 1, bits 2:0 hardwired 0
	eiconWDTI    byte = 1 << 3 // EICON.3: external watchdog interrupt flag
	eiconPFI     byte = 1 << 4 // EICON.4: power-fail interrupt flag
	eiconEPFI    byte = 1 << 5 // EICON.5: power-fail interrupt enable (ignores EA)
	eieReset     byte = 0xE0   // EIE bits 7:5 hardwired to 1
	eieEWDI      byte = 1 << 4 // EIE.4: watchdog interrupt enable
	eipReset     byte = 0xE0   // EIP bits 7:5 hardwired to 1
	eipPWDI      byte = 1 << 4 // EIP.4: watchdog interrupt priority
	sconRI       byte = 1 << 0 // SCON0/SCON1.0: receive interrupt flag
	sconTI       byte = 1 << 1 // SCON0/SCON1.1: transmit interrupt flag
	sconREN      byte = 1 << 4 // SCON0/SCON1.4: receive enable
	tmodCounter0 byte = 1 << 2 // TMOD C/T0 selects the external input
	tmodGate0    byte = 1 << 3 // TMOD GATE0 gates Timer 0 on int0_n high
	tmodCounter1 byte = 1 << 6 // TMOD C/T1 selects the external input
	tmodGate1    byte = 1 << 7 // TMOD GATE1 gates Timer 1 on int1_n high
	tconIT0      byte = 1 << 0 // TCON.0: int0_n edge-triggered (1) or level-triggered (0)
	tconIE0      byte = 1 << 1 // TCON.1: External Interrupt 0 flag
	tconIT1      byte = 1 << 2 // TCON.2: int1_n edge-triggered (1) or level-triggered (0)
	tconIE1      byte = 1 << 3 // TCON.3: External Interrupt 1 flag
	tconTR0      byte = 1 << 4 // TCON.4: Timer 0 run control
	tconTF0      byte = 1 << 5 // TCON.5: Timer 0 overflow flag
	tconTR1      byte = 1 << 6 // TCON.6: Timer 1 run control
	tconTF1      byte = 1 << 7 // TCON.7: Timer 1 overflow flag
	t2conCapture byte = 1 << 0 // T2CON CP/RL2: capture mode unless overridden by RCLK or TCLK
	t2conCounter byte = 1 << 1 // T2CON C/T2 selects the external input
	t2conTR2     byte = 1 << 2 // T2CON TR2: Timer 2 run control
	t2conEXEN2   byte = 1 << 3 // T2CON EXEN2: enable t2ex capture/reload and EXF2
	t2conTCLK    byte = 1 << 4 // T2CON TCLK: Timer 2 transmit clock enable
	t2conBaudGen byte = 0x30   // T2CON RCLK | TCLK: Timer 2 is a baud-rate generator
	t2conEXF2    byte = 1 << 6 // T2CON EXF2: Timer 2 external flag
	t2conTF2     byte = 1 << 7 // T2CON TF2: Timer 2 overflow flag

	irqPrioLow     byte = 1 << 0
	irqPrioHigh    byte = 1 << 1
	irqPrioHighest byte = 1 << 2

	postStepReset byte = 1 << 0 // deferred Reset() requested from inside Step()
	postStepEdge  byte = 1 << 1 // guest edge-map instrumentation active

	movxBaseCycles = 2 // MOVX takes these plus the CKCON stretch
	vectorCycles   = 4 // the LCALL the core inserts to reach an interrupt vector
	cyclesPerClk12 = 3 // instruction cycles (four clocks each) per clk/12 timer tick
	extInterrupts  = 4 // INT2..INT5
	exifFlagShift  = 4 // EXIF.4..7 hold their flags
	extVectorStep  = 8 // spacing of their vectors from VecExt2
)

// Interrupt pending bitmask positions matching DW8051 natural priority order.
const (
	irqBitPFI uint16 = 1 << iota
	irqBitExt0
	irqBitTimer0
	irqBitExt1
	irqBitTimer1
	irqBitSerial
	irqBitTimer2
	irqBitSerial1
	irqBitExt2
	irqBitExt3
	irqBitExt4
	irqBitExt5
	irqBitWDTI

	irqExt2Shift = 8
)

// SFRReadHook is invoked when the CPU reads an SFR in 0x80..0xFF.
type SFRReadHook func(cpu *CPU, addr byte) byte

// SFRWriteHook is invoked when the CPU writes an SFR in 0x80..0xFF.
type SFRWriteHook func(cpu *CPU, addr byte, val byte)

// XDATAReadHook optionally intercepts MOVX reads from 16-bit XDATA.
// Returning handled=false falls through to CPU.XDATA[addr].
type XDATAReadHook func(cpu *CPU, addr uint16) (val byte, handled bool)

// XDATAWriteHook optionally intercepts MOVX writes to 16-bit XDATA.
// Returning handled=true suppresses the write to CPU.XDATA[addr].
type XDATAWriteHook func(cpu *CPU, addr uint16, val byte) (handled bool)

// ResetHook is invoked at the end of CPU.Reset after standard SFRs are restored.
type ResetHook func(cpu *CPU)

// CodeBankReader translates a 16-bit PC into a code byte.
type CodeBankReader func(pc uint16) byte

// StepFault is a bitmask of silent architectural faults or suspicious events observed during a CPU step.
type StepFault uint16

const (
	FaultReservedOpcode  StepFault = 1 << iota // Reserved opcode 0xA5 executed
	FaultSPOverflow                            // PushByte wrapped SP from 0xFF to 0x00
	FaultSPUnderflow                           // PopByte wrapped SP from 0x00 to 0xFF
	FaultSPBankCollision                       // PushByte wrote into the active register bank (PSW.RS1:RS0)
	FaultStrayRETI                             // RETI (0x32) executed with no interrupt in service
	FaultUnmappedFetch                         // Instruction fetch from an unmapped or erased code region/bank
	FaultBankStackRange                        // Hardware bank-stack (SFR_BANK_RET 0xBB) push/pop out of XDATA SRAM bounds
)

// String returns a "|"-separated list of set fault names, or "none" when f is zero.
func (f StepFault) String() string {
	if f == 0 {
		return "none"
	}
	var names []string
	for _, entry := range [...]struct {
		bit  StepFault
		name string
	}{
		{FaultReservedOpcode, "reserved-opcode"},
		{FaultSPOverflow, "sp-overflow"},
		{FaultSPUnderflow, "sp-underflow"},
		{FaultSPBankCollision, "sp-bank-collision"},
		{FaultStrayRETI, "stray-reti"},
		{FaultUnmappedFetch, "unmapped-fetch"},
		{FaultBankStackRange, "bank-stack-range"},
	} {
		if f&entry.bit != 0 {
			names = append(names, entry.name)
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("0x%X", uint16(f))
	}
	return strings.Join(names, "|")
}

// StepResult reports per-step execution metadata, faults, and interrupt-entry state when step tracking is enabled.
type StepResult struct {
	Cycles    uint32
	PC        uint16
	Bank      byte
	Opcode    byte
	Executed  bool
	IRQTaken  bool
	IRQVector uint16
	Faults    StepFault
}

// StepNotify selects which StepResult events invoke the callback installed via SetStepHook.
type StepNotify uint8

const (
	StepNotifyFaults StepNotify = 1 << iota // Invoke hook when StepResult.Faults != 0
	StepNotifyIRQ                           // Invoke hook when StepResult.IRQTaken is true
	StepNotifyAll                           // Invoke hook after every step
)

// CPU models a Synopsys DesignWare DW8051 core with 256B IRAM, 64KB XDATA, and hookable SFRs/code banking.
type CPU struct {
	PC     uint16
	Cycles uint64

	IRAM  [256]byte
	SFR   [128]byte // Mapped at direct addresses 0x80..0xFF (index = addr - 0x80)
	XDATA [65536]byte

	ReadCode CodeBankReader

	// OnUnsupported is invoked when firmware writes to enable an unmodeled DW8051 core feature.
	OnUnsupported func(key, detail string)

	// CodeFetchValid optionally validates (pc, psbank) fetch provenance when step tracking is active.
	// Returning false sets FaultUnmappedFetch. When nil, pc >= 0x4000 && psbank == 0 faults.
	CodeFetchValid func(pc uint16, bank byte) bool

	sfrReadHooks    [128]SFRReadHook
	sfrWriteHooks   [128]SFRWriteHook
	xdataReadHooks  []XDATAReadHook
	xdataWriteHooks []XDATAWriteHook
	resetHooks      []ResetHook
	commonCode      *[0x4000]byte
	bankWindows     [256]*[0xC000]byte

	// Interrupt service priority tracking (bit 0 = low, bit 1 = high, bit 2 = highest/PFI)
	irqActiveMask      byte
	irqInhibit         bool   // one instruction runs after RETI or an IE/IP/EIE/EIP/EICON write before vectoring
	clk12              uint32 // phase of the clk/12 timer prescaler, in instruction cycles (0..2)
	serial0TXRemaining uint64 // instruction cycles remaining in Serial Port 0 TX shift register; 0 = idle
	serial0TXSkipStep  bool   // armed when StartSerial0TX runs inside Step(); consumed once by advanceTimers
	inStep             bool   // true while CPU.Step() is executing an opcode
	postStep           byte   // bitmask of postStepReset | postStepEdge checked once after each opcode

	// External pin state inputs (idle high when false for active-low int0_n/int1_n).
	int0Low bool
	int1Low bool
	pfiPin  bool
	halted  bool // latched by external CPU-halt control (e.g. RTL837x RegReset bit 4) until Reset()

	// Optional per-step observer state (excluded from WriteStateHash).
	stepHook      func(StepResult)
	stepNotify    StepNotify
	trackStep     bool
	lastStep      StepResult
	stepFaults    StepFault
	stepIRQTaken  bool
	stepIRQVector uint16

	// Optional guest edge-map instrumentation (excluded from WriteStateHash and Snapshot).
	edgeMap     []byte
	edgeMask    uint
	isrEdgeMap  []byte
	isrEdgeMask uint
	edgePrev    [4]uint32
}

// NewCPU creates and resets a DW8051 CPU instance.
func NewCPU(codeReader CodeBankReader) *CPU {
	c := &CPU{
		ReadCode: codeReader,
	}
	c.Reset()
	return c
}

// Reset initializes the CPU registers to hardware reset defaults without clearing IRAM
// or external pin levels (int0_n, int1_n, pfi). If called from inside Step(), the reset
// is deferred until the end of the current instruction.
func (c *CPU) Reset() {
	if c.inStep {
		c.postStep |= postStepReset
		return
	}
	c.resetNow()
}

func (c *CPU) resetNow() {
	c.PC = VecReset
	c.irqActiveMask, c.irqInhibit, c.clk12 = 0, false, 0
	c.serial0TXRemaining, c.serial0TXSkipStep = 0, false
	c.postStep &^= postStepReset
	c.halted = false
	c.ResetEdgeState()
	c.SFR = sfrSetMask
	c.SFR[SFR_SP-0x80] = 0x07
	c.SFR[SFR_P0-0x80] = 0xFF
	c.SFR[SFR_P1-0x80] = 0xFF
	c.SFR[SFR_P2-0x80] = 0xFF
	c.SFR[SFR_P3-0x80] = 0xFF
	c.SFR[SFR_PSBANK-0x80] = 0x01
	c.SFR[SFR_CKCON-0x80] = ckconReset
	// Reflect still-asserted external pin levels after resetting SFRs (IT0=IT1=0).
	if c.int0Low {
		c.SFR[SFR_TCON-0x80] |= tconIE0
	}
	if c.int1Low {
		c.SFR[SFR_TCON-0x80] |= tconIE1
	}
	if c.pfiPin {
		c.SFR[SFR_EICON-0x80] |= eiconPFI
	}
	for _, fn := range c.resetHooks {
		fn(c)
	}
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

// AddXDATAHooks appends optional read and write callbacks for 16-bit MOVX accesses.
// Hooks are consulted in registration order so later peripherals cannot overwrite earlier ones.
func (c *CPU) AddXDATAHooks(onRead XDATAReadHook, onWrite XDATAWriteHook) {
	if onRead != nil {
		c.xdataReadHooks = append(c.xdataReadHooks, onRead)
	}
	if onWrite != nil {
		c.xdataWriteHooks = append(c.xdataWriteHooks, onWrite)
	}
}

// AddResetHook appends a callback invoked at the end of Reset after standard SFRs are restored.
func (c *CPU) AddResetHook(fn ResetHook) {
	if fn != nil {
		c.resetHooks = append(c.resetHooks, fn)
	}
}

// SetCodeWindows installs optional direct memory windows for CommonCode (0x0000..0x3FFF)
// and contiguous 48 KB PSBANK windows (0x4000..0xFFFF) to bypass indirect ReadCode calls.
// Any nil entry falls back to ReadCode.
func (c *CPU) SetCodeWindows(common *[0x4000]byte, banks *[256]*[0xC000]byte) {
	c.commonCode = common
	if banks != nil {
		c.bankWindows = *banks
	} else {
		c.bankWindows = [256]*[0xC000]byte{}
	}
}

// RawSFR returns the raw backing byte for an SFR without invoking read hooks.
func (c *CPU) RawSFR(addr byte) byte {
	return c.SFR[addr-0x80]
}

// SetRawSFR sets the raw backing byte for an SFR without invoking write hooks.
func (c *CPU) SetRawSFR(addr, val byte) {
	c.SFR[addr-0x80] = val
}

// StartSerial0TX arms or cancels the Serial Port 0 transmit shift-register countdown in instruction cycles.
// When the countdown expires during timer advancement, SCON.1 (TI) is asserted.
func (c *CPU) StartSerial0TX(cycles uint64) {
	c.serial0TXRemaining = cycles
	c.serial0TXSkipStep = cycles > 0 && c.inStep
}

// INT0Low reports whether the external int0_n pin is currently asserted low.
func (c *CPU) INT0Low() bool { return c.int0Low }

// INT1Low reports whether the external int1_n pin is currently asserted low.
func (c *CPU) INT1Low() bool { return c.int1Low }

// EffectiveTCON returns TCON with level-sensitive IE0/IE1 derived from the external pin levels
// when outside Stop mode, without invoking SFR read hooks.
func (c *CPU) EffectiveTCON() byte { return c.effectiveTCON() }

// SetINT0Pin drives the external int0_n pin level (high == deasserted) used for Timer 0 GATE0
// and EX0 (TCON.1 / IE0). When the core is not in Stop mode, falling edges (high -> low) latch
// IE0 in edge-triggered mode (IT0 == 1), while level-sensitive mode (IT0 == 0) mirrors !high.
func (c *CPU) SetINT0Pin(high bool) {
	low := !high
	if c.int0Low == low {
		return
	}
	c.int0Low = low
	if c.inStopMode() {
		return
	}
	if (c.SFR[SFR_TCON-0x80] & tconIT0) != 0 {
		if low {
			c.SFR[SFR_TCON-0x80] |= tconIE0
		}
		return
	}
	if low {
		c.SFR[SFR_TCON-0x80] |= tconIE0
	} else {
		c.SFR[SFR_TCON-0x80] &^= tconIE0
	}
}

// SetINT1Pin drives the external int1_n pin level (high == deasserted) used for Timer 1 GATE1
// and EX1 (TCON.3 / IE1). When the core is not in Stop mode, falling edges (high -> low) latch
// IE1 in edge-triggered mode (IT1 == 1), while level-sensitive mode (IT1 == 0) mirrors !high.
func (c *CPU) SetINT1Pin(high bool) {
	low := !high
	if c.int1Low == low {
		return
	}
	c.int1Low = low
	if c.inStopMode() {
		return
	}
	if (c.SFR[SFR_TCON-0x80] & tconIT1) != 0 {
		if low {
			c.SFR[SFR_TCON-0x80] |= tconIE1
		}
		return
	}
	if low {
		c.SFR[SFR_TCON-0x80] |= tconIE1
	} else {
		c.SFR[SFR_TCON-0x80] &^= tconIE1
	}
}

func (c *CPU) applyLevelPins(tcon byte) byte {
	if c.inStopMode() {
		return tcon
	}
	if (tcon & tconIT0) == 0 {
		tcon &^= tconIE0
		if c.int0Low {
			tcon |= tconIE0
		}
	}
	if (tcon & tconIT1) == 0 {
		tcon &^= tconIE1
		if c.int1Low {
			tcon |= tconIE1
		}
	}
	return tcon
}

// effectiveTCON returns TCON with level-sensitive IE0/IE1 derived from the external pin levels
// when outside Stop mode.
func (c *CPU) effectiveTCON() byte {
	return c.applyLevelPins(c.SFR[SFR_TCON-0x80])
}

// Halt places the CPU core in an external halted state (identical to Stop mode without mutating PCON.1)
// until Reset() is called.
func (c *CPU) Halt() {
	c.halted = true
}

// Halted reports whether the CPU core is externally halted via Halt().
func (c *CPU) Halted() bool {
	return c.halted
}

// Stopped reports whether the CPU core is in DW8051 Stop Mode (PCON.1 == 1).
func (c *CPU) Stopped() bool {
	return (c.SFR[SFR_PCON-0x80] & pconStop) != 0
}

// IdleNoWake reports whether the CPU core is in Idle Mode (PCON.0 == 1) with no enabled
// interrupt source capable of waking it (accounting for current ISR priority nesting and EPFI).
// Returns false when externally halted or in Stop Mode.
func (c *CPU) IdleNoWake() bool {
	return !c.inStopMode() && (c.SFR[SFR_PCON-0x80]&pconIdle) != 0 && c.dispatchableIRQMask() == 0
}

// ReportFault records f in the current step's StepResult when step tracking is active.
func (c *CPU) ReportFault(f StepFault) {
	if c.trackStep {
		c.stepFaults |= f
	}
}

// SetStepHook registers an optional per-step observer filtered by notify.
// Passing fn == nil or notify == 0 disables step tracking with zero per-step overhead.
func (c *CPU) SetStepHook(notify StepNotify, fn func(StepResult)) {
	c.stepHook = fn
	c.stepNotify = notify
	c.trackStep = fn != nil && notify != 0
}

// StepWithResult executes one step with tracking enabled and returns its StepResult.
func (c *CPU) StepWithResult() StepResult {
	c.trackStep = true
	c.Step()
	res := c.lastStep
	c.trackStep = c.stepHook != nil && c.stepNotify != 0
	return res
}

func (c *CPU) checkCodeFetch(pc uint16, bank byte) {
	if c.CodeFetchValid != nil {
		if !c.CodeFetchValid(pc, bank) {
			c.stepFaults |= FaultUnmappedFetch
		}
		return
	}
	if pc >= 0x4000 && bank == 0 {
		c.stepFaults |= FaultUnmappedFetch
	}
}

func (c *CPU) finishStep(cycles uint32, pc uint16, bank, op byte, executed bool) {
	res := StepResult{
		Cycles:    cycles,
		PC:        pc,
		Bank:      bank,
		Opcode:    op,
		Executed:  executed,
		IRQTaken:  c.stepIRQTaken,
		IRQVector: c.stepIRQVector,
		Faults:    c.stepFaults,
	}
	c.lastStep = res
	if c.stepHook != nil {
		n := c.stepNotify
		if (n&StepNotifyAll) != 0 || ((n&StepNotifyFaults) != 0 && res.Faults != 0) || ((n&StepNotifyIRQ) != 0 && res.IRQTaken) {
			c.stepHook(res)
		}
	}
}

func (c *CPU) inStopMode() bool {
	return c.halted || (c.SFR[SFR_PCON-0x80]&pconStop) != 0
}

// SetPFI drives the active-high external power-fail interrupt input (EICON.4 PFI).
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) SetPFI(high bool) {
	c.pfiPin = high
	if high && !c.inStopMode() {
		c.SFR[SFR_EICON-0x80] |= eiconPFI
	}
}

// TriggerWDTI simulates a rising edge on the external DW8051 wdti pin, latching EICON.3 (WDTI).
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) TriggerWDTI() {
	if !c.inStopMode() {
		c.SFR[SFR_EICON-0x80] |= eiconWDTI
	}
}

// ReceiveSerial1 delivers a received byte into Serial Port 1 (SBUF1) and asserts SCON1.0 (RI_1)
// when REN_1 (SCON1.4) is set and RI_1 is clear.
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) ReceiveSerial1(b byte) bool {
	if c.inStopMode() {
		return false
	}
	scon1 := c.SFR[SFR_SCON1-0x80]
	if (scon1&sconREN) == 0 || (scon1&sconRI) != 0 {
		return false
	}
	c.SFR[SFR_SBUF1-0x80] = b
	c.SFR[SFR_SCON1-0x80] = scon1 | sconRI
	return true
}

// PulseT0 simulates a falling edge on the external t0 counter pin when C/T0 = 1.
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) PulseT0() {
	if c.inStopMode() {
		return
	}
	tcon := c.SFR[SFR_TCON-0x80]
	tmod := c.SFR[SFR_TMOD-0x80]
	if (tmod&tmodCounter0) == 0 || (tcon&(1<<4)) == 0 {
		return
	}
	if (tmod&tmodGate0) != 0 && c.int0Low {
		return
	}
	c.clockTimer0(1, 0, false)
}

// PulseT1 simulates a falling edge on the external t1 counter pin when C/T1 = 1.
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) PulseT1() {
	if c.inStopMode() {
		return
	}
	tcon := c.SFR[SFR_TCON-0x80]
	tmod := c.SFR[SFR_TMOD-0x80]
	mode0 := tmod & 0x03
	mode1 := (tmod >> 4) & 0x03
	if mode1 == 3 || (tmod&tmodCounter1) == 0 {
		return
	}
	if mode0 != 3 && ((tcon&(1<<6)) == 0 || ((tmod&tmodGate1) != 0 && c.int1Low)) {
		return
	}
	c.clockTimer1(1, 0, mode0 != 3, false)
}

// PulseT2 simulates a falling edge on the external t2 counter pin when C/T2 = 1.
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) PulseT2() {
	if c.inStopMode() {
		return
	}
	t2con := c.SFR[SFR_T2CON-0x80]
	if (t2con&t2conTR2) == 0 || (t2con&t2conCounter) == 0 {
		return
	}
	c.clockTimer2(1, 0, (t2con&t2conBaudGen) != 0, false)
}

// TriggerT2EX simulates a falling edge on the external t2ex pin when T2CON.3 (EXEN2) is set.
// Unwired on RTL837x/RTL8367 SoCs (no production callers; unit-test / fuzz-only injection point).
func (c *CPU) TriggerT2EX() {
	if c.inStopMode() {
		return
	}
	t2con := c.SFR[SFR_T2CON-0x80]
	if (t2con & t2conEXEN2) == 0 {
		return
	}
	c.SFR[SFR_T2CON-0x80] = t2con | t2conEXF2
	if (t2con & t2conBaudGen) != 0 {
		return
	}
	if (t2con & t2conCapture) != 0 {
		c.SFR[SFR_RCAP2L-0x80] = c.SFR[SFR_TL2-0x80]
		c.SFR[SFR_RCAP2H-0x80] = c.SFR[SFR_TH2-0x80]
	} else {
		c.SFR[SFR_TL2-0x80] = c.SFR[SFR_RCAP2L-0x80]
		c.SFR[SFR_TH2-0x80] = c.SFR[SFR_RCAP2H-0x80]
	}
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
	val := c.SFR[idx]
	if addr == SFR_TCON {
		val = c.effectiveTCON()
	}
	if h := c.sfrReadHooks[idx]; h != nil {
		val = h(c, addr)
	}
	return (val &^ sfrClearMask[idx]) | sfrSetMask[idx]
}

// WriteDirect writes to direct address 0x00..0xFF (IRAM for 0x00..0x7F, SFR for 0x80..0xFF).
func (c *CPU) WriteDirect(addr, val byte) {
	if addr < 0x80 {
		c.IRAM[addr] = val
		return
	}
	idx := addr - 0x80
	norm := (val &^ sfrClearMask[idx]) | sfrSetMask[idx]
	if addr == SFR_TCON {
		norm = c.applyLevelPins(norm)
	}
	if h := c.sfrWriteHooks[idx]; h != nil {
		h(c, addr, norm)
	} else {
		c.SFR[idx] = norm
	}
	if c.OnUnsupported != nil && addr == SFR_SPC_FNC && val&0x01 != 0 {
		c.OnUnsupported("spc-fnc", fmt.Sprintf("SPC_FNC=0x%02X", val))
	}
	switch addr {
	case SFR_PSW:
		c.updateParity()
	case SFR_SBUF1:
		c.SFR[SFR_SCON1-0x80] |= sconTI
		if c.OnUnsupported != nil {
			c.OnUnsupported("sbuf1", fmt.Sprintf("SBUF1=0x%02X", val))
		}
	case SFR_IE, SFR_IP, SFR_EIE, SFR_EIP, SFR_EICON:
		c.irqInhibit = true
	}
}

var (
	// sfrClearMask clears hardwired-0 bits on SFR reads and writes.
	sfrClearMask = [128]byte{
		SFR_DPS - 0x80:     ^dpsSel,
		SFR_SPC_FNC - 0x80: ^byte(0x01),
		SFR_EXIF - 0x80:    0x07,
		SFR_EICON - 0x80:   0x07,
	}
	// sfrSetMask holds both reset defaults and hardwired-1 bit masks for SFR reads, writes, and Reset().
	sfrSetMask = [128]byte{
		SFR_PCON - 0x80:  pconReset,
		SFR_EXIF - 0x80:  exifReset,
		SFR_IP - 0x80:    ipReset,
		SFR_EICON - 0x80: eiconReset,
		SFR_EIE - 0x80:   eieReset,
		SFR_EIP - 0x80:   eipReset,
	}
)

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
	for _, fn := range c.xdataReadHooks {
		if v, ok := fn(c, addr); ok {
			return v
		}
	}
	return c.XDATA[addr]
}

// WriteX writes to 16-bit XDATA memory.
func (c *CPU) WriteX(addr uint16, val byte) {
	for _, fn := range c.xdataWriteHooks {
		if fn(c, addr, val) {
			return
		}
	}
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

func (c *CPU) cplBit(bitAddr byte) {
	mask := byte(1 << (bitAddr & 7))
	if bitAddr < 0x80 {
		c.IRAM[0x20+(bitAddr>>3)] ^= mask
		return
	}
	sfrAddr := bitAddr & 0xF8
	val := c.ReadDirect(sfrAddr)
	c.WriteDirect(sfrAddr, val^mask)
}

func (c *CPU) jbcBit(bitAddr byte) bool {
	mask := byte(1 << (bitAddr & 7))
	if bitAddr < 0x80 {
		byteAddr := 0x20 + (bitAddr >> 3)
		if (c.IRAM[byteAddr] & mask) == 0 {
			return false
		}
		c.IRAM[byteAddr] &^= mask
		return true
	}
	sfrAddr := bitAddr & 0xF8
	val := c.ReadDirect(sfrAddr)
	if (val & mask) == 0 {
		return false
	}
	c.WriteDirect(sfrAddr, val&^mask)
	return true
}

// Convenience register accessors.
func (c *CPU) A() byte     { return c.SFR[SFR_ACC-0x80] }
func (c *CPU) SetA(v byte) { c.SFR[SFR_ACC-0x80] = v }

func (c *CPU) B() byte     { return c.SFR[SFR_B-0x80] }
func (c *CPU) SetB(v byte) { c.SFR[SFR_B-0x80] = v }

func (c *CPU) SP() byte     { return c.SFR[SFR_SP-0x80] }
func (c *CPU) SetSP(v byte) { c.SFR[SFR_SP-0x80] = v }

func (c *CPU) PSW() byte {
	c.updateParity()
	return c.SFR[SFR_PSW-0x80]
}

func (c *CPU) DPTR() uint16 {
	if c.SFR[SFR_DPS-0x80]&dpsSel != 0 {
		return uint16(c.SFR[SFR_DPL1-0x80]) | (uint16(c.SFR[SFR_DPH1-0x80]) << 8)
	}
	return uint16(c.SFR[SFR_DPL-0x80]) | (uint16(c.SFR[SFR_DPH-0x80]) << 8)
}

func (c *CPU) SetDPTR(v uint16) {
	if c.SFR[SFR_DPS-0x80]&dpsSel != 0 {
		c.SFR[SFR_DPL1-0x80] = byte(v)
		c.SFR[SFR_DPH1-0x80] = byte(v >> 8)
		return
	}
	c.SFR[SFR_DPL-0x80] = byte(v)
	c.SFR[SFR_DPH-0x80] = byte(v >> 8)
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

func (c *CPU) AC() bool { return (c.SFR[SFR_PSW-0x80] & PSW_AC) != 0 }

func (c *CPU) OV() bool { return (c.SFR[SFR_PSW-0x80] & PSW_OV) != 0 }

func (c *CPU) setPSWFlag(mask byte, v bool) {
	if v {
		c.SFR[SFR_PSW-0x80] |= mask
	} else {
		c.SFR[SFR_PSW-0x80] &^= mask
	}
}

func (c *CPU) PushByte(v byte) {
	old := c.SP()
	sp := old + 1
	if c.trackStep {
		if old == 0xFF {
			c.stepFaults |= FaultSPOverflow
		}
		if (sp & 0xF8) == c.regBankBase() {
			c.stepFaults |= FaultSPBankCollision
		}
	}
	c.SetSP(sp)
	c.IRAM[sp] = v
}

func (c *CPU) PopByte() byte {
	sp := c.SP()
	if c.trackStep && sp == 0x00 {
		c.stepFaults |= FaultSPUnderflow
	}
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

func (c *CPU) readCode(pc uint16) byte {
	if pc < 0x4000 {
		if c.commonCode != nil {
			return c.commonCode[pc]
		}
		return c.ReadCode(pc)
	}
	if w := c.bankWindows[c.SFR[SFR_PSBANK-0x80]]; w != nil {
		return w[pc-0x4000]
	}
	return c.ReadCode(pc)
}

func (c *CPU) fetch8() byte {
	b := c.readCode(c.PC)
	c.PC++
	return b
}

func (c *CPU) fetch16() uint16 {
	hi := uint16(c.fetch8())
	lo := uint16(c.fetch8())
	return (hi << 8) | lo
}

// StepTimersAndInterrupts advances Timer 0, Timer 1, and Timer 2 and dispatches any pending enabled interrupts.
// cycles is in instruction cycles of four clocks each.
func (c *CPU) StepTimersAndInterrupts(cycles uint32) {
	if c.inStopMode() || cycles == 0 {
		return
	}
	var enMask uint16
	if !c.irqInhibit {
		enMask = c.dispatchableIRQMask()
	}
	c.stepTimersAndInterrupts(cycles, c.pendingIRQMaskFor(enMask), enMask)
}

func (c *CPU) dispatchableIRQMask() uint16 {
	if (c.irqActiveMask & irqPrioHighest) != 0 {
		return 0
	}
	var mask uint16
	if (c.SFR[SFR_EICON-0x80] & eiconEPFI) != 0 {
		mask = irqBitPFI
	}
	if (c.SFR[SFR_IE-0x80]&0x80) != 0 && (c.irqActiveMask&irqPrioHigh) == 0 {
		ie := c.SFR[SFR_IE-0x80] & 0x7F
		eie := c.SFR[SFR_EIE-0x80] & 0x1F
		if c.irqActiveMask != 0 { // irqPrioLow active: only high-priority sources may preempt
			ie &= c.SFR[SFR_IP-0x80]
			eie &= c.SFR[SFR_EIP-0x80]
		}
		mask |= (uint16(ie) << 1) | (uint16(eie) << irqExt2Shift)
	}
	return mask
}

func (c *CPU) pendingIRQMaskFor(enMask uint16) uint16 {
	if enMask == 0 {
		return 0
	}
	var mask uint16
	if enMask&(irqBitExt0|irqBitTimer0|irqBitExt1|irqBitTimer1) != 0 {
		tcon := c.SFR[SFR_TCON-0x80]
		if enMask&(irqBitExt0|irqBitExt1) != 0 {
			tcon = c.applyLevelPins(tcon)
		}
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
	}
	if enMask&irqBitSerial != 0 && c.SFR[SFR_SCON-0x80]&(sconRI|sconTI) != 0 {
		mask |= irqBitSerial
	}
	if enMask&irqBitTimer2 != 0 && c.SFR[SFR_T2CON-0x80]&(t2conTF2|t2conEXF2) != 0 {
		mask |= irqBitTimer2
	}
	if enMask&irqBitSerial1 != 0 && c.SFR[SFR_SCON1-0x80]&(sconRI|sconTI) != 0 {
		mask |= irqBitSerial1
	}
	if enMask&(0x0F<<irqExt2Shift) != 0 {
		mask |= uint16(c.SFR[SFR_EXIF-0x80]>>exifFlagShift) << irqExt2Shift
	}
	if enMask&(irqBitPFI|irqBitWDTI) != 0 {
		eicon := c.SFR[SFR_EICON-0x80]
		if eicon&eiconPFI != 0 {
			mask |= irqBitPFI
		}
		if eicon&eiconWDTI != 0 {
			mask |= irqBitWDTI
		}
	}
	return mask & enMask
}

func (c *CPU) stepTimersAndInterrupts(cycles uint32, preFlags, enMask uint16) {
	if cycles == 0 {
		return
	}
	canDispatch := !c.irqInhibit && !c.inStopMode() && enMask != 0
	if !canDispatch {
		c.advanceTimers(cycles, false)
		if c.pfiPin {
			c.SFR[SFR_EICON-0x80] |= eiconPFI
		}
		return
	}
	if preFlags != 0 {
		preFlags = c.pendingIRQMaskFor(preFlags)
	}
	trackEarly := cycles > 1 && (enMask&(irqBitTimer0|irqBitTimer1|irqBitSerial|irqBitTimer2)) != 0
	earlyFlags := c.advanceTimers(cycles, trackEarly) & enMask
	if c.pfiPin {
		c.SFR[SFR_EICON-0x80] |= eiconPFI
	}
	candidates := preFlags | earlyFlags
	if candidates != 0 {
		c.checkInterruptsMask(candidates)
	}
}

func (c *CPU) advanceTimers(cycles uint32, trackEarly bool) uint16 {
	var ovf uint16
	tcon := c.SFR[SFR_TCON-0x80]
	tmod := c.SFR[SFR_TMOD-0x80]
	ckcon := c.SFR[SFR_CKCON-0x80]

	// A timer counts clk/12 (one tick per three cycles) unless its CKCON TxM bit selects clk/4.
	s := c.clk12 + cycles
	var div12 uint32
	if s < cyclesPerClk12 {
		c.clk12 = s
	} else if s < 2*cyclesPerClk12 {
		div12 = 1
		c.clk12 = s - cyclesPerClk12
	} else {
		div12 = s / cyclesPerClk12
		c.clk12 = s - div12*cyclesPerClk12
	}
	earlyDiv12 := div12
	if trackEarly && div12 > 0 && c.clk12 == 0 {
		earlyDiv12 = div12 - 1
	}

	ticks0, earlyTicks0 := div12, earlyDiv12
	if ckcon&ckconT0M != 0 {
		ticks0, earlyTicks0 = cycles, cycles-1
	}

	// Timer 0 (TR0 = TCON.4, gated by int0_n when GATE0 = TMOD.3 is set).
	mode0 := tmod & 0x03
	if ticks0 > 0 {
		if tcon&(1<<4) != 0 && tmod&tmodCounter0 == 0 && (tmod&tmodGate0 == 0 || !c.int0Low) {
			ovf |= c.clockTimer0(ticks0, earlyTicks0, trackEarly)
		}
		if mode0 == 3 && (tcon&(1<<6)) != 0 {
			// In Timer 0 Mode 3, TH0 always uses the internal clock when TR1 (TCON.6) is set.
			oldTH0 := uint32(c.SFR[SFR_TH0-0x80])
			th0 := oldTH0 + ticks0
			if th0 >= 0x100 {
				c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
				if trackEarly && oldTH0+earlyTicks0 >= 0x100 {
					ovf |= irqBitTimer1
				}
			}
			c.SFR[SFR_TH0-0x80] = byte(th0)
		}
	}

	// Timer 1: when Timer 0 is in Mode 3, TH0 borrows TR1 and TF1 while Timer 1 runs freely
	// in its own TMOD[5:4] mode (halted only when mode1 == 3 or C/T1 == 1) without setting TF1.
	mode1 := (tmod >> 4) & 0x03
	t1Runs := mode1 != 3 && tmod&tmodCounter1 == 0 && (mode0 == 3 || (tcon&(1<<6) != 0 && (tmod&tmodGate1 == 0 || !c.int1Low)))
	if t1Runs {
		ticks1, earlyTicks1 := div12, earlyDiv12
		if ckcon&ckconT1M != 0 {
			ticks1, earlyTicks1 = cycles, cycles-1
		}
		if ticks1 > 0 {
			ovf |= c.clockTimer1(ticks1, earlyTicks1, mode0 != 3, trackEarly)
		}
	}

	// Timer 2 (TR2 = T2CON.2): free-running capture, auto-reload, or baud-rate generation.
	t2con := c.SFR[SFR_T2CON-0x80]
	t2Runs := t2con&t2conTR2 != 0 && t2con&t2conCounter == 0
	if t2Runs {
		baudGen := (t2con & t2conBaudGen) != 0 // counts clk/2, two ticks per cycle, and never sets TF2
		ticks2, earlyTicks2 := div12, earlyDiv12
		if baudGen {
			ticks2 = 2 * cycles
		} else if ckcon&ckconT2M != 0 {
			ticks2, earlyTicks2 = cycles, cycles-1
		}
		if ticks2 > 0 {
			ovf |= c.clockTimer2(ticks2, earlyTicks2, baudGen, trackEarly)
		}
	}
	if c.serial0TXRemaining > 0 {
		if c.serial0TXSkipStep {
			c.serial0TXSkipStep = false
		} else {
			txClockRuns := true
			sconMode := c.SFR[SFR_SCON-0x80] >> 6
			if sconMode == 1 || sconMode == 3 {
				if t2con&t2conTCLK != 0 { // TCLK = 1: Timer 2 baud generator
					txClockRuns = t2Runs
				} else { // TCLK = 0: Timer 1 baud generator
					txClockRuns = t1Runs
				}
			}
			if txClockRuns {
				if uint64(cycles) >= c.serial0TXRemaining {
					if trackEarly && uint64(cycles-1) >= c.serial0TXRemaining {
						ovf |= irqBitSerial
					}
					c.serial0TXRemaining = 0
					c.SFR[SFR_SCON-0x80] |= sconTI
				} else {
					c.serial0TXRemaining -= uint64(cycles)
				}
			}
		}
	}
	return ovf
}

func (c *CPU) clockTimer0(ticks, earlyTicks uint32, trackEarly bool) uint16 {
	if ticks == 0 {
		return 0
	}
	var ovf uint16
	switch c.SFR[SFR_TMOD-0x80] & 0x03 {
	case 0: // 13-bit timer (TL0[4:0] + TH0[7:0])
		tl0 := uint32(c.SFR[SFR_TL0-0x80] & 0x1F)
		th0 := uint32(c.SFR[SFR_TH0-0x80])
		val := (th0 << 5) | tl0
		if val+ticks >= 0x2000 {
			c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			if trackEarly && val+earlyTicks >= 0x2000 {
				ovf |= irqBitTimer0
			}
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
			if trackEarly && val+earlyTicks >= 0x10000 {
				ovf |= irqBitTimer0
			}
		}
		val = (val + ticks) & 0xFFFF
		c.SFR[SFR_TL0-0x80] = byte(val)
		c.SFR[SFR_TH0-0x80] = byte(val >> 8)
	case 2: // 8-bit auto-reload
		oldTL0 := uint32(c.SFR[SFR_TL0-0x80])
		tl0 := oldTL0 + ticks
		if tl0 >= 0x100 {
			c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			if trackEarly && oldTL0+earlyTicks >= 0x100 {
				ovf |= irqBitTimer0
			}
			th0 := uint32(c.SFR[SFR_TH0-0x80])
			tl0 = th0 + (tl0-0x100)%(0x100-th0) // every overflow in the step reloads, not only the first
		}
		c.SFR[SFR_TL0-0x80] = byte(tl0)
	case 3: // Split timer mode: TL0 is an 8-bit timer controlled by TR0 -> TF0
		oldTL0 := uint32(c.SFR[SFR_TL0-0x80])
		tl0 := oldTL0 + ticks
		if tl0 >= 0x100 {
			c.SFR[SFR_TCON-0x80] |= (1 << 5) // TF0
			if trackEarly && oldTL0+earlyTicks >= 0x100 {
				ovf |= irqBitTimer0
			}
		}
		c.SFR[SFR_TL0-0x80] = byte(tl0)
	}
	return ovf
}

func (c *CPU) clockTimer1(ticks, earlyTicks uint32, setsTF1, trackEarly bool) uint16 {
	if ticks == 0 {
		return 0
	}
	var ovf uint16
	switch (c.SFR[SFR_TMOD-0x80] >> 4) & 0x03 {
	case 0: // 13-bit timer (TL1[4:0] + TH1[7:0])
		tl1 := uint32(c.SFR[SFR_TL1-0x80] & 0x1F)
		th1 := uint32(c.SFR[SFR_TH1-0x80])
		val := (th1 << 5) | tl1
		if val+ticks >= 0x2000 && setsTF1 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
			if trackEarly && val+earlyTicks >= 0x2000 {
				ovf |= irqBitTimer1
			}
		}
		val = (val + ticks) & 0x1FFF
		c.SFR[SFR_TL1-0x80] = (c.SFR[SFR_TL1-0x80] & 0xE0) | byte(val&0x1F)
		c.SFR[SFR_TH1-0x80] = byte(val >> 5)
	case 1: // 16-bit timer
		tl1 := uint32(c.SFR[SFR_TL1-0x80])
		th1 := uint32(c.SFR[SFR_TH1-0x80])
		val := (th1 << 8) | tl1
		if val+ticks >= 0x10000 && setsTF1 {
			c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
			if trackEarly && val+earlyTicks >= 0x10000 {
				ovf |= irqBitTimer1
			}
		}
		val = (val + ticks) & 0xFFFF
		c.SFR[SFR_TL1-0x80] = byte(val)
		c.SFR[SFR_TH1-0x80] = byte(val >> 8)
	case 2: // 8-bit auto-reload
		oldTL1 := uint32(c.SFR[SFR_TL1-0x80])
		tl1 := oldTL1 + ticks
		if tl1 >= 0x100 {
			if setsTF1 {
				c.SFR[SFR_TCON-0x80] |= (1 << 7) // TF1
				if trackEarly && oldTL1+earlyTicks >= 0x100 {
					ovf |= irqBitTimer1
				}
			}
			th1 := uint32(c.SFR[SFR_TH1-0x80])
			tl1 = th1 + (tl1-0x100)%(0x100-th1)
		}
		c.SFR[SFR_TL1-0x80] = byte(tl1)
	}
	return ovf
}

func (c *CPU) clockTimer2(ticks, earlyTicks uint32, baudGen, trackEarly bool) uint16 {
	if ticks == 0 {
		return 0
	}
	val := (uint32(c.SFR[SFR_TH2-0x80]) << 8) | uint32(c.SFR[SFR_TL2-0x80])
	if val+ticks < 0x10000 {
		val += ticks
		c.SFR[SFR_TL2-0x80] = byte(val)
		c.SFR[SFR_TH2-0x80] = byte(val >> 8)
		return 0
	}
	var ovf uint16
	if !baudGen && trackEarly && val+earlyTicks >= 0x10000 {
		ovf |= irqBitTimer2
	}
	t2con := c.SFR[SFR_T2CON-0x80]
	// In capture mode RCAP2 is a latch; overflow wraps to zero.
	// Baud generation forces auto-reload regardless of CP/RL2.
	var reload uint32
	if baudGen || t2con&t2conCapture == 0 {
		reload = (uint32(c.SFR[SFR_RCAP2H-0x80]) << 8) | uint32(c.SFR[SFR_RCAP2L-0x80])
	}
	remaining := ticks
	for remaining > 0 {
		room := 0x10000 - val
		if remaining < room {
			val += remaining
			remaining = 0
		} else {
			if !baudGen {
				c.SFR[SFR_T2CON-0x80] |= t2conTF2
			}
			remaining -= room
			val = reload
		}
	}
	c.SFR[SFR_TL2-0x80] = byte(val)
	c.SFR[SFR_TH2-0x80] = byte(val >> 8)
	return ovf
}

func (c *CPU) checkInterruptsMask(detected uint16) {
	if detected == 0 {
		return
	}
	// Highest priority: PFI cannot be preempted by any interrupt and ignores EA.
	if (c.irqActiveMask & irqPrioHighest) != 0 {
		return
	}
	eicon := c.SFR[SFR_EICON-0x80]
	if (eicon&eiconEPFI) != 0 && (detected&irqBitPFI) != 0 && (eicon&eiconPFI) != 0 {
		c.dispatchISR(VecPFI, irqPrioHighest)
		return
	}
	ie := c.SFR[SFR_IE-0x80]
	if (ie & 0x80) == 0 { // EA == 0
		return
	}
	// If a high-priority ISR is already active, nothing except PFI can preempt it.
	if (c.irqActiveMask & irqPrioHigh) != 0 {
		return
	}

	ip := c.SFR[SFR_IP-0x80]

	// First pass: check high-priority interrupt sources (IP/EIP bit == 1).
	// High-priority interrupts can preempt an active low-priority ISR (irqActiveMask == irqPrioLow).
	if c.tryDispatchPriorityLevel(ie, ip, detected, true) {
		return
	}

	// Second pass: if no ISR is currently active (irqActiveMask == 0), check low-priority sources (IP/EIP bit == 0).
	if c.irqActiveMask == 0 {
		c.tryDispatchPriorityLevel(ie, ^ip, detected, false)
	}
}

func (c *CPU) tryDispatchPriorityLevel(ie, prioMask byte, detected uint16, highPrio bool) bool {
	prioBit := irqPrioLow
	if highPrio {
		prioBit = irqPrioHigh
	}
	mask := ie & prioMask
	tcon := c.effectiveTCON()
	scon := c.SFR[SFR_SCON-0x80]
	t2con := c.SFR[SFR_T2CON-0x80]

	// Check interrupt sources in natural priority order:
	// 1: EX0 (IE.0, TCON.1 IE0)
	if (mask&(1<<0)) != 0 && (detected&irqBitExt0) != 0 && (tcon&tconIE0) != 0 {
		// Auto-clear only in edge-sensitive mode (IT0=1); level mode tracks int0_n.
		if (tcon & tconIT0) != 0 {
			c.SFR[SFR_TCON-0x80] &^= tconIE0
		}
		c.dispatchISR(VecExt0, prioBit)
		return true
	}
	// 2: ET0 (IE.1, TCON.5 TF0)
	if (mask&(1<<1)) != 0 && (detected&irqBitTimer0) != 0 && (tcon&tconTF0) != 0 {
		c.SFR[SFR_TCON-0x80] &^= tconTF0
		c.dispatchISR(VecTimer0, prioBit)
		return true
	}
	// 3: EX1 (IE.2, TCON.3 IE1)
	if (mask&(1<<2)) != 0 && (detected&irqBitExt1) != 0 && (tcon&tconIE1) != 0 {
		// Auto-clear only in edge-sensitive mode (IT1=1); level mode tracks int1_n.
		if (tcon & tconIT1) != 0 {
			c.SFR[SFR_TCON-0x80] &^= tconIE1
		}
		c.dispatchISR(VecExt1, prioBit)
		return true
	}
	// 4: ET1 (IE.3, TCON.7 TF1)
	if (mask&(1<<3)) != 0 && (detected&irqBitTimer1) != 0 && (tcon&tconTF1) != 0 {
		c.SFR[SFR_TCON-0x80] &^= tconTF1
		c.dispatchISR(VecTimer1, prioBit)
		return true
	}
	// 5: ES0 (IE.4, SCON.0 RI or SCON.1 TI); software clears RI/TI.
	if (mask&(1<<4)) != 0 && (detected&irqBitSerial) != 0 && (scon&(sconRI|sconTI)) != 0 {
		c.dispatchISR(VecSerial, prioBit)
		return true
	}
	// 6: ET2 (IE.5, T2CON.7 TF2 or T2CON.6 EXF2)
	if (mask&(1<<5)) != 0 && (detected&irqBitTimer2) != 0 && (t2con&(t2conTF2|t2conEXF2)) != 0 {
		c.dispatchISR(VecTimer2, prioBit)
		return true
	}
	// 7: ES1 (IE.6, SCON1.0 RI_1 or SCON1.1 TI_1); software clears SCON1 flags.
	if (mask&(1<<6)) != 0 && (detected&irqBitSerial1) != 0 && (c.SFR[SFR_SCON1-0x80]&(sconRI|sconTI)) != 0 {
		c.dispatchISR(VecSerial1, prioBit)
		return true
	}
	// 8..11: INT2..INT5 (EIE.0..3, EXIF.4..7, priority EIP.0..3); software clears the EXIF flags.
	eip := c.SFR[SFR_EIP-0x80]
	if !highPrio {
		eip = ^eip
	}
	ext := c.SFR[SFR_EIE-0x80] & eip & (c.SFR[SFR_EXIF-0x80] >> exifFlagShift) & byte(detected>>irqExt2Shift)
	if ext != 0 {
		for n := range uint16(extInterrupts) {
			if (ext>>n)&1 != 0 {
				c.dispatchISR(VecExt2+extVectorStep*n, prioBit)
				return true
			}
		}
	}
	// 12: WDTI (EIE.4, EICON.3 WDTI, priority EIP.4); software clears EICON.3.
	if (c.SFR[SFR_EIE-0x80]&eip&eieEWDI) != 0 && (detected&irqBitWDTI) != 0 && (c.SFR[SFR_EICON-0x80]&eiconWDTI) != 0 {
		c.dispatchISR(VecWDTI, prioBit)
		return true
	}
	return false
}

func (c *CPU) dispatchISR(vec uint16, prioBit byte) {
	c.SFR[SFR_PCON-0x80] &^= pconIdle // Any enabled interrupt wakes the CPU from Idle Mode (PCON.0).
	c.irqActiveMask |= prioBit
	if len(c.isrEdgeMap) != 0 {
		c.recordISREntry(vec)
	}
	if c.trackStep {
		c.stepIRQTaken = true
		c.stepIRQVector = vec
	}
	c.PushPC()
	c.PC = vec
	c.Cycles += vectorCycles
	c.advanceTimers(vectorCycles, false)
}

// WriteStateHash writes the deterministic serialized CPU state to h, normalizing the
// potentially stale PSW parity bit on a local copy without mutating c.SFR.
func (c *CPU) WriteStateHash(h hash.Hash) {
	var buf [8]byte
	binary.LittleEndian.PutUint16(buf[:2], c.PC)
	_, _ = h.Write(buf[:2])
	binary.LittleEndian.PutUint64(buf[:], c.Cycles)
	_, _ = h.Write(buf[:])
	_, _ = h.Write(c.IRAM[:])

	sfr := c.SFR
	if bits.OnesCount8(sfr[SFR_ACC-0x80])&1 == 1 {
		sfr[SFR_PSW-0x80] |= PSW_P
	} else {
		sfr[SFR_PSW-0x80] &^= PSW_P
	}
	sfr[SFR_TCON-0x80] = c.effectiveTCON()
	_, _ = h.Write(sfr[:])
	_, _ = h.Write(c.XDATA[:])

	buf[0] = c.irqActiveMask
	buf[1] = boolByte(c.irqInhibit)
	buf[2] = boolByte(c.serial0TXSkipStep)
	buf[3] = boolByte(c.int0Low)
	buf[4] = boolByte(c.int1Low)
	buf[5] = boolByte(c.pfiPin)
	buf[6] = boolByte(c.halted)
	_, _ = h.Write(buf[:7])
	binary.LittleEndian.PutUint32(buf[:4], c.clk12)
	_, _ = h.Write(buf[:4])
	binary.LittleEndian.PutUint64(buf[:], c.serial0TXRemaining)
	_, _ = h.Write(buf[:])
}

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}
