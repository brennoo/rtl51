package rtl8367

import (
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.RegBackend16 = (*ASIC)(nil)

// Silicon chip identifiers and versions for the RTL8367C / RTL8370B family.
const (
	ChipIDRTL8367C  uint16 = chip.IDRTL8367C // 5 UTP ports (0..4), CPU port 7
	ChipIDRTL8370B  uint16 = chip.IDRTL8370B // 8 UTP ports (0..7), CPU port 10
	ChipVerDefault  uint16 = chip.ChipVerRTL8367Default
	ChipVerRTL8367S uint16 = 0x00A0
)

func modelForChip(chipID uint16) chip.ModelSpec {
	if chip.ModelRTL8367C.Matches(uint32(chipID)) {
		return chip.ModelRTL8367C
	}
	return chip.ModelRTL8370B
}

// NumChipPortsForChip returns the total number of chip ports (UTP + CPU) for chipID.
func NumChipPortsForChip(chipID uint16) uint8 {
	return modelForChip(chipID).NumChipPorts
}

// CPUPortForChip returns the switchcore chip port wired to the DW8051 NIC for chipID.
func CPUPortForChip(chipID uint16) uint8 {
	return modelForChip(chipID).CPUPort
}

// FrontPortMask returns the bitmask of physical front-panel chip ports for chipID.
func FrontPortMask(chipID uint16) uint16 {
	return modelForChip(chipID).FrontPortMask
}

// Core switchcore 16-bit register addresses and field definitions.
const (
	RegPort0MiscCfg           uint16 = 0x000E // PORT0_MISC_CFG + (port << 5)
	RegRateIngressBase        uint16 = 0x000F
	RateIngressStride         uint16 = 0x20
	RegRateIngressEnd         uint16 = 0x00EF
	RegQoSCtrl                uint16 = 0x0302
	RegRateEgressBase         uint16 = 0x038C
	RateEgressStride          uint16 = 2
	RegRateEgressEnd          uint16 = 0x039B
	RegTableAccessCtrl        uint16 = 0x0500
	RegTableAccessAddr        uint16 = 0x0501
	RegTableAccessStatus      uint16 = 0x0502
	RegTableWriteData0        uint16 = 0x0510
	RegTableReadData0         uint16 = 0x0520
	RegVLANPVIDCtrl0          uint16 = 0x0700
	RegVLANMemberCfgBase      uint16 = 0x0728
	RegVLANCtrl               uint16 = 0x07A8
	RegVLANIngress            uint16 = 0x07A9
	RegVLANAcceptFrameType0   uint16 = 0x07AA
	RegRMACtrl00              uint16 = 0x0800
	RegRMACtrlCDP             uint16 = 0x0830
	RegRMACtrlCSSTP           uint16 = 0x0831
	RegRMACtrlLLDP            uint16 = 0x0832
	RegRMALLDPEn              uint16 = 0x0833
	RegUnknUCFloodMask        uint16 = 0x0890
	RegUnknMCFloodMask        uint16 = 0x0891
	RegBCFloodMask            uint16 = 0x0892
	RegPortIsolationBase      uint16 = 0x08A2
	RegPortSecurityCtrl       uint16 = 0x08C8
	RegUnknIP4MCBehavior0     uint16 = 0x08C9
	RegUnknIP6MCBehavior0     uint16 = 0x08CB
	RegUnknL2MCBehavior0      uint16 = 0x08CD
	RegPortTrunkCtrl          uint16 = 0x08CF
	RegPortTrunkGroupMask     uint16 = 0x08D0
	RegUnknL2MCBehavior1      uint16 = 0x08D5
	RegQoSPriSelBase          uint16 = 0x0900
	RegQoSPriSelEnd           uint16 = 0x0903
	RegMirrorCtrl2            uint16 = 0x09DA
	RegMSTI0Ctrl0             uint16 = 0x0A00
	RegMSTI0Ctrl1             uint16 = 0x0A01
	RegLUTPort0LearnLimit     uint16 = 0x0A20
	RegLUTPort8LearnLimit     uint16 = 0x0A2A
	RegLUTCfg                 uint16 = 0x0A30
	RegL2FlushCtrl3           uint16 = 0x0A35
	RegL2FlushCtrl2           uint16 = 0x0A36
	RegL2FlushCtrl0           uint16 = 0x0A37
	RegL2FlushCtrl1           uint16 = 0x0A38
	RegMIBCounter0            uint16 = 0x1000
	RegMIBAddress             uint16 = 0x1004
	RegMIBCtrl0               uint16 = 0x1005
	RegIntrCtrl               uint16 = 0x1101
	RegIntrStatus             uint16 = 0x1102
	RegPortLinkDownInd        uint16 = 0x1106
	RegPortLinkUpInd          uint16 = 0x1107
	RegSWC0                   uint16 = 0x1200
	RegSwitchMAC0             uint16 = 0x1209
	RegSwitchMAC1             uint16 = 0x120A
	RegSwitchMAC2             uint16 = 0x120B
	RegCPUCtrl                uint16 = 0x121A
	CPUCtrlTagRXByteCountBit  uint16 = 1 << 7 // 0=72-byte min RX padding, 1=64-byte min RX padding
	RegMirrorCtrl             uint16 = 0x121C
	RegMirrorSrcMask          uint16 = 0x12FB
	RegChipID                 uint16 = 0x1300
	RegChipVer                uint16 = 0x1301
	RegChipReset              uint16 = 0x1322
	RegDW8051Rdy              uint16 = 0x1336
	RegPort0Status            uint16 = 0x1352 // PORT0_STATUS + port
	RegMagicID                uint16 = 0x13C2
	RegStormCtrlBase          uint16 = 0x1400
	RegStormCtrlEnd           uint16 = 0x14FF
	RegRLDPCtrl0              uint16 = 0x18E0
	RegRLDPRetryPeriodLoop    uint16 = 0x18E2
	RegRLDPRetryPeriodChk     uint16 = 0x18E3
	RegRLDPTxPortMask         uint16 = 0x18E4
	RegRLDPMagicNum0          uint16 = 0x18E8
	RegRLDPMagicNum1          uint16 = 0x18E9
	RegRLDPMagicNum2          uint16 = 0x18EA
	RegRLDPLoopPortMask       uint16 = 0x18F1
	RegNICRXRDRL              uint16 = 0x1A04
	RegNICRXRDRH              uint16 = 0x1A05
	RegNICTXASRL              uint16 = 0x1A08
	RegNICTXASRH              uint16 = 0x1A09
	RegNICRXCMDR              uint16 = 0x1A0C
	RegNICTXCMDR              uint16 = 0x1A0D
	RegNICIMS                 uint16 = 0x1A0E
	RegNICIMR                 uint16 = 0x1A0F
	RegNICTXBuffCtrlL         uint16 = 0x1A44
	RegNICTXBuffCtrlH         uint16 = 0x1A45
	RegNICRXBuffCtrlL         uint16 = 0x1A46
	RegNICRXBuffCtrlH         uint16 = 0x1A47
	RegNICCRXCPRL             uint16 = 0x1A50
	RegNICCRXCPRH             uint16 = 0x1A51
	RegNICCTXCPRL             uint16 = 0x1A52
	RegNICCTXCPRH             uint16 = 0x1A53
	RegNICSTXCURPKTRL         uint16 = 0x1A56
	RegNICSTXCURPKTRH         uint16 = 0x1A57
	RegIGMPPort0Ctrl          uint16 = 0x1C05
	RegIGMPMLDCfg3            uint16 = 0x1C15
	RegIGMPExtPort0Ctrl       uint16 = 0x1CB0
	RegGPHYOCPMSB0            uint16 = 0x1D15 // CPU_OCPADR[15:10] in bits [11:6]
	RegGPIOIn0                uint16 = 0x1D19 // GPIO input pins 0..15 (active-low reset button pulled high)
	RegGPIOIn1                uint16 = 0x1D1A // GPIO input pins 16..31
	RegGPIOIn2                uint16 = 0x1D1B // GPIO input pins 32..47
	RegGPIOIn3                uint16 = 0x1D1C // GPIO input pins 48..61
	RegIndrectAccessCtrl      uint16 = 0x1F00
	RegIndrectAccessStatus    uint16 = 0x1F01
	RegIndrectAccessAddr      uint16 = 0x1F02
	RegIndrectAccessWriteData uint16 = 0x1F03
	RegIndrectAccessReadData  uint16 = 0x1F04
)

// NIC interrupt bits in RegNICIMS (0x1A0E) and RegNICIMR (0x1A0F), and ring bound defaults/masks.
const (
	NICIntRXIS       uint16 = 0x0080
	NICIntRXIE       uint16 = 0x0080
	NICRXStopDefault uint16 = 0x01FF // 512 slots = 4 KB (0x0000..0x0FFF)
	NICTXStopDefault uint16 = 0x03FF // 512 TX slots = 4 KB (0x1000..0x1FFF)
	NICRXStopMask    uint16 = 0x07FF // 11-bit slot index: max 0x4000 bytes (matches SFR RX DMA 0x3FFF mask)
	NICTXStopMask    uint16 = 0x0FFF // 12-bit slot index: max 0x8000 bytes (matches SFR TX DMA 0x7FFF mask)
)

// RLDP control and default port-mask bits.
const (
	RLDPEnableBit     uint16 = 1 << 0
	RLDPTxMaskDefault uint16 = 0x07FF
)

// Indirect table controller, VLAN, RMA, trunk, IGMP, and port isolation bit definitions.
const (
	PortMiscCfgEgressModeShift        = 4
	PortMiscCfgEgressModeMask  uint16 = 0x0030
	PortMiscCfgSDefault        uint16 = 0x48B0
	IGMPPortCtrlSDefault       uint16 = 0x7C00
	IGMPPortCtrlIPMCEnBit      uint16 = 1 << 10
	IGMPMLDCfg3Default         uint16 = 0x0024
	SWC0SDefault               uint16 = 0x7FCB
	LUTCfgSDefault             uint16 = 0x020E
	MirrorCtrl2SDefault        uint16 = 0x0013

	TableCmdWrite    uint16 = 1 << 3
	TableTypeMask    uint16 = 0x0007
	TableTypeACLRule uint16 = 1
	TableTypeCVLAN   uint16 = 3
	TableTypeL2      uint16 = 4

	TableAccessMethodShift        = 4
	TableAccessMethodMask  uint16 = 0x0070
	TableAccessSPAShift           = 8
	TableAccessSPAMask     uint16 = 0x0F00

	LUTReadMethodMAC         uint8 = 0
	LUTReadMethodAddress     uint8 = 1
	LUTReadMethodNextAddress uint8 = 2
	LUTReadMethodNextL2UC    uint8 = 3
	LUTReadMethodNextL2MC    uint8 = 4
	LUTReadMethodNextL3MC    uint8 = 5
	LUTReadMethodNextL2L3MC  uint8 = 6
	LUTReadMethodNextL2UCSPA uint8 = 7

	TableStatusAddrLowMask uint16 = 0x07FF
	TableStatusAddr12Bit   uint16 = 1 << 11
	TableStatusHitBit      uint16 = 1 << 12
	TableStatusBusyBit     uint16 = 1 << 13
	TableStatusAddr11Bit   uint16 = 1 << 14

	L2Word3L3LookupBit  uint16 = 1 << 12
	L2Word3IVLBit       uint16 = 1 << 13
	L2Word3SPA3Bit      uint16 = 1 << 15
	L2Word4FIDShift            = 3
	L2Word4FIDMask      uint16 = 0x0078
	L2Word4SPALowShift         = 8
	L2Word4SPALowMask   uint16 = 0x0700
	L2Word4AgeShift            = 11
	L2Word4AgeMask      uint16 = 0x3800
	L2Word4StaticBit    uint16 = 1 << 14
	L2Word4SABlockBit   uint16 = 1 << 15
	L2Word5DABlockBit   uint16 = 1 << 0
	L2Word5NoSALearnBit uint16 = 1 << 5
	L2Word5ValidBit     uint16 = 1 << 6

	PortSecurityLearnOverActShift        = 4
	PortSecurityLearnOverActMask  uint16 = 0x0030

	LUTCfgAutoAgeDisableBit uint16 = 1 << 0
	LUTCfgLinkDownAgeoutBit uint16 = 1 << 3
	LUTCfgAgeTimerShift            = 4
	LUTCfgAgeTimerMask      uint16 = 0x0070
	LUTCfgAgeUnitShift             = 7
	LUTCfgAgeUnitMask       uint16 = 0x0180

	L2FlushModeMask uint16 = 0x0003
	L2FlushTypeBit  uint16 = 1 << 2

	LUTMaxEntries uint16 = 0x1040
	LUTSRAMSize          = 4096
	L2DefaultAge  uint8  = 6

	VLANCtrlEnableBit    uint16 = 1 << 0
	CVLANIVLBit          uint16 = 1 << 14
	PortIsolationDefault uint16 = 0x07FF
	FloodMaskDefault     uint16 = 0x07FF

	RMAPortIsoLeakyBit uint16 = 1 << 0
	RMAVLANLeakyBit    uint16 = 1 << 1
	RMAKeepFormatBit   uint16 = 1 << 2
	RMAOpShift                = 7
	RMAOpMask          uint16 = 0x0180
	RMALLDPEnBit       uint16 = 1 << 0
	RMATrapDefault     uint16 = 1 << RMAOpShift
	MSTI0Ctrl0Default  uint16 = 0xFFFF
	MSTI0Ctrl1Default  uint16 = 0x003F

	PortTrunkHashMask uint16 = 0x007F
)

// RegMIBCtrl0 (0x1005) control/status bits and per-port MIB SRAM word offsets (stride 0x7C).
const (
	MIBCtrl0BusyBit        uint16 = 1 << 0  // RO busy status
	MIBCtrl0ResetFlagBit   uint16 = 1 << 1  // RO reset-in-progress / read-error flag
	MIBCtrl0QMResetBit     uint16 = 1 << 10 // self-clearing QM global counter reset
	MIBCtrl0GlobalResetBit uint16 = 1 << 11 // self-clearing all-port MIB reset
	IntrLinkChangeBit      uint16 = 1 << 0

	mibMaxPorts   = 11
	maxFrontPorts = 8
	MIBPortStride = 0x7C // 124 16-bit words per port
	ethFCSLen     = 4

	MIBOffIfInOctets              = 0  // 4 words (64-bit)
	MIBOffIfInUcastPkts           = 16 // 2 words (32-bit)
	MIBOffEtherStatsDropEvents    = 18 // 2 words (32-bit)
	MIBOffIfInMulticastPkts       = 20 // 2 words (32-bit)
	MIBOffIfInBroadcastPkts       = 22 // 2 words (32-bit)
	MIBOffEtherStatsOctets        = 40 // 4 words (64-bit)
	MIBOffEtherStatsPkts64        = 48 // 2 words (32-bit)
	MIBOffEtherStatsPkts65to127   = 50 // 2 words (32-bit)
	MIBOffEtherStatsPkts128to255  = 52 // 2 words (32-bit)
	MIBOffEtherStatsPkts256to511  = 54 // 2 words (32-bit)
	MIBOffEtherStatsPkts512to1023 = 56 // 2 words (32-bit)
	MIBOffEtherStatsPkts1024toMax = 58 // 2 words (32-bit)
	MIBOffIfOutOctets             = 60 // 4 words (64-bit)
	MIBOffIfOutDiscards           = 78 // 2 words (32-bit)
	MIBOffDot1dTpPortInDiscards   = 80 // 2 words (32-bit)
	MIBOffIfOutUcastPkts          = 82 // 2 words (32-bit)
	MIBOffIfOutMulticastPkts      = 84 // 2 words (32-bit)
	MIBOffIfOutBroadcastPkts      = 86 // 2 words (32-bit)
)

// RegChipReset (0x1322) self-clearing software reset bits.
const (
	ChipResetBit   uint16 = 1 << 0 // full chip reset
	SwitchResetBit uint16 = 1 << 1 // switchcore reset without rebooting DW8051
	DW8051ResetBit uint16 = 1 << 4 // DW8051_RST_MASK
	NICResetBit    uint16 = 1 << 5 // NIC-only reset (preserves 0x1A44..0x1A47 bounds)
)

// RegDW8051Rdy (0x1336) clock strap default and unlock key (0x13C2).
const (
	DW8051RdyDefault uint16 = 0x0041 // (val>>4)&7 == 4 -> 62.5 MHz
	MagicIDUnlock    uint16 = 0x0249 // RTL8367C_REG_MAGIC_ID unlock value
	clocksPerCycle          = 4      // DW8051 fixed 4-clock instruction cycle
)

// RegPort0Status (0x1352 + port) link status fields.
const (
	PortStatusSpeedMask  uint16 = 0x0003 // bits [1:0]: 0=10M, 1=100M, 2=1G
	PortStatusSpeed10M   uint16 = 0
	PortStatusSpeed100M  uint16 = 1
	PortStatusSpeed1000M uint16 = 2
	PortStatusDuplexBit  uint16 = 1 << 2 // bit 2
	PortStatusLinkBit    uint16 = 1 << 4 // bit 4 (bit 3 reserved)
	PortStatusRXPauseBit uint16 = 1 << 5 // bit 5
	PortStatusTXPauseBit uint16 = 1 << 6 // bit 6
	PortStatusNWayBit    uint16 = 1 << 7 // bit 7
)

// GPHY OCP direct window (0x2000..0x2FFF), indirect bridge (0x1D15, 0x1F00..0x1F04), and OCP addresses.
const (
	GPHYOCPMSB0Mask       uint16 = 0x0FC0 // bits [11:6] hold indirect OCP addr [15:10]
	GPHYOCPMSB0DirectMask uint16 = 0x003F // bits [5:0] hold direct OCP addr [15:10]
	GPHYOCPMSB0Default    uint16 = 0x0A69 // default prefix 0xA400 on both windows
	GPHYDirectBase        uint16 = 0x2000
	GPHYDirectEnd         uint16 = 0x2FFF

	IndrectAccessCmdBit     uint16 = 1 << 0
	IndrectAccessRWBit      uint16 = 1 << 1 // 1=write, 0=read
	IndrectAccessPHYBase    uint16 = 0x2000
	IndrectAccessOCP9_6Mask uint16 = 0x0F00
	IndrectAccessPHYNumMask uint16 = 0x00E0
	IndrectAccessOCP5_1Mask uint16 = 0x001F

	OCPMIIBMCR      uint16 = 0xA400
	OCPMIIBMSR      uint16 = 0xA402
	OCPMIIPHYID1    uint16 = 0xA404 // MII PHYID1 (0x001C)
	OCPMIIPHYID2    uint16 = 0xA406 // MII PHYID2 (0xC942)
	OCPMIIANAR      uint16 = 0xA408
	OCPMIIGBCR      uint16 = 0xA412
	OCPPHYStatus    uint16 = 0xA420 // PHY status (3 = LAN_ON)
	OCPRTCTCtrl     uint16 = 0xA422
	OCPRTCTSRAMAddr uint16 = 0xA436
	OCPRTCTSRAMData uint16 = 0xA438

	OCPPatchStatus   uint16 = 0xB800
	OCPPatchReadyBit uint16 = 1 << 6 // 0x0040
	OCPPatchCtrl     uint16 = 0xB820
	OCPPatchReqBit   uint16 = 1 << 4 // 0x0010
)

// SystemClockHzFromStrap decodes the DW8051 clock frequency in Hz from RegDW8051Rdy (0x1336).
func SystemClockHzFromStrap(reg1336 uint16) uint64 {
	switch (reg1336 >> 4) & 0x7 {
	case 0:
		return 200_000_000
	case 1:
		return 125_000_000
	case 2:
		return 100_000_000
	case 4:
		return 62_500_000
	default:
		// Strap 5 and reserved encodings (3, 6, 7) select 20.8 MHz.
		return 20_800_000
	}
}

// CyclesPerSecondFromStrap converts the RegDW8051Rdy (0x1336) strap value to DW8051 instruction cycles/s.
func CyclesPerSecondFromStrap(reg1336 uint16) uint64 {
	return SystemClockHzFromStrap(reg1336) / clocksPerCycle
}

// ASIC models the RTL8367C / RTL8370B 16-bit switchcore register file and indirect GPHY OCP bridge.
type ASIC struct {
	chipID        uint16
	cpuPort       uint8
	frontPortMask uint16

	Regs        [0x10000]uint16
	CVLAN       [4096][4]uint16
	L2Table     [LUTSRAMSize][6]uint16
	PHYOCP      map[uint32]uint16 // key: (phy << 16) | ocpAddr
	PHYRTCTSRAM map[uint32]uint16 // key: (phy << 16) | sramAddr
	MIB         [mibMaxPorts][MIBPortStride]uint16

	highestL2Idx       int
	l2PortLearnCnt     [mibMaxPorts]uint16
	portPeerSpeed      [mibMaxPorts]soc.PortSpeed
	attachedMask       uint16
	portAdminDisabled  uint16
	bmsrLinkLatchedLow uint8
	cyclesPerSecond    atomic.Uint64

	cpu         *mcs51.CPU
	tracer      atomic.Pointer[soc.Tracer]
	unsupported soc.UnsupportedReporter

	OnRegRead     func(reg uint16) (uint16, bool)
	OnRegWrite    func(reg uint16, val uint16)
	OnNICReset    func()
	OnSwitchReset func()
	OnSoftReset   func()
}

// SetTracer attaches an optional Tracer for switchcore register events.
func (a *ASIC) SetTracer(t *soc.Tracer) {
	a.tracer.Store(t)
}

// Tracer returns the currently attached switchcore Tracer.
func (a *ASIC) Tracer() *soc.Tracer {
	return a.tracer.Load()
}

const (
	maxPHYOCPEntries      = 4096
	maxPHYRTCTSRAMEntries = 4096
)

const (
	regFlagModeled uint8 = 1 << iota
	regFlagRO
	regFlagW1C
)

var rtl8367RegAccess = func() [65536]uint8 {
	var access [65536]uint8
	mark := func(flags uint8, regs ...uint16) {
		for _, r := range regs {
			access[r] |= flags
		}
	}
	markRange := func(flags uint8, start, end uint16) {
		for r := uint32(start); r <= uint32(end); r++ {
			access[r] |= flags
		}
	}
	mark(regFlagModeled|regFlagRO,
		RegTableAccessStatus,
		RegChipID, RegChipVer,
		RegRLDPLoopPortMask,
		RegNICRXRDRL, RegNICRXRDRH, RegNICTXASRL, RegNICTXASRH,
		RegNICCRXCPRL, RegNICCRXCPRH, RegNICCTXCPRL, RegNICCTXCPRH,
		RegNICSTXCURPKTRL, RegNICSTXCURPKTRH,
		RegGPIOIn0, RegGPIOIn1, RegGPIOIn2, RegGPIOIn3,
		RegIndrectAccessStatus, RegIndrectAccessReadData,
	)
	markRange(regFlagModeled|regFlagRO, RegTableReadData0, RegTableReadData0+9)
	markRange(regFlagModeled|regFlagRO, RegMIBCounter0, RegMIBCounter0+3)
	markRange(regFlagModeled|regFlagRO, RegPort0Status, RegPort0Status+mibMaxPorts-1)
	mark(regFlagModeled|regFlagW1C,
		RegIntrStatus, RegPortLinkDownInd, RegPortLinkUpInd, RegNICIMS,
	)
	mark(regFlagModeled,
		RegTableAccessCtrl, RegTableAccessAddr,
		RegVLANCtrl, RegVLANIngress,
		RegRMACtrlCDP, RegRMACtrlCSSTP, RegRMACtrlLLDP, RegRMALLDPEn,
		RegUnknUCFloodMask, RegUnknMCFloodMask, RegBCFloodMask,
		RegPortSecurityCtrl,
		RegUnknIP4MCBehavior0, RegUnknIP4MCBehavior0+1,
		RegUnknIP6MCBehavior0, RegUnknIP6MCBehavior0+1,
		RegUnknL2MCBehavior0, RegUnknL2MCBehavior1,
		RegPortTrunkCtrl, RegPortTrunkGroupMask,
		RegMSTI0Ctrl0, RegMSTI0Ctrl1,
		RegLUTCfg,
		RegL2FlushCtrl3, RegL2FlushCtrl2, RegL2FlushCtrl0, RegL2FlushCtrl1,
		RegMIBAddress, RegMIBCtrl0,
		RegIntrCtrl,
		RegSwitchMAC0, RegSwitchMAC1, RegSwitchMAC2,
		RegCPUCtrl, RegMirrorCtrl, RegMirrorSrcMask,
		RegChipReset, RegDW8051Rdy, RegMagicID,
		RegRLDPCtrl0, RegRLDPRetryPeriodLoop, RegRLDPRetryPeriodChk, RegRLDPTxPortMask,
		RegRLDPMagicNum0, RegRLDPMagicNum1, RegRLDPMagicNum2,
		RegNICRXCMDR, RegNICTXCMDR, RegNICIMR,
		RegNICTXBuffCtrlL, RegNICTXBuffCtrlH, RegNICRXBuffCtrlL, RegNICRXBuffCtrlH,
		RegIGMPMLDCfg3,
		RegGPHYOCPMSB0,
		RegIndrectAccessCtrl, RegIndrectAccessAddr, RegIndrectAccessWriteData,
	)
	for p := range uint16(mibMaxPorts) {
		access[RegPort0MiscCfg+(p<<5)] |= regFlagModeled
	}
	markRange(regFlagModeled, RegTableWriteData0, RegTableWriteData0+5)
	markRange(regFlagModeled, RegVLANPVIDCtrl0, RegVLANPVIDCtrl0+5)
	markRange(regFlagModeled, RegVLANMemberCfgBase, RegVLANMemberCfgBase+4*32-1)
	markRange(regFlagModeled, RegVLANAcceptFrameType0, RegVLANAcceptFrameType0+1)
	for xx := range uint8(0x30) {
		if r, ok := RMARegForIndex(xx); ok {
			access[r] |= regFlagModeled
		}
	}
	markRange(regFlagModeled, RegPortIsolationBase, RegPortIsolationBase+mibMaxPorts-1)
	markRange(regFlagModeled, RegLUTPort0LearnLimit, RegLUTPort0LearnLimit+7)
	markRange(regFlagModeled, RegLUTPort8LearnLimit, RegLUTPort8LearnLimit+2)
	markRange(regFlagModeled, RegIGMPPort0Ctrl, RegIGMPPort0Ctrl+7)
	markRange(regFlagModeled, RegIGMPExtPort0Ctrl, RegIGMPExtPort0Ctrl+2)
	markRange(regFlagModeled, GPHYDirectBase, GPHYDirectEnd)
	return access
}()

func isRegReadOnly(reg uint16) bool {
	return rtl8367RegAccess[reg]&regFlagRO != 0
}

func isRegModeled(reg uint16) bool {
	return rtl8367RegAccess[reg]&regFlagModeled != 0
}

var rtl8367UnsupportedRegRules = []soc.UnsupportedRegRule{
	{
		Subsystem:    "rtl8367-qos",
		KeyPrefix:    "qos-",
		Start:        RegQoSCtrl,
		End:          RegQoSCtrl,
		BenignValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-qos",
		KeyPrefix:    "qos-",
		Start:        RegQoSPriSelBase,
		End:          RegQoSPriSelEnd,
		BenignValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-storm",
		KeyPrefix:    "storm-",
		Start:        RegStormCtrlBase,
		End:          RegStormCtrlEnd,
		BenignValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        RegRateIngressBase,
		End:          RegRateIngressEnd,
		Stride:       RateIngressStride,
		BenignValues: []uint32{0xFFFF},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        RegRateIngressBase + 1,
		End:          RegRateIngressEnd + 1,
		Stride:       RateIngressStride,
		BenignValues: []uint32{0, 1},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        RegRateEgressBase,
		End:          RegRateEgressEnd,
		Stride:       RateEgressStride,
		BenignValues: []uint32{0xFFFF},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        RegRateEgressBase + 1,
		End:          RegRateEgressEnd + 1,
		Stride:       RateEgressStride,
		BenignValues: []uint32{0, 1},
	},
	{
		Subsystem:    "rtl8367-mirror",
		KeyPrefix:    "mirror-",
		Start:        RegMirrorCtrl2,
		End:          RegMirrorCtrl2,
		BenignValues: []uint32{0, uint32(MirrorCtrl2SDefault)},
	},
	{
		Subsystem:    "rtl8367-swc",
		KeyPrefix:    "swc-",
		Start:        RegSWC0,
		End:          RegSWC0,
		BenignValues: []uint32{0, uint32(SWC0SDefault)},
	},
}

// Unsupported returns the attached UnsupportedReporter, if any.
func (a *ASIC) Unsupported() soc.UnsupportedReporter {
	return a.unsupported
}

// NewASIC initializes a 16-bit switchcore ASIC for chipID, normalizing unrecognized IDs to ChipIDRTL8370B.
func NewASIC(chipID uint16) *ASIC {
	if chipID != ChipIDRTL8367C {
		chipID = ChipIDRTL8370B
	}
	model := modelForChip(chipID)
	a := &ASIC{
		chipID:        chipID,
		cpuPort:       model.CPUPort,
		frontPortMask: model.FrontPortMask,
		PHYOCP:        make(map[uint32]uint16),
		PHYRTCTSRAM:   make(map[uint32]uint16),
	}
	a.initDefaults()
	return a
}

// ChipID returns the configured silicon chip ID (ChipIDRTL8367C or ChipIDRTL8370B).
func (a *ASIC) ChipID() uint16 {
	return a.chipID
}

// CyclesPerSecond returns the current DW8051 instruction cycle rate derived from RegDW8051Rdy (0x1336).
func (a *ASIC) CyclesPerSecond() uint64 {
	return a.cyclesPerSecond.Load()
}

// Reset restores volatile switchcore and GPHY OCP registers to power-on defaults while preserving
// chip identity, port attachments, simulated link speeds, and registered callbacks.
func (a *ASIC) Reset() {
	clear(a.Regs[:])
	clear(a.CVLAN[:])
	a.ResetL2Table()
	clear(a.PHYOCP)
	clear(a.PHYRTCTSRAM)
	clear(a.MIB[:])
	a.portAdminDisabled = 0
	a.initDefaults()
	a.refreshAllFrontPorts()
	a.Regs[RegIntrStatus] = 0
	a.Regs[RegPortLinkDownInd] = 0
	a.Regs[RegPortLinkUpInd] = 0
}

func (a *ASIC) initDefaults() {
	a.Regs[RegDW8051Rdy] = DW8051RdyDefault
	a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(DW8051RdyDefault))
	a.Regs[RegGPHYOCPMSB0] = GPHYOCPMSB0Default
	a.Regs[RegGPIOIn0] = 0xFFFF
	a.Regs[RegGPIOIn1] = 0xFFFF
	a.Regs[RegGPIOIn2] = 0xFFFF
	a.Regs[RegGPIOIn3] = 0xFFFF
	for p := range uint8(mibMaxPorts) {
		a.Regs[RegPortIsolationBase+uint16(p)] = PortIsolationDefault
		a.Regs[PortLearnLimitReg(p)] = LUTMaxEntries
	}
	a.Regs[RegRMACtrl00] = RMATrapDefault
	a.Regs[RegMSTI0Ctrl0] = MSTI0Ctrl0Default
	a.Regs[RegMSTI0Ctrl1] = MSTI0Ctrl1Default
	a.Regs[RegUnknUCFloodMask] = FloodMaskDefault
	a.Regs[RegUnknMCFloodMask] = FloodMaskDefault
	a.Regs[RegBCFloodMask] = FloodMaskDefault
	a.Regs[RegRLDPTxPortMask] = RLDPTxMaskDefault
	a.Regs[RegNICRXBuffCtrlL] = NICRXStopDefault & 0xFF
	a.Regs[RegNICRXBuffCtrlH] = NICRXStopDefault >> 8
	a.Regs[RegNICTXBuffCtrlL] = NICTXStopDefault & 0xFF
	a.Regs[RegNICTXBuffCtrlH] = NICTXStopDefault >> 8

	a.Regs[RegPort0Status+uint16(a.cpuPort)] = PortStatusSpeed1000M | PortStatusDuplexBit | PortStatusLinkBit
	for p := range uint16(maxFrontPorts) {
		a.Regs[RegRateIngressBase+(p<<5)] = 0xFFFF
		a.Regs[RegRateIngressBase+(p<<5)+1] = 0x0001
		a.Regs[RegRateEgressBase+(p<<1)] = 0xFFFF
		a.Regs[RegRateEgressBase+(p<<1)+1] = 0x0001
	}
	if a.chipID == ChipIDRTL8367C {
		// Power-on defaults probed on physical RTL8367S silicon (0x6367 rev 0x00A0).
		for p := range uint16(8) {
			a.Regs[RegPort0MiscCfg+(p<<5)] = PortMiscCfgSDefault
			a.Regs[RegIGMPPort0Ctrl+p] = IGMPPortCtrlSDefault
		}
		a.Regs[RegIGMPMLDCfg3] = IGMPMLDCfg3Default
		a.Regs[RegSWC0] = SWC0SDefault
		a.Regs[RegLUTCfg] = LUTCfgSDefault
		a.Regs[RegMirrorCtrl2] = MirrorCtrl2SDefault
	}
	a.bmsrLinkLatchedLow = 0xFF

	for phy := range uint8(maxFrontPorts) {
		a.initPHYDefaults(phy)
	}
}

// AttachSFRs wires the split 16-bit indirect switchcore SFR bus (0xA0..0xA7) onto cpu.
func (a *ASIC) AttachSFRs(cpu *mcs51.CPU) {
	a.cpu = cpu
	soc.AttachSplitRegBus16(cpu, a)
}

// ReadReg16 reads a 16-bit switchcore register.
func (a *ASIC) ReadReg16(reg uint16) uint16 {
	if a.OnRegRead != nil {
		if v, ok := a.OnRegRead(reg); ok {
			return v
		}
	}
	if a.unsupported != nil && !isRegModeled(reg) {
		soc.ReportUnsupportedRegRead(a.unsupported, rtl8367UnsupportedRegRules, "rtl8367-reg", reg, a.cpu)
	}
	if reg >= GPHYDirectBase && reg <= GPHYDirectEnd {
		phy, ocpAddr := a.decodeDirectPHYAddr(reg)
		return a.readPHYOCP(phy, ocpAddr)
	}
	switch reg {
	case RegChipID:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			return a.chipID
		}
	case RegChipVer:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			if a.chipID == ChipIDRTL8367C {
				return ChipVerRTL8367S
			}
			return ChipVerDefault
		}
	case RegIndrectAccessStatus, RegMIBCtrl0:
		return 0
	}
	return a.Regs[reg]
}

// WriteReg16 writes a 16-bit switchcore register and runs reset/clock/OCP/MIB handlers.
func (a *ASIC) WriteReg16(reg uint16, val uint16) {
	flags := rtl8367RegAccess[reg]
	if flags&regFlagRO != 0 {
		return
	}
	if flags&regFlagW1C != 0 {
		a.Regs[reg] &^= val
		if a.OnRegWrite != nil {
			a.OnRegWrite(reg, val)
		}
		return
	}
	switch {
	case reg >= GPHYDirectBase && reg <= GPHYDirectEnd:
		phy, ocpAddr := a.decodeDirectPHYAddr(reg)
		a.writePHYOCP(phy, ocpAddr, val)
	case reg == RegChipReset:
		a.Regs[RegChipReset] = val &^ (ChipResetBit | SwitchResetBit | DW8051ResetBit | NICResetBit)
		if val&(ChipResetBit|DW8051ResetBit) != 0 {
			if a.OnSoftReset != nil {
				a.OnSoftReset()
			} else {
				a.Reset()
				if a.OnSwitchReset != nil {
					a.OnSwitchReset()
				}
			}
			return
		}
		if val&SwitchResetBit != 0 {
			a.Reset()
			if a.OnSwitchReset != nil {
				a.OnSwitchReset()
			}
			a.emitResetTrace("switch-reset")
		} else if val&NICResetBit != 0 {
			a.Regs[RegNICIMS] = 0
			if a.OnNICReset != nil {
				a.OnNICReset()
			}
			a.emitResetTrace("nic-reset")
		}
	case reg == RegDW8051Rdy:
		a.Regs[RegDW8051Rdy] = val
		a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(val))
	case reg == RegMIBAddress:
		a.Regs[RegMIBAddress] = val
		base := uint32(val) * 4
		for i := range 4 {
			a.Regs[RegMIBCounter0+uint16(i)] = a.mibWord(base + uint32(i))
		}
	case reg == RegMIBCtrl0:
		a.Regs[RegMIBCtrl0] = 0
		a.resetMIBs(val)
	case reg == RegTableAccessCtrl:
		a.Regs[RegTableAccessCtrl] = val
		a.execTableAccess(val)
	case reg == RegL2FlushCtrl2:
		a.Regs[RegL2FlushCtrl2] = 0
		if val&0x00FF != 0 {
			a.flushL2FromRegs(val & 0x00FF)
		}
	case reg == RegL2FlushCtrl3:
		a.Regs[RegL2FlushCtrl3] = 0
		if val&0x0007 != 0 {
			a.flushL2FromRegs((val & 0x0007) << 8)
		}
	case reg == RegIndrectAccessCtrl:
		if val&IndrectAccessCmdBit != 0 {
			a.Regs[RegIndrectAccessCtrl] = 0
			a.Regs[RegIndrectAccessStatus] = 0
			a.execIndirectPHY(val)
		} else {
			a.Regs[RegIndrectAccessCtrl] = val
		}
	default:
		a.Regs[reg] = val
		if a.unsupported != nil && flags&regFlagModeled == 0 {
			soc.ReportUnsupportedRegWrite(a.unsupported, rtl8367UnsupportedRegRules, "rtl8367-reg", reg, uint32(val), 4, a.cpu)
		}
	}

	if a.OnRegWrite != nil {
		a.OnRegWrite(reg, val)
	}
}

// MirrorConfig returns the RTL8367 mirror destination port and RX/TX source port masks
// from MIRROR_CTRL (0x121C) and MIRROR_CTRL3 (0x12FB).
func (a *ASIC) MirrorConfig() (dstPort uint8, rxMask, txMask uint16) {
	ctrl := a.Regs[RegMirrorCtrl]
	src := a.Regs[RegMirrorSrcMask] & a.frontPortMask
	if ctrl&0x0200 != 0 {
		rxMask = src
	}
	if ctrl&0x0400 != 0 {
		txMask = src
	}
	dstPort = uint8((ctrl >> 4) & 0x000F)
	return dstPort, rxMask, txMask
}

// SwitchMAC returns the MAC programmed via RTL8367 switch MAC registers 0x1209..0x120B, if non-zero.
func (a *ASIC) SwitchMAC() ([6]byte, bool) {
	w0 := a.Regs[RegSwitchMAC0]
	w1 := a.Regs[RegSwitchMAC1]
	w2 := a.Regs[RegSwitchMAC2]
	if (w0 | w1 | w2) == 0 {
		return [6]byte{}, false
	}
	return decodeWords6(w0, w1, w2), true
}

func (a *ASIC) emitResetTrace(op string) {
	if tr := a.Tracer(); tr.Enabled(soc.TraceReset) {
		tr.EmitCPU(soc.TraceReset, a.cpu, soc.TraceEvent{
			Op:     op,
			Target: "rtl8367",
			Detail: "reg=0x1322",
		})
	}
}

func (a *ASIC) execIndirectPHY(ctrl uint16) {
	addrReg := a.Regs[RegIndrectAccessAddr]
	phy := uint8((addrReg & IndrectAccessPHYNumMask) >> 5)
	ocpAddr := ((a.Regs[RegGPHYOCPMSB0] & GPHYOCPMSB0Mask) << 4) |
		((addrReg & IndrectAccessOCP9_6Mask) >> 2) |
		((addrReg & IndrectAccessOCP5_1Mask) << 1)

	if ctrl&IndrectAccessRWBit != 0 {
		a.writePHYOCP(phy, ocpAddr, a.Regs[RegIndrectAccessWriteData])
		return
	}
	a.Regs[RegIndrectAccessReadData] = a.readPHYOCP(phy, ocpAddr)
}

func (a *ASIC) mibWord(idx uint32) uint16 {
	port := idx / MIBPortStride
	off := idx % MIBPortStride
	if port >= mibMaxPorts {
		return 0
	}
	return a.MIB[port][off]
}

func (a *ASIC) resetMIBs(ctrl uint16) {
	if ctrl&MIBCtrl0GlobalResetBit != 0 {
		clear(a.MIB[:])
		return
	}
	for p := range uint8(maxFrontPorts) {
		if (ctrl>>(2+p))&1 != 0 {
			clear(a.MIB[p][:])
		}
	}
	for p := range uint8(mibMaxPorts - maxFrontPorts) {
		if (ctrl>>(13+p))&1 != 0 {
			clear(a.MIB[maxFrontPorts+p][:])
		}
	}
}

func (a *ASIC) addMIB32(port uint8, wordOff int, delta uint32) {
	v := uint32(a.MIB[port][wordOff]) | (uint32(a.MIB[port][wordOff+1]) << 16)
	v += delta
	a.MIB[port][wordOff] = uint16(v)
	a.MIB[port][wordOff+1] = uint16(v >> 16)
}

func (a *ASIC) addMIB64(port uint8, wordOff int, delta uint64) {
	v := uint64(a.MIB[port][wordOff]) |
		(uint64(a.MIB[port][wordOff+1]) << 16) |
		(uint64(a.MIB[port][wordOff+2]) << 32) |
		(uint64(a.MIB[port][wordOff+3]) << 48)
	v += delta
	a.MIB[port][wordOff] = uint16(v)
	a.MIB[port][wordOff+1] = uint16(v >> 16)
	a.MIB[port][wordOff+2] = uint16(v >> 32)
	a.MIB[port][wordOff+3] = uint16(v >> 48)
}

// CountRX updates per-port ingress byte, unicast/multicast/broadcast packet, and RMON size MIB counters.
func (a *ASIC) CountRX(port uint8, frame []byte) {
	if port >= mibMaxPorts || len(frame) < 6 {
		return
	}
	wireLen := uint64(len(frame) + ethFCSLen)
	a.addMIB64(port, MIBOffIfInOctets, wireLen)
	a.addMIB64(port, MIBOffEtherStatsOctets, wireLen)

	da := [6]byte(frame[:6])
	switch {
	case fabric.IsBroadcastMAC(da):
		a.addMIB32(port, MIBOffIfInBroadcastPkts, 1)
	case fabric.IsMulticastMAC(da):
		a.addMIB32(port, MIBOffIfInMulticastPkts, 1)
	default:
		a.addMIB32(port, MIBOffIfInUcastPkts, 1)
	}

	var bucketOff int
	switch {
	case wireLen <= 64:
		bucketOff = MIBOffEtherStatsPkts64
	case wireLen <= 127:
		bucketOff = MIBOffEtherStatsPkts65to127
	case wireLen <= 255:
		bucketOff = MIBOffEtherStatsPkts128to255
	case wireLen <= 511:
		bucketOff = MIBOffEtherStatsPkts256to511
	case wireLen <= 1023:
		bucketOff = MIBOffEtherStatsPkts512to1023
	default:
		bucketOff = MIBOffEtherStatsPkts1024toMax
	}
	a.addMIB32(port, bucketOff, 1)
}

// CountTX updates per-port egress byte and unicast/multicast/broadcast packet MIB counters.
func (a *ASIC) CountTX(port uint8, frame []byte) {
	if port >= mibMaxPorts || len(frame) < 6 {
		return
	}
	a.addMIB64(port, MIBOffIfOutOctets, uint64(len(frame)+ethFCSLen))

	da := [6]byte(frame[:6])
	switch {
	case fabric.IsBroadcastMAC(da):
		a.addMIB32(port, MIBOffIfOutBroadcastPkts, 1)
	case fabric.IsMulticastMAC(da):
		a.addMIB32(port, MIBOffIfOutMulticastPkts, 1)
	default:
		a.addMIB32(port, MIBOffIfOutUcastPkts, 1)
	}
}

// CountRXDrop increments ingress drop MIB counters for port.
func (a *ASIC) CountRXDrop(port uint8) {
	if port >= mibMaxPorts {
		return
	}
	a.addMIB32(port, MIBOffEtherStatsDropEvents, 1)
	a.addMIB32(port, MIBOffDot1dTpPortInDiscards, 1)
}

// CountInDiscard increments dot1dTpPortInDiscards when L2 switching drops an ingress frame.
func (a *ASIC) CountInDiscard(port uint8) {
	if port < mibMaxPorts {
		a.addMIB32(port, MIBOffDot1dTpPortInDiscards, 1)
	}
}

// CountTXDrop increments egress discard MIB counters for port.
func (a *ASIC) CountTXDrop(port uint8) {
	if port >= mibMaxPorts {
		return
	}
	a.addMIB32(port, MIBOffIfOutDiscards, 1)
}

// ReadMIB32 latches the 4-word MIB SRAM block via RegMIBAddress and returns the 32-bit counter at wordOff.
func (a *ASIC) ReadMIB32(port uint8, wordOff int) uint32 {
	mibOff := int(port)*MIBPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	base := mibOff & 3
	lo := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base)))
	hi := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base+1)))
	return (hi << 16) | lo
}

// ReadMIB64 latches the 4-word MIB SRAM block via RegMIBAddress and returns the 64-bit counter at wordOff.
func (a *ASIC) ReadMIB64(port uint8, wordOff int) uint64 {
	mibOff := int(port)*MIBPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	var v uint64
	for i := range 4 {
		v |= uint64(a.ReadReg16(RegMIBCounter0+uint16(i))) << (16 * i)
	}
	return v
}

// EX0Pending reports whether an enabled RTL8367 switchcore interrupt is asserting int0_n.
func (a *ASIC) EX0Pending() bool {
	return (a.Regs[RegIntrStatus] & a.Regs[RegIntrCtrl]) != 0
}

// PumpEX0IRQ drives cpu's EX0 (int0_n / TCON.1 IE0) from EX0Pending and emits TraceIRQ events on transitions.
func (a *ASIC) PumpEX0IRQ(cpu *mcs51.CPU) {
	if cpu == nil {
		return
	}
	if pending := a.EX0Pending(); pending != cpu.INT0Low() {
		soc.PumpEX0IRQ(cpu, pending, a.tracer.Load(), "rtl8367-link")
	}
}
