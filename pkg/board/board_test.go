package board

import (
	"slices"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
)

func TestParsePortMapAndBoardProfile(t *testing.T) {
	const mask8372 = 0x01F8 // chip ports 3..8
	b, err := ParsePortMap("4,5,6,7,8,3", mask8372)
	if err != nil {
		t.Fatalf("ParsePortMap: %v", err)
	}
	if b.Name != "custom" || !slices.Equal(b.FrontToChip, []uint8{4, 5, 6, 7, 8, 3}) {
		t.Fatalf("Profile = %+v", b)
	}
	if cp, ok := b.ChipPort(1); !ok || cp != 4 {
		t.Fatalf("ChipPort(1) = (%d, %v), want (4, true)", cp, ok)
	}
	if _, ok := b.ChipPort(0); ok {
		t.Fatal("ChipPort(0) = true, want false")
	}
	if fp, ok := b.FrontPort(3); !ok || fp != 6 {
		t.Fatalf("FrontPort(3) = (%d, %v), want (6, true)", fp, ok)
	}
	if _, ok := b.FrontPort(0); ok {
		t.Fatal("FrontPort(0) = true, want false")
	}

	for _, bad := range []string{"", "0,4,5", "4,4", "9", "16", "abc"} {
		if _, err := ParsePortMap(bad, mask8372); err == nil {
			t.Fatalf("ParsePortMap(%q) succeeded, want error", bad)
		}
	}
}

func TestDefaultForChipAndCloneIsolation(t *testing.T) {
	if got := DefaultForChip(chip.FamilyRTL837x, chip.IDRTL8372); got.Name != HRUI4GT2SFP.Name || !slices.Equal(got.FrontToChip, HRUI4GT2SFP.FrontToChip) {
		t.Fatalf("DefaultForChip(8372) = %+v, want %+v", got, HRUI4GT2SFP)
	}
	if got := DefaultForChip(chip.FamilyRTL837x, 0x83727000); got.Name != HRUI4GT2SFP.Name {
		t.Fatalf("DefaultForChip(8372N) = %+v, want %+v", got, HRUI4GT2SFP)
	}
	if got := DefaultForChip(chip.FamilyRTL837x, chip.IDRTL8373); got.Name != HRUI8GT1SFP.Name {
		t.Fatalf("DefaultForChip(8373) = %+v, want %+v", got, HRUI8GT1SFP)
	}
	if got := DefaultForChip(chip.FamilyRTL8367, uint32(chip.IDRTL8367C)); got.Name != TPLink5GT.Name {
		t.Fatalf("DefaultForChip(8367C) = %+v, want %+v", got, TPLink5GT)
	}
	if got := DefaultForChip(chip.FamilyRTL8367, uint32(chip.IDRTL8370B)); got.Name != TPLink8GT.Name {
		t.Fatalf("DefaultForChip(8370B) = %+v, want %+v", got, TPLink8GT)
	}

	cloned := HRUI8GT1SFP.Clone()
	cloned.FrontToChip[0] = 99
	if HRUI8GT1SFP.FrontToChip[0] == 99 {
		t.Fatal("Clone shared backing FrontToChip slice")
	}

	profiles := slices.Collect(AllProfiles())
	if len(profiles) != 6 {
		t.Fatalf("len(AllProfiles) = %d, want 6", len(profiles))
	}
}
