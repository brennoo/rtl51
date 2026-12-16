package rtl8367

import "github.com/brennoo/rtl51/pkg/fabric"

type l2Kind uint8

const (
	l2Unicast l2Kind = iota
	l2Multicast
	l3Multicast
)

func encodeMACWords(mac [6]byte) (w0, w1, w2 uint16) {
	w0 = (uint16(mac[4]) << 8) | uint16(mac[5])
	w1 = (uint16(mac[2]) << 8) | uint16(mac[3])
	w2 = (uint16(mac[0]) << 8) | uint16(mac[1])
	return w0, w1, w2
}

func decodeMACWords(rec [6]uint16) [6]byte {
	return [6]byte{
		byte(rec[2] >> 8), byte(rec[2]),
		byte(rec[1] >> 8), byte(rec[1]),
		byte(rec[0] >> 8), byte(rec[0]),
	}
}

// EncodeL2Unicast packs an RTL8367C/RTL8370B 6-word L2 unicast LUT entry for TABLE_WRITE_DATA0..5.
func EncodeL2Unicast(mac [6]byte, vid uint16, fid uint8, ivl bool, port uint8, isStatic bool, age uint8) [6]uint16 {
	var rec [6]uint16
	rec[0], rec[1], rec[2] = encodeMACWords(mac)
	rec[3] = vid & 0x0FFF
	if ivl {
		rec[3] |= L2Word3IVLBit
	}
	if port&0x08 != 0 {
		rec[3] |= L2Word3SPA3Bit
	}
	rec[4] = (uint16(fid&0x0F) << L2Word4FIDShift) |
		(uint16(port&0x07) << L2Word4SPALowShift) |
		(uint16(age&0x07) << L2Word4AgeShift)
	if isStatic {
		rec[4] |= L2Word4StaticBit
	}
	return rec
}

// EncodeL2Multicast packs an RTL8367C/RTL8370B 6-word L2 multicast LUT entry.
func EncodeL2Multicast(mac [6]byte, vid uint16, fid uint8, ivl bool, mbr uint16) [6]uint16 {
	var rec [6]uint16
	rec[0], rec[1], rec[2] = encodeMACWords(mac)
	scope := uint16(fid & 0x0F)
	if ivl {
		scope = (vid & 0x0FFF) | L2Word3IVLBit
	}
	rec[3] = scope | (((mbr >> 8) & 0x0003) << 14)
	rec[4] = mbr & 0x00FF
	rec[5] = ((mbr >> 10) & 0x0001) << 7
	return rec
}

// EncodeIPMCv4 packs an RTL8367C/RTL8370B 6-word L3 IPv4 multicast (SIP, DIP) LUT entry.
func EncodeIPMCv4(sip, dip [4]byte, mbr uint16) [6]uint16 {
	var rec [6]uint16
	rec[0] = (uint16(sip[2]) << 8) | uint16(sip[3])
	rec[1] = (uint16(sip[0]) << 8) | uint16(sip[1])
	rec[2] = (uint16(dip[2]) << 8) | uint16(dip[3])
	rec[3] = (uint16(dip[0]&0x0F) << 8) | uint16(dip[1]) | L2Word3L3LookupBit | (((mbr >> 8) & 0x0003) << 14)
	rec[4] = mbr & 0x00FF
	rec[5] = ((mbr >> 10) & 0x0001) << 7
	return rec
}

// DecodeL2Unicast unpacks a 6-word L2 unicast LUT entry.
func DecodeL2Unicast(rec [6]uint16) (mac [6]byte, vid uint16, fid uint8, ivl bool, port uint8, isStatic bool, age uint8) {
	mac = decodeMACWords(rec)
	vid = rec[3] & 0x0FFF
	ivl = rec[3]&L2Word3IVLBit != 0
	fid = uint8((rec[4] & L2Word4FIDMask) >> L2Word4FIDShift)
	port = l2EntryPort(rec)
	isStatic = l2EntryStatic(rec)
	age = l2EntryAge(rec)
	return mac, vid, fid, ivl, port, isStatic, age
}

func l2KindOf(rec [6]uint16) l2Kind {
	if rec[3]&L2Word3L3LookupBit != 0 {
		return l3Multicast
	}
	if rec[2]&0x0100 != 0 {
		return l2Multicast
	}
	return l2Unicast
}

func l2EntryPort(rec [6]uint16) uint8 {
	p := uint8((rec[4] & L2Word4SPALowMask) >> L2Word4SPALowShift)
	if rec[3]&L2Word3SPA3Bit != 0 {
		p |= 0x08
	}
	return p
}

func l2EntryAge(rec [6]uint16) uint8 {
	return uint8((rec[4] & L2Word4AgeMask) >> L2Word4AgeShift)
}

func l2EntryStatic(rec [6]uint16) bool {
	return rec[4]&L2Word4StaticBit != 0 || rec[5]&L2Word5NoSALearnBit != 0
}

func l2EntrySABlock(rec [6]uint16) bool {
	return rec[4]&L2Word4SABlockBit != 0
}

func l2EntryDABlock(rec [6]uint16) bool {
	return rec[5]&L2Word5DABlockBit != 0
}

func l2McastMask(rec [6]uint16) uint16 {
	return (rec[4] & 0x00FF) | (((rec[3] >> 14) & 0x0003) << 8) | (((rec[5] >> 7) & 0x0001) << 10)
}

func l2RecValid(rec [6]uint16) bool {
	switch l2KindOf(rec) {
	case l3Multicast, l2Multicast:
		return l2McastMask(rec) != 0
	default:
		if rec[0] == 0 && rec[1] == 0 && rec[2] == 0 {
			return false
		}
		return l2EntryAge(rec) != 0 || l2EntryStatic(rec)
	}
}

func l2LearnPort(rec [6]uint16) (uint8, bool) {
	if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || l2EntryStatic(rec) {
		return 0, false
	}
	return l2EntryPort(rec), true
}

func l2KeyMatch(aRec, bRec [6]uint16) bool {
	k := l2KindOf(aRec)
	if k != l2KindOf(bRec) {
		return false
	}
	if aRec[0] != bRec[0] || aRec[1] != bRec[1] || aRec[2] != bRec[2] {
		return false
	}
	if k == l3Multicast {
		return (aRec[3]^bRec[3])&0x3FFF == 0
	}
	ivlA := aRec[3]&L2Word3IVLBit != 0
	ivlB := bRec[3]&L2Word3IVLBit != 0
	if ivlA != ivlB {
		return false
	}
	if ivlA {
		return (aRec[3]^bRec[3])&0x0FFF == 0
	}
	if k == l2Multicast {
		return (aRec[3]^bRec[3])&0x000F == 0
	}
	return (aRec[4]^bRec[4])&L2Word4FIDMask == 0
}

func encodeTableStatus(addr int, hit bool) uint16 {
	var st uint16
	if hit {
		st |= TableStatusHitBit
	}
	u := uint16(addr)
	st |= u & TableStatusAddrLowMask
	if u&(1<<11) != 0 {
		st |= TableStatusAddr11Bit
	}
	if u&(1<<12) != 0 {
		st |= TableStatusAddr12Bit
	}
	return st
}

// ResetL2Table clears the hardware L2 LUT SRAM and dynamic learn counters.
func (a *ASIC) ResetL2Table() {
	clear(a.L2Table[:])
	a.highestL2Idx = 0
	a.l2LearnCnt = 0
	clear(a.l2PortLearnCnt[:])
}

func (a *ASIC) isL2EntryValid(idx int) bool {
	return idx >= 0 && idx < len(a.L2Table) && l2RecValid(a.L2Table[idx])
}

func (a *ASIC) countL2(rec [6]uint16, delta int) {
	p, ok := l2LearnPort(rec)
	if !ok {
		return
	}
	a.l2LearnCnt += uint16(delta)
	if p < mibMaxPorts {
		a.l2PortLearnCnt[p] += uint16(delta)
	}
}

func (a *ASIC) putL2(idx int, rec [6]uint16) {
	fabric.LUTPut(a.L2Table[:], &a.highestL2Idx, idx, rec, l2RecValid, a.countL2)
}

func (a *ASIC) findL2(key [6]uint16) int {
	return fabric.LUTFind(a.L2Table[:], a.highestL2Idx, l2RecValid, func(rec [6]uint16) bool {
		return l2KeyMatch(rec, key)
	})
}

func (a *ASIC) freeL2Slot() int {
	return fabric.LUTFreeSlot(a.L2Table[:], l2RecValid)
}

// LookupL2Unicast finds the valid unicast LUT entry matching (mac, vid/fid, ivl).
func (a *ASIC) LookupL2Unicast(mac [6]byte, vid uint16, fid uint8, ivl bool) ([6]uint16, bool) {
	if fabric.IsMulticastMAC(mac) {
		return [6]uint16{}, false
	}
	probe := EncodeL2Unicast(mac, vid, fid, ivl, 0, false, 0)
	if idx := a.findL2(probe); idx >= 0 && l2KindOf(a.L2Table[idx]) == l2Unicast {
		return a.L2Table[idx], true
	}
	return [6]uint16{}, false
}

// LookupL2Multicast finds the valid L2 multicast LUT entry matching (mac, vid/fid, ivl).
func (a *ASIC) LookupL2Multicast(mac [6]byte, vid uint16, fid uint8, ivl bool) ([6]uint16, bool) {
	if !fabric.IsMulticastMAC(mac) || fabric.IsBroadcastMAC(mac) {
		return [6]uint16{}, false
	}
	probe := EncodeL2Multicast(mac, vid, fid, ivl, 0)
	if idx := a.findL2(probe); idx >= 0 && l2KindOf(a.L2Table[idx]) == l2Multicast {
		return a.L2Table[idx], true
	}
	return [6]uint16{}, false
}

// LookupIPMCv4 finds a valid L3 IPv4 multicast entry matching exact (sip, dip) or (*, dip).
func (a *ASIC) LookupIPMCv4(sip, dip [4]byte) ([6]uint16, bool) {
	probe := EncodeIPMCv4(sip, dip, 0)
	wantWild := sip != ([4]byte{})
	wildIdx := -1
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l3Multicast {
			continue
		}
		if rec[2] != probe[2] || (rec[3]^probe[3])&0x3FFF != 0 {
			continue
		}
		if rec[0] == probe[0] && rec[1] == probe[1] {
			return rec, true
		}
		if wantWild && wildIdx < 0 && rec[0] == 0 && rec[1] == 0 {
			wildIdx = i
		}
	}
	if wildIdx >= 0 {
		return a.L2Table[wildIdx], true
	}
	return [6]uint16{}, false
}

// L2LearnCount returns the current number of dynamically learned unicast LUT entries.
func (a *ASIC) L2LearnCount() uint16 {
	return a.l2LearnCnt
}

// PortLearnCount returns the number of dynamically learned unicast LUT entries currently on port.
func (a *ASIC) PortLearnCount(port uint8) uint16 {
	if port >= mibMaxPorts {
		return 0
	}
	return a.l2PortLearnCnt[port]
}

// PortLearnLimitReg returns the switchcore register address holding the dynamic learn limit
// for chip port (0x0A20..0x0A27 for ports 0..7, 0x0A2A..0x0A2C for ports 8..10).
func PortLearnLimitReg(port uint8) uint16 {
	if port >= 8 {
		return RegLUTPort8LearnLimit + uint16(port-8)
	}
	return RegLUTPort0LearnLimit + uint16(port)
}

// PortLearnLimit returns the configured maximum dynamic LUT entry count for port.
func (a *ASIC) PortLearnLimit(port uint8) uint16 {
	if port >= mibMaxPorts {
		return 0
	}
	return a.Regs[PortLearnLimitReg(port)] & 0x1FFF
}

// LearnOverAction returns the configured action when a port reaches its dynamic learn limit.
func (a *ASIC) LearnOverAction() fabric.LearnOverAction {
	v := (a.Regs[RegPortSecurityCtrl] & PortSecurityLearnOverActMask) >> PortSecurityLearnOverActShift
	return fabric.LearnOverAction(v)
}

var lutAgeUnitSeconds = [4]uint32{50, 15, 5, 1}

// LUTAgingStepSeconds returns the interval in seconds between dynamic LUT age decrements,
// or 0 when automatic aging is disabled via RegLUTCfg bit 0.
func (a *ASIC) LUTAgingStepSeconds() uint32 {
	cfg := a.Regs[RegLUTCfg]
	if cfg&LUTCfgAutoAgeDisableBit != 0 {
		return 0
	}
	speed := (cfg & LUTCfgAgeUnitMask) >> LUTCfgAgeUnitShift
	timer := uint32((cfg & LUTCfgAgeTimerMask) >> LUTCfgAgeTimerShift)
	return lutAgeUnitSeconds[speed] * (timer + 1)
}

// FlushL2 clears unicast LUT entries matching filter.
func (a *ASIC) FlushL2(filter fabric.FlushFilter) {
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast {
			continue
		}
		vid := rec[3] & 0x0FFF
		fid := uint8((rec[4] & L2Word4FIDMask) >> L2Word4FIDShift)
		if filter.Matches(l2EntryPort(rec), l2EntryStatic(rec), vid, fid) {
			a.putL2(i, [6]uint16{})
		}
	}
}

func (a *ASIC) flushL2FromRegs(pmask uint16) {
	ctrl0 := a.Regs[RegL2FlushCtrl0]
	ctrl1 := a.Regs[RegL2FlushCtrl1]
	a.FlushL2(fabric.FlushFilter{
		PortMask:      pmask,
		Mode:          fabric.FlushMode(ctrl1 & L2FlushModeMask),
		IncludeStatic: ctrl1&L2FlushTypeBit != 0,
		VID:           ctrl0 & 0x0FFF,
		FID:           uint8(ctrl0 >> 12),
	})
}

func (a *ASIC) handleL2TableAccess(ctrl uint16) {
	if ctrl&TableCmdWrite != 0 {
		var in [6]uint16
		for i := range uint16(6) {
			in[i] = a.Regs[RegTableWriteData0+i]
		}
		idx := a.findL2(in)
		if !l2RecValid(in) {
			if idx >= 0 {
				a.putL2(idx, [6]uint16{})
				a.Regs[RegTableAccessStatus] = encodeTableStatus(idx, true)
			} else {
				a.Regs[RegTableAccessStatus] = 0
			}
			return
		}
		if idx < 0 {
			idx = a.freeL2Slot()
		}
		if idx >= 0 {
			a.putL2(idx, in)
			a.Regs[RegTableAccessStatus] = encodeTableStatus(idx, true)
		} else {
			a.Regs[RegTableAccessStatus] = 0
		}
		return
	}

	for i := range uint16(6) {
		a.Regs[RegTableReadData0+i] = 0
	}
	a.Regs[RegTableAccessStatus] = 0

	method := uint8((ctrl & TableAccessMethodMask) >> TableAccessMethodShift)
	addr := int(a.Regs[RegTableAccessAddr] & 0x1FFF)
	spa := uint8((ctrl & TableAccessSPAMask) >> TableAccessSPAShift)

	hit := func(idx int) {
		rec := a.L2Table[idx]
		for i := range uint16(6) {
			a.Regs[RegTableReadData0+i] = rec[i]
		}
		if a.chipID == ChipIDRTL8367C {
			a.Regs[RegTableReadData0+5] |= L2Word5ValidBit
		}
		a.Regs[RegTableAccessStatus] = encodeTableStatus(idx, true)
	}

	switch method {
	case LUTReadMethodMAC:
		var in [6]uint16
		for i := range uint16(6) {
			in[i] = a.Regs[RegTableWriteData0+i]
		}
		if idx := a.findL2(in); idx >= 0 {
			hit(idx)
		}
	case LUTReadMethodAddress:
		if a.isL2EntryValid(addr) {
			hit(addr)
		}
	case LUTReadMethodNextAddress, LUTReadMethodNextL2UC, LUTReadMethodNextL2MC, LUTReadMethodNextL3MC, LUTReadMethodNextL2L3MC, LUTReadMethodNextL2UCSPA:
		for idx := addr; idx <= a.highestL2Idx; idx++ {
			if !a.isL2EntryValid(idx) {
				continue
			}
			rec := a.L2Table[idx]
			kind := l2KindOf(rec)
			switch method {
			case LUTReadMethodNextAddress:
			case LUTReadMethodNextL2UC:
				if kind != l2Unicast {
					continue
				}
			case LUTReadMethodNextL2MC:
				if kind != l2Multicast {
					continue
				}
			case LUTReadMethodNextL3MC:
				if kind != l3Multicast {
					continue
				}
			case LUTReadMethodNextL2L3MC:
				if kind == l2Unicast {
					continue
				}
			case LUTReadMethodNextL2UCSPA:
				if kind != l2Unicast || l2EntryPort(rec) != spa {
					continue
				}
			}
			hit(idx)
			return
		}
	}
}
