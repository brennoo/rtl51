package chip

// Silicon chip identifiers and default revision for the RTL8367C / RTL8370B family.
const (
	IDRTL8367C            uint16 = 0x6367
	IDRTL8370B            uint16 = 0x6368
	ChipVerRTL8367Default uint16 = 0x0020
)

// ModelRTL8367C describes the 5-port RTL8367C silicon topology (ports 0..4 + CPU port 7).
var ModelRTL8367C = ModelSpec{
	ID:            uint32(IDRTL8367C),
	IDMask:        0xFFFFFFFF,
	Name:          "RTL8367C",
	FrontPorts:    5,
	CPUPort:       7,
	NumChipPorts:  8,
	FrontPortMask: 0x001F,
	MaxSpeedMbps:  1000,
}

// ModelRTL8370B describes the 8-port RTL8370B silicon topology (ports 0..7 + CPU port 10).
var ModelRTL8370B = ModelSpec{
	ID:            uint32(IDRTL8370B),
	IDMask:        0xFFFFFFFF,
	Name:          "RTL8370B",
	FrontPorts:    8,
	CPUPort:       10,
	NumChipPorts:  11,
	FrontPortMask: 0x00FF,
	MaxSpeedMbps:  1000,
}

var specRTL8367 = Spec{
	Family:       FamilyRTL8367,
	DisplayName:  "RTL8367C / RTL8370B",
	RegWidth:     16,
	RegBusKind:   "16-bit split (0xA4:A5 wr, 0xA6:A7 rd)",
	ReferenceDoc: "reference/rtl8367n-core-configuration.md",
	models:       []ModelSpec{ModelRTL8367C, ModelRTL8370B},
	Caps: CapTable{m: map[FeatureID]FeatureSupport{
		FeatureDW8051Core:    {Status: StatusSupported, Notes: "4-clock core, dual DPTR, CKCON, Timers 0-2 (incl. T0 Mode 3, GATE, C/T, T2EX), Idle/Stop modes, all 13 IRQs (PFI, ES1, WDTI, INT0-5)"},
		FeatureCodeBanking:   {Status: StatusSupported, Notes: "16 KB common + banked code via PSBANK + SFR_BANK_RET"},
		FeatureSPIFlash:      {Status: StatusSupported, Notes: "In-memory copy-on-write NOR, aliasing, 256B page wrap, BP/TB/SEC/CMP protect, 0x4B UID, 0x48 SecReg, 0x5A SFDP, 0x9F JEDEC ID"},
		FeatureUART:          {Status: StatusSupported, Notes: "UART0 polling console (SCON/SBUF)"},
		FeatureRegBus:        {Status: StatusSupported, Notes: "16-bit split-staged switchcore SFR bus (0xA0..0xA7)"},
		FeatureDynamicClock:  {Status: StatusSupported, Notes: "RegDW8051Rdy (0x1336) strap divider"},
		FeaturePortLinkIRQ:   {Status: StatusSupported, Notes: "Reg 0x1101/0x1102/0x1106/0x1107 EX0 (int0_n) link-change IRQ (level & edge)"},
		FeatureNICDMA:        {Status: StatusSupported, Notes: "Configurable shared-SRAM RX/TX rings (0x1A44..0x1A47; cold 0x1000/0x1000), byte-split L/H status/ptrs, BE length desc, 0x8899 v4 tags, csum offload, EX1"},
		FeaturePHYMDIO:       {Status: StatusSupported, Notes: "Direct (0x2000..0x2FFF) & indirect (0x1D15, 0x1F00..0x1F04) GPHY OCP, BMCR/BMSR/ANAR/GBCR, pause, patch_ready, RTCT (0xA422/0xA436/0xA438)"},
		FeatureSoftReset:     {Status: StatusSupported, Notes: "RegChipReset (0x1322) chip, switchcore, DW8051, and NIC (bit 5) resets"},
		FeatureMIB:           {Status: StatusSupported, Notes: "Per-port 0x7C-word MIB SRAM via 0x1000..0x1005"},
		FeatureVLAN:          {Status: StatusSupported, Notes: "Indirect 4K CVLAN (0x0500 type 3), 32 Member Config/PVID, AFT, ingress filter, egress tag modes, CPU KEEP"},
		FeaturePortIsolation: {Status: StatusSupported, Notes: "Per-port PORT_ISOLATION_PORT0_MASK (0x08A2..0x08AC)"},
		FeatureFDB:           {Status: StatusSupported, Notes: "4096-entry L2 LUT via 0x0500 type 4 (methods 0-7), 1 Hz aging (0x0A30), static/block flags, flush (0x0A35..0x0A38), port learn limits (0x0A20..0x0A2C, 0x08C8)"},
		FeatureRSTP:          {Status: StatusSupported, Notes: "MSTI 0 per-port states (0x0A00..0x0A01) with BPDU bypass; RMA 0x0800..0x0833 (incl. CDP/CSSTP/LLDP)"},
		FeatureLACP:          {Status: StatusSupported, Notes: "Static LAG groups (0x08D0, 4-port slices), 7-bit hash selector (0x08CF), LACP trap via RMA 0x0802"},
		FeatureIGMP:          {Status: StatusPartial, Notes: "Per-port IGMP/MLD trap/drop/flood (0x1C05..0x1C0C, 0x1CB0..0x1CB2), L2MC/IPMCv4 LUT, unknown MC behavior & flood masks (0x0890..0x0892, 0x08C9..0x08CD/0x08D5); no autonomous ASIC snooping"},
		FeatureRLDP:          {Status: StatusSupported, Notes: "1 Hz RLDP probes (0x18E0, 0x18E2..0x18E4, 0x18E8..0x18EA) and RLDP_LOOP_PMSK (0x18F1) detection"},
		FeatureSFPDDM:        {Status: StatusNotApplicable, Notes: "UTP copper family; no SFP+ I2C cages"},
		FeaturePoE:           {Status: StatusUnsupported, Notes: "External PSE controller unmodeled"},
		FeatureACL:           {Status: StatusUnsupported, Notes: "General hardware ACL engine unmodeled"},
		FeatureQoS:           {Status: StatusUnsupported, Notes: "QoS queues and storm control unmodeled"},
	}},
}
