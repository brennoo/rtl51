package fabric

import "bytes"

// STPState encodes a per-port 802.1D / 802.1w MSTI port state.
type STPState uint8

const (
	STPDisabled   STPState = 0
	STPBlocking   STPState = 1
	STPLearning   STPState = 2
	STPForwarding STPState = 3
)

func (s STPState) String() string {
	switch s {
	case STPDisabled:
		return "disabled"
	case STPBlocking:
		return "blocking"
	case STPLearning:
		return "learning"
	case STPForwarding:
		return "forwarding"
	default:
		return "unknown"
	}
}

// RMAAction encodes a switchcore Reserved Multicast Address action.
type RMAAction uint8

const (
	RMAForward      RMAAction = 0
	RMATrap         RMAAction = 1
	RMADrop         RMAAction = 2
	RMAForwardNoCPU RMAAction = 3
)

func (a RMAAction) String() string {
	switch a {
	case RMAForward:
		return "forward"
	case RMATrap:
		return "trap"
	case RMADrop:
		return "drop"
	case RMAForwardNoCPU:
		return "forward-no-cpu"
	default:
		return "unknown"
	}
}

// RMAKind identifies which class of reserved multicast destination matched.
type RMAKind uint8

const (
	RMANone RMAKind = iota
	RMAReserved
	RMACDP
	RMACSSTP
)

var (
	bpduDA  = [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	cdpDA   = [6]byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCC}
	csstpDA = [6]byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCD}
)

// IsBPDU reports whether dst is the IEEE 802.1D Spanning Tree BPDU MAC (01:80:C2:00:00:00).
func IsBPDU(dst []byte) bool {
	return bytes.Equal(dst, bpduDA[:])
}

// ClassifyRMA classifies a 6-byte destination MAC into its RMA kind and, for RMAReserved,
// the 01:80:C2:00:00:xx tail byte (0x00..0x2F).
func ClassifyRMA(dst []byte) (kind RMAKind, index uint8) {
	if len(dst) != 6 {
		return RMANone, 0
	}
	if bytes.Equal(dst[:5], bpduDA[:5]) {
		if dst[5] <= 0x2F {
			return RMAReserved, dst[5]
		}
		return RMANone, 0
	}
	if bytes.Equal(dst, cdpDA[:]) {
		return RMACDP, 0
	}
	if bytes.Equal(dst, csstpDA[:]) {
		return RMACSSTP, 0
	}
	return RMANone, 0
}
