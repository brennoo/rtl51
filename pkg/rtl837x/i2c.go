package rtl837x

// pseI2CAddr is the 7-bit address the PSE controller answers at; vendor PoE firmware probes it there.
const pseI2CAddr = 0x0D

// I2C_MST1_CTRL1 (0x0418) fields [SDK].
const (
	i2cTrig        uint32 = 1 << 0 // write 1 to start; self-clears when done
	i2cFail        uint32 = 1 << 1 // the addressed device did not ACK
	i2cWrite       uint32 = 1 << 2 // RWOP: 0 read, 1 write
	i2cDevShift           = 3      // DEV_ADDR, 7 bits
	i2cCountShift         = 16     // DATA_WIDTH: byte count minus one, 4 bits
	i2cNoDeviceBus byte   = 0xFF   // what a read returns when nothing drives the bus
)

// i2cTransfer runs the I2C master transfer ctrl describes: memory address in 0x0420, data bytes
// LSB-first from 0x0424. Only the PSE controller is on the bus; any other address, an empty SFP
// cage's 0x50/0x51 included, does not ACK, which reads as 0xFF and sets I2C_FAIL. It returns ctrl
// with I2C_FAIL updated and the trigger cleared.
func (a *ASIC) i2cTransfer(ctrl uint32) uint32 {
	dev := byte(ctrl>>i2cDevShift) & 0x7F
	count := int(ctrl>>i2cCountShift&0x0F) + 1
	mem := byte(a.Regs[RegI2CRegAddr])
	acked := dev == pseI2CAddr
	dataReg := func(i int) (reg uint16, shift uint) { return RegI2CData + 4*uint16(i/4), 8 * uint(i%4) }

	if ctrl&i2cWrite != 0 {
		for i := 0; acked && i < count; i++ {
			reg, shift := dataReg(i)
			a.writePSE(mem+byte(i), byte(a.Regs[reg]>>shift))
		}
	} else {
		for i := range count {
			reg, shift := dataReg(i)
			if shift == 0 {
				a.Regs[reg] = 0
			}
			b := i2cNoDeviceBus
			if acked {
				b = a.readPSE(mem + byte(i))
			}
			a.Regs[reg] |= uint32(b) << shift
		}
	}
	ctrl &^= i2cTrig | i2cFail
	if !acked {
		ctrl |= i2cFail
	}
	return ctrl
}

func (a *ASIC) writePSE(reg, data byte) {
	switch reg {
	case 0x14: // Port Enable mask (bits 3..0 = ports 0..3; bit 6 = write commit strobe)
		a.PSERegs[0x14] = data & 0x0F
		a.PSERegs[0x01] = 0x40 | (data & 0x0F)
	case 0x1F: // Port Reset strobe (self-clearing)
		a.PSERegs[0x1F] = 0
	default:
		a.PSERegs[reg] = data
	}
}

func (a *ASIC) readPSE(reg byte) byte {
	if reg == 0x01 {
		return 0x40 | (a.PSERegs[0x14] & 0x0F)
	}
	return a.PSERegs[reg]
}
