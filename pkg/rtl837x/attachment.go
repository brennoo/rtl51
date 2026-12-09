package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

// numChipPorts covers every chip port, CPU included (0..CPUPort).
const numChipPorts = CPUPort + 1

// MaxPortQueueDepth bounds the per-port ingress and egress queues; frames past it are dropped.
const MaxPortQueueDepth = soc.MaxPortQueueDepth

// Attachment is an external endpoint on a front chip port. RX delivers frames leaving Port without blocking.
type Attachment = soc.Attachment

// Attach registers an external endpoint on chip port p and brings its link up (when valid and admin-enabled).
func (s *SoC) Attach(port uint8) *Attachment {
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
func (s *SoC) SetPortSpeed(port uint8, speed PortSpeed) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.ASIC.SetPortPeerSpeed(port, speed)
}

// SetBoard overrides the SoC's front-panel to chip-port mapping.
func (s *SoC) SetBoard(b BoardProfile) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.Board = b
}

// BoardProfile returns the SoC's current front-panel to chip-port mapping.
func (s *SoC) BoardProfile() BoardProfile {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Board
}

// ImageInfo returns metadata extracted from the loaded firmware image.
func (s *SoC) ImageInfo() firmware.ImageInfo {
	return s.Info
}

// NumChipPorts returns the total number of chip ports including the CPU port.
func (s *SoC) NumChipPorts() uint8 {
	return s.Ports.NumChipPorts()
}

// CPUPort returns the switchcore chip port wired to the 8051 NIC.
func (s *SoC) CPUPort() uint8 {
	return s.Ports.CPUPort()
}

// ValidFrontPortMask returns the bitmask of physical front-panel chip ports present on this silicon.
func (s *SoC) ValidFrontPortMask() uint16 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return FrontPortMask(s.ASIC.Regs[RegModelNameInfo])
}

// SetPcap attaches or detaches a pcapng capture sink across all chip ports.
func (s *SoC) SetPcap(p *PcapSink) {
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

// InputPending reports whether serial input or ingress frames are waiting for the next StepBatch.
func (s *SoC) InputPending() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Ports.IngressPending() || s.UART.Pending()
}

// Reg reads an ASIC register, serialised with StepBatch.
func (s *SoC) Reg(r uint16) uint32 {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.ASIC.Regs[r]
}

// SwitchMAC returns the switch's current MAC address, serialised with StepBatch.
func (s *SoC) SwitchMAC() [6]byte {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.Switch.MAC
}

// CPUMAC returns the source MAC of the most recent ARP or IPv4 frame the switch CPU transmitted.
func (s *SoC) CPUMAC() ([6]byte, bool) {
	return s.Ports.CPUMAC()
}

// IngressFrame queues frame as arriving on chip port p for the next StepBatch.
func (s *SoC) IngressFrame(port uint8, frame []byte) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if _, dropped := s.Ports.EnqueueIngress(port, frame); dropped && s.ingressActive(port) {
		s.ASIC.CountRXDrop(port)
	}
}

// ingressActive reports whether Switch.Ingress accepts frames on port: a front port the chip has
// that is not admin-disabled. Only such ports count receive drops.
func (s *SoC) ingressActive(port uint8) bool {
	return port < CPUPort && s.Switch.activePorts()>>port&1 != 0
}

func (s *SoC) drainIngressLocked() {
	s.Ports.DrainIngress(func(port uint8, frame []byte) {
		s.routeEgressLocked(s.Switch.Ingress(port, frame))
	})
}

func (s *SoC) handleNICTXFrame(eth []byte, tag CPUTag, hasTag bool) {
	if mac, ok := s.Ports.ObserveCPUTX(eth, tag, hasTag); ok {
		s.Switch.MAC = mac
	}
	s.routeEgressLocked(s.Switch.CPUTX(eth, tag, hasTag))
}

func (s *SoC) routeEgressLocked(out []Egress) {
	for _, e := range out {
		if e.Port == CPUPort {
			s.Ports.RecordCPURX(e.Frame, e.SrcPort)
			s.ASIC.CountTX(CPUPort, e.Frame)
			s.NIC.InjectRXFrame(e.Frame, e.SrcPort)
			continue
		}
		if sent, dropped := s.Ports.DeliverPort(e.Port, e.Frame); sent {
			s.ASIC.CountTX(e.Port, e.Frame)
		} else if dropped {
			s.ASIC.CountTXDrop(e.Port)
		}
	}
}
