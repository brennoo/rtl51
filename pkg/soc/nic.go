package soc

// WriteTXRingDMA copies count bytes from xdata[addr:] into an 8-byte-slot circular TX ring
// at ringOff and returns the updated producer slot head. If the write starts more than half a
// ring ahead of txSlot beyond pending slots, it returns resync=true instead of advancing txHead.
func WriteTXRingDMA(ring []byte, txSlot, txHead uint16, ringOff int, xdata []byte, addr uint16, count int) (newHead uint16, resync bool) {
	slots := uint16(len(ring) / 8)
	for i := range count {
		ring[(ringOff+i)%len(ring)] = xdata[addr+uint16(i)]
	}
	pending := (txHead - txSlot) % slots
	if start := (uint16(ringOff/8) - txSlot) % slots; start > pending && start > slots/2 {
		return txHead, true
	}
	end := uint16((ringOff+count+7)/8) % slots
	if (end-txSlot)%slots > pending {
		return end, false
	}
	return txHead, false
}
