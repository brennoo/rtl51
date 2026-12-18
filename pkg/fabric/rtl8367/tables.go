package rtl8367

import (
	"bytes"
	"fmt"
	"math/bits"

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
	rldp      fabric.RLDPState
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
	s.rldp.Reset()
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

// SwitchMAC returns the active switch MAC: the value programmed in SWITCH_MAC0..2
// (0x1209..0x120B) when non-zero, falling back to the configured s.MAC.
func (s *Switch) SwitchMAC() [6]byte {
	if s.asic != nil {
		if mac, ok := s.asic.SwitchMAC(); ok {
			return mac
		}
	}
	return s.MAC
}

func (s *Switch) learn(srcPort uint8, sa [6]byte, vid uint16, fid uint8, ivl bool) (allow, trap bool, reason string) {
	if !fabric.IsLearnableSourceMAC(sa, s.SwitchMAC()) {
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
		if oldPort := l2EntryPort(old); oldPort == srcPort || (a.TrunkOf(oldPort)>>srcPort)&1 != 0 {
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
	if s.rldpReceive(srcPort, &f) {
		s.emitExplain(srcPort, false, raw, &f, 0, fabric.ActionDrop, "rldp-probe", "", 0, nil)
		return nil
	}
	out := s.ingressForward(srcPort, raw, &f)
	if len(out) == 0 {
		s.asic.CountInDiscard(srcPort)
		return nil
	}
	return s.appendMirror(srcPort, raw, out)
}

func (s *Switch) appendMirror(srcPort uint8, raw []byte, out []soc.Egress) []soc.Egress {
	dstPort, rxMask, txMask := s.asic.MirrorConfig()
	if (rxMask | txMask) == 0 {
		return out
	}
	if !s.asic.isValidFrontPort(dstPort) ||
		(s.asic.AdminEnabledMask()>>dstPort)&1 == 0 ||
		(s.asic.AttachedFrontMask()>>dstPort)&1 == 0 {
		return out
	}
	// Physical RTL8367S silicon does not mirror frames trapped or destined solely to the CPU port.
	if len(out) == 1 && out[0].Port == s.cpuPort {
		return out
	}
	matched := (rxMask>>srcPort)&1 != 0
	if !matched && txMask != 0 {
		for _, eg := range out {
			if eg.Port < 16 && (txMask>>eg.Port)&1 != 0 {
				matched = true
				break
			}
		}
	}
	if !matched || dstPort == srcPort {
		return out
	}
	for _, eg := range out {
		if eg.Port == dstPort {
			return out
		}
	}
	return append(out, soc.Egress{Port: dstPort, SrcPort: srcPort, Frame: bytes.Clone(raw)})
}

func (s *Switch) ingressForward(srcPort uint8, raw []byte, fp *fabric.Frame) []soc.Egress {
	f := *fp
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

	proto := fabric.ClassifyIGMPMLD(&f)
	if proto != fabric.IGMPProtoNone {
		switch s.asic.IGMPAction(srcPort, proto) {
		case fabric.IGMPActionTrap:
			out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", "igmp", uint16(1)<<s.cpuPort, out)
			return out
		case fabric.IGMPActionDrop:
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "igmp", "", 0, nil)
			return nil
		case fabric.IGMPActionASIC:
			if s.asic != nil && s.asic.unsupported != nil {
				soc.ReportUnsupported(s.asic.unsupported, "rtl8367-igmp", fmt.Sprintf("igmp-asic-port-%d", srcPort), fmt.Sprintf("proto=%d", proto), s.asic.cpu)
			}
		}
	}

	cpuAllowed := (isoMask>>s.cpuPort)&1 != 0 && (!vlanEn || (members>>s.cpuPort)&1 != 0)
	if rma.matched && rma.action == fabric.RMAForwardNoCPU {
		cpuAllowed = false
	}
	if swMAC := s.SwitchMAC(); swMAC != ([6]byte{}) && bytes.Equal(da[:], swMAC[:]) {
		if !cpuAllowed {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "filtered", "", 0, nil)
			return nil
		}
		out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)}}
		s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", "switch-mac", 0, out)
		return out
	}

	groups := s.asic.LAGGroups()
	fwdMask := s.asic.ForwardingMask()
	policyMask := s.frontMask & s.asic.AdminEnabledMask() & fwdMask & isoMask & members &^ (1 << srcPort)
	floodBase := policyMask & s.asic.AttachedFrontMask()
	keep := rma.matched && rma.keepFormat
	if fabric.IsBroadcastMAC(da) {
		bcFlood := s.applyLAGFlood(srcPort, &f, groups[:], floodBase&s.asic.FloodMask(da))
		var out []soc.Egress
		if cpuAllowed {
			out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)})
		}
		out = append(out, s.flood(srcPort, bcFlood, &f, vid, untag, vlanEn, false)...)
		s.emitFloodExplain(srcPort, false, &f, vid, "broadcast-trap", bcFlood, out)
		return out
	}
	if fabric.IsMulticastMAC(da) {
		if rma.matched {
			floodMask := s.applyLAGFlood(srcPort, &f, groups[:], floodBase)
			var out []soc.Egress
			trapReason := ""
			if rma.action == fabric.RMAForward && cpuAllowed {
				out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, keep)})
				trapReason = "rma"
			}
			out = append(out, s.flood(srcPort, floodMask, &f, vid, untag, vlanEn, keep)...)
			s.emitFloodExplain(srcPort, false, &f, vid, trapReason, floodMask, out)
			return out
		}
		if mbr, found := s.lookupMulticast(&f, da, vid, fid, ivl); found {
			var out []soc.Egress
			if cpuAllowed && (mbr>>s.cpuPort)&1 != 0 {
				out = append(out, soc.Egress{Port: s.cpuPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, s.cpuPort, vlanEn, false)})
			}
			mcFlood := s.applyLAGFlood(srcPort, &f, groups[:], floodBase&mbr)
			out = append(out, s.flood(srcPort, mcFlood, &f, vid, untag, vlanEn, false)...)
			s.emitFloodExplain(srcPort, false, &f, vid, "", mcFlood, out)
			return out
		}
		if proto == fabric.IGMPProtoNone && !s.asic.IPMCAllowed(srcPort, &f, da) {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "ipmc-port-disabled", "", 0, nil)
			return nil
		}
		switch s.asic.UnknownMCBehavior(srcPort, da, f.Etype) {
		case UnknMCDrop, UnknMCDropExcludeRMA:
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "unkn-mc-drop", "", 0, nil)
			return nil
		case UnknMCTrap:
			out := []soc.Egress{{Port: s.cpuPort, SrcPort: srcPort, Frame: bytes.Clone(f.Raw)}}
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionTrap, "", "unkn-mc-trap", uint16(1)<<s.cpuPort, out)
			return out
		default: // UnknMCFlood
			umcFlood := s.applyLAGFlood(srcPort, &f, groups[:], floodBase&s.asic.FloodMask(da))
			out := s.flood(srcPort, umcFlood, &f, vid, untag, vlanEn, false)
			s.emitFloodExplain(srcPort, false, &f, vid, "", umcFlood, out)
			return out
		}
	}

	if dstPort, blocked, found := s.lookupUnicast(da, vid, fid, ivl); found {
		if blocked {
			s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionDrop, "da-block", "", 0, nil)
			return nil
		}
		if dstTrunk := s.asic.TrunkOf(dstPort); dstTrunk != 0 {
			if out, handled := s.forwardUnicastTrunk(srcPort, false, &f, vid, untag, vlanEn, false, groups[:], dstPort, dstTrunk, policyMask, floodBase); handled {
				return out
			}
		} else {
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
			if (floodBase>>dstPort)&1 != 0 {
				out := []soc.Egress{{Port: dstPort, SrcPort: srcPort, Frame: s.emitPortFrame(&f, vid, untag, dstPort, vlanEn, false)}}
				s.emitExplain(srcPort, false, raw, &f, vid, fabric.ActionForward, "", "", 1<<dstPort, out)
				return out
			}
		}
	}
	uucFlood := s.applyLAGFlood(srcPort, &f, groups[:], floodBase&s.asic.FloodMask(da))
	out := s.flood(srcPort, uucFlood, &f, vid, untag, vlanEn, false)
	s.emitFloodExplain(srcPort, false, &f, vid, "", uucFlood, out)
	return out
}

func (s *Switch) applyLAGFlood(srcPort uint8, f *fabric.Frame, groups []fabric.LAGGroup, mask uint16) uint16 {
	return fabric.ApplyLAG(srcPort, f, groups, mask, mask, mask)
}

func (s *Switch) lookupMulticast(f *fabric.Frame, da [6]byte, vid uint16, fid uint8, ivl bool) (uint16, bool) {
	if !fabric.IsMulticastMAC(da) || fabric.IsBroadcastMAC(da) {
		return 0, false
	}
	if f.Etype == 0x0800 && len(f.Body) >= 22 && fabric.IsIPv4MulticastMAC(da[:]) {
		// Per RFC 791 §3.1, IPv4 options (e.g., Router Alert) follow byte 20, so SIP/DIP stay at l3[12:16]/[16:20].
		l3 := f.Body[2:]
		if ihl := int(l3[0]&0x0F) * 4; l3[0]>>4 == 4 && ihl >= 20 && len(l3) >= ihl {
			sip := [4]byte(l3[12:16])
			dip := [4]byte(l3[16:20])
			if rec, ok := s.asic.LookupIPMCv4(sip, dip); ok {
				return l2McastMask(rec), true
			}
		}
	}
	if rec, ok := s.asic.LookupL2Multicast(da, vid, fid, ivl); ok {
		return l2McastMask(rec), true
	}
	return 0, false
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

func (s *Switch) forwardUnicastTrunk(
	srcPort uint8, fromCPU bool, f *fabric.Frame, vid, untag uint16, vlanEn, keep bool,
	groups []fabric.LAGGroup, dstPort uint8, dstTrunk, policyMask, liveMask uint16,
) ([]soc.Egress, bool) {
	if !fromCPU && (dstTrunk>>srcPort)&1 != 0 {
		s.emitExplain(srcPort, fromCPU, f.Raw, f, vid, fabric.ActionDrop, "hairpin", "", 0, nil)
		return nil, true
	}
	if dstTrunk&policyMask == 0 {
		s.emitExplain(srcPort, fromCPU, f.Raw, f, vid, fabric.ActionDrop, "lag-no-member", "", 0, nil)
		return nil, true
	}
	picked := fabric.ApplyLAG(srcPort, f, groups, uint16(1)<<dstPort, liveMask, liveMask)
	if picked == 0 {
		// Policy-eligible trunk members exist but all are detached: fall through to flood,
		// matching the non-trunk detached-destination fallback.
		return nil, false
	}
	egPort := uint8(bits.TrailingZeros16(picked))
	out := []soc.Egress{{Port: egPort, SrcPort: srcPort, Frame: s.emitPortFrame(f, vid, untag, egPort, vlanEn, keep)}}
	s.emitExplain(srcPort, fromCPU, f.Raw, f, vid, fabric.ActionForward, "", "", picked, out)
	return out, true
}

func (s *Switch) forwardOrFloodCPU(f *fabric.Frame, da [6]byte, vid uint16, fid uint8, ivl bool, untag uint16, vlanEn, keep, allowLookup bool, policyAllowed uint16) []soc.Egress {
	groups := s.asic.LAGGroups()
	liveAllowed := policyAllowed & s.asic.AttachedFrontMask()
	if allowLookup && !fabric.IsMulticastMAC(da) {
		if dstPort, blocked, found := s.lookupUnicast(da, vid, fid, ivl); found {
			if blocked {
				s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "da-block", "", 0, nil)
				return nil
			}
			if dstTrunk := s.asic.TrunkOf(dstPort); dstTrunk != 0 {
				if out, handled := s.forwardUnicastTrunk(s.cpuPort, true, f, vid, untag, vlanEn, keep, groups[:], dstPort, dstTrunk, policyAllowed, liveAllowed); handled {
					return out
				}
			} else {
				if (s.asic.ForwardingMask()>>dstPort)&1 == 0 {
					s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "dst-stp-blocked", "", 0, nil)
					return nil
				}
				if (liveAllowed>>dstPort)&1 != 0 {
					out := []soc.Egress{{Port: dstPort, SrcPort: s.cpuPort, Frame: s.emitPortFrame(f, vid, untag, dstPort, vlanEn, keep)}}
					s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionForward, "", "", 1<<dstPort, out)
					return out
				}
			}
		}
	}
	floodMask := liveAllowed
	if allowLookup {
		if fabric.IsMulticastMAC(da) && !fabric.IsBroadcastMAC(da) {
			if s.asic.evalRMA(f).matched {
				floodMask = s.applyLAGFlood(s.cpuPort, f, groups[:], liveAllowed)
			} else if mbr, found := s.lookupMulticast(f, da, vid, fid, ivl); found {
				floodMask = s.applyLAGFlood(s.cpuPort, f, groups[:], liveAllowed&mbr)
			} else {
				switch s.asic.UnknownMCBehavior(s.cpuPort, da, f.Etype) {
				case UnknMCDrop, UnknMCDropExcludeRMA:
					s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "unkn-mc-drop", "", 0, nil)
					return nil
				case UnknMCTrap:
					s.emitExplain(s.cpuPort, true, f.Raw, f, vid, fabric.ActionDrop, "unkn-mc-trap", "", 0, nil)
					return nil
				}
				floodMask = s.applyLAGFlood(s.cpuPort, f, groups[:], liveAllowed&s.asic.FloodMask(da))
			}
		} else {
			floodMask = s.applyLAGFlood(s.cpuPort, f, groups[:], liveAllowed&s.asic.FloodMask(da))
		}
	}
	out := s.flood(s.cpuPort, floodMask, f, vid, untag, vlanEn, keep)
	s.emitFloodExplain(s.cpuPort, true, f, vid, "", floodMask, out)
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
	out := s.cpuTXForward(raw, &f, tag, hasTag)
	if len(out) == 0 {
		s.asic.CountInDiscard(s.cpuPort)
		return nil
	}
	return s.appendMirror(s.cpuPort, raw, out)
}

func (s *Switch) cpuTXForward(raw []byte, f *fabric.Frame, tag soc.CPUTag, hasTag bool) []soc.Egress {
	da := [6]byte(f.Dst())
	adminFront := s.frontMask & s.asic.AdminEnabledMask()
	keep := hasTag && tag.Flags&soc.CPUTagKeep != 0

	if s.asic.VLANEnabled() {
		vid, taggedVID := f.ClassifyVID(s.asic.PortPVID(s.cpuPort))
		members, untag, fid, ivl := s.asic.CVLANEntry(vid)

		if hasTag && !tag.Allow {
			return s.forwardOrFloodCPU(f, da, vid, fid, ivl, untag, true, keep, false, tag.PortMask&adminFront)
		}
		if !s.asic.PortAcceptFrameType(s.cpuPort).AcceptsFrame(taggedVID) {
			s.emitExplain(s.cpuPort, true, raw, f, 0, fabric.ActionDrop, "vlan-aft", "", 0, nil)
			return nil
		}
		limit := adminFront & s.asic.ForwardingMask() & members
		if hasTag {
			limit &= tag.PortMask
		}
		return s.forwardOrFloodCPU(f, da, vid, fid, ivl, untag, true, keep, true, limit)
	}

	allowed := adminFront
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
	return s.forwardOrFloodCPU(f, da, 0, 0, false, 0, false, keep, allowLookup, allowed)
}
