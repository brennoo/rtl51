package rtl837x

import (
	"errors"
	"fmt"
	"maps"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Snapshot is an opaque, immutable capture of an RTL837x Fabric's volatile state.
type Snapshot struct {
	chipID            uint32
	regs              [65536]uint32
	vlanTable         [4096]uint32
	l2Table           [l2TotalSize][3]uint32
	sdsRegs           map[uint32]uint16
	phyRegs           map[uint32]uint16
	phySRAM           map[uint32]uint16
	pseRegs           [256]byte
	mib               [CPUPort + 1][mibIDs]uint64
	consumed          [CPUPort + 1]uint64
	highestL2Idx      int
	rngState          uint32
	portAttached      [numChipPorts]bool
	portPeerSpeed     [numChipPorts]soc.PortSpeed
	portAdminDisabled uint16
	cyclesPerSecond   uint64
	nic               *soc.NICSnapshot
	mac               [6]byte
	runtimeMAC        [6]byte
	hasRuntimeMAC     bool
	ageClock          fabric.AgeClock
	rldp              fabric.RLDPState
}

// Snapshot captures all RTL837x ASIC, NIC, and Switch state hashed by WriteStateHash.
func (f *Fabric) Snapshot() fabric.Snapshot {
	a := f.ASIC
	return &Snapshot{
		chipID:            a.chipID,
		regs:              a.Regs,
		vlanTable:         a.VLANTable,
		l2Table:           a.L2Table,
		sdsRegs:           maps.Clone(a.SDSRegs),
		phyRegs:           maps.Clone(a.PHYRegs),
		phySRAM:           maps.Clone(a.PHYSRAM),
		pseRegs:           a.PSERegs,
		mib:               a.MIB,
		consumed:          a.Consumed,
		highestL2Idx:      a.highestL2Idx,
		rngState:          a.rngState,
		portAttached:      a.portAttached,
		portPeerSpeed:     a.portPeerSpeed,
		portAdminDisabled: a.portAdminDisabled,
		cyclesPerSecond:   a.cyclesPerSecond.Load(),
		nic:               f.NIC.Core().Snapshot(),
		mac:               f.Switch.MAC,
		runtimeMAC:        f.Switch.runtimeMAC,
		hasRuntimeMAC:     f.Switch.hasRuntimeMAC,
		ageClock:          f.Switch.ageClock,
		rldp:              f.Switch.rldp,
	}
}

// Restore copies s back into f while leaving callbacks, cpu, tracer, and unsupported reporters untouched.
func (f *Fabric) Restore(s fabric.Snapshot) error {
	snap, ok := s.(*Snapshot)
	if !ok || snap == nil || snap.nic == nil {
		return errors.New("rtl837x: invalid or nil fabric snapshot")
	}
	a := f.ASIC
	if snap.chipID != a.chipID {
		return fmt.Errorf("rtl837x: snapshot chipID 0x%08X != 0x%08X", snap.chipID, a.chipID)
	}
	a.Regs = snap.regs
	a.VLANTable = snap.vlanTable
	a.L2Table = snap.l2Table
	fabric.RestoreMapU32U16(&a.SDSRegs, snap.sdsRegs)
	fabric.RestoreMapU32U16(&a.PHYRegs, snap.phyRegs)
	fabric.RestoreMapU32U16(&a.PHYSRAM, snap.phySRAM)
	a.PSERegs = snap.pseRegs
	a.MIB = snap.mib
	a.Consumed = snap.consumed
	a.highestL2Idx = snap.highestL2Idx
	a.rngState = snap.rngState
	a.portAttached = snap.portAttached
	a.portPeerSpeed = snap.portPeerSpeed
	a.portAdminDisabled = snap.portAdminDisabled
	a.cyclesPerSecond.Store(snap.cyclesPerSecond)
	if err := f.NIC.Core().Restore(snap.nic); err != nil {
		return err
	}
	f.Switch.MAC = snap.mac
	f.Switch.runtimeMAC = snap.runtimeMAC
	f.Switch.hasRuntimeMAC = snap.hasRuntimeMAC
	f.Switch.ageClock = snap.ageClock
	f.Switch.rldp = snap.rldp
	return nil
}
