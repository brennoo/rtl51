package firmware

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func minimalUpdateSeed() []byte {
	out := make([]byte, UpdatePayloadBlock3Offset+HeaderLength+0x40)
	h := RuntimeHeader{
		Magic:    HeaderMagic,
		Length:   HeaderLength + 0x40,
		Reserved: HeaderReserved,
	}
	enc := h.Encode()
	copy(out[:HeaderLength], enc[:])
	copy(out[UpdatePayloadBlock3Offset:UpdatePayloadBlock3Offset+HeaderLength], enc[:])
	updated, _, err := UpdateChecksum(out)
	if err != nil {
		return out
	}
	return updated
}

func FuzzInspect(f *testing.F) {
	f.Add([]byte(nil))
	f.Add([]byte{0x00, 0x40, 0x02, 0x00, 0x10})
	f.Add(minimalUpdateSeed())

	full := make([]byte, FullPayloadBlock3Offset+HeaderLength+0x20)
	full[0], full[1] = 0x00, 0x40
	enc := (RuntimeHeader{Magic: HeaderMagic, Length: HeaderLength + 0x20, Reserved: HeaderReserved}).Encode()
	copy(full[FullPayloadBlock3Offset:], enc[:])
	f.Add(full)

	tpl := make([]byte, 0x100)
	copy(tpl[0:], []byte{0x00, 0x00, 0x00, 0x00, 0x54, 0x50, 0x2D, 0x4C, 0x49, 0x4E, 0x4B})
	binary.BigEndian.PutUint32(tpl[12:], 0x12345678)
	f.Add(tpl)

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4<<20 {
			return
		}
		info, _ := Inspect(data, "fuzz.bin")
		_ = info.Size
	})
}

func FuzzUpdateChecksum(f *testing.F) {
	f.Add(minimalUpdateSeed())
	f.Add([]byte{0x12, 0x34, 0x56, 0x78})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4<<20 {
			return
		}
		orig := bytes.Clone(data)
		out, hdr, err := UpdateChecksum(data)
		if !bytes.Equal(data, orig) {
			t.Fatal("UpdateChecksum mutated input slice")
		}
		if err != nil {
			return
		}
		info, err := Inspect(out, "updated.bin")
		if err != nil {
			t.Fatalf("Inspect(updated): %v", err)
		}
		if info.Header == nil || !info.ChecksumValid {
			t.Fatalf("updated checksum invalid: header=%+v valid=%v origHdr=%+v", info.Header, info.ChecksumValid, hdr)
		}
	})
}

func FuzzExpandUpdateToFull(f *testing.F) {
	f.Add(minimalUpdateSeed())
	f.Add([]byte{0x00, 0x40})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4<<20 {
			return
		}
		full, info, err := ExpandUpdateToFull(data)
		if err != nil {
			return
		}
		if len(full) != 0x200000 {
			t.Fatalf("len(full) = %d, want 0x200000", len(full))
		}
		if info.Container != ContainerFull {
			t.Fatalf("expanded Container = %v, want ContainerFull", info.Container)
		}
	})
}
