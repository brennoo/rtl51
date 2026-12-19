package rtl837x

import (
	"bytes"

	"github.com/brennoo/rtl51/pkg/chip/regmap"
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
	NICTXRingBytes  = 0x17F8 // 0x2800..0x3FF7 (slots 0x500..0x7FE, 767 slots * 8 bytes)
	RTLTagEtherType = soc.RTLTagEtherType
	RTLTagVersion   = soc.RTLTagVersion
)

// NIC emulates the RTL8372/RTL8373 CPU port ring buffer DMA engine over soc.NICCore.
type NIC struct {
	asic *ASIC
	core *soc.NICCore

	// OnTXFrame is invoked whenever the 8051 transmits an Ethernet frame: eth has its 0x8899 CPU tag
	// already stripped (when CPU tag aware) and requested checksums offloaded; tag/hasTag are the parsed fields.
	OnTXFrame func(eth []byte, tag CPUTag, hasTag bool)

	// SwitchMAC returns the switch's own MAC address for RXPPS unicast filtering.
	SwitchMAC func() [6]byte
}

// NewNIC creates and wires a NIC DMA engine to the ASIC register file.
func NewNIC(asic *ASIC) *NIC {
	n := &NIC{asic: asic}
	n.core = soc.NewNICCore(soc.NICConfig{
		RXRingBytes:         NICRXRingBytes,
		TXRingBytes:         NICTXRingBytes,
		TXBaseSlot:          uint16(regmap.RTL837xNICRXStopDefault + 1),
		DescLenOffset:       4,
		DescLenBigEndian:    false,
		MinRXTaggedLen:      68,
		RXIntBit:            NICIntRXIS,
		PopulateRXDescFlags: true,
		InsertCPUTagFunc:    n.ShouldInsertCPUTag,
		ParseCPUTagFunc:     n.isCPUTagAware,
	})
	return n
}

// ShouldInsertCPUTag reports whether RegCPUTagCtrl (0x6720) enables inserting a 0x8899 v4
// CPU tag on an internal CPU RX frame with the given hardware trap reason.
func (n *NIC) ShouldInsertCPUTag(reason byte) bool {
	if n.asic == nil {
		return true
	}
	ctrl := n.asic.Regs[RegCPUTagCtrl]
	if ctrl&regmap.RTL837xCPUTagIntEnBit == 0 {
		return false
	}
	mode := (ctrl >> regmap.RTL837xCPUTagIntInsertShift) & regmap.RTL837xCPUTagInsertMask
	switch mode {
	case regmap.RTL837xCPUTagInsertAll:
		return true
	case regmap.RTL837xCPUTagInsertTrap:
		return reason != 0
	default:
		return false
	}
}

func (n *NIC) isCPUTagAware() bool {
	if n.asic == nil {
		return true
	}
	return (n.asic.Regs[RegCPUTagAwareCtrl] & (uint32(1) << CPUPort)) != 0
}

func (n *NIC) applyRingBounds() {
	n.applyRingBoundsWithBase(0, false)
}

func (n *NIC) applyRingBoundsWithBase(txBaseOverride uint16, useOverride bool) {
	if n.asic == nil {
		return
	}
	rxStop := n.asic.Regs[RegNICRXBuffCtrl] & regmap.RTL837xNICRingStopMask
	txStop := n.asic.Regs[RegNICBuffSizeCtrl] & regmap.RTL837xNICRingStopMask
	rxBytes := int(rxStop+1) * 8
	var txBytes int
	var txBase uint16
	if txStop > rxStop {
		txBytes = int(txStop-rxStop) * 8
		txBase = uint16(rxStop + 1)
	}
	if useOverride {
		txBase = txBaseOverride
		if txBytes == 0 {
			txBytes = int(n.core.TXSlots()) * 8
		}
	}
	n.core.SetRingBounds(rxBytes, txBytes, txBase)
}

// Core returns the underlying shared DMA ring core.
func (n *NIC) Core() *soc.NICCore {
	return n.core
}

// Reset clears the NIC DMA rings, queued RX frames, and ring pointers while preserving active CSR bounds.
func (n *NIC) Reset() {
	n.core.Reset()
	n.applyRingBounds()
}

// SoftReset emulates standalone SW_NIC_RST (0x0024 bit 2): it clears DMA rings and queues while preserving
// active CSR bounds and resetting the TX base/pointer (0x7884/0x7890) to 0x0400 until a subsequent 0x7848 write re-latches rxStop+1.
func (n *NIC) SoftReset() {
	n.core.Reset()
	n.applyRingBoundsWithBase(uint16(regmap.RTL837xNICSoftResetTXSlot), true)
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
		return uint32(n.core.TXAvailableSlots()), true
	case RegCPUTXCurrPkt, RegNICTXCurrPkt:
		return uint32(n.core.TXSlot()), true
	default:
		return 0, false
	}
}

// HandleASICWrite intercepts writes to NIC ring bound, command, and interrupt status registers.
func (n *NIC) HandleASICWrite(reg uint16, val uint32) {
	if n.asic == nil {
		return
	}
	switch reg {
	case RegNICBuffSizeCtrl, RegNICRXBuffCtrl:
		n.applyRingBounds()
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
			txCtrl := n.asic.Regs[RegNICTXCtrl]
			if txCtrl&regmap.RTL837xNICTXCtrlEnBit == 0 {
				return
			}
			frames := n.core.DrainTX()
			if txCtrl&regmap.RTL837xNICTXCtrlLoopbackBit != 0 {
				for _, f := range frames {
					n.InjectRXFrameWithReason(f.Eth, CPUPort, 0)
				}
				return
			}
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

func rxMTUBytes(rxCtrl uint32) int {
	switch (rxCtrl >> regmap.RTL837xNICRXCtrlMTUShift) & regmap.RTL837xNICRXCtrlMTUMask {
	case 1:
		return 2048
	case 2, 3:
		return 4096
	default:
		return 1534
	}
}

func rxAccepts(rxCtrl uint32, ethFrame []byte, swMAC [6]byte) bool {
	if len(ethFrame) < 14 {
		return false
	}
	if rxCtrl&regmap.RTL837xNICRXCtrlAllBit != 0 {
		return true
	}
	if etype, _, _, _, ok := soc.ParseEthernet(ethFrame); ok && etype == 0x0806 && rxCtrl&regmap.RTL837xNICRXCtrlARPBit != 0 {
		return true
	}
	if bytes.Equal(ethFrame[:6], bcastDA) {
		return rxCtrl&regmap.RTL837xNICRXCtrlBCBit != 0
	}
	if ethFrame[0]&1 != 0 {
		return rxCtrl&regmap.RTL837xNICRXCtrlMCBit != 0
	}
	// [SDK rtk_nic_rxpps_t]: 0=DROPALL, 1=RXMATCHED, 2=RXUNMATCHED, 3=RXALL.
	// [Inferred]: unicast DA matching compares against single SwitchMAC without phyPktHashFltr hashing.
	switch (rxCtrl >> regmap.RTL837xNICRXCtrlPPSShift) & regmap.RTL837xNICRXCtrlPPSMask {
	case 0:
		return false
	case 1:
		return swMAC != ([6]byte{}) && bytes.Equal(ethFrame[:6], swMAC[:])
	case 2:
		return swMAC == ([6]byte{}) || !bytes.Equal(ethFrame[:6], swMAC[:])
	default:
		return true
	}
}

// InjectRXFrame wraps a standard Ethernet frame with the 8-byte Realtek 0x8899 v4 CPU tag
// and 8-byte RX ring header, and queues it for the 8051 NIC driver. It returns false when dropped.
func (n *NIC) InjectRXFrame(ethFrame []byte, srcPort byte) bool {
	return n.InjectRXFrameWithReason(ethFrame, srcPort, 0)
}

// InjectRXFrameWithReason gates and filters ethFrame using RegNICRXCtrl (0x785C), optionally
// inserts the 0x8899 v4 CPU tag carrying reason per RegCPUTagCtrl (0x6720), and queues it.
// RMCRC (bit 1), RCRCEPE (bit 2), and RXPAD (bit 18, 0 on Horaco silicon) are intentional no-ops
// on FCS-less, error-free emulated wire frames that already pad to 60/68 bytes.
func (n *NIC) InjectRXFrameWithReason(ethFrame []byte, srcPort, reason byte) bool {
	if n.asic == nil {
		return n.core.InjectRXFrameWithReason(ethFrame, srcPort, reason)
	}
	rxCtrl := n.asic.Regs[RegNICRXCtrl]
	if rxCtrl&regmap.RTL837xNICRXCtrlEnBit == 0 {
		return false
	}
	tagLen := 0
	if n.ShouldInsertCPUTag(reason) {
		tagLen = 8
	}
	if len(ethFrame)+tagLen > rxMTUBytes(rxCtrl) {
		return false
	}
	var swMAC [6]byte
	if n.SwitchMAC != nil {
		swMAC = n.SwitchMAC()
	}
	if !rxAccepts(rxCtrl, ethFrame, swMAC) {
		return false
	}
	_, _, l3Err, l4Err := soc.ClassifyRXFrame(ethFrame, false, false)
	if (l3Err && rxCtrl&regmap.RTL837xNICRXCtrlL3ErrBit == 0) ||
		(l4Err && rxCtrl&regmap.RTL837xNICRXCtrlL4ErrBit == 0) {
		return false
	}
	return n.core.InjectRXFrameWithReason(ethFrame, srcPort, reason)
}

// PumpIRQ asserts External Interrupt 1 (TCON.3 / IE1) while NIC_INT_STS.RXIS is set
// and both NIC_INT_MSK.RXIE and IE.EX1 are enabled.
func (n *NIC) PumpIRQ(cpu *mcs51.CPU) {
	if n.asic == nil || (n.asic.Regs[RegNICIntMsk]&NICIntRXIE) == 0 {
		return
	}
	n.core.PumpIRQ(cpu, true)
}

// TXResyncs counts TX ring pointer resyncs: bad or overlong descriptors and writes behind txSlot.
func (n *NIC) TXResyncs() uint64 {
	return n.core.TXResyncs()
}
