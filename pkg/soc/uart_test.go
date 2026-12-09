package soc

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestUARTConsolePolledAndIRQDrivenTX(t *testing.T) {
	var pollCode [64]byte
	copy(pollCode[0x00:], []byte{0x02, 0x00, 0x30})
	copy(pollCode[mcs51.VecSerial:], []byte{0x05, 0x30, 0x32}) // INC 0x30; RETI
	copy(pollCode[0x30:], []byte{
		0x75, mcs51.SFR_IE, 0x90, // EA=1, ES=1
		0xC2, 0x99, // CLR TI (polled TX keeps TI=1)
		0x75, mcs51.SFR_SBUF, 'P',
		0x80, 0xFE,
	})
	var pollOut bytes.Buffer
	pollCPU := mcs51.NewCPU(func(pc uint16) byte { return pollCode[pc] })
	pollUART := NewUARTConsole(&pollOut, false)
	pollUART.AttachCPU(pollCPU)
	for range 20 {
		pollCPU.Step()
	}
	if got := pollOut.String(); got != "P" {
		t.Fatalf("polled output = %q, want %q", got, "P")
	}
	if pollCPU.IRAM[0x30] != 0 {
		t.Fatalf("polled TX fired VecSerial %d times, want 0", pollCPU.IRAM[0x30])
	}
	if pollCPU.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
		t.Fatal("polled TX cleared TI, want TI preserved")
	}

	var irqCode [96]byte
	copy(irqCode[0x00:], []byte{0x02, 0x00, 0x30})
	copy(irqCode[mcs51.VecSerial:], []byte{
		0x30, 0x99, 0x04, // JNB TI, +4
		0xC2, 0x99, // CLR TI
		0xD2, 0x00, // SETB bit 0x00
		0x32,
	})
	copy(irqCode[0x30:], []byte{
		0x75, mcs51.SFR_SCON, 0x50, // TI=0
		0xD2, 0x00,
		0x75, mcs51.SFR_IE, 0x90,
		0x30, 0x00, 0xFD,
		0xC2, 0x00,
		0x75, mcs51.SFR_SBUF, 'I',
		0x30, 0x00, 0xFD,
		0x80, 0xFE,
	})
	var irqOut bytes.Buffer
	irqCPU := mcs51.NewCPU(func(pc uint16) byte { return irqCode[pc] })
	irqUART := NewUARTConsole(&irqOut, true)
	irqUART.AttachCPU(irqCPU)
	for range 40 {
		irqCPU.Step()
	}
	if got := irqOut.String(); got != "I" {
		t.Fatalf("irq-driven output = %q, want %q", got, "I")
	}
	if irqCPU.RawSFR(mcs51.SFR_SCON)&0x02 != 0 {
		t.Fatal("irq-driven ISR did not keep TI cleared")
	}
}

func TestUARTConsoleRXCooldownAndReset(t *testing.T) {
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	uart := NewUARTConsole(nil, false)
	uart.AttachCPU(cpu)

	if cpu.RawSFR(mcs51.SFR_SCON) != 0x52 {
		t.Fatalf("initial SCON = 0x%02X, want 0x52", cpu.RawSFR(mcs51.SFR_SCON))
	}

	uart.Send([]byte("AB"))
	if !uart.Pending() {
		t.Fatal("Pending = false after Send")
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'A' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("first RX byte not latched: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}

	// Clearing RI arms the 2000-step cooldown before 'B' can latch.
	cpu.WriteDirect(mcs51.SFR_SCON, cpu.RawSFR(mcs51.SFR_SCON)&^0x01)
	for range uartRXCooldownSteps {
		uart.PumpRX(cpu)
		if cpu.RawSFR(mcs51.SFR_SCON)&0x01 != 0 {
			t.Fatal("next RX byte latched before rxCooldown elapsed")
		}
	}
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'B' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("second RX byte did not latch after cooldown: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}
	if uart.Pending() {
		t.Fatal("Pending = true after draining queue")
	}

	// Reset clears pending RX data and active cooldown and restores SCON = 0x52.
	cpu.WriteDirect(mcs51.SFR_SCON, cpu.RawSFR(mcs51.SFR_SCON)&^0x01) // arms cooldown
	uart.Send([]byte("stale"))
	cpu.Reset()
	uart.Reset(cpu)
	if uart.Pending() {
		t.Fatal("Pending = true after Reset")
	}
	if cpu.RawSFR(mcs51.SFR_SCON) != 0x52 {
		t.Fatalf("SCON after Reset = 0x%02X, want 0x52", cpu.RawSFR(mcs51.SFR_SCON))
	}
	uart.Send([]byte{'Z'})
	uart.PumpRX(cpu)
	if cpu.RawSFR(mcs51.SFR_SBUF) != 'Z' || cpu.RawSFR(mcs51.SFR_SCON)&0x01 == 0 {
		t.Fatalf("cooldown survived Reset: SBUF=0x%02X SCON=0x%02X", cpu.RawSFR(mcs51.SFR_SBUF), cpu.RawSFR(mcs51.SFR_SCON))
	}
}
