package fabricconf_test

import (
	"testing"

	fabricconf "github.com/brennoo/rtl51/internal/conformance/fabric"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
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
			PrepareL2: prepareRTL837xVendorL2,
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
			PrepareL2: prepareRTL837xVendorL2,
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
		},
	}

	for _, target := range targets {
		fabricconf.Run(t, target)
	}
}
