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

type fdbKey struct {
	mac   [6]byte
	scope uint16
}

// Switch implements L2 MAC learning, CPU trapping, and forwarding for RTL8367C / RTL8370B.
type Switch struct {
	asic      *ASIC
	MAC       [6]byte
	cpuPort   uint8
	frontMask uint16
	macTable  map[fdbKey]uint8
}

// NewSwitch constructs a forwarding engine matching asic's chip port topology.
func NewSwitch(asic *ASIC) *Switch {
	chipID := asic.ChipID()
	return &Switch{
		asic:      asic,
		cpuPort:   CPUPortForChip(chipID),
		frontMask: FrontPortMask(chipID),
		macTable:  make(map[fdbKey]uint8),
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

func (s *Switch) emitPortFrame(f *fabric.Frame, vid, untag uint16, dstPort uint8, vlanEn, keep bool) []byte {
	if !vlanEn || keep {
		return bytes.Clone(f.Raw)
	}
	switch s.asic.PortEgressTagMode(dstPort) {
	case EgressTagRealKeepFormat:
		return bytes.Clone(f.Raw)
	case EgressTagKeepFormat:
		return f.Encode(f.Tagged, vid)
	case EgressTagPriority:
		return f.Encode(true, 0)
	default: // EgressTagOriginal
		return f.Encode((untag>>dstPort)&1 == 0, vid)
	}
}

func (s *Switch) flood(srcPort uint8, mask uint16, f *fabric.Frame, vid, untag uint16, vlanEn, keep bool) []soc.Egress {
	var out []soc.Egress
	for p := range uint8(maxFrontPorts) {
		if (mask>>p)&1 == 0 {
			continue
		}
		out = append(out, soc.Egress{Port: p, SrcPort: srcPort, Frame: s.emitPortFrame(f, vid, untag, p, vlanEn, keep)})
	}
	return out
}

func (s *Switch) emitExplain(srcPort uint8, fromCPU bool, raw []byte, f *fabric.Frame, vid uint16, action fabric.Action, dropReason, trapReason string, memberMask uint16, out []soc.Egress) {
	tr := s.asic.Tracer()
	if !tr.Enabled(soc.TraceSwitch) {
		return
	}
	exp := fabric.Explain{
		Family:      "rtl8367",
		SrcPort:     srcPort,
		FromCPU:     fromCPU,
		DA:          fabric.FormatMAC(raw),
		SA:          "00:00:00:00:00:00",
		Classified:  vid,
		Action:      action,
		DropReason:  dropReason,
		TrapReason:  trapReason,
		MemberMask:  memberMask,
		EgressPorts: fabric.BuildEgressDecisions(out),
	}
	if len(raw) >= 12 {
		exp.SA = fabric.FormatMAC(raw[6:12])
	}
	if f != nil && f.Tagged {
		exp.OuterVID = f.TCI & 0x0FFF
	}
	exp.Emit(tr)
}

func (s *Switch) emitFloodExplain(srcPort uint8, fromCPU bool, f *fabric.Frame, vid uint16, trapReason string, mask uint16, out []soc.Egress) {
	act, dropReason := fabric.ActionFlood, ""
	if len(out) == 0 {
		act, dropReason = fabric.ActionDrop, "filtered"
	}
	s.emitExplain(srcPort, fromCPU, f.Raw, f, vid, act, dropReason, trapReason, mask, out)
}

// Ingress classifies a frame arriving on front chip port srcPort, learns its source MAC,
// and returns the resulting CPU/front-port egress actions.
func (s *Switch) Ingress(srcPort uint8, raw []byte) []soc.Egress {
	f, ok := fabric.ParseFrame(raw)
	if !ok || srcPort >= 16 || (s.frontMask>>srcPort)&1 == 0 {
		s.emitExplain(srcPort, false, raw, nil, 0, fabric.ActionDrop, "invalid-port-or-runt", "", 0, nil)
		return nil
	}
	if (s.asic.AdminEnabledMask()>>srcPort)&1 == 0 {
		s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "admin-disabled", "", 0, nil)
		return nil
	}
	s.asic.CountRX(srcPort, raw)
	da := [6]byte(f.Dst())
	sa := [6]byte(f.Src())

	if soc.IsControlFrame(raw) {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
		s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionTrap, "", "control-frame", 0, out)
		return out
	}

	isoMask := s.asic.PortIsolationMask(srcPort)
	vlanEn := s.asic.VLANEnabled()
	members := uint16(PortIsolationDefault)
	var untag, vid, scope uint16
	if vlanEn {
		var taggedVID bool
		vid, taggedVID = f.ClassifyVID(s.asic.PortPVID(srcPort))
		if !s.asic.PortAcceptFrameType(srcPort).AcceptsFrame(taggedVID) {
			s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "vlan-aft", "", 0, nil)
			return nil
		}
		var fid uint8
		var ivl bool
		members, untag, fid, ivl = s.asic.CVLANEntry(vid)
		if (s.asic.Regs[RegVLANIngress]>>srcPort)&1 != 0 && (members>>srcPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "vlan-igr-filter", "", 0, nil)
			return nil
		}
		if ivl {
			scope = vid
		} else {
			scope = uint16(fid)
		}
	}

	if !isMulticastMAC(sa) && sa != zeroMAC && sa != s.MAC {
		s.macTable[fdbKey{mac: sa, scope: scope}] = srcPort
	}

	cpuAllowed := (isoMask>>s.cpuPort)&1 != 0 && (!vlanEn || (members>>s.cpuPort)&1 != 0)
	if s.MAC != zeroMAC && bytes.Equal(da[:], s.MAC[:]) {
		if !cpuAllowed {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "filtered", "", 0, nil)
			return nil
		}
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)}}
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", "switch-mac", 0, out)
		return out
	}

	floodMask := s.activeFrontMask() & isoMask & members &^ (1 << srcPort)
	if da == broadcastMAC {
		var out []soc.Egress
		if cpuAllowed {
			out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)})
		}
		out = append(out, s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, false)...)
		s.emitFloodExplain(srcPort, false, &f, vid, "broadcast-trap", floodMask, out)
		return out
	}
	if isMulticastMAC(da) {
		out := s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, false)
		s.emitFloodExplain(srcPort, false, &f, vid, "", floodMask, out)
		return out
	}

	if dstPort, ok := s.macTable[fdbKey{mac: da, scope: scope}]; ok {
		if dstPort == srcPort {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "hairpin", "", 0, nil)
			return nil
		}
		// Admin-disabled learned destinations drop rather than flooding (matching rtl837x);
		// detached enabled destinations fall through to flood until LUT aging/flush is modeled.
		if (s.asic.AdminEnabledMask()>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "dst-admin-disabled", "", 0, nil)
			return nil
		}
		if (isoMask>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "port-isolation", "", 0, nil)
			return nil
		}
		if (members>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "filtered", "", 0, nil)
			return nil
		}
		if (floodMask>>dstPort)&1 != 0 {
			out := []soc.Egress{{Port: dstPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, dstPort, vlanEn, false)}}
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionForward, "", "", 1<<dstPort, out)
			return out
		}
	}
	out := s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, false)
	s.emitFloodExplain(srcPort, false, &f, vid, "", floodMask, out)
	return out
}

// CPUTX forwards a DW8051-originated frame honoring an optional 0x8899 v4 CPU tag.
func (s *Switch) CPUTX(raw []byte, tag soc.CPUTag, hasTag bool) []soc.Egress {
	f, ok := fabric.ParseFrame(raw)
	if !ok {
		s.emitExplain(s.cpuPort, true, raw, nil, 0, fabric.ActionDrop, "runt", "", 0, nil)
		return nil
	}
	s.asic.CountRX(s.cpuPort, raw)
	da := [6]byte(f.Dst())
	active := s.activeFrontMask()
	vlanEn := s.asic.VLANEnabled()
	keep := hasTag && tag.Flags&soc.CPUTagKeep != 0

	var members, untag, vid, scope uint16
	if vlanEn {
		var taggedVID bool
		vid, taggedVID = f.ClassifyVID(s.asic.PortPVID(s.cpuPort))
		var fid uint8
		var ivl bool
		members, untag, fid, ivl = s.asic.CVLANEntry(vid)
		if ivl {
			scope = vid
		} else {
			scope = uint16(fid)
		}

		if hasTag && !tag.Allow {
			target := tag.PortMask & active
			out := s.flood(s.cpuPort, target, &f, vid, untag, true, keep)
			s.emitFloodExplain(s.cpuPort, true, &f, vid, "", target, out)
			return out
		}
		if !s.asic.PortAcceptFrameType(s.cpuPort).AcceptsFrame(taggedVID) {
			s.emitExplain(s.cpuPort, true, raw, &f, 0, fabric.ActionDrop, "vlan-aft", "", 0, nil)
			return nil
		}
		limit := active & members
		if hasTag {
			limit &= tag.PortMask
		}
		if !isMulticastMAC(da) {
			if dstPort, ok := s.macTable[fdbKey{mac: da, scope: scope}]; ok && (limit>>dstPort)&1 != 0 {
				out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: s.emitPortFrame(&f, vid, untag, dstPort, true, keep)}}
				s.emitExplain(s.cpuPort, true, raw, &f, vid, fabric.ActionForward, "", "", 1<<dstPort, out)
				return out
			}
		}
		out := s.flood(s.cpuPort, limit, &f, vid, untag, true, keep)
		s.emitFloodExplain(s.cpuPort, true, &f, vid, "", limit, out)
		return out
	}

	if hasTag {
		allowed := tag.PortMask & active
		if tag.Allow && !isMulticastMAC(da) {
			if dstPort, ok := s.macTable[fdbKey{mac: da, scope: 0}]; ok && (allowed>>dstPort)&1 != 0 {
				out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: s.emitPortFrame(&f, 0, 0, dstPort, false, keep)}}
				s.emitExplain(s.cpuPort, true, raw, &f, 0, fabric.ActionForward, "", "", 1<<dstPort, out)
				return out
			}
		}
		out := s.flood(s.cpuPort, allowed, &f, 0, 0, false, keep)
		s.emitFloodExplain(s.cpuPort, true, &f, 0, "", allowed, out)
		return out
	}

	if !isMulticastMAC(da) {
		if dstPort, ok := s.macTable[fdbKey{mac: da, scope: 0}]; ok && (active>>dstPort)&1 != 0 {
			out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: s.emitPortFrame(&f, 0, 0, dstPort, false, keep)}}
			s.emitExplain(s.cpuPort, true, raw, &f, 0, fabric.ActionForward, "", "", 1<<dstPort, out)
			return out
		}
	}
	out := s.flood(s.cpuPort, active, &f, 0, 0, false, keep)
	s.emitFloodExplain(s.cpuPort, true, &f, 0, "", active, out)
	return out
}
