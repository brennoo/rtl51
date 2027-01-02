package machine

import (
	"bytes"
	"cmp"
	"fmt"
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.SoC = (*Machine)(nil)

// Machine is the composition root tying together a DW8051 CPU, SPI NOR flash controller,
// code banker, UART console, port multiplexer, board profile, and pluggable switchcore Fabric.
type Machine struct {
	CPU          *mcs51.CPU
	Info         firmware.ImageInfo
	board        board.Profile
	Flash        *soc.FlashController
	FlashPatches []firmware.FlashPatch
	Banker       *soc.CodeBanker
	UART         *soc.UARTConsole
	ports        *soc.PortMux
	Fabric       fabric.Fabric
	tracer       *soc.Tracer
	unsupported  *soc.UnsupportedTracker

	// stateMu serializes StepBatch, StepUntilCycle, softReset, port/board mutations, and fabric inspection.
	stateMu           sync.Mutex
	schedule          []InputEvent
	schedHead         int
	lastResetCycle    uint64
	resetCount        atomic.Uint64
	secCycleAccum     uint64
	secRate           uint64
	emuTimeUs         uint64 // monotonic emulated microseconds accumulated up to emuTimeCycle
	emuTimeRem        uint64 // fractional microsecond remainder in [0, secRate)
	emuTimeCycle      uint64 // CPU.Cycles snapshot at last emulated-time checkpoint
	inStep            bool
	pendingSoftReset  bool
	pendingResetPC    uint16
	pendingResetBank  byte
	strictUnsupported bool
}

// New constructs and wires an emulated switch Machine from a firmware image, metadata, and options.
func New(rawImage []byte, info firmware.ImageInfo, opts Options) (*Machine, error) {
	if len(opts.MAC) > 0 {
		var err error
		rawImage, info, err = firmware.OverrideMAC(rawImage, info, opts.MAC)
		if err != nil {
			return nil, fmt.Errorf("apply MAC override: %w", err)
		}
	}
	if info.Container == firmware.ContainerUpdate {
		expanded, expandedInfo, err := firmware.ExpandUpdateToFull(rawImage)
		if err != nil {
			return nil, err
		}
		expandedInfo.Path = info.Path
		rawImage = expanded
		info = expandedInfo
	}

	desc, err := resolveFamily(opts, info)
	if err != nil {
		return nil, err
	}

	flashImg, err := firmware.ProvisionFlash(rawImage, info)
	if err != nil {
		return nil, err
	}
	flashCtrl := soc.NewFlashController(soc.FlashMedia{
		Data:            flashImg.Data,
		UID:             flashImg.UID,
		SecReg:          flashImg.SecReg,
		SecRegZeroAlias: flashImg.SecRegZeroAlias,
		JEDECID:         flashImg.JEDECID,
		SFDP:            flashImg.SFDP,
	})
	flashCtrl.SetTracer(opts.Tracer)
	if opts.Unsupported != nil {
		flashCtrl.Unsupported = opts.Unsupported
	}

	banker := soc.NewCodeBanker(flashCtrl)
	uart := soc.NewUARTConsole(opts.SerialOut)
	cpu := mcs51.NewCPU(banker.ReadCode)
	if opts.Unsupported != nil {
		cpu.OnUnsupported = func(key, detail string) {
			soc.ReportUnsupported(opts.Unsupported, "dw8051", key, detail, cpu)
		}
	}

	m := &Machine{
		CPU:               cpu,
		Info:              info,
		Flash:             flashCtrl,
		FlashPatches:      flashImg.Patches,
		Banker:            banker,
		UART:              uart,
		tracer:            opts.Tracer,
		unsupported:       opts.Unsupported,
		strictUnsupported: opts.StrictUnsupported && opts.Unsupported != nil,
	}

	fabCfg := fabric.Config{
		ChipID:      cmp.Or(opts.ChipID, info.ExpectedChipID),
		Tracer:      opts.Tracer,
		Unsupported: opts.Unsupported,
	}
	if len(info.MAC) == 6 && info.MAC[0]&1 == 0 && ([6]byte(info.MAC) != [6]byte{}) {
		fabCfg.SwitchMAC = [6]byte(info.MAC)
	}
	fab, err := desc.FabricCtor(fabCfg, fabric.Callbacks{
		OnSoftReset: m.requestSoftReset,
		OnCPUHalt:   m.cpuHalt,
		OnCPUTX:     m.handleCPUTX,
	})
	if err != nil {
		return nil, err
	}
	topo := fab.Topology()
	prof, err := resolveBoard(opts, info, desc, topo)
	if err != nil {
		return nil, err
	}

	m.Fabric = fab
	m.board = prof
	m.ports = soc.NewPortMux(topo.NumChipPorts, topo.CPUPort)
	m.ports.SetPcapClock(m.emulatedMicrosLocked)
	m.secRate = fab.CyclesPerSecond()

	banker.AttachCPU(cpu)
	flashCtrl.AttachSFRs(cpu)
	fab.AttachCPU(cpu)
	uart.AttachCPU(cpu)

	return m, nil
}

// InspectFabric runs fn with exclusive stateMu synchronization over m.Fabric.
// fn must not call locking Machine methods (otherwise deadlock occurs).
func (m *Machine) InspectFabric(fn func(fabric.Fabric)) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	fn(m.Fabric)
}

// SetEgressSink registers an optional synchronous egress handler invoked for frames leaving
// attached front ports, bypassing Attachment.RX channels (and preventing channel-full egress
// drops and unread in-flight channel state). fn runs synchronously while stateMu is held and
// must not call locking Machine methods (otherwise deadlock occurs).
func (m *Machine) SetEgressSink(fn func(port uint8, frame []byte)) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.ports.SetEgressSink(fn)
}

func (m *Machine) requestSoftReset() {
	if m.inStep {
		m.pendingSoftReset = true
		m.pendingResetPC = m.CPU.PC
		m.pendingResetBank = m.CPU.RawSFR(mcs51.SFR_PSBANK)
		m.CPU.Reset() // defers until opcode end and suppresses post-opcode timers/IRQs
		return
	}
	m.softResetAt(m.CPU.PC, m.CPU.RawSFR(mcs51.SFR_PSBANK), false)
}

func (m *Machine) softReset() {
	m.softResetAt(m.CPU.PC, m.CPU.RawSFR(mcs51.SFR_PSBANK), false)
}

func (m *Machine) softResetAt(prePC uint16, preBank byte, cpuAlreadyReset bool) {
	var preCycle uint64
	traceReset := m.tracer.Enabled(soc.TraceReset)
	if traceReset {
		preCycle = m.CPU.Cycles
	}
	m.advanceEmulatedTimeLocked(m.CPU.Cycles)
	oldRate := m.secRate
	m.Flash.Reset()
	m.Fabric.Reset()
	m.ports.Reset()
	clear(m.CPU.IRAM[:])
	clear(m.CPU.XDATA[:])
	if !cpuAlreadyReset {
		m.CPU.Reset()
	}
	m.Banker.Reset()
	m.Fabric.AttachCPU(m.CPU)
	m.Fabric.PumpIRQ(m.CPU)
	m.UART.Reset(m.CPU)
	m.lastResetCycle = m.CPU.Cycles
	m.secCycleAccum = 0
	m.secRate = m.Fabric.CyclesPerSecond()
	m.rescaleEmulatedTimeRemLocked(oldRate, m.secRate)
	n := m.resetCount.Add(1)
	if traceReset {
		m.tracer.Emit(soc.TraceReset, soc.TraceEvent{
			Cycle:  preCycle,
			PC:     prePC,
			Bank:   preBank,
			HasCPU: true,
			Op:     "soft-reset",
			Target: string(m.Fabric.Topology().Family),
			Detail: fmt.Sprintf("reset_count=%d", n),
		})
	}
}

func (m *Machine) cpuHalt() {
	m.CPU.Halt()
	if m.tracer.Enabled(soc.TraceReset) {
		m.tracer.EmitCPU(soc.TraceReset, m.CPU, soc.TraceEvent{
			Op:     "cpu-halt",
			Target: string(m.Fabric.Topology().Family),
			Detail: "reg=0x0024",
		})
	}
}

func (m *Machine) strictUnsupportedHit() bool {
	if !m.strictUnsupported {
		return false
	}
	_, hit := m.unsupported.FirstEnabling()
	return hit
}

// StepBatch drains queued ingress and due scheduled events, then steps up to n DW8051
// instructions while applying scheduled events as their target cycle is reached and advancing
// the dynamic-clock 1 Hz SecondTick accumulator. When StrictUnsupported is enabled, execution
// halts immediately on the first recorded unsupported hardware access.
func (m *Machine) StepBatch(n int) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.stepLocked(n, 0, false)
}

// StepUntilCycle drains queued ingress and due scheduled events, then steps DW8051 instructions
// until CPU.Cycles >= targetCycle (or StrictUnsupported halts execution). Any scheduled events
// with Cycle <= CPU.Cycles are applied before returning.
func (m *Machine) StepUntilCycle(targetCycle uint64) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.stepLocked(0, targetCycle, true)
}

func (m *Machine) stepLocked(maxSteps int, targetCycle uint64, byCycle bool) {
	if m.strictUnsupportedHit() {
		return
	}
	m.drainIngressLocked()
	if m.strictUnsupportedHit() {
		return
	}
	cpu := m.CPU
	nextSchedCycle := m.nextScheduledCycleLocked()
	if cpu.Cycles >= nextSchedCycle {
		m.applyScheduledLocked(cpu.Cycles)
		if m.strictUnsupportedHit() {
			return
		}
		nextSchedCycle = m.nextScheduledCycleLocked()
	}
	uart := m.UART
	fab := m.Fabric
	strict := m.strictUnsupported
	for {
		if byCycle {
			if cpu.Cycles >= targetCycle {
				return
			}
		} else {
			if maxSteps <= 0 {
				return
			}
			maxSteps--
		}
		uart.PumpRX(cpu)
		fab.PumpIRQ(cpu)
		m.inStep = true
		dt := uint64(cpu.Step())
		m.inStep = false
		if m.pendingSoftReset {
			m.pendingSoftReset = false
			m.softResetAt(m.pendingResetPC, m.pendingResetBank, true)
			if strict && m.strictUnsupportedHit() {
				return
			}
		} else {
			if strict && m.strictUnsupportedHit() {
				return
			}
			if cps := fab.CyclesPerSecond(); cps > 0 {
				if cps != m.secRate {
					m.rescaleSecRateLocked(cpu.Cycles-dt, cps)
				}
				m.secCycleAccum += dt
				for m.secCycleAccum >= cps {
					m.secCycleAccum -= cps
					m.routeEgressLocked(fab.SecondTick())
					if strict && m.strictUnsupportedHit() {
						return
					}
				}
			}
		}
		if cpu.Cycles >= nextSchedCycle {
			m.applyScheduledLocked(cpu.Cycles)
			if strict && m.strictUnsupportedHit() {
				return
			}
			nextSchedCycle = m.nextScheduledCycleLocked()
		}
	}
}

func (m *Machine) rescaleSecRateLocked(prevCycle, cps uint64) {
	if m.secRate > 0 {
		m.advanceEmulatedTimeLocked(prevCycle)
		m.rescaleEmulatedTimeRemLocked(m.secRate, cps)
		if m.secCycleAccum > 0 {
			hi, lo := bits.Mul64(m.secCycleAccum, cps)
			m.secCycleAccum, _ = bits.Div64(hi, lo, m.secRate)
		}
	}
	m.secRate = cps
}

// Cycles returns the total DW8051 instruction cycles executed since power-on.
func (m *Machine) Cycles() uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.Cycles
}

// CyclesSinceReset returns the number of CPU cycles executed since power-on or the last soft reset.
func (m *Machine) CyclesSinceReset() uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.Cycles - m.lastResetCycle
}

// CyclesPerSecond returns the switchcore's current DW8051 instruction cycle rate.
func (m *Machine) CyclesPerSecond() uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Fabric.CyclesPerSecond()
}

func (m *Machine) advanceEmulatedTimeLocked(targetCycle uint64) {
	rate := m.secRate
	if rate == 0 && m.Fabric != nil {
		rate = m.Fabric.CyclesPerSecond()
		m.secRate = rate
	}
	if rate == 0 || targetCycle <= m.emuTimeCycle {
		return
	}
	delta := targetCycle - m.emuTimeCycle
	secs := delta / rate
	remCycles := delta % rate
	hi, lo := bits.Mul64(remCycles, 1_000_000)
	lo, carry := bits.Add64(lo, m.emuTimeRem, 0)
	hi += carry
	us, rem := bits.Div64(hi, lo, rate)
	m.emuTimeUs += secs*1_000_000 + us
	m.emuTimeRem = rem
	m.emuTimeCycle = targetCycle
}

func (m *Machine) rescaleEmulatedTimeRemLocked(oldRate, newRate uint64) {
	if oldRate > 0 && newRate > 0 && oldRate != newRate && m.emuTimeRem > 0 {
		hi, lo := bits.Mul64(m.emuTimeRem, newRate)
		m.emuTimeRem, _ = bits.Div64(hi, lo, oldRate)
	} else if newRate == 0 {
		m.emuTimeRem = 0
	}
}

func (m *Machine) emulatedMicrosLocked() uint64 {
	if m.CPU != nil {
		m.advanceEmulatedTimeLocked(m.CPU.Cycles)
	}
	return m.emuTimeUs
}

// ResetCount returns the number of chip/DW8051 soft resets executed since New.
func (m *Machine) ResetCount() uint64 {
	return m.resetCount.Load()
}

// Halted reports whether the CPU core is externally halted (e.g. RTL837x RegReset bit 4).
func (m *Machine) Halted() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.Halted()
}

// Stopped reports whether the CPU core is in DW8051 Stop Mode (PCON.1 == 1).
func (m *Machine) Stopped() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.Stopped()
}

// IdleNoWake reports whether the CPU core is in Idle Mode (PCON.0 == 1) with no enabled
// interrupt source capable of waking it.
func (m *Machine) IdleNoWake() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.IdleNoWake()
}

// SetStepHook registers an optional per-step CPU observer filtered by notify.
// Passing fn == nil or notify == 0 disables step tracking with zero per-step overhead.
// fn runs synchronously while stateMu is held and must not call locking Machine methods
// (otherwise deadlock occurs).
func (m *Machine) SetStepHook(notify mcs51.StepNotify, fn func(mcs51.StepResult)) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.CPU.SetStepHook(notify, fn)
}

// SetEdgeMap installs a caller-owned power-of-two byte slice for main-line guest edge coverage.
// Passing nil or an empty slice disables main-line recording with zero callback overhead.
func (m *Machine) SetEdgeMap(buf []byte) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.SetEdgeMap(buf)
}

// SetISREdgeMap installs a caller-owned power-of-two byte slice for ISR guest edge coverage.
// Passing nil or an empty slice suppresses ISR edge writes without polluting the main map.
func (m *Machine) SetISREdgeMap(buf []byte) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.CPU.SetISREdgeMap(buf)
}

// ResetEdgeState clears internal CPU edge-tracking state without modifying caller-owned map slices.
func (m *Machine) ResetEdgeState() {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.CPU.ResetEdgeState()
}

// FlashBytes returns a snapshot copy of the in-memory SPI NOR flash array.
func (m *Machine) FlashBytes() []byte {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return bytes.Clone(m.Flash.Data)
}

// PreBootPatches returns human-readable summaries of any pre-boot in-memory flash patches applied during provisioning.
func (m *Machine) PreBootPatches() []string {
	if len(m.FlashPatches) == 0 {
		return nil
	}
	out := make([]string, len(m.FlashPatches))
	for i, p := range m.FlashPatches {
		out[i] = p.String()
	}
	return out
}

// SendSerial queues input bytes for the 8051 UART receiver (SBUF / RI) at the current CPU cycle.
func (m *Machine) SendSerial(data []byte) {
	if len(data) == 0 {
		return
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.scheduleLocked(InputEvent{
		Cycle: m.CPU.Cycles,
		Kind:  InputSerial,
		Data:  data,
	})
}

// InputPending reports whether serial input, ingress frames, or due scheduled events are waiting.
func (m *Machine) InputPending() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.ports.IngressPending() || m.UART.Pending() || m.scheduleDueLocked()
}

// BoardProfile returns a cloned copy of the machine's current front-to-chip board mapping.
func (m *Machine) BoardProfile() board.Profile {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.board.Clone()
}

// NumChipPorts returns the total number of chip ports including the CPU port.
func (m *Machine) NumChipPorts() uint8 {
	return m.ports.NumChipPorts()
}

// CPUPort returns the switchcore chip port wired to the DW8051 NIC.
func (m *Machine) CPUPort() uint8 {
	return m.ports.CPUPort()
}

// Attach registers an external endpoint on chip port p and brings its link up when valid.
func (m *Machine) Attach(port uint8) *soc.Attachment {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	att := m.ports.Attach(port)
	m.Fabric.SetPortAttached(port, true)
	return att
}

// Detach removes port's attachment, if any, and brings its link down.
func (m *Machine) Detach(port uint8) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.ports.Detach(port)
	m.Fabric.SetPortAttached(port, false)
}

// SetPortSpeed configures the simulated link partner speed for chip port p.
func (m *Machine) SetPortSpeed(port uint8, speed soc.PortSpeed) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.Fabric.SetPortSpeed(port, speed)
}

// DefaultIP returns the static/default IPv4 address extracted from firmware inspection, if valid.
func (m *Machine) DefaultIP() ([4]byte, bool) {
	return m.Info.IPv4()
}

// ReadConfigIP safely inspects the live 8051 XDATA config or SPI flash user config while synchronized.
func (m *Machine) ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return firmware.ReadLiveIP(m.Info, m.CPU.XDATA[:], m.Flash.Data)
}

// SwitchMAC returns the switch's current MAC address.
func (m *Machine) SwitchMAC() [6]byte {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Fabric.SwitchMAC()
}

// CPUMAC returns the source MAC of the most recent ARP or IPv4 frame transmitted by the CPU.
func (m *Machine) CPUMAC() ([6]byte, bool) {
	return m.ports.CPUMAC()
}

// SetPcap attaches or detaches a pcapng capture sink across all chip ports.
func (m *Machine) SetPcap(p *soc.PcapSink) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.ports.SetPcap(p)
}

// IngressDrops returns the number of ingress frames dropped on port due to a full queue.
func (m *Machine) IngressDrops(port uint8) uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.ports.IngressDrops(port)
}

// EgressDrops returns the number of frames dropped leaving port because its attachment RX was full.
func (m *Machine) EgressDrops(port uint8) uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.ports.EgressDrops(port)
}

// IngressQueueLen returns the number of frames waiting on port for the next StepBatch.
func (m *Machine) IngressQueueLen(port uint8) int {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.ports.IngressQueueLen(port)
}

// IngressFrame queues frame as arriving on front chip port p for the next StepBatch.
func (m *Machine) IngressFrame(port uint8, frame []byte) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if _, dropped := m.ports.EnqueueIngress(port, frame); dropped && m.Fabric.IngressActive(port) {
		m.Fabric.CountRXDrop(port)
	}
}

func (m *Machine) switchIngressLocked(port uint8, frame []byte) {
	m.routeEgressLocked(m.Fabric.Ingress(port, frame))
}

func (m *Machine) drainIngressLocked() {
	m.ports.DrainIngress(m.switchIngressLocked)
}

func (m *Machine) handleCPUTX(eth []byte, tag soc.CPUTag, hasTag bool) {
	if mac, ok := m.ports.ObserveCPUTX(eth, tag, hasTag); ok {
		m.Fabric.SetSwitchMAC(mac)
	}
	m.routeEgressLocked(m.Fabric.CPUTX(eth, tag, hasTag))
}

func (m *Machine) routeEgressLocked(out []soc.Egress) {
	cpuPort := m.ports.CPUPort()
	for _, e := range out {
		if e.Port == cpuPort {
			if m.Fabric.InjectCPURX(e.Frame, e.SrcPort, e.Reason) {
				m.ports.RecordCPURXWithReason(e.Frame, e.SrcPort, e.Reason, m.Fabric.CPURXTagged(e.Reason))
				m.Fabric.CountTX(cpuPort, e.Frame)
			} else {
				m.Fabric.CountTXDrop(cpuPort)
			}
			continue
		}
		if sent, dropped := m.ports.DeliverPort(e.Port, e.Frame); sent {
			m.Fabric.CountTX(e.Port, e.Frame)
		} else if dropped {
			m.Fabric.CountTXDrop(e.Port)
		}
	}
}
