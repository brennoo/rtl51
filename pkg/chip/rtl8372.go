package chip

// IDRTL8372 is the MODEL_NAME_INFO (0x0004) identifier prefix for RTL8372 / RTL8372N.
const IDRTL8372 uint32 = 0x83720000

// ModelRTL8372 describes the RTL8372 / RTL8372N silicon topology (chip ports 3..8 + CPU port 9).
var ModelRTL8372 = ModelSpec{
	ID:            IDRTL8372,
	IDMask:        0xFFFF0000,
	Name:          "RTL8372 / RTL8372N",
	FrontPorts:    6,
	CPUPort:       9,
	NumChipPorts:  10,
	FrontPortMask: 0x01F8,
	MaxSpeedMbps:  10000,
}
