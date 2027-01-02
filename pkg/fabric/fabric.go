package fabric

import (
	"encoding/binary"
	"hash"
	"maps"
	"slices"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Topology describes the resolved switchcore port geometry for an instantiated chip family.
type Topology struct {
	Family        chip.Family
	ChipID        uint32
	NumChipPorts  uint8
	CPUPort       uint8
	FrontPortMask uint16
}

// Config passes silicon identity and initial L2 identity when constructing a switchcore fabric.
type Config struct {
	ChipID      uint32
	SwitchMAC   [6]byte
	Tracer      *soc.Tracer
	Unsupported soc.UnsupportedReporter
}

// Callbacks wires asynchronous/synchronous switchcore events back into the owning machine.
type Callbacks struct {
	OnSoftReset func()
	OnCPUHalt   func()
	OnCPUTX     func(eth []byte, tag soc.CPUTag, hasTag bool)
}

// Constructor instantiates a switchcore Fabric implementation for a chip family.
type Constructor func(cfg Config, cb Callbacks) (Fabric, error)

// Snapshot is an opaque, immutable capture of a Fabric's volatile state returned by Fabric.Snapshot
// and accepted by Fabric.Restore on a Fabric of the same chip family and topology.
type Snapshot any

// Fabric is the switchcore ASIC + NIC + forwarding contract implemented by each chip family.
type Fabric interface {
	Topology() Topology
	AttachCPU(cpu *mcs51.CPU)
	PumpIRQ(cpu *mcs51.CPU)
	CyclesPerSecond() uint64
	SecondTick() []soc.Egress
	Reset()
	SetPortAttached(port uint8, attached bool)
	SetPortSpeed(port uint8, speed soc.PortSpeed)
	// PortAttachedMask returns the bitmask of valid front chip ports currently attached
	// (subset of Topology().FrontPortMask; excludes CPUPort).
	PortAttachedMask() uint16
	// LinkUpMask returns the bitmask of valid chip ports currently reporting link up,
	// always including internal CPUPort.
	LinkUpMask() uint16
	// AdminEnabledMask returns the bitmask of valid chip ports not administratively disabled,
	// always including CPUPort.
	AdminEnabledMask() uint16
	// IngressActive reports whether port is a valid, admin-enabled, and (on rtl837x) link-up
	// front chip port for switchcore ingress and hardware RX-drop MIB accounting (PortMux software
	// queue drops are tracked separately).
	IngressActive(port uint8) bool
	Ingress(port uint8, frame []byte) []soc.Egress
	CPUTX(frame []byte, tag soc.CPUTag, hasTag bool) []soc.Egress
	InjectCPURX(frame []byte, srcPort, reason uint8) bool
	CPURXTagged(reason uint8) bool
	SwitchMAC() [6]byte
	SetSwitchMAC(mac [6]byte)
	CountTX(port uint8, frame []byte)
	CountRXDrop(port uint8)
	CountTXDrop(port uint8)
	WriteStateHash(h hash.Hash)
	Snapshot() Snapshot
	Restore(s Snapshot) error
}

// RestoreMapU32U16 replaces the entries in *dst with src while reusing *dst's map storage when non-nil.
func RestoreMapU32U16(dst *map[uint32]uint16, src map[uint32]uint16) {
	if *dst == nil {
		*dst = make(map[uint32]uint16, len(src))
	} else {
		clear(*dst)
	}
	maps.Copy(*dst, src)
}

// WriteSortedMapU32U16 writes a length-prefixed map to h in deterministic ascending key order.
func WriteSortedMapU32U16(h hash.Hash, m map[uint32]uint16, buf *[1024]byte) {
	binary.LittleEndian.PutUint64(buf[:8], uint64(len(m)))
	_, _ = h.Write(buf[:8])
	for _, k := range slices.Sorted(maps.Keys(m)) {
		binary.LittleEndian.PutUint32(buf[0:4], k)
		binary.LittleEndian.PutUint16(buf[4:6], m[k])
		_, _ = h.Write(buf[:6])
	}
}

// SetBoundedMapU32U16 updates an existing key in m unconditionally, or inserts a new key while
// len(m) < limit. It returns false without mutating m if inserting would exceed limit.
func SetBoundedMapU32U16(m map[uint32]uint16, key uint32, val uint16, limit int) bool {
	if _, exists := m[key]; !exists && len(m) >= limit {
		return false
	}
	m[key] = val
	return true
}

// SatAdd adds delta to cur, clamping at 0 on underflow and ^T(0) on overflow.
func SatAdd[T ~uint16 | ~uint32](cur T, delta int) T {
	v := uint64(cur)
	if delta < 0 {
		sub := uint64(-int64(delta))
		if v <= sub {
			return 0
		}
		return T(v - sub)
	}
	add := uint64(delta)
	if uint64(^T(0))-v < add {
		return ^T(0)
	}
	return T(v + add)
}
