package rtl8367

import (
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// NIC DMA SFR addresses shared with the DW8051 NIC ring controller.
const (
	SFR_NIC_DATA_L byte = soc.SFR_NIC_DATA_L
	SFR_NIC_DATA_H byte = soc.SFR_NIC_DATA_H
	SFR_NIC_RING_L byte = soc.SFR_NIC_RING_L
	SFR_NIC_RING_H byte = soc.SFR_NIC_RING_H
	SFR_NIC_CTRL   byte = soc.SFR_NIC_CTRL
)

const (
	// Cold-reset shared-SRAM defaults verified on physical RTL8367S silicon:
	// rxStop = 0x01FF (512 slots = 4 KB), txStop = 0x03FF (512 TX slots = 4 KB).
	// Stock firmware expands RX to 0x1800 via 0x1A46:47 = 0x02FF and sets TX via 0x1A44:45 = 0x03FE.
	NICRXRingBytes = int(regmap.RTL8367NICRXStopDefault+1) * 8
	NICTXRingBytes = int(regmap.RTL8367NICTXStopDefault-regmap.RTL8367NICRXStopDefault) * 8
)

// NIC emulates the RTL8367C / RTL8370B 16-bit CPU port DMA rings over soc.NICCore.
type NIC struct {
	asic *ASIC
	core *soc.NICCore

	// OnTXFrame is invoked when the DW8051 transmits a frame; eth has any 0x8899 CPU tag stripped
	// and requested IPv4/UDP/TCP checksums offloaded.
	OnTXFrame func(eth []byte, tag soc.CPUTag, hasTag bool)
}

// NewNIC creates a 16-bit NIC DMA controller backed by asic.
func NewNIC(asic *ASIC) *NIC {
	n := &NIC{
		asic: asic,
		core: soc.NewNICCore(soc.NICConfig{
			RXRingBytes:      NICRXRingBytes,
			TXRingBytes:      NICTXRingBytes,
			TXBaseSlot:       regmap.RTL8367NICRXStopDefault + 1,
			DescLenOffset:    6,
			DescLenBigEndian: true,
			MinRXTaggedLen:   72,
			MinRXTaggedLenFunc: func() int {
				if asic != nil && asic.Regs[RegCPUCtrl]&CPUCtrlTagRXByteCountBit != 0 {
					return 64
				}
				return 72
			},
			RXIntBit: uint32(NICIntRXIS),
		}),
	}
	n.applyRingBounds()
	return n
}

func (n *NIC) applyRingBounds() {
	if n.asic == nil {
		return
	}
	rxStop := (((n.asic.Regs[RegNICRXBuffCtrlH] & 0xFF) << 8) | (n.asic.Regs[RegNICRXBuffCtrlL] & 0xFF)) & regmap.RTL8367NICRXStopMask
	txStop := (((n.asic.Regs[RegNICTXBuffCtrlH] & 0xFF) << 8) | (n.asic.Regs[RegNICTXBuffCtrlL] & 0xFF)) & regmap.RTL8367NICTXStopMask
	rxBytes := int(rxStop+1) * 8
	txBase := rxStop + 1
	var txBytes int
	if txStop > rxStop {
		txBytes = int(txStop-rxStop) * 8
	}
	n.core.SetRingBounds(rxBytes, txBytes, txBase)
}

// Core returns the underlying shared DMA ring core.
func (n *NIC) Core() *soc.NICCore {
	return n.core
}

// Reset clears queued RX frames, DMA rings, and ring slot pointers while preserving active 0x1A44..0x1A47 bounds.
func (n *NIC) Reset() {
	n.core.Reset()
	n.applyRingBounds()
}

// AttachSFRs hooks SFR_NIC_CTRL (0xB7) onto cpu for synchronous XDATA <-> NIC ring DMA transfers.
func (n *NIC) AttachSFRs(cpu *mcs51.CPU) {
	n.core.AttachSFRs(cpu)
}

// HandleASICRead intercepts reads to the 16-bit NIC ring/interrupt status registers.
func (n *NIC) HandleASICRead(reg uint16) (uint16, bool) {
	switch reg {
	case RegNICRXRDRL:
		return uint16(n.core.RXAvailableBytes() & 0xFF), true
	case RegNICRXRDRH:
		return uint16((n.core.RXAvailableBytes() >> 8) & 0xFF), true
	case RegNICTXASRL:
		return n.core.TXAvailableSlots() & 0xFF, true
	case RegNICTXASRH:
		return (n.core.TXAvailableSlots() >> 8) & 0xFF, true
	case RegNICIMS:
		return uint16(n.core.IntStatus()), true
	case RegNICCRXCPRL, RegNICCRXCPRH:
		return 0, true
	case RegNICCTXCPRL, RegNICSTXCURPKTRL:
		return n.core.TXSlot() & 0xFF, true
	case RegNICCTXCPRH, RegNICSTXCURPKTRH:
		return (n.core.TXSlot() >> 8) & 0xFF, true
	default:
		return 0, false
	}
}

// HandleASICWrite handles writes to 16-bit NIC ring bound, command, and interrupt status registers.
func (n *NIC) HandleASICWrite(reg uint16, val uint16) {
	switch reg {
	case RegNICTXBuffCtrlL, RegNICTXBuffCtrlH, RegNICRXBuffCtrlL, RegNICRXBuffCtrlH:
		n.applyRingBounds()
	case RegNICRXCMDR:
		if val&1 != 0 {
			n.core.ConsumeRX()
			n.asic.Regs[RegNICRXCMDR] = 0
		}
	case RegNICIMS:
		n.core.ClearIntStatus(uint32(val))
		n.asic.Regs[RegNICIMS] = 0
	case RegNICTXCMDR:
		if val&1 != 0 {
			n.asic.Regs[RegNICTXCMDR] = 0
			frames := n.core.DrainTX()
			cb := n.OnTXFrame
			if cb == nil {
				return
			}
			for _, f := range frames {
				cb(f.Eth, f.Tag, f.HasTag)
			}
		}
	}
}

// InjectRXFrame wraps ethFrame in an 8-byte 0x8899 v4 CPU tag and 8-byte big-endian-length RX
// ring descriptor, staging or queuing it for DW8051 consumption. It returns false when dropped.
func (n *NIC) InjectRXFrame(ethFrame []byte, srcPort byte) bool {
	return n.InjectRXFrameWithReason(ethFrame, srcPort, 0)
}

// InjectRXFrameWithReason wraps ethFrame with the given 0x8899 v4 CPU tag reason byte and
// 8-byte big-endian-length RX ring descriptor. It returns false when dropped.
func (n *NIC) InjectRXFrameWithReason(ethFrame []byte, srcPort, reason byte) bool {
	return n.core.InjectRXFrameWithReason(ethFrame, srcPort, reason)
}

// PumpIRQ asserts External Interrupt 1 (TCON.3 / IE1) while NIC_IMS.RXIS is set
// and both NIC_IMR.RXIE and IE.EX1 are enabled.
func (n *NIC) PumpIRQ(cpu *mcs51.CPU) {
	if (n.asic.Regs[RegNICIMR] & NICIntRXIE) == 0 {
		return
	}
	n.core.PumpIRQ(cpu, true)
}

// TXResyncs counts TX ring pointer resyncs on bad descriptors or writes behind txSlot.
func (n *NIC) TXResyncs() uint64 {
	return n.core.TXResyncs()
}
