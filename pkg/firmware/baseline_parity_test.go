package firmware

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
)

// referenceExpandUpdateOEM freezes the expected 2 MB expansion layout for OEM update images.
func referenceExpandUpdateOEM(update []byte) ([]byte, error) {
	full := bytes.Repeat([]byte{0xFF}, 0x200000)
	binary.LittleEndian.PutUint16(full[0:2], 0x4000)
	for _, vec := range []byte{0x00, 0x03, 0x0B, 0x13, 0x1B, 0x23, 0x2B, 0x43, 0x4B, 0x53, 0x5B} {
		off := 2 + int(vec)
		full[off] = 0x02
		full[off+1] = 0x10
		full[off+2] = vec
	}
	copy(full[FullPayloadBlock1Offset:FullPayloadBlock1Offset+PayloadBlock1Length],
		update[UpdatePayloadBlock1Offset:UpdatePayloadBlock1Offset+PayloadBlock1Length])
	copy(full[FullPayloadBlock2Offset:FullPayloadBlock2Offset+PayloadBlock2Length],
		update[UpdatePayloadBlock2Offset:UpdatePayloadBlock2Offset+PayloadBlock2Length])
	b3 := update[UpdatePayloadBlock3Offset:]
	copy(full[FullPayloadBlock3Offset:FullPayloadBlock3Offset+len(b3)], b3)
	copy(full[ConfigMACOffset:ConfigMACOffset+6], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	copy(full[ConfigHSPSEOffset:ConfigHSPSEOffset+9], []byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x64})
	return full, nil
}

func makeDeterministicSyntheticOEMUpdate(t *testing.T) []byte {
	t.Helper()
	const b3PayloadLen = 0x8000
	total := UpdatePayloadBlock3Offset + HeaderLength + b3PayloadLen
	raw := make([]byte, total)

	b1 := raw[UpdatePayloadBlock1Offset : UpdatePayloadBlock1Offset+PayloadBlock1Length]
	for i := range b1 {
		b1[i] = byte((i*37 + 11) ^ (i >> 5))
	}
	// Embed OTP V1_1 key + serial password so Inspect populates non-default metadata fields.
	copy(b1[0x100:], v1Key1)
	copy(b1[0x140:], []byte("Switch321\x00"))

	b2 := raw[UpdatePayloadBlock2Offset : UpdatePayloadBlock2Offset+PayloadBlock2Length]
	for i := range b2 {
		b2[i] = byte((i*53 + 29) ^ (i >> 4))
	}

	b3Body := raw[UpdatePayloadBlock3Offset+HeaderLength:]
	for i := range b3Body {
		b3Body[i] = byte((i*97 + 7) ^ (i >> 6))
	}
	// Embed sys_config default IP 10.42.0.99 (0x23792379, dhcp=0).
	copy(b3Body[0x200:], []byte{0x23, 0x79, 0x23, 0x79, 0x00, 10, 42, 0, 99})

	hdr := RuntimeHeader{
		Magic:    HeaderMagic,
		Length:   uint32(total - HeaderLength),
		Reserved: HeaderReserved,
	}.Encode()
	copy(raw[:HeaderLength], hdr[:])
	copy(raw[UpdatePayloadBlock3Offset:UpdatePayloadBlock3Offset+HeaderLength], hdr[:])

	sealed, _, err := UpdateChecksum(raw)
	if err != nil {
		t.Fatalf("UpdateChecksum: %v", err)
	}
	return sealed
}

func TestExpandUpdateToFullByteParity(t *testing.T) {
	assertParity := func(t *testing.T, update []byte, path string) {
		t.Helper()
		wantFull, err := referenceExpandUpdateOEM(update)
		if err != nil {
			t.Fatalf("referenceExpandUpdateOEM: %v", err)
		}
		wantInfo, err := Inspect(wantFull, path)
		if err != nil {
			t.Fatalf("Inspect(wantFull): %v", err)
		}

		// Preserve input path through Inspect -> ExpandUpdateToFull as NewSoC does.
		gotFull, gotInfo, err := ExpandUpdateToFull(update)
		if err != nil {
			t.Fatalf("ExpandUpdateToFull: %v", err)
		}
		gotInfo.Path = path

		if !bytes.Equal(gotFull, wantFull) {
			for i := range wantFull {
				if i >= len(gotFull) || gotFull[i] != wantFull[i] {
					t.Fatalf("expanded image mismatch at offset 0x%06X: len(got)=0x%X len(want)=0x%X got=0x%02X want=0x%02X",
						i, len(gotFull), len(wantFull), gotFull[i], wantFull[i])
				}
			}
			t.Fatalf("expanded image length mismatch: got 0x%X, want 0x%X", len(gotFull), len(wantFull))
		}
		if !reflect.DeepEqual(gotInfo, wantInfo) {
			t.Fatalf("ImageInfo mismatch:\ngot:  %+v\nwant: %+v", gotInfo, wantInfo)
		}
	}

	t.Run("synthetic_oem_update", func(t *testing.T) {
		assertParity(t, makeDeterministicSyntheticOEMUpdate(t), "")
	})

	realUpdates := []string{
		"HRRF_V1.9.1_ZX-SWTGW218AS_0425.bin",
		"C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin",
		"RF_V1.9_HR-SWTGW124AS_0104.bin",
		"S25G2109F-240710EN-U.bin",
		"HRRF_V200.2.5_ZX310S-4T2XH_0422.bin",
		"HRRF_V200.1.31_ZX310S-4T2XT_0202_en.bin",
		"Hasivo-PoE-e59d1282.bin",
	}
	for _, rel := range realUpdates {
		t.Run(rel, func(t *testing.T) {
			fullPath := filepath.Join("..", "..", "firmwares", rel)
			testfw.Require(t, fullPath)
			raw, info, err := LoadReadOnly(fullPath)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}
			assertParity(t, raw, info.Path)
		})
	}
}
