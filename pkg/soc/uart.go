package soc

import (
	"encoding/binary"
	"hash"
	"io"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

const (
	sconRI    = 0x01 // SCON.0: Receive Interrupt flag
	sconTI    = 0x02 // SCON.1: Transmit Interrupt flag
	sconREN   = 0x10 // SCON.4: Receive Enable
	t2conTCLK = 0x10 // T2CON.4: Serial 0 TX Timer 2 baud clock select
	t2conRCLK = 0x20 // T2CON.5: Serial 0 RX Timer 2 baud clock select
)

// UARTConsole emulates DW8051 Serial Port 0 (SCON 0x98 / SBUF 0x99) with REN-gated lossless host RX queueing,
// baud-paced inter-byte cooldown after CLR RI, and cycle-timed TX shift-register completion.
type UARTConsole struct {
	Out          io.Writer
	mu           sync.Mutex
	rxBuf        []byte
	rxReadyCycle uint64
	rxActive     atomic.Bool
}

// NewUARTConsole creates a UARTConsole writing transmitted bytes to out.
func NewUARTConsole(out io.Writer) *UARTConsole {
	return &UARTConsole{
		Out: out,
	}
}

// AttachCPU installs SFR_SCON and SFR_SBUF hooks onto cpu while leaving SCON at its 0x00 hardware reset value.
func (u *UARTConsole) AttachCPU(cpu *mcs51.CPU) {
	if cpu == nil {
		return
	}

	cpu.SetSFRHooks(mcs51.SFR_SCON, nil, func(c *mcs51.CPU, addr, val byte) {
		old := c.RawSFR(mcs51.SFR_SCON)
		// Store val before computing the RX frame duration so simultaneous mode changes take effect.
		c.SetRawSFR(mcs51.SFR_SCON, val)
		// If RI (bit 0) was cleared by CLR RI (c2 98), pace the next RX byte by one baud-derived frame
		// so that echo putchar's XON/XOFF check (JNB RI, ...) does not consume the next input character.
		if (old&sconRI) != 0 && (val&sconRI) == 0 {
			var ready uint64
			if cycles, ok := serial0FrameCycles(c, t2conRCLK); ok {
				ready = c.Cycles + cycles
			}
			u.mu.Lock()
			u.rxReadyCycle = ready
			u.mu.Unlock()
		}
	})

	cpu.SetSFRHooks(mcs51.SFR_SBUF, nil, func(c *mcs51.CPU, addr, val byte) {
		// Preserve the RX holding register in SFR_SBUF; only the host writer observes transmitted bytes.
		if u.Out != nil {
			_, _ = u.Out.Write([]byte{val})
		}
		if cycles, ok := serial0FrameCycles(c, t2conTCLK); ok {
			c.StartSerial0TX(cycles)
		} else {
			c.StartSerial0TX(0)
			c.SetRawSFR(mcs51.SFR_SCON, c.RawSFR(mcs51.SFR_SCON)|sconTI)
		}
	})
}

// serial0FrameCycles computes the Serial Port 0 frame duration in 4-clock DW8051 instruction cycles
// from the current SCON, PCON, T2CON/RCAP2, TMOD/TCON/TH1, and CKCON configuration, selecting Timer 2
// vs. Timer 1 using t2ClkMask (t2conTCLK for TX, t2conRCLK for RX).
func serial0FrameCycles(c *mcs51.CPU, t2ClkMask byte) (uint64, bool) {
	scon := c.RawSFR(mcs51.SFR_SCON)
	mode := scon >> 6
	switch mode {
	case 0: // Synchronous 8-bit: clk/4 (SM2=1) or clk/12 (SM2=0).
		if scon&0x20 != 0 {
			return 8, true
		}
		return 24, true
	case 2: // 11-bit async: clk/32 (SMOD0=1) or clk/64 (SMOD0=0).
		// Note: Databook states TI is set "when the stop bit is placed on txd" (p. 3-30),
		// which could imply 10 bit periods (80/160 cycles) or 11 bit periods (88/176 cycles).
		// Modeled as full 11-bit frame pending silicon measurement.
		if c.RawSFR(mcs51.SFR_PCON)&0x80 != 0 {
			return 88, true
		}
		return 176, true
	}

	// Modes 1 (10-bit) and 3 (11-bit) clocked by Timer 2 (TCLK=1) or Timer 1 (TCLK=0).
	// Mode 1 sets TI 2 clk cycles after stop bit transmission completes (10 bit periods, databook p. 3-27).
	// In the 4-clock machine cycle timebase, +2 clk is 0.5 instruction cycles and quantizes to +0 cycles.
	// Mode 3 inherits Mode 2 databook wording and is modeled as full 11-bit frame pending silicon measurement.
	frameBits := uint64(10)
	if mode == 3 {
		frameBits = 11
	}

	t2con := c.RawSFR(mcs51.SFR_T2CON)
	if t2con&t2ClkMask != 0 { // Timer 2 baud generator (clk/2 / 16 = 8 cycles/overflow).
		if t2con&0x02 != 0 { // C/T2 = 1: external counter pin t2
			return 0, false
		}
		rcap2 := (uint64(c.RawSFR(mcs51.SFR_RCAP2H)) << 8) | uint64(c.RawSFR(mcs51.SFR_RCAP2L))
		return frameBits * 8 * (0x10000 - rcap2), true
	}

	tmod := c.RawSFR(mcs51.SFR_TMOD)
	mode1 := (tmod >> 4) & 0x03
	if mode1 == 3 || tmod&0x40 != 0 { // Timer 1 halted (mode 3) or external counter (C/T1=1)
		return 0, false
	}

	var ticksPerOvf uint64
	switch mode1 {
	case 0:
		ticksPerOvf = 0x2000
	case 1:
		ticksPerOvf = 0x10000
	case 2:
		ticksPerOvf = 0x100 - uint64(c.RawSFR(mcs51.SFR_TH1))
	}

	cyclesPerTick := uint64(3)
	if c.RawSFR(mcs51.SFR_CKCON)&0x10 != 0 { // T1M = 1 -> clk/4
		cyclesPerTick = 1
	}

	ovfPerBit := uint64(32)
	if c.RawSFR(mcs51.SFR_PCON)&0x80 != 0 { // SMOD0 = 1 -> /16
		ovfPerBit = 16
	}

	return frameBits * ovfPerBit * cyclesPerTick * ticksPerOvf, true
}

// Send queues input bytes for the DW8051 UART receiver (SBUF / RI).
func (u *UARTConsole) Send(data []byte) {
	if len(data) == 0 {
		return
	}
	u.mu.Lock()
	u.rxBuf = append(u.rxBuf, data...)
	u.rxActive.Store(true)
	u.mu.Unlock()
}

// PumpRX delivers at most one queued RX byte into SBUF and sets RI once REN == 1, RI == 0,
// and any baud-derived inter-byte cooldown has elapsed.
func (u *UARTConsole) PumpRX(cpu *mcs51.CPU) {
	if !u.rxActive.Load() || cpu == nil || (cpu.RawSFR(mcs51.SFR_SCON)&(sconREN|sconRI)) != sconREN {
		return // No queued RX, receive disabled (REN == 0), or previous byte still waiting in SBUF (RI == 1)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if cpu.Cycles < u.rxReadyCycle {
		return
	}
	u.rxReadyCycle = 0
	if len(u.rxBuf) > 0 {
		b := u.rxBuf[0]
		u.rxBuf = u.rxBuf[1:]
		cpu.SetRawSFR(mcs51.SFR_SBUF, b)
		cpu.SetRawSFR(mcs51.SFR_SCON, cpu.RawSFR(mcs51.SFR_SCON)|sconRI)
	}
	u.rxActive.Store(len(u.rxBuf) > 0)
}

// Pending reports whether unread host input bytes are waiting in the RX queue.
func (u *UARTConsole) Pending() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.rxBuf) > 0
}

// Reset discards buffered RX input/cooldown state, cancels any active TX countdown, and restores SCON = 0x00 on cpu.
func (u *UARTConsole) Reset(cpu *mcs51.CPU) {
	u.mu.Lock()
	u.rxBuf = u.rxBuf[:0]
	u.rxReadyCycle = 0
	u.rxActive.Store(false)
	u.mu.Unlock()
	if cpu != nil {
		cpu.StartSerial0TX(0)
		cpu.SetRawSFR(mcs51.SFR_SCON, 0x00)
	}
}

// WriteStateHash writes the deterministic serialized UARTConsole state to h.
func (u *UARTConsole) WriteStateHash(h hash.Hash) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(len(u.rxBuf)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(u.rxBuf)
	binary.LittleEndian.PutUint64(buf[:], u.rxReadyCycle)
	_, _ = h.Write(buf[:])
	if u.rxActive.Load() {
		buf[0] = 1
	} else {
		buf[0] = 0
	}
	_, _ = h.Write(buf[:1])
}
