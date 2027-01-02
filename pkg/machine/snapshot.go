package machine

import (
	"errors"
	"fmt"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Snapshot is an opaque, immutable capture of a Machine's full guest-visible and
// hidden internal state. Multiple goroutines may share one read-only *Snapshot to
// restore independent worker Machines safely.
type Snapshot struct {
	family       chip.Family
	chipID       uint32
	numChipPorts uint8
	cpuPort      uint8
	flashLen     int

	cpu    *mcs51.Snapshot
	banker *soc.CodeBankerSnapshot
	flash  *soc.FlashSnapshot
	uart   *soc.UARTSnapshot
	ports  *soc.PortMuxSnapshot
	fabric fabric.Snapshot

	lastResetCycle uint64
	resetCount     uint64
	secCycleAccum  uint64
	secRate        uint64
	emuTimeUs      uint64
	emuTimeRem     uint64
	emuTimeCycle   uint64
}

// Snapshot captures all guest state needed to restore m exactly via Restore.
// Pending Schedule events, hooks, callbacks, tracers, writers, and UnsupportedTracker
// are excluded.
func (m *Machine) Snapshot() *Snapshot {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	topo := m.Fabric.Topology()
	return &Snapshot{
		family:         topo.Family,
		chipID:         topo.ChipID,
		numChipPorts:   topo.NumChipPorts,
		cpuPort:        topo.CPUPort,
		flashLen:       len(m.Flash.Data),
		cpu:            m.CPU.Snapshot(),
		banker:         m.Banker.Snapshot(),
		flash:          m.Flash.Snapshot(),
		uart:           m.UART.Snapshot(),
		ports:          m.ports.Snapshot(),
		fabric:         m.Fabric.Snapshot(),
		lastResetCycle: m.lastResetCycle,
		resetCount:     m.resetCount.Load(),
		secCycleAccum:  m.secCycleAccum,
		secRate:        m.secRate,
		emuTimeUs:      m.emuTimeUs,
		emuTimeRem:     m.emuTimeRem,
		emuTimeCycle:   m.emuTimeCycle,
	}
}

// Restore restores s into m in place, preserving all wiring (hooks, callbacks, code
// window pointers, egressSink, pcap, tracer, SerialOut, edge-map slices). It validates
// compatibility before mutating any state, clears pending Schedule events, resets CPU
// edge state, and resets any attached UnsupportedTracker so prior hits cannot leak across
// iterations.
func (m *Machine) Restore(s *Snapshot) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if s == nil {
		return errors.New("machine: cannot restore nil snapshot")
	}
	if s.cpu == nil || s.banker == nil || s.flash == nil || s.uart == nil || s.ports == nil || s.fabric == nil {
		return errors.New("machine: snapshot is incomplete")
	}
	topo := m.Fabric.Topology()
	if topo.Family != s.family || topo.ChipID != s.chipID || topo.NumChipPorts != s.numChipPorts || topo.CPUPort != s.cpuPort {
		return fmt.Errorf("machine: snapshot topology (%s,0x%08X,%d,%d) != (%s,0x%08X,%d,%d)",
			s.family, s.chipID, s.numChipPorts, s.cpuPort,
			topo.Family, topo.ChipID, topo.NumChipPorts, topo.CPUPort)
	}
	if len(m.Flash.Data) != s.flashLen {
		return fmt.Errorf("machine: snapshot flash length %d != %d", s.flashLen, len(m.Flash.Data))
	}

	if err := m.Flash.Restore(s.flash); err != nil {
		return err
	}
	if err := m.Banker.Restore(s.banker); err != nil {
		return err
	}
	if err := m.CPU.Restore(s.cpu); err != nil {
		return err
	}
	if err := m.UART.Restore(s.uart); err != nil {
		return err
	}
	if err := m.ports.Restore(s.ports); err != nil {
		return err
	}
	if err := m.Fabric.Restore(s.fabric); err != nil {
		return err
	}

	m.lastResetCycle = s.lastResetCycle
	m.resetCount.Store(s.resetCount)
	m.secCycleAccum = s.secCycleAccum
	m.secRate = s.secRate
	m.emuTimeUs = s.emuTimeUs
	m.emuTimeRem = s.emuTimeRem
	m.emuTimeCycle = s.emuTimeCycle
	m.pendingSoftReset = false
	m.pendingResetPC = 0
	m.pendingResetBank = 0
	m.clearScheduleLocked()
	m.unsupported.Reset()
	return nil
}

// DirtyFlashPages returns sorted 4 KB flash page indices modified since creation or
// the last Snapshot/Restore. Returns nil with zero allocations when clean.
func (m *Machine) DirtyFlashPages() []int {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Flash.DirtyPages()
}
