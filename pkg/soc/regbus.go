package soc

import (
	"fmt"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// Switchcore / SerDes / SMI indirect-bus SFR addresses.
const (
	SFR_SDS_REG     byte = 0x93
	SFR_SDS_PAGE    byte = 0x94
	SFR_EXEC_GO     byte = 0xA0
	SFR_EXEC_STATUS byte = 0xA1
	SFR_REG_ADDRH   byte = 0xA2
	SFR_REG_ADDRL   byte = 0xA3
	SFR_DATA_24     byte = 0xA4
	SFR_DATA_16     byte = 0xA5
	SFR_DATA_8      byte = 0xA6
	SFR_DATA_0      byte = 0xA7
	SFR_SMI_REG_H   byte = 0xC2
	SFR_SMI_REG_L   byte = 0xC3
	SFR_SMI_DEV     byte = 0xC4
	SFR_SMI_PHYMASK byte = 0xC5

	// Split 16-bit register-bus staging aliases (write data in 0xA4:0xA5, read data in 0xA6:0xA7).
	SFR_REG_WR_H byte = SFR_DATA_24
	SFR_REG_WR_L byte = SFR_DATA_16
	SFR_REG_RD_H byte = SFR_DATA_8
	SFR_REG_RD_L byte = SFR_DATA_0
)

// SFR_EXEC_GO (0xA0) command opcodes.
const (
	ExecReadReg  byte = 1
	ExecWriteReg byte = 3
	ExecReadSDS  byte = 5
	ExecWriteSDS byte = 7
	ExecReadSMI  byte = 9
	ExecWriteSMI byte = 11
)

// RegBackend32 handles 32-bit switchcore register accesses triggered via AttachRegBus32.
type RegBackend32 interface {
	ReadReg(reg uint16) uint32
	WriteReg(reg uint16, val uint32)
}

// SDSBackend optionally handles indirect SerDes register accesses on a RegBackend32 target.
type SDSBackend interface {
	ReadSDS(sdsPage, sdsReg byte) uint16
	WriteSDS(sdsPage, sdsReg byte, val uint16)
}

// SMIBackend optionally handles Clause 45 / MDIO PHY accesses on a RegBackend32 target.
type SMIBackend interface {
	ReadSMI(phyID, dev uint8, reg uint16) uint16
	WriteSMI(phyMask uint16, dev uint8, reg uint16, val uint16)
}

// RegBackend16 handles 16-bit split-staged switchcore register accesses triggered via AttachSplitRegBus16.
type RegBackend16 interface {
	ReadReg16(reg uint16) uint16
	WriteReg16(reg uint16, val uint16)
}

type tracerSource interface {
	Tracer() *Tracer
}

type unsupportedSource interface {
	Unsupported() UnsupportedReporter
}

func emitBusTrace(backend any, cat TraceMask, c *mcs51.CPU, op, target string, addr, val uint32) {
	src, ok := backend.(tracerSource)
	if !ok {
		return
	}
	tr := src.Tracer()
	if !tr.Enabled(cat) {
		return
	}
	tr.EmitCPU(cat, c, TraceEvent{
		Op:       op,
		Target:   target,
		Addr:     addr,
		HasAddr:  true,
		Value:    val,
		HasValue: true,
	})
}

func getBusReporter(has bool, src unsupportedSource) UnsupportedReporter {
	if !has {
		return nil
	}
	return src.Unsupported()
}

// AttachRegBus32 hooks the 32-bit switchcore (plus optional SDS and SMI) indirect SFR bus onto cpu
// and traces register reads/writes (TraceReg) and SDS/SMI PHY accesses (TracePHY) when backend
// implements Tracer() *Tracer.
func AttachRegBus32(cpu *mcs51.CPU, backend RegBackend32) {
	sds, hasSDS := backend.(SDSBackend)
	smi, hasSMI := backend.(SMIBackend)
	unsupSrc, hasUnsupSrc := backend.(unsupportedSource)

	cpu.SetSFRHooks(SFR_EXEC_STATUS, func(c *mcs51.CPU, addr byte) byte {
		return 0 // Always ready
	}, nil)

	cpu.SetSFRHooks(SFR_EXEC_GO, nil, func(c *mcs51.CPU, addr, cmd byte) {
		c.SetRawSFR(SFR_EXEC_GO, 0)
		c.SetRawSFR(SFR_EXEC_STATUS, 0)

		regAddr := uint16(c.RawSFR(SFR_REG_ADDRH))<<8 | uint16(c.RawSFR(SFR_REG_ADDRL))
		sdsPage := c.RawSFR(SFR_SDS_PAGE)
		sdsReg := c.RawSFR(SFR_SDS_REG)
		dev := c.RawSFR(SFR_SMI_DEV) >> 3
		smiReg := uint16(c.RawSFR(SFR_SMI_REG_H))<<8 | uint16(c.RawSFR(SFR_SMI_REG_L))
		val16 := uint16(c.RawSFR(SFR_DATA_8))<<8 | uint16(c.RawSFR(SFR_DATA_0))
		set16 := func(v uint16) {
			c.SetRawSFR(SFR_DATA_8, byte(v>>8))
			c.SetRawSFR(SFR_DATA_0, byte(v))
		}

		switch cmd {
		case ExecReadReg:
			val := backend.ReadReg(regAddr)
			c.SetRawSFR(SFR_DATA_24, byte(val>>24))
			c.SetRawSFR(SFR_DATA_16, byte(val>>16))
			set16(uint16(val))
			emitBusTrace(backend, TraceReg, c, "read", "reg32", uint32(regAddr), val)

		case ExecWriteReg:
			val := uint32(c.RawSFR(SFR_DATA_24))<<24 | uint32(c.RawSFR(SFR_DATA_16))<<16 | uint32(val16)
			backend.WriteReg(regAddr, val)
			emitBusTrace(backend, TraceReg, c, "write", "reg32", uint32(regAddr), val)

		case ExecReadSDS:
			if hasSDS {
				val := sds.ReadSDS(sdsPage, sdsReg)
				set16(val)
				emitBusTrace(backend, TracePHY, c, "read", "sds", uint32(sdsPage)<<8|uint32(sdsReg), uint32(val))
			} else if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				r.ReportUnsupportedKind(UnsupportedRead, "regbus", "unsupported-sds", fmt.Sprintf("cmd=0x%02X page=0x%02X reg=0x%02X", cmd, sdsPage, sdsReg), c)
			}

		case ExecWriteSDS:
			if hasSDS {
				sds.WriteSDS(sdsPage, sdsReg, val16)
				emitBusTrace(backend, TracePHY, c, "write", "sds", uint32(sdsPage)<<8|uint32(sdsReg), uint32(val16))
			} else if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				r.ReportUnsupportedKind(UnsupportedEnabling, "regbus", "unsupported-sds", fmt.Sprintf("cmd=0x%02X page=0x%02X reg=0x%02X", cmd, sdsPage, sdsReg), c)
			}

		case ExecReadSMI:
			if hasSMI {
				phyID := c.RawSFR(SFR_DATA_16) & 0x1F
				val := smi.ReadSMI(phyID, dev, smiReg)
				set16(val)
				emitBusTrace(backend, TracePHY, c, "read", "smi", uint32(phyID)<<24|uint32(dev)<<16|uint32(smiReg), uint32(val))
			} else if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				r.ReportUnsupportedKind(UnsupportedRead, "regbus", "unsupported-smi", fmt.Sprintf("cmd=0x%02X dev=%d reg=0x%04X", cmd, dev, smiReg), c)
			}

		case ExecWriteSMI:
			if hasSMI {
				phyMask := uint16(c.RawSFR(SFR_SMI_PHYMASK)) | uint16(c.RawSFR(SFR_SMI_DEV)&1)<<8
				smi.WriteSMI(phyMask, dev, smiReg, val16)
				emitBusTrace(backend, TracePHY, c, "write", "smi", uint32(phyMask)<<20|uint32(dev)<<16|uint32(smiReg), uint32(val16))
			} else if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				r.ReportUnsupportedKind(UnsupportedEnabling, "regbus", "unsupported-smi", fmt.Sprintf("cmd=0x%02X dev=%d reg=0x%04X", cmd, dev, smiReg), c)
			}

		default:
			if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				if cmd == 0 {
					r.ReportUnsupportedKind(UnsupportedBenignWrite, "regbus", "exec-cmd-zero", fmt.Sprintf("cmd=0x00 addr=0x%04X", regAddr), c)
				} else {
					r.ReportUnsupportedKind(UnsupportedEnabling, "regbus", "unknown-cmd-reg32", fmt.Sprintf("cmd=0x%02X addr=0x%04X", cmd, regAddr), c)
				}
			}
		}
	})
}

// AttachSplitRegBus16 hooks the split-staged 16-bit switchcore SFR bus (0xA4:0xA5 write, 0xA6:0xA7 read)
// onto cpu and traces register reads/writes (TraceReg) when backend implements Tracer() *Tracer.
func AttachSplitRegBus16(cpu *mcs51.CPU, backend RegBackend16) {
	unsupSrc, hasUnsupSrc := backend.(unsupportedSource)
	cpu.SetRawSFR(SFR_EXEC_GO, 0)
	cpu.SetSFRHooks(SFR_EXEC_STATUS, func(c *mcs51.CPU, addr byte) byte {
		return 0 // Always ready
	}, nil)

	cpu.SetSFRHooks(SFR_EXEC_GO, func(c *mcs51.CPU, addr byte) byte {
		return 0 // Self-clearing command trigger so bit ops (e.g. SETB 0xA0) start from 0 even after CPU.Reset
	}, func(c *mcs51.CPU, addr, cmd byte) {
		c.SetRawSFR(SFR_EXEC_GO, 0)
		c.SetRawSFR(SFR_EXEC_STATUS, 0)

		regAddr := uint16(c.RawSFR(SFR_REG_ADDRH))<<8 | uint16(c.RawSFR(SFR_REG_ADDRL))
		switch cmd {
		case ExecReadReg:
			val := backend.ReadReg16(regAddr)
			c.SetRawSFR(SFR_REG_RD_H, byte(val>>8))
			c.SetRawSFR(SFR_REG_RD_L, byte(val))
			emitBusTrace(backend, TraceReg, c, "read", "reg16", uint32(regAddr), uint32(val))

		case ExecWriteReg:
			val := uint16(c.RawSFR(SFR_REG_WR_H))<<8 | uint16(c.RawSFR(SFR_REG_WR_L))
			backend.WriteReg16(regAddr, val)
			emitBusTrace(backend, TraceReg, c, "write", "reg16", uint32(regAddr), uint32(val))

		default:
			if r := getBusReporter(hasUnsupSrc, unsupSrc); r != nil {
				if cmd == 0 {
					r.ReportUnsupportedKind(UnsupportedBenignWrite, "regbus", "exec-cmd-zero", fmt.Sprintf("cmd=0x00 addr=0x%04X", regAddr), c)
				} else {
					r.ReportUnsupportedKind(UnsupportedEnabling, "regbus", "unknown-cmd-reg16", fmt.Sprintf("cmd=0x%02X addr=0x%04X", cmd, regAddr), c)
				}
			}
		}
	})
}
