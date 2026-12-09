package rtl837x

import (
	"bytes"
	"encoding/binary"
	"errors"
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
	if info.Kind == firmware.ImageKindUpdate {
		expanded, expandedInfo, err := firmware.ExpandUpdateToFull(rawImage)
		if err != nil {
			return nil, err
		}
		expandedInfo.Path = info.Path
		rawImage = expanded
		info = expandedInfo
	}

	flashCtrl, err := NewFlashController(rawImage, info)
	if err != nil {
		return nil, err
	}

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

// ReadConfigIP safely inspects the live 8051 XDATA configCache (or SPI flash user config prior to boot)
// while synchronized with StepBatch so callers never race on XDATA or Flash.Data.
func (s *SoC) ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	magic := []byte{0x23, 0x79, 0x23, 0x79}
	foundInXDATA := false
	for rem := s.CPU.XDATA[:]; len(rem) >= 9; {
		idx := bytes.Index(rem, magic)
		if idx < 0 || idx+9 > len(rem) {
			break
		}
		foundInXDATA = true
		ipBytes := [4]byte{rem[idx+5], rem[idx+6], rem[idx+7], rem[idx+8]}
		if ipBytes == [4]byte{0, 0, 0, 0} {
			dhcpPending = true
		} else if validConfigIP(ipBytes) {
			return ipBytes, false, true
		}
		rem = rem[idx+len(magic):]
	}
	if foundInXDATA {
		return [4]byte{}, dhcpPending, false
	}

	if len(s.Flash.Data) >= firmware.ConfigUserIPOffset+4 &&
		binary.BigEndian.Uint32(s.Flash.Data[firmware.ConfigUserOffset:firmware.ConfigUserOffset+4]) == firmware.ConfigMagic {
		ipBytes := [4]byte{
			s.Flash.Data[firmware.ConfigUserIPOffset],
			s.Flash.Data[firmware.ConfigUserIPOffset+1],
			s.Flash.Data[firmware.ConfigUserIPOffset+2],
			s.Flash.Data[firmware.ConfigUserIPOffset+3],
		}
		if validConfigIP(ipBytes) {
			return ipBytes, false, true
		}
	}
	return [4]byte{}, false, false
}

// OverrideMAC returns an in-memory copy of rawImage with its flash hardware MAC address
// replaced by mac, leaving the input slice unmodified.
func OverrideMAC(rawImage []byte, info firmware.ImageInfo, mac net.HardwareAddr) ([]byte, firmware.ImageInfo, error) {
	if len(mac) == 0 {
		return rawImage, info, nil
	}
	if info.Kind == firmware.ImageKindFullUnmanaged {
		return nil, info, errors.New("MAC override is not supported on unmanaged firmware images")
	}
	if info.Kind == firmware.ImageKindFullRTLPlayground && info.MACOffset == 0 {
		return nil, info, errors.New("MAC override is not supported on RTLPlayground images without a flash MAC offset")
	}

	var img []byte
	var err error
	macOffset := firmware.ConfigMACOffset
	if info.Kind == firmware.ImageKindUpdate {
		img, _, err = firmware.ExpandUpdateToFull(rawImage)
		if err != nil {
			return nil, info, err
		}
	} else {
		img = bytes.Clone(rawImage)
		if info.MACOffset > 0 {
			macOffset = info.MACOffset
		}
	}
	if err := firmware.PatchMACAt(img, macOffset, mac); err != nil {
		return nil, info, err
	}
	newInfo, err := firmware.Inspect(img, info.Path)
	if err != nil {
		return nil, info, err
	}
	return img, newInfo, nil
}

func validConfigIP(ip [4]byte) bool {
	return ip[0] != 0 && ip[0] != 0xFF && ip[3] != 0 && ip[3] != 0xFF
}
