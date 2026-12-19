package regmap

// Key RTL8372/RTL8373 Switchcore 32-bit register addresses (from rtl8373_reg_definition.h & rtl837x_regs.h).
const (
	RTL837xModelNameInfo      uint16 = 0x0004
	RTL837xChipInfo           uint16 = 0x000C
	RTL837xChipUUID           uint16 = 0x0010
	RTL837xChipLotNo          uint16 = 0x0014
	RTL837xReset              uint16 = 0x0024
	RTL837xGPIOIn0            uint16 = 0x0044
	RTL837xGPIOIn1            uint16 = 0x0048
	RTL837xTMResult           uint16 = 0x0340
	RTL837xSDSIndacsCmd       uint16 = 0x03F8
	RTL837xSDSIndacsRD        uint16 = 0x03FC
	RTL837xSDSIndacsWD        uint16 = 0x0400
	RTL837xI2CCtrl            uint16 = 0x0418
	RTL837xI2CRegAddr         uint16 = 0x0420
	RTL837xI2CData            uint16 = 0x0424
	RTL837xSecCounter         uint16 = 0x06F4
	RTL837xStatReset          uint16 = 0x0F48
	RTL837xStatPortReset      uint16 = 0x0F4C
	RTL837xStatGet            uint16 = 0x0F60
	RTL837xStatVHigh          uint16 = 0x0F64
	RTL837xStatVLow           uint16 = 0x0F68
	RTL837xRLDPCtrl           uint16 = 0x106C
	RTL837xRLDPTimeCtrl       uint16 = 0x1074
	RTL837xRLDPTXPortMask     uint16 = 0x1078
	RTL837xRandNum0           uint16 = 0x107C
	RTL837xRandNum1           uint16 = 0x1080
	RTL837xRLDPMagic0         uint16 = 0x1084
	RTL837xRLDPMagic1         uint16 = 0x1088
	RTL837xRLDPLoopedState    uint16 = 0x1090
	RTL837xMACL2PortMaxLen    uint16 = 0x1250
	RTL837xACLActCtrl         uint16 = 0x4848
	RTL837xVLANPortAFT        uint16 = 0x4E10
	RTL837xVLANCtrl           uint16 = 0x4E14
	RTL837xVLANPortIgrFltr    uint16 = 0x4E18
	RTL837xVLANPortPVID       uint16 = 0x4E1C
	RTL837xRMACtrl00          uint16 = 0x4ECC
	RTL837xRMACtrlCDP         uint16 = 0x4F10
	RTL837xRMACtrlCSSTP       uint16 = 0x4F14
	RTL837xRMACtrlLLDP        uint16 = 0x4F18
	RTL837xRMACfg             uint16 = 0x4F1C
	RTL837xTrkMbrCtrl         uint16 = 0x4F38
	RTL837xTrkHashCtrl        uint16 = 0x4F48
	RTL837xL2PortLimitAct     uint16 = 0x4F80
	RTL837xPortIsolation      uint16 = 0x50C0
	RTL837xIGMPTrapCtrl       uint16 = 0x50BC
	RTL837xIGMPPortCtrl       uint16 = 0x52A0
	RTL837xMSTPState          uint16 = 0x5310
	RTL837xL2Ctrl             uint16 = 0x5350
	RTL837xL2AgeCtrl          uint16 = 0x5354
	RTL837xL2PortAgeCtrl      uint16 = 0x5358
	RTL837xL2UnknUCFloodMsk   uint16 = 0x5360
	RTL837xL2UnknMCFloodMsk   uint16 = 0x5364
	RTL837xIPv4UnknMCFloodMsk uint16 = 0x5368
	RTL837xIPv6UnknMCFloodMsk uint16 = 0x536C
	RTL837xL2BCFloodMsk       uint16 = 0x5370
	RTL837xL2LearnCnt         uint16 = 0x537C
	RTL837xL2PortLearnLimit   uint16 = 0x5384
	RTL837xL2PortLearnCnt     uint16 = 0x53AC
	RTL837xL2FlushCtrl        uint16 = 0x53D4
	RTL837xL2FlushMode        uint16 = 0x53DC
	RTL837xL2FlushXID         uint16 = 0x53E0
	RTL837xTblCtrl            uint16 = 0x5CAC
	RTL837xTblData0           uint16 = 0x5CB0
	RTL837xTblDataInA         uint16 = 0x5CB8
	RTL837xTblDataInB         uint16 = 0x5CBC
	RTL837xTblDataInC         uint16 = 0x5CC0
	RTL837xL2DataOutA         uint16 = 0x5CCC
	RTL837xL2DataOutB         uint16 = 0x5CD0
	RTL837xL2DataOutC         uint16 = 0x5CD4
	RTL837xIntrLinkSts        uint16 = 0x5F30
	RTL837xIntrLinkMask       uint16 = 0x5F34
	RTL837xIntrGlbCtrl        uint16 = 0x5F84
	RTL837xIntrMiscCtrl       uint16 = 0x5FD4
	RTL837xCPUTagTPIDCtrl     uint16 = 0x6038
	RTL837xCPUTagAwareCtrl    uint16 = 0x603C
	RTL837xClkCtrl            uint16 = 0x6040
	RTL837xSMIPortMask        uint16 = 0x6334
	RTL837xLinksSts           uint16 = 0x63E8
	RTL837xLinks              uint16 = 0x63F0
	RTL837xLinks89            uint16 = 0x63F4
	RTL837xLinksDuplex        uint16 = 0x63F8
	RTL837xLinksPause         uint16 = 0x63FC
	RTL837xLinksRXPause       uint16 = 0x6400
	RTL837xCPUTagCtrl         uint16 = 0x6720
	RTL837xExtCPUCtrl         uint16 = 0x6724
	RTL837xVLANPortEgrTag     uint16 = 0x6738
	RTL837xNICBuffSizeCtrl    uint16 = 0x7844
	RTL837xNICRXBuffCtrl      uint16 = 0x7848
	RTL837xNICRXCmd           uint16 = 0x784C
	RTL837xNICTXCmd           uint16 = 0x7850
	RTL837xNICIntSts          uint16 = 0x7854
	RTL837xNICIntMsk          uint16 = 0x7858
	RTL837xNICRXCtrl          uint16 = 0x785C
	RTL837xNICTXCtrl          uint16 = 0x7860
	RTL837xNICRXBuffData      uint16 = 0x7874
	RTL837xCPURXCurrPkt       uint16 = 0x787C
	RTL837xNICTXBuffAvail     uint16 = 0x7880
	RTL837xNICTXCurrPkt       uint16 = 0x7884
	RTL837xCPUTXCurrPkt       uint16 = 0x7890
	RTL837xSDSModeSel         uint16 = 0x7B20
	RTL837xBondInfo           uint16 = 0x7F60
)

// RTL837x NIC interrupt, software reset, and clock control register bits.
const (
	RTL837xNICIntRXIS       uint32 = 1 << 1
	RTL837xNICIntRXIE       uint32 = 1 << 1
	RTL837xResetChipBit     uint32 = 1 << 0
	RTL837xResetNICBit      uint32 = 1 << 2
	RTL837xReset8051Bit     uint32 = 1 << 4
	RTL837xResetSwitchBit   uint32 = 1 << 5
	RTL837xResetDefault     uint32 = 0x00000F80
	RTL837xResetTriggerMask uint32 = RTL837xResetChipBit | RTL837xResetNICBit | RTL837xReset8051Bit | RTL837xResetSwitchBit

	// CHIP_INFO (0x000C) unlock constants [SILICON/SDK]
	RTL837xChipInfoDefault     uint32 = 0x00200000
	RTL837xChipInfoEnableShift        = 16
	RTL837xChipInfoEnableMask  uint32 = 0x000F0000
	RTL837xChipInfoUnlockKey   uint32 = 0x0A
	RTL837xChipInfoUnlocked    uint32 = 0x202A6818
	RTL837xClkCtrlDefault      uint32 = 0x00001101
	RTL837xClkCtrlSelShift            = 4
	RTL837xClkCtrlSelMask      uint32 = 0x3
	RTL837xIntrGlbLinkBit      uint32 = 1 << 1
	RTL837xIntrLinkPortMsk     uint32 = 0x03FF

	// IGMP_TRAP_CTRL (0x50BC)
	RTL837xIGMPTrapIntCPUBit uint32 = 1 << 16
	RTL837xIGMPTrapExtCPUBit uint32 = 1 << 17
	RTL837xIGMPTrapDefault   uint32 = 0x00020007

	// CPU tag registers (0x6038, 0x603C, 0x6720, 0x6724)
	RTL837xCPUTagTPIDDefault    uint32 = 0x00008899
	RTL837xCPUTagAwareMask      uint32 = 0x03FF
	RTL837xCPUTagIntEnBit       uint32 = 1 << 0
	RTL837xCPUTagExtEnBit       uint32 = 1 << 1
	RTL837xCPUTagIntInsertShift        = 8
	RTL837xCPUTagExtInsertShift        = 10
	RTL837xCPUTagInsertMask     uint32 = 0x3
	RTL837xCPUTagInsertAll      uint32 = 0
	RTL837xCPUTagInsertTrap     uint32 = 1
	RTL837xCPUTagInsertNone     uint32 = 2
	RTL837xCPUTagCtrlDefault    uint32 = 0x00000500
	RTL837xExtCPUPortMask       uint32 = 0x0F
	RTL837xExtCPUDefault        uint32 = 0x0000000F

	// NIC ring bounds and control registers (0x7844, 0x7848, 0x785C, 0x7860)
	RTL837xNICRingStopMask      uint32 = 0x7FF
	RTL837xNICRXStopDefault     uint32 = 0x04FF
	RTL837xNICTXStopDefault     uint32 = 0x07FE
	RTL837xNICSoftResetTXSlot   uint32 = 0x0400 // live Horaco SW_NIC_RST (0x0024=0x0F84) resets 0x7884/0x7890 to 0x0400 until a 0x7848 write re-latches rxStop+1
	RTL837xNICRXCtrlEnBit       uint32 = 1 << 0
	RTL837xNICRXCtrlRMCRCBit    uint32 = 1 << 1 // strip FCS on RX; no-op on FCS-less emulated wire frames (kept for 0x0000201E reset fidelity)
	RTL837xNICRXCtrlCRCErrBit   uint32 = 1 << 2 // accept bad-FCS frames; no-op on FCS-less emulated wire frames (kept for register fidelity)
	RTL837xNICRXCtrlL3ErrBit    uint32 = 1 << 3
	RTL837xNICRXCtrlL4ErrBit    uint32 = 1 << 4
	RTL837xNICRXCtrlPPSShift           = 8
	RTL837xNICRXCtrlPPSMask     uint32 = 0x3
	RTL837xNICRXCtrlMCBit       uint32 = 1 << 10
	RTL837xNICRXCtrlBCBit       uint32 = 1 << 11
	RTL837xNICRXCtrlARPBit      uint32 = 1 << 12
	RTL837xNICRXCtrlAllBit      uint32 = 1 << 13
	RTL837xNICRXCtrlMTUShift           = 16
	RTL837xNICRXCtrlMTUMask     uint32 = 0x3
	RTL837xNICRXCtrlPadBit      uint32 = 1 << 18 // 64B zero padding control; Horaco silicon runs RXPAD=0 (no-op vs standard 60/68B min frame length)
	RTL837xNICRXCtrlDefault     uint32 = 0x0000201E
	RTL837xNICTXCtrlEnBit       uint32 = 1 << 0
	RTL837xNICTXCtrlLoopbackBit uint32 = 1 << 1

	// RLDP, max frame length, VLAN, MSTP, L2, and LUT table control bits
	RTL837xRLDPTXPortMaskDefault      uint32 = 0x03FF
	RTL837xMACL2PortMaxLenMask        uint32 = 0x3FFF
	RTL837xMACL2PortMaxLenGigaShift          = 14
	RTL837xMACL2PortMaxLenTagIncBit   uint32 = 1 << 28
	RTL837xMACL2PortMaxLenDefault     uint32 = 0x0FFFFFFF
	RTL837xVLANCtrlVID0TypeBit        uint32 = 1 << 0
	RTL837xVLANCtrlVID4095TypeBit     uint32 = 1 << 1
	RTL837xVLANCtrlCVLANFilterBit     uint32 = 1 << 2
	RTL837xVLANPortEgrTagModeMask     uint32 = 0x3
	RTL837xVLANPortEgrTagOriginal     uint8  = 0
	RTL837xVLANPortEgrTagKeepFormat   uint8  = 1
	RTL837xVLANPortEgrTagPriority     uint8  = 2
	RTL837xVLANPortEgrTagRealKeep     uint8  = 3
	RTL837xVLANPortEgrTagDefault      uint32 = 0x000FFFFF
	RTL837xMSTPInstanceCount                 = 16
	RTL837xL2CtrlIPMCBit              uint32 = 1 << 3
	RTL837xL2CtrlLinkDownAgeoutDisBit uint32 = 1 << 4
	RTL837xL2LimitActMask             uint32 = 0x3
	RTL837xL2LimitActForward          uint32 = 0
	RTL837xL2LimitActDrop             uint32 = 1
	RTL837xL2LimitActTrap             uint32 = 2
	RTL837xL2LimitActDefault          uint32 = RTL837xL2LimitActDrop
	RTL837xVLANTableIVLBit            uint32 = 1 << 25
	RTL837xL2Word1L3MCBit             uint32 = 1 << 28
	RTL837xL2Word1IVLBit              uint32 = 1 << 29
	RTL837xTblData0EntryClrBit        uint32 = 1 << 18
	RTL837xTblData0PortNumShift              = 19
	RTL837xTblData0PortNumMask        uint32 = 0x0F
)
