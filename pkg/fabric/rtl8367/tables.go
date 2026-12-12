package rtl8367

import (
	"bytes"

	"github.com/brennoo/rtl51/pkg/soc"
)

var (
	broadcastMAC = [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	zeroMAC      = [6]byte{}
)

// Switch implements Milestone-1 L2 MAC learning, CPU trapping, and forwarding for RTL8367C / RTL8370B.
type Switch struct {
	asic      *ASIC
	MAC       [6]byte
	cpuPort   uint8
	frontMask uint16
	macTable  map[[6]byte]uint8
}

// NewSwitch constructs a forwarding engine matching asic's chip port topology.
func NewSwitch(asic *ASIC) *Switch {
	chipID := asic.ChipID()
	return &Switch{
		asic:      asic,
		cpuPort:   CPUPortForChip(chipID),
		frontMask: FrontPortMask(chipID),
		macTable:  make(map[[6]byte]uint8),
	}
}

// Reset clears the learned MAC table while preserving switch identity and port topology.
func (s *Switch) Reset() {
	clear(s.macTable)
}

func isMulticastMAC(mac [6]byte) bool {
	return mac[0]&1 != 0
}

func (s *Switch) flood(srcPort uint8, mask uint16, frame []byte) []soc.Egress {
	var out []soc.Egress
	for p := range uint8(maxFrontPorts) {
		if (mask>>p)&1 == 0 {
			continue
		}
		out = append(out, soc.Egress{Port: p, SrcPort: srcPort, Frame: frame})
	}
	return out
}

// Ingress classifies a frame arriving on front chip port srcPort, learns its source MAC,
// and returns the resulting CPU/front-port egress actions.
func (s *Switch) Ingress(srcPort uint8, frame []byte) []soc.Egress {
	if len(frame) < 14 || srcPort >= 16 || (s.frontMask>>srcPort)&1 == 0 {
		return nil
	}
	s.asic.CountRX(srcPort, frame)
	da := [6]byte(frame[0:6])
	sa := [6]byte(frame[6:12])
	if !isMulticastMAC(sa) && sa != zeroMAC && sa != s.MAC {
		s.macTable[sa] = srcPort
	}

	if soc.IsControlFrame(frame) {
		return []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
	}
	if s.MAC != zeroMAC && bytes.Equal(da[:], s.MAC[:]) {
		return []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
	}

	floodMask := s.asic.AttachedFrontMask() &^ (1 << srcPort)
	if da == broadcastMAC {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
		return append(out, s.flood(srcPort, floodMask, frame)...)
	}
	if isMulticastMAC(da) {
		return s.flood(srcPort, floodMask, frame)
	}

	if dstPort, ok := s.macTable[da]; ok {
		if dstPort == srcPort {
			return nil
		}
		if (floodMask>>dstPort)&1 != 0 {
			return []soc.Egress{{Port: dstPort, SrcPort: srcPort, Frame: frame}}
		}
	}
	return s.flood(srcPort, floodMask, frame)
}

// CPUTX forwards a DW8051-originated frame honoring an optional 0x8899 v4 CPU tag.
func (s *Switch) CPUTX(frame []byte, tag soc.CPUTag, hasTag bool) []soc.Egress {
	if len(frame) < 14 {
		return nil
	}
	s.asic.CountRX(s.cpuPort, frame)
	da := [6]byte(frame[0:6])
	attached := s.asic.AttachedFrontMask()

	if hasTag {
		allowed := tag.PortMask & attached
		if tag.Allow {
			if !isMulticastMAC(da) {
				if dstPort, ok := s.macTable[da]; ok && (allowed>>dstPort)&1 != 0 {
					return []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: frame}}
				}
			}
		}
		return s.flood(s.cpuPort, allowed, frame)
	}

	if !isMulticastMAC(da) {
		if dstPort, ok := s.macTable[da]; ok && (attached>>dstPort)&1 != 0 {
			return []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: frame}}
		}
	}
	return s.flood(s.cpuPort, attached, frame)
}
