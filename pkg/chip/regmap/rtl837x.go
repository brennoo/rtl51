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
	RTL837xSMIPortMask        uint16 = 0x6334
	RTL837xLinksSts           uint16 = 0x63E8
	RTL837xLinks              uint16 = 0x63F0
	RTL837xLinks89            uint16 = 0x63F4
	RTL837xLinksDuplex        uint16 = 0x63F8
	RTL837xLinksPause         uint16 = 0x63FC
	RTL837xNICRXCmd           uint16 = 0x784C
	RTL837xNICTXCmd           uint16 = 0x7850
	RTL837xNICIntSts          uint16 = 0x7854
	RTL837xNICIntMsk          uint16 = 0x7858
	RTL837xNICRXBuffData      uint16 = 0x7874
	RTL837xCPURXCurrPkt       uint16 = 0x787C
	RTL837xNICTXBuffAvail     uint16 = 0x7880
	RTL837xNICTXCurrPkt       uint16 = 0x7884
	RTL837xCPUTXCurrPkt       uint16 = 0x7890
	RTL837xSDSModeSel         uint16 = 0x7B20
	RTL837xBondInfo           uint16 = 0x7F60
)

// RTL837x NIC interrupt and software reset register bits.
const (
	RTL837xNICIntRXIS   uint32 = 1 << 1
	RTL837xNICIntRXIE   uint32 = 1 << 1
	RTL837xResetChipBit uint32 = 1 << 0
	RTL837xResetNICBit  uint32 = 1 << 2
)
