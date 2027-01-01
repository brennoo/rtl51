package rtl837x

import (
	"encoding/binary"
	"hash"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ fabric.Fabric = (*Fabric)(nil)

const (
	// CPUPort is the chip port wired to the 8051 NIC on both chips [RP][RS][SDK valid_cpu_portmask 0x200].
	CPUPort      = 9
	numChipPorts = CPUPort + 1

	// SystemClockHz is the DW8051 clock vendor firmware assumes: it programs RCAP2 = 0xFFBD for 57600 baud
	// and a 5 ms Timer 0 reload, both of which work out for 125 MHz.
	SystemClockHz  = 125_000_000
	clocksPerCycle = 4

	// CyclesPerSecond is the number of CPU cycles in one emulated second.
	CyclesPerSecond = SystemClockHz / clocksPerCycle
)

// ChipPortMask returns the chip ports (CPU included) of the chip whose MODEL_NAME_INFO (0x0004) is chipID.
// RTL8373 has ports 0-8; RTL8372 has 3-8, and 0-2 must stay out of every mask [RP][PROBE: VLAN 1 = 0x3F8].
// Unknown IDs are treated as RTL8373, like NewASIC(0).
func ChipPortMask(chipID uint32) uint16 {
	m := chip.ModelRTL8373
	if chip.ModelRTL8372.Matches(chipID) {
		m = chip.ModelRTL8372
	}
	return m.FrontPortMask | (1 << m.CPUPort)
}

// FrontPortMask returns the chip port bitmask excluding the CPU port for chipID.
func FrontPortMask(chipID uint32) uint16 {
	return ChipPortMask(chipID) &^ (1 << CPUPort)
}

// Fabric implements fabric.Fabric for the 32-bit RTL8372 / RTL8373 switchcore family.
type Fabric struct {
	ASIC   *ASIC
	NIC    *NIC
	Switch *Switch
}

// New constructs an RTL837x Fabric instance from cfg and cb.
func New(cfg fabric.Config, cb fabric.Callbacks) *Fabric {
	asic := NewASIC(cfg.ChipID)
	asic.SetTracer(cfg.Tracer)
	asic.unsupported = cfg.Unsupported
	nic := NewNIC(asic)
	nic.Core().SetTracer(cfg.Tracer)
	sw := NewSwitch(asic)
	if cfg.SwitchMAC != ([6]byte{}) {
		sw.MAC = cfg.SwitchMAC
	}

	asic.OnRegRead = nic.HandleASICRead
	asic.OnRegWrite = nic.HandleASICWrite
	asic.OnNICReset = nic.SoftReset
	asic.OnSwitchReset = func() {
		nic.Reset()
		sw.Reset()
	}
	asic.OnSoftReset = cb.OnSoftReset
	asic.OnCPUHalt = cb.OnCPUHalt
	nic.OnTXFrame = cb.OnCPUTX
	nic.SwitchMAC = sw.SwitchMAC

	return &Fabric{
		ASIC:   asic,
		NIC:    nic,
		Switch: sw,
	}
}

// NewFabric is the fabric.Constructor entry point registered for chip.FamilyRTL837x.
func NewFabric(cfg fabric.Config, cb fabric.Callbacks) (fabric.Fabric, error) {
	return New(cfg, cb), nil
}

// Topology returns the resolved RTL8372 / RTL8373 chip port geometry.
func (f *Fabric) Topology() fabric.Topology {
	chipID := f.ASIC.chipID
	return fabric.Topology{
		Family:        chip.FamilyRTL837x,
		ChipID:        chipID,
		NumChipPorts:  numChipPorts,
		CPUPort:       CPUPort,
		FrontPortMask: FrontPortMask(chipID),
	}
}

// AttachCPU hooks the 32-bit switchcore SFR bus and NIC DMA SFRs onto cpu.
func (f *Fabric) AttachCPU(cpu *mcs51.CPU) {
	f.ASIC.AttachSFRs(cpu)
	f.NIC.AttachSFRs(cpu)
}

// SetTracer attaches or updates the switchcore and NIC Tracer on f.
func (f *Fabric) SetTracer(t *soc.Tracer) {
	f.ASIC.SetTracer(t)
	if f.NIC != nil {
		f.NIC.Core().SetTracer(t)
	}
}

// PumpIRQ asserts EX0 (IE0) on port link changes and EX1 (IE1) when NIC RX interrupts are pending and enabled.
func (f *Fabric) PumpIRQ(cpu *mcs51.CPU) {
	if cpu == nil {
		return
	}
	if pending := f.ASIC.EX0Pending(); pending != cpu.INT0Low() {
		soc.PumpEX0IRQ(cpu, pending, f.ASIC.tracer.Load(), "rtl837x-link")
	}
	f.NIC.PumpIRQ(cpu)
}

// CyclesPerSecond returns the current DW8051 instruction clock rate derived from RegClkCtrl (0x6040).
func (f *Fabric) CyclesPerSecond() uint64 {
	return f.ASIC.CyclesPerSecond()
}

// SecondTick runs L2 aging and RLDP loop-detection timers at each 1 Hz emulated-second boundary.
func (f *Fabric) SecondTick() []soc.Egress {
	f.Switch.AgeTick()
	return f.Switch.RLDPTick()
}

// Reset restores volatile switchcore, NIC DMA, and forwarding timer state to power-on defaults.
func (f *Fabric) Reset() {
	f.ASIC.Reset()
	f.NIC.Reset()
	f.Switch.Reset()
}

// SetPortAttached marks front chip port p attached or detached and refreshes link registers.
func (f *Fabric) SetPortAttached(port uint8, attached bool) {
	f.ASIC.SetPortAttached(port, attached)
}

// SetPortSpeed configures the simulated link partner speed for front chip port p.
func (f *Fabric) SetPortSpeed(port uint8, speed soc.PortSpeed) {
	f.ASIC.SetPortPeerSpeed(port, speed)
}

// PortAttachedMask returns the bitmask of valid front chip ports currently attached.
func (f *Fabric) PortAttachedMask() uint16 {
	return f.ASIC.PortAttachedMask()
}

// LinkUpMask returns the bitmask of valid chip ports currently reporting link up,
// always including internal CPUPort.
func (f *Fabric) LinkUpMask() uint16 {
	return f.ASIC.LinkUpMask()
}

// AdminEnabledMask returns the bitmask of valid chip ports not administratively disabled,
// always including CPUPort.
func (f *Fabric) AdminEnabledMask() uint16 {
	return f.ASIC.AdminEnabledMask()
}

// IngressActive reports whether port is an existing, admin-enabled, link-up front chip port.
func (f *Fabric) IngressActive(port uint8) bool {
	return port < CPUPort && (f.Switch.activePorts()>>port)&1 != 0
}

// Ingress switches a frame received on front chip port p.
func (f *Fabric) Ingress(port uint8, frame []byte) []soc.Egress {
	return f.Switch.Ingress(port, frame)
}

// CPUTX switches a DW8051-originated frame honoring an optional 0x8899 v4 CPU tag.
func (f *Fabric) CPUTX(frame []byte, tag soc.CPUTag, hasTag bool) []soc.Egress {
	return f.Switch.CPUTX(frame, tag, hasTag)
}

// InjectCPURX queues frame with an 8-byte 0x8899 v4 tag for DW8051 NIC RX consumption.
func (f *Fabric) InjectCPURX(frame []byte, srcPort, reason uint8) bool {
	return f.NIC.InjectRXFrameWithReason(frame, srcPort, reason)
}

// CPURXTagged reports whether RegCPUTagCtrl (0x6720) inserts a 0x8899 v4 CPU tag for reason.
func (f *Fabric) CPURXTagged(reason uint8) bool {
	return f.NIC.ShouldInsertCPUTag(reason)
}

// SwitchMAC returns the switch's own MAC address.
func (f *Fabric) SwitchMAC() [6]byte {
	return f.Switch.SwitchMAC()
}

// SetSwitchMAC updates the switch's own MAC address.
func (f *Fabric) SetSwitchMAC(mac [6]byte) {
	f.Switch.SetSwitchMAC(mac)
}

// CountTX records an egress frame in port MIB counters.
func (f *Fabric) CountTX(port uint8, frame []byte) {
	f.ASIC.CountTX(port, frame)
}

// CountRXDrop records an ingress queue overflow drop in port MIB counters.
func (f *Fabric) CountRXDrop(port uint8) {
	f.ASIC.CountRXDrop(port)
}

// CountTXDrop records an egress/CPU drop in port MIB counters.
func (f *Fabric) CountTXDrop(port uint8) {
	f.ASIC.CountTXDrop(port)
}

// WriteStateHash writes the deterministic serialized RTL837x Fabric state to h.
func (f *Fabric) WriteStateHash(h hash.Hash) {
	a := f.ASIC
	var buf [1024]byte
	binary.LittleEndian.PutUint32(buf[:4], a.chipID)
	_, _ = h.Write(buf[:4])

	writeUint32Slice(h, a.Regs[:], &buf)
	writeUint32Slice(h, a.VLANTable[:], &buf)
	for i := range a.L2Table {
		binary.LittleEndian.PutUint32(buf[0:4], a.L2Table[i][0])
		binary.LittleEndian.PutUint32(buf[4:8], a.L2Table[i][1])
		binary.LittleEndian.PutUint32(buf[8:12], a.L2Table[i][2])
		_, _ = h.Write(buf[:12])
	}
	fabric.WriteSortedMapU32U16(h, a.SDSRegs, &buf)
	fabric.WriteSortedMapU32U16(h, a.PHYRegs, &buf)
	fabric.WriteSortedMapU32U16(h, a.PHYSRAM, &buf)
	_, _ = h.Write(a.PSERegs[:])
	for p := range a.MIB {
		for id := range a.MIB[p] {
			binary.LittleEndian.PutUint64(buf[:8], a.MIB[p][id])
			_, _ = h.Write(buf[:8])
		}
	}
	for p := range a.Consumed {
		binary.LittleEndian.PutUint64(buf[:8], a.Consumed[p])
		_, _ = h.Write(buf[:8])
	}
	binary.LittleEndian.PutUint64(buf[:8], uint64(a.highestL2Idx))
	binary.LittleEndian.PutUint32(buf[8:12], a.rngState)
	_, _ = h.Write(buf[:12])
	for i, att := range a.portAttached {
		if att {
			buf[i] = 1
		} else {
			buf[i] = 0
		}
	}
	_, _ = h.Write(buf[:len(a.portAttached)])
	for i, spd := range a.portPeerSpeed {
		buf[i] = byte(spd)
	}
	_, _ = h.Write(buf[:len(a.portPeerSpeed)])
	binary.LittleEndian.PutUint16(buf[0:2], a.portAdminDisabled)
	binary.LittleEndian.PutUint64(buf[2:10], a.cyclesPerSecond.Load())
	_, _ = h.Write(buf[:10])

	f.NIC.Core().WriteStateHash(h)

	_, _ = h.Write(f.Switch.MAC[:])
	_, _ = h.Write(f.Switch.runtimeMAC[:])
	if f.Switch.hasRuntimeMAC {
		buf[0] = 1
	} else {
		buf[0] = 0
	}
	_, _ = h.Write(buf[:1])
	f.Switch.ageClock.WriteStateHash(h)
	f.Switch.rldp.WriteStateHash(h)
}

func writeUint32Slice(h hash.Hash, s []uint32, buf *[1024]byte) {
	const perChunk = len(buf) / 4
	for i := 0; i < len(s); i += perChunk {
		end := min(i+perChunk, len(s))
		off := 0
		for _, v := range s[i:end] {
			binary.LittleEndian.PutUint32(buf[off:off+4], v)
			off += 4
		}
		_, _ = h.Write(buf[:off])
	}
}
