package rtl8367

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.SoC = (*SoC)(nil)

// DefaultBoard returns the board profile for a firmware image, falling back to silicon defaults.
func DefaultBoard(info firmware.ImageInfo) board.Profile {
	if prof, ok := firmware.ResolveBoard(info); ok {
		return prof
	}
	chipID := info.ExpectedChipID
	if chipID == 0 {
		chipID = uint32(chip.IDRTL8370B)
	}
	if prof, ok := board.DefaultForChip(chip.FamilyRTL8367, chipID); ok {
		return prof
	}
	return board.TPLink8GT.Clone()
}

// SoC ties together the DW8051 CPU core, banked SPI NOR flash controller, 16-bit switchcore ASIC,
// CPU port NIC DMA ring, L2 forwarding engine, UART console, and port multiplexer for RTL8367C / RTL8370B devices.
type SoC struct {
	CPU    *mcs51.CPU
	Info   firmware.ImageInfo
	Board  board.Profile
	Flash  *soc.FlashController
	ASIC   *ASIC
	NIC    *NIC
	Switch *Switch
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
	flashCtrl := soc.NewFlashController(soc.FlashMedia{
		Data:    flashImg.Data,
		UID:     flashImg.UID,
		OTP:     flashImg.OTP,
		JEDECID: flashImg.JEDECID,
		SFDP:    flashImg.SFDP,
	})

	asic := NewASIC(uint16(info.ExpectedChipID))
	chipID := asic.ChipID()
	nic := NewNIC(asic)
	sw := NewSwitch(asic)
	if len(info.MAC) == 6 {
		sw.MAC = [6]byte(info.MAC)
	}
	banker := soc.NewCodeBanker(flashCtrl)

	s := &SoC{
		Info:   info,
		Board:  DefaultBoard(info),
		Flash:  flashCtrl,
		ASIC:   asic,
		NIC:    nic,
		Switch: sw,
		Banker: banker,
		UART:   soc.NewUARTConsole(serialOut, info.SerialIRQDrivenTX),
		Ports:  soc.NewPortMux(NumChipPortsForChip(chipID), CPUPortForChip(chipID)),
		CPU:    mcs51.NewCPU(banker.ReadCode),
	}

	s.ASIC.OnRegRead = s.NIC.HandleASICRead
	s.ASIC.OnRegWrite = s.NIC.HandleASICWrite
	s.ASIC.OnSwitchReset = func() {
		s.NIC.Reset()
		s.Switch.Reset()
	}
	s.ASIC.OnSoftReset = s.softReset
	s.NIC.OnTXFrame = s.handleNICTXFrame

	s.Banker.AttachCPU(s.CPU)
	s.Flash.AttachSFRs(s.CPU)
	s.ASIC.AttachSFRs(s.CPU)
	s.NIC.AttachSFRs(s.CPU)
	s.UART.AttachCPU(s.CPU)

	return s, nil
}

// softReset performs a full chip/SoC soft reset while preserving Flash.Data, active port attachments,
// simulated link speeds, and monotonic CPU.Cycles. Caller must hold stateMu.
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
	s.CPU.SetRawSFR(soc.SFR_EXEC_GO, 0)
	s.UART.Reset(s.CPU)
	s.lastResetCycle = s.CPU.Cycles
	s.resetCount.Add(1)
}

// StepBatch drains queued ingress through the forwarding engine and executes up to n DW8051 instructions.
func (s *SoC) StepBatch(n int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.drainIngressLocked()
	for range n {
		s.UART.PumpRX(s.CPU)
		s.NIC.PumpIRQ(s.CPU)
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
func (s *SoC) BoardProfile() board.Profile {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Board
}

// SetBoard overrides the SoC's front-panel to chip-port mapping.
func (s *SoC) SetBoard(b board.Profile) {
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

// DefaultIP returns the static/default IPv4 address extracted from firmware inspection, if valid.
func (s *SoC) DefaultIP() ([4]byte, bool) {
	return s.Info.IPv4()
}

// ReadConfigIP safely inspects the live 8051 XDATA config or SPI flash user config while serialized with StepBatch.
func (s *SoC) ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return firmware.ReadLiveIP(s.Info, s.CPU.XDATA[:], s.Flash.Data)
}

// SwitchMAC returns the switch's current MAC address, serialized with StepBatch.
func (s *SoC) SwitchMAC() [6]byte {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Switch.MAC
}

// CPUMAC returns the source MAC of the most recent ARP or IPv4 frame the switch CPU transmitted.
func (s *SoC) CPUMAC() ([6]byte, bool) {
	return s.Ports.CPUMAC()
}

// SetPcap attaches or detaches a pcapng capture sink across all chip ports.
func (s *SoC) SetPcap(p *soc.PcapSink) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.Ports.SetPcap(p)
}

// IngressDrops returns the number of ingress frames dropped on chip port p due to a full queue.
func (s *SoC) IngressDrops(port uint8) uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Ports.IngressDrops(port)
}

// EgressDrops returns the number of frames dropped leaving chip port p because its attachment's RX was full.
func (s *SoC) EgressDrops(port uint8) uint64 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Ports.EgressDrops(port)
}

// IngressQueueLen returns the number of frames waiting on chip port p for the next StepBatch.
func (s *SoC) IngressQueueLen(port uint8) int {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Ports.IngressQueueLen(port)
}

// IngressFrame queues frame as arriving on front chip port p for the next StepBatch.
func (s *SoC) IngressFrame(port uint8, frame []byte) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	// IngressFrame only serves front ports (matching pkg/rtl837x); CPU frames enter via NIC TX DMA -> Switch.CPUTX.
	if _, dropped := s.Ports.EnqueueIngress(port, frame); dropped && s.ASIC.isValidFrontPort(port) {
		s.ASIC.CountRXDrop(port)
	}
}

func (s *SoC) drainIngressLocked() {
	s.Ports.DrainIngress(func(port uint8, frame []byte) {
		s.routeEgressLocked(s.Switch.Ingress(port, frame))
	})
}

func (s *SoC) handleNICTXFrame(eth []byte, tag soc.CPUTag, hasTag bool) {
	if mac, ok := s.Ports.ObserveCPUTX(eth, tag, hasTag); ok {
		s.Switch.MAC = mac
	}
	s.routeEgressLocked(s.Switch.CPUTX(eth, tag, hasTag))
}

func (s *SoC) routeEgressLocked(out []soc.Egress) {
	cpuPort := s.Ports.CPUPort()
	for _, e := range out {
		if e.Port == cpuPort {
			if s.NIC.InjectRXFrame(e.Frame, e.SrcPort) {
				s.Ports.RecordCPURX(e.Frame, e.SrcPort)
				s.ASIC.CountTX(cpuPort, e.Frame)
			} else {
				s.ASIC.CountTXDrop(cpuPort)
			}
			continue
		}
		if sent, dropped := s.Ports.DeliverPort(e.Port, e.Frame); sent {
			s.ASIC.CountTX(e.Port, e.Frame)
		} else if dropped {
			s.ASIC.CountTXDrop(e.Port)
		}
	}
}
