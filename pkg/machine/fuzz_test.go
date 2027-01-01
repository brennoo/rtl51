package machine

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
)

func FuzzMachineNew(f *testing.F) {
	f.Add(minimalLoopImage())
	f.Add([]byte{0x00, 0x40})
	f.Add([]byte(nil))
	f.Add(makeSyntheticOEMUpdate(f))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4<<20 {
			return
		}
		info, err := firmware.Inspect(raw, "fuzz.bin")
		if err != nil {
			return
		}
		m, err := New(raw, info, Options{})
		if err != nil {
			return
		}
		if mac := m.SwitchMAC(); mac[0]&1 != 0 {
			t.Fatalf("SwitchMAC is multicast/broadcast: %x", mac)
		}
		for _, p := range m.FlashPatches {
			if p.SyntheticCode && (p.Offset < 0 || p.Length < 0 || p.Offset+p.Length > len(m.Flash.Data)) {
				t.Fatalf("SyntheticCode patch out of bounds: %+v (len=0x%X)", p, len(m.Flash.Data))
			}
		}
		m.StepBatch(32)
		_ = m.StateDigest()
	})
}
