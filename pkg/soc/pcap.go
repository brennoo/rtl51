package soc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/brennoo/rtl51/pkg/board"
)

const (
	maxPcapQueueDepth = 1024
	maxPcapFlushBatch = 64
)

// PcapDirection is the epb_flags direction of a captured frame, relative to the switch fabric.
type PcapDirection uint32

const (
	PcapInbound  PcapDirection = 1 // entering the fabric (port ingress, CPU TX)
	PcapOutbound PcapDirection = 2 // leaving the fabric (port egress, CPU RX)
)

type pcapRecord struct {
	port     uint8
	dir      PcapDirection
	tsMicros uint64
	frame    []byte
}

// PcapSink writes captured switch frames to a pcapng stream with one interface per chip port.
// Front-port interfaces record wire frames; the CPU interface records 0x8899-tagged frames.
type PcapSink struct {
	numChipPorts uint8
	ch           chan pcapRecord
	done         chan struct{}
	mu           sync.RWMutex
	closed       bool
	w            *bufio.Writer
	closer       io.Closer
	err          error // set by loop before done closes
}

// OpenPcap creates a pcapng file at path and starts its background writer goroutine.
func OpenPcap(path string, b board.Profile, numChipPorts, cpuPort uint8) (*PcapSink, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	sink, err := NewPcapSink(f, f, b, numChipPorts, cpuPort)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return sink, nil
}

// NewPcapSink initializes a pcapng writer over w with interface descriptions for chip ports 0..numChipPorts-1.
func NewPcapSink(w io.Writer, closer io.Closer, b board.Profile, numChipPorts, cpuPort uint8) (*PcapSink, error) {
	bw := bufio.NewWriter(w)
	if err := writeSHB(bw); err != nil {
		return nil, err
	}
	for p := range numChipPorts {
		name := fmt.Sprintf("chip%d", p)
		if p == cpuPort {
			name = fmt.Sprintf("cpu%d", cpuPort)
		} else if front, ok := b.FrontPort(p); ok {
			name = fmt.Sprintf("port%d-chip%d", front, p)
		}
		if err := writeIDB(bw, name); err != nil {
			return nil, err
		}
	}
	if err := bw.Flush(); err != nil {
		return nil, err
	}
	p := &PcapSink{
		numChipPorts: numChipPorts,
		ch:           make(chan pcapRecord, maxPcapQueueDepth),
		done:         make(chan struct{}),
		w:            bw,
		closer:       closer,
	}
	go p.loop()
	return p, nil
}

// Record queues a frame on chip port p for the pcapng writer without blocking the caller.
// tsMicros supplies the emulated-time timestamp in microseconds (clamped monotonically in the writer).
// It is a no-op after Close.
func (p *PcapSink) Record(port uint8, dir PcapDirection, tsMicros uint64, frame []byte) {
	if p == nil || port >= p.numChipPorts || len(frame) == 0 {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return
	}
	select {
	case p.ch <- pcapRecord{port: port, dir: dir, tsMicros: tsMicros, frame: bytes.Clone(frame)}:
	default: // queue full: drop
	}
}

// Close drains queued frames, flushes the pcapng stream, and closes the underlying file.
func (p *PcapSink) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.ch)
	}
	p.mu.Unlock()
	<-p.done
	return p.err
}

func (p *PcapSink) loop() {
	defer close(p.done)
	var lastTS uint64
	writeOne := func(rec pcapRecord) {
		ts := max(rec.tsMicros, lastTS)
		lastTS = ts
		if err := writeEPB(p.w, uint32(rec.port), rec.dir, ts, rec.frame); err != nil && p.err == nil {
			p.err = err
		}
	}
	for rec := range p.ch {
		writeOne(rec)
	drain:
		for range maxPcapFlushBatch - 1 {
			select {
			case next, ok := <-p.ch:
				if !ok {
					break drain
				}
				writeOne(next)
			default:
				break drain
			}
		}
		if err := p.w.Flush(); err != nil && p.err == nil {
			p.err = err
		}
	}
	if err := p.w.Flush(); err != nil && p.err == nil {
		p.err = err
	}
	if p.closer != nil {
		if err := p.closer.Close(); err != nil && p.err == nil {
			p.err = err
		}
	}
}

func writeSHB(w io.Writer) error {
	var b [28]byte
	binary.LittleEndian.PutUint32(b[0:4], 0x0A0D0D0A)
	binary.LittleEndian.PutUint32(b[4:8], 28)
	binary.LittleEndian.PutUint32(b[8:12], 0x1A2B3C4D)
	binary.LittleEndian.PutUint16(b[12:14], 1) // version 1.0
	binary.LittleEndian.PutUint64(b[16:24], 0xFFFFFFFFFFFFFFFF)
	binary.LittleEndian.PutUint32(b[24:28], 28)
	_, err := w.Write(b[:])
	return err
}

func writeIDB(w io.Writer, name string) error {
	nameLen := len(name)
	padName := (nameLen + 3) &^ 3
	total := uint32(16 + 4 + padName + 4 + 4) // header + if_name(4+padName) + endofopt + trailer
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:4], 0x00000001)
	binary.LittleEndian.PutUint32(buf[4:8], total)
	binary.LittleEndian.PutUint16(buf[8:10], 1) // LINKTYPE_ETHERNET
	binary.LittleEndian.PutUint32(buf[12:16], 65535)
	binary.LittleEndian.PutUint16(buf[16:18], 2) // opt_code = if_name
	binary.LittleEndian.PutUint16(buf[18:20], uint16(nameLen))
	copy(buf[20:], name)
	// opt_endofopt (code 0, len 0) is already zeroed at buf[20+padName : 24+padName]
	binary.LittleEndian.PutUint32(buf[total-4:], total)
	_, err := w.Write(buf)
	return err
}

func writeEPB(w io.Writer, ifID uint32, dir PcapDirection, tsMicros uint64, pkt []byte) error {
	pktLen := len(pkt)
	padLen := (pktLen + 3) &^ 3
	total := uint32(28 + padLen + 12 + 4) // header + data + epb_flags(8) + endofopt(4) + trailer
	var hdr [28]byte
	binary.LittleEndian.PutUint32(hdr[0:4], 0x00000006)
	binary.LittleEndian.PutUint32(hdr[4:8], total)
	binary.LittleEndian.PutUint32(hdr[8:12], ifID)
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(tsMicros>>32))
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(tsMicros))
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(pktLen))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(pktLen))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(pkt); err != nil {
		return err
	}
	var tail [20]byte
	pad := padLen - pktLen
	binary.LittleEndian.PutUint16(tail[pad:], 2) // epb_flags
	binary.LittleEndian.PutUint16(tail[pad+2:], 4)
	binary.LittleEndian.PutUint32(tail[pad+4:], uint32(dir))
	binary.LittleEndian.PutUint32(tail[pad+12:], total) // endofopt at pad+8 stays zero
	_, err := w.Write(tail[:pad+16])
	return err
}
