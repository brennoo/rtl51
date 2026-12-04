package rtl837x

import "encoding/binary"

// SFP module I2C addresses [SFF-8472].
const (
	sfpAddrID   = 0x50 // A0h: serial ID
	sfpAddrDiag = 0x51 // A2h: diagnostic monitoring (DDM)
)

// sfpID and sfpDiag are the pages of the mock module: a 10GBASE-SR SFP+ (850 nm, LC, 300 m on OM3)
// with internally calibrated diagnostics. Every cage holds the same module, serial number included.
var sfpID, sfpDiag = newSFPPages()

func newSFPPages() (id, diag [256]byte) {
	checksum := func(b []byte) (sum byte) {
		for _, v := range b {
			sum += v
		}
		return sum
	}
	be16 := func(page []byte, off int, vals ...uint16) {
		for i, v := range vals {
			binary.BigEndian.PutUint16(page[off+2*i:], v)
		}
	}

	id[0] = 0x03  // identifier: SFP/SFP+
	id[1] = 0x04  // extended identifier: defined by the serial ID alone
	id[2] = 0x07  // connector: LC
	id[3] = 0x10  // 10G Ethernet compliance: 10GBASE-SR
	id[9] = 0x0C  // transmission media: 50 um and 62.5 um multimode
	id[11] = 0x06 // encoding: 64B/66B
	id[12] = 0x67 // nominal bit rate: 10.3 Gb/s in units of 100 Mb/s
	id[16] = 8    // OM2 reach: 80 m in units of 10 m
	id[17] = 3    // OM1 reach: 30 m
	id[19] = 30   // OM3 reach: 300 m
	copy(id[20:36], "RTL51           ")
	copy(id[40:56], "SFP-10G-SR      ")
	copy(id[56:60], "A   ")
	be16(id[:], 60, 850) // wavelength, nm
	id[63] = checksum(id[:63])
	id[65] = 0x1A // options: TX_DISABLE, TX_FAULT and RX_LOS implemented
	copy(id[68:84], "EMU0000000000001")
	copy(id[84:92], "261205  ") // date code: YYMMDD and lot
	id[92] = 0x68               // diagnostics implemented, internally calibrated, average RX power
	id[93] = 0xF0               // alarm/warning flags and soft TX_DISABLE, TX_FAULT, RX_LOS implemented
	id[94] = 0x05               // SFF-8472 rev 11.0
	id[95] = checksum(id[64:95])

	// Thresholds as high alarm, low alarm, high warning, low warning, then the live readings.
	be16(diag[:], 0, 75<<8, 0xFB00, 70<<8, 0)    // temperature: 75, -5, 70, 0 C in 1/256 C
	be16(diag[:], 8, 36300, 29700, 34650, 31350) // supply: 3.63, 2.97, 3.465, 3.135 V in 100 uV
	be16(diag[:], 16, 6500, 1000, 6000, 1500)    // TX bias: 13, 2, 12, 3 mA in 2 uA
	be16(diag[:], 24, 12589, 1479, 10000, 1862)  // TX power: +1, -8.3, 0, -7.3 dBm in 0.1 uW
	be16(diag[:], 32, 12589, 407, 10000, 646)    // RX power: +1, -13.9, 0, -11.9 dBm
	diag[95] = checksum(diag[:95])
	be16(diag[:], 96, 35<<8, 33000, 3250, 6310, 5012) // 35 C, 3.30 V, 6.5 mA, -2.0 dBm TX, -3.0 dBm RX
	return id, diag
}

// sfpBusPort maps the SDA line a transfer selects (I2C_MST1_CTRL1 bits 12:10) to the front chip port
// whose SFP cage sits on that bus: SDA0 and SDA3 serve SerDes 0, SDA1 and SDA4 SerDes 1 [RP machine/pcb].
func sfpBusPort(sda uint32) (uint8, bool) {
	switch sda {
	case 0, 3:
		return sdsLanePort(0), true
	case 1, 4:
		return sdsLanePort(1), true
	}
	return 0, false
}

// readSFP reads register reg of slave dev in the SFP cage on bus sda. ok is false when nothing answers:
// a module is present only while its SerDes port is attached. Vendor firmware detects the module by
// these reads alone, so no MOD_DEF0 GPIO is driven; that pin differs per board [RP machine/pcb].
func (a *ASIC) readSFP(dev byte, sda uint32, reg byte) (data byte, ok bool) {
	port, found := sfpBusPort(sda)
	if !found || !a.portAttached[port] {
		return 0, false
	}
	if _, isSDS := a.portSDSID(port); !isSDS {
		return 0, false
	}
	switch dev {
	case sfpAddrID:
		return sfpID[reg], true
	case sfpAddrDiag:
		return sfpDiag[reg], true
	}
	return 0, false
}
