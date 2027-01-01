package machine

import (
	"crypto/sha256"
	"encoding/binary"
)

// StateDigest returns a SHA-256 digest of all guest-visible and hidden internal Machine state
// (CPU, CodeBanker, FlashController, UARTConsole, PortMux, Fabric, and Machine timing/reset fields).
// The PSW parity bit is normalized during hashing without mutating CPU.SFR.
// Pending events queued via Schedule are intentionally excluded because they are external harness
// timeline inputs rather than guest state (if future snapshot/restore APIs reuse this digest,
// schedule state will need to be handled explicitly). By contrast, PortMux's undrained legacy
// IngressFrame queue is included via PortMux.WriteStateHash.
func (m *Machine) StateDigest() [32]byte {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()

	h := sha256.New()
	m.CPU.WriteStateHash(h)
	m.Banker.WriteStateHash(h)
	m.Flash.WriteStateHash(h)
	m.UART.WriteStateHash(h)
	m.ports.WriteStateHash(h)
	m.Fabric.WriteStateHash(h)

	var buf [7 * 8]byte
	binary.LittleEndian.PutUint64(buf[0:8], m.lastResetCycle)
	binary.LittleEndian.PutUint64(buf[8:16], m.resetCount.Load())
	binary.LittleEndian.PutUint64(buf[16:24], m.secCycleAccum)
	binary.LittleEndian.PutUint64(buf[24:32], m.secRate)
	binary.LittleEndian.PutUint64(buf[32:40], m.emuTimeUs)
	binary.LittleEndian.PutUint64(buf[40:48], m.emuTimeRem)
	binary.LittleEndian.PutUint64(buf[48:56], m.emuTimeCycle)
	_, _ = h.Write(buf[:])

	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}
