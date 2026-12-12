package chip

// IDRTL8373 is the MODEL_NAME_INFO (0x0004) identifier for RTL8373 / RTL8373N.
const IDRTL8373 uint32 = 0x83730000

// ModelRTL8373 describes the RTL8373 / RTL8373N silicon topology (chip ports 0..8 + CPU port 9).
var ModelRTL8373 = ModelSpec{
	ID:            IDRTL8373,
	IDMask:        0xFFFF0000,
	Name:          "RTL8373 / RTL8373N",
	FrontPorts:    9,
	CPUPort:       9,
	NumChipPorts:  10,
	FrontPortMask: 0x01FF,
	MaxSpeedMbps:  10000,
}
