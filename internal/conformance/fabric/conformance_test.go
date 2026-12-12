package fabricconf_test

import (
	"testing"

	fabricconf "github.com/brennoo/rtl51/internal/conformance/fabric"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/soc"
)

func prepareRTL837xVendorL2(f fabric.Fabric) {
	rf := f.(*rtl837x.Fabric)
	a := rf.ASIC
	topo := rf.Topology()
	allPorts := uint32(topo.FrontPortMask) | (uint32(1) << topo.CPUPort)

	a.VLANTable[1] = allPorts | (allPorts << 10)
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
		RXPause:    a.Regs[rtl837x.RegLinksPause]&(bit<<16) != 0,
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
	a.VLANTable[vid&0x0FFF] = uint32(mbr&0x3FF) | (uint32(untag&0x3FF) << 10)
}

func setRTL837xPortVLAN(f fabric.Fabric, port uint8, pvid uint16, aft fabric.AcceptFrameType, ingressFilter bool) {
	a := f.(*rtl837x.Fabric).ASIC
	a.Regs[rtl837x.RegVLANCtrl] |= 1 << 2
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
				return f
			},
			PrepareL2:        prepareRTL837xVendorL2,
			SetPortAdmin:     setRTL837xPortAdmin,
			ReadPortLink:     readRTL837xPortLink,
			ConfigureVLAN:    configureRTL837xVLAN,
			SetPortVLAN:      setRTL837xPortVLAN,
			SetPortIsolation: setRTL837xPortIsolation,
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
				return f
			},
			PrepareL2:        prepareRTL837xVendorL2,
			SetPortAdmin:     setRTL837xPortAdmin,
			ReadPortLink:     readRTL837xPortLink,
			ConfigureVLAN:    configureRTL837xVLAN,
			SetPortVLAN:      setRTL837xPortVLAN,
			SetPortIsolation: setRTL837xPortIsolation,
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
			SetPortAdmin:     setRTL8367PortAdmin,
			ReadPortLink:     readRTL8367PortLink,
			ConfigureVLAN:    configureRTL8367VLAN,
			SetPortVLAN:      setRTL8367PortVLAN,
			SetPortIsolation: setRTL8367PortIsolation,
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
				return f
			},
			SetPortAdmin:     setRTL8367PortAdmin,
			ReadPortLink:     readRTL8367PortLink,
			ConfigureVLAN:    configureRTL8367VLAN,
			SetPortVLAN:      setRTL8367PortVLAN,
			SetPortIsolation: setRTL8367PortIsolation,
		},
	}

	for _, target := range targets {
		fabricconf.Run(t, target)
	}
}
