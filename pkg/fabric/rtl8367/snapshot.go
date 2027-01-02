package rtl8367

import (
	"errors"
	"fmt"
	"maps"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Snapshot is an opaque, immutable capture of an RTL8367 Fabric's volatile state.
type Snapshot struct {
	chipID             uint16
	cpuPort            uint8
	frontPortMask      uint16
	regs               [0x10000]uint16
	cvlan              [4096][4]uint16
	l2Table            [LUTSRAMSize][6]uint16
	phyOCP             map[uint32]uint16
	phyRTCTSRAM        map[uint32]uint16
	mib                [mibMaxPorts][MIBPortStride]uint16
	highestL2Idx       int
	l2PortLearnCnt     [mibMaxPorts]uint16
	portPeerSpeed      [mibMaxPorts]soc.PortSpeed
	attachedMask       uint16
	portAdminDisabled  uint16
	bmsrLinkLatchedLow uint8
	cyclesPerSecond    uint64
	nic                *soc.NICSnapshot
	mac                [6]byte
	ageClock           fabric.AgeClock
	rldp               fabric.RLDPState
}

// Snapshot captures all RTL8367 ASIC, NIC, and Switch state hashed by WriteStateHash.
func (f *Fabric) Snapshot() fabric.Snapshot {
	a := f.ASIC
	return &Snapshot{
		chipID:             a.chipID,
		cpuPort:            a.cpuPort,
		frontPortMask:      a.frontPortMask,
		regs:               a.Regs,
		cvlan:              a.CVLAN,
		l2Table:            a.L2Table,
		phyOCP:             maps.Clone(a.PHYOCP),
		phyRTCTSRAM:        maps.Clone(a.PHYRTCTSRAM),
		mib:                a.MIB,
		highestL2Idx:       a.highestL2Idx,
		l2PortLearnCnt:     a.l2PortLearnCnt,
		portPeerSpeed:      a.portPeerSpeed,
		attachedMask:       a.attachedMask,
		portAdminDisabled:  a.portAdminDisabled,
		bmsrLinkLatchedLow: a.bmsrLinkLatchedLow,
		cyclesPerSecond:    a.cyclesPerSecond.Load(),
		nic:                f.NIC.Core().Snapshot(),
		mac:                f.Switch.MAC,
		ageClock:           f.Switch.ageClock,
		rldp:               f.Switch.rldp,
	}
}

// Restore copies s back into f while leaving callbacks, cpu, tracer, and unsupported reporters untouched.
func (f *Fabric) Restore(s fabric.Snapshot) error {
	snap, ok := s.(*Snapshot)
	if !ok || snap == nil || snap.nic == nil {
		return errors.New("rtl8367: invalid or nil fabric snapshot")
	}
	a := f.ASIC
	if snap.chipID != a.chipID || snap.cpuPort != a.cpuPort || snap.frontPortMask != a.frontPortMask {
		return fmt.Errorf("rtl8367: snapshot geometry (0x%04X,%d,0x%04X) != (0x%04X,%d,0x%04X)",
			snap.chipID, snap.cpuPort, snap.frontPortMask, a.chipID, a.cpuPort, a.frontPortMask)
	}
	a.Regs = snap.regs
	a.CVLAN = snap.cvlan
	a.L2Table = snap.l2Table
	fabric.RestoreMapU32U16(&a.PHYOCP, snap.phyOCP)
	fabric.RestoreMapU32U16(&a.PHYRTCTSRAM, snap.phyRTCTSRAM)
	a.MIB = snap.mib
	a.highestL2Idx = snap.highestL2Idx
	a.l2PortLearnCnt = snap.l2PortLearnCnt
	a.portPeerSpeed = snap.portPeerSpeed
	a.attachedMask = snap.attachedMask
	a.portAdminDisabled = snap.portAdminDisabled
	a.bmsrLinkLatchedLow = snap.bmsrLinkLatchedLow
	a.cyclesPerSecond.Store(snap.cyclesPerSecond)
	if err := f.NIC.Core().Restore(snap.nic); err != nil {
		return err
	}
	f.Switch.MAC = snap.mac
	f.Switch.ageClock = snap.ageClock
	f.Switch.rldp = snap.rldp
	return nil
}
