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
	Board        board.Profile
	Flash        *soc.FlashController
	FlashPatches []firmware.FlashPatch
	Banker       *soc.CodeBanker
	UART         *soc.UARTConsole
	Ports        *soc.PortMux
	Fabric       fabric.Fabric
	Tracer       *soc.Tracer
	Unsupported  *soc.UnsupportedTracker

	// stateMu serializes StepBatch, softReset, port/board mutations, and fabric inspection.
	stateMu           sync.Mutex
	lastResetCycle    uint64
	resetCount        atomic.Uint64
	secCycleAccum     uint64
	secRate           uint64
	emuTimeUs         uint64 // monotonic emulated microseconds accumulated up to emuTimeCycle
	emuTimeRem        uint64 // fractional microsecond remainder in [0, secRate)
	emuTimeCycle      uint64 // CPU.Cycles snapshot at last emulated-time checkpoint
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
	if info.Container == firmware.ContainerUpdate || info.Kind == firmware.ImageKindUpdate {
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
		Tracer:            opts.Tracer,
		Unsupported:       opts.Unsupported,
		strictUnsupported: opts.StrictUnsupported && opts.Unsupported != nil,
	}

	fabCfg := fabric.Config{
		ChipID:      cmp.Or(opts.ChipID, info.ExpectedChipID),
		Tracer:      opts.Tracer,
		Unsupported: opts.Unsupported,
	}
	if len(info.MAC) == 6 {
		fabCfg.SwitchMAC = [6]byte(info.MAC)
	}
	fab, err := desc.FabricCtor(fabCfg, fabric.Callbacks{
		OnSoftReset: m.softReset,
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
	m.Board = prof
	m.Ports = soc.NewPortMux(topo.NumChipPorts, topo.CPUPort)
	m.Ports.SetPcapClock(m.emulatedMicrosLocked)
	m.secRate = fab.CyclesPerSecond()

	banker.AttachCPU(cpu)
	flashCtrl.AttachSFRs(cpu)
	fab.AttachCPU(cpu)
	uart.AttachCPU(cpu)

	return m, nil
}

// InspectFabric runs fn with exclusive stateMu synchronization over m.Fabric.
func (m *Machine) InspectFabric(fn func(fabric.Fabric)) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	fn(m.Fabric)
}

func (m *Machine) softReset() {
	var prePC uint16
	var preBank byte
	var preCycle uint64
	traceReset := m.Tracer.Enabled(soc.TraceReset)
	if traceReset {
		preCycle = m.CPU.Cycles
		prePC = m.CPU.PC
		preBank = m.CPU.RawSFR(mcs51.SFR_PSBANK)
	}
	m.advanceEmulatedTimeLocked(m.CPU.Cycles)
	oldRate := m.secRate
	m.Banker.Reset()
	m.Flash.Reset()
	m.Fabric.Reset()
	m.Ports.Reset()
	clear(m.CPU.IRAM[:])
	clear(m.CPU.XDATA[:])
	m.CPU.Reset()
	m.Fabric.AttachCPU(m.CPU)
	m.UART.Reset(m.CPU)
	m.lastResetCycle = m.CPU.Cycles
	m.secCycleAccum = 0
	m.secRate = m.Fabric.CyclesPerSecond()
	m.rescaleEmulatedTimeRemLocked(oldRate, m.secRate)
	n := m.resetCount.Add(1)
	if traceReset {
		m.Tracer.Emit(soc.TraceReset, soc.TraceEvent{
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
	if m.Tracer.Enabled(soc.TraceReset) {
		m.Tracer.EmitCPU(soc.TraceReset, m.CPU, soc.TraceEvent{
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
	_, hit := m.Unsupported.First()
	return hit
}

// StepBatch drains queued ingress through the fabric, then steps up to n DW8051 instructions
// while advancing the dynamic-clock 1 Hz SecondTick accumulator. When StrictUnsupported is enabled,
// execution halts immediately on the first recorded unsupported hardware access.
func (m *Machine) StepBatch(n int) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.strictUnsupportedHit() {
		return
	}
	m.drainIngressLocked()
	if m.strictUnsupportedHit() {
		return
	}
	cpu := m.CPU
	uart := m.UART
	fab := m.Fabric
	strict := m.strictUnsupported
	for range n {
		uart.PumpRX(cpu)
		fab.PumpIRQ(cpu)
		dt := uint64(cpu.Step())
		if strict && m.strictUnsupportedHit() {
			return
		}
		if cps := fab.CyclesPerSecond(); cps > 0 {
			if cps != m.secRate {
				if m.secRate > 0 {
					m.advanceEmulatedTimeLocked(cpu.Cycles - dt)
					m.rescaleEmulatedTimeRemLocked(m.secRate, cps)
					if m.secCycleAccum > 0 {
						hi, lo := bits.Mul64(m.secCycleAccum, cps)
						m.secCycleAccum, _ = bits.Div64(hi, lo, m.secRate)
					}
				}
				m.secRate = cps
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

// EmulatedMicros returns the monotonic emulated time elapsed since power-on in microseconds.
func (m *Machine) EmulatedMicros() uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.emulatedMicrosLocked()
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

// SendSerial queues input bytes for the 8051 UART receiver (SBUF / RI).
func (m *Machine) SendSerial(data []byte) {
	m.UART.Send(data)
}

// InputPending reports whether serial input or ingress frames are waiting.
func (m *Machine) InputPending() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Ports.IngressPending() || m.UART.Pending()
}

// BoardProfile returns a cloned copy of the machine's current front-to-chip board mapping.
func (m *Machine) BoardProfile() board.Profile {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Board.Clone()
}

// SetBoard overrides the machine's front-to-chip board mapping.
func (m *Machine) SetBoard(b board.Profile) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.Board = b.Clone()
}

// NumChipPorts returns the total number of chip ports including the CPU port.
func (m *Machine) NumChipPorts() uint8 {
	return m.Ports.NumChipPorts()
}

// CPUPort returns the switchcore chip port wired to the DW8051 NIC.
func (m *Machine) CPUPort() uint8 {
	return m.Ports.CPUPort()
}

// ValidFrontPortMask returns the bitmask of physical front-panel chip ports present on this silicon.
func (m *Machine) ValidFrontPortMask() uint16 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Fabric.Topology().FrontPortMask
}

// Attach registers an external endpoint on chip port p and brings its link up when valid.
func (m *Machine) Attach(port uint8) *soc.Attachment {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	att := m.Ports.Attach(port)
	m.Fabric.SetPortAttached(port, true)
	return att
}

// Detach removes port's attachment, if any, and brings its link down.
func (m *Machine) Detach(port uint8) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.Ports.Detach(port)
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
	return m.Ports.CPUMAC()
}

// SetPcap attaches or detaches a pcapng capture sink across all chip ports.
func (m *Machine) SetPcap(p *soc.PcapSink) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.Ports.SetPcapClock(m.emulatedMicrosLocked)
	m.Ports.SetPcap(p)
}

// IngressDrops returns the number of ingress frames dropped on port due to a full queue.
func (m *Machine) IngressDrops(port uint8) uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Ports.IngressDrops(port)
}

// EgressDrops returns the number of frames dropped leaving port because its attachment RX was full.
func (m *Machine) EgressDrops(port uint8) uint64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Ports.EgressDrops(port)
}

// IngressQueueLen returns the number of frames waiting on port for the next StepBatch.
func (m *Machine) IngressQueueLen(port uint8) int {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.Ports.IngressQueueLen(port)
}

// IngressFrame queues frame as arriving on front chip port p for the next StepBatch.
func (m *Machine) IngressFrame(port uint8, frame []byte) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if _, dropped := m.Ports.EnqueueIngress(port, frame); dropped && m.Fabric.IngressActive(port) {
		m.Fabric.CountRXDrop(port)
	}
}

func (m *Machine) drainIngressLocked() {
	m.Ports.DrainIngress(func(port uint8, frame []byte) {
		m.routeEgressLocked(m.Fabric.Ingress(port, frame))
	})
}

func (m *Machine) handleCPUTX(eth []byte, tag soc.CPUTag, hasTag bool) {
	if mac, ok := m.Ports.ObserveCPUTX(eth, tag, hasTag); ok {
		m.Fabric.SetSwitchMAC(mac)
	}
	m.routeEgressLocked(m.Fabric.CPUTX(eth, tag, hasTag))
}

func (m *Machine) routeEgressLocked(out []soc.Egress) {
	cpuPort := m.Ports.CPUPort()
	for _, e := range out {
		if e.Port == cpuPort {
			if m.Fabric.InjectCPURX(e.Frame, e.SrcPort, e.Reason) {
				m.Ports.RecordCPURXWithReason(e.Frame, e.SrcPort, e.Reason, m.Fabric.CPURXTagged(e.Reason))
				m.Fabric.CountTX(cpuPort, e.Frame)
			} else {
				m.Fabric.CountTXDrop(cpuPort)
			}
			continue
		}
		if sent, dropped := m.Ports.DeliverPort(e.Port, e.Frame); sent {
			m.Fabric.CountTX(e.Port, e.Frame)
		} else if dropped {
			m.Fabric.CountTXDrop(e.Port)
		}
	}
}
