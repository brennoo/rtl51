package rtl8367

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// NIC DMA SFR addresses shared with the DW8051 NIC ring controller.
const (
	SFR_NIC_DATA_L byte = 0xB3
	SFR_NIC_DATA_H byte = 0xB4
	SFR_NIC_RING_L byte = 0xB5
	SFR_NIC_RING_H byte = 0xB6
	SFR_NIC_CTRL   byte = 0xB7
)

const (
	NICRXRingBytes    = 0x1800 // 0x0000..0x17FF
	NICTXRingBytes    = 0x1000 // 0x0000..0x0FFF
	nicTXSlots        = NICTXRingBytes / 8
	maxRXQueueDepth   = 256
	rxControlHeadroom = 32
)

// NIC emulates the RTL8367C / RTL8370B 16-bit CPU port DMA rings and Realtek 0x8899 v4 tagger.
type NIC struct {
	mu       sync.Mutex
	asic     *ASIC
	rxQueue  [][]byte
	rxRing   [NICRXRingBytes]byte
	txRing   [NICTXRingBytes]byte
	txSlot   uint16
	txHead   uint16
	rxSeq    byte
	rxIntSts atomic.Uint32

	txResyncs uint64

	// OnTXFrame is invoked when the DW8051 transmits a frame; eth has any 0x8899 CPU tag stripped
	// and requested IPv4/UDP/TCP checksums offloaded.
	OnTXFrame func(eth []byte, tag soc.CPUTag, hasTag bool)
}

// NewNIC creates a 16-bit NIC DMA controller backed by asic.
func NewNIC(asic *ASIC) *NIC {
	return &NIC{asic: asic}
}

// Reset clears queued RX frames, DMA rings, and ring slot pointers back to power-on state.
func (n *NIC) Reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rxQueue = nil
	clear(n.rxRing[:])
	clear(n.txRing[:])
	n.txSlot = 0
	n.txHead = 0
	n.rxSeq = 0
	n.rxIntSts.Store(0)
}

// AttachSFRs hooks SFR_NIC_CTRL (0xB7) onto cpu for synchronous XDATA <-> NIC ring DMA transfers.
func (n *NIC) AttachSFRs(cpu *mcs51.CPU) {
	cpu.SetSFRHooks(SFR_NIC_CTRL, func(c *mcs51.CPU, addr byte) byte {
		return 0
	}, func(c *mcs51.CPU, addr, words8 byte) {
		c.SetRawSFR(SFR_NIC_CTRL, 0)
		if words8 == 0 {
			return
		}
		xdataAddr := (uint16(c.RawSFR(SFR_NIC_DATA_H)) << 8) | uint16(c.RawSFR(SFR_NIC_DATA_L))
		ringPtr := (uint16(c.RawSFR(SFR_NIC_RING_H)) << 8) | uint16(c.RawSFR(SFR_NIC_RING_L))
		byteCount := int(words8) * 8

		n.mu.Lock()
		defer n.mu.Unlock()

		if ringPtr&0x8000 != 0 {
			n.txDMALocked(int(ringPtr&0x7FFF), c.XDATA[:], xdataAddr, byteCount)
			return
		}
		ringOff := int(ringPtr & 0x3FFF)
		for i := range byteCount {
			src := (ringOff + i) % NICRXRingBytes
			c.XDATA[xdataAddr+uint16(i)] = n.rxRing[src]
		}
	})
}

// HandleASICRead intercepts reads to the 16-bit NIC ring/interrupt status registers.
func (n *NIC) HandleASICRead(reg uint16) (uint16, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()

	switch reg {
	case RegNICRXRDRL:
		if len(n.rxQueue) > 0 {
			return uint16(len(n.rxQueue[0])), true
		}
		return 0, true
	case RegNICRXRDRH:
		if len(n.rxQueue) > 0 {
			return uint16(len(n.rxQueue[0]) >> 16), true
		}
		return 0, true
	case RegNICTXASRL:
		return uint16(nicTXSlots), true
	case RegNICTXASRH:
		return 0, true
	case RegNICIMS:
		return uint16(n.rxIntSts.Load()), true
	case RegNICCRXCPRL, RegNICCRXCPRH:
		return 0, true
	case RegNICCTXCPRL, RegNICSTXCURPKTRL:
		return n.txSlot, true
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
			n.mu.Lock()
			if len(n.rxQueue) > 0 {
				n.rxQueue = n.rxQueue[1:]
				n.stageNextRXLocked()
			}
			if len(n.rxQueue) > 0 {
				n.rxIntSts.Or(uint32(NICIntRXIS))
			} else {
				n.rxIntSts.And(^uint32(NICIntRXIS))
			}
			n.asic.Regs[RegNICRXCMDR] = 0
			n.mu.Unlock()
		}
	case RegNICIMS:
		n.mu.Lock()
		n.rxIntSts.And(^uint32(val))
		n.asic.Regs[RegNICIMS] = 0
		n.mu.Unlock()
	case RegNICTXCMDR:
		if val&1 != 0 {
			n.mu.Lock()
			n.asic.Regs[RegNICTXCMDR] = 0
			frames := n.drainTXLocked()
			cb := n.OnTXFrame
			n.mu.Unlock()
			if cb == nil {
				return
			}
			for _, f := range frames {
				cb(f.eth, f.tag, f.hasTag)
			}
		}
	}
}

// InjectRXFrame wraps ethFrame in an 8-byte 0x8899 v4 CPU tag and 8-byte big-endian-length RX
// ring descriptor, staging or queuing it for DW8051 consumption. It returns false when dropped.
func (n *NIC) InjectRXFrame(ethFrame []byte, srcPort byte) bool {
	if len(ethFrame) < 14 {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	ctrl := soc.IsControlFrame(ethFrame)
	limit := maxRXQueueDepth - rxControlHeadroom
	if ctrl {
		limit = maxRXQueueDepth
	}
	if len(n.rxQueue) >= limit {
		return false
	}

	minRXLen := 72
	if n.asic != nil && n.asic.Regs[RegCPUCtrl]&CPUCtrlTagRXByteCountBit != 0 {
		minRXLen = 64
	}
	n.rxSeq++
	taggedLen := max(len(ethFrame)+8, minRXLen)

	// 8-byte RX ring descriptor with big-endian [6:7] frame length, followed by zero-padded tagged frame.
	pkt := make([]byte, 8+taggedLen)
	pkt[0] = n.rxSeq
	pkt[3] = srcPort & 0x0F
	pkt[6] = byte(taggedLen >> 8)
	pkt[7] = byte(taggedLen)
	soc.WriteCPUTaggedFrame(pkt[8:], ethFrame, 0, uint16(srcPort))

	if ctrl && len(n.rxQueue) > 1 {
		pos := 1
		for pos < len(n.rxQueue) && soc.IsControlFrame(n.rxQueue[pos][8:]) {
			pos++
		}
		n.rxQueue = slices.Insert(n.rxQueue, pos, pkt)
	} else {
		n.rxQueue = append(n.rxQueue, pkt)
		if len(n.rxQueue) == 1 {
			n.stageNextRXLocked()
		}
	}
	n.rxIntSts.Or(uint32(NICIntRXIS))
	return true
}

// PumpIRQ asserts External Interrupt 1 (TCON.3 / IE1) while NIC_IMS.RXIS is set
// and both NIC_IMR.RXIE and IE.EX1 are enabled.
func (n *NIC) PumpIRQ(cpu *mcs51.CPU) {
	soc.PumpEX1IRQ(cpu, (n.asic.Regs[RegNICIMR]&NICIntRXIE) != 0, (uint16(n.rxIntSts.Load())&NICIntRXIS) != 0)
}

func (n *NIC) stageNextRXLocked() {
	clear(n.rxRing[:])
	if len(n.rxQueue) == 0 {
		return
	}
	copy(n.rxRing[:], n.rxQueue[0])
}

// txDMALocked copies count bytes of xdata[addr:] into the TX ring at ringOff and advances txHead.
// The maximum supported Ethernet frame (1600 B, ~201 slots) is smaller than half the 512-slot
// TX ring (nicTXSlots/2 = 256), so any write starting > nicTXSlots/2 ahead of txSlot and past
// pending cannot be a forward continuation and safely triggers a resync instead of advancing txHead.
func (n *NIC) txDMALocked(ringOff int, xdata []byte, addr uint16, count int) {
	newHead, resync := soc.WriteTXRingDMA(n.txRing[:], n.txSlot, n.txHead, ringOff, xdata, addr, count)
	if resync {
		n.txResyncs++
		return
	}
	n.txHead = newHead
}

// TXResyncs counts TX ring pointer resyncs on bad descriptors or writes behind txSlot.
func (n *NIC) TXResyncs() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.txResyncs
}

type txFrame struct {
	eth    []byte
	tag    soc.CPUTag
	hasTag bool
}

func (n *NIC) drainTXLocked() []txFrame {
	var out []txFrame
	for n.txSlot != n.txHead {
		eth, tag, hasTag, ok := n.extractTXFrameLocked()
		if !ok {
			n.txSlot = n.txHead
			n.txResyncs++
			break
		}
		out = append(out, txFrame{eth, tag, hasTag})
	}
	return out
}

func (n *NIC) extractTXFrameLocked() (eth []byte, tag soc.CPUTag, hasTag, ok bool) {
	start := int(n.txSlot) * 8
	// 8-byte TX descriptor: [ctrl0..3, 0, 0, len_hi, len_lo] (offload flags at byte +1, big-endian length at [6:7]).
	offloadFlags := n.txRing[(start+1)%len(n.txRing)]
	frameLen := (int(n.txRing[(start+6)%len(n.txRing)]) << 8) | int(n.txRing[(start+7)%len(n.txRing)])
	slots := uint16((frameLen + 8 + 7) / 8)
	if frameLen < 14 || frameLen > 1600 || slots > (n.txHead-n.txSlot)%nicTXSlots {
		return nil, soc.CPUTag{}, false, false
	}
	n.txSlot = (n.txSlot + slots) % nicTXSlots
	raw := make([]byte, frameLen)
	for i := range frameLen {
		raw[i] = n.txRing[(start+8+i)%len(n.txRing)]
	}

	eth, tag, hasTag = soc.ParseCPUTag(raw)
	if offloadFlags&0x07 != 0 {
		soc.ComputeChecksums(eth)
	}
	return eth, tag, hasTag, true
}
