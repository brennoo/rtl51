package soc

import (
	"encoding/binary"
	"hash"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// Shared DW8051 NIC ring buffer DMA SFR addresses.
const (
	SFR_NIC_DATA_L byte = 0xB3
	SFR_NIC_DATA_H byte = 0xB4
	SFR_NIC_RING_L byte = 0xB5
	SFR_NIC_RING_H byte = 0xB6
	SFR_NIC_CTRL   byte = 0xB7
)

const (
	// MaxNICRXQueueDepth bounds pending CPU RX packets before frames are dropped.
	MaxNICRXQueueDepth = 256
	// NICRXControlHeadroom reserves tail capacity in the CPU RX queue for link-local control frames.
	NICRXControlHeadroom = 32
)

// NICConfig parameterizes the silicon-specific differences of the shared DW8051 NIC DMA engine.
type NICConfig struct {
	RXRingBytes         int
	TXRingBytes         int
	TXBaseSlot          uint16 // hardware slot offset of TX ring start in shared NIC SRAM (rxStop+1 on both RTL8367 and RTL837x)
	DescLenOffset       int    // byte offset of 16-bit frame length inside 8-byte RX/TX descriptors (4 or 6)
	DescLenBigEndian    bool   // false on RTL837x (LE), true on RTL8367 (BE)
	MinRXTaggedLen      int    // baseline minimum padded tagged frame length on CPU RX (68 or 72)
	MinRXTaggedLenFunc  func() int
	RXIntBit            uint32 // RXIS interrupt bit mask (0x02 on RTL837x, 0x80 on RTL8367)
	PopulateRXDescFlags bool
	InsertCPUTagFunc    func(reason byte) bool
	ParseCPUTagFunc     func() bool
}

// NICTXFrame is a single frame extracted from the DW8051 NIC TX DMA ring.
type NICTXFrame struct {
	Eth    []byte
	Tag    CPUTag
	HasTag bool
}

// NICCore implements the shared DW8051 SFR 0xB3..0xB7 RX/TX circular ring DMA engine,
// 0x8899 v4 CPU tag wrapping/parsing, control-frame RX preemption, and IPv4/TCP/UDP checksum offload.
type NICCore struct {
	mu         sync.Mutex
	cfg        NICConfig
	rxQueue    [][]byte
	rxRing     []byte
	txRing     []byte
	txBaseSlot uint16
	txSlot     uint16
	txHead     uint16
	txSlots    uint16
	rxSeq      byte
	rxIntSts   atomic.Uint32
	txResyncs  uint64
	tracer     atomic.Pointer[Tracer]
}

// SetTracer installs or clears the NIC and EX1 IRQ tracer.
func (n *NICCore) SetTracer(t *Tracer) {
	if n == nil {
		return
	}
	n.tracer.Store(t)
}

// NewNICCore constructs a shared DW8051 NIC DMA core parameterized by cfg.
func NewNICCore(cfg NICConfig) *NICCore {
	if cfg.RXRingBytes <= 0 {
		panic("soc.NewNICCore: RXRingBytes must be > 0")
	}
	if cfg.TXRingBytes <= 0 || cfg.TXRingBytes%8 != 0 {
		panic("soc.NewNICCore: TXRingBytes must be > 0 and a multiple of 8")
	}
	if cfg.DescLenOffset < 0 || cfg.DescLenOffset > 6 {
		panic("soc.NewNICCore: DescLenOffset must be in 0..6")
	}
	return &NICCore{
		cfg:        cfg,
		rxRing:     make([]byte, cfg.RXRingBytes),
		txRing:     make([]byte, cfg.TXRingBytes),
		txBaseSlot: cfg.TXBaseSlot,
		txSlots:    uint16(cfg.TXRingBytes / 8),
	}
}

// SetRingBounds dynamically resizes the RX and/or TX DMA rings and updates txBaseSlot.
// Negative or non-8-byte-aligned sizes leave the respective ring unchanged.
// A zero rxBytes leaves RX unchanged; a zero txBytes disables TX (0 available slots).
// Shrinking RX immediately prunes all queued packets exceeding the new ring size and emits
// rx-drop (detail="ring-resize").
// Pending TX packets are preserved in-place only when txBaseSlot is unchanged and the pending
// range is non-wrapped and fits strictly within the new ring (txHead > txSlot && txHead < newSlots),
// so guest-visible DMA slot offsets are never silently relocated. When pending TX is wrapped or
// extends to/past the new ring end (physical SRAM does not compact/relocate descriptors and
// hardware behavior for in-flight wrapped resizes is unverified), SetRingBounds resets txSlot and
// txHead to 0, increments txResyncs, and emits tx-resync (detail="ring-resize").
func (n *NICCore) SetRingBounds(rxBytes, txBytes int, txBaseSlot uint16) {
	var (
		rxDropped  int
		txResynced bool
		txSlot     uint16
	)
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if rxBytes > 0 && rxBytes%8 == 0 && rxBytes != len(n.rxRing) {
			n.rxRing = make([]byte, rxBytes)
			before := len(n.rxQueue)
			n.rxQueue = slices.DeleteFunc(n.rxQueue, func(pkt []byte) bool {
				return len(pkt) > len(n.rxRing)
			})
			rxDropped = before - len(n.rxQueue)
			n.stageNextRXLocked()
		}
		if txBytes >= 0 && txBytes%8 == 0 && (txBytes != len(n.txRing) || txBaseSlot != n.txBaseSlot) {
			var pending uint16
			if n.txSlots > 0 {
				pending = ringDist(n.txSlot, n.txHead, n.txSlots)
			}
			newSlots := uint16(txBytes / 8)
			switch {
			case txBytes == 0:
				n.txRing = nil
				n.txSlots = 0
				n.txBaseSlot = txBaseSlot
				n.txSlot = 0
				n.txHead = 0
				if pending > 0 {
					n.txResyncs++
					txResynced = true
				}
			case pending > 0 && txBaseSlot == n.txBaseSlot && n.txHead > n.txSlot && int(n.txHead) < int(newSlots):
				newRing := make([]byte, txBytes)
				copy(newRing[int(n.txSlot)*8:int(n.txHead)*8], n.txRing[int(n.txSlot)*8:int(n.txHead)*8])
				n.txRing = newRing
				n.txSlots = newSlots
			default:
				n.txRing = make([]byte, txBytes)
				n.txSlots = newSlots
				n.txBaseSlot = txBaseSlot
				n.txSlot = 0
				n.txHead = 0
				if pending > 0 {
					n.txResyncs++
					txResynced = true
				}
			}
			txSlot = n.txBaseSlot + n.txSlot
		}
	}()

	if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
		if rxDropped > 0 {
			tr.Emit(TraceNIC, TraceEvent{
				Op:       "rx-drop",
				Target:   "nic",
				Value:    uint32(rxDropped),
				HasValue: true,
				Detail:   "ring-resize",
			})
		}
		if txResynced {
			tr.Emit(TraceNIC, TraceEvent{
				Op:       "tx-resync",
				Target:   "nic",
				Value:    uint32(txSlot),
				HasValue: true,
				Detail:   "ring-resize",
			})
		}
	}
}

// Reset clears queued RX frames, DMA rings, ring pointers, and interrupt status to power-on state.
func (n *NICCore) Reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rxQueue = nil
	if len(n.rxRing) != n.cfg.RXRingBytes {
		n.rxRing = make([]byte, n.cfg.RXRingBytes)
	} else {
		clear(n.rxRing)
	}
	if len(n.txRing) != n.cfg.TXRingBytes {
		n.txRing = make([]byte, n.cfg.TXRingBytes)
	} else {
		clear(n.txRing)
	}
	n.txBaseSlot = n.cfg.TXBaseSlot
	n.txSlots = uint16(n.cfg.TXRingBytes / 8)
	n.txSlot = 0
	n.txHead = 0
	n.rxSeq = 0
	n.rxIntSts.Store(0)
}

// AttachSFRs hooks SFR_NIC_CTRL (0xB7) onto cpu for synchronous XDATA <-> NIC ring DMA transfers.
func (n *NICCore) AttachSFRs(cpu *mcs51.CPU) {
	cpu.SetSFRHooks(SFR_NIC_CTRL, func(c *mcs51.CPU, addr byte) byte {
		return 0 // DMA completes synchronously
	}, func(c *mcs51.CPU, addr, words8 byte) {
		c.SetRawSFR(SFR_NIC_CTRL, 0)
		if words8 == 0 {
			return
		}
		xdataAddr := (uint16(c.RawSFR(SFR_NIC_DATA_H)) << 8) | uint16(c.RawSFR(SFR_NIC_DATA_L))
		ringPtr := (uint16(c.RawSFR(SFR_NIC_RING_H)) << 8) | uint16(c.RawSFR(SFR_NIC_RING_L))
		byteCount := int(words8) * 8

		if ringPtr&0x8000 != 0 {
			n.writeTXDMA(int(ringPtr&0x7FFF), c.XDATA[:], xdataAddr, byteCount, c)
			return
		}
		n.readRXDMA(int(ringPtr&0x3FFF), c.XDATA[:], xdataAddr, byteCount, c)
	})
}

// WriteTXDMA copies count bytes from xdata[addr:] into the TX ring at ringOff (an absolute
// shared-SRAM byte offset including txBaseSlot*8 when TXBaseSlot > 0) and advances txHead.
func (n *NICCore) WriteTXDMA(ringOff int, xdata []byte, addr uint16, count int) {
	n.writeTXDMA(ringOff, xdata, addr, count, nil)
}

func (n *NICCore) writeTXDMA(ringOff int, xdata []byte, addr uint16, count int, cpu *mcs51.CPU) {
	var resync bool
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if len(n.txRing) == 0 || n.txSlots == 0 {
			n.txResyncs++
			resync = true
			return
		}
		off := ringOff
		if n.txBaseSlot > 0 {
			baseBytes := int(n.txBaseSlot) * 8
			if off < baseBytes || off >= baseBytes+len(n.txRing) {
				n.txResyncs++
				resync = true
				return
			}
			off -= baseBytes
		}
		var newHead uint16
		newHead, resync = writeTXRingDMA(n.txRing, n.txSlot, n.txHead, off, xdata, addr, count)
		if resync {
			n.txResyncs++
		} else {
			n.txHead = newHead
		}
	}()

	if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
		op := "dma-tx"
		if resync {
			op = "tx-resync"
		}
		tr.EmitCPU(TraceNIC, cpu, TraceEvent{
			Op:       op,
			Target:   "nic",
			Addr:     uint32(addr),
			HasAddr:  true,
			Value:    uint32(count),
			HasValue: true,
			Fields:   map[string]any{"ringOff": ringOff, "resync": resync},
		})
	}
}

// ReadRXDMA copies count bytes circularly from the staged RX ring at ringOff into xdata[addr:].
func (n *NICCore) ReadRXDMA(ringOff int, xdata []byte, addr uint16, count int) {
	n.readRXDMA(ringOff, xdata, addr, count, nil)
}

func (n *NICCore) readRXDMA(ringOff int, xdata []byte, addr uint16, count int, cpu *mcs51.CPU) {
	avail := len(xdata) - int(addr)
	if count <= 0 || avail <= 0 {
		return
	}
	copied := min(count, avail)
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		copyFromRing(xdata[int(addr):int(addr)+copied], n.rxRing, ringOff)
	}()

	if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
		tr.EmitCPU(TraceNIC, cpu, TraceEvent{
			Op:       "dma-rx",
			Target:   "nic",
			Addr:     uint32(addr),
			HasAddr:  true,
			Value:    uint32(copied),
			HasValue: true,
			Fields:   map[string]any{"ringOff": ringOff},
		})
	}
}

// InjectRXFrameWithReason wraps ethFrame in an 8-byte RX ring descriptor and optional 0x8899 v4 CPU
// tag carrying reason, staging or queuing it for DW8051 consumption. It returns false when dropped.
func (n *NICCore) InjectRXFrameWithReason(ethFrame []byte, srcPort, reason byte) bool {
	if len(ethFrame) < 14 {
		if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
			tr.Emit(TraceNIC, TraceEvent{
				Op:       "rx-drop",
				Target:   "nic",
				Value:    uint32(srcPort),
				HasValue: true,
				Detail:   "undersized",
			})
		}
		return false
	}
	minRXLen := n.cfg.MinRXTaggedLen
	if n.cfg.MinRXTaggedLenFunc != nil {
		minRXLen = n.cfg.MinRXTaggedLenFunc()
	}
	insertTag := true
	if n.cfg.InsertCPUTagFunc != nil {
		insertTag = n.cfg.InsertCPUTagFunc(reason)
	}

	var (
		accepted   bool
		qlen       int
		taggedLen  int
		dropDetail string
	)
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()

		ctrl := isControlFrame(ethFrame)
		limit := MaxNICRXQueueDepth - NICRXControlHeadroom
		if ctrl {
			limit = MaxNICRXQueueDepth
		}
		if len(n.rxQueue) >= limit {
			qlen = len(n.rxQueue)
			dropDetail = "queue-full"
			return
		}

		if insertTag {
			taggedLen = max(len(ethFrame)+8, minRXLen)
		} else {
			taggedLen = max(len(ethFrame), max(minRXLen-8, 60))
		}
		if 8+taggedLen > len(n.rxRing) {
			qlen = len(n.rxQueue)
			dropDetail = "ring-too-small"
			return
		}

		n.rxSeq++

		pkt := make([]byte, 8+taggedLen)
		pkt[0] = n.rxSeq
		if n.cfg.PopulateRXDescFlags {
			f1, f2, _, _ := ClassifyRXFrame(ethFrame, insertTag, false)
			pkt[1] = f1
			pkt[2] = f2
		}
		pkt[3] = srcPort & 0x0F
		if n.cfg.DescLenBigEndian {
			binary.BigEndian.PutUint16(pkt[n.cfg.DescLenOffset:], uint16(taggedLen))
		} else {
			binary.LittleEndian.PutUint16(pkt[n.cfg.DescLenOffset:], uint16(taggedLen))
		}
		if insertTag {
			writeCPUTaggedFrame(pkt[8:], ethFrame, reason, 0, uint16(srcPort))
		} else {
			copy(pkt[8:], ethFrame)
		}

		if ctrl && len(n.rxQueue) > 1 {
			// Deliver link-local control frames ahead of queued data floods without disturbing rxQueue[0] in rxRing.
			pos := 1
			for pos < len(n.rxQueue) && isControlFrame(n.rxQueue[pos][8:]) {
				pos++
			}
			n.rxQueue = slices.Insert(n.rxQueue, pos, pkt)
		} else {
			n.rxQueue = append(n.rxQueue, pkt)
			if len(n.rxQueue) == 1 {
				n.stageNextRXLocked()
			}
		}
		n.rxIntSts.Or(n.cfg.RXIntBit)
		qlen = len(n.rxQueue)
		accepted = true
	}()

	if !accepted {
		if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
			tr.Emit(TraceNIC, TraceEvent{
				Op:       "rx-drop",
				Target:   "nic",
				Value:    uint32(srcPort),
				HasValue: true,
				Detail:   dropDetail,
				Fields:   map[string]any{"queueLen": qlen},
			})
		}
		return false
	}

	if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
		tr.Emit(TraceNIC, TraceEvent{
			Op:       "rx-inject",
			Target:   "nic",
			Value:    uint32(taggedLen),
			HasValue: true,
			Fields:   map[string]any{"srcPort": srcPort, "queueLen": qlen},
		})
	}
	return true
}

// ConsumeRX retires the staged RX packet, stages the next queued packet if any, and updates RXIS.
func (n *NICCore) ConsumeRX() {
	var (
		consumed  bool
		remaining int
	)
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		consumed = len(n.rxQueue) > 0
		if consumed {
			n.rxQueue = n.rxQueue[1:]
			n.stageNextRXLocked()
		}
		if len(n.rxQueue) > 0 {
			n.rxIntSts.Or(n.cfg.RXIntBit)
		} else {
			n.rxIntSts.And(^n.cfg.RXIntBit)
		}
		remaining = len(n.rxQueue)
	}()

	if consumed {
		if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
			tr.Emit(TraceNIC, TraceEvent{
				Op:       "rx-consume",
				Target:   "nic",
				Value:    uint32(remaining),
				HasValue: true,
			})
		}
	}
}

// DrainTX extracts every complete packet from txSlot up to txHead, resyncing on bad descriptors.
func (n *NICCore) DrainTX() []NICTXFrame {
	var (
		out      []NICTXFrame
		resynced bool
		slot     uint16
	)
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		for n.txSlot != n.txHead {
			f, ok := n.extractTXFrameLocked()
			if !ok {
				n.txSlot = n.txHead
				n.txResyncs++
				resynced = true
				break
			}
			out = append(out, f)
		}
		slot = n.txSlot
	}()

	if len(out) > 0 || resynced {
		if tr := n.tracer.Load(); tr.Enabled(TraceNIC) {
			if resynced {
				tr.Emit(TraceNIC, TraceEvent{
					Op:       "tx-resync",
					Target:   "nic",
					Value:    uint32(slot),
					HasValue: true,
					Detail:   "bad-desc",
				})
			}
			if len(out) > 0 {
				tr.Emit(TraceNIC, TraceEvent{
					Op:       "tx-drain",
					Target:   "nic",
					Value:    uint32(len(out)),
					HasValue: true,
				})
			}
		}
	}
	return out
}

// RXAvailableBytes returns the byte length of the currently staged RX packet, or 0 if empty.
func (n *NICCore) RXAvailableBytes() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.rxQueue) == 0 {
		return 0
	}
	return len(n.rxQueue[0])
}

// RXQueueLen returns the number of packets waiting in the CPU RX queue.
func (n *NICCore) RXQueueLen() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.rxQueue)
}

// TXSlots returns the total number of 8-byte TX ring slots.
func (n *NICCore) TXSlots() uint16 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.txSlots
}

// TXAvailableSlots returns the number of free 8-byte TX ring slots.
func (n *NICCore) TXAvailableSlots() uint16 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.txSlots - ringDist(n.txSlot, n.txHead, n.txSlots)
}

// TXSlot returns the current consumer TX ring slot index (including TXBaseSlot, in 8-byte units).
func (n *NICCore) TXSlot() uint16 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.txBaseSlot + n.txSlot
}

// TXResyncs returns the count of TX ring resyncs triggered by invalid descriptors or writes behind txSlot.
func (n *NICCore) TXResyncs() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.txResyncs
}

// IntStatus returns the current raw interrupt status flags.
func (n *NICCore) IntStatus() uint32 {
	return n.rxIntSts.Load()
}

// ClearIntStatus clears interrupt status bits indicated by mask (write-1-to-clear).
func (n *NICCore) ClearIntStatus(mask uint32) {
	n.rxIntSts.And(^mask)
}

// PumpIRQ drives External Interrupt 1 (int1_n / TCON.3 IE1) from rxIEEnabled && RXIS,
// independent of IE.EX1, emitting TraceIRQ events on IE1 transitions when enabled.
func (n *NICCore) PumpIRQ(cpu *mcs51.CPU, rxIEEnabled bool) {
	if cpu == nil {
		return
	}
	pending := rxIEEnabled && (n.rxIntSts.Load()&n.cfg.RXIntBit) != 0
	if pending != cpu.INT1Low() {
		n.pumpIRQChange(cpu, pending)
	}
}

func (n *NICCore) pumpIRQChange(cpu *mcs51.CPU, pending bool) {
	tr := n.tracer.Load()
	if !tr.Enabled(TraceIRQ) {
		cpu.SetINT1Pin(!pending)
		return
	}
	before := cpu.EffectiveTCON()
	cpu.SetINT1Pin(!pending)
	after := cpu.EffectiveTCON()
	traceTCONIRQDelta(cpu, before, after, 1<<3, 0x04, tr, "nic-rx", "EX1/IE1")
}

func (n *NICCore) stageNextRXLocked() {
	clear(n.rxRing)
	for len(n.rxQueue) > 0 && len(n.rxQueue[0]) > len(n.rxRing) {
		n.rxQueue = n.rxQueue[1:]
	}
	if len(n.rxQueue) == 0 {
		n.rxIntSts.And(^n.cfg.RXIntBit)
		return
	}
	copy(n.rxRing, n.rxQueue[0])
}

func ringDist(from, to, slots uint16) uint16 {
	if to >= from {
		return to - from
	}
	return slots - from + to
}

func (n *NICCore) extractTXFrameLocked() (NICTXFrame, bool) {
	if len(n.txRing) < 8 || n.txSlots == 0 {
		return NICTXFrame{}, false
	}
	ringLen := len(n.txRing)
	start := int(n.txSlot) * 8
	offloadFlags := n.txRing[(start+1)%ringLen]
	b0 := n.txRing[(start+n.cfg.DescLenOffset)%ringLen]
	b1 := n.txRing[(start+n.cfg.DescLenOffset+1)%ringLen]
	var frameLen int
	if n.cfg.DescLenBigEndian {
		frameLen = (int(b0) << 8) | int(b1)
	} else {
		frameLen = int(b0) | (int(b1) << 8)
	}

	slots := uint16((frameLen + 8 + 7) / 8)
	if frameLen < 14 || frameLen > ringLen-8 || slots > ringDist(n.txSlot, n.txHead, n.txSlots) {
		return NICTXFrame{}, false
	}
	n.txSlot = (n.txSlot + slots) % n.txSlots
	raw := make([]byte, frameLen)
	copyFromRing(raw, n.txRing, start+8)

	parseTag := true
	if n.cfg.ParseCPUTagFunc != nil {
		parseTag = n.cfg.ParseCPUTagFunc()
	}
	eth, tag, hasTag := raw, CPUTag{}, false
	if parseTag {
		eth, tag, hasTag = parseCPUTag(raw)
	}
	if offloadFlags&TXOffloadIPv4 != 0 {
		computeIPv4Checksum(eth)
	}
	if offloadFlags&TXOffloadL4 != 0 {
		computeL4Checksum(eth)
	}
	return NICTXFrame{Eth: eth, Tag: tag, HasTag: hasTag}, true
}

func copyFromRing(dst, ring []byte, ringOff int) {
	ringLen := len(ring)
	off := ((ringOff % ringLen) + ringLen) % ringLen
	for len(dst) > 0 {
		n := copy(dst, ring[off:])
		dst = dst[n:]
		off = 0
	}
}

func copyToRing(ring, src []byte, ringOff int) {
	ringLen := len(ring)
	off := ((ringOff % ringLen) + ringLen) % ringLen
	for len(src) > 0 {
		n := copy(ring[off:], src)
		src = src[n:]
		off = 0
	}
}

// writeTXRingDMA copies count bytes from xdata[addr:] into an 8-byte-slot circular TX ring
// at ringOff and returns the updated producer slot head. If the write starts more than half a
// ring ahead of txSlot beyond pending slots, it returns resync=true instead of advancing txHead.
func writeTXRingDMA(ring []byte, txSlot, txHead uint16, ringOff int, xdata []byte, addr uint16, count int) (newHead uint16, resync bool) {
	ringLen := len(ring)
	slots := uint16(ringLen / 8)
	if count <= 0 || slots == 0 {
		return txHead, false
	}
	off := ((ringOff % ringLen) + ringLen) % ringLen
	if int(addr)+count <= len(xdata) {
		copyToRing(ring, xdata[int(addr):int(addr)+count], off)
	} else {
		tail := len(xdata) - int(addr)
		copyToRing(ring, xdata[int(addr):], off)
		copyToRing(ring, xdata[:min(count-tail, len(xdata))], off+tail)
	}
	pending := ringDist(txSlot, txHead, slots)
	startSlot := uint16(off / 8)
	if start := ringDist(txSlot, startSlot, slots); start > pending && start > slots/2 {
		return txHead, true
	}
	end := uint16(((off + count + 7) / 8) % int(slots))
	if ringDist(txSlot, end, slots) > pending {
		return end, false
	}
	return txHead, false
}

// WriteStateHash writes the deterministic serialized NICCore state to h.
func (n *NICCore) WriteStateHash(h hash.Hash) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(len(n.rxQueue)))
	_, _ = h.Write(buf[:])
	for _, pkt := range n.rxQueue {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(pkt)))
		_, _ = h.Write(buf[:])
		_, _ = h.Write(pkt)
	}
	binary.LittleEndian.PutUint64(buf[:], uint64(len(n.rxRing)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(n.rxRing)
	binary.LittleEndian.PutUint64(buf[:], uint64(len(n.txRing)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(n.txRing)

	binary.LittleEndian.PutUint16(buf[0:2], n.txBaseSlot)
	binary.LittleEndian.PutUint16(buf[2:4], n.txSlot)
	binary.LittleEndian.PutUint16(buf[4:6], n.txHead)
	binary.LittleEndian.PutUint16(buf[6:8], n.txSlots)
	_, _ = h.Write(buf[:])
	buf[0] = n.rxSeq
	_, _ = h.Write(buf[:1])
	binary.LittleEndian.PutUint32(buf[:4], n.rxIntSts.Load())
	_, _ = h.Write(buf[:4])
	binary.LittleEndian.PutUint64(buf[:], n.txResyncs)
	_, _ = h.Write(buf[:])
}
