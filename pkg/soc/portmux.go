package soc

import (
	"bytes"
	"sync/atomic"
)

// PortMux manages switch port attachments, bounded ingress queues, drop counters,
// CPU source MAC observation, and pcapng capture recording. Callers serialize mutating
// calls with their SoC state lock, while CPUMAC may be read concurrently.
type PortMux struct {
	numPorts     uint8
	cpuPort      uint8
	attachments  []*Attachment
	ingress      [][][]byte
	ingressDrops []uint64
	egressDrops  []uint64
	pcap         *PcapSink
	pcapClock    func() uint64
	cpuMAC       atomic.Uint64 // 1<<48 | MAC of the last CPU-sent ARP/IPv4 frame; 0 until then
}

// NewPortMux creates a PortMux for numPorts chip ports with cpuPort designated as the CPU port.
func NewPortMux(numPorts, cpuPort uint8) *PortMux {
	n := int(numPorts)
	return &PortMux{
		numPorts:     numPorts,
		cpuPort:      cpuPort,
		attachments:  make([]*Attachment, n),
		ingress:      make([][][]byte, n),
		ingressDrops: make([]uint64, n),
		egressDrops:  make([]uint64, n),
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

// Pcap returns the active pcapng capture sink, if any.
func (m *PortMux) Pcap() *PcapSink { return m.pcap }

// SetPcapClock registers a callback returning the current emulated-time timestamp in microseconds.
// Callers must ensure the callback is safe to invoke under the same synchronization as mutating PortMux calls.
func (m *PortMux) SetPcapClock(fn func() uint64) { m.pcapClock = fn }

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
	if int(port) >= len(m.ingress) {
		return 0
	}
	return len(m.ingress[port])
}

// IngressPending reports whether any port has frames queued for drain.
func (m *PortMux) IngressPending() bool {
	for p := range m.ingress {
		if len(m.ingress[p]) > 0 {
			return true
		}
	}
	return false
}

// Reset discards queued ingress frames while preserving port attachments, drop counters, and pcap sink.
func (m *PortMux) Reset() {
	for p := range m.ingress {
		m.ingress[p] = m.ingress[p][:0]
	}
}

// EnqueueIngress queues frame on port unless out of range or the bounded queue is full.
func (m *PortMux) EnqueueIngress(port uint8, frame []byte) (accepted, dropped bool) {
	if int(port) >= len(m.ingress) {
		return false, false
	}
	if len(m.ingress[port]) >= MaxPortQueueDepth {
		m.ingressDrops[port]++
		return false, true
	}
	m.ingress[port] = append(m.ingress[port], bytes.Clone(frame))
	return true, false
}

// DrainIngress records inbound pcap frames and passes each queued frame to fn in port order.
func (m *PortMux) DrainIngress(fn func(port uint8, frame []byte)) {
	for p := range m.ingress {
		for _, f := range m.ingress[p] {
			if m.pcap != nil {
				m.pcap.Record(uint8(p), PcapInbound, m.pcapMicros(), f)
			}
			if fn != nil {
				fn(uint8(p), f)
			}
		}
		m.ingress[p] = m.ingress[p][:0]
	}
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

// RecordCPURX logs a switch-to-CPU frame to pcap with its synthesized 0x8899 source port tag.
func (m *PortMux) RecordCPURX(frame []byte, srcPort uint8) {
	m.RecordCPURXWithReason(frame, srcPort, 0, true)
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

// DeliverPort sends frame to the attachment on port without blocking, updating drop counters if full.
func (m *PortMux) DeliverPort(port uint8, frame []byte) (sent, dropped bool) {
	att := m.Attachment(port)
	if att == nil {
		return false, false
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
