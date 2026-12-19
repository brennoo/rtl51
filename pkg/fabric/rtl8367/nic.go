package rtl8367

import (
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
	NICRXRingBytes = 0x1800 // 0x0000..0x17FF
	NICTXRingBytes = 0x1000 // 0x0000..0x0FFF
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
	return &NIC{
		asic: asic,
		core: soc.NewNICCore(soc.NICConfig{
			RXRingBytes:      NICRXRingBytes,
			TXRingBytes:      NICTXRingBytes,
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
}

// Core returns the underlying shared DMA ring core.
func (n *NIC) Core() *soc.NICCore {
	return n.core
}

// Reset clears queued RX frames, DMA rings, and ring slot pointers back to power-on state.
func (n *NIC) Reset() {
	n.core.Reset()
}

// AttachSFRs hooks SFR_NIC_CTRL (0xB7) onto cpu for synchronous XDATA <-> NIC ring DMA transfers.
func (n *NIC) AttachSFRs(cpu *mcs51.CPU) {
	n.core.AttachSFRs(cpu)
}

// HandleASICRead intercepts reads to the 16-bit NIC ring/interrupt status registers.
func (n *NIC) HandleASICRead(reg uint16) (uint16, bool) {
	switch reg {
	case RegNICRXRDRL:
		return uint16(n.core.RXAvailableBytes()), true
	case RegNICRXRDRH:
		return uint16(n.core.RXAvailableBytes() >> 16), true
	case RegNICTXASRL:
		return n.core.TXSlots(), true
	case RegNICTXASRH:
		return 0, true
	case RegNICIMS:
		return uint16(n.core.IntStatus()), true
	case RegNICCRXCPRL, RegNICCRXCPRH:
		return 0, true
	case RegNICCTXCPRL, RegNICSTXCURPKTRL:
		return n.core.TXSlot(), true
	case RegNICCTXCPRH, RegNICSTXCURPKTRH:
		return 0, true
	default:
		return 0, false
	}
}

// HandleASICWrite handles writes to 16-bit NIC command and interrupt status registers.
func (n *NIC) HandleASICWrite(reg uint16, val uint16) {
	switch reg {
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
