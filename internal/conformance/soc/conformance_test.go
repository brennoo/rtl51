package socconf_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	socconf "github.com/brennoo/rtl51/internal/conformance/soc"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

func buildIdleImage() []byte {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], []byte{0x00, 0x80, 0xFE}) // NOP; SJMP $-2
	return raw
}

func makeARPRequest(srcMAC [6]byte) []byte {
	f := make([]byte, 60)
	copy(f[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(f[6:12], srcMAC[:])
	binary.BigEndian.PutUint16(f[12:14], 0x0806)
	binary.BigEndian.PutUint16(f[14:16], 1)
	binary.BigEndian.PutUint16(f[16:18], 0x0800)
	f[18], f[19] = 6, 4
	binary.BigEndian.PutUint16(f[20:22], 1)
	copy(f[22:28], srcMAC[:])
	copy(f[28:32], []byte{192, 168, 0, 1})
	copy(f[38:42], []byte{192, 168, 0, 2})
	return f
}

func newRTL837xInstance(t *testing.T, model chip.ModelSpec, portA, portB uint8) socconf.Instance {
	t.Helper()
	m, err := machine.New(buildIdleImage(), firmware.ImageInfo{
		Kind:           firmware.ImageKindFullUnmanaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: model.ID,
		IP:             []byte{192, 168, 0, 1},
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New(%s): %v", model.Name, err)
	}
	f := m.Fabric.(*rtl837x.Fabric)
	seedVLAN1 := func() {
		allPorts := uint32(model.FrontPortMask) | (uint32(1) << model.CPUPort)
		f.ASIC.VLANTable[1] = regmap.RTL837xVLANTableIVLBit | allPorts | (allPorts << 10)
		f.ASIC.Regs[rtl837x.RegVLANCtrl] = 1 << 2
		f.ASIC.Regs[rtl837x.RegVLANPortIgrFltr] = allPorts
		for p := range uint16(5) {
			f.ASIC.Regs[rtl837x.RegVLANPortPVID+4*p] = 0x001001
		}
		f.ASIC.Regs[rtl837x.RegExtCPUCtrl] = rtl837x.CPUPort
		f.ASIC.Regs[rtl837x.RegNICRXCtrl] |= regmap.RTL837xNICRXCtrlEnBit
		f.ASIC.Regs[rtl837x.RegNICTXCtrl] |= regmap.RTL837xNICTXCtrlEnBit
		f.ASIC.Regs[rtl837x.RegCPUTagCtrl] = regmap.RTL837xCPUTagIntEnBit
		f.ASIC.Regs[rtl837x.RegCPUTagAwareCtrl] = 1 << rtl837x.CPUPort
	}
	seedVLAN1()

	return socconf.Instance{
		SoC:                m,
		PortA:              portA,
		PortB:              portB,
		MgmtChip:           portA,
		ReinitL2AfterReset: seedVLAN1,
		MarkFlashByte: func(off int, val byte) {
			m.Flash.Data[off] = val
		},
		TriggerSoftReset: func() {
			f.ASIC.WriteReg(rtl837x.RegReset, rtl837x.ResetChipBit)
		},
		ResetCount: m.ResetCount,
		InjectCPUTXARP: func(srcMAC [6]byte) {
			eth := makeARPRequest(srcMAC)
			pkt := make([]byte, 8+len(eth))
			pkt[4], pkt[5] = byte(len(eth)), byte(len(eth)>>8)
			copy(pkt[8:], eth)
			xdata := make([]byte, 0x10000)
			copy(xdata[0x0200:], pkt)
			f.NIC.Core().WriteTXDMA(int(f.NIC.Core().TXSlot())*8, xdata, 0x0200, ((len(pkt)+7)/8)*8)
			f.NIC.HandleASICWrite(rtl837x.RegNICTXCmd, 1)
		},
		ArmAndClearEX1: func(arm bool) {
			if arm {
				f.ASIC.WriteReg(rtl837x.RegNICIntMsk, rtl837x.NICIntRXIE)
				m.CPU.SetRawSFR(mcs51.SFR_IE, 1<<2)
				m.CPU.SetRawSFR(mcs51.SFR_TCON, 0)
				return
			}
			m.CPU.SetRawSFR(mcs51.SFR_TCON, 0)
			f.ASIC.WriteReg(rtl837x.RegNICIntSts, rtl837x.NICIntRXIS)
			f.ASIC.WriteReg(rtl837x.RegNICRXCmd, 1)
		},
		IsEX1Asserted: func() bool {
			return m.CPU.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0
		},
		SetCPUIRAM: func(off uint16, val byte) { m.CPU.IRAM[off] = val },
		CPUIRAM:    func(off uint16) byte { return m.CPU.IRAM[off] },
	}
}

func newRTL8367Instance(t *testing.T, model chip.ModelSpec, portA, portB uint8) socconf.Instance {
	t.Helper()
	m, err := machine.New(buildIdleImage(), firmware.ImageInfo{
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: model.ID,
		IP:             []byte{192, 168, 0, 1},
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New(%s): %v", model.Name, err)
	}
	f := m.Fabric.(*rtl8367.Fabric)

	return socconf.Instance{
		SoC:      m,
		PortA:    portA,
		PortB:    portB,
		MgmtChip: portA,
		MarkFlashByte: func(off int, val byte) {
			m.Flash.Data[off] = val
		},
		TriggerSoftReset: func() {
			f.ASIC.WriteReg16(rtl8367.RegChipReset, rtl8367.ChipResetBit)
		},
		ResetCount: m.ResetCount,
		InjectCPUTXARP: func(srcMAC [6]byte) {
			eth := makeARPRequest(srcMAC)
			pkt := make([]byte, 8+len(eth))
			pkt[6], pkt[7] = byte(len(eth)>>8), byte(len(eth))
			copy(pkt[8:], eth)
			xdata := make([]byte, 0x10000)
			copy(xdata[0x0200:], pkt)
			f.NIC.Core().WriteTXDMA(int(f.NIC.Core().TXSlot())*8, xdata, 0x0200, ((len(pkt)+7)/8)*8)
			f.NIC.HandleASICWrite(rtl8367.RegNICTXCMDR, 1)
		},
		ArmAndClearEX1: func(arm bool) {
			if arm {
				f.ASIC.WriteReg16(rtl8367.RegNICIMR, rtl8367.NICIntRXIE)
				m.CPU.SetRawSFR(mcs51.SFR_IE, 1<<2)
				m.CPU.SetRawSFR(mcs51.SFR_TCON, 0)
				return
			}
			m.CPU.SetRawSFR(mcs51.SFR_TCON, 0)
			f.ASIC.WriteReg16(rtl8367.RegNICIMS, rtl8367.NICIntRXIS)
			f.ASIC.WriteReg16(rtl8367.RegNICRXCMDR, 1)
		},
		IsEX1Asserted: func() bool {
			return m.CPU.RawSFR(mcs51.SFR_TCON)&(1<<3) != 0
		},
		SetCPUIRAM: func(off uint16, val byte) { m.CPU.IRAM[off] = val },
		CPUIRAM:    func(off uint16) byte { return m.CPU.IRAM[off] },
	}
}

func TestSoCConformance(t *testing.T) {
	targets := []socconf.Target{
		{
			Name:                 "RTL8373",
			ExpectedNumChipPorts: chip.ModelRTL8373.NumChipPorts,
			ExpectedCPUPort:      chip.ModelRTL8373.CPUPort,
			ExpectedFrontMask:    chip.ModelRTL8373.FrontPortMask,
			ExpectedCyclesPerSec: rtl837x.CyclesPerSecond,
			New:                  func(t *testing.T) socconf.Instance { return newRTL837xInstance(t, chip.ModelRTL8373, 0, 4) },
		},
		{
			Name:                 "RTL8372",
			ExpectedNumChipPorts: chip.ModelRTL8372.NumChipPorts,
			ExpectedCPUPort:      chip.ModelRTL8372.CPUPort,
			ExpectedFrontMask:    chip.ModelRTL8372.FrontPortMask,
			ExpectedCyclesPerSec: rtl837x.CyclesPerSecond,
			New:                  func(t *testing.T) socconf.Instance { return newRTL837xInstance(t, chip.ModelRTL8372, 3, 5) },
		},
		{
			Name:                 "RTL8370B",
			ExpectedNumChipPorts: chip.ModelRTL8370B.NumChipPorts,
			ExpectedCPUPort:      chip.ModelRTL8370B.CPUPort,
			ExpectedFrontMask:    chip.ModelRTL8370B.FrontPortMask,
			ExpectedCyclesPerSec: 62_500_000 / 4,
			New:                  func(t *testing.T) socconf.Instance { return newRTL8367Instance(t, chip.ModelRTL8370B, 0, 3) },
		},
		{
			Name:                 "RTL8367C",
			ExpectedNumChipPorts: chip.ModelRTL8367C.NumChipPorts,
			ExpectedCPUPort:      chip.ModelRTL8367C.CPUPort,
			ExpectedFrontMask:    chip.ModelRTL8367C.FrontPortMask,
			ExpectedCyclesPerSec: 62_500_000 / 4,
			New:                  func(t *testing.T) socconf.Instance { return newRTL8367Instance(t, chip.ModelRTL8367C, 0, 2) },
		},
	}

	for _, target := range targets {
		socconf.Run(t, target)
	}
}
