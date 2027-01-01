package rtl8367

import (
	"encoding/binary"
	"hash"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ fabric.Fabric = (*Fabric)(nil)

// Fabric implements fabric.Fabric for the 16-bit RTL8367C / RTL8370B switchcore family.
type Fabric struct {
	ASIC   *ASIC
	NIC    *NIC
	Switch *Switch
}

// New constructs an RTL8367 Fabric instance from cfg and cb.
func New(cfg fabric.Config, cb fabric.Callbacks) *Fabric {
	asic := NewASIC(uint16(cfg.ChipID))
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
	asic.OnNICReset = nic.Reset
	asic.OnSwitchReset = func() {
		nic.Reset()
		sw.Reset()
	}
	asic.OnSoftReset = cb.OnSoftReset
	nic.OnTXFrame = cb.OnCPUTX

	return &Fabric{
		ASIC:   asic,
		NIC:    nic,
		Switch: sw,
	}
}

// NewFabric is the fabric.Constructor entry point registered for chip.FamilyRTL8367.
func NewFabric(cfg fabric.Config, cb fabric.Callbacks) (fabric.Fabric, error) {
	return New(cfg, cb), nil
}

// Topology returns the resolved RTL8367C / RTL8370B chip port geometry.
func (f *Fabric) Topology() fabric.Topology {
	chipID := f.ASIC.ChipID()
	return fabric.Topology{
		Family:        chip.FamilyRTL8367,
		ChipID:        uint32(chipID),
		NumChipPorts:  NumChipPortsForChip(chipID),
		CPUPort:       CPUPortForChip(chipID),
		FrontPortMask: FrontPortMask(chipID),
	}
}

// AttachCPU hooks the split 16-bit switchcore SFR bus and NIC DMA SFRs onto cpu.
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
		soc.PumpEX0IRQ(cpu, pending, f.ASIC.tracer.Load(), "rtl8367-link")
	}
	f.NIC.PumpIRQ(cpu)
}

// CyclesPerSecond returns the current DW8051 instruction cycle rate derived from RegDW8051Rdy (0x1336).
func (f *Fabric) CyclesPerSecond() uint64 {
	return f.ASIC.CyclesPerSecond()
}

// SecondTick performs per-second fabric housekeeping (dynamic L2 LUT aging and RLDP probes).
func (f *Fabric) SecondTick() []soc.Egress {
	f.Switch.AgeTick()
	return f.Switch.RLDPTick()
}

// Reset restores volatile switchcore, NIC DMA, and forwarding state to power-on defaults.
func (f *Fabric) Reset() {
	f.ASIC.Reset()
	f.NIC.Reset()
	f.Switch.Reset()
}

// SetPortAttached sets whether an external peer is attached to front chip port p.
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
// always including internal cpuPort.
func (f *Fabric) LinkUpMask() uint16 {
	return f.ASIC.LinkUpMask()
}

// AdminEnabledMask returns the bitmask of valid chip ports not administratively disabled,
// always including cpuPort.
func (f *Fabric) AdminEnabledMask() uint16 {
	return f.ASIC.AdminEnabledMask()
}

// IngressActive reports whether port is an existing, admin-enabled front chip port.
func (f *Fabric) IngressActive(port uint8) bool {
	return f.ASIC.isValidFrontPort(port) && (f.ASIC.AdminEnabledMask()>>port)&1 != 0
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

// CPURXTagged reports whether RTL8367 CPU RX frames carry a synthesized 0x8899 v4 tag.
func (f *Fabric) CPURXTagged(uint8) bool {
	return true
}

// SwitchMAC returns the switch's own MAC address.
func (f *Fabric) SwitchMAC() [6]byte {
	return f.Switch.SwitchMAC()
}

// SetSwitchMAC updates the switch's own MAC address.
func (f *Fabric) SetSwitchMAC(mac [6]byte) {
	f.Switch.MAC = mac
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

// WriteStateHash writes the deterministic serialized RTL8367 Fabric state to h.
func (f *Fabric) WriteStateHash(h hash.Hash) {
	a := f.ASIC
	var buf [1024]byte
	binary.LittleEndian.PutUint16(buf[0:2], a.chipID)
	buf[2] = a.cpuPort
	binary.LittleEndian.PutUint16(buf[3:5], a.frontPortMask)
	_, _ = h.Write(buf[:5])

	writeUint16Slice(h, a.Regs[:], &buf)
	for i := range a.CVLAN {
		writeUint16Slice(h, a.CVLAN[i][:], &buf)
	}
	for i := range a.L2Table {
		writeUint16Slice(h, a.L2Table[i][:], &buf)
	}
	fabric.WriteSortedMapU32U16(h, a.PHYOCP, &buf)
	fabric.WriteSortedMapU32U16(h, a.PHYRTCTSRAM, &buf)
	for p := range a.MIB {
		writeUint16Slice(h, a.MIB[p][:], &buf)
	}
	binary.LittleEndian.PutUint64(buf[:8], uint64(a.highestL2Idx))
	_, _ = h.Write(buf[:8])
	writeUint16Slice(h, a.l2PortLearnCnt[:], &buf)
	for i, spd := range a.portPeerSpeed {
		buf[i] = byte(spd)
	}
	_, _ = h.Write(buf[:len(a.portPeerSpeed)])
	binary.LittleEndian.PutUint16(buf[0:2], a.attachedMask)
	binary.LittleEndian.PutUint16(buf[2:4], a.portAdminDisabled)
	buf[4] = a.bmsrLinkLatchedLow
	binary.LittleEndian.PutUint64(buf[5:13], a.cyclesPerSecond.Load())
	_, _ = h.Write(buf[:13])

	f.NIC.Core().WriteStateHash(h)

	_, _ = h.Write(f.Switch.MAC[:])
	f.Switch.ageClock.WriteStateHash(h)
	f.Switch.rldp.WriteStateHash(h)
}

func writeUint16Slice(h hash.Hash, s []uint16, buf *[1024]byte) {
	const perChunk = len(buf) / 2
	for i := 0; i < len(s); i += perChunk {
		end := min(i+perChunk, len(s))
		off := 0
		for _, v := range s[i:end] {
			binary.LittleEndian.PutUint16(buf[off:off+2], v)
			off += 2
		}
		_, _ = h.Write(buf[:off])
	}
}
