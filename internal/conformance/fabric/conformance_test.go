package fabricconf_test

import (
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/soc"
)

func enableRTL837xNICAndTrap(a *rtl837x.ASIC) {
	a.Regs[rtl837x.RegExtCPUCtrl] = rtl837x.CPUPort
	a.Regs[rtl837x.RegNICRXCtrl] |= rtl837x.NICRXCtrlEnBit
	a.Regs[rtl837x.RegNICTXCtrl] |= rtl837x.NICTXCtrlEnBit
	a.Regs[rtl837x.RegCPUTagCtrl] = rtl837x.CPUTagIntEnBit
	a.Regs[rtl837x.RegCPUTagAwareCtrl] = 1 << rtl837x.CPUPort
	a.Regs[rtl837x.RegVLANPortEgrTag] = 0
}

func prepareRTL837xVendorL2(f fabric.Fabric) {
	rf := f.(*rtl837x.Fabric)
	a := rf.ASIC
	enableRTL837xNICAndTrap(a)
	topo := rf.Topology()
	allPorts := uint32(topo.FrontPortMask) | (uint32(1) << topo.CPUPort)

	a.VLANTable[1] = rtl837x.VLANTableIVLBit | allPorts | (allPorts << 10)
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

func readRTL837xPortLink(f fabric.Fabric, port uint8) portLinkState {
	a := f.(*rtl837x.Fabric).ASIC
	bit := uint32(1) << port
	up := a.Regs[rtl837x.RegLinksSts]&bit != 0
	if !up {
		return portLinkState{}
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
	return portLinkState{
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

func readRTL8367PortLink(f fabric.Fabric, port uint8) portLinkState {
	a := f.(*rtl8367.Fabric).ASIC
	st := a.ReadReg16(rtl8367.RegPort0Status + uint16(port))
	if st&rtl8367.PortStatusLinkBit == 0 {
		return portLinkState{}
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
	return portLinkState{
		Up:         true,
		Speed:      spd,
		FullDuplex: st&rtl8367.PortStatusDuplexBit != 0,
		TXPause:    st&rtl8367.PortStatusTXPauseBit != 0,
		RXPause:    st&rtl8367.PortStatusRXPauseBit != 0,
	}
}

func configureRTL837xVLAN(f fabric.Fabric, vid, mbr, untag uint16) {
	a := f.(*rtl837x.Fabric).ASIC
	a.VLANTable[vid&0x0FFF] = rtl837x.VLANTableIVLBit | uint32(mbr&0x3FF) | (uint32(untag&0x3FF) << 10)
}

func setRTL837xPortVLAN(f fabric.Fabric, port uint8, pvid uint16, aft fabric.AcceptFrameType, ingressFilter bool) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegVLANCtrl] |= 1 << 2
	a.Regs[rtl837x.RegVLANPortEgrTag] &^= rtl837x.VLANPortEgrTagModeMask << (2 * port)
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
		a.Regs[rtl837x.RegL2PortLimitAct] = rtl837x.L2LimitActDrop
	} else {
		a.Regs[rtl837x.RegL2PortLimitAct] = rtl837x.L2LimitActForward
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
	a.WriteReg16(reg, (v&^rtl8367.RMAOpMask)|(uint16(action&3)<<rtl8367.RMAOpShift))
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

func readRTL837xPortMIB(f fabric.Fabric, port uint8) portMIBSnapshot {
	a := f.(*rtl837x.Fabric).ASIC
	disc := readRTL837xStat(a, port, rtl837x.MIBOutDiscards)
	return portMIBSnapshot{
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

func readRTL8367PortMIB(f fabric.Fabric, port uint8) portMIBSnapshot {
	a := f.(*rtl8367.Fabric).ASIC
	return portMIBSnapshot{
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

func newRTL837xTarget(name string, model chip.ModelSpec, portA, portB, portC uint8) fabricTarget {
	return fabricTarget{
		Name:   name,
		Family: chip.FamilyRTL837x,
		Model:  model,
		PortA:  portA,
		PortB:  portB,
		PortC:  portC,
		New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
			t.Helper()
			f, err := rtl837x.NewFabric(fabric.Config{ChipID: model.ID, SwitchMAC: switchMAC}, fabric.Callbacks{})
			if err != nil {
				t.Fatalf("rtl837x.NewFabric: %v", err)
			}
			a := f.(*rtl837x.Fabric).ASIC
			enableRTL837xNICAndTrap(a)
			// Conformance PortAdminDisableAndLinkSpeed verifies dst-admin-disabled without link-down auto-flush.
			a.Regs[rtl837x.RegL2Ctrl] |= rtl837x.L2CtrlLinkDownAgeoutDisBit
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
	}
}

func newRTL8367Target(name string, model chip.ModelSpec, portA, portB, portC uint8, disableLinkDownAgeout bool) fabricTarget {
	return fabricTarget{
		Name:   name,
		Family: chip.FamilyRTL8367,
		Model:  model,
		PortA:  portA,
		PortB:  portB,
		PortC:  portC,
		New: func(t *testing.T, switchMAC [6]byte) fabric.Fabric {
			t.Helper()
			f, err := rtl8367.NewFabric(fabric.Config{ChipID: uint32(model.ID), SwitchMAC: switchMAC}, fabric.Callbacks{})
			if err != nil {
				t.Fatalf("rtl8367.NewFabric: %v", err)
			}
			if disableLinkDownAgeout {
				// Conformance PortAdminDisableAndLinkSpeed verifies dst-admin-disabled without link-down auto-flush.
				a := f.(*rtl8367.Fabric).ASIC
				a.WriteReg16(rtl8367.RegLUTCfg, a.ReadReg16(rtl8367.RegLUTCfg)&^rtl8367.LUTCfgLinkDownAgeoutBit)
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
	}
}

func TestFabricConformance(t *testing.T) {
	targets := []fabricTarget{
		newRTL837xTarget("RTL8373", chip.ModelRTL8373, 0, 4, 8),
		newRTL837xTarget("RTL8372", chip.ModelRTL8372, 3, 5, 8),
		newRTL8367Target("RTL8370B", chip.ModelRTL8370B, 0, 3, 7, false),
		newRTL8367Target("RTL8367C", chip.ModelRTL8367C, 0, 2, 4, true),
	}

	for _, target := range targets {
		runFabricConformance(t, target)
	}
}

func TestRTL837xConformanceEdgeCases(t *testing.T) {
	models := []struct {
		name  string
		model chip.ModelSpec
		portA uint8
		portB uint8
		portC uint8
	}{
		{"RTL8373", chip.ModelRTL8373, 0, 4, 8},
		{"RTL8372", chip.ModelRTL8372, 3, 5, 8},
	}

	swMAC := [6]byte{0x02, 0x50, 0x45, 0x00, 0x00, 0x99}
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	bpdu := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	cpuPort := uint8(rtl837x.CPUPort)
	cpuMask := uint16(1) << cpuPort

	newFab := func(t *testing.T, model chip.ModelSpec) (*rtl837x.Fabric, *rtl837x.ASIC) {
		t.Helper()
		f := rtl837x.New(fabric.Config{ChipID: model.ID, SwitchMAC: swMAC}, fabric.Callbacks{})
		prepareRTL837xVendorL2(f)
		// Enable copper SMI mode on port 4/5 so copper AN mismatch tests can drop link cleanly.
		f.ASIC.WriteReg(rtl837x.RegSMIPortMask, 0xFF)
		return f, f.ASIC
	}

	for _, tc := range models {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("LinkAndAttachmentGate", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)

				// PortB attached-but-link-down via copper AN mismatch (2.5G only vs 1G peer); PortC unattached.
				f.SetPortAttached(tc.portB, true)
				a.WriteSMI(1<<tc.portB, 7, 0x0000, 0x1200)
				a.WriteSMI(1<<tc.portB, 7, 0x0020, 0x0080)
				a.WriteSMI(1<<tc.portB, 31, 0xA412, 0x0000)
				a.WriteSMI(1<<tc.portB, 7, 0x0010, 0x0000)
				f.SetPortSpeed(tc.portB, soc.Speed1000M)

				if got := f.PortAttachedMask(); got != (1<<tc.portA)|(1<<tc.portB) {
					t.Fatalf("PortAttachedMask() = %#x, want PortA|PortB (%#x)", got, (1<<tc.portA)|(1<<tc.portB))
				}
				if got := f.AdminEnabledMask(); got&(1<<tc.portB) == 0 || got&cpuMask == 0 {
					t.Fatalf("AdminEnabledMask() = %#x, want PortB and CPU set", got)
				}
				if got := f.LinkUpMask(); got != (1<<tc.portA)|cpuMask {
					t.Fatalf("LinkUpMask() = %#x, want PortA|CPU (%#x)", got, (1<<tc.portA)|cpuMask)
				}

				for _, down := range []uint8{tc.portB, tc.portC} {
					if f.IngressActive(down) {
						t.Fatalf("IngressActive(%d) = true while link-down", down)
					}
					if out := f.Ingress(down, makeFrame(bcast, macB, 0x0806)); len(out) != 0 {
						t.Fatalf("link-down port %d forwarded broadcast: %+v", down, out)
					}
					if out := f.Ingress(down, makeFrame(bcast, macB, 0x0806)[:10]); len(out) != 0 {
						t.Fatalf("link-down port %d accepted runt: %+v", down, out)
					}
					if a.MIB[down][rtl837x.MIBRxGoodCnt] != 0 || uint32(a.MIB[down][rtl837x.MIBOutDiscards]) != 0 || a.MIB[down][rtl837x.MIBErrorCnt] != 0 {
						t.Fatalf("link-down port %d touched MIB counters: rx=%d disc=%d err=%d",
							down, a.MIB[down][rtl837x.MIBRxGoodCnt], a.MIB[down][rtl837x.MIBOutDiscards], a.MIB[down][rtl837x.MIBErrorCnt])
					}
					if _, ok := lookupRTL837xMAC(f, macB, 1); ok {
						t.Fatalf("link-down port %d learned macB", down)
					}
					// Flood from active PortA excludes down ports.
					if mask := egressPortMask(f.Ingress(tc.portA, makeFrame(bcast, macA, 0x0806))); mask&(1<<down) != 0 {
						t.Fatalf("broadcast flooded to link-down port %d: mask=%#x", down, mask)
					}
					// Static unicast to down port drops.
					addRTL837xStaticMAC(f, macC, 1, down)
					if out := f.Ingress(tc.portA, makeFrame(macC, macA, 0x0800)); len(out) != 0 {
						t.Fatalf("unicast to link-down port %d leaked: %+v", down, out)
					}
					// External trap target on down port drops.
					a.Regs[rtl837x.RegExtCPUCtrl] = uint32(down)
					if out := f.Ingress(tc.portA, makeFrame(bpdu, macA, 0x0026)); len(out) != 0 {
						t.Fatalf("trap to link-down port %d leaked: %+v", down, out)
					}
					a.Regs[rtl837x.RegExtCPUCtrl] = uint32(cpuPort)

					// CPUTX to down port drops and increments CPUPort InDiscard, NOT destination OutDiscard.
					cpuDiscBefore := uint32(a.MIB[cpuPort][rtl837x.MIBOutDiscards])
					if out := f.CPUTX(makeFrame(macC, swMAC, 0x0800), soc.CPUTag{Allow: false, PortMask: 1 << down}, true); len(out) != 0 {
						t.Fatalf("CPUTX ALLOW=0 to down port %d leaked: %+v", down, out)
					}
					if out := f.CPUTX(makeFrame(macC, swMAC, 0x0800), soc.CPUTag{Allow: true, PortMask: 1 << down}, true); len(out) != 0 {
						t.Fatalf("CPUTX ALLOW=1 to down port %d leaked: %+v", down, out)
					}
					if out := f.CPUTX(makeFrame(macC, swMAC, 0x0800), soc.CPUTag{}, false); len(out) != 0 {
						t.Fatalf("untagged CPUTX to down port %d leaked: %+v", down, out)
					}
					if got := uint32(a.MIB[cpuPort][rtl837x.MIBOutDiscards]); got != cpuDiscBefore+3 {
						t.Fatalf("CPU InDiscard after 3 drops to down port %d = %d, want %d", down, got, cpuDiscBefore+3)
					}
					if got := a.MIB[down][rtl837x.MIBOutDiscards] >> 32; got != 0 {
						t.Fatalf("down port %d OutDiscard = %d, want 0", down, got)
					}
				}
			})

			t.Run("VLANEdgeCases", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				f.SetPortAttached(tc.portC, true)

				// Current [RS] model: known unicast skips egress VLAN membership check (both IVL igr-filter off and SVL).
				a.VLANTable[10] = rtl837x.VLANTableIVLBit | (1 << tc.portA) | (1 << tc.portB)
				a.VLANTable[20] = (3 << 20) | (1 << tc.portA) | (1 << tc.portB) // SVL FID=3
				a.VLANTable[30] = (3 << 20) | (1 << tc.portB) | (1 << tc.portC) // SVL FID=3
				a.Regs[rtl837x.RegVLANPortIgrFltr] = 0

				addRTL837xStaticMAC(f, macC, 10, tc.portC)
				if got := egressPortMask(f.Ingress(tc.portA, makeTaggedFrame(macC, macA, 10, 0x0800))); got != 1<<tc.portC {
					t.Fatalf("IVL known unicast to non-member (igr filter off) = %#x, want PortC", got)
				}
				f.Ingress(tc.portC, makeTaggedFrame(bcast, macB, 30, 0x0806)) // learn macB on PortC in SVL FID=3
				if got := egressPortMask(f.Ingress(tc.portA, makeTaggedFrame(macB, macA, 20, 0x0800))); got != 1<<tc.portC {
					t.Fatalf("SVL cross-VLAN known unicast = %#x, want PortC", got)
				}

				// Flooding with CVLAN_FILTER (RegVLANCtrl bit 2) off: populated VLAN floods members, empty VLAN drops.
				a.Regs[rtl837x.RegVLANCtrl] &^= 1 << 2
				if got := egressPortMask(f.Ingress(tc.portA, makeTaggedFrame(bcast, macA, 10, 0x0806))); got != 1<<tc.portB {
					t.Fatalf("CVLAN_FILTER=0 populated VID 10 flood = %#x, want PortB", got)
				}
				if out := f.Ingress(tc.portA, makeTaggedFrame(bcast, macA, 404, 0x0806)); len(out) != 0 {
					t.Fatalf("CVLAN_FILTER=0 empty VID 404 flood = %+v, want empty", out)
				}
			})

			t.Run("TrapHairpinAndExtCPU", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				f.SetPortAttached(tc.portC, true)

				// Overlapping trunk groups: {A,B} and {B,C} -> trunkOf(A) = {A,B}, trunkOf(B) = {A,B,C}.
				setRTL837xLAGGroup(f, 0, (1<<tc.portA)|(1<<tc.portB), fabric.LAGHashSMAC)
				setRTL837xLAGGroup(f, 1, (1<<tc.portB)|(1<<tc.portC), fabric.LAGHashSMAC)
				a.Regs[rtl837x.RegIGMPTrapCtrl] = rtl837x.IGMPTrapIntCPUBit | rtl837x.IGMPTrapExtCPUBit
				setRTL837xIGMPAction(f, tc.portB, fabric.IGMPv2, fabric.IGMPActionTrap)

				igmp := makeIGMPv2Report([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, macA, [4]byte{10, 0, 0, 1}, [4]byte{239, 1, 2, 3})
				for _, targetPort := range []uint8{tc.portB, tc.portA, tc.portC} {
					a.Regs[rtl837x.RegExtCPUCtrl] = uint32(targetPort)
					setRTL837xPortLearnLimit(f, tc.portB, 0x1040, true)
					if out := f.Ingress(tc.portB, makeFrame(bpdu, macA, 0x0026)); len(out) != 0 {
						t.Fatalf("BPDU trap hairpinned to %d from %d: %+v", targetPort, tc.portB, out)
					}
					// Dual INT|EXT IGMP delivers internal CPU only when ext target hairpins.
					if out := f.Ingress(tc.portB, igmp); len(out) != 1 || out[0].Port != cpuPort {
						t.Fatalf("dual IGMP trap with hairpin ext=%d = %+v, want [CPU] only", targetPort, out)
					}
					setRTL837xPortLearnLimit(f, tc.portB, 0, true)
					a.Regs[rtl837x.RegL2PortLimitAct] = rtl837x.L2LimitActTrap
					freshSA := [6]byte{0x02, 0x99, 0x00, 0x00, 0x00, targetPort}
					if out := f.Ingress(tc.portB, makeFrame(macC, freshSA, 0x0800)); len(out) != 0 {
						t.Fatalf("learn-limit trap hairpinned to %d from %d: %+v", targetPort, tc.portB, out)
					}
				}
			})

			t.Run("FrameSizeAndMIBConservation", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				f.SetPortAttached(tc.portC, true)

				a.Regs[rtl837x.RegVLANPortEgrTag] = (uint32(fabric.EgressTagKeepFormat) << (2 * tc.portB)) |
					(uint32(fabric.EgressTagRealKeepFormat) << (2 * tc.portC))
				a.Regs[rtl837x.RegCPUTagCtrl] |= rtl837x.CPUTagExtEnBit

				// 14B, 18B tagged, 42B, and 59B frames pad to >= 60B on every egress path.
				shortFrames := [][]byte{
					makeFrame(bcast, macA, 0x0806)[:14],
					makeTaggedFrame(bcast, macA, 1, 0x0806)[:18],
					makeFrame(bcast, macA, 0x0806)[:42],
					makeFrame(bcast, macA, 0x0806)[:59],
				}
				for _, sf := range shortFrames {
					out := f.Ingress(tc.portA, sf)
					for _, e := range out {
						if len(e.Frame) < 60 {
							t.Fatalf("short frame len=%d egressed port %d at len=%d (<60)", len(sf), e.Port, len(e.Frame))
						}
					}
					out = f.CPUTX(sf, soc.CPUTag{Allow: false, Flags: soc.CPUTagKeep, PortMask: 1 << tc.portB}, true)
					if len(out) != 1 || len(out[0].Frame) < 60 {
						t.Fatalf("CPUTX KEEP short frame len=%d = %+v", len(sf), out)
					}
				}
				// External CPU trap with EXT_CPUTAG_EN produces >= 68B (60B padded + 8B 0x8899 tag).
				a.Regs[rtl837x.RegExtCPUCtrl] = uint32(tc.portC)
				if out := f.Ingress(tc.portA, makeFrame(bpdu, macA, 0x0026)[:14]); len(out) != 1 || len(out[0].Frame) < 68 {
					t.Fatalf("ext CPU trap 14B frame len = %d, want >= 68", len(out[0].Frame))
				}
				a.Regs[rtl837x.RegExtCPUCtrl] = uint32(cpuPort)

				// <14B and truncated 16B 0x8100 runts increment RxErrorCnt only.
				errBefore := a.MIB[tc.portA][rtl837x.MIBErrorCnt] >> 32
				rxBefore := a.MIB[tc.portA][rtl837x.MIBRxGoodCnt]
				discBefore := uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards])
				f.Ingress(tc.portA, make([]byte, 13))
				truncTag := make([]byte, 16)
				binary.BigEndian.PutUint16(truncTag[12:14], 0x8100)
				f.Ingress(tc.portA, truncTag)
				if a.MIB[tc.portA][rtl837x.MIBErrorCnt]>>32 != errBefore+2 ||
					a.MIB[tc.portA][rtl837x.MIBRxGoodCnt] != rxBefore ||
					uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]) != discBefore {
					t.Fatalf("runt MIB wrong: err=%d rx=%d disc=%d",
						a.MIB[tc.portA][rtl837x.MIBErrorCnt]>>32, a.MIB[tc.portA][rtl837x.MIBRxGoodCnt], uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]))
				}

				// Egress length after tag insert near RegMACL2PortMaxLen (TAG_INC=1, Giga=100B wire).
				a.VLANTable[1] = rtl837x.VLANTableIVLBit | uint32(tc.model.FrontPortMask) | uint32(cpuMask) // all tagged
				a.Regs[rtl837x.RegVLANPortEgrTag] = 0
				a.Regs[rtl837x.RegMACL2PortMaxLen+(uint16(tc.portA)<<8)] = rtl837x.MACL2PortMaxLenTagIncBit | (100 << 14) | 100
				f96 := make([]byte, 96)
				copy(f96[0:6], bcast[:])
				copy(f96[6:12], macA[:])
				binary.BigEndian.PutUint16(f96[12:14], 0x0800)
				out96 := f.Ingress(tc.portA, f96)
				if len(out96) == 0 || len(out96[0].Frame) != 100 {
					t.Fatalf("96B untagged at 100B limit = len %d, want 100B tagged egress", len(out96[0].Frame))
				}
				f97 := make([]byte, 97)
				copy(f97, f96)
				rxBefore = a.MIB[tc.portA][rtl837x.MIBRxGoodCnt]
				discBefore = uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards])
				if out := f.Ingress(tc.portA, f97); len(out) != 0 {
					t.Fatalf("97B untagged exceeded 100B wire limit yet forwarded: %+v", out)
				}
				if a.MIB[tc.portA][rtl837x.MIBRxGoodCnt] != rxBefore+1 || uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]) != discBefore+1 {
					t.Fatalf("97B oversize did not increment both RxGoodCnt and InDiscard")
				}

				// Full MIB conservation including consumed RLDP probe.
				a.WriteReg(rtl837x.RegStatReset, 1)
				configureRTL837xRLDP(f, true, 1000, [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66})
				probes := f.SecondTick()
				if len(probes) == 0 {
					t.Fatal("expected RLDP probes")
				}
				if out := f.Ingress(tc.portA, probes[0].Frame); len(out) != 0 {
					t.Fatalf("own RLDP probe forwarded: %+v", out)
				}
				if a.Consumed[tc.portA] != 1 || a.MIB[tc.portA][rtl837x.MIBRxGoodCnt] != 1 || uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]) != 0 {
					t.Fatalf("RLDP probe conservation wrong: consumed=%d rx=%d disc=%d",
						a.Consumed[tc.portA], a.MIB[tc.portA][rtl837x.MIBRxGoodCnt], uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]))
				}
			})

			t.Run("L2TableEdgeCases", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				f.SetPortAttached(tc.portC, true)

				// Static entry with out-of-range port (10 and 15) drops cleanly with InDiscard.
				for i, badPort := range []uint8{10, 15} {
					badMAC := [6]byte{0x02, 0xEE, 0, 0, 0, byte(i)}
					addRTL837xStaticMAC(f, badMAC, 1, badPort)
					discBefore := uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards])
					if out := f.Ingress(tc.portA, makeFrame(badMAC, macA, 0x0800)); len(out) != 0 {
						t.Fatalf("static out-of-range port %d forwarded: %+v", badPort, out)
					}
					if uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]) != discBefore+1 {
						t.Fatalf("static out-of-range port %d did not increment InDiscard", badPort)
					}
				}

				// Learn limit on station move across all 3 RegL2PortLimitAct modes.
				f.Ingress(tc.portA, makeFrame(bcast, macA, 0x0806))
				a.Regs[rtl837x.RegL2PortLearnLimit+4*uint16(tc.portB)] = 0
				for _, act := range []uint32{rtl837x.L2LimitActForward, rtl837x.L2LimitActDrop, rtl837x.L2LimitActTrap} {
					a.Regs[rtl837x.RegL2PortLimitAct] = act
					out := f.Ingress(tc.portB, makeFrame(bcast, macA, 0x0806))
					if p, ok := lookupRTL837xMAC(f, macA, 1); !ok || p != tc.portA {
						t.Fatalf("act=%d move altered macA port = (%d, %v), want %d", act, p, ok, tc.portA)
					}
					switch act {
					case rtl837x.L2LimitActForward:
						if len(out) == 0 {
							t.Fatalf("act=Forward dropped station move")
						}
					case rtl837x.L2LimitActDrop:
						if len(out) != 0 {
							t.Fatalf("act=Drop forwarded station move: %+v", out)
						}
					case rtl837x.L2LimitActTrap:
						if egressPortMask(out) != cpuMask {
							t.Fatalf("act=Trap egress = %#x, want CPU", egressPortMask(out))
						}
					}
				}

				// Flush mode 3 (default branch -> flush by port).
				a.Regs[rtl837x.RegL2FlushMode] = 3
				a.WriteReg(rtl837x.RegL2FlushCtrl, 0x10000|(1<<tc.portA))
				if _, ok := lookupRTL837xMAC(f, macA, 1); ok {
					t.Fatal("flush mode 3 did not clear dynamic entry on PortA")
				}

				// Read methods 3..7 with entry past highestL2Idx wrap when matching entry exists and miss cleanly when none.
				addRTL837xStaticMAC(f, macB, 1, tc.portB)
				for _, method := range []uint32{3, 4, 5, 6, 7} {
					a.Regs[rtl837x.RegTblData0] = (method << 14) | (uint32(tc.portB) << rtl837x.TblData0PortNumShift)
					a.WriteReg(rtl837x.RegTblCtrl, (4090<<16)|(0x04<<8)|0x01)
					hit := a.Regs[rtl837x.RegTblData0]&(1<<12) != 0
					wantHit := method == 3 || method == 7
					if hit != wantHit {
						t.Fatalf("read method %d from past highestL2Idx: hit=%v, want %v", method, hit, wantHit)
					}
				}
			})

			t.Run("OverlappingLAGGroups", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				f.SetPortAttached(tc.portC, true)

				setRTL837xLAGGroup(f, 0, (1<<tc.portA)|(1<<tc.portB), fabric.LAGHashSMAC)
				setRTL837xLAGGroup(f, 1, (1<<tc.portB)|(1<<tc.portC), fabric.LAGHashSMAC)

				// Flood from B suppresses both A and C (union {A,B,C}).
				if got := egressPortMask(f.Ingress(tc.portB, makeFrame(bcast, macB, 0x0806))) & tc.model.FrontPortMask; got&((1<<tc.portA)|(1<<tc.portB)|(1<<tc.portC)) != 0 {
					t.Fatalf("overlap flood from B leaked into union trunk: %#x", got)
				}
				// Re-seeing macB on A or C keeps macB pinned on B.
				f.Ingress(tc.portA, makeFrame(bcast, macB, 0x0806))
				f.Ingress(tc.portC, makeFrame(bcast, macB, 0x0806))
				if p, ok := lookupRTL837xMAC(f, macB, 1); !ok || p != tc.portB {
					t.Fatalf("macB moved within overlapping LAG to (%d, %v), want %d", p, ok, tc.portB)
				}
				// Known unicast from A to macB (on trunk mate B) drops.
				if out := f.Ingress(tc.portA, makeFrame(macB, macA, 0x0800)); len(out) != 0 {
					t.Fatalf("unicast A -> trunk mate B leaked: %+v", out)
				}
				// Check RegExtCPUCtrl trap suppression against union trunk {A,B,C}.
				a.Regs[rtl837x.RegExtCPUCtrl] = uint32(tc.portC)
				if out := f.Ingress(tc.portB, makeFrame(bpdu, macB, 0x0026)); len(out) != 0 {
					t.Fatalf("trap from B hairpinned to overlapping trunk mate C: %+v", out)
				}
			})

			t.Run("ResetEdgeCases", func(t *testing.T) {
				f, a := newFab(t, tc.model)
				f.SetPortAttached(tc.portA, true)
				f.SetPortAttached(tc.portB, true)
				altMAC := [6]byte{0x02, 0xDE, 0xAD, 0xBE, 0xEF, 0x01}
				f.SetSwitchMAC(altMAC)

				// Combined reset bits: Chip|Switch, Chip|NIC|8051, NIC|8051.
				for _, bitsVal := range []uint32{
					rtl837x.ResetChipBit | rtl837x.ResetSwitchBit,
					rtl837x.ResetChipBit | rtl837x.ResetNICBit | rtl837x.Reset8051Bit,
				} {
					f.SetSwitchMAC(altMAC)
					a.WriteReg(rtl837x.RegReset, bitsVal)
					if got := f.SwitchMAC(); got != swMAC {
						t.Fatalf("Reset(0x%X) kept SwitchMAC %x, want baseMAC %x", bitsVal, got, swMAC)
					}
					wantSts := uint32(1<<tc.portA) | uint32(1<<tc.portB)
					if got := a.ReadReg(rtl837x.RegIntrLinkSts); got != wantSts {
						t.Fatalf("Reset(0x%X) RegIntrLinkSts = %#x, want %#x", bitsVal, got, wantSts)
					}
					if a.EX0Pending() {
						t.Fatalf("Reset(0x%X) left EX0Pending=true", bitsVal)
					}
					// Traffic in the post-reset pre-reconfigure window drops cleanly with intact MIB conservation.
					for _, frm := range [][]byte{
						makeFrame(bcast, macA, 0x0806),
						makeTaggedFrame(bcast, macA, 10, 0x0806),
						makeFrame(bpdu, macA, 0x0026),
					} {
						if out := f.Ingress(tc.portA, frm); len(out) != 0 {
							t.Fatalf("post-reset unconfigured switch forwarded %+v", out)
						}
					}
					if a.MIB[tc.portA][rtl837x.MIBRxGoodCnt] != 3 || uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]) != 3 {
						t.Fatalf("post-reset MIB conservation wrong: rx=%d disc=%d",
							a.MIB[tc.portA][rtl837x.MIBRxGoodCnt], uint32(a.MIB[tc.portA][rtl837x.MIBOutDiscards]))
					}
					if out := f.CPUTX(makeFrame(bcast, swMAC, 0x0806), soc.CPUTag{}, false); len(out) != 0 {
						t.Fatalf("post-reset unconfigured CPUTX forwarded %+v", out)
					}
				}

				// NIC|8051 combined reset invokes both NIC reset and CPU halt without resetting chip state.
				var nicResets, cpuHalts int
				a.OnNICReset = func() { nicResets++ }
				a.OnCPUHalt = func() { cpuHalts++ }
				a.WriteReg(rtl837x.RegReset, rtl837x.ResetNICBit|rtl837x.Reset8051Bit)
				if nicResets != 1 || cpuHalts != 1 {
					t.Fatalf("NIC|8051 reset: nic=%d halt=%d, want (1, 1)", nicResets, cpuHalts)
				}
			})
		})
	}
}
