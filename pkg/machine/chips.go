package machine

import (
	"iter"
	"slices"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
)

// FamilyDescriptor explicitly binds a silicon family identifier to its fallback model and fabric constructor.
type FamilyDescriptor struct {
	Family         chip.Family
	DefaultModelID uint32
	FabricCtor     fabric.Constructor
}

func familyBinding(f chip.Family, defaultModelID uint32, ctor fabric.Constructor) FamilyDescriptor {
	if _, ok := chip.SpecForFamily(f); !ok {
		panic("machine: missing chip.Spec for family " + string(f))
	}
	if _, ok := board.DefaultForChip(f, defaultModelID); !ok {
		panic("machine: missing board.DefaultForChip fallback for family " + string(f))
	}
	return FamilyDescriptor{
		Family:         f,
		DefaultModelID: defaultModelID,
		FabricCtor:     ctor,
	}
}

var families = []FamilyDescriptor{
	familyBinding(chip.FamilyRTL837x, chip.IDRTL8373, rtl837x.NewFabric),
	familyBinding(chip.FamilyRTL8367, uint32(chip.IDRTL8370B), rtl8367.NewFabric),
}

// FamilyDescriptors yields every supported chip-family binding in canonical order.
func FamilyDescriptors() iter.Seq[FamilyDescriptor] {
	return slices.Values(families)
}

// DescriptorForFamily resolves the explicit binding for family, returning false when unsupported.
func DescriptorForFamily(family chip.Family) (FamilyDescriptor, bool) {
	for i := range families {
		if families[i].Family == family {
			return families[i], true
		}
	}
	return FamilyDescriptor{}, false
}
