package rtl8367

import (
	"bytes"
	"io"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var (
	_ soc.Stepper       = (*SoC)(nil)
	_ soc.SerialConsole = (*SoC)(nil)
	_ soc.FlashExporter = (*SoC)(nil)
)

// DefaultBoard returns the board profile for a firmware image, falling back to silicon defaults.
func DefaultBoard(info firmware.ImageInfo) soc.BoardProfile {
	if spec, ok := firmware.ResolveBoard(info); ok {
		return soc.BoardProfile{
			Name:        spec.Name,
			FrontToChip: slices.Clone(spec.FrontToChip),
		}
	}
	if uint16(info.ExpectedChipID) == ChipIDRTL8367C {
		return soc.BoardProfile{Name: "5GT", FrontToChip: []uint8{0, 1, 2, 3, 4}}
	}
	return soc.BoardProfile{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
}

// SoC ties together the DW8051 CPU core, banked SPI NOR flash controller, 16-bit switchcore ASIC,
// UART console, and port multiplexer for RTL8367C / RTL8370B devices.
type SoC struct {
	CPU    *mcs51.CPU
	Info   firmware.ImageInfo
	Board  soc.BoardProfile
	Flash  *soc.FlashController
	ASIC   *ASIC
	Banker *soc.CodeBanker
	UART   *soc.UARTConsole
	Ports  *soc.PortMux

	stateMu        sync.Mutex
	lastResetCycle uint64
	resetCount     atomic.Uint64
}

// NewSoC initializes an RTL8367C / RTL8370B SoC from rawImage and its inspected metadata.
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
	flashCtrl := soc.NewFlashControllerFromImage(flashImg)

	asic := NewASIC(uint16(info.ExpectedChipID))
	chipID := asic.ChipID()
	banker := soc.NewCodeBanker(flashCtrl)

	s := &SoC{
		Info:   info,
		Board:  DefaultBoard(info),
		Flash:  flashCtrl,
		ASIC:   asic,
		Banker: banker,
		UART:   soc.NewUARTConsole(serialOut, info.SerialIRQDrivenTX),
		Ports:  soc.NewPortMux(NumChipPortsForChip(chipID), CPUPortForChip(chipID)),
		CPU:    mcs51.NewCPU(banker.ReadCode),
	}

	s.ASIC.OnSoftReset = s.softReset
	s.Banker.AttachCPU(s.CPU)
	s.Flash.AttachSFRs(s.CPU)
	s.ASIC.AttachSFRs(s.CPU)
	s.UART.AttachCPU(s.CPU)

	return s, nil
}

// softReset performs a full chip/SoC soft reset while preserving Flash.Data, active port attachments,
// simulated link speeds, and monotonic CPU.Cycles. Caller must hold stateMu.
func (s *SoC) softReset() {
	s.Banker.Reset()
	s.Flash.Reset()
	s.ASIC.Reset()
	s.Ports.Reset()
	clear(s.CPU.IRAM[:])
	clear(s.CPU.XDATA[:])
	s.CPU.Reset()
	s.CPU.SetRawSFR(soc.SFR_EXEC_GO, 0)
	s.UART.Reset(s.CPU)
	s.lastResetCycle = s.CPU.Cycles
	s.resetCount.Add(1)
}

// StepBatch executes up to n DW8051 instructions.
func (s *SoC) StepBatch(n int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for range n {
		s.UART.PumpRX(s.CPU)
		s.CPU.Step()
	}
}

// Cycles returns the total DW8051 instruction cycles executed since power-on.
func (s *SoC) Cycles() uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.CPU.Cycles
}

// CyclesSinceReset returns the number of CPU cycles executed since power-on or the most recent soft reset.
func (s *SoC) CyclesSinceReset() uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.CPU.Cycles - s.lastResetCycle
}

// CyclesPerSecond returns the current DW8051 instruction cycle rate derived from RegDW8051Rdy (0x1336).
func (s *SoC) CyclesPerSecond() uint64 {
	return s.ASIC.CyclesPerSecond()
}

// ResetCount returns the number of chip/DW8051 soft resets executed since NewSoC.
func (s *SoC) ResetCount() uint64 {
	return s.resetCount.Load()
}

// SendSerial queues input bytes for the 8051 UART receiver (SBUF / RI).
func (s *SoC) SendSerial(data []byte) {
	s.UART.Send(data)
}

// InputPending reports whether serial input or ingress frames are waiting.
func (s *SoC) InputPending() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Ports.IngressPending() || s.UART.Pending()
}

// FlashBytes returns a snapshot copy of the in-memory SPI NOR flash array.
func (s *SoC) FlashBytes() []byte {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return bytes.Clone(s.Flash.Data)
}

// ImageInfo returns metadata extracted from the loaded firmware image.
func (s *SoC) ImageInfo() firmware.ImageInfo {
	return s.Info
}

// BoardProfile returns the SoC's current front-panel to chip-port mapping.
func (s *SoC) BoardProfile() soc.BoardProfile {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Board
}

// SetBoard overrides the SoC's front-panel to chip-port mapping.
func (s *SoC) SetBoard(b soc.BoardProfile) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.Board = b
}

// NumChipPorts returns the total number of chip ports including the CPU port.
func (s *SoC) NumChipPorts() uint8 {
	return s.Ports.NumChipPorts()
}

// CPUPort returns the switchcore chip port wired to the DW8051 NIC.
func (s *SoC) CPUPort() uint8 {
	return s.Ports.CPUPort()
}

// ValidFrontPortMask returns the bitmask of physical front-panel chip ports present on this silicon.
func (s *SoC) ValidFrontPortMask() uint16 {
	return FrontPortMask(s.ASIC.ChipID())
}

// Attach registers an external endpoint on chip port p and brings its link up when valid.
func (s *SoC) Attach(port uint8) *soc.Attachment {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	att := s.Ports.Attach(port)
	s.ASIC.SetPortAttached(port, true)
	return att
}

// Detach removes port's attachment, if any, and brings its link down.
func (s *SoC) Detach(port uint8) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.Ports.Detach(port)
	s.ASIC.SetPortAttached(port, false)
}

// SetPortSpeed configures the simulated link partner speed for chip port p.
func (s *SoC) SetPortSpeed(port uint8, speed soc.PortSpeed) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.ASIC.SetPortPeerSpeed(port, speed)
}

// Reg reads a 16-bit switchcore register, serialized with StepBatch.
func (s *SoC) Reg(r uint16) uint16 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.ASIC.Regs[r]
}

// ReadConfigIP safely inspects the live 8051 XDATA config or SPI flash user config while serialized with StepBatch.
func (s *SoC) ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return firmware.ReadLiveIP(s.Info, s.CPU.XDATA[:], s.Flash.Data)
}
