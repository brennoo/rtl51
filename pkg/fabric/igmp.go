package fabric

import "encoding/binary"

// IGMPProtocol identifies the wire IGMP/MLD protocol version of a multicast control frame.
type IGMPProtocol uint8

const (
	IGMPProtoNone IGMPProtocol = iota
	IGMPv1
	IGMPv2
	IGMPv3
	MLDv1
	MLDv2
)

func (p IGMPProtocol) String() string {
	switch p {
	case IGMPv1:
		return "IGMPv1"
	case IGMPv2:
		return "IGMPv2"
	case IGMPv3:
		return "IGMPv3"
	case MLDv1:
		return "MLDv1"
	case MLDv2:
		return "MLDv2"
	default:
		return "none"
	}
}

// Shift returns the 2-bit field offset (0/2/4/6/8) inside RTL83xx per-port IGMP control registers.
func (p IGMPProtocol) Shift() (uint8, bool) {
	switch p {
	case IGMPv1:
		return 0, true
	case IGMPv2:
		return 2, true
	case IGMPv3:
		return 4, true
	case MLDv1:
		return 6, true
	case MLDv2:
		return 8, true
	default:
		return 0, false
	}
}

// IGMPAction encodes per-port switchcore handling for IGMP/MLD protocol frames.
type IGMPAction uint8

const (
	IGMPActionASIC  IGMPAction = 0 // hardware snooping engine (unmodeled; falls through as flood)
	IGMPActionFlood IGMPAction = 1
	IGMPActionTrap  IGMPAction = 2
	IGMPActionDrop  IGMPAction = 3
)

func (a IGMPAction) String() string {
	switch a {
	case IGMPActionASIC:
		return "asic"
	case IGMPActionFlood:
		return "flood"
	case IGMPActionTrap:
		return "trap"
	case IGMPActionDrop:
		return "drop"
	default:
		return "unknown"
	}
}

// ClassifyIGMPMLD inspects f and returns the IGMPv1/v2/v3 or MLDv1/v2 protocol version if present.
func ClassifyIGMPMLD(f *Frame) IGMPProtocol {
	if f == nil || len(f.Body) < 2 {
		return IGMPProtoNone
	}
	l3 := f.Body[2:]
	switch f.Etype {
	case 0x0800:
		if len(l3) < 20 || l3[9] != 2 {
			return IGMPProtoNone
		}
		ihl := int(l3[0]&0x0F) * 4
		total := int(binary.BigEndian.Uint16(l3[2:4]))
		if ihl < 20 || len(l3) < ihl+8 {
			return IGMPProtoNone
		}
		switch igmp := l3[ihl:]; igmp[0] {
		case 0x12:
			return IGMPv1
		case 0x16, 0x17:
			return IGMPv2
		case 0x22:
			return IGMPv3
		case 0x11: // Membership Query: v3 >= 12B, v1 has zero Max Resp Code (RFC 3376 §7.1)
			switch {
			case total-ihl >= 12:
				return IGMPv3
			case igmp[1] == 0:
				return IGMPv1
			default:
				return IGMPv2
			}
		}
	case 0x86DD:
		if len(l3) < 40 {
			return IGMPProtoNone
		}
		next, off, end := l3[6], 40, 40+int(binary.BigEndian.Uint16(l3[4:6]))
		if next == 0 && len(l3) >= off+8 { // Hop-by-Hop Router Alert option
			next = l3[off]
			off += (int(l3[off+1]) + 1) * 8
		}
		if next != 58 || len(l3) < off+4 {
			return IGMPProtoNone
		}
		switch l3[off] {
		case 131, 132:
			return MLDv1
		case 143:
			return MLDv2
		case 130: // Multicast Listener Query: MLDv2 >= 28B (RFC 3810 §8.1)
			if end-off >= 28 {
				return MLDv2
			}
			return MLDv1
		}
	}
	return IGMPProtoNone
}

// IsIPv4MulticastMAC reports whether dst has the RFC 1112 IPv4 multicast OUI prefix 01:00:5E.
func IsIPv4MulticastMAC(dst []byte) bool {
	return len(dst) == 6 && dst[0] == 0x01 && dst[1] == 0x00 && dst[2] == 0x5E
}

// IsIPv6MulticastMAC reports whether dst has the RFC 2464 IPv6 multicast prefix 33:33.
func IsIPv6MulticastMAC(dst []byte) bool {
	return len(dst) == 6 && dst[0] == 0x33 && dst[1] == 0x33
}
