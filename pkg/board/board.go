package board

import (
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"

	"github.com/brennoo/rtl51/pkg/chip"
)

// Profile describes a physical board's 1-based front-panel port mapping to switchcore chip ports.
type Profile struct {
	Name        string
	Family      chip.Family
	FrontToChip []uint8
}

// Clone returns a copy of p with an independent FrontToChip backing slice.
func (p Profile) Clone() Profile {
	return Profile{
		Name:        p.Name,
		Family:      p.Family,
		FrontToChip: slices.Clone(p.FrontToChip),
	}
}

// ChipPort converts a 1-based front-panel port number to its physical switchcore chip port.
func (p Profile) ChipPort(front int) (uint8, bool) {
	if front < 1 || front > len(p.FrontToChip) {
		return 0, false
	}
	return p.FrontToChip[front-1], true
}

// FrontPort converts a physical switchcore chip port to its 1-based front-panel port number.
func (p Profile) FrontPort(chipPort uint8) (int, bool) {
	if idx := slices.Index(p.FrontToChip, chipPort); idx >= 0 {
		return idx + 1, true
	}
	return 0, false
}

// ParsePortMap parses a comma-separated list of chip ports (e.g. "4,5,6,7,8,3") for front ports 1..N.
func ParsePortMap(spec string, validFrontMask uint16) (Profile, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return Profile{}, fmt.Errorf("empty portmap")
	}
	var ports []uint8
	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		v, err := strconv.ParseUint(part, 10, 8)
		if err != nil {
			return Profile{}, fmt.Errorf("invalid chip port %q: %w", part, err)
		}
		p := uint8(v)
		if p >= 16 || validFrontMask>>p&1 == 0 {
			return Profile{}, fmt.Errorf("chip port %d is not a valid front port (valid mask 0x%04X)", p, validFrontMask)
		}
		if slices.Contains(ports, p) {
			return Profile{}, fmt.Errorf("duplicate chip port %d in portmap", p)
		}
		ports = append(ports, p)
	}
	return Profile{Name: "custom", FrontToChip: ports}, nil
}

// DefaultForChip returns the default physical board profile for a chip family and silicon chip ID.
func DefaultForChip(family chip.Family, chipID uint32) Profile {
	switch family {
	case chip.FamilyRTL8367:
		if chip.ModelRTL8367C.Matches(chipID) {
			return TPLink5GT.Clone()
		}
		return TPLink8GT.Clone()
	default:
		if chip.ModelRTL8372.Matches(chipID) {
			return HRUI4GT2SFP.Clone()
		}
		return HRUI8GT1SFP.Clone()
	}
}

var builtinProfiles = []Profile{
	HRUI8GT1SFP,
	HRUI4GT2SFP,
	HRUI4GT2XGT,
	HRUI5GT,
	TPLink5GT,
	TPLink8GT,
}

// AllProfiles yields all built-in physical board profiles in canonical order without allocating.
func AllProfiles() iter.Seq[Profile] {
	return slices.Values(builtinProfiles)
}
