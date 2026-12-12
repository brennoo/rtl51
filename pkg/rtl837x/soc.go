package rtl837x

import (
	"bytes"
	"io"
	"net"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.SoC = (*SoC)(nil)

// Additional RTL837x DW8051 SFRs.
const (
	SFR_BANK_RET = soc.SFR_BANK_RET
)

// Code banking limits verified on RTL8372 silicon.
const (
	maxBankStackDepth = soc.MaxBankStackDepth
	maxCodeBank       = soc.MaxCodeBank
)

// SoC ties together the DW8051 CPU core, 32-bank Keil C51 code MMU, SPI Flash/OTP controller,
// Switchcore ASIC/PHY registers, NIC DMA ring, forwarding engine, and UART console.
type SoC struct {
	CPU    *mcs51.CPU
	Info   firmware.ImageInfo
	Board  BoardProfile
	Flash  *FlashController
	ASIC   *ASIC
	NIC    *NIC
	Switch *Switch
	Banker *soc.CodeBanker
	UART   *soc.UARTConsole
	Ports  *soc.PortMux

	// stateMu is held for an entire StepBatch call (not re-entrant): code reachable from
	// CPU.Step or NIC.OnTXFrame must never call back into a method that takes stateMu.
	stateMu        sync.Mutex
	lastResetCycle uint64 // CPU.Cycles at the most recent chip soft reset (0 at power-on)
	resetCount     atomic.Uint64
}

// NewSoC initializes a complete RTL837x switch SoC from a raw firmware image slice.
func NewSoC(rawImage []byte, info firmware.ImageInfo, serialOut io.Writer) (*SoC, error) {
	if info.Container == firmware.ContainerUpdate || info.Kind == firmware.ImageKindUpdate {
		expanded, expandedInfo, err := firmware.ExpandUpdateToFull(rawImage)
		if err != nil {
			return nil, err
		}
		expandedInfo.Path = info.Path
		rawImage = expanded
		info = expandedInfo
	}

	flashImg, err := firmware.ProvisionFlash(rawImage, info)
	if err != nil {
		return nil, err
	}
	flashCtrl := soc.NewFlashController(soc.FlashMedia{
		Data:    flashImg.Data,
		UID:     flashImg.UID,
		OTP:     flashImg.OTP,
		JEDECID: flashImg.JEDECID,
		SFDP:    flashImg.SFDP,
	})

	// Choose chip ID detected from the firmware image (0x83730000 or 0x83720000).
	asic := NewASIC(info.ExpectedChipID)
	nic := NewNIC(asic)
	sw := NewSwitch(asic)
	if len(info.MAC) == 6 {
		sw.MAC = [6]byte(info.MAC)
	}

	s := &SoC{
		Info:   info,
		Board:  DefaultBoard(info),
		Flash:  flashCtrl,
		ASIC:   asic,
		NIC:    nic,
		Switch: sw,
		Banker: soc.NewCodeBanker(flashCtrl),
		UART:   soc.NewUARTConsole(serialOut, info.SerialIRQDrivenTX),
		Ports:  soc.NewPortMux(numChipPorts, CPUPort),
	}

	s.ASIC.OnRegRead = s.NIC.HandleASICRead
	s.ASIC.OnRegWrite = s.NIC.HandleASICWrite
	s.NIC.OnTXFrame = s.handleNICTXFrame

	s.CPU = mcs51.NewCPU(s.Banker.ReadCode)
	s.ASIC.OnNICReset = s.NIC.Reset
	s.ASIC.OnSoftReset = s.softReset

	s.Banker.AttachCPU(s.CPU)
	s.Flash.AttachSFRs(s.CPU)
	s.ASIC.AttachSFRs(s.CPU)
	s.NIC.AttachSFRs(s.CPU)
	s.UART.AttachCPU(s.CPU)

	return s, nil
}

// softReset performs a full chip/SoC soft reset while preserving Flash.Data (NVRAM edits),
// active port attachments, simulated link speeds, and monotonic CPU.Cycles.
// Caller must hold stateMu (invoked synchronously from CPU.Step inside StepBatch).
func (s *SoC) softReset() {
	s.Banker.Reset()
	s.Flash.Reset()
	s.ASIC.Reset()
	s.NIC.Reset()
	s.Switch.Reset()
	s.Ports.Reset()
	clear(s.CPU.IRAM[:])
	clear(s.CPU.XDATA[:])
	s.CPU.Reset()
	s.UART.Reset(s.CPU)
	s.lastResetCycle = s.CPU.Cycles
	s.resetCount.Add(1)
}

// Cycles returns the total DW8051 instruction cycles executed since power-on.
func (s *SoC) Cycles() uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.CPU.Cycles
}

// CyclesSinceReset returns the number of CPU cycles executed since power-on or the most recent chip soft reset.
func (s *SoC) CyclesSinceReset() uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.CPU.Cycles - s.lastResetCycle
}

// CyclesPerSecond returns the DW8051 instruction cycle rate for this SoC.
func (s *SoC) CyclesPerSecond() uint64 {
	return CyclesPerSecond
}

// FlashBytes returns a snapshot copy of the in-memory SPI NOR flash array.
func (s *SoC) FlashBytes() []byte {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return bytes.Clone(s.Flash.Data)
}

// ResetCount returns the number of chip soft resets (RegReset ResetChipBit) executed since NewSoC.
func (s *SoC) ResetCount() uint64 {
	return s.resetCount.Load()
}

func (s *SoC) readCode(pc uint16) byte {
	return s.Banker.ReadCode(pc)
}

// SendSerial queues input bytes for the 8051 UART receiver (SBUF / RI).
func (s *SoC) SendSerial(data []byte) {
	s.UART.Send(data)
}

// SystemClockHz is the DW8051 clock vendor firmware assumes: it programs RCAP2 = 0xFFBD for 57600 baud
// and a 5 ms Timer 0 reload, both of which work out for 125 MHz.
const SystemClockHz = 125_000_000

// clocksPerCycle is the length of a DW8051 instruction cycle.
const clocksPerCycle = 4

// CyclesPerSecond is the number of CPU cycles in one emulated second.
const CyclesPerSecond = SystemClockHz / clocksPerCycle

// StepBatch drains queued ingress through the forwarding engine, then executes up to n instructions,
// ticking the engine's aging and RLDP clocks on every emulated-second boundary. RegSecCounter is left to
// firmware: it is a scratch register (MIB_0_DUMY_0 [SDK]) that unmanaged firmware counts in itself.
func (s *SoC) StepBatch(n int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.drainIngressLocked()
	for range n {
		s.UART.PumpRX(s.CPU)
		s.NIC.PumpIRQ(s.CPU)
		prev := s.CPU.Cycles
		s.CPU.Step()
		// Count boundaries crossed; multi-cycle instructions can skip an exact multiple.
		delta := s.CPU.Cycles/CyclesPerSecond - prev/CyclesPerSecond
		for range delta {
			s.Switch.AgeTick()
			s.routeEgressLocked(s.Switch.RLDPTick())
		}
	}
}

// DefaultIP returns the static/default IPv4 address extracted from firmware inspection, if valid.
func (s *SoC) DefaultIP() ([4]byte, bool) {
	return s.Info.IPv4()
}

// ReadConfigIP safely inspects the live 8051 XDATA configCache (or SPI flash user config prior to boot)
// while synchronized with StepBatch so callers never race on XDATA or Flash.Data.
func (s *SoC) ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return firmware.ReadLiveIP(s.Info, s.CPU.XDATA[:], s.Flash.Data)
}

// OverrideMAC returns an in-memory copy of rawImage with its flash hardware MAC address
// replaced by mac, leaving the input slice unmodified.
func OverrideMAC(rawImage []byte, info firmware.ImageInfo, mac net.HardwareAddr) ([]byte, firmware.ImageInfo, error) {
	return firmware.OverrideMAC(rawImage, info, mac)
}
