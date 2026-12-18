package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// NIC SFR addresses (from rtl837x_sfr.h).
const (
	SFR_NIC_DATA_L byte = soc.SFR_NIC_DATA_L
	SFR_NIC_DATA_H byte = soc.SFR_NIC_DATA_H
	SFR_NIC_RING_L byte = soc.SFR_NIC_RING_L
	SFR_NIC_RING_H byte = soc.SFR_NIC_RING_H
	SFR_NIC_CTRL   byte = soc.SFR_NIC_CTRL
)

const (
	NICRXRingBytes  = 0x2800 // 0x0000..0x27FF (slots 0x000..0x4FF, 8 bytes/slot)
	NICTXRingBytes  = 0x1000
	RTLTagEtherType = soc.RTLTagEtherType
	RTLTagVersion   = soc.RTLTagVersion
)

// NIC emulates the RTL8372/RTL8373 CPU port ring buffer DMA engine over soc.NICCore.
type NIC struct {
	asic *ASIC
	core *soc.NICCore

	// OnTXFrame is invoked whenever the 8051 transmits an Ethernet frame: eth has its 0x8899 CPU tag
	// already stripped and checksums already offloaded; tag/hasTag are the tag's parsed fields.
	OnTXFrame func(eth []byte, tag CPUTag, hasTag bool)
}

// NewNIC creates and wires a NIC DMA engine to the ASIC register file.
func NewNIC(asic *ASIC) *NIC {
	return &NIC{
		asic: asic,
		core: soc.NewNICCore(soc.NICConfig{
			RXRingBytes:      NICRXRingBytes,
			TXRingBytes:      NICTXRingBytes,
			DescLenOffset:    4,
			DescLenBigEndian: false,
			MinRXTaggedLen:   68,
			RXIntBit:         NICIntRXIS,
		}),
	}
}

// Core returns the underlying shared DMA ring core.
func (n *NIC) Core() *soc.NICCore {
	return n.core
}

// Reset clears the NIC DMA rings, queued RX frames, and ring pointers to their power-on state.
func (n *NIC) Reset() {
	n.core.Reset()
}

// AttachSFRs hooks SFR_NIC_CTRL (0xB7) onto cpu for XDATA <-> NIC ring DMA transfers.
func (n *NIC) AttachSFRs(cpu *mcs51.CPU) {
	n.core.AttachSFRs(cpu)
}

// HandleASICRead intercepts reads to NIC ring status registers (0x7854, 0x7874, 0x787C, 0x7880, 0x7884, 0x7890).
func (n *NIC) HandleASICRead(reg uint16) (uint32, bool) {
	switch reg {
	case RegNICIntSts:
		return n.core.IntStatus(), true
	case RegNICRXBuffData:
		return uint32(n.core.RXAvailableBytes()), true
	case RegCPURXCurrPkt:
		return 0, true
	case RegNICTXBuffAvail:
		return uint32(n.core.TXSlots()), true
	case RegCPUTXCurrPkt, RegNICTXCurrPkt:
		return uint32(n.core.TXSlot()), true
	default:
		return 0, false
	}
}

// HandleASICWrite intercepts writes to RegNICRXCmd (0x784C), RegNICTXCmd (0x7850), and RegNICIntSts (0x7854).
func (n *NIC) HandleASICWrite(reg uint16, val uint32) {
	switch reg {
	case RegNICRXCmd:
		if (val & 1) != 0 {
			n.core.ConsumeRX()
			n.asic.Regs[RegNICRXCmd] = 0
		}
	case RegNICIntSts:
		n.core.ClearIntStatus(val)
		n.asic.Regs[RegNICIntSts] = 0
	case RegNICTXCmd:
		if (val & 1) != 0 {
			n.asic.Regs[RegNICTXCmd] = 0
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

// InjectRXFrame wraps a standard Ethernet frame with the 8-byte Realtek 0x8899 v4 CPU tag
// and 8-byte RX ring header, and queues it for the 8051 NIC driver. It returns false when dropped.
func (n *NIC) InjectRXFrame(ethFrame []byte, srcPort byte) bool {
	return n.core.InjectRXFrame(ethFrame, srcPort)
}

// PumpIRQ asserts External Interrupt 1 (TCON.3 / IE1) while NIC_INT_STS.RXIS is set
// and both NIC_INT_MSK.RXIE and IE.EX1 are enabled.
func (n *NIC) PumpIRQ(cpu *mcs51.CPU) {
	if (n.asic.Regs[RegNICIntMsk] & NICIntRXIE) == 0 {
		return
	}
	n.core.PumpIRQ(cpu, true)
}

// TXResyncs counts TX ring pointer resyncs: bad or overlong descriptors and writes behind txSlot.
func (n *NIC) TXResyncs() uint64 {
	return n.core.TXResyncs()
}
