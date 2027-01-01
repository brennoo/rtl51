package fabric

import (
	"encoding/binary"
	"math/bits"
	"testing"
)

func buildIPv4L4Frame(dst, src [6]byte, proto byte, sip, dip [4]byte, sport, dport uint16) Frame {
	raw := make([]byte, 60)
	copy(raw[0:6], dst[:])
	copy(raw[6:12], src[:])
	binary.BigEndian.PutUint16(raw[12:14], 0x0800)
	l3 := raw[14:]
	l3[0] = 0x45 // IPv4, IHL=5 (20B)
	l3[9] = proto
	copy(l3[12:16], sip[:])
	copy(l3[16:20], dip[:])
	binary.BigEndian.PutUint16(l3[20:22], sport)
	binary.BigEndian.PutUint16(l3[22:24], dport)
	f, ok := ParseFrame(raw)
	if !ok {
		panic("ParseFrame failed")
	}
	return f
}

func TestLAGHashSelectors(t *testing.T) {
	macA := [6]byte{0x02, 0, 0, 0, 0, 0x0A}
	macB := [6]byte{0x02, 0, 0, 0, 0, 0x0B}
	macC := [6]byte{0x02, 0, 0, 0, 0, 0x0C}
	sipA := [4]byte{10, 0, 0, 1}
	sipB := [4]byte{10, 0, 0, 2}
	dipA := [4]byte{10, 0, 1, 1}
	dipB := [4]byte{10, 0, 1, 2}

	base := buildIPv4L4Frame(macB, macA, 6, sipA, dipA, 1000, 80)

	// Each selector flag should react to changes in its matching field and ignore unrelated fields.
	if LAGHash(1, &base, LAGHashSPA) == LAGHash(2, &base, LAGHashSPA) {
		t.Fatal("LAGHashSPA ignored source port change")
	}
	if LAGHash(1, &base, LAGHashDMAC) != LAGHash(2, &base, LAGHashDMAC) {
		t.Fatal("LAGHashDMAC should ignore source port")
	}

	diffSMAC := buildIPv4L4Frame(macB, macC, 6, sipA, dipA, 1000, 80)
	if LAGHash(1, &base, LAGHashSMAC) == LAGHash(1, &diffSMAC, LAGHashSMAC) {
		t.Fatal("LAGHashSMAC ignored SMAC")
	}
	if LAGHash(1, &base, LAGHashDMAC) != LAGHash(1, &diffSMAC, LAGHashDMAC) {
		t.Fatal("LAGHashDMAC should ignore SMAC")
	}

	diffDMAC := buildIPv4L4Frame(macC, macA, 6, sipA, dipA, 1000, 80)
	if LAGHash(1, &base, LAGHashDMAC) == LAGHash(1, &diffDMAC, LAGHashDMAC) {
		t.Fatal("LAGHashDMAC ignored DMAC")
	}

	diffSIP := buildIPv4L4Frame(macB, macA, 6, sipB, dipA, 1000, 80)
	if LAGHash(1, &base, LAGHashSIP) == LAGHash(1, &diffSIP, LAGHashSIP) {
		t.Fatal("LAGHashSIP ignored SIP")
	}

	diffDIP := buildIPv4L4Frame(macB, macA, 6, sipA, dipB, 1000, 80)
	if LAGHash(1, &base, LAGHashDIP) == LAGHash(1, &diffDIP, LAGHashDIP) {
		t.Fatal("LAGHashDIP ignored DIP")
	}

	diffSPORT := buildIPv4L4Frame(macB, macA, 17, sipA, dipA, 2000, 80)
	if LAGHash(1, &base, LAGHashSPORT) == LAGHash(1, &diffSPORT, LAGHashSPORT) {
		t.Fatal("LAGHashSPORT ignored UDP SPORT")
	}

	diffDPORT := buildIPv4L4Frame(macB, macA, 6, sipA, dipA, 1000, 443)
	if LAGHash(1, &base, LAGHashDPORT) == LAGHash(1, &diffDPORT, LAGHashDPORT) {
		t.Fatal("LAGHashDPORT ignored TCP DPORT")
	}

	// Non-IPv4 / nil frames must remain panic-free.
	arpRaw := make([]byte, 60)
	copy(arpRaw[0:6], macB[:])
	copy(arpRaw[6:12], macA[:])
	binary.BigEndian.PutUint16(arpRaw[12:14], 0x0806)
	arp, _ := ParseFrame(arpRaw)
	_ = LAGHash(0, &arp, LAGHashAll)
	_ = LAGHash(0, nil, LAGHashAll)
}

func TestSelectLAGMemberAndApplyLAG(t *testing.T) {
	if got := SelectLAGMember(0, 0xFFFF, 3); got != 0 {
		t.Fatalf("SelectLAGMember(0) = %#x, want 0", got)
	}
	if got := SelectLAGMember((1<<1)|(1<<2), 1<<2, 0); got != 1<<2 {
		t.Fatalf("SelectLAGMember linkUp preference = %#x, want bit 2", got)
	}
	if got := SelectLAGMember((1<<1)|(1<<2), 0, 1); got != 1<<2 {
		t.Fatalf("SelectLAGMember fallback with no linkUp = %#x, want bit 2", got)
	}

	groups := []LAGGroup{
		{Members: (1 << 0) | (1 << 1), HashSel: LAGHashSMAC},
		{Members: (1 << 2) | (1 << 3), HashSel: LAGHashSMAC},
	}

	// Ingress on port 0 removes group 0 (no hairpin), picks 1 member from group 1, leaves port 4 intact.
	var pickedG1 uint16
	for i := range uint8(32) {
		f := buildIPv4L4Frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 1, i}, 17, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2)
		dst := uint16(0x001F) // ports 0..4
		got := ApplyLAG(0, &f, groups, dst, dst, dst)
		if got&groups[0].Members != 0 {
			t.Fatalf("ApplyLAG looped back into ingress trunk: %#x", got)
		}
		if got&(1<<4) == 0 || bits.OnesCount16(got&groups[1].Members) != 1 {
			t.Fatalf("ApplyLAG = %#x, want 1 member of group 1 + port 4", got)
		}
		pickedG1 |= got & groups[1].Members
	}
	if pickedG1 != groups[1].Members {
		t.Fatalf("32 SMACs covered %#x, want all of %#x", pickedG1, groups[1].Members)
	}

	// No eligible candidate in remote group drops that group rather than forwarding.
	if got := ApplyLAG(4, nil, groups, 1<<0, 1<<4, 1<<4); got != 0 {
		t.Fatalf("ApplyLAG with no eligible trunk candidates = %#x, want 0", got)
	}

	if got := TrunkOf(groups, 3); got != groups[1].Members {
		t.Fatalf("TrunkOf(3) = %#x, want %#x", got, groups[1].Members)
	}
	if got := TrunkOf(groups, 4); got != 0 {
		t.Fatalf("TrunkOf(4) = %#x, want 0", got)
	}
	if got := TrunkOf(groups, 16); got != 0 {
		t.Fatalf("TrunkOf(16) = %#x, want 0", got)
	}

	// Overlapping trunk groups: TrunkOf returns the union and ApplyLAG never leaks any
	// source-trunk mate back into dstMask even when a remote group overlaps with it.
	overlap1 := []LAGGroup{
		{Members: (1 << 0) | (1 << 1), HashSel: LAGHashSMAC},
		{Members: (1 << 1) | (1 << 2), HashSel: LAGHashSMAC},
	}
	if got := TrunkOf(overlap1, 1); got != (1<<0)|(1<<1)|(1<<2) {
		t.Fatalf("TrunkOf(overlap1, 1) = %#x, want 0x7", got)
	}
	if got := TrunkOf(overlap1, 0); got != (1<<0)|(1<<1) {
		t.Fatalf("TrunkOf(overlap1, 0) = %#x, want 0x3", got)
	}
	for i := range uint8(32) {
		f := buildIPv4L4Frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 2, i}, 17, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2)
		if got := ApplyLAG(0, &f, overlap1, 0x000F, 0x000F, 0x000F); got&((1<<0)|(1<<1)) != 0 {
			t.Fatalf("overlap1 src=0 leaked source-trunk member: %#x", got)
		} else if got != (1<<2)|(1<<3) {
			t.Fatalf("overlap1 src=0 = %#x, want ports 2 and 3", got)
		}
		if got := ApplyLAG(1, &f, overlap1, 0x000F, 0x000F, 0x000F); got != (1 << 3) {
			t.Fatalf("overlap1 src=1 = %#x, want port 3 only", got)
		}
	}

	overlap2 := []LAGGroup{
		{Members: (1 << 0) | (1 << 1), HashSel: LAGHashSMAC},
		{Members: (1 << 0) | (1 << 2), HashSel: LAGHashSMAC},
	}
	if got := TrunkOf(overlap2, 0); got != (1<<0)|(1<<1)|(1<<2) {
		t.Fatalf("TrunkOf(overlap2, 0) = %#x, want 0x7", got)
	}
	for i := range uint8(32) {
		f := buildIPv4L4Frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 3, i}, 17, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2)
		if got := ApplyLAG(0, &f, overlap2, 0x000F, 0x000F, 0x000F); got != (1 << 3) {
			t.Fatalf("overlap2 src=0 = %#x, want port 3 only", got)
		}
		if got := ApplyLAG(1, &f, overlap2, 0x000F, 0x000F, 0x000F); got&((1<<0)|(1<<1)) != 0 {
			t.Fatalf("overlap2 src=1 leaked source-trunk member: %#x", got)
		} else if got != (1<<2)|(1<<3) {
			t.Fatalf("overlap2 src=1 = %#x, want ports 2 and 3", got)
		}
	}

	// Overlapping destination trunk groups are merged so no group emits multiple copies.
	dstOverlap := []LAGGroup{
		{Members: (1 << 1) | (1 << 2), HashSel: LAGHashSMAC},
		{Members: (1 << 2) | (1 << 3), HashSel: LAGHashSMAC},
	}
	for i := range uint8(32) {
		f := buildIPv4L4Frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 4, i}, 17, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2)
		got := ApplyLAG(0, &f, dstOverlap, 0x001F, 0x001F, 0x001F)
		if got&(1<<4) == 0 || bits.OnesCount16(got&0x000E) != 1 {
			t.Fatalf("dstOverlap got %#x, want port 4 plus 1 member of {1,2,3}", got)
		}
		for gIdx, g := range dstOverlap {
			if bits.OnesCount16(got&g.Members) > 1 {
				t.Fatalf("dstOverlap group %d (%#x) emitted multiple members in %#x", gIdx, g.Members, got)
			}
		}
	}

	// Out-of-order 3-group chain {1,2}, {3,4}, {2,3} merges transitively into one component {1,2,3,4}.
	dstChain := []LAGGroup{
		{Members: (1 << 1) | (1 << 2), HashSel: LAGHashSMAC},
		{Members: (1 << 3) | (1 << 4), HashSel: LAGHashDMAC},
		{Members: (1 << 2) | (1 << 3), HashSel: LAGHashSIP},
	}
	var seenChain uint16
	for i := range uint8(32) {
		f := buildIPv4L4Frame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, [6]byte{0x02, 0, 0, 0, 5, i}, 17, [4]byte{1, 2, 3, 4}, [4]byte{5, 6, 7, 8}, 1, 2)
		got := ApplyLAG(0, &f, dstChain, 0x003F, 0x003F, 0x003F)
		if got&(1<<5) == 0 || bits.OnesCount16(got&0x001E) != 1 {
			t.Fatalf("dstChain got %#x, want port 5 plus 1 member of {1,2,3,4}", got)
		}
		for gIdx, g := range dstChain {
			if bits.OnesCount16(got&g.Members) > 1 {
				t.Fatalf("dstChain group %d (%#x) emitted multiple members in %#x", gIdx, g.Members, got)
			}
		}
		seenChain |= got & 0x001E
	}
	if bits.OnesCount16(seenChain) < 2 {
		t.Fatalf("dstChain hash did not distribute across merged component: %#x", seenChain)
	}
}
