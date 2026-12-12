package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
)

// CPUPort is the chip port wired to the 8051 NIC on both chips [RP][RS][SDK valid_cpu_portmask 0x200].
const CPUPort = 9

// ChipPortMask returns the chip ports (CPU included) of the chip whose MODEL_NAME_INFO (0x0004) is chipID.
// RTL8373 has ports 0-8; RTL8372 has 3-8, and 0-2 must stay out of every mask [RP][PROBE: VLAN 1 = 0x3F8].
// Unknown IDs are treated as RTL8373, like NewASIC(0).
func ChipPortMask(chipID uint32) uint16 {
	m := chip.ModelRTL8373
	if chip.ModelRTL8372.Matches(chipID) {
		m = chip.ModelRTL8372
	}
	return m.FrontPortMask | (1 << m.CPUPort)
}

// FrontPortMask returns the chip port bitmask excluding the CPU port for chipID.
func FrontPortMask(chipID uint32) uint16 {
	return ChipPortMask(chipID) &^ (1 << CPUPort)
}

// BoardProfile maps 1-based front-panel ports (1..len(FrontToChip)) to physical switchcore chip ports (0..8).
// Board layouts are transcribed from logicog/RTLPlayground machine/pcb/*.c (MIT licence).
type BoardProfile = board.Profile

var (
	Board8GT1SFP = board.HRUI8GT1SFP.Clone()
	Board4GT2SFP = board.HRUI4GT2SFP.Clone()
	Board4GT2XGT = board.HRUI4GT2XGT.Clone()
	Board5GT     = board.HRUI5GT.Clone()
)

// DefaultBoard returns the board profile for a firmware image, falling back to the silicon default.
func DefaultBoard(info firmware.ImageInfo) BoardProfile {
	if prof, ok := firmware.ResolveBoard(info); ok {
		return prof
	}
	chipID := info.ExpectedChipID
	if chipID == 0 {
		chipID = chip.IDRTL8373
	}
	if prof, ok := board.DefaultForChip(chip.FamilyRTL837x, chipID); ok {
		return prof
	}
	return Board8GT1SFP.Clone()
}

// ParsePortMap parses a comma-separated list of chip ports (e.g. "4,5,6,7,8,3") for front ports 1..N.
func ParsePortMap(spec string, chipID uint32) (BoardProfile, error) {
	return board.ParsePortMap(spec, FrontPortMask(chipID))
}
