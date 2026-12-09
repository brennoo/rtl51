package soc

import "github.com/brennoo/rtl51/pkg/firmware"

// Stepper drives CPU instruction batches and real-time clock pacing.
type Stepper interface {
	StepBatch(n int)
	Cycles() uint64
	CyclesSinceReset() uint64
	CyclesPerSecond() uint64
}

// SerialConsole feeds UART RX and reports pending host input (UART or port ingress).
type SerialConsole interface {
	SendSerial(data []byte)
	InputPending() bool
}

// PortIO is the narrow data-plane contract consumed by PortLink and ConnectPorts.
type PortIO interface {
	Attach(port uint8) *Attachment
	Detach(port uint8)
	SetPortSpeed(port uint8, speed PortSpeed)
	IngressFrame(port uint8, frame []byte)
}

// NetHost adds L2/L3 management identity for netbridge.Bridge without CPU/UART/pcap/flash coupling.
type NetHost interface {
	PortIO
	ImageInfo() firmware.ImageInfo
	BoardProfile() BoardProfile
	SwitchMAC() [6]byte
	CPUMAC() ([6]byte, bool)
	ReadConfigIP() (ip [4]byte, dhcpPending bool, ok bool)
}

// FlashExporter snapshots the in-memory SPI NOR flash array.
type FlashExporter interface {
	FlashBytes() []byte
}

// PcapCapturer attaches a per-port pcapng capture sink.
type PcapCapturer interface {
	NumChipPorts() uint8
	CPUPort() uint8
	SetPcap(p *PcapSink)
}

// SoC composes the full runtime contract expected by the CLI emulator loop.
type SoC interface {
	Stepper
	SerialConsole
	NetHost
	FlashExporter
	PcapCapturer
	SetBoard(BoardProfile)
	ValidFrontPortMask() uint16
}
