package rtl837x

import (
	"io"

	"github.com/brennoo/rtl51/pkg/soc"
)

// PcapDirection is the epb_flags direction of a captured frame, relative to the switch fabric.
type PcapDirection = soc.PcapDirection

const (
	PcapInbound  = soc.PcapInbound
	PcapOutbound = soc.PcapOutbound
)

// PcapSink writes captured switch frames to a pcapng stream with one interface per chip port (0..9).
type PcapSink = soc.PcapSink

// OpenPcap creates a pcapng file at path and starts its background writer goroutine.
func OpenPcap(path string, board BoardProfile) (*PcapSink, error) {
	return soc.OpenPcap(path, board, numChipPorts, CPUPort)
}

// NewPcapSink initializes a pcapng writer over w with interface descriptions for chip ports 0..9.
func NewPcapSink(w io.Writer, closer io.Closer, board BoardProfile) (*PcapSink, error) {
	return soc.NewPcapSink(w, closer, board, numChipPorts, CPUPort)
}
