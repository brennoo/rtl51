package machine

import (
	"bytes"
	"cmp"
	"math"
	"slices"

	"github.com/brennoo/rtl51/pkg/soc"
)

// InputKind identifies the type of a cycle-keyed external input event.
type InputKind uint8

const (
	InputFrame InputKind = iota
	InputSerial
	InputAttach
	InputDetach
	InputSpeed
)

// InputEvent describes an external input to inject when CPU.Cycles reaches or passes Cycle.
type InputEvent struct {
	Cycle uint64
	Kind  InputKind
	Port  uint8
	Speed soc.PortSpeed
	Data  []byte
}

func (m *Machine) clearScheduleLocked() {
	clear(m.schedule)
	m.schedule = m.schedule[:0]
	m.schedHead = 0
}

// ClearSchedule drops all pending scheduled input events without altering guest state.
func (m *Machine) ClearSchedule() {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.clearScheduleLocked()
}

// Schedule appends cycle-keyed input events to be applied inside StepBatch and StepUntilCycle.
// Events with equal Cycle values execute in FIFO insertion order. Scheduled events survive
// guest-initiated soft resets.
func (m *Machine) Schedule(events ...InputEvent) {
	if len(events) == 0 {
		return
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.scheduleLocked(events...)
}

func (m *Machine) scheduleLocked(events ...InputEvent) {
	if len(events) == 0 {
		return
	}
	if m.schedHead > 0 {
		remaining := copy(m.schedule, m.schedule[m.schedHead:])
		clear(m.schedule[remaining:])
		m.schedule = m.schedule[:remaining]
		m.schedHead = 0
	}
	var lastCycle uint64
	if len(m.schedule) > 0 {
		lastCycle = m.schedule[len(m.schedule)-1].Cycle
	}
	needSort := false
	for _, ev := range events {
		if len(m.schedule) > 0 && ev.Cycle < lastCycle {
			needSort = true
		}
		lastCycle = ev.Cycle
		ev.Data = bytes.Clone(ev.Data)
		m.schedule = append(m.schedule, ev)
	}
	if needSort {
		slices.SortStableFunc(m.schedule, func(a, b InputEvent) int {
			return cmp.Compare(a.Cycle, b.Cycle)
		})
	}
}

func (m *Machine) nextScheduledCycleLocked() uint64 {
	if m.schedHead < len(m.schedule) {
		return m.schedule[m.schedHead].Cycle
	}
	return math.MaxUint64
}

func (m *Machine) scheduleDueLocked() bool {
	return m.schedHead < len(m.schedule) && m.schedule[m.schedHead].Cycle <= m.CPU.Cycles
}

func (m *Machine) applyScheduledLocked(curCycle uint64) {
	for m.schedHead < len(m.schedule) && m.schedule[m.schedHead].Cycle <= curCycle {
		ev := m.schedule[m.schedHead]
		m.schedule[m.schedHead] = InputEvent{}
		m.schedHead++
		switch ev.Kind {
		case InputFrame:
			m.ports.DeliverIngress(ev.Port, ev.Data, m.switchIngressLocked)
		case InputSerial:
			m.UART.Send(ev.Data)
		case InputAttach:
			m.ports.Attach(ev.Port)
			m.Fabric.SetPortAttached(ev.Port, true)
		case InputDetach:
			m.ports.Detach(ev.Port)
			m.Fabric.SetPortAttached(ev.Port, false)
		case InputSpeed:
			m.Fabric.SetPortSpeed(ev.Port, ev.Speed)
		}
		if m.strictUnsupported && m.strictUnsupportedHit() {
			break
		}
	}
	if m.schedHead == len(m.schedule) {
		m.schedule = m.schedule[:0]
		m.schedHead = 0
	}
}
