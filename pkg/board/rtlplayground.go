package board

import (
	"cmp"
	"slices"

	"github.com/brennoo/rtl51/pkg/chip"
)

// RTLPlayground constructs a physical board profile from an open-source board port-map definition.
func RTLPlayground(name string, frontToChip []uint8) Profile {
	return Profile{
		Name:        cmp.Or(name, "rtlplayground"),
		Family:      chip.FamilyRTL837x,
		FrontToChip: slices.Clone(frontToChip),
	}
}
