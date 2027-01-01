package soc

import (
	"bytes"
	"encoding/binary"
	"hash"
	"sync/atomic"
)

type queuedIngress struct {
	port  uint8
	frame []byte
}

// PortMux manages switch port attachments, bounded arrival-ordered ingress queues, drop counters,
// CPU source MAC observation, optional synchronous egress delivery, and pcapng capture recording.
// Callers serialize mutating calls with their SoC state lock, while CPUMAC may be read concurrently.
type PortMux struct {
	numPorts      uint8
	cpuPort       uint8
	attachments   []*Attachment
	ingress       []queuedIngress
	ingressCounts []int // per-port count to enforce MaxPortQueueDepth and serve IngressQueueLen
	ingressDrops  []uint64
	egressDrops   []uint64
	egressSink    func(port uint8, frame []byte)
	pcap          *PcapSink
	pcapClock     func() uint64
	cpuMAC        atomic.Uint64 // 1<<48 | MAC of the last CPU-sent ARP/IPv4 frame; 0 until then
}

// NewPortMux creates a PortMux for numPorts chip ports with cpuPort designated as the CPU port.
func NewPortMux(numPorts, cpuPort uint8) *PortMux {
	n := int(numPorts)
	return &PortMux{
		numPorts:      numPorts,
		cpuPort:       cpuPort,
		attachments:   make([]*Attachment, n),
		ingressCounts: make([]int, n),
		ingressDrops:  make([]uint64, n),
		egressDrops:   make([]uint64, n),
	}
}

// NumChipPorts returns the total number of chip ports configured on this mux.
func (m *PortMux) NumChipPorts() uint8 { return m.numPorts }

// CPUPort returns the chip port index assigned to the CPU NIC.
func (m *PortMux) CPUPort() uint8 { return m.cpuPort }

// Attach registers an external endpoint on chip port p.
func (m *PortMux) Attach(port uint8) *Attachment {
	att := &Attachment{Port: port, RX: make(chan []byte, MaxPortQueueDepth)}
	if int(port) < len(m.attachments) {
		m.attachments[port] = att
	}
	return att
}

// Detach removes any external endpoint attached to port.
func (m *PortMux) Detach(port uint8) {
	if int(port) < len(m.attachments) {
		m.attachments[port] = nil
	}
}

// Attachment returns the active attachment on port, or nil if detached or out of range.
func (m *PortMux) Attachment(port uint8) *Attachment {
	if int(port) >= len(m.attachments) {
		return nil
	}
	return m.attachments[port]
}

// SetPcap attaches or detaches a pcapng capture sink.
func (m *PortMux) SetPcap(p *PcapSink) { m.pcap = p }

// SetPcapClock registers a callback returning the current emulated-time timestamp in microseconds.
// Callers must ensure the callback is safe to invoke under the same synchronization as mutating PortMux calls.
func (m *PortMux) SetPcapClock(fn func() uint64) { m.pcapClock = fn }

// SetEgressSink registers an optional synchronous egress handler invoked for frames leaving
// attached front ports. When non-nil, it bypasses Attachment.RX channels completely (while still
// recording pcap outbound frames), preventing channel-full egress drops and unread in-flight
// channel state. The callback is invoked synchronously under the caller's serialization lock
// (matching SetPcapClock) and must not re-enter locking Machine or PortMux methods.
func (m *PortMux) SetEgressSink(fn func(port uint8, frame []byte)) { m.egressSink = fn }

// DeliverIngress records an inbound frame to the configured pcapng sink (if any) and passes it to fn.
// Out-of-range ports are ignored (matching EnqueueIngress).
func (m *PortMux) DeliverIngress(port uint8, frame []byte, fn func(port uint8, frame []byte)) {
	if port >= m.numPorts {
		return
	}
	if m.pcap != nil {
		m.pcap.Record(port, PcapInbound, m.pcapMicros(), frame)
	}
	if fn != nil {
		fn(port, frame)
	}
}

func (m *PortMux) pcapMicros() uint64 {
	if m.pcapClock == nil {
		return 0
	}
	return m.pcapClock()
}

// IngressDrops returns the number of ingress frames dropped on port due to a full queue.
func (m *PortMux) IngressDrops(port uint8) uint64 {
	if int(port) >= len(m.ingressDrops) {
		return 0
	}
	return m.ingressDrops[port]
}

// EgressDrops returns the number of egress frames dropped on port due to a full attachment RX channel.
func (m *PortMux) EgressDrops(port uint8) uint64 {
	if int(port) >= len(m.egressDrops) {
		return 0
	}
	return m.egressDrops[port]
}

// IngressQueueLen returns the number of frames queued on port waiting to be drained.
func (m *PortMux) IngressQueueLen(port uint8) int {
	if int(port) >= len(m.ingressCounts) {
		return 0
	}
	return m.ingressCounts[port]
}

// IngressPending reports whether any port has frames queued for drain.
func (m *PortMux) IngressPending() bool {
	return len(m.ingress) > 0
}

// Reset discards queued ingress frames while preserving port attachments, drop counters, and pcap sink.
func (m *PortMux) Reset() {
	clear(m.ingress)
	m.ingress = m.ingress[:0]
	clear(m.ingressCounts)
}

// EnqueueIngress queues frame on port unless out of range or the bounded per-port queue is full.
func (m *PortMux) EnqueueIngress(port uint8, frame []byte) (accepted, dropped bool) {
	if int(port) >= len(m.ingressCounts) {
		return false, false
	}
	if m.ingressCounts[port] >= MaxPortQueueDepth {
		m.ingressDrops[port]++
		return false, true
	}
	m.ingress = append(m.ingress, queuedIngress{port: port, frame: bytes.Clone(frame)})
	m.ingressCounts[port]++
	return true, false
}

// DrainIngress records inbound pcap frames and passes each queued frame to fn in arrival (FIFO) order.
func (m *PortMux) DrainIngress(fn func(port uint8, frame []byte)) {
	for i := range m.ingress {
		item := m.ingress[i]
		m.ingress[i] = queuedIngress{}
		m.ingressCounts[item.port]--
		m.DeliverIngress(item.port, item.frame, fn)
	}
	m.ingress = m.ingress[:0]
}

func isARPOrIPv4(eth []byte) bool {
	etype, _, _, _, ok := ParseEthernet(eth)
	return ok && (etype == 0x0806 || etype == 0x0800)
}

// ObserveCPUTX records CPU TX frames to pcap (with any 0x8899 tag restored) and learns the CPU MAC
// from ARP or IPv4 frames.
func (m *PortMux) ObserveCPUTX(eth []byte, tag CPUTag, hasTag bool) (mac [6]byte, learned bool) {
	if isARPOrIPv4(eth) {
		var v uint64
		for _, b := range eth[6:12] {
			v = v<<8 | uint64(b)
		}
		m.cpuMAC.Store(1<<48 | v) // valid bit, so an all-zero MAC still reads as known
		mac = [6]byte(eth[6:12])
		learned = true
	}
	if m.pcap != nil {
		ts := m.pcapMicros()
		if hasTag {
			pw := tag.PortMask
			if tag.Allow {
				pw |= 0x8000
			}
			m.pcap.Record(m.cpuPort, PcapInbound, ts, FormatCPUTaggedFrame(eth, tag.Flags, pw))
		} else {
			m.pcap.Record(m.cpuPort, PcapInbound, ts, eth)
		}
	}
	return mac, learned
}

// RecordCPURXWithReason logs a switch-to-CPU frame to pcap, wrapping it in a synthesized 0x8899 v4
// source port and trap reason tag only when tagged is true.
func (m *PortMux) RecordCPURXWithReason(frame []byte, srcPort, reason uint8, tagged bool) {
	if m.pcap != nil {
		out := frame
		if tagged {
			out = FormatCPUTaggedFrameWithReason(frame, reason, 0, uint16(srcPort))
		}
		m.pcap.Record(m.cpuPort, PcapOutbound, m.pcapMicros(), out)
	}
}

// DeliverPort delivers frame to the attachment on port. When a synchronous egress sink is configured,
// it records outbound pcap and invokes the sink without touching Attachment.RX or drop counters.
// Otherwise it sends to Attachment.RX without blocking, updating drop counters if full.
func (m *PortMux) DeliverPort(port uint8, frame []byte) (sent, dropped bool) {
	att := m.Attachment(port)
	if att == nil {
		return false, false
	}
	if m.egressSink != nil {
		if m.pcap != nil {
			m.pcap.Record(port, PcapOutbound, m.pcapMicros(), frame)
		}
		m.egressSink(port, frame)
		return true, false
	}
	select {
	case att.RX <- frame:
		if m.pcap != nil {
			m.pcap.Record(port, PcapOutbound, m.pcapMicros(), frame)
		}
		return true, false
	default:
		att.RXDrops.Add(1)
		m.egressDrops[port]++
		return false, true
	}
}

// WriteStateHash writes the deterministic serialized PortMux state to h.
func (m *PortMux) WriteStateHash(h hash.Hash) {
	var buf [8]byte
	buf[0] = m.numPorts
	buf[1] = m.cpuPort
	_, _ = h.Write(buf[:2])

	binary.LittleEndian.PutUint64(buf[:], uint64(len(m.attachments)))
	_, _ = h.Write(buf[:])
	for _, att := range m.attachments {
		if att != nil {
			buf[0] = 1
		} else {
			buf[0] = 0
		}
		_, _ = h.Write(buf[:1])
	}

	binary.LittleEndian.PutUint64(buf[:], uint64(len(m.ingress)))
	_, _ = h.Write(buf[:])
	for _, item := range m.ingress {
		buf[0] = item.port
		_, _ = h.Write(buf[:1])
		binary.LittleEndian.PutUint64(buf[:], uint64(len(item.frame)))
		_, _ = h.Write(buf[:])
		_, _ = h.Write(item.frame)
	}

	binary.LittleEndian.PutUint64(buf[:], uint64(len(m.ingressDrops)))
	_, _ = h.Write(buf[:])
	for _, v := range m.ingressDrops {
		binary.LittleEndian.PutUint64(buf[:], v)
		_, _ = h.Write(buf[:])
	}

	binary.LittleEndian.PutUint64(buf[:], uint64(len(m.egressDrops)))
	_, _ = h.Write(buf[:])
	for _, v := range m.egressDrops {
		binary.LittleEndian.PutUint64(buf[:], v)
		_, _ = h.Write(buf[:])
	}

	binary.LittleEndian.PutUint64(buf[:], m.cpuMAC.Load())
	_, _ = h.Write(buf[:])
}

// CPUMAC returns the source MAC of the most recent ARP or IPv4 frame observed from the CPU.
func (m *PortMux) CPUMAC() ([6]byte, bool) {
	v := m.cpuMAC.Load()
	if v == 0 {
		return [6]byte{}, false
	}
	var mac [6]byte
	for i := range mac {
		mac[i] = byte(v >> (8 * (5 - i)))
	}
	return mac, true
}
