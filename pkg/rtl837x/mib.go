package rtl837x

// Port MIB counter ids, numbered as the SDK's rtk_stat_port_type_t. The hardware MIB_ID is id/2: the
// ids below 16 and the good-packet counts are 64-bit and take both ids of their slot (the value is
// kept at the even one); the rest are 32-bit pairs sharing a slot.
const (
	mibIfInOctets         = 0
	mibIfOutOctets        = 2
	mibIfInUcastPkts      = 4  // multicast and broadcast follow at 6 and 8
	mibIfOutUcastPkts     = 10 // multicast and broadcast follow at 12 and 14
	mibIfOutDiscards      = 16
	mibTxBroadcastPkts    = 28
	mibTxMulticastPkts    = 29
	mibTxPkts64Octets     = 41 // tx size buckets continue at 43, 45, 47, 49, 51
	mibRxPkts64Octets     = 42 // rx size buckets continue at 44, 46, 48, 50, 52
	mibTxPkts1519toMax    = 55
	mibRxPkts1519toMax    = 56
	mibTxGoodCnt          = 92
	mibRxGoodCnt          = 94
	mibTxGoodCntPHY       = 98
	mibRxGoodCntPHYLastID = 101
	mibCounters           = 104

	mibFirst32BitID = 16
	ethernetFCSLen  = 4
)

// mibSizeBucketLimits are the upper octet bounds of the six etherStatsPkts size buckets.
var mibSizeBucketLimits = [...]uint64{64, 127, 255, 511, 1023, 1518}

// frameClass indexes the unicast, multicast and broadcast counter of a group.
type frameClass int

const (
	classUnicast frameClass = iota
	classMulticast
	classBroadcast
)

func classOf(frame []byte) frameClass {
	switch {
	case frame[0]&1 == 0:
		return classUnicast
	case [6]byte(frame[:6]) == [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}:
		return classBroadcast
	}
	return classMulticast
}

func mibIs64Bit(id uint32) bool {
	return id < mibFirst32BitID || (id >= mibTxGoodCnt && id <= mibRxGoodCnt+1) || (id >= mibTxGoodCntPHY && id <= mibRxGoodCntPHYLastID)
}

// readMIB returns the INDIRECT_ACCESS result words for hardware MIB id hw on port: 0x0F64 then 0x0F68.
// A 64-bit counter is split high word first; a 32-bit pair returns its even id then its odd id [SDK].
func (a *ASIC) readMIB(port uint8, hw uint32) (f64, f68 uint32) {
	id := hw * 2
	if port > CPUPort || id+1 >= mibCounters {
		return 0, 0
	}
	if mibIs64Bit(id) {
		v := a.MIB[port][id]
		return uint32(v >> 32), uint32(v)
	}
	return uint32(a.MIB[port][id]), uint32(a.MIB[port][id+1])
}

// FrameDirection says whether a counted frame was received or transmitted on its port.
type FrameDirection bool

const (
	FrameReceived    FrameDirection = false
	FrameTransmitted FrameDirection = true
)

// CountFrame records one good frame on port. Octets and size buckets include the 4-byte FCS the
// emulated frame does not carry.
func (a *ASIC) CountFrame(port uint8, frame []byte, dir FrameDirection) {
	if port > CPUPort || len(frame) < 6 {
		return
	}
	m := &a.MIB[port]
	octets := uint64(len(frame) + ethernetFCSLen)
	bucket := 0
	for bucket < len(mibSizeBucketLimits) && octets > mibSizeBucketLimits[bucket] {
		bucket++
	}
	oversize := bucket == len(mibSizeBucketLimits)
	class := classOf(frame)

	if dir == FrameReceived {
		m[mibIfInOctets] += octets
		m[mibIfInUcastPkts+2*int(class)]++
		m[mibRxGoodCnt]++
		if oversize {
			m[mibRxPkts1519toMax]++
		} else {
			m[mibRxPkts64Octets+2*bucket]++
		}
		return
	}
	m[mibIfOutOctets] += octets
	m[mibIfOutUcastPkts+2*int(class)]++
	m[mibTxGoodCnt]++
	switch class {
	case classMulticast:
		m[mibTxMulticastPkts]++
	case classBroadcast:
		m[mibTxBroadcastPkts]++
	}
	if oversize {
		m[mibTxPkts1519toMax]++
	} else {
		m[mibTxPkts64Octets+2*bucket]++
	}
}

// resetMIB clears the counters of one port.
func (a *ASIC) resetMIB(port uint32) {
	if port <= CPUPort {
		a.MIB[port] = [mibCounters]uint64{}
	}
}
