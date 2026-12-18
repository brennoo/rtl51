package firmware

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"net"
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
	stubs := []byte{0x00, 0x03, 0x0B, 0x13, 0x1B, 0x23, 0x2B, 0x43, 0x4B, 0x53, 0x5B}
	stubBytes := make(map[int]bool, len(stubs)*3)
	for _, vec := range stubs {
		off := 2 + int(vec)
		want := []byte{0x02, 0x10, vec}
		if !bytes.Equal(full[off:off+3], want) {
			t.Fatalf("vector 0x%02X stub = %x, want %x", vec, full[off:off+3], want)
		}
		stubBytes[off] = true
		stubBytes[off+1] = true
		stubBytes[off+2] = true
	}
	for off := 2; off < FullPayloadBlock1Offset; off++ {
		if !stubBytes[off] && full[off] != 0xFF {
			t.Fatalf("unexpected non-0xFF byte 0x%02X in bootloader region at flash offset 0x%04X", full[off], off)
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
	for _, full := range []any{oemProfile{}, tplinkProfile{}} {
		if _, ok := full.(HeaderMatcher); !ok {
			t.Errorf("%T must implement HeaderMatcher", full)
		}
		if _, ok := full.(UpdateSeeder); !ok {
			t.Errorf("%T must implement UpdateSeeder", full)
		}
		if _, ok := full.(FlashProvisioner); !ok {
			t.Errorf("%T must implement FlashProvisioner", full)
		}
		if _, ok := full.(BoardResolver); !ok {
			t.Errorf("%T must implement BoardResolver", full)
		}
		if _, ok := full.(LiveIPReader); !ok {
			t.Errorf("%T must implement LiveIPReader", full)
		}
	}

	for _, p := range []Profile{rtlPlaygroundProfile{}, unmanagedProfile{}} {
		if _, ok := any(p).(HeaderMatcher); ok {
			t.Errorf("%T should not implement HeaderMatcher", p)
		}
		if _, ok := any(p).(UpdateSeeder); ok {
			t.Errorf("%T should not implement UpdateSeeder", p)
		}
		if _, ok := any(p).(FlashProvisioner); ok {
			t.Errorf("%T should not implement FlashProvisioner", p)
		}
		if _, ok := any(p).(BoardResolver); ok {
			t.Errorf("%T should not implement BoardResolver", p)
		}
		if _, ok := any(p).(LiveIPReader); ok {
			t.Errorf("%T should not implement LiveIPReader", p)
		}
	}
}

func TestDecodeVsParseRuntimeHeader(t *testing.T) {
	for _, tc := range []struct {
		name     string
		magic    uint32
		reserved uint32
	}{
		{name: "unregistered_a", magic: 0x99991085, reserved: 0x332255FF},
		{name: "unregistered_b", magic: 0xCAFE1085, reserved: 0x332256FF},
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
	unreg := RuntimeHeader{Magic: 0x99991085, Length: 0x10F340, Reserved: 0x332255FF}.Encode()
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

func TestProvisionFlash(t *testing.T) {
	allFF := bytes.Repeat([]byte{0xFF}, 256)
	for _, tc := range []struct {
		name      string
		info      ImageInfo
		wantUID   [8]byte
		algo      OTPAlgo
		hexOTP    bool
		wantAlias bool
	}{
		{name: "unmanaged", info: ImageInfo{Profile: ProfileUnmanaged}, wantUID: DefaultUIDV1},
		{name: "unmanaged_with_otp", info: ImageInfo{Profile: ProfileUnmanaged, OTPAlgo: OTPAlgoV2_1}, wantUID: DefaultUIDV2, algo: OTPAlgoV2_1, hexOTP: true, wantAlias: true},
		{name: "rtlplayground", info: ImageInfo{Profile: ProfileRTLPlayground}, wantUID: DefaultUIDV1},
		{name: "rtlplayground_with_otp", info: ImageInfo{Profile: ProfileRTLPlayground, OTPAlgo: OTPAlgoV1_1}, wantUID: DefaultUIDV1, algo: OTPAlgoV1_1, wantAlias: true},
		{name: "oem_no_otp", info: ImageInfo{Profile: ProfileRealtekOEM}, wantUID: DefaultUIDV1, wantAlias: true},
		{name: "oem_v1_2", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV1_2}, wantUID: DefaultUIDV1, algo: OTPAlgoV1_2, wantAlias: true},
		{name: "oem_v2_1", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV2_1}, wantUID: DefaultUIDV2, algo: OTPAlgoV2_1, hexOTP: true, wantAlias: true},
		{name: "oem_v2_2", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV2_2}, wantUID: DefaultUIDV2, algo: OTPAlgoV2_2, hexOTP: true, wantAlias: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte{0x00, 0x40, 0x80, 0xFE}
			img, err := ProvisionFlash(raw, tc.info)
			if err != nil {
				t.Fatalf("ProvisionFlash: %v", err)
			}
			img.Data[0] = 0xAA
			if raw[0] != 0x00 {
				t.Fatal("ProvisionFlash aliased input slice")
			}
			if img.UID != tc.wantUID {
				t.Fatalf("UID = %x, want %x", img.UID, tc.wantUID)
			}
			if img.SecRegZeroAlias != tc.wantAlias {
				t.Fatalf("SecRegZeroAlias = %v, want %v", img.SecRegZeroAlias, tc.wantAlias)
			}
			var wantSecReg [3][256]byte
			for r := range wantSecReg {
				copy(wantSecReg[r][:], allFF)
			}
			if tc.algo != OTPAlgoNone {
				otpBytes, err := GenerateOTP(tc.algo, tc.wantUID)
				if err != nil {
					t.Fatalf("GenerateOTP: %v", err)
				}
				if tc.hexOTP {
					hex.Encode(wantSecReg[0][:64], otpBytes)
				} else {
					copy(wantSecReg[0][:], otpBytes)
				}
			}
			if img.SecReg != wantSecReg {
				t.Fatalf("SecReg[0] mismatch: got %x want %x", img.SecReg[0][:80], wantSecReg[0][:80])
			}
			if len(img.Patches) != 0 {
				t.Fatalf("unexpected pre-boot patches for %s: %v", tc.name, img.Patches)
			}
		})
	}
}

func TestResolveBoard(t *testing.T) {
	spec, ok := ResolveBoard(ImageInfo{BoardName: "MyBoard", BoardPortMap: []uint8{1, 2, 3}})
	if !ok || spec.Name != "MyBoard" || !slices.Equal(spec.FrontToChip, []uint8{1, 2, 3}) {
		t.Fatalf("BoardPortMap = (%+v, %v)", spec, ok)
	}

	spec, ok = ResolveBoard(ImageInfo{Profile: ProfileRealtekOEM, Header: &RuntimeHeader{PayloadSum: 0x04889A82}})
	if !ok || spec.Name != "4GT+2XGT" || !slices.Equal(spec.FrontToChip, []uint8{4, 5, 6, 7, 3, 8}) {
		t.Fatalf("OEM Horaco = (%+v, %v)", spec, ok)
	}

	spec, ok = ResolveBoard(ImageInfo{Profile: ProfileRealtekOEM, SerialPassword: "Hs2021cfgmg"})
	if !ok || spec.Name != "4GT+2SFP" {
		t.Fatalf("OEM Hasivo = (%+v, %v)", spec, ok)
	}

	if _, ok := ResolveBoard(ImageInfo{Profile: ProfileUnmanaged, ExpectedChipID: 0x83720000}); ok {
		t.Fatal("ResolveBoard returned true for unmanaged profile, want false")
	}
}

func TestOverrideMACAndReadLiveIP(t *testing.T) {
	newMAC := net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}

	if _, _, err := OverrideMAC([]byte{0x00, 0x40}, ImageInfo{Kind: ImageKindFullUnmanaged}, newMAC); err == nil {
		t.Fatal("OverrideMAC succeeded on unmanaged image")
	}
	if _, _, err := OverrideMAC([]byte{0x00, 0x40}, ImageInfo{Kind: ImageKindFullRTLPlayground}, newMAC); err == nil {
		t.Fatal("OverrideMAC succeeded on RTLPlayground image without MACOffset")
	}

	update := makeDeterministicSyntheticOEMUpdate(t)
	updInfo, err := Inspect(update, "update.bin")
	if err != nil {
		t.Fatalf("Inspect(update): %v", err)
	}
	patched, patchedInfo, err := OverrideMAC(update, updInfo, newMAC)
	if err != nil {
		t.Fatalf("OverrideMAC(update): %v", err)
	}
	if len(patched) != 0x200000 || patchedInfo.Path != "update.bin" || !bytes.Equal(patchedInfo.MAC, newMAC) || !patchedInfo.ChecksumValid {
		t.Fatalf("OverrideMAC(update) = len %#X info=%+v", len(patched), patchedInfo)
	}

	// ReadLiveIP reads OEM XDATA/flash and returns false for profiles without LiveIPReader.
	xdata := make([]byte, 64)
	binary.BigEndian.PutUint32(xdata[8:], ConfigMagic)
	xdata[12] = 1 // DHCP pending, IP 0.0.0.0
	if _, dhcpPending, ok := ReadLiveIP(patchedInfo, xdata, patched); ok || !dhcpPending {
		t.Fatalf("ReadLiveIP pending = (%v, %v), want (dhcpPending=true, ok=false)", dhcpPending, ok)
	}
	copy(xdata[13:17], []byte{10, 20, 30, 40})
	if ip, dhcpPending, ok := ReadLiveIP(patchedInfo, xdata, patched); !ok || dhcpPending || ip != ([4]byte{10, 20, 30, 40}) {
		t.Fatalf("ReadLiveIP valid = (%v, %v, %v)", ip, dhcpPending, ok)
	}
	if _, _, ok := ReadLiveIP(ImageInfo{Profile: ProfileUnmanaged}, xdata, patched); ok {
		t.Fatal("ReadLiveIP returned true on ProfileUnmanaged")
	}
	if _, _, ok := ReadLiveIP(ImageInfo{Profile: ProfileRTLPlayground}, xdata, patched); ok {
		t.Fatal("ReadLiveIP returned true on ProfileRTLPlayground")
	}
}

func TestFlashImageApplyPatchBounds(t *testing.T) {
	img := FlashImage{Data: []byte{0x10, 0x20, 0x30, 0x40}}

	for _, tc := range []struct {
		name   string
		offset int
		repl   []byte
	}{
		{name: "negative_offset", offset: -1, repl: []byte{0xAA}},
		{name: "offset_past_end", offset: 5, repl: nil},
		{name: "replacement_past_end", offset: 3, repl: []byte{0xAA, 0xBB}},
		{name: "overflow_offset", offset: math.MaxInt, repl: []byte{0xAA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := img.applyPatch(tc.offset, tc.repl, FlashPatchRuntimeChecksum, "bad")
			if err == nil || !strings.Contains(err.Error(), "out of bounds") {
				t.Fatalf("applyPatch(%d, len=%d) err = %v, want out of bounds", tc.offset, len(tc.repl), err)
			}
		})
	}
	if len(img.Patches) != 0 {
		t.Fatalf("failed applyPatch calls appended patches: %+v", img.Patches)
	}

	// Identical bytes are a no-op without recording a patch.
	if err := img.applyPatch(1, []byte{0x20, 0x30}, FlashPatchSignCheckSignature, "noop"); err != nil {
		t.Fatalf("applyPatch(noop): %v", err)
	}
	if len(img.Patches) != 0 {
		t.Fatalf("expected 0 patches on identical slice, got %+v", img.Patches)
	}

	// Modified bytes update Data and append a structured FlashPatch.
	if err := img.applyPatch(1, []byte{0x99, 0x88}, FlashPatchSignCheckSignature, "updated"); err != nil {
		t.Fatalf("applyPatch(updated): %v", err)
	}
	if !bytes.Equal(img.Data, []byte{0x10, 0x99, 0x88, 0x40}) || len(img.Patches) != 1 || img.Patches[0].String() != "updated" {
		t.Fatalf("unexpected state after valid applyPatch: Data=%x Patches=%+v", img.Data, img.Patches)
	}
}
