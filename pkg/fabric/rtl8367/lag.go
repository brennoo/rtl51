package rtl8367

import (
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
)

const trunkMaxGroups = regmap.RTL8367PortTrunkMaxGroups

// TrunkMembers returns the front chip ports assigned to trunk group (0=ports 0..3, 1=ports 4..7, 2=ports 8..10).
func (a *ASIC) TrunkMembers(group uint8) uint16 {
	if group >= trunkMaxGroups {
		return 0
	}
	return a.Regs[RegPortTrunkGroupMask] & (0x000F << (4 * group)) & a.frontPortMask
}

// SetTrunkMembers updates group's 4-port slice in RegPortTrunkGroupMask, masked to front ports.
func (a *ASIC) SetTrunkMembers(group uint8, mask uint16) {
	if group >= trunkMaxGroups {
		return
	}
	slice := uint16(0x000F) << (4 * group)
	a.Regs[RegPortTrunkGroupMask] = (a.Regs[RegPortTrunkGroupMask] &^ slice) | (mask & slice & a.frontPortMask)
}

// TrunkHashSelect returns the global 7-bit trunk distribution selector from RegPortTrunkCtrl (0x08CF).
func (a *ASIC) TrunkHashSelect() uint8 {
	return uint8(a.Regs[RegPortTrunkCtrl] & regmap.RTL8367PortTrunkHashMask)
}

// LAGGroups returns all hardware trunk groups paired with the global trunk hash selector.
func (a *ASIC) LAGGroups() [trunkMaxGroups]fabric.LAGGroup {
	hashSel := a.TrunkHashSelect()
	var groups [trunkMaxGroups]fabric.LAGGroup
	for g := range uint8(trunkMaxGroups) {
		groups[g] = fabric.LAGGroup{
			Members: a.TrunkMembers(g),
			HashSel: hashSel,
		}
	}
	return groups
}

// TrunkOf returns the member bitmask of the trunk group holding port, or 0 if port is not aggregated.
func (a *ASIC) TrunkOf(port uint8) uint16 {
	groups := a.LAGGroups()
	return fabric.TrunkOf(groups[:], port)
}
