package board

import "github.com/brennoo/rtl51/pkg/chip"

// Built-in RTL8372 / RTL8373 physical board port layouts.
var (
	HRUI8GT1SFP = Profile{Name: "8GT+1SFP", Family: chip.FamilyRTL837x, FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}}
	HRUI4GT2SFP = Profile{Name: "4GT+2SFP", Family: chip.FamilyRTL837x, FrontToChip: []uint8{4, 5, 6, 7, 8, 3}}
	HRUI4GT2XGT = Profile{Name: "4GT+2XGT", Family: chip.FamilyRTL837x, FrontToChip: []uint8{4, 5, 6, 7, 3, 8}}
	HRUI5GT     = Profile{Name: "5GT", Family: chip.FamilyRTL837x, FrontToChip: []uint8{4, 5, 6, 7, 3}}
)
