package fabric

import (
	"bytes"
	"testing"
)

func TestRLDPStateTickAndReceive6And8ByteMagic(t *testing.T) {
	macSw := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	macForeign := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}

	for _, magic := range [][]byte{
		{0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC},
		{0xFF, 0xFF, 0xBB, 0xAA, 0xFF, 0xFF, 0xFF, 0xEE},
	} {
		var r RLDPState
		// Period 1500ms rounds up to 2 ticks.
		if looped, probes, upd := r.Tick(true, 1500, 0x000D, macSw, magic, 7, 5); upd || probes != nil || looped != 0 {
			t.Fatalf("tick 1 = (%#x, %v, %v), want no update", looped, probes, upd)
		}
		looped, probes, upd := r.Tick(true, 1500, 0x000D, macSw, magic, 7, 5)
		if !upd || looped != 0 || len(probes) != 3 {
			t.Fatalf("tick 2 = (%#x, len=%d, %v), want (0, 3, true)", looped, len(probes), upd)
		}

		// Parse probe[1] (sent on port 2) and deliver on port 3.
		pf, ok := ParseFrame(probes[1].Frame)
		if !ok || pf.Tagged || pf.Etype != RLDPEtherType {
			t.Fatalf("probe frame parse failed: ok=%v frame=%+v", ok, pf)
		}
		if got, consumed := r.Receive(true, 3, &pf, macSw, magic, 0x001F); !consumed || got != (1<<3)|(1<<2) {
			t.Fatalf("Receive(own) = (%#x, %v), want (0x0c, true)", got, consumed)
		}

		// Foreign MAC probe must not be consumed.
		foreignMAC := bytes.Clone(probes[1].Frame)
		copy(foreignMAC[6:12], macForeign[:])
		fForeignMAC, _ := ParseFrame(foreignMAC)
		if got, consumed := r.Receive(true, 3, &fForeignMAC, macSw, magic, 0x001F); consumed || got != 0 {
			t.Fatalf("Receive(foreign MAC) = (%#x, %v), want (0, false)", got, consumed)
		}

		// Foreign magic probe must not be consumed.
		foreignMagic := bytes.Clone(probes[1].Frame)
		foreignMagic[15] ^= 0xFF
		fForeignMagic, _ := ParseFrame(foreignMagic)
		if got, consumed := r.Receive(true, 3, &fForeignMagic, macSw, magic, 0x001F); consumed || got != 0 {
			t.Fatalf("Receive(foreign magic) = (%#x, %v), want (0, false)", got, consumed)
		}

		// Tagged frame must not be consumed.
		taggedRaw := append(append(bytes.Clone(probes[1].Frame[:12]), 0x81, 0x00, 0x00, 0x01), probes[1].Frame[12:]...)
		fTagged, _ := ParseFrame(taggedRaw)
		if got, consumed := r.Receive(true, 3, &fTagged, macSw, magic, 0x001F); consumed || got != 0 {
			t.Fatalf("Receive(tagged) = (%#x, %v), want (0, false)", got, consumed)
		}

		// Next period publishes seen=(1<<3)|(1<<2), zeroing seen for the following period.
		r.Tick(true, 1500, 0, macSw, magic, 7, 5)
		looped, probes, upd = r.Tick(true, 1500, 0, macSw, magic, 7, 5)
		if !upd || looped != (1<<3)|(1<<2) || probes != nil {
			t.Fatalf("retained looped = (%#x, %v, %v), want (0x0c, nil, true)", looped, probes, upd)
		}

		// Quiet period clears looped mask.
		r.Tick(true, 1500, 0, macSw, magic, 7, 5)
		looped, _, upd = r.Tick(true, 1500, 0, macSw, magic, 7, 5)
		if !upd || looped != 0 {
			t.Fatalf("post-quiet looped = (%#x, %v), want (0, true)", looped, upd)
		}

		// Receive ignored when disabled; disable Tick clears pending state.
		if _, consumed := r.Receive(false, 3, &pf, macSw, magic, 0x001F); consumed {
			t.Fatal("Receive consumed probe while disabled")
		}
		r.Receive(true, 3, &pf, macSw, magic, 0x001F)
		if looped, probes, upd := r.Tick(false, 1500, 0x000D, macSw, magic, 7, 5); !upd || looped != 0 || probes != nil {
			t.Fatalf("disabled Tick = (%#x, %v, %v), want (0, nil, true)", looped, probes, upd)
		}
		if got, consumed := r.Receive(true, 1, &pf, macSw, magic, 0x001F); !consumed || got != (1<<1)|(1<<2) {
			t.Fatalf("Receive after disabled reset = (%#x, %v)", got, consumed)
		}
		r.Reset()
		r.Tick(true, 1000, 0, macSw, magic, 7, 5)
		if looped, _, _ := r.Tick(true, 1000, 0, macSw, magic, 7, 5); looped != 0 {
			t.Fatalf("looped after Reset = %#x, want 0", looped)
		}
	}
}
