package soc

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// MaxPortQueueDepth bounds the per-port ingress and egress queues; frames past it are dropped.
const MaxPortQueueDepth = 256

// Attachment is an external endpoint on a front chip port. RX delivers frames leaving Port without blocking.
type Attachment struct {
	Port    uint8
	RX      chan []byte
	RXDrops atomic.Uint64
}

// PortSpeed is a simulated link partner speed for an attached front port.
// Zero (SpeedAuto) advertises full multi-rate capability up to the port's native maximum.
type PortSpeed uint8

const (
	SpeedAuto PortSpeed = iota
	Speed10M
	Speed100M
	Speed1000M
	Speed2500M
	Speed5G
	Speed10G
)

// String returns a human-readable speed label.
func (s PortSpeed) String() string {
	switch s {
	case SpeedAuto:
		return "auto"
	case Speed10M:
		return "10M"
	case Speed100M:
		return "100M"
	case Speed1000M:
		return "1000M"
	case Speed2500M:
		return "2500M"
	case Speed5G:
		return "5G"
	case Speed10G:
		return "10G"
	default:
		return fmt.Sprintf("PortSpeed(%d)", uint8(s))
	}
}

// ParsePortSpeed parses a simulated link speed label (e.g. "auto", "10M", "100M", "1G", "1000M", "2.5G", "2500M", "5G", "10G").
func ParsePortSpeed(s string) (PortSpeed, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return SpeedAuto, nil
	case "10", "10m", "10mbps":
		return Speed10M, nil
	case "100", "100m", "100mbps":
		return Speed100M, nil
	case "1000", "1000m", "1g", "1gbps":
		return Speed1000M, nil
	case "2500", "2500m", "2.5g", "2.5gbps":
		return Speed2500M, nil
	case "5000", "5000m", "5g", "5gbps":
		return Speed5G, nil
	case "10000", "10000m", "10g", "10gbps":
		return Speed10G, nil
	default:
		return SpeedAuto, fmt.Errorf("invalid link speed %q (want auto, 10M, 100M, 1G, 2.5G, 5G, or 10G)", s)
	}
}
