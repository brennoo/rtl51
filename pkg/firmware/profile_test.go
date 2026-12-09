package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestAssembleFullFlashPureNoVendorNVRAM(t *testing.T) {
	update := makeDeterministicSyntheticOEMUpdate(t)
	full, err := AssembleFullFlash(update)
	if err != nil {
		t.Fatalf("AssembleFullFlash: %v", err)
	}
	if len(full) != 0x200000 {
		t.Fatalf("len(full) = 0x%X, want 0x200000", len(full))
	}
	if got := binary.LittleEndian.Uint16(full[0:2]); got != 0x4000 {
		t.Fatalf("full[0:2] LE = 0x%04X, want 0x4000", got)
	}
	for _, vec := range []byte{0x00, 0x03, 0x0B, 0x13, 0x1B, 0x23, 0x2B} {
		off := 2 + int(vec)
		want := []byte{0x02, 0x10, vec}
		if !bytes.Equal(full[off:off+3], want) {
			t.Fatalf("vector 0x%02X stub = %x, want %x", vec, full[off:off+3], want)
		}
	}
	if !bytes.Equal(full[FullPayloadBlock1Offset:FullPayloadBlock1Offset+PayloadBlock1Length],
		update[UpdatePayloadBlock1Offset:UpdatePayloadBlock1Offset+PayloadBlock1Length]) {
		t.Fatal("PayloadBlock1 mismatch in AssembleFullFlash output")
	}
	if !bytes.Equal(full[FullPayloadBlock2Offset:FullPayloadBlock2Offset+PayloadBlock2Length],
		update[UpdatePayloadBlock2Offset:UpdatePayloadBlock2Offset+PayloadBlock2Length]) {
		t.Fatal("PayloadBlock2 mismatch in AssembleFullFlash output")
	}
	b3 := update[UpdatePayloadBlock3Offset:]
	if !bytes.Equal(full[FullPayloadBlock3Offset:FullPayloadBlock3Offset+len(b3)], b3) {
		t.Fatal("PayloadBlock3 mismatch in AssembleFullFlash output")
	}
	if slices.ContainsFunc(full[ConfigMACOffset:], func(b byte) bool { return b != 0xFF }) {
		t.Fatal("AssembleFullFlash wrote into NVRAM config region (>= 0x1FC000), want pure 0xFF")
	}
}

func TestProfileCapabilitySegregation(t *testing.T) {
	var oem any = oemProfile{}
	if _, ok := oem.(HeaderMatcher); !ok {
		t.Fatal("oemProfile must implement HeaderMatcher")
	}
	if _, ok := oem.(UpdateSeeder); !ok {
		t.Fatal("oemProfile must implement UpdateSeeder")
	}

	for _, p := range []Profile{rtlPlaygroundProfile{}, unmanagedProfile{}} {
		if _, ok := any(p).(HeaderMatcher); ok {
			t.Errorf("%T should not implement HeaderMatcher", p)
		}
		if _, ok := any(p).(UpdateSeeder); ok {
			t.Errorf("%T should not implement UpdateSeeder", p)
		}
	}
}

func TestDecodeVsParseRuntimeHeader(t *testing.T) {
	for _, tc := range []struct {
		name     string
		magic    uint32
		reserved uint32
	}{
		{name: "tplink_non_poe", magic: 0x12341085, reserved: 0x332255FF},
		{name: "tplink_poe", magic: 0x50451085, reserved: 0x332256FF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enc := RuntimeHeader{
				Magic:      tc.magic,
				Length:     0x10F340,
				HeaderSum:  0x123,
				PayloadSum: 0x456,
				Reserved:   tc.reserved,
			}.Encode()

			got, ok := DecodeRuntimeHeader(enc[:])
			if !ok {
				t.Fatal("DecodeRuntimeHeader returned ok=false")
			}
			if got.Magic != tc.magic || got.Reserved != tc.reserved || got.Length != 0x10F340 {
				t.Fatalf("DecodeRuntimeHeader = %+v, want magic=0x%08X reserved=0x%08X", got, tc.magic, tc.reserved)
			}
			if _, err := ParseRuntimeHeader(enc[:]); err == nil {
				t.Fatalf("ParseRuntimeHeader accepted unregistered header 0x%08X/0x%08X", tc.magic, tc.reserved)
			}
		})
	}

	// A full dump whose 0x1D000 header uses an unregistered magic falls back to ProfileUnmanaged cleanly.
	full := bytes.Repeat([]byte{0xFF}, 0x200000)
	full[0], full[1] = 0x00, 0x40
	unreg := RuntimeHeader{Magic: 0x12341085, Length: 0x10F340, Reserved: 0x332255FF}.Encode()
	copy(full[FullPayloadBlock3Offset:], unreg[:])

	info, err := Inspect(full, "unregistered-full.bin")
	if err != nil {
		t.Fatalf("Inspect(unregistered-full): %v", err)
	}
	if info.Container != ContainerFull || info.Profile != ProfileUnmanaged || info.Header != nil {
		t.Fatalf("got (%v, %v, %v), want (ContainerFull, ProfileUnmanaged, nil Header)", info.Container, info.Profile, info.Header)
	}
}

type stubAlwaysMatchProfile struct {
	id ProfileID
}

func (s stubAlwaysMatchProfile) ID() ProfileID { return s.id }
func (stubAlwaysMatchProfile) Match(_ []byte, _ ContainerKind, _ *RuntimeHeader) bool {
	return true
}
func (stubAlwaysMatchProfile) PopulateInfo(_ []byte, _ *ImageInfo) {}

func TestProfileOrderIndependenceAndAmbiguity(t *testing.T) {
	rpImg := bytes.Repeat([]byte{0xFF}, 0x80000)
	rpImg[0], rpImg[1] = 0x00, 0x40
	copy(rpImg[0x100:], []byte("A minimal prompt to explore the RTL8372"))

	if (unmanagedProfile{}).Match(rpImg, ContainerFull, nil) {
		t.Fatal("unmanagedProfile.Match returned true on an RTLPlayground image")
	}

	unmanagedImg := bytes.Repeat([]byte{0xFF}, 0x80000)
	unmanagedImg[0], unmanagedImg[1] = 0x00, 0x40
	oemUpdate := makeDeterministicSyntheticOEMUpdate(t)
	oemHdr, ok := DecodeRuntimeHeader(oemUpdate[:HeaderLength])
	if !ok {
		t.Fatal("DecodeRuntimeHeader failed on synthetic OEM update")
	}

	// Reversing specificProfiles and placing fallback explicitly must preserve identical classification.
	reversed := slices.Clone(specificProfiles)
	slices.Reverse(reversed)

	for _, order := range [][]Profile{specificProfiles, reversed} {
		gotRP, err := matchProfileWith(order, fallbackFullProfile, rpImg, ContainerFull, nil)
		if err != nil || gotRP.ID() != ProfileRTLPlayground {
			t.Fatalf("RTLPlayground match = (%v, %v), want %s", gotRP, err, ProfileRTLPlayground)
		}
		gotUnm, err := matchProfileWith(order, fallbackFullProfile, unmanagedImg, ContainerFull, nil)
		if err != nil || gotUnm.ID() != ProfileUnmanaged {
			t.Fatalf("unmanaged match = (%v, %v), want %s", gotUnm, err, ProfileUnmanaged)
		}
		gotOEM, err := matchProfileWith(order, fallbackFullProfile, oemUpdate, ContainerUpdate, &oemHdr)
		if err != nil || gotOEM.ID() != ProfileRealtekOEM {
			t.Fatalf("OEM match = (%v, %v), want %s", gotOEM, err, ProfileRealtekOEM)
		}
	}

	// Overlapping positive-signature profiles fail loudly instead of silently shadowing by slice order.
	overlapping := []Profile{rtlPlaygroundProfile{}, stubAlwaysMatchProfile{id: "shadow"}}
	if _, err := matchProfileWith(overlapping, fallbackFullProfile, rpImg, ContainerFull, nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("overlapping match err = %v, want ambiguous error", err)
	}
}

type stubNon0x3412Profile struct{}

func (stubNon0x3412Profile) ID() ProfileID { return ProfileTPLinkEasySmart }
func (p stubNon0x3412Profile) ValidateHeader(h RuntimeHeader) (bool, error) {
	if h.Magic&0xFFFFF000 != 0x50451000 {
		return false, nil
	}
	if h.Reserved != 0x332256FF {
		return true, fmt.Errorf("invalid header reserved: 0x%08x (expected 0x332256ff)", h.Reserved)
	}
	return true, nil
}
func (p stubNon0x3412Profile) Match(_ []byte, _ ContainerKind, hdr *RuntimeHeader) bool {
	if hdr == nil {
		return false
	}
	matched, err := p.ValidateHeader(*hdr)
	return matched && err == nil
}
func (stubNon0x3412Profile) PopulateInfo(_ []byte, _ *ImageInfo) {}

func TestNon0x3412HeaderPrefixDiagnostics(t *testing.T) {
	profiles := []Profile{oemProfile{}, stubNon0x3412Profile{}}

	t.Run("valid_0x5045_update", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
		enc := RuntimeHeader{
			Magic:    0x50451085,
			Length:   32,
			Reserved: 0x332256FF,
		}.Encode()
		copy(raw[:HeaderLength], enc[:])

		kind, hdr, err := resolveContainerWith(profiles, raw)
		if err != nil {
			t.Fatalf("resolveContainerWith: %v", err)
		}
		if kind != ContainerUpdate || hdr == nil || hdr.Magic != 0x50451085 {
			t.Fatalf("got (%v, %+v), want ContainerUpdate 0x50451085", kind, hdr)
		}
	})

	t.Run("bad_reserved_on_0x5045_surfaces_specific_error", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
		enc := RuntimeHeader{
			Magic:    0x50451085,
			Length:   32,
			Reserved: 0x332255FF,
		}.Encode()
		copy(raw[:HeaderLength], enc[:])

		_, _, err := resolveContainerWith(profiles, raw)
		if err == nil || !strings.Contains(err.Error(), "invalid header reserved") {
			t.Fatalf("err = %v, want invalid header reserved", err)
		}
	})

	t.Run("bad_reserved_on_0x1234_surfaces_specific_error", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
		enc := RuntimeHeader{
			Magic:    HeaderMagic,
			Length:   32,
			Reserved: 0x11111111,
		}.Encode()
		copy(raw[:HeaderLength], enc[:])

		_, _, err := resolveContainerWith(profiles, raw)
		if err == nil || !strings.Contains(err.Error(), "invalid header reserved") {
			t.Fatalf("err = %v, want invalid header reserved", err)
		}
	})

	t.Run("unrelated_magic_returns_unrecognized", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
		binary.BigEndian.PutUint32(raw[:4], 0xCAFEBABE)

		_, _, err := resolveContainerWith(profiles, raw)
		if err == nil || !strings.Contains(err.Error(), "unrecognized image magic 0xfeca") {
			t.Fatalf("err = %v, want unrecognized image magic 0xfeca", err)
		}
	})
}
