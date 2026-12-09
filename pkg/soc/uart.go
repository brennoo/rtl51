package soc

import (
	"io"
	"sync"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

const uartRXCooldownSteps = 2000

// UARTConsole emulates DW8051 Serial Port 0 (SCON 0x98 / SBUF 0x99) with lossless host RX queueing
// and an echo cooldown after CLR RI.
type UARTConsole struct {
	Out         io.Writer
	irqDrivenTX bool
	mu          sync.Mutex
	rxBuf       []byte
	rxCooldown  int
}

// NewUARTConsole creates a UARTConsole writing transmitted bytes to out.
func NewUARTConsole(out io.Writer, irqDrivenTX bool) *UARTConsole {
	return &UARTConsole{
		Out:         out,
		irqDrivenTX: irqDrivenTX,
	}
}

// AttachCPU initializes SCON to 0x52 (TI=1) and installs SFR_SCON/SFR_SBUF hooks onto cpu.
func (u *UARTConsole) AttachCPU(cpu *mcs51.CPU) {
	if cpu == nil {
		return
	}
	cpu.SetRawSFR(mcs51.SFR_SCON, 0x52)

	cpu.SetSFRHooks(mcs51.SFR_SCON, nil, func(c *mcs51.CPU, addr, val byte) {
		old := c.RawSFR(mcs51.SFR_SCON)
		// If RI (bit 0) was cleared by CLR RI (c2 98), impose a realistic baud cooldown before latching the next RX byte
		// so that echo putchar's XON/XOFF check (JNB RI, ...) does not consume the next input character.
		if (old&0x01) != 0 && (val&0x01) == 0 {
			u.mu.Lock()
			u.rxCooldown = uartRXCooldownSteps
			u.mu.Unlock()
		}
		if u.irqDrivenTX {
			if (val & 0x02) == 0 {
				c.SetSerialTIPending(false)
			}
			c.SetRawSFR(mcs51.SFR_SCON, val)
			return
		}
		c.SetRawSFR(mcs51.SFR_SCON, val|0x02)
	})

	cpu.SetSFRHooks(mcs51.SFR_SBUF, nil, func(c *mcs51.CPU, addr, val byte) {
		c.SetRawSFR(mcs51.SFR_SBUF, val)
		// Immediately transmit character and re-assert TI (SCON.1 = 1).
		if u.Out != nil {
			_, _ = u.Out.Write([]byte{val})
		}
		c.SetRawSFR(mcs51.SFR_SCON, c.RawSFR(mcs51.SFR_SCON)|0x02)
		if u.irqDrivenTX {
			c.SetSerialTIPending(true)
		}
	})
}

// Send queues input bytes for the DW8051 UART receiver (SBUF / RI).
func (u *UARTConsole) Send(data []byte) {
	if len(data) == 0 {
		return
	}
	u.mu.Lock()
	u.rxBuf = append(u.rxBuf, data...)
	u.mu.Unlock()
}

// PumpRX delivers at most one queued RX byte into SBUF and sets RI once RI == 0 and any cooldown has elapsed.
func (u *UARTConsole) PumpRX(cpu *mcs51.CPU) {
	if cpu == nil || (cpu.RawSFR(mcs51.SFR_SCON)&0x01) != 0 {
		return // Previous byte still waiting in SBUF (RI == 1)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rxCooldown > 0 {
		u.rxCooldown--
		return
	}
	if len(u.rxBuf) > 0 {
		b := u.rxBuf[0]
		u.rxBuf = u.rxBuf[1:]
		cpu.SetRawSFR(mcs51.SFR_SBUF, b)
		cpu.SetRawSFR(mcs51.SFR_SCON, cpu.RawSFR(mcs51.SFR_SCON)|0x01)
	}
}

// Pending reports whether unread host input bytes are waiting in the RX queue.
func (u *UARTConsole) Pending() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.rxBuf) > 0
}

// Reset discards buffered RX input/cooldown state and restores SCON = 0x52 on cpu.
func (u *UARTConsole) Reset(cpu *mcs51.CPU) {
	u.mu.Lock()
	u.rxBuf = u.rxBuf[:0]
	u.rxCooldown = 0
	u.mu.Unlock()
	if cpu != nil {
		cpu.SetRawSFR(mcs51.SFR_SCON, 0x52)
	}
}
