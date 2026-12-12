package board

import (
	"slices"
	"testing"
)

func FuzzParsePortMap(f *testing.F) {
	f.Add("4,5,6,7,8,3", uint16(0x01F8))
	f.Add("0,1,2,3,4", uint16(0x001F))
	f.Add("", uint16(0x01FF))
	f.Add("0,0", uint16(0x00FF))
	f.Add("9,16,bad", uint16(0x01FF))

	f.Fuzz(func(t *testing.T, spec string, validMask uint16) {
		if len(spec) > 256 {
			return
		}
		prof, err := ParsePortMap(spec, validMask)
		if err != nil {
			return
		}
		if len(prof.FrontToChip) == 0 {
			t.Fatal("ParsePortMap succeeded with empty FrontToChip")
		}
		seen := make([]bool, 16)
		for i, cp := range prof.FrontToChip {
			if cp >= 16 || validMask>>cp&1 == 0 {
				t.Fatalf("port %d invalid for mask 0x%04X", cp, validMask)
			}
			if seen[cp] {
				t.Fatalf("duplicate chip port %d in %v", cp, prof.FrontToChip)
			}
			seen[cp] = true
			if fp, ok := prof.FrontPort(cp); !ok || fp != i+1 {
				t.Fatalf("FrontPort(%d) = (%d, %v), want (%d, true)", cp, fp, ok, i+1)
			}
			if gotCP, ok := prof.ChipPort(i + 1); !ok || gotCP != cp {
				t.Fatalf("ChipPort(%d) = (%d, %v), want (%d, true)", i+1, gotCP, ok, cp)
			}
		}
		cloned := prof.Clone()
		if !slices.Equal(cloned.FrontToChip, prof.FrontToChip) {
			t.Fatal("Clone altered FrontToChip")
		}
	})
}
