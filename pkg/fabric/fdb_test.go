package fabric

import "testing"

func TestMACPredicates(t *testing.T) {
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x00, 0x00, 0x01}
	unicast := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	mcast := [6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	if !IsBroadcastMAC(bcast) || IsBroadcastMAC(mcast) || IsBroadcastMAC(unicast) {
		t.Fatal("IsBroadcastMAC returned unexpected result")
	}
	if !IsMulticastMAC(bcast) || !IsMulticastMAC(mcast) || IsMulticastMAC(unicast) {
		t.Fatal("IsMulticastMAC returned unexpected result")
	}
	if !IsLearnableSourceMAC(unicast, swMAC) {
		t.Fatal("IsLearnableSourceMAC rejected valid unicast MAC")
	}
	for _, reject := range [][6]byte{{}, bcast, mcast, swMAC} {
		if IsLearnableSourceMAC(reject, swMAC) {
			t.Fatalf("IsLearnableSourceMAC accepted %x", reject)
		}
	}
}

func TestFlushFilterMatches(t *testing.T) {
	byPort := FlushFilter{PortMask: 1 << 2, Mode: FlushByPort}
	if !byPort.Matches(2, false, 100, 1) {
		t.Fatal("FlushByPort missed matching dynamic entry")
	}
	if byPort.Matches(2, true, 100, 1) {
		t.Fatal("FlushByPort matched static entry with IncludeStatic=false")
	}
	if byPort.Matches(3, false, 100, 1) || byPort.Matches(16, false, 100, 1) {
		t.Fatal("FlushByPort matched wrong/out-of-range port")
	}

	withStatic := FlushFilter{PortMask: 1 << 2, Mode: FlushByPort, IncludeStatic: true}
	if !withStatic.Matches(2, true, 100, 1) {
		t.Fatal("FlushByPort with IncludeStatic=true missed static entry")
	}

	byVID := FlushFilter{PortMask: 0x0F, Mode: FlushByPortVID, VID: 0xF064} // high nibble ignored (12-bit VID 100)
	if !byVID.Matches(1, false, 100, 3) || byVID.Matches(1, false, 101, 3) {
		t.Fatal("FlushByPortVID filtering mismatch")
	}

	byFID := FlushFilter{PortMask: 0x0F, Mode: FlushByPortFID, FID: 0x35} // high nibble ignored (4-bit FID 5)
	if !byFID.Matches(1, false, 100, 5) || byFID.Matches(1, false, 100, 6) {
		t.Fatal("FlushByPortFID filtering mismatch")
	}
}

func TestAgeClock(t *testing.T) {
	var clk AgeClock
	if clk.Step(0) {
		t.Fatal("Step(0) should disable aging")
	}
	if clk.Step(3) || clk.Step(3) || !clk.Step(3) {
		t.Fatal("Step(3) did not fire on 3rd tick")
	}
	if clk.Step(3) {
		t.Fatal("Step(3) fired consecutively without resetting interval")
	}
	clk.Reset()
	if clk.Step(3) || clk.Step(3) || !clk.Step(3) {
		t.Fatal("Step(3) after Reset did not require full 3 ticks")
	}
}

func TestLUTSlotHelpers(t *testing.T) {
	type entry struct {
		key   uint16
		valid bool
	}
	isValid := func(e entry) bool { return e.valid }
	table := make([]entry, 4)
	highest := 0
	var count int
	onCount := func(e entry, delta int) {
		if e.valid {
			count += delta
		}
	}

	if got := LUTFreeSlot(table, isValid); got != 0 {
		t.Fatalf("initial LUTFreeSlot = %d, want 0", got)
	}
	LUTPut(table, &highest, 2, entry{key: 0xAA, valid: true}, isValid, onCount)
	if highest != 2 || count != 1 {
		t.Fatalf("after insert at 2: highest=%d count=%d", highest, count)
	}
	if got := LUTFind(table, highest, isValid, func(e entry) bool { return e.key == 0xAA }); got != 2 {
		t.Fatalf("LUTFind = %d, want 2", got)
	}
	// Updating with invalid entry clears slot and shrinks highest back to 0.
	LUTPut(table, &highest, 2, entry{key: 0xBB, valid: false}, isValid, onCount)
	if highest != 0 || count != 0 || table[2] != (entry{}) {
		t.Fatalf("after clear: highest=%d count=%d slot=%+v", highest, count, table[2])
	}
	for i := range table {
		LUTPut(table, &highest, i, entry{key: uint16(i + 1), valid: true}, isValid, onCount)
	}
	if got := LUTFreeSlot(table, isValid); got != -1 {
		t.Fatalf("full LUTFreeSlot = %d, want -1", got)
	}
}
