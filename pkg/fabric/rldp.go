package fabric

import (
	"bytes"
	"encoding/binary"
	"hash"

	"github.com/brennoo/rtl51/pkg/soc"
)

const (
	// RLDPEtherType is the Realtek proprietary EtherType (0x8899) used by hardware RLDP probes.
	RLDPEtherType uint16 = soc.RTLTagEtherType
	// RLDPProto is the protocol discriminator byte after RLDPEtherType in RLDP probe frames.
	RLDPProto byte = 0x03
)

// RLDPState tracks the per-switch 1 Hz RLDP check timer and looped-port accumulator
// shared between RTL837x and RTL8367.
type RLDPState struct {
	ticks uint32
	seen  uint16
}

// Reset zeroes the RLDP check timer and accumulated looped-port state.
func (r *RLDPState) Reset() {
	r.ticks = 0
	r.seen = 0
}

// WriteStateHash writes the deterministic serialized RLDPState state to h.
func (r *RLDPState) WriteStateHash(h hash.Hash) {
	var buf [6]byte
	binary.LittleEndian.PutUint32(buf[0:4], r.ticks)
	binary.LittleEndian.PutUint16(buf[4:6], r.seen)
	_, _ = h.Write(buf[:])
}

// Tick advances the 1 Hz RLDP timer. When enabled and the configured period elapses,
// it emits an untagged probe template for every port in txMask and returns the
// accumulated looped ports from the previous period (with updateLooped=true).
func (r *RLDPState) Tick(enabled bool, periodMS uint32, txMask uint16, srcMAC [6]byte, magic []byte, cpuPort, maxPorts uint8) (looped uint16, probes []soc.Egress, updateLooped bool) {
	if !enabled {
		r.ticks = 0
		r.seen = 0
		return 0, nil, true
	}
	period := max(uint32(1), (periodMS+999)/1000)
	r.ticks++
	if r.ticks < period {
		return 0, nil, false
	}
	r.ticks = 0
	looped = r.seen
	r.seen = 0
	if txMask == 0 {
		return looped, nil, true
	}

	portOff := 15 + len(magic)
	template := make([]byte, max(60, portOff+1))
	copy(template[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(template[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(template[12:14], RLDPEtherType)
	template[14] = RLDPProto
	copy(template[15:portOff], magic)

	for q := range maxPorts {
		if (txMask>>q)&1 == 0 {
			continue
		}
		b := bytes.Clone(template)
		b[portOff] = q
		probes = append(probes, soc.Egress{Port: q, SrcPort: cpuPort, Frame: b})
	}
	return looped, probes, true
}

// Receive inspects an ingress frame on rxPort and consumes own RLDP probes matching
// ownMAC and magic, returning the newly detected looped port mask (rxPort | txPort).
func (r *RLDPState) Receive(enabled bool, rxPort uint8, f *Frame, ownMAC [6]byte, magic []byte, frontMask uint16) (uint16, bool) {
	if !enabled || f == nil || f.Tagged || f.Etype != RLDPEtherType {
		return 0, false
	}
	b := f.Body
	portOff := 3 + len(magic)
	if len(b) <= portOff || b[2] != RLDPProto || !bytes.Equal(f.Src(), ownMAC[:]) || !bytes.Equal(b[3:portOff], magic) {
		return 0, false
	}
	looped := uint16(1)<<rxPort | (uint16(1)<<(b[portOff]&0x0F))&frontMask
	r.seen |= looped
	return looped, true
}
