package board

import "github.com/brennoo/rtl51/pkg/chip"

// Built-in RTL8367C / RTL8370B physical board port layouts.
var (
	TPLink5GT = Profile{Name: "5GT", Family: chip.FamilyRTL8367, FrontToChip: []uint8{0, 1, 2, 3, 4}}
	TPLink8GT = Profile{Name: "8GT", Family: chip.FamilyRTL8367, FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
)
