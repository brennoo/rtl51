package fabric

import (
	"hash/fnv"
	"math/bits"
)

// Bit flags selecting which frame/metadata fields feed LAGHash (bits 0..6).
const (
	LAGHashSPA   uint8 = 1 << 0
	LAGHashSMAC  uint8 = 1 << 1
	LAGHashDMAC  uint8 = 1 << 2
	LAGHashSIP   uint8 = 1 << 3
	LAGHashDIP   uint8 = 1 << 4
	LAGHashSPORT uint8 = 1 << 5
	LAGHashDPORT uint8 = 1 << 6
	LAGHashAll   uint8 = 0x7F
)

// LAGGroup describes one switchcore static/LACP trunk group and its 7-bit hash field mask.
type LAGGroup struct {
	Members uint16
	HashSel uint8
}

// LAGHash computes a deterministic 32-bit FNV-1a flow hash over the sel-selected fields.
func LAGHash(srcPort uint8, f *Frame, sel uint8) uint32 {
	h := fnv.New32a()
	var src, dst, sip, dip, sport, dport []byte
	if f != nil {
		src, dst = f.Src(), f.Dst()
		if f.Etype == 0x0800 && len(f.Body) >= 22 {
			l3 := f.Body[2:]
			sip, dip = l3[12:16], l3[16:20]
			if ihl := int(l3[0]&0x0F) * 4; (l3[9] == 6 || l3[9] == 17) && ihl >= 20 && len(l3) >= ihl+4 {
				sport, dport = l3[ihl:ihl+2], l3[ihl+2:ihl+4]
			}
		}
	}
	for i, field := range [][]byte{{srcPort}, src, dst, sip, dip, sport, dport} {
		if (sel>>i)&1 != 0 {
			h.Write(field)
		}
	}
	return h.Sum32()
}

// SelectLAGMember picks one single-bit port mask from candidates using hash, preferring link-up ports.
func SelectLAGMember(candidates, linkUp uint16, hash uint32) uint16 {
	if candidates == 0 {
		return 0
	}
	if up := candidates & linkUp; up != 0 {
		candidates = up
	}
	n := hash % uint32(bits.OnesCount16(candidates))
	for ; n > 0; n-- {
		candidates &= candidates - 1
	}
	return candidates & -candidates
}

// ApplyLAG enforces LAG egress rules on dstMask: frames arriving on a trunk member never
// return to that trunk (including the union of all overlapping groups containing srcPort),
// and any other trunk in dstMask collapses to one hash-selected member chosen from
// m & candidates (or drops that trunk if no candidate is eligible).
func ApplyLAG(srcPort uint8, f *Frame, groups []LAGGroup, dstMask, candidates, linkUp uint16) uint16 {
	srcTrunk := TrunkOf(groups, srcPort)
	dstMask &^= srcTrunk
	candidates &^= srcTrunk
	for _, g := range groups {
		if m := g.Members; dstMask&m != 0 {
			picked := SelectLAGMember(m&candidates, linkUp, LAGHash(srcPort, f, g.HashSel))
			dstMask = (dstMask &^ m) | picked
		}
	}
	return dstMask &^ srcTrunk
}

// TrunkOf returns the union of member bitmasks across all trunk groups containing port, or 0 if none.
func TrunkOf(groups []LAGGroup, port uint8) uint16 {
	if port >= 16 {
		return 0
	}
	var union uint16
	for _, g := range groups {
		if (g.Members>>port)&1 != 0 {
			union |= g.Members
		}
	}
	return union
}
