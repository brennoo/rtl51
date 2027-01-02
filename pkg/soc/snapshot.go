package soc

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"slices"
)

// CodeBankerSnapshot is an opaque, immutable capture of CodeBanker state.
type CodeBankerSnapshot struct {
	commonCode    [0x4000]byte
	flashAddrMask int
}

// Snapshot captures CommonCode and the cached flash address mask.
func (b *CodeBanker) Snapshot() *CodeBankerSnapshot {
	return &CodeBankerSnapshot{
		commonCode:    b.CommonCode,
		flashAddrMask: b.flashAddrMask,
	}
}

// Restore copies s into b.CommonCode in place so CPU code-window pointers remain valid.
func (b *CodeBanker) Restore(s *CodeBankerSnapshot) error {
	if s == nil {
		return errors.New("soc: cannot restore nil CodeBankerSnapshot")
	}
	if s.flashAddrMask != b.flashAddrMask {
		return fmt.Errorf("soc: CodeBankerSnapshot flashAddrMask 0x%X != 0x%X", s.flashAddrMask, b.flashAddrMask)
	}
	b.CommonCode = s.commonCode
	clear(b.commonPageStatus[:])
	return nil
}

// FlashSnapshot is an opaque, immutable capture of FlashController state.
type FlashSnapshot struct {
	id              uint64
	data            []byte
	uid             [8]byte
	secReg          [3][256]byte
	secRegZeroAlias bool
	hasJEDECID      bool
	jedecID         [3]byte
	sfdp            [256]byte
	statusReg       byte
	statusReg2      byte
	statusReg3      byte
	nvStatusReg1    byte
	nvStatusReg2    byte
	nvStatusReg3    byte
	volSRWriteEn    bool
	busyUntil       uint64
}

// Snapshot captures all FlashController media and volatile status state, resets dirty-page
// tracking, and binds fc to the new snapshot ID so subsequent Restores of it are O(dirty pages).
func (fc *FlashController) Snapshot() *FlashSnapshot {
	id := nextFlashSnapID.Add(1)
	s := &FlashSnapshot{
		id:              id,
		data:            bytes.Clone(fc.Data),
		uid:             fc.UID,
		secReg:          fc.SecReg,
		secRegZeroAlias: fc.SecRegZeroAlias,
		sfdp:            fc.SFDP,
		statusReg:       fc.StatusReg,
		statusReg2:      fc.StatusReg2,
		statusReg3:      fc.StatusReg3,
		nvStatusReg1:    fc.nvStatusReg1,
		nvStatusReg2:    fc.nvStatusReg2,
		nvStatusReg3:    fc.nvStatusReg3,
		volSRWriteEn:    fc.volSRWriteEn,
		busyUntil:       fc.busyUntil,
	}
	if fc.JEDECID != nil {
		s.hasJEDECID = true
		s.jedecID = *fc.JEDECID
	}
	clear(fc.dirtyPages)
	fc.dirtyAny = false
	fc.baseSnapID = id
	return s
}

// Restore restores s into fc.Data in place so CPU banked code windows remain valid.
// When fc's current base matches s.id, only dirty 4 KB pages are copied; otherwise a
// full in-place copy is performed and fc is rebound to s.id.
func (fc *FlashController) Restore(s *FlashSnapshot) error {
	if s == nil {
		return errors.New("soc: cannot restore nil FlashSnapshot")
	}
	if len(fc.Data) != len(s.data) {
		return fmt.Errorf("soc: FlashSnapshot length %d != %d", len(s.data), len(fc.Data))
	}
	if fc.baseSnapID == s.id {
		if fc.dirtyAny {
			for w, mask := range fc.dirtyPages {
				if mask == 0 {
					continue
				}
				fc.dirtyPages[w] = 0
				for mask != 0 {
					b := bits.TrailingZeros64(mask)
					page := (w << 6) + b
					start := page << 12
					if start < len(fc.Data) {
						end := min(start+0x1000, len(fc.Data))
						copy(fc.Data[start:end], s.data[start:end])
						if page < len(fc.pageStatus) {
							fc.pageStatus[page] = 0
						}
					}
					mask &= mask - 1
				}
			}
			fc.dirtyAny = false
		}
	} else {
		copy(fc.Data, s.data)
		clear(fc.pageStatus)
		clear(fc.dirtyPages)
		fc.dirtyAny = false
		fc.baseSnapID = s.id
	}
	fc.UID = s.uid
	fc.SecReg = s.secReg
	fc.SecRegZeroAlias = s.secRegZeroAlias
	if s.hasJEDECID {
		if fc.JEDECID != nil {
			*fc.JEDECID = s.jedecID
		} else {
			fc.JEDECID = new(s.jedecID)
		}
	} else {
		fc.JEDECID = nil
	}
	fc.SFDP = s.sfdp
	fc.StatusReg = s.statusReg
	fc.StatusReg2 = s.statusReg2
	fc.StatusReg3 = s.statusReg3
	fc.nvStatusReg1 = s.nvStatusReg1
	fc.nvStatusReg2 = s.nvStatusReg2
	fc.nvStatusReg3 = s.nvStatusReg3
	fc.volSRWriteEn = s.volSRWriteEn
	fc.busyUntil = s.busyUntil
	return nil
}

// UARTSnapshot is an opaque, immutable capture of UARTConsole receive state.
type UARTSnapshot struct {
	rxBuf        []byte
	rxReadyCycle uint64
	rxActive     bool
}

// Snapshot captures buffered RX bytes, cooldown deadline, and active flag.
func (u *UARTConsole) Snapshot() *UARTSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	return &UARTSnapshot{
		rxBuf:        bytes.Clone(u.rxBuf),
		rxReadyCycle: u.rxReadyCycle,
		rxActive:     u.rxActive.Load(),
	}
}

// Restore restores UARTConsole receive state without altering Out.
func (u *UARTConsole) Restore(s *UARTSnapshot) error {
	if s == nil {
		return errors.New("soc: cannot restore nil UARTSnapshot")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rxBuf = append(u.rxBuf[:0], s.rxBuf...)
	u.rxReadyCycle = s.rxReadyCycle
	u.rxActive.Store(s.rxActive || len(s.rxBuf) > 0)
	return nil
}

// PortMuxSnapshot is an opaque, immutable capture of PortMux state.
type PortMuxSnapshot struct {
	numPorts      uint8
	cpuPort       uint8
	attached      []bool
	attRXDrops    []uint64
	ingress       []queuedIngress
	ingressCounts []int
	ingressDrops  []uint64
	egressDrops   []uint64
	cpuMAC        uint64
}

// Snapshot captures attachment flags/drop counters, queued ingress frames, drop counters, and cpuMAC.
func (m *PortMux) Snapshot() *PortMuxSnapshot {
	attached := make([]bool, len(m.attachments))
	attRXDrops := make([]uint64, len(m.attachments))
	for i, att := range m.attachments {
		if att != nil {
			attached[i] = true
			attRXDrops[i] = att.RXDrops.Load()
		}
	}
	ingress := make([]queuedIngress, len(m.ingress))
	for i, item := range m.ingress {
		ingress[i] = queuedIngress{
			port:  item.port,
			frame: bytes.Clone(item.frame),
		}
	}
	return &PortMuxSnapshot{
		numPorts:      m.numPorts,
		cpuPort:       m.cpuPort,
		attached:      attached,
		attRXDrops:    attRXDrops,
		ingress:       ingress,
		ingressCounts: slices.Clone(m.ingressCounts),
		ingressDrops:  slices.Clone(m.ingressDrops),
		egressDrops:   slices.Clone(m.egressDrops),
		cpuMAC:        m.cpuMAC.Load(),
	}
}

// Restore restores PortMux attachments, ingress queue, drop counters, and cpuMAC while
// leaving egressSink, pcap, and pcapClock untouched.
func (m *PortMux) Restore(s *PortMuxSnapshot) error {
	if s == nil {
		return errors.New("soc: cannot restore nil PortMuxSnapshot")
	}
	if s.numPorts != m.numPorts || s.cpuPort != m.cpuPort {
		return fmt.Errorf("soc: PortMuxSnapshot geometry (%d,%d) != (%d,%d)", s.numPorts, s.cpuPort, m.numPorts, m.cpuPort)
	}
	for p := range m.attachments {
		if !s.attached[p] {
			m.attachments[p] = nil
			continue
		}
		att := m.attachments[p]
		if att == nil {
			att = &Attachment{Port: uint8(p), RX: make(chan []byte, MaxPortQueueDepth)}
			m.attachments[p] = att
		} else {
		drain:
			for {
				select {
				case <-att.RX:
				default:
					break drain
				}
			}
		}
		att.RXDrops.Store(s.attRXDrops[p])
	}
	clear(m.ingress)
	m.ingress = m.ingress[:0]
	for _, item := range s.ingress {
		m.ingress = append(m.ingress, queuedIngress{
			port:  item.port,
			frame: bytes.Clone(item.frame),
		})
	}
	copy(m.ingressCounts, s.ingressCounts)
	copy(m.ingressDrops, s.ingressDrops)
	copy(m.egressDrops, s.egressDrops)
	m.cpuMAC.Store(s.cpuMAC)
	return nil
}

// NICSnapshot is an opaque, immutable capture of NICCore DMA ring and queue state.
type NICSnapshot struct {
	rxQueue    [][]byte
	rxRing     []byte
	txRing     []byte
	txBaseSlot uint16
	txSlot     uint16
	txHead     uint16
	txSlots    uint16
	rxSeq      byte
	rxIntSts   uint32
	txResyncs  uint64
}

// Snapshot captures NICCore rings (preserving nil/0-length txRing), queues, and pointers.
func (n *NICCore) Snapshot() *NICSnapshot {
	n.mu.Lock()
	defer n.mu.Unlock()
	var rxQueue [][]byte
	if len(n.rxQueue) > 0 {
		rxQueue = make([][]byte, len(n.rxQueue))
		for i, pkt := range n.rxQueue {
			rxQueue[i] = bytes.Clone(pkt)
		}
	}
	return &NICSnapshot{
		rxQueue:    rxQueue,
		rxRing:     bytes.Clone(n.rxRing),
		txRing:     bytes.Clone(n.txRing),
		txBaseSlot: n.txBaseSlot,
		txSlot:     n.txSlot,
		txHead:     n.txHead,
		txSlots:    n.txSlots,
		rxSeq:      n.rxSeq,
		rxIntSts:   n.rxIntSts.Load(),
		txResyncs:  n.txResyncs,
	}
}

// Restore restores NICCore rings, queues, and pointers while leaving cfg and tracer untouched.
func (n *NICCore) Restore(s *NICSnapshot) error {
	if s == nil {
		return errors.New("soc: cannot restore nil NICSnapshot")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	clear(n.rxQueue)
	n.rxQueue = n.rxQueue[:0]
	for _, pkt := range s.rxQueue {
		n.rxQueue = append(n.rxQueue, bytes.Clone(pkt))
	}
	if len(n.rxRing) == len(s.rxRing) {
		copy(n.rxRing, s.rxRing)
	} else {
		n.rxRing = bytes.Clone(s.rxRing)
	}
	switch {
	case len(s.txRing) == 0:
		n.txRing = nil
	case len(n.txRing) == len(s.txRing):
		copy(n.txRing, s.txRing)
	default:
		n.txRing = bytes.Clone(s.txRing)
	}
	n.txBaseSlot = s.txBaseSlot
	n.txSlot = s.txSlot
	n.txHead = s.txHead
	n.txSlots = s.txSlots
	n.rxSeq = s.rxSeq
	n.rxIntSts.Store(s.rxIntSts)
	n.txResyncs = s.txResyncs
	return nil
}
