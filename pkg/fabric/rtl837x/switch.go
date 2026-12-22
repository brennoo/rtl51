package rtl837x

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Forwarding registers (addresses and fields from the RTL8373 SDK register map; facts only).
const (
	RegRLDPCtrl           = regmap.RTL837xRLDPCtrl     // bit 0: RLDP_EN
	RegRLDPTimeCtrl       = regmap.RTL837xRLDPTimeCtrl // bits 15:0: check period, ms
	RegRLDPMagic0         = regmap.RTL837xRLDPMagic0
	RegRLDPMagic1         = regmap.RTL837xRLDPMagic1
	RegRLDPLoopedState    = regmap.RTL837xRLDPLoopedState // LOOPED_STATE, 1 bit/port
	RegACLActCtrl         = regmap.RTL837xACLActCtrl      // + 4*rule; bit 5: FWD
	RegVLANPortAFT        = regmap.RTL837xVLANPortAFT     // accepted frame type, 2 bits/port: 0 all, 1 tagged, 2 untagged/priority
	RegVLANCtrl           = regmap.RTL837xVLANCtrl        // bit 2: CVLAN_FILTER, bit 0: VID0_TYPE
	RegVLANPortIgrFltr    = regmap.RTL837xVLANPortIgrFltr // ingress filter, 1 bit/port
	RegVLANPortPVID       = regmap.RTL837xVLANPortPVID    // + 4*(port>>1); even ports bits 11:0, odd ports 23:12
	RegRMACtrl00          = regmap.RTL837xRMACtrl00       // RMA_OP_CTRL_xx, action in bits 5:4
	RegRMACtrlCDP         = regmap.RTL837xRMACtrlCDP
	RegRMACtrlCSSTP       = regmap.RTL837xRMACtrlCSSTP
	RegRMACtrlLLDP        = regmap.RTL837xRMACtrlLLDP
	RegRMACfg             = regmap.RTL837xRMACfg         // bit 3: LLDP_EN
	RegTrkMbrCtrl         = regmap.RTL837xTrkMbrCtrl     // TRK_MBR_CTRL + 4*group (4 groups), member chip ports
	RegTrkHashCtrl        = regmap.RTL837xTrkHashCtrl    // TRK_HASH_CTRL + 4*group, bits 6:0: SPA SMAC DMAC SIP DIP SPORT DPORT
	RegL2PortLimitAct     = regmap.RTL837xL2PortLimitAct // bits 1:0: over-limit action (0=forward, 1=drop, 2=trap to CPU) [SDK/C6_RF@0x04DCE5]
	RegPortIsolation      = regmap.RTL837xPortIsolation  // + 4*port, allowed egress ports
	RegIGMPPortCtrl       = regmap.RTL837xIGMPPortCtrl   // + 4*port, 2-bit ops: IGMPv1/v2/v3 at 0/2/4, MLDv1/v2 at 6/8
	RegMSTPState          = regmap.RTL837xMSTPState      // + 4*msti (MSTI 0..15), 2 bits/port
	RegL2Ctrl             = regmap.RTL837xL2Ctrl         // bit 3: LUT_IPMC_HASH, bit 4: LINKDOWN_AGEOUT (active-low)
	RegL2AgeCtrl          = regmap.RTL837xL2AgeCtrl      // bits 15:0: AGE_UNIT
	RegL2PortAgeCtrl      = regmap.RTL837xL2PortAgeCtrl  // DIS_AGE, 1 bit/port
	RegL2UnknUCFloodMsk   = regmap.RTL837xL2UnknUCFloodMsk
	RegL2UnknMCFloodMsk   = regmap.RTL837xL2UnknMCFloodMsk
	RegIPv4UnknMCFloodMsk = regmap.RTL837xIPv4UnknMCFloodMsk
	RegIPv6UnknMCFloodMsk = regmap.RTL837xIPv6UnknMCFloodMsk
	RegL2BCFloodMsk       = regmap.RTL837xL2BCFloodMsk
	RegL2PortLearnLimit   = regmap.RTL837xL2PortLearnLimit // + 4*port
)

const (
	aclRuleLACP = 58             // vendor ACL rule trapping DA 01:80:C2:00:00:02 + EtherType 0x8809 [PROBE]
	aclRuleBPDU = 60             // vendor ACL rule trapping BPDU DA 01:80:C2:00:00:00 when STP is enabled [PROBE]
	cpuTagKeep  = soc.CPUTagKeep // CPU TX flags: KEEP
	cpuMask     = uint16(1) << CPUPort
	allPorts    = uint16(0x3FF)
	frontPorts  = allPorts &^ cpuMask

	trkGroups = 4
)

// Hardware trap reason codes from RTL8373 SDK dal_rtl8373_hsb.c.
const (
	TrapReasonFwd  uint8 = 0x00
	TrapReasonIGMP uint8 = 0x16
	TrapReasonRMA  uint8 = 0x1F
	TrapReasonACL  uint8 = 0x27
	TrapReasonLLDP uint8 = 0x37
)

var bcastDA = []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

// CPUTag is the 0x8899 protocol-4 tag on CPU TX: 88 99 | 04 | reason | flags | port word, big-endian [K][RP].
type CPUTag = soc.CPUTag

// Egress is one frame leaving the switch on chip port Port. CPUPort frames go to
// NIC.InjectRXFrameWithReason(Frame, SrcPort, Reason), which adds the RX descriptor and 0x8899 tag.
type Egress = soc.Egress

// Switch is the RTL837x forwarding engine; all forwarding state lives in the ASIC's registers and tables.
// It reads Regs directly (ReadReg hooks take the NIC lock) and must run serialised with the CPU.
type Switch struct {
	MAC      [6]byte // switch MAC: RLDP probe SA
	asic     *ASIC
	ageClock fabric.AgeClock  // AgeTick calls since the last aging pass
	rldp     fabric.RLDPState // 1 Hz RLDP check timer and looped-port accumulator
}

// NewSwitch creates a forwarding engine over asic's tables and registers.
func NewSwitch(asic *ASIC) *Switch {
	return &Switch{asic: asic}
}

// Reset clears volatile forwarding-engine timer and RLDP loop-detection state.
func (s *Switch) Reset() {
	s.ageClock.Reset()
	s.rldp.Reset()
}

func (s *Switch) reg(r uint16) uint32 { return s.asic.Regs[r] }

func (s *Switch) ports() uint16 { return ChipPortMask(s.asic.Regs[RegModelNameInfo]) }

func (s *Switch) activePorts() uint16 { return s.ports() & s.asic.AdminEnabledMask() }

func (s *Switch) vlan(vid uint16) (members, untag uint16) {
	v := s.asic.VLANTable[vid&0x0FFF]
	return uint16(v & 0x3FF), uint16(v>>10) & 0x3FF
}

func (s *Switch) vlanMSTI(vid uint16) uint8 {
	return uint8((s.asic.VLANTable[vid&0x0FFF] >> 20) & 0x0F)
}

func (s *Switch) vlanLearning(vid uint16) (fid uint8, ivl bool) {
	v := s.asic.VLANTable[vid&0x0FFF]
	return uint8((v >> 20) & 0x0F), v&regmap.RTL837xVLANTableIVLBit != 0
}

// stpState reads MSTI msti (0..15); the CPU always forwards (firmware leaves its bits 00) [PROBE].
func (s *Switch) stpState(p, msti uint8) fabric.STPState {
	if p == CPUPort {
		return fabric.STPForwarding
	}
	return fabric.STPState(s.reg(RegMSTPState+4*uint16(msti&0x0F)) >> (2 * p) & 3)
}

func (s *Switch) forwardingMask(msti uint8) uint16 {
	m := cpuMask
	for q := range uint8(CPUPort) {
		if s.stpState(q, msti) == fabric.STPForwarding {
			m |= 1 << q
		}
	}
	return m
}

func (s *Switch) portLinkSpeed(port uint8) uint32 {
	if port >= 8 {
		return (s.reg(RegLinks89) >> (4 * uint32(port-8))) & 0xF
	}
	return (s.reg(RegLinks) >> (4 * uint32(port))) & 0xF
}

func (s *Switch) portMaxLenLimit(port uint8) (limit int, includeTag bool) {
	cfg := s.reg(RegMACL2PortMaxLen + (uint16(port) << 8))
	includeTag = cfg&regmap.RTL837xMACL2PortMaxLenTagIncBit != 0
	spd := s.portLinkSpeed(port)
	if spd == linkSpeed10M || spd == linkSpeed100M {
		limit = int(cfg & regmap.RTL837xMACL2PortMaxLenMask)
	} else {
		limit = int((cfg >> regmap.RTL837xMACL2PortMaxLenGigaShift) & regmap.RTL837xMACL2PortMaxLenMask)
	}
	return limit, includeTag
}

func (s *Switch) exceedsPortMaxLen(port uint8, rawLen int, tagged bool) bool {
	limit, includeTag := s.portMaxLenLimit(port)
	wireLen := rawLen + ethFCSLen
	if tagged && !includeTag {
		wireLen -= 4
	}
	return wireLen > limit
}

func (s *Switch) emitExplain(srcPort uint8, raw []byte, f *fabric.Frame, vid, memberMask uint16, action fabric.Action, dropReason, trapReason string, out []Egress) {
	tr := s.asic.Tracer()
	if !tr.Enabled(soc.TraceSwitch) {
		return
	}
	exp := fabric.Explain{
		Family:      "rtl837x",
		SrcPort:     srcPort,
		FromCPU:     srcPort == CPUPort,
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

// Ingress switches a frame received on a front chip port and returns the frames that leave the switch.
func (s *Switch) Ingress(port uint8, raw []byte) []Egress {
	f, ok := fabric.ParseFrame(raw)
	if !ok || port == CPUPort || s.activePorts()>>port&1 == 0 {
		s.emitExplain(port, raw, nil, 0, 0, fabric.ActionDrop, "inactive-or-runt", "", nil)
		return nil
	}
	if s.exceedsPortMaxLen(port, len(raw), f.Tagged) {
		s.asic.CountInDiscard(port)
		s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "oversize", "", nil)
		return nil
	}
	s.asic.CountRX(port, raw)
	if s.rldpReceive(port, &f) {
		s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "rldp-probe", "", nil)
		return nil
	}
	out := s.ingressForward(port, raw, &f)
	if len(out) == 0 {
		s.asic.CountInDiscard(port)
	}
	return out
}

func (s *Switch) ingressForward(port uint8, raw []byte, fp *fabric.Frame) []Egress {
	f := *fp
	earlyVID, _ := s.frameVID(port, &f)
	st := s.stpState(port, s.vlanMSTI(earlyVID))
	if st != fabric.STPForwarding {
		// Only BPDUs get past a port that isn't forwarding; LACP and the rest drop [RP measured][RS].
		if fabric.IsBPDU(f.Dst()) {
			var out []Egress
			if s.aclRuleForwardActive(aclRuleBPDU) {
				out = s.trapToPort(&f, port, CPUPort, TrapReasonACL)
			} else {
				out = s.trap(&f, port, TrapReasonRMA)
			}
			if len(out) == 0 {
				s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "ext-cpu-drop", "", nil)
				return nil
			}
			s.emitExplain(port, raw, &f, 0, uint16(1)<<out[0].Port, fabric.ActionTrap, "", "stp-bpdu", out)
			return out
		}
		if st != fabric.STPLearning {
			s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "stp-blocked", "", nil)
			return nil
		}
	}
	limit := allPorts
	if st == fabric.STPForwarding {
		act, reason, isACL := s.rmaAction(&f)
		switch act {
		case fabric.RMATrap:
			var out []Egress
			if isACL {
				out = s.trapToPort(&f, port, CPUPort, reason)
			} else {
				out = s.trap(&f, port, reason)
			}
			if len(out) == 0 {
				s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "ext-cpu-drop", "", nil)
				return nil
			}
			s.emitExplain(port, raw, &f, 0, uint16(1)<<out[0].Port, fabric.ActionTrap, "", "rma", out)
			return out
		case fabric.RMADrop:
			s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "rma", "", nil)
			return nil
		case fabric.RMAForwardNoCPU:
			limit &^= cpuMask
		}
	}
	vid, ok := s.classify(port, &f, true)
	if !ok {
		s.emitExplain(port, raw, &f, 0, 0, fabric.ActionDrop, "vlan-aft-or-igr-filter", "", nil)
		return nil
	}
	allow, trap := s.learn(port, &f, vid)
	if trap {
		out := s.trap(&f, port, TrapReasonFwd)
		if len(out) == 0 {
			s.emitExplain(port, raw, &f, vid, 0, fabric.ActionDrop, "learn-limit-cpu-drop", "", nil)
			return nil
		}
		s.emitExplain(port, raw, &f, vid, uint16(1)<<out[0].Port, fabric.ActionTrap, "", "learn-limit", out)
		return out
	}
	if !allow {
		s.emitExplain(port, raw, &f, vid, 0, fabric.ActionDrop, "learn-limit", "", nil)
		return nil
	}
	if st == fabric.STPLearning {
		s.emitExplain(port, raw, &f, vid, 0, fabric.ActionDrop, "stp-learning", "", nil)
		return nil
	}
	return s.forward(port, &f, vid, limit, false)
}

// CPUTX switches a CPU TX frame; hasTag says the NIC stripped a 0x8899 tag. ALLOW=0 goes to exactly PortMask,
// unfiltered. ALLOW=1 and untagged frames enter on port 9 with no learning, ingress filter or isolation [RS];
// firmware never sets port 9's isolation mask [PROBE]. EFID, PRI, VSEL and LEARN_DIS are ignored.
func (s *Switch) CPUTX(raw []byte, tag CPUTag, hasTag bool) []Egress {
	f, ok := fabric.ParseFrame(raw)
	if !ok {
		s.emitExplain(CPUPort, raw, nil, 0, 0, fabric.ActionDrop, "runt", "", nil)
		return nil
	}
	if s.exceedsPortMaxLen(CPUPort, len(raw), f.Tagged) {
		s.asic.CountInDiscard(CPUPort)
		s.emitExplain(CPUPort, raw, &f, 0, 0, fabric.ActionDrop, "oversize", "", nil)
		return nil
	}
	s.asic.CountRX(CPUPort, raw)
	out := s.cpuTXForward(raw, &f, tag, hasTag)
	if len(out) == 0 {
		s.asic.CountInDiscard(CPUPort)
	}
	return out
}

func (s *Switch) cpuTXForward(raw []byte, fp *fabric.Frame, tag CPUTag, hasTag bool) []Egress {
	f := *fp
	keep := hasTag && tag.Flags&cpuTagKeep != 0
	if hasTag && !tag.Allow {
		vid, _ := s.frameVID(CPUPort, &f)
		target := tag.PortMask & s.activePorts() &^ cpuMask
		out := s.emit(&f, vid, target, CPUPort, keep)
		act, dropReason := fabric.ActionForward, ""
		if len(out) == 0 {
			act, dropReason = fabric.ActionDrop, "cpu-tag-mask-empty"
		}
		s.emitExplain(CPUPort, raw, &f, vid, target, act, dropReason, "", out)
		return out
	}
	vid, ok := s.classify(CPUPort, &f, false)
	if !ok {
		s.emitExplain(CPUPort, raw, &f, 0, 0, fabric.ActionDrop, "vlan-aft", "", nil)
		return nil
	}
	limit := allPorts
	if hasTag {
		limit = tag.PortMask
	}
	return s.forward(CPUPort, &f, vid, limit, keep)
}

// AgeTick is one tick of the emulated 1 Hz clock. Every AGE_UNIT ticks, dynamic entries on
// ports without DIS_AGE lose an age step and die at 0 (assumed Realtek convention; AGE_UNIT 0 disables aging).
func (s *Switch) AgeTick() {
	if !s.ageClock.Step(s.reg(RegL2AgeCtrl) & 0xFFFF) {
		return
	}
	a := s.asic
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if p, ok := l2LearnPort(rec); ok && s.reg(RegL2PortAgeCtrl)>>p&1 == 0 {
			rec[2] -= 1 << 2
			a.putL2(i, rec)
		}
	}
}

// trapToPort delivers a trapped frame to dstPort in its ingress tag format (adding an external
// CPU tag when dstPort is a front port and EXT_CPUTAG_EN is enabled), or drops if invalid/0xF.
func (s *Switch) trapToPort(f *fabric.Frame, srcPort, dstPort, reason uint8) []Egress {
	if dstPort == CPUPort {
		return []Egress{{Port: CPUPort, SrcPort: srcPort, Reason: reason, Frame: bytes.Clone(f.Raw)}}
	}
	if dstPort >= CPUPort || s.activePorts()>>dstPort&1 == 0 {
		return nil
	}
	frame := bytes.Clone(f.Raw)
	tagCtrl := s.reg(RegCPUTagCtrl)
	extMode := (tagCtrl >> regmap.RTL837xCPUTagExtInsertShift) & regmap.RTL837xCPUTagInsertMask
	if tagCtrl&regmap.RTL837xCPUTagExtEnBit != 0 &&
		(extMode == regmap.RTL837xCPUTagInsertAll || (extMode == regmap.RTL837xCPUTagInsertTrap && reason != 0)) {
		frame = soc.FormatCPUTaggedFrameWithReason(frame, reason, 0, uint16(srcPort))
	}
	return []Egress{{Port: dstPort, SrcPort: srcPort, Reason: reason, Frame: frame}}
}

// trap routes a trapped frame to the port named in RegExtCPUCtrl (0x6724), dropping on 0xF.
func (s *Switch) trap(f *fabric.Frame, p, reason uint8) []Egress {
	target := uint8(s.reg(RegExtCPUCtrl) & regmap.RTL837xExtCPUPortMask)
	return s.trapToPort(f, p, target, reason)
}

// trapIGMP routes trapped IGMP/MLD frames per RegIGMPTrapCtrl (0x50BC) CPU_PMSK bits [17:16].
func (s *Switch) trapIGMP(f *fabric.Frame, p uint8) []Egress {
	ctrl := s.reg(RegIGMPTrapCtrl)
	var out []Egress
	if ctrl&regmap.RTL837xIGMPTrapIntCPUBit != 0 {
		out = append(out, s.trapToPort(f, p, CPUPort, TrapReasonIGMP)...)
	}
	if ctrl&regmap.RTL837xIGMPTrapExtCPUBit != 0 {
		extTarget := uint8(s.reg(RegExtCPUCtrl) & regmap.RTL837xExtCPUPortMask)
		if extTarget != CPUPort || ctrl&regmap.RTL837xIGMPTrapIntCPUBit == 0 {
			out = append(out, s.trapToPort(f, p, extTarget, TrapReasonIGMP)...)
		}
	}
	return out
}

// RMARegForIndex maps 01:80:C2:00:00:xx to its RMA_OP_CTRL register [SDK dal_rtl8373_asicRma_set].
func RMARegForIndex(xx byte) (uint16, bool) {
	var n uint16
	switch {
	case xx <= 0x03:
		n = uint16(xx)
	case xx == 0x08:
		n = 0x05
	case xx == 0x0D:
		n = 0x06
	case xx == 0x0E:
		n = 0x07
	case xx <= 0x0F:
		n = 0x04
	case xx <= 0x12:
		n = 0x08 + uint16(xx-0x10)
	case xx == 0x18:
		n = 0x0C
	case xx == 0x1A:
		n = 0x0D
	case xx <= 0x1F:
		n = 0x0B
	case xx <= 0x21:
		n = 0x0E + uint16(xx-0x20)
	case xx <= 0x2F:
		n = 0x10
	default:
		return 0, false
	}
	return RegRMACtrl00 + 4*n, true
}

// aclRuleForwardActive reports whether an OEM vendor ACL rule shortcut (rule 58 LACP or rule 60 BPDU)
// has FWD_CTRL_BIT (bit 5) enabled without NOT (bit 8), reserved bits, or unrelated action flags.
// Indirect ACL rule/action SRAM tables are unmodeled; OEM writes 0x24 (FWD|PRI) when active and
// 0xFF (FILTER_ENACT_ALL_MASK) when cleared/deleted (dal_rtl8373_acl.c).
func (s *Switch) aclRuleForwardActive(rule uint16) bool {
	v := s.reg(RegACLActCtrl + 4*rule)
	return v&^uint32(0x24) == 0 && v&(1<<5) != 0
}

// rmaAction returns the RMA_OP_CTRL action (bits 5:4), trap reason code, and whether an OEM ACL rule matched.
func (s *Switch) rmaAction(f *fabric.Frame) (fabric.RMAAction, uint8, bool) {
	dst := f.Dst()
	kind, idx := fabric.ClassifyRMA(dst)
	var r uint16
	reason := TrapReasonRMA
	switch kind {
	case fabric.RMAReserved:
		// Vendor firmware traps BPDU via ACL rule 60 when STP is enabled, and LACP via ACL rule 58 [PROBE].
		if idx == 0x00 && s.aclRuleForwardActive(aclRuleBPDU) {
			return fabric.RMATrap, TrapReasonACL, true
		}
		if idx == 0x02 && f.Etype == 0x8809 && s.aclRuleForwardActive(aclRuleLACP) {
			return fabric.RMATrap, TrapReasonACL, true
		}
		n, ok := RMARegForIndex(idx)
		if !ok {
			return fabric.RMAForward, TrapReasonFwd, false
		}
		r = n
		if f.Etype == 0x88CC && s.reg(RegRMACfg)&(1<<3) != 0 {
			r = RegRMACtrlLLDP // LLDP_EN: LLDP picked by EtherType (assumed)
			reason = TrapReasonLLDP
		}
	case fabric.RMACDP:
		r = RegRMACtrlCDP
	case fabric.RMACSSTP:
		r = RegRMACtrlCSSTP
	default:
		return fabric.RMAForward, TrapReasonFwd, false
	}
	return fabric.RMAAction(s.reg(r) >> 4 & 3), reason, false
}

// frameVID classifies the VID: a tag's nonzero VID (or VID 0 when VID0_TYPE=1), else the port's PVID [SDK][RP].
func (s *Switch) frameVID(p uint8, f *fabric.Frame) (vid uint16, tagged bool) {
	pvid := uint16(s.reg(RegVLANPortPVID+4*uint16(p>>1)) >> (12 * (p & 1)))
	vid0AsTagged := s.reg(RegVLANCtrl)&regmap.RTL837xVLANCtrlVID0TypeBit != 0
	return f.ClassifyVIDWithVID0(pvid, vid0AsTagged)
}

// classify picks the VID and applies the accepted frame type and, with filter, the ingress filter.
func (s *Switch) classify(p uint8, f *fabric.Frame, filter bool) (uint16, bool) {
	vid, tagged := s.frameVID(p, f)
	aft := fabric.AcceptFrameType(s.reg(RegVLANPortAFT) >> (2 * p) & 3)
	if !aft.AcceptsFrame(tagged) {
		return 0, false
	}
	if filter && s.reg(RegVLANCtrl)&(1<<2) != 0 && s.reg(RegVLANPortIgrFltr)>>p&1 != 0 {
		if members, _ := s.vlan(vid); members>>p&1 == 0 {
			return 0, false
		}
	}
	return vid, true
}

// learn upserts (SA, VID/FID) -> p with age 7, never over a static entry [RS] and never for the switch's
// own MAC (so a looped CPU frame can't hijack unicast traffic away from CPUPort). When the port's learn
// limit or full SRAM+CAM prevents learning, RegL2PortLimitAct[1:0] selects forward (0), drop (1), or trap (2).
func (s *Switch) learn(p uint8, f *fabric.Frame, vid uint16) (allow, trap bool) {
	sa := [6]byte(f.Src())
	if !fabric.IsLearnableSourceMAC(sa, s.MAC) {
		return true, false
	}
	a := s.asic
	fid, ivl := s.vlanLearning(vid)
	rec := encodeL2UnicastScoped(sa, vid, fid, ivl, p, false, 7)
	idx := a.findL2(rec[0], rec[1])
	if idx >= 0 {
		old := a.L2Table[idx]
		if l2KindOf(old) != l2Unicast || (old[2]>>16)&1 != 0 {
			return true, false
		}
		if q := l2EntryPort(old); q == p || s.trunkOf(q)>>p&1 != 0 {
			// Refresh the age; a move within one trunk keeps the entry where it is [assumed].
			a.putL2(idx, encodeL2UnicastScoped(sa, vid, fid, ivl, q, false, 7))
			return true, false
		}
	} else {
		idx = a.freeL2SlotFor(rec[0], rec[1])
	}
	if idx < 0 || s.reg(RegL2PortLearnCnt+4*uint16(p))&0x1FFF >= s.reg(RegL2PortLearnLimit+4*uint16(p))&0x1FFF {
		switch s.reg(RegL2PortLimitAct) & regmap.RTL837xL2LimitActMask {
		case regmap.RTL837xL2LimitActForward:
			return true, false
		case regmap.RTL837xL2LimitActTrap:
			return false, true
		default:
			return false, false
		}
	}
	a.putL2(idx, rec) // new entry, or a station move off another port
	return true, false
}

// forward decides the egress set of a classified frame from p; limit is the ALLOW=1 pmask or excludes the CPU.
func (s *Switch) forward(p uint8, f *fabric.Frame, vid, limit uint16, keep bool) []Egress {
	if p != CPUPort {
		if proto := fabric.ClassifyIGMPMLD(f); proto != fabric.IGMPProtoNone {
			shift, _ := proto.Shift()
			switch fabric.IGMPAction(s.reg(RegIGMPPortCtrl+4*uint16(p)) >> shift & 3) {
			case fabric.IGMPActionTrap:
				out := s.trapIGMP(f, p)
				if len(out) == 0 {
					s.emitExplain(p, f.Raw, f, vid, 0, fabric.ActionDrop, "igmp-cpu-drop", "", nil)
					return nil
				}
				var m uint16
				for _, e := range out {
					m |= uint16(1) << e.Port
				}
				s.emitExplain(p, f.Raw, f, vid, m, fabric.ActionTrap, "", "igmp", out)
				return out
			case fabric.IGMPActionDrop:
				s.emitExplain(p, f.Raw, f, vid, 0, fabric.ActionDrop, "igmp", "", nil)
				return nil
			case fabric.IGMPActionASIC:
				if s.asic != nil && s.asic.unsupported != nil {
					soc.ReportUnsupported(s.asic.unsupported, "rtl837x-igmp", fmt.Sprintf("igmp-asic-port-%d", p), fmt.Sprintf("proto=%d", proto), s.asic.cpu)
				}
			}
		}
	}
	members, _ := s.vlan(vid)
	var set, allow uint16 // allow: ports a trunk may swap its copy to
	act := fabric.ActionForward
	if mask, hit := s.mcastLookup(f, vid); hit {
		set = mask & members // VLAN-scoped, L3MC included [RS measured]
		allow = set
		act = fabric.ActionFlood
	} else if q, hit := s.ucastLookup(f, vid); hit {
		set = 1 << q // no egress VLAN check for known unicast [RS]; an isolated destination drops below
		allow = set | members
	} else {
		// Unknown destinations, 224.0.0.0/24 included, flood. The CPU joins every flood of a VLAN it is a
		// member of: vendor flood masks exclude it, yet ARP must reach it [PROBE].
		set = members&s.floodMask(f) | members&cpuMask
		allow = set
		act = fabric.ActionFlood
	}
	elig := s.activePorts() & limit & s.forwardingMask(s.vlanMSTI(vid)) &^ (1 << p)
	if p != CPUPort {
		elig &= uint16(s.reg(RegPortIsolation + 4*uint16(p)))
	}
	finalMask := s.lagSelect(p, f, set, elig&allow) & elig
	out := s.emit(f, vid, finalMask, p, keep)
	if tr := s.asic.Tracer(); tr.Enabled(soc.TraceSwitch) {
		emitAct, dropReason := act, ""
		if len(out) == 0 {
			emitAct, dropReason = fabric.ActionDrop, "filtered"
		}
		s.emitExplain(p, f.Raw, f, vid, finalMask, emitAct, dropReason, "", out)
	}
	return out
}

func (s *Switch) trunkMembers(g uint16) uint16 { return uint16(s.reg(RegTrkMbrCtrl+4*g)) & frontPorts }

func (s *Switch) lagGroups() [trkGroups]fabric.LAGGroup {
	var groups [trkGroups]fabric.LAGGroup
	for g := range uint16(trkGroups) {
		groups[g] = fabric.LAGGroup{
			Members: s.trunkMembers(g),
			HashSel: uint8(s.reg(RegTrkHashCtrl+4*g) & 0x7F),
		}
	}
	return groups
}

// trunkOf returns the member mask of the trunk group holding p, or 0.
func (s *Switch) trunkOf(p uint8) uint16 {
	groups := s.lagGroups()
	return fabric.TrunkOf(groups[:], p)
}

// lagSelect sends nothing back into the ingress trunk and replaces the copies for each other trunk with
// one hash-picked member of cands, preferring link-up members [assumed: SDK gives no hash or flood rule].
// Non-trunk bits in set are left unchanged (the caller masks them with elig); trunk copies with no
// eligible member in cands are dropped.
func (s *Switch) lagSelect(p uint8, f *fabric.Frame, set, cands uint16) uint16 {
	groups := s.lagGroups()
	up := uint16(s.reg(RegLinksSts)) & allPorts
	return fabric.ApplyLAG(p, f, groups[:], set, cands, up)
}

func (s *Switch) rldpMagic() [8]byte {
	var magic [8]byte
	binary.BigEndian.PutUint32(magic[0:4], s.reg(RegRLDPMagic0))
	binary.BigEndian.PutUint32(magic[4:8], s.reg(RegRLDPMagic1))
	return magic
}

// RLDPTick is one tick of the emulated 1 Hz clock. With RLDP_EN, every check period it publishes the
// ports that saw an own probe since the last round to LOOPED_STATE and sends an untagged probe out of
// every link-up front port, regardless of STP and VLAN. Probe: broadcast, SA switch MAC, 0x8899,
// proto 3, magic, tx port [assumed format].
func (s *Switch) RLDPTick() []Egress {
	if s.reg(RegRLDPCtrl)&1 == 0 {
		s.rldp.Reset()
		s.asic.Regs[RegRLDPLoopedState] = 0
		return nil
	}
	magic := s.rldpMagic()
	txMask := s.activePorts() & uint16(s.reg(RegLinksSts)) & uint16(s.reg(RegRLDPTXPortMask))
	looped, out, update := s.rldp.Tick(true, s.reg(RegRLDPTimeCtrl)&0xFFFF, txMask, s.MAC, magic[:], CPUPort, CPUPort)
	if update {
		s.asic.Regs[RegRLDPLoopedState] = uint32(looped)
	}
	return out
}

// rldpReceive consumes an own probe (SA switch MAC, matching magic), marking the receive and transmit
// ports looped.
func (s *Switch) rldpReceive(p uint8, f *fabric.Frame) bool {
	if s.reg(RegRLDPCtrl)&1 == 0 || f.Tagged || f.Etype != fabric.RLDPEtherType {
		return false
	}
	magic := s.rldpMagic()
	looped, consumed := s.rldp.Receive(true, p, f, s.MAC, magic[:], frontPorts)
	if consumed {
		s.asic.Regs[RegRLDPLoopedState] |= uint32(looped)
	}
	return consumed
}

// ucastLookup finds a known unicast destination (IVL key MAC+VID or SVL key MAC+FID).
func (s *Switch) ucastLookup(f *fabric.Frame, vid uint16) (uint8, bool) {
	dst := [6]byte(f.Dst())
	if dst[0]&1 != 0 {
		return 0, false
	}
	fid, ivl := s.vlanLearning(vid)
	k := encodeL2UnicastScoped(dst, vid, fid, ivl, 0, false, 0)
	rec, ok := s.lookupKind(k[0], k[1], l2Unicast)
	return l2EntryPort(rec), ok
}

// lookupKind returns the valid entry keyed (keyA, keyB) if it is of kind want.
func (s *Switch) lookupKind(keyA, keyB uint32, want l2Kind) ([3]uint32, bool) {
	a := s.asic
	if i := a.findL2(keyA, keyB); i >= 0 && l2KindOf(a.L2Table[i]) == want {
		return a.L2Table[i], true
	}
	return [3]uint32{}, false
}

// mcastLookup finds a multicast entry: IPv4 by (SIP 0, DIP) with LUT_IPMC_HASH [SDK][RS], else by (MAC, VID).
func (s *Switch) mcastLookup(f *fabric.Frame, vid uint16) (uint16, bool) {
	dst := [6]byte(f.Dst())
	if dst[0]&1 == 0 || bytes.Equal(dst[:], bcastDA) {
		return 0, false
	}
	want, keyA, keyB := l2Multicast, uint32(0), uint32(0)
	ipv4Mapped := f.Etype == 0x0800 && len(f.Body) >= 22 && fabric.IsIPv4MulticastMAC(dst[:])
	if s.reg(RegL2Ctrl)&(1<<3) != 0 && ipv4Mapped {
		want, keyB = l3Multicast, binary.BigEndian.Uint32(f.Body[18:22])&0x0FFFFFFF|1<<28
	} else {
		fid, ivl := s.vlanLearning(vid)
		k := encodeL2UnicastScoped(dst, vid, fid, ivl, 0, false, 0)
		keyA, keyB = k[0], k[1]
	}
	rec, ok := s.lookupKind(keyA, keyB, want)
	return l2McastMask(rec), ok
}

// floodMask picks the unknown-destination flood mask for the frame's class [SDK].
func (s *Switch) floodMask(f *fabric.Frame) uint16 {
	dst := f.Dst()
	r := RegL2UnknMCFloodMsk
	switch {
	case dst[0]&1 == 0:
		r = RegL2UnknUCFloodMsk
	case bytes.Equal(dst, bcastDA):
		r = RegL2BCFloodMsk
	case f.Etype == 0x0800 && fabric.IsIPv4MulticastMAC(dst):
		r = RegIPv4UnknMCFloodMsk
	case f.Etype == 0x86DD && fabric.IsIPv6MulticastMAC(dst):
		r = RegIPv6UnknMCFloodMsk
	}
	return uint16(s.reg(r)) & allPorts
}

func (s *Switch) egressTagMode(port uint8) uint8 {
	return uint8((s.reg(RegVLANPortEgrTag) >> (2 * port)) & regmap.RTL837xVLANPortEgrTagModeMask)
}

// emit builds one frame per port in set honoring RegVLANPortEgrTag (0x6738) modes 0..3 and CPU TX KEEP [SDK].
func (s *Switch) emit(f *fabric.Frame, vid, set uint16, src uint8, keep bool) []Egress {
	if set == 0 {
		return nil
	}
	_, untag := s.vlan(vid)
	var out []Egress
	for q := range uint8(CPUPort + 1) {
		if set>>q&1 == 0 {
			continue
		}
		var b []byte
		if keep {
			b = bytes.Clone(f.Raw)
		} else {
			switch s.egressTagMode(q) {
			case EgressTagRealKeepFormat:
				b = bytes.Clone(f.Raw)
			case EgressTagKeepFormat:
				b = f.Encode(f.Tagged, vid)
			case EgressTagPriority:
				b = f.Encode(true, 0)
			default:
				b = f.Encode(untag>>q&1 == 0, vid)
			}
		}
		out = append(out, Egress{Port: q, SrcPort: src, Frame: b})
	}
	return out
}
