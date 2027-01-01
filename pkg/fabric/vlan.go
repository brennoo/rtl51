package fabric

import (
	"bytes"
	"encoding/binary"

	"github.com/brennoo/rtl51/pkg/soc"
)

// EgressTagMode configures per-port 802.1Q egress tagging mode (Realtek modes 0..3).
type EgressTagMode uint8

const (
	EgressTagOriginal       EgressTagMode = 0
	EgressTagKeepFormat     EgressTagMode = 1
	EgressTagPriority       EgressTagMode = 2
	EgressTagRealKeepFormat EgressTagMode = 3
)

// AcceptFrameType configures which ingress Ethernet frames a port accepts based on 802.1Q tag presence.
type AcceptFrameType uint8

const (
	AcceptAll          AcceptFrameType = 0
	AcceptTaggedOnly   AcceptFrameType = 1
	AcceptUntaggedOnly AcceptFrameType = 2
)

// AcceptsFrame reports whether a frame (with taggedVID indicating a non-zero 802.1Q VID) is accepted.
func (aft AcceptFrameType) AcceptsFrame(taggedVID bool) bool {
	switch aft {
	case AcceptTaggedOnly:
		return taggedVID
	case AcceptUntaggedOnly:
		return !taggedVID
	default:
		return true
	}
}

// Frame is a parsed Ethernet frame with an optional outer IEEE 802.1Q tag (including priority tags, VID 0).
type Frame struct {
	Raw    []byte
	Tagged bool
	TCI    uint16
	Etype  uint16 // EtherType after any 802.1Q tag
	Body   []byte // EtherType onwards, after any 802.1Q tag
}

// ParseFrame decodes raw into an 802.1Q-aware Frame.
func ParseFrame(raw []byte) (Frame, bool) {
	etype, tci, tagged, body, ok := soc.ParseEthernet(raw)
	if !ok {
		return Frame{}, false
	}
	return Frame{
		Raw:    raw,
		Tagged: tagged,
		TCI:    tci,
		Etype:  etype,
		Body:   body,
	}, true
}

// Dst returns the 6-byte destination MAC slice.
func (f *Frame) Dst() []byte { return f.Raw[0:6] }

// Src returns the 6-byte source MAC slice.
func (f *Frame) Src() []byte { return f.Raw[6:12] }

// ClassifyVID resolves the frame's effective 12-bit VLAN ID and whether a non-zero 802.1Q VID was present.
// Priority-tagged frames (VID 0) and untagged frames classify to pvid & 0x0FFF with taggedVID=false.
func (f *Frame) ClassifyVID(pvid uint16) (vid uint16, taggedVID bool) {
	return f.ClassifyVIDWithVID0(pvid, false)
}

// ClassifyVIDWithVID0 resolves the frame's effective 12-bit VLAN ID and whether it counts as tagged,
// honoring VID0_TYPE: when vid0AsTagged is true, priority-tagged (VID 0) frames classify as VID 0
// with taggedVID=true instead of falling back to pvid.
func (f *Frame) ClassifyVIDWithVID0(pvid uint16, vid0AsTagged bool) (vid uint16, taggedVID bool) {
	if f.Tagged {
		v := f.TCI & 0x0FFF
		if v != 0 || vid0AsTagged {
			return v, true
		}
	}
	return pvid & 0x0FFF, false
}

// Encode rebuilds the frame untagged or 802.1Q-tagged with vid, preserving ingress PCP/DEI bits
// and zero-padding to the 60-byte wire minimum (excluding Ethernet FCS).
func (f *Frame) Encode(tagged bool, vid uint16) []byte {
	out := make([]byte, 0, max(60, len(f.Body)+16))
	out = append(out, f.Raw[:12]...)
	if tagged {
		out = binary.BigEndian.AppendUint16(out, 0x8100)
		out = binary.BigEndian.AppendUint16(out, (f.TCI&0xF000)|(vid&0x0FFF))
	}
	out = append(out, f.Body...)
	if len(out) < 60 {
		out = append(out, make([]byte, 60-len(out))...)
	}
	return out
}

// PadMinFrame returns a cloned copy of raw, zero-padded to the 60-byte Ethernet wire minimum
// (excluding FCS) when len(raw) < 60.
func PadMinFrame(raw []byte) []byte {
	if len(raw) >= 60 {
		return bytes.Clone(raw)
	}
	out := make([]byte, 60)
	copy(out, raw)
	return out
}

// EncodeEgress encodes f for egress on a port with mode, classified vid, and untag flag.
// When keep is true, or mode is EgressTagRealKeepFormat, the raw ingress frame is preserved
// verbatim apart from zero-padding frames shorter than 60 bytes (excluding FCS).
func (f *Frame) EncodeEgress(mode EgressTagMode, vid uint16, untag, keep bool) []byte {
	if keep || mode == EgressTagRealKeepFormat {
		return PadMinFrame(f.Raw)
	}
	switch mode {
	case EgressTagKeepFormat:
		return f.Encode(f.Tagged, vid)
	case EgressTagPriority:
		return f.Encode(true, 0)
	default: // EgressTagOriginal
		return f.Encode(!untag, vid)
	}
}
