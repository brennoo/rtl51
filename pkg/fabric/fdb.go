package fabric

import (
	"encoding/binary"
	"hash"
)

var (
	broadcastMAC = [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	zeroMAC      [6]byte
)

// IsBroadcastMAC reports whether mac is the Ethernet broadcast address FF:FF:FF:FF:FF:FF.
func IsBroadcastMAC(mac [6]byte) bool {
	return mac == broadcastMAC
}

// IsMulticastMAC reports whether mac has the group/multicast I/G bit set (including broadcast).
func IsMulticastMAC(mac [6]byte) bool {
	return mac[0]&1 != 0
}

// IsLearnableSourceMAC reports whether sa may be dynamically learned in an L2 FDB
// (unicast, non-zero, and distinct from the switch's own CPU/management MAC).
func IsLearnableSourceMAC(sa, switchMAC [6]byte) bool {
	return !IsMulticastMAC(sa) && sa != zeroMAC && sa != switchMAC
}

// FlushMode selects which key field narrows a hardware L2 table flush.
type FlushMode uint8

const (
	FlushByPort    FlushMode = 0
	FlushByPortVID FlushMode = 1
	FlushByPortFID FlushMode = 2
)

// FlushFilter describes which learned unicast FDB entries match a hardware flush operation.
type FlushFilter struct {
	PortMask      uint16
	Mode          FlushMode
	IncludeStatic bool
	VID           uint16
	FID           uint8
}

// Matches reports whether an FDB entry with (port, isStatic, vid, fid) should be removed by f.
func (f FlushFilter) Matches(port uint8, isStatic bool, vid uint16, fid uint8) bool {
	if (isStatic && !f.IncludeStatic) || port >= 16 || (f.PortMask>>port)&1 == 0 {
		return false
	}
	switch f.Mode {
	case FlushByPortVID:
		return vid&0x0FFF == f.VID&0x0FFF
	case FlushByPortFID:
		return fid&0x0F == f.FID&0x0F
	default:
		return true
	}
}

// LearnOverAction configures what happens when a frame arrives from a source MAC that would exceed
// a port's learn limit or hit a full LUT slot.
type LearnOverAction uint8

const (
	LearnOverForward LearnOverAction = 0
	LearnOverDrop    LearnOverAction = 1
	LearnOverTrap    LearnOverAction = 2
)

// AgeClock tracks 1 Hz SecondTick calls against a configurable aging-step interval in seconds.
type AgeClock struct {
	ticks uint32
}

// Reset zeroes the accumulated tick counter.
func (c *AgeClock) Reset() {
	c.ticks = 0
}

// WriteStateHash writes the deterministic serialized AgeClock state to h.
func (c *AgeClock) WriteStateHash(h hash.Hash) {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], c.ticks)
	_, _ = h.Write(buf[:])
}

// Step advances c by 1 second and returns true whenever interval seconds have elapsed.
// An interval of 0 disables periodic aging and always returns false.
func (c *AgeClock) Step(interval uint32) bool {
	if interval == 0 {
		return false
	}
	c.ticks++
	if c.ticks < interval {
		return false
	}
	c.ticks = 0
	return true
}

// LUTPut writes rec at idx in table (zeroing invalid entries so slots become free), invokes
// onCount for old (-1) and new (+1) entries if non-nil, and keeps highest synchronized with the
// highest populated index.
func LUTPut[T comparable](table []T, highest *int, idx int, rec T, valid func(T) bool, onCount func(T, int)) {
	var zero T
	if idx < 0 || idx >= len(table) {
		return
	}
	if !valid(rec) {
		rec = zero
	}
	if onCount != nil {
		onCount(table[idx], -1)
	}
	table[idx] = rec
	if onCount != nil {
		onCount(rec, 1)
	}
	if rec != zero {
		*highest = max(*highest, idx)
	}
	for *highest > 0 && !valid(table[*highest]) {
		*highest--
	}
}

// LUTFind returns the lowest index in [0, highest] whose entry is valid and satisfies match, or -1.
func LUTFind[T any](table []T, highest int, valid, match func(T) bool) int {
	limit := min(highest+1, len(table))
	for i := range limit {
		if valid(table[i]) && match(table[i]) {
			return i
		}
	}
	return -1
}

// LUTFreeSlot returns the lowest index in table that is not currently valid, or -1 if full.
func LUTFreeSlot[T any](table []T, valid func(T) bool) int {
	for i := range table {
		if !valid(table[i]) {
			return i
		}
	}
	return -1
}
