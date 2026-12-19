package soc

import "encoding/binary"

const (
	RTLTagEtherType = 0x8899
	RTLTagVersion   = 0x04

	// CPUTagKeep is the 0x8899 v4 TX KEEP flag bit (flags[7]), preserving egress tagging verbatim.
	CPUTagKeep uint16 = 1 << 7

	// TX descriptor byte 1 offload control bits (bits [15:8] of the little-endian TX descriptor).
	TXOffloadCRC  byte = 1 << 0 // bit 8: Ethernet FCS generation (wire frames are FCS-less)
	TXOffloadIPv4 byte = 1 << 1 // bit 9: IPv4 header checksum offload
	TXOffloadL4   byte = 1 << 2 // bit 10: TCP/UDP L4 checksum offload

	// RX descriptor byte 1 status bits (bits [15:8] of the little-endian RX descriptor).
	RXDescOversize   byte = 1 << 0 // bit 8
	RXDescCRCErr     byte = 1 << 1 // bit 9
	RXDescL3CsumErr  byte = 1 << 2 // bit 10
	RXDescL4CsumErr  byte = 1 << 3 // bit 11
	RXDescL2FmtShift      = 4      // bits 13:12
	RXDescL2FmtEthII byte = 0
	RXDescL2FmtLLC   byte = 1
	RXDescL2FmtSNAP  byte = 2
	RXDescOTag       byte = 1 << 6 // bit 14: outer S-VLAN tag (0x88A8)
	RXDescITag       byte = 1 << 7 // bit 15: inner C-VLAN tag (0x8100)

	// RX descriptor byte 2 status bits (bits [23:16] of the little-endian RX descriptor).
	RXDescL34FmtMask byte = 0x0F   // bits 19:16
	RXDescFrag       byte = 1 << 6 // bit 22: IPv4 fragment
	RXDescCPUTag     byte = 1 << 7 // bit 23: CPU tag present

	// RX descriptor L34FMT values (bits 19:16) from RTL8373 SDK dal_rtl8373_nic.h.
	RXDescL34Unknown byte = 0
	RXDescL34ARP     byte = 1
	RXDescL34ICMP    byte = 2
	RXDescL34IGMP    byte = 3
	RXDescL34TCP     byte = 4
	RXDescL34UDP     byte = 5
	RXDescL34IPv4    byte = 6
	RXDescL34ICMPv6  byte = 7
	RXDescL34TCPv6   byte = 8
	RXDescL34UDPv6   byte = 9
	RXDescL34IPv6    byte = 10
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

// WriteCPUTaggedFrame writes a 0x8899 v4 tagged copy of eth directly into dst
// (dst must be at least len(eth)+8 bytes long) and returns the number of bytes written.
func WriteCPUTaggedFrame(dst, eth []byte, reason byte, flags, portWord uint16) int {
	if len(eth) < 12 || len(dst) < len(eth)+8 {
		copy(dst, eth)
		return len(eth)
	}
	copy(dst, eth[:12])
	binary.BigEndian.PutUint16(dst[12:14], RTLTagEtherType)
	dst[14] = RTLTagVersion
	dst[15] = reason
	binary.BigEndian.PutUint16(dst[16:18], flags)
	binary.BigEndian.PutUint16(dst[18:20], portWord)
	copy(dst[20:], eth[12:])
	return len(eth) + 8
}

// FormatCPUTaggedFrameWithReason inserts a 0x8899 v4 tag with the given reason byte after eth's MAC addresses.
func FormatCPUTaggedFrameWithReason(eth []byte, reason byte, flags, portWord uint16) []byte {
	if len(eth) < 12 {
		return eth
	}
	out := make([]byte, len(eth)+8)
	WriteCPUTaggedFrame(out, eth, reason, flags, portWord)
	return out
}

// FormatCPUTaggedFrame inserts a 0x8899 v4 tag (reason 0) after eth's MAC addresses.
func FormatCPUTaggedFrame(eth []byte, flags, portWord uint16) []byte {
	return FormatCPUTaggedFrameWithReason(eth, 0, flags, portWord)
}

// Egress is one frame leaving the switch on chip port Port.
type Egress struct {
	Port    uint8
	SrcPort uint8
	Reason  uint8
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

// ComputeIPv4Checksum recomputes only the IPv4 header checksum on eth in place,
// supporting both untagged and single 802.1Q VLAN-tagged frames.
func ComputeIPv4Checksum(eth []byte) {
	etherType, _, _, body, ok := ParseEthernet(eth)
	if !ok || etherType != 0x0800 || len(body) < 2+20 { // IPv4 header needs 2-byte EtherType + 20-byte IP header
		return
	}
	ip := body[2:]
	ihl := int(ip[0]&0x0F) * 4
	if (ip[0]>>4) != 4 || ihl < 20 || len(ip) < ihl {
		return
	}
	ip[10] = 0
	ip[11] = 0
	binary.BigEndian.PutUint16(ip[10:12], onesComplementSum(ip[:ihl], 0))
}

// ComputeL4Checksum recomputes only the TCP/UDP payload checksum on eth in place,
// supporting IPv4 and IPv6 frames (untagged or single 802.1Q VLAN-tagged).
func ComputeL4Checksum(eth []byte) {
	etherType, _, _, body, ok := ParseEthernet(eth)
	if !ok {
		return
	}
	switch etherType {
	case 0x0800:
		if len(body) < 2+20 {
			return
		}
		ip := body[2:]
		ihl := int(ip[0]&0x0F) * 4
		if (ip[0]>>4) != 4 || ihl < 20 || len(ip) < ihl {
			return
		}
		if (binary.BigEndian.Uint16(ip[6:8]) & 0x3FFF) != 0 {
			return
		}
		totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
		if totalLen < ihl || totalLen > len(ip) {
			return
		}
		writeL4Checksum(ip[9], ip[ihl:totalLen], pseudoHeaderSum(ip[12:16], ip[16:20], ip[9], totalLen-ihl))
	case 0x86DD:
		if len(body) < 2+40 {
			return
		}
		ip := body[2:]
		if (ip[0] >> 4) != 6 {
			return
		}
		payloadLen := int(binary.BigEndian.Uint16(ip[4:6]))
		if payloadLen > len(ip)-40 {
			return
		}
		l4 := ip[40 : 40+payloadLen]
		nextHdr := ip[6]
		writeL4Checksum(nextHdr, l4, pseudoHeaderSum6(ip[8:24], ip[24:40], nextHdr, len(l4)))
	}
}

func writeL4Checksum(proto byte, l4 []byte, pseudo uint32) {
	switch proto {
	case 6: // TCP
		if len(l4) < 20 {
			return
		}
		l4[16] = 0
		l4[17] = 0
		binary.BigEndian.PutUint16(l4[16:18], onesComplementSum(l4, pseudo))
	case 17: // UDP
		if len(l4) < 8 {
			return
		}
		l4[6] = 0
		l4[7] = 0
		csum := onesComplementSum(l4, pseudo)
		if csum == 0 {
			csum = 0xFFFF
		}
		binary.BigEndian.PutUint16(l4[6:8], csum)
	}
}

// ComputeChecksums recomputes IPv4 header and TCP/UDP payload checksums on eth in place,
// supporting both untagged and single 802.1Q VLAN-tagged frames.
func ComputeChecksums(eth []byte) {
	ComputeIPv4Checksum(eth)
	ComputeL4Checksum(eth)
}

// ClassifyRXFrame inspects an Ethernet frame and produces RTL8373 RX descriptor status bytes 1 and 2
// along with independent L3 and L4 checksum error flags.
func ClassifyRXFrame(eth []byte, hasCPUTag, oversize bool) (flags1, flags2 byte, l3Err, l4Err bool) {
	if oversize {
		flags1 |= RXDescOversize
	}
	if hasCPUTag {
		flags2 |= RXDescCPUTag
	}
	if len(eth) < 14 {
		return flags1, flags2, false, false
	}

	off := 12
	if len(eth) >= off+4 && binary.BigEndian.Uint16(eth[off:off+2]) == 0x88A8 {
		flags1 |= RXDescOTag
		off += 4
	}
	if len(eth) >= off+4 && binary.BigEndian.Uint16(eth[off:off+2]) == 0x8100 {
		flags1 |= RXDescITag
		off += 4
	}
	body := eth[off:]
	if len(body) < 2 {
		return flags1, flags2, false, false
	}

	etype := binary.BigEndian.Uint16(body[0:2])
	l2fmt := RXDescL2FmtEthII
	l3Off := 2
	if etype <= 0x05DC {
		l2fmt = RXDescL2FmtLLC
		if len(body) >= 10 && body[2] == 0xAA && body[3] == 0xAA && body[4] == 0x03 {
			l2fmt = RXDescL2FmtSNAP
			if body[5] == 0 && body[6] == 0 && body[7] == 0 {
				etype = binary.BigEndian.Uint16(body[8:10])
				l3Off = 10
			} else {
				etype = 0
			}
		} else {
			etype = 0
		}
	}
	flags1 |= l2fmt << RXDescL2FmtShift

	if len(body) < l3Off {
		return flags1, flags2, false, false
	}
	l3 := body[l3Off:]
	var l34fmt byte
	switch etype {
	case 0x0806:
		l34fmt = RXDescL34ARP
	case 0x0800:
		l34fmt = RXDescL34IPv4
		if len(l3) < 20 {
			l3Err = true
			break
		}
		ihl := int(l3[0]&0x0F) * 4
		if (l3[0]>>4) != 4 || ihl < 20 || len(l3) < ihl {
			l3Err = true
			break
		}
		if onesComplementSum(l3[:ihl], 0) != 0 {
			l3Err = true
		}
		frag := (binary.BigEndian.Uint16(l3[6:8]) & 0x3FFF) != 0
		if frag {
			flags2 |= RXDescFrag
		}
		totalLen := int(binary.BigEndian.Uint16(l3[2:4]))
		if totalLen < ihl || totalLen > len(l3) {
			l3Err = true
			break
		}
		l4 := l3[ihl:totalLen]
		switch l3[9] {
		case 1:
			l34fmt = RXDescL34ICMP
			if !frag && (len(l4) < 4 || onesComplementSum(l4, 0) != 0) {
				l4Err = true
			}
		case 2:
			l34fmt = RXDescL34IGMP
			if !frag && (len(l4) < 8 || onesComplementSum(l4, 0) != 0) {
				l4Err = true
			}
		case 6:
			l34fmt = RXDescL34TCP
			if !frag {
				if len(l4) < 20 || onesComplementSum(l4, pseudoHeaderSum(l3[12:16], l3[16:20], 6, len(l4))) != 0 {
					l4Err = true
				}
			}
		case 17:
			l34fmt = RXDescL34UDP
			if !frag {
				if len(l4) < 8 {
					l4Err = true
				} else {
					udpLen := int(binary.BigEndian.Uint16(l4[4:6]))
					if udpLen < 8 || udpLen > len(l4) {
						l4Err = true
					} else if binary.BigEndian.Uint16(l4[6:8]) != 0 &&
						onesComplementSum(l4[:udpLen], pseudoHeaderSum(l3[12:16], l3[16:20], 17, udpLen)) != 0 {
						l4Err = true
					}
				}
			}
		}
	case 0x86DD:
		l34fmt = RXDescL34IPv6
		if len(l3) < 40 {
			l3Err = true
			break
		}
		if (l3[0] >> 4) != 6 {
			l3Err = true
			break
		}
		payloadLen := int(binary.BigEndian.Uint16(l3[4:6]))
		if payloadLen > len(l3)-40 {
			l3Err = true
			break
		}
		l4 := l3[40 : 40+payloadLen]
		switch l3[6] {
		case 58:
			l34fmt = RXDescL34ICMPv6
			if len(l4) < 4 || onesComplementSum(l4, pseudoHeaderSum6(l3[8:24], l3[24:40], 58, len(l4))) != 0 {
				l4Err = true
			}
		case 6:
			l34fmt = RXDescL34TCPv6
			if len(l4) < 20 || onesComplementSum(l4, pseudoHeaderSum6(l3[8:24], l3[24:40], 6, len(l4))) != 0 {
				l4Err = true
			}
		case 17:
			l34fmt = RXDescL34UDPv6
			if len(l4) < 8 || binary.BigEndian.Uint16(l4[6:8]) == 0 {
				l4Err = true
			} else {
				udpLen := int(binary.BigEndian.Uint16(l4[4:6]))
				if udpLen < 8 || udpLen > len(l4) {
					l4Err = true
				} else if onesComplementSum(l4[:udpLen], pseudoHeaderSum6(l3[8:24], l3[24:40], 17, udpLen)) != 0 {
					l4Err = true
				}
			}
		}
	}

	flags2 |= l34fmt & RXDescL34FmtMask
	if l3Err {
		flags1 |= RXDescL3CsumErr
	}
	if l4Err {
		flags1 |= RXDescL4CsumErr
	}
	return flags1, flags2, l3Err, l4Err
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

func pseudoHeaderSum6(srcIP, dstIP []byte, proto byte, l4Len int) uint32 {
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(srcIP[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(dstIP[i : i+2]))
	}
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
