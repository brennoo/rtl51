package fabricconf_test

import (
	"encoding/binary"
	"testing"

	fabricconf "github.com/brennoo/rtl51/internal/conformance/fabric"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/soc"
)

func enableRTL837xNICAndTrap(a *rtl837x.ASIC) {
	a.Regs[rtl837x.RegExtCPUCtrl] = rtl837x.CPUPort
	a.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
	a.Regs[rtl837x.RegNICTXCtrl] |= regmap.RTL837xNICTXCtrlEnBit
	a.Regs[rtl837x.RegCPUTagCtrl] = regmap.RTL837xCPUTagIntEnBit
	a.Regs[rtl837x.RegCPUTagAwareCtrl] = 1 << rtl837x.CPUPort
	a.Regs[rtl837x.RegVLANPortEgrTag] = 0
}

func prepareRTL837xVendorL2(f fabric.Fabric) {
	rf := f.(*rtl837x.Fabric)
	a := rf.ASIC
	enableRTL837xNICAndTrap(a)
	topo := rf.Topology()
	allPorts := uint32(topo.FrontPortMask) | (uint32(1) << topo.CPUPort)

	a.VLANTable[1] = regmap.RTL837xVLANTableIVLBit | allPorts | (allPorts << 10)
	a.Regs[rtl837x.RegVLANCtrl] = 1 << 2
	a.Regs[rtl837x.RegVLANPortIgrFltr] = allPorts
	for p := range uint16(5) {
		a.Regs[rtl837x.RegVLANPortPVID+4*p] = 0x001001
	}
	a.Regs[rtl837x.RegRMACtrl00] = 1 << 4 // trap 01:80:C2:00:00:00 BPDUs to CPU

	rec := rtl837x.EncodeL2Unicast(rf.Switch.MAC, 1, rtl837x.CPUPort, true, 0)
	a.Regs[rtl837x.RegTblDataInA] = rec[0]
	a.Regs[rtl837x.RegTblDataInB] = rec[1]
	a.Regs[rtl837x.RegTblDataInC] = rec[2]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
}

func setRTL837xPortAdmin(f fabric.Fabric, port uint8, enabled bool) {
	a := f.(*rtl837x.Fabric).ASIC
	val := uint16(0x2058)
	if !enabled {
		val = 0x2858
	}
	a.WriteSMI(1<<port, 31, 0xA610, val)
}

func readRTL837xPortLink(f fabric.Fabric, port uint8) fabricconf.PortLinkState {
	a := f.(*rtl837x.Fabric).ASIC
	bit := uint32(1) << port
	up := a.Regs[rtl837x.RegLinksSts]&bit != 0
	if !up {
		return fabricconf.PortLinkState{}
	}
	spdReg, shift := rtl837x.RegLinks, 4*uint32(port)
	if port >= 8 {
		spdReg, shift = rtl837x.RegLinks89, 4*uint32(port-8)
	}
	var spd soc.PortSpeed
	switch (a.Regs[spdReg] >> shift) & 0xF {
	case 0:
		spd = soc.Speed10M
	case 1:
		spd = soc.Speed100M
	case 2:
		spd = soc.Speed1000M
	case 5:
		spd = soc.Speed2500M
	case 6:
		spd = soc.Speed5G
	case 4:
		spd = soc.Speed10G
	}
	return fabricconf.PortLinkState{
		Up:         true,
		Speed:      spd,
		FullDuplex: a.Regs[rtl837x.RegLinksDuplex]&bit != 0,
		TXPause:    a.Regs[rtl837x.RegLinksPause]&bit != 0,
		RXPause:    a.Regs[rtl837x.RegLinksRXPause]&bit != 0,
	}
}

func setRTL8367PortAdmin(f fabric.Fabric, port uint8, enabled bool) {
	a := f.(*rtl8367.Fabric).ASIC
	a.WriteReg16(rtl8367.RegGPHYOCPMSB0, rtl8367.GPHYOCPMSB0Default)
	bmcrReg := rtl8367.GPHYDirectBase | (uint16(port) << 5)
	val := uint16(0x1140)
	if !enabled {
		val |= fabric.BMCRPowerDown
	}
	a.WriteReg16(bmcrReg, val)
}

func readRTL8367PortLink(f fabric.Fabric, port uint8) fabricconf.PortLinkState {
	a := f.(*rtl8367.Fabric).ASIC
	st := a.ReadReg16(rtl8367.RegPort0Status + uint16(port))
	if st&rtl8367.PortStatusLinkBit == 0 {
		return fabricconf.PortLinkState{}
	}
	var spd soc.PortSpeed
	switch st & rtl8367.PortStatusSpeedMask {
	case rtl8367.PortStatusSpeed10M:
		spd = soc.Speed10M
	case rtl8367.PortStatusSpeed100M:
		spd = soc.Speed100M
	case rtl8367.PortStatusSpeed1000M:
		spd = soc.Speed1000M
	}
	return fabricconf.PortLinkState{
		Up:         true,
		Speed:      spd,
		FullDuplex: st&rtl8367.PortStatusDuplexBit != 0,
		TXPause:    st&rtl8367.PortStatusTXPauseBit != 0,
		RXPause:    st&rtl8367.PortStatusRXPauseBit != 0,
	}
}

func configureRTL837xVLAN(f fabric.Fabric, vid, mbr, untag uint16) {
	a := f.(*rtl837x.Fabric).ASIC
	a.VLANTable[vid&0x0FFF] = regmap.RTL837xVLANTableIVLBit | uint32(mbr&0x3FF) | (uint32(untag&0x3FF) << 10)
}

func setRTL837xPortVLAN(f fabric.Fabric, port uint8, pvid uint16, aft fabric.AcceptFrameType, ingressFilter bool) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegVLANCtrl] |= 1 << 2
	a.Regs[rtl837x.RegVLANPortEgrTag] &^= regmap.RTL837xVLANPortEgrTagModeMask << (2 * port)
	pvidReg := rtl837x.RegVLANPortPVID + 4*uint16(port>>1)
	shift := 12 * (port & 1)
	a.Regs[pvidReg] = (a.Regs[pvidReg] &^ (0xFFF << shift)) | (uint32(pvid&0xFFF) << shift)
	a.Regs[rtl837x.RegVLANPortAFT] = (a.Regs[rtl837x.RegVLANPortAFT] &^ (3 << (2 * port))) | (uint32(aft&3) << (2 * port))
	if ingressFilter {
		a.Regs[rtl837x.RegVLANPortIgrFltr] |= 1 << port
	} else {
		a.Regs[rtl837x.RegVLANPortIgrFltr] &^= 1 << port
	}
}

func setRTL837xPortIsolation(f fabric.Fabric, port uint8, allowedMask uint16) {
	f.(*rtl837x.Fabric).ASIC.Regs[rtl837x.RegPortIsolation+4*uint16(port)] = uint32(allowedMask)
}

func configureRTL8367VLAN(f fabric.Fabric, vid, mbr, untag uint16) {
	a := f.(*rtl8367.Fabric).ASIC
	w := rtl8367.EncodeCVLAN(mbr, untag, 0, true)
	for i := range uint16(4) {
		a.WriteReg16(rtl8367.RegTableWriteData0+i, w[i])
	}
	a.WriteReg16(rtl8367.RegTableAccessAddr, vid&0x0FFF)
	a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeCVLAN)
}

func setRTL8367PortVLAN(f fabric.Fabric, port uint8, pvid uint16, aft fabric.AcceptFrameType, ingressFilter bool) {
	a := f.(*rtl8367.Fabric).ASIC
	a.WriteReg16(rtl8367.RegVLANCtrl, rtl8367.VLANCtrlEnableBit)
	// Clear PORTn_MISC_CFG[5:4] from the RTL8367S power-on RealKeepFormat default (3) to table-based 802.1Q (0).
	miscReg := rtl8367.RegPort0MiscCfg + (uint16(port) << 5)
	a.WriteReg16(miscReg, a.ReadReg16(miscReg)&^rtl8367.PortMiscCfgEgressModeMask)
	mcIdx := uint16(port)
	a.WriteReg16(rtl8367.RegVLANMemberCfgBase+4*mcIdx+3, pvid&0x0FFF)
	pvidReg := rtl8367.RegVLANPVIDCtrl0 + uint16(port>>1)
	shift := 8 * (port & 1)
	v := (a.ReadReg16(pvidReg) &^ (0x1F << shift)) | (mcIdx << shift)
	a.WriteReg16(pvidReg, v)

	aftReg := rtl8367.RegVLANAcceptFrameType0 + uint16(port>>3)
	aftShift := 2 * (port & 7)
	av := (a.ReadReg16(aftReg) &^ (3 << aftShift)) | (uint16(aft&3) << aftShift)
	a.WriteReg16(aftReg, av)

	igr := a.ReadReg16(rtl8367.RegVLANIngress)
	if ingressFilter {
		igr |= 1 << port
	} else {
		igr &^= 1 << port
	}
	a.WriteReg16(rtl8367.RegVLANIngress, igr)
}

func setRTL8367PortIsolation(f fabric.Fabric, port uint8, allowedMask uint16) {
	f.(*rtl8367.Fabric).ASIC.WriteReg16(rtl8367.RegPortIsolationBase+uint16(port), allowedMask)
}

func addRTL837xStaticMAC(f fabric.Fabric, mac [6]byte, vid uint16, port uint8) {
	a := f.(*rtl837x.Fabric).ASIC
	rec := rtl837x.EncodeL2Unicast(mac, vid, port, true, 0)
	a.Regs[rtl837x.RegTblDataInA] = rec[0]
	a.Regs[rtl837x.RegTblDataInB] = rec[1]
	a.Regs[rtl837x.RegTblDataInC] = rec[2]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
}

func lookupRTL837xMAC(f fabric.Fabric, mac [6]byte, vid uint16) (uint8, bool) {
	a := f.(*rtl837x.Fabric).ASIC
	rec := rtl837x.EncodeL2Unicast(mac, vid, 0, false, 0)
	a.Regs[rtl837x.RegTblData0] = 0 // LUT_READ_METHOD_MAC
	a.Regs[rtl837x.RegTblDataInA] = rec[0]
	a.Regs[rtl837x.RegTblDataInB] = rec[1]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x01)
	if a.Regs[rtl837x.RegTblData0]&(1<<12) == 0 {
		return 0, false
	}
	port := uint8((a.Regs[rtl837x.RegL2DataOutB] >> 30) | ((a.Regs[rtl837x.RegL2DataOutC] & 0x3) << 2))
	return port, true
}

func flushRTL837xMACs(f fabric.Fabric, portMask, vid uint16, byVID, includeStatic bool) {
	a := f.(*rtl837x.Fabric).ASIC
	var mode uint32
	if byVID {
		mode = 1
	}
	if includeStatic {
		mode |= 4
	}
	a.Regs[rtl837x.RegL2FlushXID] = uint32(vid & 0x0FFF)
	a.Regs[rtl837x.RegL2FlushMode] = mode
	a.WriteReg(rtl837x.RegL2FlushCtrl, 0x10000|uint32(portMask&0x03FF))
}

func setRTL837xFastAging(f fabric.Fabric) {
	f.(*rtl837x.Fabric).ASIC.Regs[rtl837x.RegL2AgeCtrl] = 1
}

func setRTL837xPortLearnLimit(f fabric.Fabric, port uint8, limit uint16, dropOnOver bool) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegL2PortLearnLimit+4*uint16(port)] = uint32(limit)
	if dropOnOver {
		a.Regs[rtl837x.RegL2PortLimitAct] = regmap.RTL837xL2LimitActDrop
	} else {
		a.Regs[rtl837x.RegL2PortLimitAct] = regmap.RTL837xL2LimitActForward
	}
}

func addRTL8367StaticMAC(f fabric.Fabric, mac [6]byte, vid uint16, port uint8) {
	a := f.(*rtl8367.Fabric).ASIC
	rec := rtl8367.EncodeL2Unicast(mac, vid, 0, true, port, true, 0)
	for i := range uint16(6) {
		a.WriteReg16(rtl8367.RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeL2)
}

func lookupRTL8367MAC(f fabric.Fabric, mac [6]byte, vid uint16) (uint8, bool) {
	a := f.(*rtl8367.Fabric).ASIC
	rec := rtl8367.EncodeL2Unicast(mac, vid, 0, true, 0, false, 0)
	for i := range uint16(6) {
		a.WriteReg16(rtl8367.RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableTypeL2)
	if a.ReadReg16(rtl8367.RegTableAccessStatus)&rtl8367.TableStatusHitBit == 0 {
		return 0, false
	}
	var out [6]uint16
	for i := range uint16(6) {
		out[i] = a.ReadReg16(rtl8367.RegTableReadData0 + i)
	}
	_, _, _, _, port, _, _ := rtl8367.DecodeL2Unicast(out)
	return port, true
}

func flushRTL8367MACs(f fabric.Fabric, portMask, vid uint16, byVID, includeStatic bool) {
	a := f.(*rtl8367.Fabric).ASIC
	var ctrl1 uint16
	if byVID {
		ctrl1 = uint16(fabric.FlushByPortVID)
	}
	if includeStatic {
		ctrl1 |= rtl8367.L2FlushTypeBit
	}
	a.WriteReg16(rtl8367.RegL2FlushCtrl0, vid&0x0FFF)
	a.WriteReg16(rtl8367.RegL2FlushCtrl1, ctrl1)
	if low := portMask & 0x00FF; low != 0 {
		a.WriteReg16(rtl8367.RegL2FlushCtrl2, low)
	}
	if high := (portMask >> 8) & 0x0007; high != 0 {
		a.WriteReg16(rtl8367.RegL2FlushCtrl3, high)
	}
}

func setRTL8367FastAging(f fabric.Fabric) {
	f.(*rtl8367.Fabric).ASIC.WriteReg16(rtl8367.RegLUTCfg, 3<<rtl8367.LUTCfgAgeUnitShift)
}

func setRTL8367PortLearnLimit(f fabric.Fabric, port uint8, limit uint16, dropOnOver bool) {
	a := f.(*rtl8367.Fabric).ASIC
	a.WriteReg16(rtl8367.PortLearnLimitReg(port), limit)
	act := fabric.LearnOverForward
	if dropOnOver {
		act = fabric.LearnOverDrop
	}
	a.WriteReg16(rtl8367.RegPortSecurityCtrl, uint16(act)<<rtl8367.PortSecurityLearnOverActShift)
}

func setRTL837xPortSTPState(f fabric.Fabric, port uint8, state fabric.STPState) {
	a := f.(*rtl837x.Fabric).ASIC
	shift := 2 * port
	a.Regs[rtl837x.RegMSTPState] = (a.Regs[rtl837x.RegMSTPState] &^ (3 << shift)) | (uint32(state&3) << shift)
}

func setRTL837xRMAAction(f fabric.Fabric, index uint8, action fabric.RMAAction) {
	reg, ok := rtl837x.RMARegForIndex(index)
	if !ok {
		return
	}
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[reg] = (a.Regs[reg] &^ (3 << 4)) | (uint32(action&3) << 4)
}

func setRTL8367PortSTPState(f fabric.Fabric, port uint8, state fabric.STPState) {
	f.(*rtl8367.Fabric).ASIC.SetSTPState(port, state)
}

func setRTL8367RMAAction(f fabric.Fabric, index uint8, action fabric.RMAAction) {
	reg, ok := rtl8367.RMARegForIndex(index)
	if !ok {
		return
	}
	a := f.(*rtl8367.Fabric).ASIC
	v := a.ReadReg16(reg)
	a.WriteReg16(reg, (v&^regmap.RTL8367RMAOpMask)|(uint16(action&3)<<regmap.RTL8367RMAOpShift))
}

func setRTL837xLAGGroup(f fabric.Fabric, group uint8, memberMask uint16, hashSel uint8) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegTrkMbrCtrl+4*uint16(group)] = uint32(memberMask)
	a.Regs[rtl837x.RegTrkHashCtrl+4*uint16(group)] = uint32(hashSel & 0x7F)
}

func setRTL8367LAGGroup(f fabric.Fabric, group uint8, memberMask uint16, hashSel uint8) {
	a := f.(*rtl8367.Fabric).ASIC
	a.SetTrunkMembers(group, memberMask)
	a.WriteReg16(rtl8367.RegPortTrunkCtrl, uint16(hashSel&0x7F))
}

func setRTL837xIGMPAction(f fabric.Fabric, port uint8, proto fabric.IGMPProtocol, action fabric.IGMPAction) {
	shift, ok := proto.Shift()
	if !ok {
		return
	}
	a := f.(*rtl837x.Fabric).ASIC
	reg := rtl837x.RegIGMPPortCtrl + 4*uint16(port)
	a.Regs[reg] = (a.Regs[reg] &^ (3 << shift)) | (uint32(action&3) << shift)
}

func addRTL837xL2Multicast(f fabric.Fabric, mac [6]byte, vid uint16, memberMask uint16) {
	a := f.(*rtl837x.Fabric).ASIC
	rec := rtl837x.EncodeL2Unicast(mac, vid, 0, false, 0)
	rec[1] = (rec[1] &^ 0xC0000000) | (1 << 29) | (uint32(memberMask&3) << 30)
	rec[2] = uint32(memberMask >> 2)
	a.Regs[rtl837x.RegTblDataInA] = rec[0]
	a.Regs[rtl837x.RegTblDataInB] = rec[1]
	a.Regs[rtl837x.RegTblDataInC] = rec[2]
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
}

func addRTL837xIPv4Multicast(f fabric.Fabric, dip [4]byte, _ uint16, memberMask uint16) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegL2Ctrl] |= 1 << 3 // LUT_IPMC_HASH
	a.Regs[rtl837x.RegTblDataInA] = 0
	a.Regs[rtl837x.RegTblDataInB] = (uint32(memberMask&3) << 30) | (1 << 28) | (binary.BigEndian.Uint32(dip[:]) & 0x0FFFFFFF)
	a.Regs[rtl837x.RegTblDataInC] = uint32(memberMask >> 2)
	a.WriteReg(rtl837x.RegTblCtrl, (0x04<<8)|0x03)
}

func setRTL837xUnknownFloodMask(f fabric.Fabric, unknownUC, unknownMC, broadcast uint16) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegL2UnknUCFloodMsk] = uint32(unknownUC)
	a.Regs[rtl837x.RegL2UnknMCFloodMsk] = uint32(unknownMC)
	a.Regs[rtl837x.RegIPv4UnknMCFloodMsk] = uint32(unknownMC)
	a.Regs[rtl837x.RegIPv6UnknMCFloodMsk] = uint32(unknownMC)
	a.Regs[rtl837x.RegL2BCFloodMsk] = uint32(broadcast)
}

func setRTL8367IGMPAction(f fabric.Fabric, port uint8, proto fabric.IGMPProtocol, action fabric.IGMPAction) {
	f.(*rtl8367.Fabric).ASIC.SetIGMPAction(port, proto, action)
}

func writeRTL8367L2(a *rtl8367.ASIC, rec [6]uint16) {
	for i := range uint16(6) {
		a.WriteReg16(rtl8367.RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeL2)
}

func addRTL8367L2Multicast(f fabric.Fabric, mac [6]byte, vid uint16, memberMask uint16) {
	writeRTL8367L2(f.(*rtl8367.Fabric).ASIC, rtl8367.EncodeL2Multicast(mac, vid, 0, true, memberMask))
}

func addRTL8367IPv4Multicast(f fabric.Fabric, dip [4]byte, _ uint16, memberMask uint16) {
	writeRTL8367L2(f.(*rtl8367.Fabric).ASIC, rtl8367.EncodeIPMCv4([4]byte{}, dip, memberMask))
}

func setRTL8367UnknownFloodMask(f fabric.Fabric, unknownUC, unknownMC, broadcast uint16) {
	a := f.(*rtl8367.Fabric).ASIC
	a.WriteReg16(rtl8367.RegUnknUCFloodMask, unknownUC)
	a.WriteReg16(rtl8367.RegUnknMCFloodMask, unknownMC)
	a.WriteReg16(rtl8367.RegBCFloodMask, broadcast)
}

func configureRTL837xRLDP(f fabric.Fabric, enabled bool, periodMS uint16, magic [6]byte) {
	a := f.(*rtl837x.Fabric).ASIC
	if !enabled {
		a.Regs[rtl837x.RegRLDPCtrl] = 0
		return
	}
	a.Regs[rtl837x.RegRLDPCtrl] = 0x21
	a.Regs[rtl837x.RegRLDPTimeCtrl] = (uint32(periodMS) << 16) | uint32(periodMS)
	a.Regs[rtl837x.RegRLDPMagic0] = binary.BigEndian.Uint32(magic[0:4])
	a.Regs[rtl837x.RegRLDPMagic1] = uint32(binary.BigEndian.Uint16(magic[4:6])) << 16
}

func readRTL837xRLDPLoopedMask(f fabric.Fabric) uint16 {
	return uint16(f.(*rtl837x.Fabric).ASIC.Regs[rtl837x.RegRLDPLoopedState])
}

func configureRTL8367RLDP(f fabric.Fabric, enabled bool, periodMS uint16, magic [6]byte) {
	a := f.(*rtl8367.Fabric).ASIC
	if !enabled {
		a.WriteReg16(rtl8367.RegRLDPCtrl0, 0)
		return
	}
	a.WriteReg16(rtl8367.RegRLDPRetryPeriodChk, periodMS)
	a.WriteReg16(rtl8367.RegRLDPRetryPeriodLoop, periodMS)
	a.SetRLDPMagic(magic)
	a.WriteReg16(rtl8367.RegRLDPCtrl0, rtl8367.RLDPEnableBit)
}

func readRTL8367RLDPLoopedMask(f fabric.Fabric) uint16 {
	return f.(*rtl8367.Fabric).ASIC.ReadReg16(rtl8367.RegRLDPLoopPortMask)
}

func readRTL837xStat(a *rtl837x.ASIC, port uint8, id uint32) uint64 {
	a.WriteReg(rtl837x.RegStatGet, (id<<5)|(uint32(port)<<1)|1)
	return uint64(a.Regs[rtl837x.RegStatVHigh])<<32 | uint64(a.Regs[rtl837x.RegStatVLow])
}

func readRTL837xPortMIB(f fabric.Fabric, port uint8) fabricconf.PortMIBSnapshot {
	a := f.(*rtl837x.Fabric).ASIC
	disc := readRTL837xStat(a, port, rtl837x.MIBOutDiscards)
	return fabricconf.PortMIBSnapshot{
		InOctets:    readRTL837xStat(a, port, rtl837x.MIBIfInOctets),
		InUcast:     readRTL837xStat(a, port, rtl837x.MIBIfInUcastPkts),
		InMcast:     readRTL837xStat(a, port, rtl837x.MIBIfInMulticastPkts),
		InBcast:     readRTL837xStat(a, port, rtl837x.MIBIfInBroadcastPkts),
		OutOctets:   readRTL837xStat(a, port, rtl837x.MIBIfOutOctets),
		OutUcast:    readRTL837xStat(a, port, rtl837x.MIBIfOutUcastPkts),
		OutMcast:    readRTL837xStat(a, port, rtl837x.MIBIfOutMulticastPkts),
		OutBcast:    readRTL837xStat(a, port, rtl837x.MIBIfOutBroadcastPkts),
		InDiscards:  uint32(disc),
		DropEvents:  uint32(readRTL837xStat(a, port, rtl837x.MIBDropEvents)),
		OutDiscards: uint32(disc >> 32),
	}
}

func readRTL8367PortMIB(f fabric.Fabric, port uint8) fabricconf.PortMIBSnapshot {
	a := f.(*rtl8367.Fabric).ASIC
	return fabricconf.PortMIBSnapshot{
		InOctets:    a.ReadMIB64(port, rtl8367.MIBOffIfInOctets),
		InUcast:     uint64(a.ReadMIB32(port, rtl8367.MIBOffIfInUcastPkts)),
		InMcast:     uint64(a.ReadMIB32(port, rtl8367.MIBOffIfInMulticastPkts)),
		InBcast:     uint64(a.ReadMIB32(port, rtl8367.MIBOffIfInBroadcastPkts)),
		OutOctets:   a.ReadMIB64(port, rtl8367.MIBOffIfOutOctets),
		OutUcast:    uint64(a.ReadMIB32(port, rtl8367.MIBOffIfOutUcastPkts)),
		OutMcast:    uint64(a.ReadMIB32(port, rtl8367.MIBOffIfOutMulticastPkts)),
		OutBcast:    uint64(a.ReadMIB32(port, rtl8367.MIBOffIfOutBroadcastPkts)),
		InDiscards:  a.ReadMIB32(port, rtl8367.MIBOffDot1dTpPortInDiscards),
		DropEvents:  a.ReadMIB32(port, rtl8367.MIBOffEtherStatsDropEvents),
		OutDiscards: a.ReadMIB32(port, rtl8367.MIBOffIfOutDiscards),
	}
}

func TestFabricConformance(t *testing.T) {
	targets := []fabricconf.Target{
		{
			Name:   "RTL8373",
			Family: chip.FamilyRTL837x,
			Model:  chip.ModelRTL8373,
			PortA:  0,
			PortB:  4,
			PortC:  8,
			New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
				t.Helper()
				f, err := rtl837x.NewFabric(fabric.Config{ChipID: chip.IDRTL8373, SwitchMAC: switchMAC}, fabric.Callbacks{})
				if err != nil {
					t.Fatalf("rtl837x.NewFabric: %v", err)
				}
				a := f.(*rtl837x.Fabric).ASIC
				enableRTL837xNICAndTrap(a)
				// Conformance PortAdminDisableAndLinkSpeed verifies dst-admin-disabled without link-down auto-flush.
				a.Regs[rtl837x.RegL2Ctrl] |= regmap.RTL837xL2CtrlLinkDownAgeoutDisBit
				return f
			},
			PrepareL2:           prepareRTL837xVendorL2,
			SetPortAdmin:        setRTL837xPortAdmin,
			ReadPortLink:        readRTL837xPortLink,
			ConfigureVLAN:       configureRTL837xVLAN,
			SetPortVLAN:         setRTL837xPortVLAN,
			SetPortIsolation:    setRTL837xPortIsolation,
			AddStaticMAC:        addRTL837xStaticMAC,
			LookupMAC:           lookupRTL837xMAC,
			FlushMACs:           flushRTL837xMACs,
			SetFastAging:        setRTL837xFastAging,
			SetPortLearnLimit:   setRTL837xPortLearnLimit,
			SetPortSTPState:     setRTL837xPortSTPState,
			SetRMAAction:        setRTL837xRMAAction,
			SetLAGGroup:         setRTL837xLAGGroup,
			SetIGMPAction:       setRTL837xIGMPAction,
			AddL2Multicast:      addRTL837xL2Multicast,
			AddIPv4Multicast:    addRTL837xIPv4Multicast,
			SetUnknownFloodMask: setRTL837xUnknownFloodMask,
			ConfigureRLDP:       configureRTL837xRLDP,
			ReadRLDPLoopedMask:  readRTL837xRLDPLoopedMask,
			ReadPortMIB:         readRTL837xPortMIB,
		},
		{
			Name:   "RTL8372",
			Family: chip.FamilyRTL837x,
			Model:  chip.ModelRTL8372,
			PortA:  3,
			PortB:  5,
			PortC:  8,
			New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
				t.Helper()
				f, err := rtl837x.NewFabric(fabric.Config{ChipID: chip.IDRTL8372, SwitchMAC: switchMAC}, fabric.Callbacks{})
				if err != nil {
					t.Fatalf("rtl837x.NewFabric: %v", err)
				}
				a := f.(*rtl837x.Fabric).ASIC
				enableRTL837xNICAndTrap(a)
				// Conformance PortAdminDisableAndLinkSpeed verifies dst-admin-disabled without link-down auto-flush.
				a.Regs[rtl837x.RegL2Ctrl] |= regmap.RTL837xL2CtrlLinkDownAgeoutDisBit
				return f
			},
			PrepareL2:           prepareRTL837xVendorL2,
			SetPortAdmin:        setRTL837xPortAdmin,
			ReadPortLink:        readRTL837xPortLink,
			ConfigureVLAN:       configureRTL837xVLAN,
			SetPortVLAN:         setRTL837xPortVLAN,
			SetPortIsolation:    setRTL837xPortIsolation,
			AddStaticMAC:        addRTL837xStaticMAC,
			LookupMAC:           lookupRTL837xMAC,
			FlushMACs:           flushRTL837xMACs,
			SetFastAging:        setRTL837xFastAging,
			SetPortLearnLimit:   setRTL837xPortLearnLimit,
			SetPortSTPState:     setRTL837xPortSTPState,
			SetRMAAction:        setRTL837xRMAAction,
			SetLAGGroup:         setRTL837xLAGGroup,
			SetIGMPAction:       setRTL837xIGMPAction,
			AddL2Multicast:      addRTL837xL2Multicast,
			AddIPv4Multicast:    addRTL837xIPv4Multicast,
			SetUnknownFloodMask: setRTL837xUnknownFloodMask,
			ConfigureRLDP:       configureRTL837xRLDP,
			ReadRLDPLoopedMask:  readRTL837xRLDPLoopedMask,
			ReadPortMIB:         readRTL837xPortMIB,
		},
		{
			Name:   "RTL8370B",
			Family: chip.FamilyRTL8367,
			Model:  chip.ModelRTL8370B,
			PortA:  0,
			PortB:  3,
			PortC:  7,
			New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
				t.Helper()
				f, err := rtl8367.NewFabric(fabric.Config{ChipID: uint32(chip.IDRTL8370B), SwitchMAC: switchMAC}, fabric.Callbacks{})
				if err != nil {
					t.Fatalf("rtl8367.NewFabric: %v", err)
				}
				return f
			},
			SetPortAdmin:        setRTL8367PortAdmin,
			ReadPortLink:        readRTL8367PortLink,
			ConfigureVLAN:       configureRTL8367VLAN,
			SetPortVLAN:         setRTL8367PortVLAN,
			SetPortIsolation:    setRTL8367PortIsolation,
			AddStaticMAC:        addRTL8367StaticMAC,
			LookupMAC:           lookupRTL8367MAC,
			FlushMACs:           flushRTL8367MACs,
			SetFastAging:        setRTL8367FastAging,
			SetPortLearnLimit:   setRTL8367PortLearnLimit,
			SetPortSTPState:     setRTL8367PortSTPState,
			SetRMAAction:        setRTL8367RMAAction,
			SetLAGGroup:         setRTL8367LAGGroup,
			SetIGMPAction:       setRTL8367IGMPAction,
			AddL2Multicast:      addRTL8367L2Multicast,
			AddIPv4Multicast:    addRTL8367IPv4Multicast,
			SetUnknownFloodMask: setRTL8367UnknownFloodMask,
			ConfigureRLDP:       configureRTL8367RLDP,
			ReadRLDPLoopedMask:  readRTL8367RLDPLoopedMask,
			ReadPortMIB:         readRTL8367PortMIB,
		},
		{
			Name:   "RTL8367C",
			Family: chip.FamilyRTL8367,
			Model:  chip.ModelRTL8367C,
			PortA:  0,
			PortB:  2,
			PortC:  4,
			New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
				t.Helper()
				f, err := rtl8367.NewFabric(fabric.Config{ChipID: uint32(chip.IDRTL8367C), SwitchMAC: switchMAC}, fabric.Callbacks{})
				if err != nil {
					t.Fatalf("rtl8367.NewFabric: %v", err)
				}
				// Conformance PortAdminDisableAndLinkSpeed verifies dst-admin-disabled without link-down auto-flush.
				a := f.(*rtl8367.Fabric).ASIC
				a.WriteReg16(rtl8367.RegLUTCfg, a.ReadReg16(rtl8367.RegLUTCfg)&^rtl8367.LUTCfgLinkDownAgeoutBit)
				return f
			},
			SetPortAdmin:        setRTL8367PortAdmin,
			ReadPortLink:        readRTL8367PortLink,
			ConfigureVLAN:       configureRTL8367VLAN,
			SetPortVLAN:         setRTL8367PortVLAN,
			SetPortIsolation:    setRTL8367PortIsolation,
			AddStaticMAC:        addRTL8367StaticMAC,
			LookupMAC:           lookupRTL8367MAC,
			FlushMACs:           flushRTL8367MACs,
			SetFastAging:        setRTL8367FastAging,
			SetPortLearnLimit:   setRTL8367PortLearnLimit,
			SetPortSTPState:     setRTL8367PortSTPState,
			SetRMAAction:        setRTL8367RMAAction,
			SetLAGGroup:         setRTL8367LAGGroup,
			SetIGMPAction:       setRTL8367IGMPAction,
			AddL2Multicast:      addRTL8367L2Multicast,
			AddIPv4Multicast:    addRTL8367IPv4Multicast,
			SetUnknownFloodMask: setRTL8367UnknownFloodMask,
			ConfigureRLDP:       configureRTL8367RLDP,
			ReadRLDPLoopedMask:  readRTL8367RLDPLoopedMask,
			ReadPortMIB:         readRTL8367PortMIB,
		},
	}

	for _, target := range targets {
		fabricconf.Run(t, target)
	}
}
