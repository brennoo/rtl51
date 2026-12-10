package rtl837x

import (
	"slices"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

// CPUPort is the chip port wired to the 8051 NIC on both chips [RP][RS][SDK valid_cpu_portmask 0x200].
const CPUPort = 9

// ChipPortMask returns the chip ports (CPU included) of the chip whose MODEL_NAME_INFO (0x0004) is chipID.
// RTL8373 has ports 0-8; RTL8372 has 3-8, and 0-2 must stay out of every mask [RP][PROBE: VLAN 1 = 0x3F8].
// Unknown IDs are treated as RTL8373, like NewASIC(0).
func ChipPortMask(chipID uint32) uint16 {
	if chipID>>16 == 0x8372 { // 0x83720000, 0x83727000 (8372N)
		return 0x3F8
	}
	return 0x3FF
}

// FrontPortMask returns the chip port bitmask excluding the CPU port for chipID.
func FrontPortMask(chipID uint32) uint16 {
	return ChipPortMask(chipID) &^ (1 << CPUPort)
}

// BoardProfile maps 1-based front-panel ports (1..len(FrontToChip)) to physical switchcore chip ports (0..8).
// Board layouts are transcribed from logicog/RTLPlayground machine/pcb/*.c (MIT licence).
type BoardProfile = soc.BoardProfile

func boardFromSpec(s firmware.BoardSpec) BoardProfile {
	return BoardProfile{
		Name:        s.Name,
		FrontToChip: slices.Clone(s.FrontToChip),
	}
}

var (
	Board8GT1SFP = boardFromSpec(firmware.BoardSpec8GT1SFP)
	Board4GT2SFP = boardFromSpec(firmware.BoardSpec4GT2SFP)
	Board4GT2XGT = boardFromSpec(firmware.BoardSpec4GT2XGT)
	Board5GT     = boardFromSpec(firmware.BoardSpec5GT)
)

// DefaultBoard returns the board profile for a firmware image, falling back to the silicon default.
func DefaultBoard(info firmware.ImageInfo) BoardProfile {
	if spec, ok := firmware.ResolveBoard(info); ok {
		return boardFromSpec(spec)
	}
	if info.ExpectedChipID>>16 == 0x8372 {
		return Board4GT2SFP
	}
	return Board8GT1SFP
}

// ParsePortMap parses a comma-separated list of chip ports (e.g. "4,5,6,7,8,3") for front ports 1..N.
func ParsePortMap(spec string, chipID uint32) (BoardProfile, error) {
	return soc.ParsePortMap(spec, FrontPortMask(chipID))
}
