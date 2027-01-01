package machine

import (
	"cmp"
	"fmt"
	"io"
	"net"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Options parameterizes machine construction, honoring flag > board/profile > chip-default precedence.
// Callbacks and writers invoked during execution (SerialOut, Tracer's writer, and Unsupported's
// onFirst callback) run synchronously while Machine's internal state lock is held and must not
// call locking Machine methods (otherwise deadlock occurs).
type Options struct {
	SerialOut         io.Writer
	ChipFamily        chip.Family
	ChipID            uint32
	PortMap           string
	Board             *board.Profile
	MAC               net.HardwareAddr
	Tracer            *soc.Tracer
	Unsupported       *soc.UnsupportedTracker
	StrictUnsupported bool
}

func resolveFamily(opts Options, info firmware.ImageInfo) (FamilyDescriptor, error) {
	family := cmp.Or(opts.ChipFamily, info.ChipFamily)
	desc, ok := DescriptorForFamily(family)
	if !ok || desc.FabricCtor == nil {
		return FamilyDescriptor{}, fmt.Errorf("unsupported chip family %q", family)
	}
	return desc, nil
}

func resolveBoard(opts Options, info firmware.ImageInfo, desc FamilyDescriptor, topo fabric.Topology) (board.Profile, error) {
	if opts.PortMap != "" {
		b, err := board.ParsePortMap(opts.PortMap, topo.FrontPortMask)
		if err != nil {
			return board.Profile{}, fmt.Errorf("invalid portmap: %w", err)
		}
		b.Family = topo.Family
		return b, nil
	}
	if opts.Board != nil {
		return opts.Board.Clone(), nil
	}
	if prof, ok := firmware.ResolveBoard(info); ok {
		return prof, nil
	}
	if prof, ok := board.DefaultForChip(topo.Family, topo.ChipID); ok {
		return prof, nil
	}
	// Fall back to the family's baseline board for unrecognized silicon IDs within a known family.
	if prof, ok := board.DefaultForChip(desc.Family, desc.DefaultModelID); ok {
		return prof, nil
	}
	return board.Profile{}, fmt.Errorf("no board profile for chip family %q model 0x%08X", topo.Family, topo.ChipID)
}
