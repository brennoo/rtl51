package rtl8367

import (
	"bytes"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

var (
	broadcastMAC = [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	zeroMAC      = [6]byte{}
)

// Switch implements L2 MAC learning, CPU trapping, and forwarding for RTL8367C / RTL8370B.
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

func (s *Switch) activeFrontMask() uint16 {
	return s.asic.AttachedFrontMask() & s.asic.AdminEnabledMask()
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

func (s *Switch) emitExplain(srcPort uint8, fromCPU bool, frame []byte, action fabric.Action, dropReason, trapReason string, memberMask uint16, out []soc.Egress) {
	tr := s.asic.Tracer()
	if !tr.Enabled(soc.TraceSwitch) {
		return
	}
	exp := fabric.Explain{
		Family:      "rtl8367",
		SrcPort:     srcPort,
		FromCPU:     fromCPU,
		DA:          fabric.FormatMAC(frame),
		SA:          "00:00:00:00:00:00",
		Action:      action,
		DropReason:  dropReason,
		TrapReason:  trapReason,
		MemberMask:  memberMask,
		EgressPorts: fabric.BuildEgressDecisions(out),
	}
	if len(frame) >= 12 {
		exp.SA = fabric.FormatMAC(frame[6:12])
	}
	if _, tci, tagged, _, ok := soc.ParseEthernet(frame); ok && tagged {
		exp.OuterVID = tci & 0x0FFF
	}
	exp.Emit(tr)
}

func (s *Switch) emitFloodExplain(srcPort uint8, fromCPU bool, frame []byte, trapReason string, mask uint16, out []soc.Egress) {
	act, dropReason := fabric.ActionFlood, ""
	if len(out) == 0 {
		act, dropReason = fabric.ActionDrop, "filtered"
	}
	s.emitExplain(srcPort, fromCPU, frame, act, dropReason, trapReason, mask, out)
}

// Ingress classifies a frame arriving on front chip port srcPort, learns its source MAC,
// and returns the resulting CPU/front-port egress actions.
func (s *Switch) Ingress(srcPort uint8, frame []byte) []soc.Egress {
	if len(frame) < 14 || srcPort >= 16 || (s.frontMask>>srcPort)&1 == 0 {
		s.emitExplain(srcPort, false, frame, fabric.ActionDrop, "invalid-port-or-runt", "", 0, nil)
		return nil
	}
	if (s.asic.AdminEnabledMask()>>srcPort)&1 == 0 {
		s.emitExplain(srcPort, false, frame, fabric.ActionDrop, "admin-disabled", "", 0, nil)
		return nil
	}
	s.asic.CountRX(srcPort, frame)
	da := [6]byte(frame[0:6])
	sa := [6]byte(frame[6:12])
	if !isMulticastMAC(sa) && sa != zeroMAC && sa != s.MAC {
		s.macTable[sa] = srcPort
	}

	if soc.IsControlFrame(frame) {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
		s.emitExplain(srcPort, false, frame, fabric.ActionTrap, "", "control-frame", 0, out)
		return out
	}
	if s.MAC != zeroMAC && bytes.Equal(da[:], s.MAC[:]) {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
		s.emitExplain(srcPort, false, frame, fabric.ActionTrap, "", "switch-mac", 0, out)
		return out
	}

	floodMask := s.activeFrontMask() &^ (1 << srcPort)
	if da == broadcastMAC {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: frame}}
		out = append(out, s.flood(srcPort, floodMask, frame)...)
		s.emitExplain(srcPort, false, frame, fabric.ActionFlood, "", "broadcast-trap", floodMask, out)
		return out
	}
	if isMulticastMAC(da) {
		out := s.flood(srcPort, floodMask, frame)
		s.emitFloodExplain(srcPort, false, frame, "", floodMask, out)
		return out
	}

	if dstPort, ok := s.macTable[da]; ok {
		if dstPort == srcPort {
			s.emitExplain(srcPort, false, frame, fabric.ActionDrop, "hairpin", "", 0, nil)
			return nil
		}
		// Admin-disabled learned destinations drop rather than flooding (matching rtl837x);
		// detached enabled destinations fall through to flood until LUT aging/flush is modeled.
		if (s.asic.AdminEnabledMask()>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, frame, fabric.ActionDrop, "dst-admin-disabled", "", 0, nil)
			return nil
		}
		if (floodMask>>dstPort)&1 != 0 {
			out := []soc.Egress{{Port: dstPort, SrcPort: srcPort, Frame: frame}}
			s.emitExplain(srcPort, false, frame, fabric.ActionForward, "", "", 1<<dstPort, out)
			return out
		}
	}
	out := s.flood(srcPort, floodMask, frame)
	s.emitFloodExplain(srcPort, false, frame, "", floodMask, out)
	return out
}

// CPUTX forwards a DW8051-originated frame honoring an optional 0x8899 v4 CPU tag.
func (s *Switch) CPUTX(frame []byte, tag soc.CPUTag, hasTag bool) []soc.Egress {
	if len(frame) < 14 {
		s.emitExplain(s.cpuPort, true, frame, fabric.ActionDrop, "runt", "", 0, nil)
		return nil
	}
	s.asic.CountRX(s.cpuPort, frame)
	da := [6]byte(frame[0:6])
	active := s.activeFrontMask()

	if hasTag {
		allowed := tag.PortMask & active
		if tag.Allow && !isMulticastMAC(da) {
			if dstPort, ok := s.macTable[da]; ok && (allowed>>dstPort)&1 != 0 {
				out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: frame}}
				s.emitExplain(s.cpuPort, true, frame, fabric.ActionForward, "", "", 1<<dstPort, out)
				return out
			}
		}
		out := s.flood(s.cpuPort, allowed, frame)
		s.emitFloodExplain(s.cpuPort, true, frame, "", allowed, out)
		return out
	}

	if !isMulticastMAC(da) {
		if dstPort, ok := s.macTable[da]; ok && (active>>dstPort)&1 != 0 {
			out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: frame}}
			s.emitExplain(s.cpuPort, true, frame, fabric.ActionForward, "", "", 1<<dstPort, out)
			return out
		}
	}
	out := s.flood(s.cpuPort, active, frame)
	s.emitFloodExplain(s.cpuPort, true, frame, "", active, out)
	return out
}
