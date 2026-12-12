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
	for _, tc := range []struct {
		name   string
		family chip.Family
		chipID uint32
		want   Profile
	}{
		{"8372", chip.FamilyRTL837x, chip.IDRTL8372, HRUI4GT2SFP},
		{"8372N", chip.FamilyRTL837x, 0x83727000, HRUI4GT2SFP},
		{"8373", chip.FamilyRTL837x, chip.IDRTL8373, HRUI8GT1SFP},
		{"8367C", chip.FamilyRTL8367, uint32(chip.IDRTL8367C), TPLink5GT},
		{"8370B", chip.FamilyRTL8367, uint32(chip.IDRTL8370B), TPLink8GT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DefaultForChip(tc.family, tc.chipID)
			if !ok || got.Name != tc.want.Name || !slices.Equal(got.FrontToChip, tc.want.FrontToChip) {
				t.Fatalf("DefaultForChip(%q, 0x%X) = (%+v, %v), want (%+v, true)", tc.family, tc.chipID, got, ok, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		family chip.Family
		chipID uint32
	}{
		{"unknown_family_empty", chip.FamilyUnknown, chip.IDRTL8373},
		{"unknown_family_custom", chip.Family("rtl9300"), chip.IDRTL8373},
		{"rtl837x_zero_id", chip.FamilyRTL837x, 0},
		{"rtl837x_unknown_id", chip.FamilyRTL837x, 0x99990000},
		{"rtl8367_zero_id", chip.FamilyRTL8367, 0},
		{"rtl8367_unknown_id", chip.FamilyRTL8367, 0x9999},
		{"cross_family_8367_on_837x", chip.FamilyRTL837x, uint32(chip.IDRTL8367C)},
		{"cross_family_8372_on_8367", chip.FamilyRTL8367, chip.IDRTL8372},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := DefaultForChip(tc.family, tc.chipID); ok {
				t.Fatalf("DefaultForChip(%q, 0x%X) = (%+v, true), want ok=false", tc.family, tc.chipID, got)
			}
		})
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
	profiles[0].FrontToChip[0] = 77
	if HRUI8GT1SFP.FrontToChip[0] == 77 {
		t.Fatal("AllProfiles exposed mutable HRUI8GT1SFP backing slice")
	}
	again := slices.Collect(AllProfiles())
	if again[0].FrontToChip[0] == 77 {
		t.Fatal("mutating AllProfiles result affected subsequent AllProfiles call")
	}
}
