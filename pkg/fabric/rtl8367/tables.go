package rtl8367

import (
	"bytes"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Switch implements L2 MAC learning, aging, CPU trapping, and forwarding for RTL8367C / RTL8370B.
type Switch struct {
	asic      *ASIC
	MAC       [6]byte
	cpuPort   uint8
	frontMask uint16
	ageClock  fabric.AgeClock
}

// NewSwitch constructs a forwarding engine matching asic's chip port topology.
func NewSwitch(asic *ASIC) *Switch {
	chipID := asic.ChipID()
	return &Switch{
		asic:      asic,
		cpuPort:   CPUPortForChip(chipID),
		frontMask: FrontPortMask(chipID),
	}
}

// Reset clears forwarding-engine aging state while preserving switch identity and port topology.
func (s *Switch) Reset() {
	s.ageClock.Reset()
}

// AgeTick advances the 1 Hz L2 aging clock and expires dynamic LUT entries whose age reaches zero.
func (s *Switch) AgeTick() {
	if !s.ageClock.Step(s.asic.LUTAgingStepSeconds()) {
		return
	}
	a := s.asic
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if l2RecValid(rec) && l2KindOf(rec) == l2Unicast && !l2EntryStatic(rec) {
			rec[4] -= 1 << L2Word4AgeShift
			a.putL2(i, rec)
		}
	}
}

func (s *Switch) activeFrontMask() uint16 {
	return s.asic.AttachedFrontMask() & s.asic.AdminEnabledMask()
}

func (s *Switch) learn(srcPort uint8, sa [6]byte, vid uint16, fid uint8, ivl bool) (allow, trap bool, reason string) {
	if !fabric.IsLearnableSourceMAC(sa, s.MAC) {
		return true, false, ""
	}
	a := s.asic
	probe := EncodeL2Unicast(sa, vid, fid, ivl, srcPort, false, L2DefaultAge)
	idx := a.findL2(probe)
	if idx >= 0 {
		old := a.L2Table[idx]
		if l2EntrySABlock(old) {
			return false, false, "sa-block"
		}
		if l2EntryStatic(old) {
			return true, false, ""
		}
		if l2EntryPort(old) == srcPort {
			old[4] = (old[4] &^ L2Word4AgeMask) | (uint16(L2DefaultAge) << L2Word4AgeShift)
			a.putL2(idx, old)
			return true, false, ""
		}
	} else {
		idx = a.freeL2Slot()
	}
	if idx < 0 || a.PortLearnCount(srcPort) >= a.PortLearnLimit(srcPort) {
		switch a.LearnOverAction() {
		case fabric.LearnOverDrop:
			return false, false, "learn-limit"
		case fabric.LearnOverTrap:
			return false, true, "learn-limit"
		default:
			return true, false, ""
		}
	}
	a.putL2(idx, probe)
	return true, false, ""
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

	st := s.asic.STPState(srcPort)
	if st != fabric.STPForwarding {
		if fabric.IsBPDU(f.Dst()) {
			out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
			s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionTrap, "", "stp-bpdu", uint16(1)<<s.cpuPort, out)
			return out
		}
		if st != fabric.STPLearning {
			s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "stp-blocked", "", 0, nil)
			return nil
		}
	}

	var rma rmaResult
	if st == fabric.STPForwarding {
		rma = s.asic.evalRMA(&f)
		if rma.matched {
			switch rma.action {
			case fabric.RMATrap:
				out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
				s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionTrap, "", "rma", uint16(1)<<s.cpuPort, out)
				return out
			case fabric.RMADrop:
				s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "rma", "", 0, nil)
				return nil
			}
		}
	}

	isoMask := s.asic.PortIsolationMask(srcPort)
	if rma.matched && rma.portIsoLeaky {
		isoMask = PortIsolationDefault
	}
	vlanEn := s.asic.VLANEnabled()
	members := uint16(PortIsolationDefault)
	var untag, vid uint16
	var fid uint8
	var ivl bool
	if vlanEn {
		var taggedVID bool
		vid, taggedVID = f.ClassifyVID(s.asic.PortPVID(srcPort))
		if !s.asic.PortAcceptFrameType(srcPort).AcceptsFrame(taggedVID) {
			s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "vlan-aft", "", 0, nil)
			return nil
		}
		members, untag, fid, ivl = s.asic.CVLANEntry(vid)
		if rma.matched && rma.vlanLeaky {
			members = PortIsolationDefault
		} else if (s.asic.Regs[RegVLANIngress]>>srcPort)&1 != 0 && (members>>srcPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "vlan-igr-filter", "", 0, nil)
			return nil
		}
	}

	allow, trap, learnReason := s.learn(srcPort, sa, vid, fid, ivl)
	if trap {
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", learnReason, 0, out)
		return out
	}
	if !allow {
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, learnReason, "", 0, nil)
		return nil
	}
	if st == fabric.STPLearning {
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "stp-learning", "", 0, nil)
		return nil
	}

	cpuAllowed := (isoMask>>s.cpuPort)&1 != 0 && (!vlanEn || (members>>s.cpuPort)&1 != 0)
	if rma.matched && rma.action == fabric.RMAForwardNoCPU {
		cpuAllowed = false
	}
	if s.MAC != ([6]byte{}) && bytes.Equal(da[:], s.MAC[:]) {
		if !cpuAllowed {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "filtered", "", 0, nil)
			return nil
		}
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)}}
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", "switch-mac", 0, out)
		return out
	}

	fwdMask := s.asic.ForwardingMask()
	floodMask := s.activeFrontMask() & fwdMask & isoMask & members &^ (1 << srcPort)
	keep := rma.matched && rma.keepFormat
	if fabric.IsBroadcastMAC(da) {
		var out []soc.Egress
		if cpuAllowed {
			out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)})
		}
		out = append(out, s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, false)...)
		s.emitFloodExplain(srcPort, false, &f, vid, "broadcast-trap", floodMask, out)
		return out
	}
	if fabric.IsMulticastMAC(da) {
		var out []soc.Egress
		trapReason := ""
		if rma.matched && rma.action == fabric.RMAForward && cpuAllowed {
			out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, keep)})
			trapReason = "rma"
		}
		out = append(out, s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, keep)...)
		s.emitFloodExplain(srcPort, false, &f, vid, trapReason, floodMask, out)
		return out
	}

	if dstPort, blocked, found := s.lookupUnicast(da, vid, fid, ivl); found {
		if blocked {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "da-block", "", 0, nil)
			return nil
		}
		if dstPort == srcPort {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "hairpin", "", 0, nil)
			return nil
		}
		// Admin-disabled or non-forwarding learned destinations drop rather than flooding (matching rtl837x);
		// detached enabled destinations fall through to flood unless link-down force aging flushed them.
		if (s.asic.AdminEnabledMask()>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "dst-admin-disabled", "", 0, nil)
			return nil
		}
		if (fwdMask>>dstPort)&1 == 0 {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "dst-stp-blocked", "", 0, nil)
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

func (s *Switch) lookupUnicast(da [6]byte, vid uint16, fid uint8, ivl bool) (dstPort uint8, blocked, found bool) {
	rec, ok := s.asic.LookupL2Unicast(da, vid, fid, ivl)
	if !ok {
		return 0, false, false
	}
	if l2EntryDABlock(rec) {
		return 0, true, true
	}
	return l2EntryPort(rec), false, true
}

func (s *Switch) forwardOrFloodCPU(f *fabric.Frame, da [6]byte, vid uint16, fid uint8, ivl bool, untag uint16, vlanEn, keep, allowLookup bool, allowed uint16) []soc.Egress {
	if allowLookup && !fabric.IsMulticastMAC(da) {
		if dstPort, blocked, found := s.lookupUnicast(da, vid, fid, ivl); found {
			if blocked {
				s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "da-block", "", 0, nil)
				return nil
			}
			if (s.asic.ForwardingMask()>>dstPort)&1 == 0 {
				s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "dst-stp-blocked", "", 0, nil)
				return nil
			}
			if (allowed>>dstPort)&1 != 0 {
				out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: s.emitPortFrame(f, vid, untag, dstPort, vlanEn, keep)}}
				s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionForward, "", "", 1<<dstPort, out)
				return out
			}
		}
	}
	out := s.flood(s.cpuPort, allowed, f, vid, untag, vlanEn, keep)
	s.emitFloodExplain(s.cpuPort, true, f, vid, "", allowed, out)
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
	keep := hasTag && tag.Flags&soc.CPUTagKeep != 0

	if s.asic.VLANEnabled() {
		vid, taggedVID := f.ClassifyVID(s.asic.PortPVID(s.cpuPort))
		members, untag, fid, ivl := s.asic.CVLANEntry(vid)

		if hasTag && !tag.Allow {
			return s.forwardOrFloodCPU(&f, da, vid, fid, ivl, untag, true, keep, false, tag.PortMask&active)
		}
		if !s.asic.PortAcceptFrameType(s.cpuPort).AcceptsFrame(taggedVID) {
			s.emitExplain(s.cpuPort, true, raw, &f, 0, fabric.ActionDrop, "vlan-aft", "", 0, nil)
			return nil
		}
		limit := active & s.asic.ForwardingMask() & members
		if hasTag {
			limit &= tag.PortMask
		}
		return s.forwardOrFloodCPU(&f, da, vid, fid, ivl, untag, true, keep, true, limit)
	}

	allowed := active
	allowLookup := true
	if hasTag && !tag.Allow {
		allowed &= tag.PortMask
		allowLookup = false
	} else {
		allowed &= s.asic.ForwardingMask()
		if hasTag {
			allowed &= tag.PortMask
		}
	}
	return s.forwardOrFloodCPU(&f, da, 0, 0, false, 0, false, keep, allowLookup, allowed)
}
