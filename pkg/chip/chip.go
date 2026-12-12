package chip

import (
	"iter"
	"slices"
)

// Family identifies the switch SoC silicon architecture targeted by a firmware image or emulator.
type Family string

const (
	FamilyUnknown Family = ""
	FamilyRTL837x Family = "rtl837x"
	FamilyRTL8367 Family = "rtl8367"
)

// FeatureID identifies an emulated hardware subsystem or L2 switching feature.
type FeatureID string

const (
	FeatureDW8051Core    FeatureID = "dw8051-core"
	FeatureCodeBanking   FeatureID = "code-banking"
	FeatureSPIFlash      FeatureID = "spi-flash"
	FeatureUART          FeatureID = "uart"
	FeatureRegBus        FeatureID = "regbus"
	FeatureDynamicClock  FeatureID = "dynamic-clock"
	FeaturePortLinkIRQ   FeatureID = "port-link-irq"
	FeatureNICDMA        FeatureID = "nic-dma"
	FeaturePHYMDIO       FeatureID = "phy-mdio"
	FeatureSoftReset     FeatureID = "soft-reset"
	FeatureMIB           FeatureID = "mib"
	FeatureVLAN          FeatureID = "vlan"
	FeaturePortIsolation FeatureID = "port-isolation"
	FeatureFDB           FeatureID = "fdb"
	FeatureRSTP          FeatureID = "rstp"
	FeatureLACP          FeatureID = "lacp"
	FeatureIGMP          FeatureID = "igmp"
	FeatureRLDP          FeatureID = "rldp"
	FeatureSFPDDM        FeatureID = "sfp-ddm"
	FeaturePoE           FeatureID = "poe"
	FeatureACL           FeatureID = "acl"
	FeatureQoS           FeatureID = "qos"
)

// FeatureMeta describes a feature's display category and human-readable label.
type FeatureMeta struct {
	ID       FeatureID
	Category string
	Name     string
}

var allFeatures = []FeatureMeta{
	{ID: FeatureDW8051Core, Category: "Core", Name: "DW8051 4-clock CPU, timers 0-2, extended IRQ"},
	{ID: FeatureCodeBanking, Category: "Core", Name: "PSBANK (0x96) + SFR_BANK_RET (0xBB) code banking"},
	{ID: FeatureSPIFlash, Category: "Peripherals", Name: "SPI NOR flash controller (0x03/0x0B/0xBB, 0x48/0x4B/0x5A/0x9F)"},
	{ID: FeatureUART, Category: "Peripherals", Name: "UART0 serial console (SCON/SBUF)"},
	{ID: FeatureRegBus, Category: "Peripherals", Name: "Indirect switchcore SFR register bus (0xA0..0xA7)"},
	{ID: FeatureDynamicClock, Category: "Peripherals", Name: "Dynamic DW8051 clock divider register"},
	{ID: FeaturePortLinkIRQ, Category: "Peripherals", Name: "Switchcore port/link interrupt (EX0 / int0_n)"},
	{ID: FeatureNICDMA, Category: "NIC", Name: "CPU NIC DMA rings (0xB3..0xB7), 0x8899 v4 tags, TX csum offload, EX1"},
	{ID: FeaturePHYMDIO, Category: "PHY", Name: "Internal/external PHY & SerDes register access"},
	{ID: FeatureSoftReset, Category: "Control", Name: "Chip / DW8051 / switchcore / NIC software reset"},
	{ID: FeatureMIB, Category: "Telemetry", Name: "Per-port hardware MIB counters"},
	{ID: FeatureVLAN, Category: "L2", Name: "802.1Q VLAN table, PVID, AFT, ingress filter, egress tagging"},
	{ID: FeaturePortIsolation, Category: "L2", Name: "Per-port isolation / MTU / port-based VLAN masks"},
	{ID: FeatureFDB, Category: "L2", Name: "L2 MAC learning table (LUT), static entries, aging, learn limits, flush"},
	{ID: FeatureRSTP, Category: "L2", Name: "STP/MSTP port states & RMA reserved multicast actions"},
	{ID: FeatureLACP, Category: "L2", Name: "LAG/trunk member masks, flow hashing & LACP PDU trapping"},
	{ID: FeatureIGMP, Category: "L2", Name: "IGMP/MLD snooping traps & L2/IP multicast forwarding"},
	{ID: FeatureRLDP, Category: "L2", Name: "RLDP / loop prevention probes & looped-port status"},
	{ID: FeatureSFPDDM, Category: "Board/I2C", Name: "SFP+ I2C serial ID (A0h) & DDM diagnostics (A2h)"},
	{ID: FeaturePoE, Category: "Board/I2C", Name: "I2C PSE PoE controller"},
	{ID: FeatureACL, Category: "L2/L3", Name: "General hardware ACL engine"},
	{ID: FeatureQoS, Category: "L2/L3", Name: "Hardware QoS queues, storm control & rate limiting"},
}

// AllFeatures yields every tracked hardware and L2 capability in display order without exposing the backing slice.
func AllFeatures() iter.Seq[FeatureMeta] {
	return slices.Values(allFeatures)
}

// SupportStatus records the emulation completeness of a feature on a chip family.
type SupportStatus string

const (
	StatusSupported     SupportStatus = "supported"
	StatusPartial       SupportStatus = "partial"
	StatusStubbed       SupportStatus = "stubbed"
	StatusUnsupported   SupportStatus = "unsupported"
	StatusNotApplicable SupportStatus = "n/a"
)

// Valid reports whether s is one of the defined SupportStatus values.
func (s SupportStatus) Valid() bool {
	switch s {
	case StatusSupported, StatusPartial, StatusStubbed, StatusUnsupported, StatusNotApplicable:
		return true
	default:
		return false
	}
}

// FeatureSupport captures support status and implementation notes for one feature.
type FeatureSupport struct {
	Status SupportStatus
	Notes  string
}

// CapTable provides read-only access to a chip family's feature support table without defensive cloning.
type CapTable struct {
	m map[FeatureID]FeatureSupport
}

// Get returns the support status and notes for feature id.
func (c CapTable) Get(id FeatureID) (FeatureSupport, bool) {
	v, ok := c.m[id]
	return v, ok
}

// ModelSpec describes one silicon SKU within a chip family.
type ModelSpec struct {
	ID            uint32
	IDMask        uint32 // bitmask applied when matching hardware chip IDs; 0 means exact match (0xFFFFFFFF)
	Name          string
	FrontPorts    uint8
	CPUPort       uint8
	NumChipPorts  uint8
	FrontPortMask uint16
	MaxSpeedMbps  uint32
}

// Matches reports whether hardware chip identifier id belongs to this SKU.
func (m ModelSpec) Matches(id uint32) bool {
	mask := m.IDMask
	if mask == 0 {
		mask = 0xFFFFFFFF
	}
	return id&mask == m.ID&mask
}

// Spec describes a switch SoC silicon family, its SKUs, and its emulation capabilities.
type Spec struct {
	Family       Family
	DisplayName  string
	RegWidth     uint8
	RegBusKind   string
	ReferenceDoc string
	models       []ModelSpec
	Caps         CapTable
}

// Models yields each silicon SKU in this family in canonical order without allocating.
func (s Spec) Models() iter.Seq[ModelSpec] {
	return slices.Values(s.models)
}

// ModelCount returns the number of silicon SKUs registered in this family.
func (s Spec) ModelCount() int {
	return len(s.models)
}

var allSpecs = []Spec{
	specRTL837x,
	specRTL8367,
}

// AllSpecs yields the specification for every supported chip family without allocating.
func AllSpecs() iter.Seq[Spec] {
	return slices.Values(allSpecs)
}

// AllFamilies yields every supported chip family in canonical order without allocating.
func AllFamilies() iter.Seq[Family] {
	return func(yield func(Family) bool) {
		for i := range allSpecs {
			if !yield(allSpecs[i].Family) {
				return
			}
		}
	}
}

// SpecForFamily returns the specification for f when supported.
func SpecForFamily(f Family) (Spec, bool) {
	for i := range allSpecs {
		if allSpecs[i].Family == f {
			return allSpecs[i], true
		}
	}
	return Spec{}, false
}

// ModelByID resolves a silicon SKU within f from its hardware chip ID.
func ModelByID(f Family, id uint32) (ModelSpec, bool) {
	spec, ok := SpecForFamily(f)
	if !ok {
		return ModelSpec{}, false
	}
	for _, m := range spec.models {
		if m.Matches(id) {
			return m, true
		}
	}
	return ModelSpec{}, false
}
