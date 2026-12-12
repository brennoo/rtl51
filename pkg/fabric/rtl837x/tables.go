package rtl837x

// EncodeL2Unicast packs an RTL8373 96-bit L2 unicast LUT entry ([3]uint32 for 0x5CCC..0x5CD4).
func EncodeL2Unicast(mac [6]byte, vid uint16, port uint8, isStatic bool, age uint8) [3]uint32 {
	w0 := (uint32(mac[2]) << 24) | (uint32(mac[3]) << 16) | (uint32(mac[4]) << 8) | uint32(mac[5])
	w1 := ((uint32(port) & 0x03) << 30) | (1 << 29) | ((uint32(vid) & 0x0FFF) << 16) | (uint32(mac[0]) << 8) | uint32(mac[1])
	w2 := ((uint32(age) & 0x07) << 2) | ((uint32(port) >> 2) & 0x03)
	if isStatic {
		w2 |= (1 << 16)
	}
	return [3]uint32{w0, w1, w2}
}

// l2Kind classifies a LUT record [RP][RS]. Unicast and L2MC: A = MAC[2..5], B = MAC[0..1] | VID<<16 |
// valid<<29 | port/mask[1:0]<<30. Unicast C = static<<16 | age<<2 | port[3:2]; multicast C[7:0] = mask[9:2].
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

// l2RecValid: unicast needs a key and a nonzero age or the static bit; multicast entries have no age and
// are valid on bit 29 (L2MC) or bit 28 (L3MC) [RP][RS].
func l2RecValid(rec [3]uint32) bool {
	switch l2KindOf(rec) {
	case l3Multicast:
		return true
	case l2Multicast:
		return rec[1]&(1<<29) != 0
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
	if !l2RecValid(rec) {
		rec = [3]uint32{}
	}
	a.countL2(a.L2Table[idx], -1)
	a.L2Table[idx] = rec
	a.countL2(rec, 1)
	if rec != ([3]uint32{}) {
		a.highestL2Idx = max(a.highestL2Idx, idx)
	}
	for a.highestL2Idx > 0 && !a.isL2EntryValid(a.highestL2Idx) {
		a.highestL2Idx--
	}
}

// findL2 returns the valid entry whose key (word A, word B bits 28:0) matches, or -1.
func (a *ASIC) findL2(keyA, keyB uint32) int {
	for i := range a.highestL2Idx + 1 {
		if a.L2Table[i][0] == keyA && (a.L2Table[i][1]^keyB)&0x1FFFFFFF == 0 && a.isL2EntryValid(i) {
			return i
		}
	}
	return -1
}

// freeL2Slot returns the first free SRAM slot, or -1 when SRAM is full (CAM is never allocated).
func (a *ASIC) freeL2Slot() int {
	for i := range a.L2Table {
		if !a.isL2EntryValid(i) {
			return i
		}
	}
	return -1
}

// flushL2 runs L2_TBL_FLUSH_CMD on the ports in pmask: dynamic unicast entries, static ones too with
// FLUSH_TYPE (0x53DC bit 2), narrowed by FLUSH_MODE 1 (VID) or 2 (FID) from 0x53E0 [SDK][RS].
func (a *ASIC) flushL2(pmask uint32) {
	mode, xid := a.Regs[RegL2FlushMode], a.Regs[RegL2FlushXID]
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || ((rec[2]>>16)&1 != 0 && mode&4 == 0) {
			continue
		}
		vid := (rec[1] >> 16) & 0x0FFF
		switch {
		case pmask>>l2EntryPort(rec)&1 == 0:
		case mode&3 == 1 && vid != xid&0x0FFF:
		case mode&3 == 2 && (a.VLANTable[vid]>>20)&0x0F != (xid>>16)&0x0F:
		default:
			a.putL2(i, [3]uint32{})
		}
	}
}

func (a *ASIC) handleL2TableAccess(entry int, isWrite bool) {
	readMethodBits := a.Regs[RegTblData0] & 0x0003C000
	if isWrite {
		inA := a.Regs[RegTblDataInA]
		inB := a.Regs[RegTblDataInB]
		inC := a.Regs[RegTblDataInC]
		target := a.findL2(inA, inB)
		if target < 0 {
			// entry is 13 bits wide; CAM and out-of-range slots fall back to the first free SRAM one.
			if entry >= 0 && entry < len(a.L2Table) && !a.isL2EntryValid(entry) {
				target = entry
			} else {
				target = a.freeL2Slot()
			}
		}
		if target >= 0 {
			a.putL2(target, [3]uint32{inA, inB, inC})
			a.Regs[RegTblData0] = readMethodBits | (1 << 12) | uint32(target)
		} else {
			a.Regs[RegTblData0] = readMethodBits
		}
		return
	}

	readMethod := (a.Regs[RegTblData0] >> 14) & 0x0F
	a.Regs[RegTblData0] = readMethodBits // miss unless hit overrides it
	a.Regs[RegL2DataOutA] = 0
	a.Regs[RegL2DataOutB] = 0
	a.Regs[RegL2DataOutC] = 0
	hit := func(idx int) {
		rec := a.L2Table[idx]
		a.Regs[RegL2DataOutA], a.Regs[RegL2DataOutB], a.Regs[RegL2DataOutC] = rec[0], rec[1], rec[2]
		a.Regs[RegTblData0] = readMethodBits | (1 << 12) | uint32(idx)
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
			// TBL_ADDR is 12 bits, so a CAM index must not leak into the hit bit.
			a.Regs[RegTblData0] = readMethodBits | (uint32(entry) & 0x0FFF)
		}

	case 2, 3: // LUT_READ_METHOD_NEXT_ADDRESS, LUT_READ_METHOD_NEXT_L2UC
		// Wraps like HW: end-of-table is an index below start (SDK dal_rtl8373_l2_addr_next_get, vendor mac.cgi).
		// NEXT_L2UC skips multicast entries (SDK name; RS measured the L3MC skip).
		limit := a.highestL2Idx + 1
		start := entry
		if start >= limit {
			start = 0
		}
		for offset := range limit {
			idx := (start + offset) % limit
			if a.isL2EntryValid(idx) && (readMethod == 2 || l2KindOf(a.L2Table[idx]) == l2Unicast) {
				hit(idx)
				return
			}
		}
		// Other methods (multicast / L3 table searches) always miss.
	}
}
