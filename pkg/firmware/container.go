package firmware

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

const (
	HeaderMagic    uint32 = 0x12345678
	HeaderReserved uint32 = 0x332255ff
	HeaderLength          = 20

	PayloadBlock1Length = 0x2ffe
	PayloadBlock2Length = 0x1000

	FullPayloadBlock1Offset = 0x001002
	FullPayloadBlock2Offset = 0x01c000
	FullPayloadBlock3Offset = 0x01d000

	UpdatePayloadBlock1Offset = HeaderLength
	updatePayloadBlock2Offset = HeaderLength + PayloadBlock1Length
	UpdatePayloadBlock3Offset = HeaderLength + PayloadBlock1Length + PayloadBlock2Length
)

// ContainerKind classifies the outer framing of a switch firmware image.
type ContainerKind int

const (
	ContainerUnknown ContainerKind = iota
	ContainerFull
	ContainerUpdate
)

func (k ContainerKind) String() string {
	switch k {
	case ContainerFull:
		return "full"
	case ContainerUpdate:
		return "update"
	default:
		return "unknown"
	}
}

// RuntimeHeader represents the 20-byte big-endian runtime image header at 0x1D000 (Full) or 0x00000 (Update).
type RuntimeHeader struct {
	Magic      uint32
	Length     uint32
	HeaderSum  uint32
	PayloadSum uint32
	Reserved   uint32
}

// calcHeaderSum computes the expected HeaderSum over the 20-byte header with bytes [8:12] zeroed.
func (h RuntimeHeader) calcHeaderSum() uint32 {
	h.HeaderSum = 0
	buf := h.Encode()
	return sum8(buf[:])
}

func sum8(b []byte) uint32 {
	var sum uint32
	for _, v := range b {
		sum += uint32(v)
	}
	return sum
}

// Encode serializes the RuntimeHeader into 20 big-endian bytes.
func (h RuntimeHeader) Encode() [HeaderLength]byte {
	var buf [HeaderLength]byte
	binary.BigEndian.PutUint32(buf[0:4], h.Magic)
	binary.BigEndian.PutUint32(buf[4:8], h.Length)
	binary.BigEndian.PutUint32(buf[8:12], h.HeaderSum)
	binary.BigEndian.PutUint32(buf[12:16], h.PayloadSum)
	binary.BigEndian.PutUint32(buf[16:20], h.Reserved)
	return buf
}

// decodeRuntimeHeader decodes a 20-byte big-endian RuntimeHeader without validating Magic or Reserved.
func decodeRuntimeHeader(b []byte) (RuntimeHeader, bool) {
	if len(b) < HeaderLength {
		return RuntimeHeader{}, false
	}
	return RuntimeHeader{
		Magic:      binary.BigEndian.Uint32(b[0:4]),
		Length:     binary.BigEndian.Uint32(b[4:8]),
		HeaderSum:  binary.BigEndian.Uint32(b[8:12]),
		PayloadSum: binary.BigEndian.Uint32(b[12:16]),
		Reserved:   binary.BigEndian.Uint32(b[16:20]),
	}, true
}

// parseRuntimeHeader decodes a 20-byte big-endian RuntimeHeader and validates (Magic, Reserved)
// against registered profile header matchers.
func parseRuntimeHeader(b []byte) (RuntimeHeader, error) {
	return parseRuntimeHeaderWith(specificProfiles, b)
}

func parseRuntimeHeaderWith(profiles []Profile, b []byte) (RuntimeHeader, error) {
	h, ok := decodeRuntimeHeader(b)
	if !ok {
		return RuntimeHeader{}, errors.New("buffer too short for runtime header")
	}
	if _, matched, err := validateHeaderWith(profiles, h); matched {
		return h, err
	}
	return h, fmt.Errorf("invalid header magic: 0x%08x", h.Magic)
}

// ActiveFlashSize returns the active flash footprint of data, trimming an entirely erased (0xFF)
// upper 2 MB on 4 MB dumps.
func ActiveFlashSize(data []byte) int {
	if len(data) == 0x400000 && !slices.ContainsFunc(data[0x200000:], func(b byte) bool { return b != 0xff }) {
		return 0x200000
	}
	return len(data)
}

// payloadBlock3BodyLen returns the byte length of Payload Block 3 following its 20-byte
// embedded RuntimeHeader. When headerLength is smaller than the fixed Block 1 + Block 2 +
// Block 3 header prefix, it returns (0, false).
func payloadBlock3BodyLen(headerLength uint32) (int, bool) {
	n := int(headerLength) - (PayloadBlock1Length + PayloadBlock2Length + HeaderLength)
	if n < 0 {
		return 0, false
	}
	return n, true
}

// calcPayloadSum computes the 8-bit sum across Payload Blocks 1, 2, and 3 for a framed image.
func calcPayloadSum(data []byte, container ContainerKind, headerLength uint32) (uint32, error) {
	b1Off := FullPayloadBlock1Offset
	b2Off := FullPayloadBlock2Offset
	b3Off := FullPayloadBlock3Offset
	if container == ContainerUpdate {
		b1Off = UpdatePayloadBlock1Offset
		b2Off = updatePayloadBlock2Offset
		b3Off = UpdatePayloadBlock3Offset
	}
	b3Len, ok := payloadBlock3BodyLen(headerLength)
	if !ok || b3Off+HeaderLength+b3Len > len(data) {
		return 0, fmt.Errorf("payload block 3 out of bounds (offset=0x%x, headerLen=0x%x, size=0x%x)", b3Off, headerLength, len(data))
	}

	sum := sum8(data[b1Off : b1Off+PayloadBlock1Length])
	sum += sum8(data[b2Off : b2Off+PayloadBlock2Length])
	sum += 0xff * HeaderLength
	sum += sum8(data[b3Off+HeaderLength : b3Off+HeaderLength+b3Len])
	return sum, nil
}

func resolveContainer(data []byte) (ContainerKind, *RuntimeHeader, error) {
	return resolveContainerWith(specificProfiles, data)
}

func resolveContainerWith(profiles []Profile, data []byte) (ContainerKind, *RuntimeHeader, error) {
	if len(data) < HeaderLength {
		return ContainerUnknown, nil, errors.New("image too small")
	}

	le16 := binary.LittleEndian.Uint16(data[:2])
	if le16 == 0x4000 {
		if len(data) >= FullPayloadBlock3Offset+HeaderLength {
			if h, err := parseRuntimeHeaderWith(profiles, data[FullPayloadBlock3Offset:FullPayloadBlock3Offset+HeaderLength]); err == nil {
				return ContainerFull, new(h), nil
			}
		}
		return ContainerFull, nil, nil
	}

	h, _ := decodeRuntimeHeader(data[:HeaderLength])
	if _, matched, err := validateHeaderWith(profiles, h); matched {
		if err != nil {
			return ContainerUnknown, nil, err
		}
		if int(h.Length)+HeaderLength != len(data) {
			return ContainerUnknown, nil, fmt.Errorf("update header length %d + %d != file size %d", h.Length, HeaderLength, len(data))
		}
		return ContainerUpdate, new(h), nil
	}
	return ContainerUnknown, nil, fmt.Errorf("unrecognized image magic 0x%04x", le16)
}

func validateUpdateLayout(update []byte) error {
	outerHdr, err := parseRuntimeHeader(update)
	if err != nil {
		return err
	}
	if int(outerHdr.Length)+HeaderLength != len(update) {
		return fmt.Errorf("update header length %d + %d != file size %d", outerHdr.Length, HeaderLength, len(update))
	}
	if len(update) < UpdatePayloadBlock3Offset+HeaderLength {
		return fmt.Errorf("update image too short for payload blocks: need at least 0x%x bytes, have 0x%x",
			UpdatePayloadBlock3Offset+HeaderLength, len(update))
	}
	b3Len := len(update) - UpdatePayloadBlock3Offset
	maxB3Len := ConfigMACOffset - FullPayloadBlock3Offset
	if b3Len > maxB3Len {
		return fmt.Errorf("payload block 3 length 0x%x exceeds 0x%x available before the config region", b3Len, maxB3Len)
	}
	b3Hdr, err := parseRuntimeHeader(update[UpdatePayloadBlock3Offset : UpdatePayloadBlock3Offset+HeaderLength])
	if err != nil {
		return fmt.Errorf("invalid payload block 3 header at 0x%x: %w", UpdatePayloadBlock3Offset, err)
	}
	if b3Hdr.Magic != outerHdr.Magic || b3Hdr.Reserved != outerHdr.Reserved {
		return fmt.Errorf("payload block 3 header (0x%08x/0x%08x) does not match outer header (0x%08x/0x%08x)",
			b3Hdr.Magic, b3Hdr.Reserved, outerHdr.Magic, outerHdr.Reserved)
	}
	if b3Hdr.Length != outerHdr.Length {
		return fmt.Errorf("payload block 3 header length 0x%x does not match outer header length 0x%x",
			b3Hdr.Length, outerHdr.Length)
	}
	return nil
}

// assembleFullFlash lays out a standalone 3-block update image into a 2 MB full flash image
// with minimal LJMP vector forwarding stubs and zero vendor NVRAM writes, returning FlashPatch
// records for the emulator-authored code ranges.
func assembleFullFlash(update []byte) ([]byte, []FlashPatch, error) {
	if err := validateUpdateLayout(update); err != nil {
		return nil, nil, err
	}

	full := bytes.Repeat([]byte{0xFF}, 0x200000)
	binary.LittleEndian.PutUint16(full[0:2], 0x4000)

	// Synthesize minimal vector forwarding stubs at CODE 0x0000..0x005B (Flash 0x000002..0x00005F)
	// that jump directly to the Runtime Kernel's vector table at CODE 0x1000..0x105B
	// (covering standard vectors INT0..TF2 and all 4 extended external interrupts INT2..INT5).
	// VecReset jumps to a minimal handoff stub at CODE 0x0080 (Flash 0x0082..0x0087) that clears
	// SFR 0x97 (SFR_XDATA_BANK, reset=1 on silicon) to 0x00 before entering the runtime at 0x1000,
	// matching the real 4 KB bootloader before runtime INIT.A51 populates XDATA 0x4000..0xBFFF.
	copy(full[2+mcs51.VecReset:], []byte{0x02, 0x00, 0x80})
	copy(full[2+0x0080:], []byte{0x75, 0x97, 0x00, 0x02, 0x10, 0x00})
	for _, vec := range []uint16{
		mcs51.VecExt0,
		mcs51.VecTimer0,
		mcs51.VecExt1,
		mcs51.VecTimer1,
		mcs51.VecSerial,
		mcs51.VecTimer2,
		mcs51.VecExt2,
		mcs51.VecExt3,
		mcs51.VecExt4,
		mcs51.VecExt5,
	} {
		off := 2 + int(vec)
		full[off] = 0x02 // LJMP 0x10xx
		full[off+1] = 0x10
		full[off+2] = byte(vec)
	}

	patches := []FlashPatch{
		{
			Kind:          FlashPatchVectorStubs,
			Offset:        2 + int(mcs51.VecReset),
			Length:        int(mcs51.VecExt5) + 3,
			SyntheticCode: true,
			Summary:       fmt.Sprintf("synthesized LJMP interrupt vector stubs at flash 0x%06X..0x%06X (CODE 0x0000..0x%04X)", 2+int(mcs51.VecReset), 2+int(mcs51.VecExt5)+2, mcs51.VecExt5+2),
		},
		{
			Kind:          FlashPatchHandoffStub,
			Offset:        2 + 0x0080,
			Length:        6,
			SyntheticCode: true,
			Summary:       "synthesized bootloader handoff stub at flash 0x000082..0x000087 (CODE 0x0080..0x0085)",
		},
	}

	// Place PayloadBlock1 (Runtime Common 0x1000..0x3FFD) at 0x001002.
	b1 := update[UpdatePayloadBlock1Offset : UpdatePayloadBlock1Offset+PayloadBlock1Length]
	copy(full[FullPayloadBlock1Offset:FullPayloadBlock1Offset+PayloadBlock1Length], b1)

	// Place PayloadBlock2 (Bank 3 0x4000..0x4FFF) at 0x01C000.
	b2 := update[updatePayloadBlock2Offset : updatePayloadBlock2Offset+PayloadBlock2Length]
	copy(full[FullPayloadBlock2Offset:FullPayloadBlock2Offset+PayloadBlock2Length], b2)

	// Place PayloadBlock3 (RuntimeHeader + Banked Code) at 0x01D000.
	b3 := update[UpdatePayloadBlock3Offset:]
	copy(full[FullPayloadBlock3Offset:FullPayloadBlock3Offset+len(b3)], b3)

	return full, patches, nil
}
