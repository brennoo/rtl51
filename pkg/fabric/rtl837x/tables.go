package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
)

const (
	l2NumBuckets = 1024
	l2Ways       = 4
	l2SRAMSize   = l2NumBuckets * l2Ways
	l2CAMSize    = 64
	l2TotalSize  = l2SRAMSize + l2CAMSize
)

// l2TblAddrBits encodes a 13-bit L2 table index (0..4095 SRAM, 4096..4159 CAM) into
// RegTblData0 bit 13 (TBL_TYPE: 0=SRAM, 1=CAM) and bits [11:0] (TBL_ADDR).
func l2TblAddrBits(idx int) uint32 {
	return ((uint32(idx) & 0x1000) << 1) | (uint32(idx) & 0x0FFF)
}

// L2HashBucket computes the 10-bit hardware LUT bucket index (0..1023) for keyA/keyB.
// Silicon uses a 60-bit 10-bit XOR-fold over {hi[27:0], keyA[31:0]}, where IVL/L3MC keys keep
// keyB[27:0] and SVL keys mask keyB[27:20] (keeping the 4-bit FID in bits [19:16] and MAC[0..1]).
func L2HashBucket(keyA, keyB uint32) int {
	hi := keyB & 0x000FFFFF
	if (keyB>>28)&3 == 1 || (keyB>>29)&1 != 0 {
		hi = keyB & 0x0FFFFFFF
	}
	k := (uint64(hi) << 32) | uint64(keyA)
	return int((k ^ (k >> 10) ^ (k >> 20) ^ (k >> 30) ^ (k >> 40) ^ (k >> 50)) & (l2NumBuckets - 1))
}

func l2ScopeBits(vid uint16, fid uint8, ivl bool) uint32 {
	if ivl {
		return regmap.RTL837xL2Word1IVLBit | ((uint32(vid) & 0x0FFF) << 16)
	}
	return uint32(fid&0x0F) << 16
}

func encodeL2UnicastScoped(mac [6]byte, vid uint16, fid uint8, ivl bool, port uint8, isStatic bool, age uint8) [3]uint32 {
	w0 := (uint32(mac[2]) << 24) | (uint32(mac[3]) << 16) | (uint32(mac[4]) << 8) | uint32(mac[5])
	w1 := ((uint32(port) & 0x03) << 30) | l2ScopeBits(vid, fid, ivl) | (uint32(mac[0]) << 8) | uint32(mac[1])
	w2 := ((uint32(age) & 0x07) << 2) | ((uint32(port) >> 2) & 0x03)
	if isStatic {
		w2 |= (1 << 16)
	}
	return [3]uint32{w0, w1, w2}
}

// EncodeL2Unicast packs an RTL8373 96-bit IVL L2 unicast LUT entry ([3]uint32 for 0x5CCC..0x5CD4).
func EncodeL2Unicast(mac [6]byte, vid uint16, port uint8, isStatic bool, age uint8) [3]uint32 {
	return encodeL2UnicastScoped(mac, vid, 0, true, port, isStatic, age)
}

// EncodeL2UnicastSVL packs an RTL8373 96-bit SVL L2 unicast LUT entry keyed by (MAC, FID).
func EncodeL2UnicastSVL(mac [6]byte, fid uint8, port uint8, isStatic bool, age uint8) [3]uint32 {
	return encodeL2UnicastScoped(mac, 0, fid, false, port, isStatic, age)
}

// EncodeL2Multicast packs an RTL8373 96-bit IVL or SVL L2 multicast LUT entry.
func EncodeL2Multicast(mac [6]byte, vid uint16, fid uint8, ivl bool, mask uint16) [3]uint32 {
	w0 := (uint32(mac[2]) << 24) | (uint32(mac[3]) << 16) | (uint32(mac[4]) << 8) | uint32(mac[5])
	w1 := ((uint32(mask) & 0x03) << 30) | l2ScopeBits(vid, fid, ivl) | (uint32(mac[0]) << 8) | uint32(mac[1])
	w2 := uint32((mask >> 2) & 0xFF)
	return [3]uint32{w0, w1, w2}
}

// l2Kind classifies a LUT record [RP][RS]. Unicast and L2MC: A = MAC[2..5], B = MAC[0..1] | (VID|FID)<<16 |
// ivl<<29 | port/mask[1:0]<<30. Unicast C = static<<16 | age<<2 | port[3:2]; multicast C[7:0] = mask[9:2].
// L3MC: A = SIP, B[27:0] = DIP, bit 28 set and bit 29 clear.
type l2Kind uint8

const (
	l2Unicast l2Kind = iota
	l2Multicast
	l3Multicast
)

func l2KindOf(rec [3]uint32) l2Kind {
	switch {
	case (rec[1]>>28)&3 == 1:
		return l3Multicast
	case rec[1]&0x100 != 0: // MAC[0] bit 0
		return l2Multicast
	}
	return l2Unicast
}

// l2RecValid: unicast needs a key and a nonzero age or the static bit; multicast entries (both IVL and SVL,
// where bit 29 selects IVL/SVL rather than validity) are valid regardless of bit 29 [SILICON].
func l2RecValid(rec [3]uint32) bool {
	switch l2KindOf(rec) {
	case l3Multicast, l2Multicast:
		return true
	}
	if rec[0] == 0 && (rec[1]&0xFFFF) == 0 {
		return false
	}
	return (rec[2]>>2)&0x07 != 0 || (rec[2]>>16)&0x01 != 0
}

func l2EntryPort(rec [3]uint32) uint8 { return uint8(rec[1]>>30 | (rec[2]&0x03)<<2) }

func l2McastMask(rec [3]uint32) uint16 { return uint16(rec[1]>>30 | (rec[2]&0xFF)<<2) }

// l2LearnPort reports the port a dynamic unicast entry counts against ("auto learning number" [SDK]).
func l2LearnPort(rec [3]uint32) (uint8, bool) {
	if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || (rec[2]>>16)&0x01 != 0 {
		return 0, false
	}
	return l2EntryPort(rec), true
}

func (a *ASIC) isL2EntryValid(idx int) bool {
	return idx >= 0 && idx < len(a.L2Table) && l2RecValid(a.L2Table[idx])
}

func (a *ASIC) countL2(rec [3]uint32, delta int) {
	p, ok := l2LearnPort(rec)
	if !ok {
		return
	}
	a.Regs[RegL2LearnCnt] += uint32(delta)
	if p <= CPUPort { // 0x53AC+4*10 would be L2_TBL_FLUSH_CMD
		a.Regs[RegL2PortLearnCnt+4*uint16(p)] += uint32(delta)
	}
}

// putL2 is the only L2Table mutation: it stores rec at idx (an invalid rec frees the slot) and keeps
// highestL2Idx, RegL2LearnCnt and the per-port counts 0x53AC+4p in sync.
func (a *ASIC) putL2(idx int, rec [3]uint32) {
	fabric.LUTPut(a.L2Table[:], &a.highestL2Idx, idx, rec, l2RecValid, a.countL2)
}

func l2KeyMatch(rec [3]uint32, keyA, keyB uint32) bool {
	if (rec[1]>>28)&3 != (keyB>>28)&3 || rec[0] != keyA {
		return false
	}
	if (keyB>>28)&3 == 1 || (keyB>>29)&1 != 0 {
		return (rec[1]^keyB)&0x0FFFFFFF == 0
	}
	return (rec[1]^keyB)&0x000FFFFF == 0
}

// findL2 returns the valid entry matching keyA/keyB in its hashed 4-way SRAM bucket or 64-entry CAM, or -1.
func (a *ASIC) findL2(keyA, keyB uint32) int {
	base := L2HashBucket(keyA, keyB) * l2Ways
	for way := range l2Ways {
		idx := base + way
		rec := a.L2Table[idx]
		if l2RecValid(rec) && l2KeyMatch(rec, keyA, keyB) {
			return idx
		}
	}
	if a.highestL2Idx >= l2SRAMSize {
		for idx := l2SRAMSize; idx <= a.highestL2Idx; idx++ {
			rec := a.L2Table[idx]
			if l2RecValid(rec) && l2KeyMatch(rec, keyA, keyB) {
				return idx
			}
		}
	}
	return -1
}

// freeL2SlotFor returns the first free way in the hashed 4-way SRAM bucket for (keyA, keyB),
// spilling to the 64-entry CAM (4096..4159) when all 4 SRAM ways are occupied, or -1 when full.
func (a *ASIC) freeL2SlotFor(keyA, keyB uint32) int {
	base := L2HashBucket(keyA, keyB) * l2Ways
	for way := range l2Ways {
		idx := base + way
		if !l2RecValid(a.L2Table[idx]) {
			return idx
		}
	}
	for idx := l2SRAMSize; idx < l2TotalSize; idx++ {
		if !l2RecValid(a.L2Table[idx]) {
			return idx
		}
	}
	return -1
}

// flushL2DynamicPorts clears all dynamic unicast entries learned on ports in pmask without
// consulting RegL2FlushMode/RegL2FlushXID.
func (a *ASIC) flushL2DynamicPorts(pmask uint16) {
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || (rec[2]>>16)&1 != 0 {
			continue
		}
		if (pmask>>l2EntryPort(rec))&1 != 0 {
			a.putL2(i, [3]uint32{})
		}
	}
}

// flushLinkDownPort removes dynamic unicast L2 entries on port (or its LAG when the last
// link-up member goes down) when LINKDOWN_AGEOUT (RegL2Ctrl bit 4, active-low) is enabled.
func (a *ASIC) flushLinkDownPort(port uint8) {
	if a.Regs[RegL2Ctrl]&regmap.RTL837xL2CtrlLinkDownAgeoutDisBit != 0 {
		return
	}
	pmask := uint16(1) << port
	if trunk := a.trunkOf(port); trunk != 0 {
		if (uint16(a.Regs[RegLinksSts]) & trunk) != 0 {
			return
		}
		pmask = trunk
	}
	a.flushL2DynamicPorts(pmask)
}

// flushL2 runs L2_TBL_FLUSH_CMD on the ports in pmask: dynamic unicast entries, static ones too with
// FLUSH_TYPE (0x53DC bit 2), narrowed by FLUSH_MODE 1 (VID) or 2 (FID) from 0x53E0 [SDK][RS].
func (a *ASIC) flushL2(pmask uint32) {
	mode, xid := a.Regs[RegL2FlushMode], a.Regs[RegL2FlushXID]
	filter := fabric.FlushFilter{
		PortMask:      uint16(pmask),
		Mode:          fabric.FlushMode(mode & 3),
		IncludeStatic: mode&4 != 0,
		VID:           uint16(xid & 0x0FFF),
		FID:           uint8((xid >> 16) & 0x0F),
	}
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast {
			continue
		}
		var vid uint16
		var fid uint8
		if rec[1]&regmap.RTL837xL2Word1IVLBit != 0 {
			vid = uint16((rec[1] >> 16) & 0x0FFF)
			fid = uint8((a.VLANTable[vid] >> 20) & 0x0F)
		} else {
			if filter.Mode == fabric.FlushByPortVID {
				continue
			}
			fid = uint8((rec[1] >> 16) & 0x0F)
		}
		if filter.Matches(l2EntryPort(rec), (rec[2]>>16)&1 != 0, vid, fid) {
			a.putL2(i, [3]uint32{})
		}
	}
}

func (a *ASIC) handleL2TableAccess(entry int, isWrite bool) {
	// Physical RTL8372 keeps ENTRY_CLR (bit 18), READ_MTHD, and PORT_NUM sticky across operations
	// (Horaco probe: 0x4140C -> next write 0x41000; SDK dal_rtl8373_lut.c clears bit 18 in software).
	ctrlBits := a.Regs[RegTblData0] & 0x007FC000
	if isWrite {
		if a.Regs[RegTblData0]&regmap.RTL837xTblData0EntryClrBit != 0 {
			if entry >= 0 && entry < len(a.L2Table) {
				a.putL2(entry, [3]uint32{})
				a.Regs[RegTblData0] = ctrlBits | (1 << 12) | l2TblAddrBits(entry)
			} else {
				a.Regs[RegTblData0] = ctrlBits | l2TblAddrBits(entry)
			}
			return
		}
		inA := a.Regs[RegTblDataInA]
		inB := a.Regs[RegTblDataInB]
		inC := a.Regs[RegTblDataInC]
		target := a.findL2(inA, inB)
		if target < 0 {
			target = a.freeL2SlotFor(inA, inB)
		}
		if target >= 0 {
			a.putL2(target, [3]uint32{inA, inB, inC})
			a.Regs[RegTblData0] = ctrlBits | (1 << 12) | l2TblAddrBits(target)
		} else {
			a.Regs[RegTblData0] = ctrlBits
		}
		return
	}

	readMethod := (a.Regs[RegTblData0] >> 14) & 0x0F
	a.Regs[RegTblData0] = ctrlBits // miss unless hit overrides it
	a.Regs[RegL2DataOutA] = 0
	a.Regs[RegL2DataOutB] = 0
	a.Regs[RegL2DataOutC] = 0
	hit := func(idx int) {
		rec := a.L2Table[idx]
		a.Regs[RegL2DataOutA], a.Regs[RegL2DataOutB], a.Regs[RegL2DataOutC] = rec[0], rec[1], rec[2]
		a.Regs[RegTblData0] = ctrlBits | (1 << 12) | l2TblAddrBits(idx)
	}
	switch readMethod {
	case 0: // LUT_READ_METHOD_MAC
		if i := a.findL2(a.Regs[RegTblDataInA], a.Regs[RegTblDataInB]); i >= 0 {
			hit(i)
		}

	case 1: // LUT_READ_METHOD_ADDRESS
		if a.isL2EntryValid(entry) {
			hit(entry)
		} else {
			a.Regs[RegTblData0] = ctrlBits | l2TblAddrBits(entry)
		}

	case 2, 3, 4, 5, 6, 7:
		// Wraps like HW: end-of-table is an index below start (SDK dal_rtl8373_l2_addr_next_get, vendor mac.cgi).
		spa := uint8((ctrlBits >> regmap.RTL837xTblData0PortNumShift) & regmap.RTL837xTblData0PortNumMask)
		limit := a.highestL2Idx + 1
		start := entry
		if start >= limit {
			start = 0
		}
		for offset := range limit {
			idx := (start + offset) % limit
			if !a.isL2EntryValid(idx) {
				continue
			}
			rec := a.L2Table[idx]
			kind := l2KindOf(rec)
			switch readMethod {
			case 2: // LUT_READ_METHOD_NEXT_ADDRESS
			case 3: // LUT_READ_METHOD_NEXT_L2UC
				if kind != l2Unicast {
					continue
				}
			case 4: // LUT_READ_METHOD_NEXT_L2MC
				if kind != l2Multicast {
					continue
				}
			case 5: // LUT_READ_METHOD_NEXT_L3MC
				if kind != l3Multicast {
					continue
				}
			case 6: // LUT_READ_METHOD_NEXT_L2L3MC
				if kind != l2Multicast && kind != l3Multicast {
					continue
				}
			case 7: // LUT_READ_METHOD_NEXT_L2UCSPA
				if kind != l2Unicast || l2EntryPort(rec) != spa {
					continue
				}
			}
			hit(idx)
			return
		}
	}
}
