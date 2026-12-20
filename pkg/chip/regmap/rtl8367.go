package regmap

// Core RTL8367C / RTL8370B 16-bit switchcore register addresses.
const (
	RTL8367RegPort0MiscCfg           uint16 = 0x000E
	RTL8367RegRateIngressBase        uint16 = 0x000F
	RTL8367RateIngressStride         uint16 = 0x20
	RTL8367RegRateIngressEnd         uint16 = 0x00EF
	RTL8367RegQoSCtrl                uint16 = 0x0302
	RTL8367RegRateEgressBase         uint16 = 0x038C
	RTL8367RateEgressStride          uint16 = 2
	RTL8367RegRateEgressEnd          uint16 = 0x039B
	RTL8367RegTableAccessCtrl        uint16 = 0x0500
	RTL8367RegTableAccessAddr        uint16 = 0x0501
	RTL8367RegTableAccessStatus      uint16 = 0x0502
	RTL8367RegTableWriteData0        uint16 = 0x0510
	RTL8367RegTableReadData0         uint16 = 0x0520
	RTL8367RegVLANPVIDCtrl0          uint16 = 0x0700
	RTL8367RegVLANMemberCfgBase      uint16 = 0x0728
	RTL8367RegVLANCtrl               uint16 = 0x07A8
	RTL8367RegVLANIngress            uint16 = 0x07A9
	RTL8367RegVLANAcceptFrameType0   uint16 = 0x07AA
	RTL8367RegVLANAcceptFrameType1   uint16 = 0x07AB
	RTL8367RegRMACtrl00              uint16 = 0x0800
	RTL8367RegRMACtrlCDP             uint16 = 0x0830
	RTL8367RegRMACtrlCSSTP           uint16 = 0x0831
	RTL8367RegRMACtrlLLDP            uint16 = 0x0832
	RTL8367RegRMALLDPEn              uint16 = 0x0833
	RTL8367RegUnknUCFloodMask        uint16 = 0x0890
	RTL8367RegUnknMCFloodMask        uint16 = 0x0891
	RTL8367RegBCFloodMask            uint16 = 0x0892
	RTL8367RegPortIsolationBase      uint16 = 0x08A2
	RTL8367RegPortSecurityCtrl       uint16 = 0x08C8
	RTL8367RegUnknIP4MCBehavior0     uint16 = 0x08C9
	RTL8367RegUnknIP4MCBehavior1     uint16 = 0x08CA
	RTL8367RegUnknIP6MCBehavior0     uint16 = 0x08CB
	RTL8367RegUnknIP6MCBehavior1     uint16 = 0x08CC
	RTL8367RegUnknL2MCBehavior0      uint16 = 0x08CD
	RTL8367RegPortTrunkCtrl          uint16 = 0x08CF
	RTL8367RegPortTrunkGroupMask     uint16 = 0x08D0
	RTL8367RegUnknL2MCBehavior1      uint16 = 0x08D5
	RTL8367RegQoSPriSelBase          uint16 = 0x0900
	RTL8367RegQoSPriSelEnd           uint16 = 0x0903
	RTL8367RegMirrorCtrl2            uint16 = 0x09DA
	RTL8367RegMSTI0Ctrl0             uint16 = 0x0A00
	RTL8367RegMSTI0Ctrl1             uint16 = 0x0A01
	RTL8367RegLUTPort0LearnLimit     uint16 = 0x0A20
	RTL8367RegLUTPort8LearnLimit     uint16 = 0x0A2A
	RTL8367RegLUTCfg                 uint16 = 0x0A30
	RTL8367RegL2FlushCtrl3           uint16 = 0x0A35
	RTL8367RegL2FlushCtrl2           uint16 = 0x0A36
	RTL8367RegL2FlushCtrl0           uint16 = 0x0A37
	RTL8367RegL2FlushCtrl1           uint16 = 0x0A38
	RTL8367RegMIBCounter0            uint16 = 0x1000
	RTL8367RegMIBCounter1            uint16 = 0x1001
	RTL8367RegMIBCounter2            uint16 = 0x1002
	RTL8367RegMIBCounter3            uint16 = 0x1003
	RTL8367RegMIBAddress             uint16 = 0x1004
	RTL8367RegMIBCtrl0               uint16 = 0x1005
	RTL8367RegIntrPolarity           uint16 = 0x1100
	RTL8367RegIntrCtrl               uint16 = 0x1101
	RTL8367RegIntrStatus             uint16 = 0x1102
	RTL8367RegPortLinkDownInd        uint16 = 0x1106
	RTL8367RegPortLinkUpInd          uint16 = 0x1107
	RTL8367RegSWC0                   uint16 = 0x1200
	RTL8367RegSwitchMAC0             uint16 = 0x1209
	RTL8367RegSwitchMAC1             uint16 = 0x120A
	RTL8367RegSwitchMAC2             uint16 = 0x120B
	RTL8367RegCPUCtrl                uint16 = 0x121A
	RTL8367RegMirrorCtrl             uint16 = 0x121C
	RTL8367RegMirrorSrcMask          uint16 = 0x12FB
	RTL8367RegChipID                 uint16 = 0x1300
	RTL8367RegChipVer                uint16 = 0x1301
	RTL8367RegChipReset              uint16 = 0x1322
	RTL8367RegDW8051Rdy              uint16 = 0x1336
	RTL8367RegPort0Status            uint16 = 0x1352
	RTL8367RegMagicID                uint16 = 0x13C2
	RTL8367RegStormCtrlBase          uint16 = 0x1400
	RTL8367RegStormCtrlEnd           uint16 = 0x14FF
	RTL8367RegRLDPCtrl0              uint16 = 0x18E0
	RTL8367RegRLDPRetryPeriodLoop    uint16 = 0x18E2
	RTL8367RegRLDPRetryPeriodChk     uint16 = 0x18E3
	RTL8367RegRLDPTxPortMask         uint16 = 0x18E4
	RTL8367RegRLDPMagicNum0          uint16 = 0x18E8
	RTL8367RegRLDPMagicNum1          uint16 = 0x18E9
	RTL8367RegRLDPMagicNum2          uint16 = 0x18EA
	RTL8367RegRLDPLoopPortMask       uint16 = 0x18F1
	RTL8367RegNICRXRDRL              uint16 = 0x1A04
	RTL8367RegNICRXRDRH              uint16 = 0x1A05
	RTL8367RegNICTXASRL              uint16 = 0x1A08
	RTL8367RegNICTXASRH              uint16 = 0x1A09
	RTL8367RegNICRXCMDR              uint16 = 0x1A0C
	RTL8367RegNICTXCMDR              uint16 = 0x1A0D
	RTL8367RegNICIMS                 uint16 = 0x1A0E
	RTL8367RegNICIMR                 uint16 = 0x1A0F
	RTL8367RegNICTXBuffCtrlL         uint16 = 0x1A44
	RTL8367RegNICTXBuffCtrlH         uint16 = 0x1A45
	RTL8367RegNICRXBuffCtrlL         uint16 = 0x1A46
	RTL8367RegNICRXBuffCtrlH         uint16 = 0x1A47
	RTL8367RegNICCRXCPRL             uint16 = 0x1A50
	RTL8367RegNICCRXCPRH             uint16 = 0x1A51
	RTL8367RegNICCTXCPRL             uint16 = 0x1A52
	RTL8367RegNICCTXCPRH             uint16 = 0x1A53
	RTL8367RegNICSTXCURPKTRL         uint16 = 0x1A56
	RTL8367RegNICSTXCURPKTRH         uint16 = 0x1A57
	RTL8367RegIGMPPort0Ctrl          uint16 = 0x1C05
	RTL8367RegIGMPMLDCfg3            uint16 = 0x1C15
	RTL8367RegIGMPExtPort0Ctrl       uint16 = 0x1CB0
	RTL8367RegGPHYOCPMSB0            uint16 = 0x1D15
	RTL8367RegGPIOIn0                uint16 = 0x1D19
	RTL8367RegGPIOIn1                uint16 = 0x1D1A
	RTL8367RegGPIOIn2                uint16 = 0x1D1B
	RTL8367RegGPIOIn3                uint16 = 0x1D1C
	RTL8367RegIndrectAccessCtrl      uint16 = 0x1F00
	RTL8367RegIndrectAccessStatus    uint16 = 0x1F01
	RTL8367RegIndrectAccessAddr      uint16 = 0x1F02
	RTL8367RegIndrectAccessWriteData uint16 = 0x1F03
	RTL8367RegIndrectAccessReadData  uint16 = 0x1F04
)

// RTL8367C / RTL8370B switchcore register field bits and GPHY OCP constants.
const (
	RTL8367PortMiscCfgEgressModeShift        = 4
	RTL8367PortMiscCfgEgressModeMask  uint16 = 0x0030
	RTL8367PortMiscCfgSDefault        uint16 = 0x48B0
	RTL8367EgressTagOriginal          uint8  = 0
	RTL8367EgressTagKeepFormat        uint8  = 1
	RTL8367EgressTagPriority          uint8  = 2
	RTL8367EgressTagRealKeepFormat    uint8  = 3
	RTL8367IGMPPortCtrlSDefault       uint16 = 0x7C00
	RTL8367IGMPPortCtrlIPMCEnBit      uint16 = 1 << 10
	RTL8367IGMPMLDCfg3Default         uint16 = 0x0024
	RTL8367SWC0SDefault               uint16 = 0x7FCB
	RTL8367LUTCfgSDefault             uint16 = 0x020E
	RTL8367MirrorCtrl2SDefault        uint16 = 0x0013
	RTL8367ChipVerS                   uint16 = 0x00A0

	RTL8367TableCmdWrite    uint16 = 1 << 3
	RTL8367TableTypeMask    uint16 = 0x0007
	RTL8367TableTypeACLRule uint16 = 1
	RTL8367TableTypeACLAct  uint16 = 2
	RTL8367TableTypeCVLAN   uint16 = 3
	RTL8367TableTypeL2      uint16 = 4
	RTL8367TableTypeIGMP    uint16 = 5

	RTL8367TableAccessMethodShift        = 4
	RTL8367TableAccessMethodMask  uint16 = 0x0070
	RTL8367TableAccessSPAShift           = 8
	RTL8367TableAccessSPAMask     uint16 = 0x0F00

	RTL8367LUTReadMethodMAC         uint8 = 0
	RTL8367LUTReadMethodAddress     uint8 = 1
	RTL8367LUTReadMethodNextAddress uint8 = 2
	RTL8367LUTReadMethodNextL2UC    uint8 = 3
	RTL8367LUTReadMethodNextL2MC    uint8 = 4
	RTL8367LUTReadMethodNextL3MC    uint8 = 5
	RTL8367LUTReadMethodNextL2L3MC  uint8 = 6
	RTL8367LUTReadMethodNextL2UCSPA uint8 = 7

	RTL8367TableStatusAddrLowMask uint16 = 0x07FF
	RTL8367TableStatusAddr12Bit   uint16 = 1 << 11
	RTL8367TableStatusHitBit      uint16 = 1 << 12
	RTL8367TableStatusBusyBit     uint16 = 1 << 13
	RTL8367TableStatusAddr11Bit   uint16 = 1 << 14

	RTL8367L2Word3L3LookupBit  uint16 = 1 << 12
	RTL8367L2Word3IVLBit       uint16 = 1 << 13
	RTL8367L2Word3SPA3Bit      uint16 = 1 << 15
	RTL8367L2Word4FIDShift            = 3
	RTL8367L2Word4FIDMask      uint16 = 0x0078
	RTL8367L2Word4SPALowShift         = 8
	RTL8367L2Word4SPALowMask   uint16 = 0x0700
	RTL8367L2Word4AgeShift            = 11
	RTL8367L2Word4AgeMask      uint16 = 0x3800
	RTL8367L2Word4StaticBit    uint16 = 1 << 14
	RTL8367L2Word4SABlockBit   uint16 = 1 << 15
	RTL8367L2Word5DABlockBit   uint16 = 1 << 0
	RTL8367L2Word5NoSALearnBit uint16 = 1 << 5
	RTL8367L2Word5ValidBit     uint16 = 1 << 6

	RTL8367PortSecurityLearnOverActShift        = 4
	RTL8367PortSecurityLearnOverActMask  uint16 = 0x0030

	RTL8367LUTCfgAutoAgeDisableBit uint16 = 1 << 0
	RTL8367LUTCfgLinkDownAgeoutBit uint16 = 1 << 3
	RTL8367LUTCfgAgeTimerShift            = 4
	RTL8367LUTCfgAgeTimerMask      uint16 = 0x0070
	RTL8367LUTCfgAgeUnitShift             = 7
	RTL8367LUTCfgAgeUnitMask       uint16 = 0x0180

	RTL8367L2FlushModeMask uint16 = 0x0003
	RTL8367L2FlushTypeBit  uint16 = 1 << 2

	RTL8367LUTMaxEntries uint16 = 0x1040
	RTL8367LUTSRAMSize          = 4096
	RTL8367L2DefaultAge  uint8  = 6

	RTL8367VLANCtrlEnableBit    uint16 = 1 << 0
	RTL8367CVLANIVLBit          uint16 = 1 << 14
	RTL8367PortIsolationDefault uint16 = 0x07FF
	RTL8367FloodMaskDefault     uint16 = 0x07FF

	RTL8367RMAPortIsoLeakyBit uint16 = 1 << 0
	RTL8367RMAVLANLeakyBit    uint16 = 1 << 1
	RTL8367RMAKeepFormatBit   uint16 = 1 << 2
	RTL8367RMAOpShift                = 7
	RTL8367RMAOpMask          uint16 = 0x0180
	RTL8367RMALLDPEnBit       uint16 = 1 << 0
	RTL8367RMATrapDefault     uint16 = 1 << RTL8367RMAOpShift
	RTL8367MSTI0Ctrl0Default  uint16 = 0xFFFF
	RTL8367MSTI0Ctrl1Default  uint16 = 0x003F

	RTL8367PortTrunkHashMask  uint16 = 0x007F
	RTL8367PortTrunkMaxGroups        = 3

	RTL8367CPUCtrlTagRXByteCountBit uint16 = 1 << 7

	RTL8367NICIntRXIS       uint16 = 0x0080
	RTL8367NICIntRXIE       uint16 = 0x0080
	RTL8367NICRXStopDefault uint16 = 0x01FF // 512 slots = 4 KB (0x0000..0x0FFF)
	RTL8367NICTXStopDefault uint16 = 0x03FF // 512 TX slots = 4 KB (0x1000..0x1FFF)
	RTL8367NICRXStopMask    uint16 = 0x07FF // 11-bit slot index: max 0x4000 bytes (matches SFR RX DMA 0x3FFF mask)
	RTL8367NICTXStopMask    uint16 = 0x0FFF // 12-bit slot index: max 0x8000 bytes (matches SFR TX DMA 0x7FFF mask)

	RTL8367RLDPEnableBit     uint16 = 1 << 0
	RTL8367RLDPTxMaskDefault uint16 = 0x07FF

	RTL8367MIBCtrl0BusyBit        uint16 = 1 << 0  // RO busy status
	RTL8367MIBCtrl0ResetFlagBit   uint16 = 1 << 1  // RO reset-in-progress / read-error flag
	RTL8367MIBCtrl0QMResetBit     uint16 = 1 << 10 // self-clearing QM global counter reset
	RTL8367MIBCtrl0GlobalResetBit uint16 = 1 << 11 // self-clearing all-port MIB reset
	RTL8367IntrLinkChangeBit      uint16 = 1 << 0

	RTL8367ChipResetBit   uint16 = 1 << 0
	RTL8367SwitchResetBit uint16 = 1 << 1
	RTL8367DW8051ResetBit uint16 = 1 << 4
	RTL8367NICResetBit    uint16 = 1 << 5

	RTL8367DW8051RdyDefault uint16 = 0x0041
	RTL8367MagicIDUnlock    uint16 = 0x0249

	RTL8367PortStatusSpeedMask  uint16 = 0x0003
	RTL8367PortStatusSpeed10M   uint16 = 0
	RTL8367PortStatusSpeed100M  uint16 = 1
	RTL8367PortStatusSpeed1000M uint16 = 2
	RTL8367PortStatusDuplexBit  uint16 = 1 << 2
	// Bit 3 is reserved.
	RTL8367PortStatusLinkBit    uint16 = 1 << 4
	RTL8367PortStatusRXPauseBit uint16 = 1 << 5
	RTL8367PortStatusTXPauseBit uint16 = 1 << 6
	RTL8367PortStatusNWayBit    uint16 = 1 << 7

	RTL8367GPHYOCPMSB0Mask       uint16 = 0x0FC0
	RTL8367GPHYOCPMSB0DirectMask uint16 = 0x003F
	RTL8367GPHYOCPMSB0Default    uint16 = 0x0A69
	RTL8367GPHYDirectBase        uint16 = 0x2000
	RTL8367GPHYDirectEnd         uint16 = 0x2FFF

	RTL8367IndrectAccessCmdBit     uint16 = 1 << 0
	RTL8367IndrectAccessRWBit      uint16 = 1 << 1
	RTL8367IndrectAccessPHYBase    uint16 = 0x2000
	RTL8367IndrectAccessOCP9_6Mask uint16 = 0x0F00
	RTL8367IndrectAccessPHYNumMask uint16 = 0x00E0
	RTL8367IndrectAccessOCP5_1Mask uint16 = 0x001F

	RTL8367OCPMIIBMCR      uint16 = 0xA400
	RTL8367OCPMIIBMSR      uint16 = 0xA402
	RTL8367OCPMIIPHYID1    uint16 = 0xA404
	RTL8367OCPMIIPHYID2    uint16 = 0xA406
	RTL8367OCPMIIANAR      uint16 = 0xA408
	RTL8367OCPMIIGBCR      uint16 = 0xA412
	RTL8367OCPPHYStatus    uint16 = 0xA420
	RTL8367OCPRTCTCtrl     uint16 = 0xA422
	RTL8367OCPRTCTSRAMAddr uint16 = 0xA436
	RTL8367OCPRTCTSRAMData uint16 = 0xA438

	RTL8367OCPPatchStatus   uint16 = 0xB800
	RTL8367OCPPatchReadyBit uint16 = 1 << 6
	RTL8367OCPPatchCtrl     uint16 = 0xB820
	RTL8367OCPPatchReqBit   uint16 = 1 << 4
)
