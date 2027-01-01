package firmware

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"net"
	"slices"
	"strings"
	"testing"
)

func TestAssembleFullFlashPureNoVendorNVRAM(t *testing.T) {
	update := makeSyntheticUpdate(t, syntheticUpdateOpts{b1Fill: new(byte(0x11)), b2Fill: new(byte(0x22)), b3Fill: new(byte(0x33))})
	full, patches, err := assembleFullFlash(update)
	if err != nil {
		t.Fatalf("assembleFullFlash: %v", err)
	}
	if len(patches) != 2 ||
		patches[0].Kind != FlashPatchVectorStubs || !patches[0].SyntheticCode || patches[0].Offset != 2 || patches[0].Length != 0x5E ||
		patches[1].Kind != FlashPatchHandoffStub || !patches[1].SyntheticCode || patches[1].Offset != 2+0x80 || patches[1].Length != 6 {
		t.Fatalf("unexpected assembleFullFlash patches: %+v", patches)
	}
	if len(full) != 0x200000 {
		t.Fatalf("len(full) = 0x%X, want 0x200000", len(full))
	}
	if got := binary.LittleEndian.Uint16(full[0:2]); got != 0x4000 {
		t.Fatalf("full[0:2] LE = 0x%04X, want 0x4000", got)
	}
	resetStub := []byte{0x02, 0x00, 0x80}
	if !bytes.Equal(full[2:5], resetStub) {
		t.Fatalf("reset vector stub = %x, want %x", full[2:5], resetStub)
	}
	handoffStub := []byte{0x75, 0x97, 0x00, 0x02, 0x10, 0x00}
	if !bytes.Equal(full[2+0x80:2+0x86], handoffStub) {
		t.Fatalf("bootloader handoff stub = %x, want %x", full[2+0x80:2+0x86], handoffStub)
	}
	stubs := []byte{0x03, 0x0B, 0x13, 0x1B, 0x23, 0x2B, 0x43, 0x4B, 0x53, 0x5B}
	stubBytes := map[int]bool{
		2: true, 3: true, 4: true,
		2 + 0x80: true, 2 + 0x81: true, 2 + 0x82: true,
		2 + 0x83: true, 2 + 0x84: true, 2 + 0x85: true,
	}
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
		t.Fatal("PayloadBlock1 mismatch in assembleFullFlash output")
	}
	if !bytes.Equal(full[FullPayloadBlock2Offset:FullPayloadBlock2Offset+PayloadBlock2Length],
		update[updatePayloadBlock2Offset:updatePayloadBlock2Offset+PayloadBlock2Length]) {
		t.Fatal("PayloadBlock2 mismatch in assembleFullFlash output")
	}
	b3 := update[UpdatePayloadBlock3Offset:]
	if !bytes.Equal(full[FullPayloadBlock3Offset:FullPayloadBlock3Offset+len(b3)], b3) {
		t.Fatal("PayloadBlock3 mismatch in assembleFullFlash output")
	}
	if slices.ContainsFunc(full[ConfigMACOffset:], func(b byte) bool { return b != 0xFF }) {
		t.Fatal("assembleFullFlash wrote into NVRAM config region (>= 0x1FC000), want pure 0xFF")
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
		if _, ok := full.(WriteSectorProvider); !ok {
			t.Errorf("%T must implement WriteSectorProvider", full)
		}
	}

	if _, ok := any(rtlPlaygroundProfile{}).(FlashProvisioner); !ok {
		t.Errorf("%T must implement FlashProvisioner", rtlPlaygroundProfile{})
	}
	if _, ok := any(rtlPlaygroundProfile{}).(WriteSectorProvider); !ok {
		t.Errorf("%T must implement WriteSectorProvider", rtlPlaygroundProfile{})
	}
	if _, ok := any(unmanagedProfile{}).(WriteSectorProvider); ok {
		t.Errorf("%T should not implement WriteSectorProvider", unmanagedProfile{})
	}

	for _, p := range []Profile{rtlPlaygroundProfile{}, unmanagedProfile{}} {
		if _, ok := any(p).(HeaderMatcher); ok {
			t.Errorf("%T should not implement HeaderMatcher", p)
		}
		if _, ok := any(p).(UpdateSeeder); ok {
			t.Errorf("%T should not implement UpdateSeeder", p)
		}
		if _, ok := any(p).(BoardResolver); ok {
			t.Errorf("%T should not implement BoardResolver", p)
		}
		if _, ok := any(p).(LiveIPReader); ok {
			t.Errorf("%T should not implement LiveIPReader", p)
		}
	}
	if _, ok := any(unmanagedProfile{}).(FlashProvisioner); ok {
		t.Errorf("%T should not implement FlashProvisioner", unmanagedProfile{})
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

			got, ok := decodeRuntimeHeader(enc[:])
			if !ok {
				t.Fatal("decodeRuntimeHeader returned ok=false")
			}
			if got.Magic != tc.magic || got.Reserved != tc.reserved || got.Length != 0x10F340 {
				t.Fatalf("decodeRuntimeHeader = %+v, want magic=0x%08X reserved=0x%08X", got, tc.magic, tc.reserved)
			}
			if _, err := parseRuntimeHeader(enc[:]); err == nil {
				t.Fatalf("parseRuntimeHeader accepted unregistered header 0x%08X/0x%08X", tc.magic, tc.reserved)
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
	oemUpdate := makeSyntheticUpdate(t, syntheticUpdateOpts{b1Fill: new(byte(0x11)), b2Fill: new(byte(0x22)), b3Fill: new(byte(0x33))})
	oemHdr, ok := decodeRuntimeHeader(oemUpdate[:HeaderLength])
	if !ok {
		t.Fatal("decodeRuntimeHeader failed on synthetic OEM update")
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
		{name: "unmanaged", info: ImageInfo{Profile: ProfileUnmanaged}, wantUID: defaultUIDV1},
		{name: "unmanaged_with_otp", info: ImageInfo{Profile: ProfileUnmanaged, OTPAlgo: OTPAlgoV2_1}, wantUID: defaultUIDV2, algo: OTPAlgoV2_1, hexOTP: true, wantAlias: true},
		{name: "rtlplayground", info: ImageInfo{Profile: ProfileRTLPlayground}, wantUID: defaultUIDV1},
		{name: "rtlplayground_with_otp", info: ImageInfo{Profile: ProfileRTLPlayground, OTPAlgo: OTPAlgoV1_1}, wantUID: defaultUIDV1, algo: OTPAlgoV1_1, wantAlias: true},
		{name: "oem_no_otp", info: ImageInfo{Profile: ProfileRealtekOEM}, wantUID: defaultUIDV1, wantAlias: true},
		{name: "oem_v1_2", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV1_2}, wantUID: defaultUIDV1, algo: OTPAlgoV1_2, wantAlias: true},
		{name: "oem_v2_1", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV2_1}, wantUID: defaultUIDV2, algo: OTPAlgoV2_1, hexOTP: true, wantAlias: true},
		{name: "oem_v2_2", info: ImageInfo{Profile: ProfileRealtekOEM, OTPAlgo: OTPAlgoV2_2}, wantUID: defaultUIDV2, algo: OTPAlgoV2_2, hexOTP: true, wantAlias: true},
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
			if tc.info.Profile == ProfileRTLPlayground {
				if len(img.Data) != rtlPlaygroundMinFlashSize {
					t.Fatalf("RTLPlayground flash len = 0x%X, want 0x%X", len(img.Data), rtlPlaygroundMinFlashSize)
				}
				if slices.ContainsFunc(img.Data[len(raw):], func(b byte) bool { return b != 0xFF }) {
					t.Fatal("RTLPlayground padded tail contains non-0xFF bytes")
				}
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
			if tc.algo == OTPAlgoNone {
				if len(img.Patches) != 0 {
					t.Fatalf("unexpected pre-boot patches for %s: %v", tc.name, img.Patches)
				}
			} else {
				wantLen := 16
				if tc.hexOTP {
					wantLen = 64
				}
				if len(img.Patches) != 1 || img.Patches[0].Kind != FlashPatchOTPProvision ||
					img.Patches[0].Offset != 0 || img.Patches[0].Length != wantLen || img.Patches[0].SyntheticCode {
					t.Fatalf("unexpected OTP patches for %s: %+v (want len=%d)", tc.name, img.Patches, wantLen)
				}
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

	rawNoop := []byte{0x00, 0x40, 0x80, 0xFE}
	infoNoop := ImageInfo{Path: "noop.bin", Kind: ImageKindFullUnmanaged}
	if gotRaw, gotInfo, err := OverrideMAC(rawNoop, infoNoop, nil); err != nil || !bytes.Equal(gotRaw, rawNoop) || gotInfo.Path != infoNoop.Path {
		t.Fatalf("OverrideMAC(nil) = (%x, %+v, %v), want no-op", gotRaw, gotInfo, err)
	}
	if _, _, err := OverrideMAC([]byte{0x00, 0x40}, ImageInfo{Kind: ImageKindFullUnmanaged}, newMAC); err == nil {
		t.Fatal("OverrideMAC succeeded on unmanaged image")
	}
	if _, _, err := OverrideMAC([]byte{0x00, 0x40}, ImageInfo{Kind: ImageKindFullRTLPlayground}, newMAC); err == nil {
		t.Fatal("OverrideMAC succeeded on RTLPlayground image without MACOffset")
	}

	update := makeSyntheticUpdate(t, syntheticUpdateOpts{
		b1Fill: new(byte(0x11)),
		b2Fill: new(byte(0x22)),
		b3Fill: new(byte(0x33)),
		mutate: func(raw []byte) {
			copy(raw[UpdatePayloadBlock3Offset+HeaderLength+0x200:], []byte{0x23, 0x79, 0x23, 0x79, 0x00, 10, 42, 0, 99})
		},
	})
	updInfo, err := Inspect(update, "update.bin")
	if err != nil {
		t.Fatalf("Inspect(update): %v", err)
	}
	if updInfo.IP.String() != "10.42.0.99" {
		t.Fatalf("Inspect(update) IP = %s, want 10.42.0.99", updInfo.IP)
	}
	patched, patchedInfo, err := OverrideMAC(update, updInfo, newMAC)
	if err != nil {
		t.Fatalf("OverrideMAC(update): %v", err)
	}
	if len(patched) != 0x200000 || patchedInfo.Path != "update.bin" || !bytes.Equal(patchedInfo.MAC, newMAC) || !patchedInfo.ChecksumValid {
		t.Fatalf("OverrideMAC(update) = len %#X info=%+v", len(patched), patchedInfo)
	}

	// ReadLiveIP reads OEM XDATA/flash and returns false for profiles without LiveIPReader.
	writeCfg := func(dst []byte, dhcp byte, ip [4]byte) {
		binary.BigEndian.PutUint32(dst[0:4], configMagic)
		dst[4] = dhcp
		copy(dst[5:9], ip[:])
	}

	flashWithIP := bytes.Clone(patched)
	writeCfg(flashWithIP[ConfigUserOffset:], 0, [4]byte{10, 20, 30, 40})
	if ip, dhcpPending, ok := ReadLiveIP(patchedInfo, make([]byte, 64), flashWithIP); !ok || dhcpPending || ip != ([4]byte{10, 20, 30, 40}) {
		t.Fatalf("ReadLiveIP flash fallback = (%v, %v, %v), want (10.20.30.40, false, true)", ip, dhcpPending, ok)
	}
	for _, bad := range [][4]byte{
		{0, 0, 0, 0},
		{192, 168, 2, 0},
		{192, 168, 2, 255},
		{255, 255, 255, 255},
	} {
		badFlash := bytes.Clone(patched)
		writeCfg(badFlash[ConfigUserOffset:], 0, bad)
		if ip, dhcpPending, ok := ReadLiveIP(patchedInfo, make([]byte, 64), badFlash); ok || dhcpPending || ip != ([4]byte{}) {
			t.Fatalf("ReadLiveIP bad flash IP %v = (%v, %v, %v), want (0.0.0.0, false, false)", bad, ip, dhcpPending, ok)
		}
	}

	xdata := make([]byte, 64)
	writeCfg(xdata[8:], 1, [4]byte{0, 0, 0, 0}) // DHCP pending, IP 0.0.0.0
	if _, dhcpPending, ok := ReadLiveIP(patchedInfo, xdata, patched); ok || !dhcpPending {
		t.Fatalf("ReadLiveIP pending = (%v, %v), want (dhcpPending=true, ok=false)", dhcpPending, ok)
	}
	writeCfg(xdata[40:], 0, [4]byte{192, 168, 99, 2})
	if ip, dhcpPending, ok := ReadLiveIP(patchedInfo, xdata, patched); !ok || dhcpPending || ip != ([4]byte{192, 168, 99, 2}) {
		t.Fatalf("ReadLiveIP second XDATA struct = (%v, %v, %v), want (192.168.99.2, false, true)", ip, dhcpPending, ok)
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

func TestLegitimateWriteSectors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		profile   ProfileID
		wantCount int
	}{
		{"oem", ProfileRealtekOEM, 4},
		{"tplink", ProfileTPLinkEasySmart, 3},
		{"rtlplayground", ProfileRTLPlayground, 2},
		{"unmanaged", ProfileUnmanaged, 0},
		{"unknown", ProfileUnknown, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sectors := LegitimateWriteSectors(ImageInfo{Profile: tc.profile})
			if len(sectors) != tc.wantCount {
				t.Fatalf("len(sectors) = %d, want %d (%+v)", len(sectors), tc.wantCount, sectors)
			}
			prevEnd := -1
			for _, s := range sectors {
				if s.Start < 0 || s.Start&0xFFF != 0 || s.Length <= 0 || s.Length&0xFFF != 0 || s.Purpose == "" {
					t.Fatalf("invalid sector range: %+v", s)
				}
				if s.Start < prevEnd {
					t.Fatalf("sectors not sorted and non-overlapping: %+v (prevEnd=0x%X)", sectors, prevEnd)
				}
				prevEnd = s.Start + s.Length
			}
			// Mutating returned slice must not affect subsequent calls.
			if len(sectors) > 0 {
				sectors[0].Start = 0xDEADBEEF
				if got := LegitimateWriteSectors(ImageInfo{Profile: tc.profile})[0].Start; got == 0xDEADBEEF {
					t.Fatal("LegitimateWriteSectors aliased internal slice")
				}
			}
		})
	}
}

func TestFlashPatchRecordFullFlow(t *testing.T) {
	// OEM update -> ExpandUpdateToFull -> OverrideMAC -> ProvisionFlash carries all patches forward.
	upd := makeSyntheticUpdate(t, syntheticUpdateOpts{b1Fill: new(byte(0x11)), b2Fill: new(byte(0x22)), b3Fill: new(byte(0x33))})
	updInfo, err := Inspect(upd, "oem-upd.bin")
	if err != nil {
		t.Fatalf("Inspect(upd): %v", err)
	}
	full, fullInfo, err := ExpandUpdateToFull(upd)
	if err != nil {
		t.Fatalf("ExpandUpdateToFull: %v", err)
	}
	if len(fullInfo.Patches) != 4 ||
		fullInfo.Patches[0].Kind != FlashPatchVectorStubs || !fullInfo.Patches[0].SyntheticCode ||
		fullInfo.Patches[1].Kind != FlashPatchHandoffStub || !fullInfo.Patches[1].SyntheticCode ||
		fullInfo.Patches[2].Kind != FlashPatchSeededMAC || fullInfo.Patches[2].SyntheticCode ||
		fullInfo.Patches[3].Kind != FlashPatchSeededPSE || fullInfo.Patches[3].SyntheticCode {
		t.Fatalf("ExpandUpdateToFull patches = %+v", fullInfo.Patches)
	}

	// OverrideMAC on update records vector + handoff + seeded MAC + seeded PSE + mac-override.
	overrideMAC := net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	over, overInfo, err := OverrideMAC(upd, updInfo, overrideMAC)
	if err != nil {
		t.Fatalf("OverrideMAC(upd): %v", err)
	}
	if len(overInfo.Patches) != 5 || overInfo.Patches[4].Kind != FlashPatchMACOverride ||
		overInfo.Patches[4].Offset != ConfigMACOffset || overInfo.Patches[4].Length != 6 {
		t.Fatalf("OverrideMAC(upd) patches = %+v", overInfo.Patches)
	}

	// Re-applying the exact same MAC records no extra patch.
	_, sameInfo, err := OverrideMAC(over, overInfo, overrideMAC)
	if err != nil {
		t.Fatalf("OverrideMAC(same): %v", err)
	}
	if len(sameInfo.Patches) != 5 {
		t.Fatalf("OverrideMAC(same) appended duplicate patch: %+v", sameInfo.Patches)
	}

	// ProvisionFlash preserves prior patches (and adds OTP when set).
	prov, err := ProvisionFlash(full, fullInfo)
	if err != nil {
		t.Fatalf("ProvisionFlash: %v", err)
	}
	if len(prov.Patches) != 4 {
		t.Fatalf("ProvisionFlash dropped prior patches: %+v", prov.Patches)
	}
	fullInfo.OTPAlgo = OTPAlgoV1_1
	provOTP, err := ProvisionFlash(full, fullInfo)
	if err != nil {
		t.Fatalf("ProvisionFlash(OTP): %v", err)
	}
	if len(provOTP.Patches) != 5 || provOTP.Patches[4].Kind != FlashPatchOTPProvision {
		t.Fatalf("ProvisionFlash(OTP) patches = %+v", provOTP.Patches)
	}
}

func TestInvalidNVRAMMACRejectedOEMAndTPLink(t *testing.T) {
	badMACs := [][]byte{
		{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
		{0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01},
	}

	for _, tc := range []struct {
		name     string
		magic    uint32
		reserved uint32
	}{
		{"oem", HeaderMagic, HeaderReserved},
		{"tplink", 0x12341085, 0x332255FF},
	} {
		upd := makeSyntheticUpdate(t, syntheticUpdateOpts{
			magic:    tc.magic,
			reserved: tc.reserved,
			b1Fill:   new(byte(0x11)),
			b2Fill:   new(byte(0x22)),
			b3Fill:   new(byte(0x33)),
		})
		baseFull, _, err := ExpandUpdateToFull(upd)
		if err != nil {
			t.Fatalf("%s ExpandUpdateToFull: %v", tc.name, err)
		}
		for _, bad := range badMACs {
			img := bytes.Clone(baseFull)
			copy(img[ConfigMACOffset:ConfigMACOffset+6], bad)
			info, err := Inspect(img, tc.name+".bin")
			if err != nil {
				t.Fatalf("%s Inspect(%x): %v", tc.name, bad, err)
			}
			if info.MAC != nil {
				t.Fatalf("%s accepted invalid NVRAM MAC %x as %v", tc.name, bad, info.MAC)
			}
			if info.MACOffset != ConfigMACOffset {
				t.Fatalf("%s cleared MACOffset to 0x%X, want 0x%X", tc.name, info.MACOffset, ConfigMACOffset)
			}
		}
	}
}
