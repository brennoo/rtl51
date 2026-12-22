package fabric

import (
	"fmt"
	"strings"

	"github.com/brennoo/rtl51/pkg/soc"
)

// Action summarizes the overall forwarding decision for an ingress or CPU-TX frame.
type Action string

const (
	ActionForward Action = "forward"
	ActionFlood   Action = "flood"
	ActionTrap    Action = "trap"
	ActionDrop    Action = "drop"
)

// EgressDecision describes how a frame left (or did not leave) a single destination port.
type EgressDecision struct {
	Port   uint8  `json:"port"`
	Tagged bool   `json:"tagged,omitzero"`
	VID    uint16 `json:"vid,omitzero"`
	Reason string `json:"reason,omitempty"`
}

// Explain captures the switchcore L2 pipeline decision for one forwarded, flooded, trapped, or dropped frame.
type Explain struct {
	Family      string           `json:"family"`
	SrcPort     uint8            `json:"src_port"`
	FromCPU     bool             `json:"from_cpu,omitzero"`
	DA          string           `json:"da"`
	SA          string           `json:"sa"`
	OuterVID    uint16           `json:"outer_vid,omitzero"`
	InnerVID    uint16           `json:"inner_vid,omitzero"`
	Classified  uint16           `json:"classified_vid,omitzero"`
	FID         uint8            `json:"fid,omitzero"`
	Action      Action           `json:"action"`
	DropReason  string           `json:"drop_reason,omitempty"`
	TrapReason  string           `json:"trap_reason,omitempty"`
	MemberMask  uint16           `json:"member_mask,omitzero"`
	EgressPorts []EgressDecision `json:"egress_ports,omitempty"`
}

// FormatMAC formats a 6-byte MAC address in lowercase colon-separated hex.
func FormatMAC(b []byte) string {
	if len(b) < 6 {
		return "00:00:00:00:00:00"
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

// String renders e as a compact single-line human-readable decision summary.
func (e Explain) String() string {
	var b strings.Builder
	b.Grow(96)
	fmt.Fprintf(&b, "%s src=", e.Family)
	if e.FromCPU {
		fmt.Fprintf(&b, "cpu(%d)", e.SrcPort)
	} else {
		fmt.Fprintf(&b, "p%d", e.SrcPort)
	}
	fmt.Fprintf(&b, " %s->%s vid=%d action=%s", e.SA, e.DA, e.Classified, e.Action)
	if e.DropReason != "" {
		fmt.Fprintf(&b, "(%s)", e.DropReason)
	} else if e.TrapReason != "" {
		fmt.Fprintf(&b, "(%s)", e.TrapReason)
	}
	if len(e.EgressPorts) > 0 {
		b.WriteString(" out=[")
		for i, ed := range e.EgressPorts {
			if i > 0 {
				b.WriteByte(',')
			}
			tagStr := "untag"
			if ed.Tagged {
				tagStr = fmt.Sprintf("tag:%d", ed.VID)
			}
			fmt.Fprintf(&b, "p%d:%s", ed.Port, tagStr)
		}
		b.WriteByte(']')
	}
	return b.String()
}

// BuildEgressDecisions converts a slice of soc.Egress frames into Explain egress decisions.
func BuildEgressDecisions(out []soc.Egress) []EgressDecision {
	if len(out) == 0 {
		return nil
	}
	decisions := make([]EgressDecision, 0, len(out))
	for _, e := range out {
		ed := EgressDecision{Port: e.Port}
		if _, tci, tagged, _, ok := soc.ParseEthernet(e.Frame); ok && tagged {
			ed.Tagged = true
			ed.VID = tci & 0x0FFF
		}
		decisions = append(decisions, ed)
	}
	return decisions
}

// Emit writes e to t under soc.TraceSwitch if t has TraceSwitch enabled. Safe when t is nil.
func (e Explain) Emit(t *soc.Tracer) {
	if !t.Enabled(soc.TraceSwitch) {
		return
	}
	t.Emit(soc.TraceSwitch, soc.TraceEvent{
		Op:     string(e.Action),
		Target: e.Family,
		Detail: e.String(),
		Fields: e,
	})
}

// EmitExplain constructs and emits an Explain trace event when t has TraceSwitch enabled.
// Safe when t is nil or f is nil (e.g. runt frames).
func EmitExplain(t *soc.Tracer, family string, srcPort uint8, fromCPU bool, raw []byte, f *Frame, vid, memberMask uint16, action Action, dropReason, trapReason string, out []soc.Egress) {
	if !t.Enabled(soc.TraceSwitch) {
		return
	}
	exp := Explain{
		Family:      family,
		SrcPort:     srcPort,
		FromCPU:     fromCPU,
		DA:          FormatMAC(raw),
		SA:          "00:00:00:00:00:00",
		Classified:  vid,
		Action:      action,
		DropReason:  dropReason,
		TrapReason:  trapReason,
		MemberMask:  memberMask,
		EgressPorts: BuildEgressDecisions(out),
	}
	if len(raw) >= 12 {
		exp.SA = FormatMAC(raw[6:12])
	}
	if f != nil && f.Tagged {
		exp.OuterVID = f.TCI & 0x0FFF
	}
	exp.Emit(t)
}
