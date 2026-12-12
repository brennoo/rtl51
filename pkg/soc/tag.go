package soc

import "encoding/binary"

const (
	RTLTagEtherType = 0x8899
	RTLTagVersion   = 0x04

	// CPUTagKeep is the 0x8899 v4 TX KEEP flag bit (flags[7]), preserving egress tagging verbatim.
	CPUTagKeep uint16 = 1 << 7
)

// CPUTag is the 0x8899 protocol-4 tag on CPU TX: 88 99 | 04 | reason | flags | port word, big-endian.
type CPUTag struct {
	Flags    uint16 // EFID_EN[15] EFID[14:12] PRI_EN[11] PRI[10:8] KEEP[7] VSEL[6] LEARN_DIS[5] VIDX[4:0]
	PortMask uint16 // port word bits 14:0
	Allow    bool   // port word bit 15: look up within PortMask instead of sending to exactly PortMask
}

// ParseCPUTag splits a CPU TX frame into its Ethernet frame and 0x8899 v4 tag, if it carries one.
func ParseCPUTag(raw []byte) (eth []byte, tag CPUTag, ok bool) {
	if len(raw) < 22 || binary.BigEndian.Uint16(raw[12:14]) != RTLTagEtherType || raw[14] != RTLTagVersion {
		return raw, CPUTag{}, false
	}
	pw := binary.BigEndian.Uint16(raw[18:20])
	tag = CPUTag{Flags: binary.BigEndian.Uint16(raw[16:18]), PortMask: pw & 0x7FFF, Allow: pw&0x8000 != 0}
	return append(raw[:12:12], raw[20:]...), tag, true
}

// IsControlFrame reports whether eth is an IEEE 802.1D/802.1w/802.3ad link-local multicast
// control frame (01:80:C2:00:00:xx, e.g. STP BPDUs and LACP).
func IsControlFrame(eth []byte) bool {
	return len(eth) >= 6 &&
		eth[0] == 0x01 && eth[1] == 0x80 && eth[2] == 0xC2 &&
		eth[3] == 0x00 && eth[4] == 0x00
}

// WriteCPUTaggedFrame writes a 0x8899 v4 tagged copy of eth (reason 0) directly into dst
// (dst must be at least len(eth)+8 bytes long) and returns the number of bytes written.
func WriteCPUTaggedFrame(dst, eth []byte, flags, portWord uint16) int {
	if len(eth) < 12 || len(dst) < len(eth)+8 {
		copy(dst, eth)
		return len(eth)
	}
	copy(dst, eth[:12])
	binary.BigEndian.PutUint16(dst[12:14], RTLTagEtherType)
	dst[14] = RTLTagVersion
	dst[15] = 0
	binary.BigEndian.PutUint16(dst[16:18], flags)
	binary.BigEndian.PutUint16(dst[18:20], portWord)
	copy(dst[20:], eth[12:])
	return len(eth) + 8
}

// FormatCPUTaggedFrame inserts a 0x8899 v4 tag (reason 0) after eth's MAC addresses.
func FormatCPUTaggedFrame(eth []byte, flags, portWord uint16) []byte {
	if len(eth) < 12 {
		return eth
	}
	out := make([]byte, len(eth)+8)
	WriteCPUTaggedFrame(out, eth, flags, portWord)
	return out
}

// Egress is one frame leaving the switch on chip port Port.
type Egress struct {
	Port    uint8
	SrcPort uint8
	Frame   []byte // as on the wire: 802.1Q-tagged or not
}

// ParseEthernet extracts the inner EtherType, optional 802.1Q TCI, and L2-payload slice starting
// at the inner EtherType (matching raw[12:] when untagged or raw[16:] after an 0x8100 VLAN tag).
func ParseEthernet(raw []byte) (etype, tci uint16, tagged bool, body []byte, ok bool) {
	if len(raw) < 14 {
		return 0, 0, false, nil, false
	}
	body = raw[12:]
	if binary.BigEndian.Uint16(raw[12:14]) == 0x8100 {
		if len(raw) < 18 {
			return 0, 0, false, nil, false
		}
		tagged = true
		tci = binary.BigEndian.Uint16(raw[14:16])
		body = raw[16:]
	}
	return binary.BigEndian.Uint16(body), tci, tagged, body, true
}

// ComputeChecksums recomputes IPv4 header and TCP/UDP payload checksums on eth in place,
// supporting both untagged and single 802.1Q VLAN-tagged frames.
func ComputeChecksums(eth []byte) {
	etherType, _, _, body, ok := ParseEthernet(eth)
	if !ok || etherType != 0x0800 || len(body) < 2+20 { // IPv4 header needs 2-byte EtherType + 20-byte IP header
		return
	}
	ip := body[2:]
	ihl := int(ip[0]&0x0F) * 4
	if ihl < 20 || len(ip) < ihl {
		return
	}
	totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if totalLen < ihl || totalLen > len(ip) {
		totalLen = len(ip)
	}
	ip[10] = 0
	ip[11] = 0
	binary.BigEndian.PutUint16(ip[10:12], onesComplementSum(ip[:ihl], 0))

	proto := ip[9]
	l4 := ip[ihl:totalLen]
	switch proto {
	case 6: // TCP
		if len(l4) < 20 {
			return
		}
		l4[16] = 0
		l4[17] = 0
		pseudo := pseudoHeaderSum(ip[12:16], ip[16:20], 6, len(l4))
		binary.BigEndian.PutUint16(l4[16:18], onesComplementSum(l4, pseudo))
	case 17: // UDP
		if len(l4) < 8 {
			return
		}
		l4[6] = 0
		l4[7] = 0
		pseudo := pseudoHeaderSum(ip[12:16], ip[16:20], 17, len(l4))
		csum := onesComplementSum(l4, pseudo)
		if csum == 0 {
			csum = 0xFFFF
		}
		binary.BigEndian.PutUint16(l4[6:8], csum)
	}
}

func pseudoHeaderSum(srcIP, dstIP []byte, proto byte, l4Len int) uint32 {
	var sum uint32
	sum += uint32(binary.BigEndian.Uint16(srcIP[0:2]))
	sum += uint32(binary.BigEndian.Uint16(srcIP[2:4]))
	sum += uint32(binary.BigEndian.Uint16(dstIP[0:2]))
	sum += uint32(binary.BigEndian.Uint16(dstIP[2:4]))
	sum += uint32(proto)
	sum += uint32(l4Len)
	return sum
}

func onesComplementSum(data []byte, initial uint32) uint16 {
	sum := initial
	i := 0
	for ; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if i < len(data) {
		sum += uint32(data[i]) << 8
	}
	for (sum >> 16) != 0 {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	return ^uint16(sum)
}
