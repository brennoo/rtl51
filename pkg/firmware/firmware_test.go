package firmware

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
)

type syntheticUpdateOpts struct {
	magic     uint32
	reserved  uint32
	b3BodyLen int
	totalSize int // overrides b3BodyLen when > 0
	b1Fill    *byte
	b2Fill    *byte
	b3Fill    *byte
	mutate    func(raw []byte)
	skipSeal  bool
}

func makeSyntheticUpdate(t testing.TB, opts syntheticUpdateOpts) []byte {
	t.Helper()
	magic := cmp.Or(opts.magic, HeaderMagic)
	reserved := cmp.Or(opts.reserved, HeaderReserved)
	total := opts.totalSize
	if total == 0 {
		total = UpdatePayloadBlock3Offset + HeaderLength + cmp.Or(opts.b3BodyLen, 0x400)
	}
	fillOrFF := func(dst []byte, b *byte) {
		fill := byte(0xFF)
		if b != nil {
			fill = *b
		}
		for i := range dst {
			dst[i] = fill
		}
	}

	raw := make([]byte, total)
	fillOrFF(raw, nil)
	if len(raw) >= UpdatePayloadBlock1Offset+PayloadBlock1Length {
		fillOrFF(raw[UpdatePayloadBlock1Offset:UpdatePayloadBlock1Offset+PayloadBlock1Length], opts.b1Fill)
	}
	if len(raw) >= updatePayloadBlock2Offset+PayloadBlock2Length {
		fillOrFF(raw[updatePayloadBlock2Offset:updatePayloadBlock2Offset+PayloadBlock2Length], opts.b2Fill)
	}
	if len(raw) > UpdatePayloadBlock3Offset+HeaderLength {
		fillOrFF(raw[UpdatePayloadBlock3Offset+HeaderLength:], opts.b3Fill)
	}
	if opts.mutate != nil {
		opts.mutate(raw)
	}

	hdr := RuntimeHeader{
		Magic:    magic,
		Length:   uint32(total - HeaderLength),
		Reserved: reserved,
	}.Encode()
	copy(raw[:HeaderLength], hdr[:])
	if len(raw) >= UpdatePayloadBlock3Offset+HeaderLength {
		copy(raw[UpdatePayloadBlock3Offset:UpdatePayloadBlock3Offset+HeaderLength], hdr[:])
	}
	if opts.skipSeal {
		return raw
	}
	sealed, _, err := UpdateChecksum(raw)
	if err != nil {
		t.Fatalf("UpdateChecksum: %v", err)
	}
	return sealed
}

func TestGenerateOTPVectors(t *testing.T) {
	// Test vector 1: encuid.py default UID "10093f30"
	// echo -n "10093f3010093f30" | openssl enc -nopad -aes-128-ecb -K $(printf '59494F4754fff00\0' | xxd -p) | xxd -l 8 -p
	otpV1, err := GenerateOTP(OTPAlgoV1_1, defaultUIDV1)
	if err != nil {
		t.Fatalf("GenerateOTP(OTPAlgoV1_1) failed: %v", err)
	}
	if len(otpV1) != 16 {
		t.Fatalf("expected 16-byte ASCII hex OTP for V1, got %d", len(otpV1))
	}
	// Verify against README.md vector for 10093f30
	wantV1ASCII := "572dad0d4ff6c745"
	if string(otpV1) != wantV1ASCII {
		t.Errorf("OTPAlgoV1_1 mismatch: got %q, want %q", string(otpV1), wantV1ASCII)
	}

	// Test vector 2: encuid2 E6632C25A344B330 from SWTG118AS/README.md line 371:
	// > 8b6b188f4c89279608de84cc514a4cff2caab8223dac2ecbada0909e4698626e
	otpV2, err := GenerateOTP(OTPAlgoV2_1, defaultUIDV2)
	if err != nil {
		t.Fatalf("GenerateOTP(OTPAlgoV2_1) failed: %v", err)
	}
	gotV2Hex := hex.EncodeToString(otpV2)
	wantV2Hex := "8b6b188f4c89279608de84cc514a4cff2caab8223dac2ecbada0909e4698626e"
	if gotV2Hex != wantV2Hex {
		t.Errorf("OTPAlgoV2_1 mismatch:\ngot:  %s\nwant: %s", gotV2Hex, wantV2Hex)
	}

	// Test vector 3: encuid2 -a 2 (OTPAlgoV2_2: key=$Fl0R0kmKh1*Jkme, shr=0) on defaultUIDV2.
	otpV22, err := GenerateOTP(OTPAlgoV2_2, defaultUIDV2)
	if err != nil {
		t.Fatalf("GenerateOTP(OTPAlgoV2_2) failed: %v", err)
	}
	if len(otpV22) != 32 {
		t.Fatalf("expected 32-byte OTP for V2_2, got %d", len(otpV22))
	}
	if bytes.Equal(otpV22, otpV2) {
		t.Fatal("OTPAlgoV2_2 produced identical bytes to OTPAlgoV2_1")
	}
}

func TestDetectOTPAlgoV2Variants(t *testing.T) {
	modifiedAES := []byte{0x75, 0xf0, 0x41, 0xa4, 0x00, 0x75, 0xf0, 0x29, 0xa4}
	uidReadShr26 := []byte{0x75, 0xb1, 0x4b, 0x75, 0x9e, 0x04, 0x75, 0x9d, 0x0e, 0xe8, 0xf5, 0xab, 0xd2, 0x82}
	uidReadShr26Reordered := []byte{0x75, 0x9d, 0x0e, 0x75, 0x9e, 0x04, 0x75, 0xb1, 0x4b, 0xd2, 0x82}
	uidReadShr26LongGap := slices.Concat(
		[]byte{0x75, 0x9d, 0x0e, 0x75, 0x9e, 0x04, 0x75, 0xb1, 0x4b},
		bytes.Repeat([]byte{0x00}, 24), // >16 instructions between SFR setup and GO
		[]byte{0xd2, 0x82},
	)
	uidReadDefaultDummy := []byte{0x75, 0xb1, 0x4b, 0x75, 0x9e, 0x04, 0xe8, 0xf5, 0xab, 0xd2, 0x82}
	uidReadShr0 := []byte{0x75, 0xb1, 0x4b, 0x75, 0x9e, 0x04, 0x75, 0x9d, 0x08, 0xe8, 0xf5, 0xab, 0xd2, 0x82}
	uidReadShr0Dual := []byte{
		0x75, 0x9d, 0x08, 0x75, 0x9e, 0x04, 0x75, 0xb1, 0x4b, 0xd2, 0x82, 0x20, 0x80, 0xfd,
		0x75, 0x9d, 0x0e, 0x75, 0x9e, 0x04, 0x75, 0xb1, 0x4b, 0xd2, 0x82, 0x20, 0x80, 0xfd,
	}

	makeFramedFull := func(bootCode, commonCode, bankedCode []byte) []byte {
		full := bytes.Repeat([]byte{0xFF}, 0x200000)
		full[0], full[1] = 0x00, 0x40
		copy(full[0x0002:], bootCode)
		copy(full[FullPayloadBlock1Offset:], commonCode)
		copy(full[FullPayloadBlock3Offset+HeaderLength:], bankedCode)
		hdr := RuntimeHeader{
			Magic:    HeaderMagic,
			Length:   uint32(PayloadBlock1Length + PayloadBlock2Length + HeaderLength + max(0x400, len(bankedCode))),
			Reserved: HeaderReserved,
		}.Encode()
		copy(full[FullPayloadBlock3Offset:], hdr[:])
		sealed, _, err := UpdateChecksum(full)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}
		return sealed
	}

	fullWithIncidentalNVRAMKey := makeFramedFull(v2Key2, uidReadShr26, modifiedAES)
	copy(fullWithIncidentalNVRAMKey[ConfigMACOffset+0x100:], v2Key2)

	for _, tc := range []struct {
		name string
		body []byte
		want OTPAlgo
	}{
		{
			name: "incidental_v2_2_key_without_modified_aes_is_ignored",
			body: slices.Concat([]byte("prefix"), v2Key2, v2Key2MOVX, []byte("suffix")),
			want: OTPAlgoNone,
		},
		{
			name: "v2_1_literal_key",
			body: slices.Concat(modifiedAES, []byte("prefix"), v2Key1, []byte("suffix")),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_keil_movx_key",
			body: slices.Concat(modifiedAES, []byte{0x90, 0x16, 0xe2}, v2Key1MOVX),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_keil_obfuscated_template",
			body: slices.Concat(modifiedAES, v2Key1MOVXTemplate),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_not_hijacked_by_earlier_incidental_v2_2_literal",
			body: slices.Concat(v2Key2, modifiedAES, v2Key1MOVXTemplate),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_not_hijacked_by_bootloader_or_nvram_v2_2_literal",
			body: fullWithIncidentalNVRAMKey,
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_unrelated_mul_0x41_does_not_misanchor_otp_module",
			body: slices.Concat(
				[]byte{0x75, 0xf0, 0x41, 0xa4}, // unrelated 65-byte struct index multiply
				v2Key2,
				bytes.Repeat([]byte{0x00}, 0x8000),
				modifiedAES,
				v2Key1MOVXTemplate,
			),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_modified_aes_with_shr26_uid_read",
			body: slices.Concat(modifiedAES, uidReadShr26),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_modified_aes_with_reordered_shr26_uid_read",
			body: slices.Concat(modifiedAES, uidReadShr26Reordered),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_uid_read_without_explicit_dummycycles_write",
			body: slices.Concat(modifiedAES, uidReadDefaultDummy),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_uid_read_with_long_instruction_gap_before_go",
			body: slices.Concat(v2Key2, modifiedAES, uidReadShr26LongGap),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_multiple_uid_reads_all_shr26",
			body: slices.Concat(modifiedAES, uidReadShr26, []byte{0x22}, uidReadShr26Reordered, []byte{0x22}),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_1_full_ignores_bootloader_shr0_and_banked_prefix_decoy",
			body: makeFramedFull(uidReadShr0, uidReadShr26Reordered, slices.Concat(modifiedAES, []byte{0x75, 0xb1, 0x4b, 0x75, 0x9e, 0x04})),
			want: OTPAlgoV2_1,
		},
		{
			name: "v2_2_literal_key",
			body: slices.Concat(modifiedAES, []byte("prefix"), v2Key2, []byte("suffix")),
			want: OTPAlgoV2_2,
		},
		{
			name: "v2_2_keil_movx_key",
			body: slices.Concat(modifiedAES, []byte{0x90, 0x16, 0xe2}, v2Key2MOVX),
			want: OTPAlgoV2_2,
		},
		{
			name: "v2_2_modified_aes_with_shr0_uid_read",
			body: slices.Concat(modifiedAES, uidReadShr0),
			want: OTPAlgoV2_2,
		},
		{
			name: "v2_2_second_operand_byte_0x75_not_misread_as_dummycycles_0x0e",
			// MOV 0x9D,#0x08; MOV 0xB1,#0x4B; MOV 0x9E,#0x04; MOV DPTR,#0x1275; SUBB A,R5 (0x9D); INC R6 (0x0E); SETB 0x82:
			// the 2nd operand byte of 0x90 (0x75) followed by 0x9D 0x0E must NOT overwrite dummy=0x08 with 0x0E.
			body: slices.Concat(modifiedAES, []byte{0x75, 0x9d, 0x08, 0x75, 0xb1, 0x4b, 0x75, 0x9e, 0x04, 0x90, 0x12, 0x75, 0x9d, 0x0e, 0xd2, 0x82}),
			want: OTPAlgoV2_2,
		},
		{
			name: "v2_2_modified_aes_with_dual_64bit_uid_read",
			body: slices.Concat(modifiedAES, uidReadShr0Dual),
			want: OTPAlgoV2_2,
		},
		{
			name: "v2_2_full_ignores_bootloader_and_banked_shr26_decoys",
			body: makeFramedFull(uidReadShr26, uidReadShr0, slices.Concat(modifiedAES, uidReadShr26)),
			want: OTPAlgoV2_2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			container, hdr, err := resolveContainer(tc.body)
			if err != nil {
				container = ContainerUnknown
				hdr = nil
			}
			got, err := detectOTPAlgo(tc.body, container, hdr)
			if err != nil {
				t.Fatalf("detectOTPAlgo() error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("detectOTPAlgo() = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("truncated_headed_full_excludes_bootloader_prefix", func(t *testing.T) {
		full := makeFramedFull(uidReadShr0, modifiedAES, nil)
		_, hdr, err := resolveContainer(full)
		if err != nil || hdr == nil {
			t.Fatalf("resolveContainer: hdr=%v err=%v", hdr, err)
		}
		if got, err := runtimeCommonCode(full[:FullPayloadBlock1Offset], ContainerFull, hdr); err != nil || len(got) != 0 {
			t.Fatalf("runtimeCommonCode(<= FullPayloadBlock1Offset) = (%x, %v), want (empty, nil)", got, err)
		}
		if got, err := runtimeCodeBytes(full[:FullPayloadBlock1Offset], ContainerFull, hdr); err != nil || len(got) != 0 {
			t.Fatalf("runtimeCodeBytes(<= FullPayloadBlock1Offset) = (%x, %v), want (empty, nil)", got, err)
		}
		truncated := full[:FullPayloadBlock1Offset+0x100]
		common, err := runtimeCommonCode(truncated, ContainerFull, hdr)
		if err != nil {
			t.Fatalf("runtimeCommonCode(truncated): %v", err)
		}
		code, err := runtimeCodeBytes(truncated, ContainerFull, hdr)
		if err != nil {
			t.Fatalf("runtimeCodeBytes(truncated): %v", err)
		}
		if len(common) != 0x100 || bytes.Contains(common, uidReadShr0) || !bytes.Equal(common, code) {
			t.Fatalf("runtimeCodeSlice(truncated headed full) leaked bootloader bytes: common=0x%x code=0x%x", len(common), len(code))
		}
		if got, err := detectOTPAlgo(truncated, ContainerFull, hdr); err != nil || got != OTPAlgoV2_1 {
			t.Fatalf("detectOTPAlgo(truncated headed full) = (%v, %v), want (%v, nil)", got, err, OTPAlgoV2_1)
		}
	})

	t.Run("malformed_header_length_returns_error", func(t *testing.T) {
		full := makeFramedFull(nil, modifiedAES, nil)
		badHdr := &RuntimeHeader{
			Magic:    HeaderMagic,
			Length:   0x10, // smaller than PayloadBlock1Length + PayloadBlock2Length + HeaderLength
			Reserved: HeaderReserved,
		}
		for _, kind := range []ContainerKind{ContainerFull, ContainerUpdate} {
			if _, err := runtimeCommonCode(full, kind, badHdr); err == nil || !strings.Contains(err.Error(), "payload block 3 out of bounds") {
				t.Fatalf("runtimeCommonCode(%v, badHdr) err = %v, want payload block 3 out of bounds", kind, err)
			}
			if _, err := runtimeCodeBytes(full, kind, badHdr); err == nil || !strings.Contains(err.Error(), "payload block 3 out of bounds") {
				t.Fatalf("runtimeCodeBytes(%v, badHdr) err = %v, want payload block 3 out of bounds", kind, err)
			}
			if _, err := detectOTPAlgo(full, kind, badHdr); err == nil || !strings.Contains(err.Error(), "payload block 3 out of bounds") {
				t.Fatalf("detectOTPAlgo(%v, badHdr) err = %v, want payload block 3 out of bounds", kind, err)
			}
			info := ImageInfo{Container: kind, Header: badHdr}
			(oemProfile{}).PopulateInfo(full, &info)
			if info.OTPAlgo != OTPAlgoNone || info.ChipFamily != chip.FamilyRTL837x || info.SerialBaud != 57600 {
				t.Fatalf("oemProfile.PopulateInfo(%v, badHdr) did not degrade gracefully: %+v", kind, info)
			}
			if len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "payload block 3 out of bounds") {
				t.Fatalf("oemProfile.PopulateInfo(%v, badHdr) Warnings = %v, want payload block 3 warning", kind, info.Warnings)
			}
		}
	})

	t.Run("v1_keys_in_bootloader_or_trailing_region_still_detected", func(t *testing.T) {
		bootV1 := makeFramedFull(v1Key1, nil, modifiedAES)
		bootInfo, err := Inspect(bootV1, "boot-v1.bin")
		if err != nil {
			t.Fatalf("Inspect(bootV1): %v", err)
		}
		if bootInfo.OTPAlgo != OTPAlgoV1_1 {
			t.Fatalf("bootV1 OTPAlgo = %v, want %v", bootInfo.OTPAlgo, OTPAlgoV1_1)
		}

		trailingV1 := makeFramedFull(nil, nil, modifiedAES)
		copy(trailingV1[ConfigMACOffset+0x100:], v1Key2)
		trailingInfo, err := Inspect(trailingV1, "trailing-v1.bin")
		if err != nil {
			t.Fatalf("Inspect(trailingV1): %v", err)
		}
		if trailingInfo.OTPAlgo != OTPAlgoV1_2 {
			t.Fatalf("trailingV1 OTPAlgo = %v, want %v", trailingInfo.OTPAlgo, OTPAlgoV1_2)
		}
	})

	// End-to-end Inspect + ProvisionFlash on an OEM v2-algo2 update image must select OTPAlgoV2_2
	// and populate the 64-byte ASCII-hex Security Register payload with the v2-algo2 key.
	upd := makeSyntheticUpdate(t, syntheticUpdateOpts{
		b3BodyLen: 0x200,
		mutate: func(raw []byte) {
			copy(raw[UpdatePayloadBlock1Offset+0x40:], modifiedAES)
			copy(raw[UpdatePayloadBlock1Offset+0x80:], v2Key2MOVX)
		},
	})

	info, err := Inspect(upd, "synthetic-v2-2.bin")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.OTPAlgo != OTPAlgoV2_2 {
		t.Fatalf("Inspect OTPAlgo = %v, want %v", info.OTPAlgo, OTPAlgoV2_2)
	}
	flashImg, err := ProvisionFlash(upd, info)
	if err != nil {
		t.Fatalf("ProvisionFlash: %v", err)
	}
	if flashImg.UID != defaultUIDV2 {
		t.Fatalf("ProvisionFlash UID = %x, want %x", flashImg.UID, defaultUIDV2)
	}
	wantRawOTP, err := GenerateOTP(OTPAlgoV2_2, defaultUIDV2)
	if err != nil {
		t.Fatalf("GenerateOTP(OTPAlgoV2_2): %v", err)
	}
	var wantHex [64]byte
	hex.Encode(wantHex[:], wantRawOTP)
	if !bytes.Equal(flashImg.SecReg[0][:64], wantHex[:]) {
		t.Fatalf("ProvisionFlash SecReg[0][:64] = %s, want %s", flashImg.SecReg[0][:64], wantHex[:])
	}
	if !flashImg.SecRegZeroAlias {
		t.Fatal("ProvisionFlash SecRegZeroAlias = false, want true")
	}
	if allFF := bytes.Repeat([]byte{0xFF}, 256); !bytes.Equal(flashImg.SecReg[1][:], allFF) || !bytes.Equal(flashImg.SecReg[2][:], allFF) {
		t.Fatal("ProvisionFlash modified SecReg[1] or SecReg[2]")
	}
}

func TestInspectAllFirmwares(t *testing.T) {
	const dumpsRoot = "../../firmwares"
	tests := []struct {
		relPath       string
		wantSize      int
		wantActive    int
		wantContainer ContainerKind
		wantProfile   ProfileID
		wantKind      ImageKind
		wantChecksum  bool
		wantOTPAlgo   OTPAlgo
		wantChipID    uint32
		wantBaud      int
		wantPassword  string
		wantIP        string
		wantBoard     board.Profile
	}{
		{
			relPath:       "SWTG118AS-v1.0-unmanaged.bin",
			wantSize:      0x80000,
			wantActive:    0x80000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileUnmanaged,
			wantKind:      ImageKindFullUnmanaged,
			wantOTPAlgo:   OTPAlgoNone,
			wantChipID:    0x83730000,
			wantBaud:      9600,
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI8GT1SFP,
		},
		{
			relPath:       "SWTG118AS-v2.0.bin",
			wantSize:      0x200000,
			wantActive:    0x200000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindFullManaged,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83730000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "10.10.1.34",
			wantBoard:     board.HRUI8GT1SFP,
		},
		{
			relPath:       "SWTG115AS-v2.0.bin",
			wantSize:      0x400000,
			wantActive:    0x200000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindFullManaged,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI5GT,
		},
		{
			relPath:       "SWTG018AS-A-v2.0.1.bin",
			wantSize:      0x200000,
			wantActive:    0x200000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindFullManaged,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV2_1,
			wantChipID:    0x83730000,
			wantBaud:      57600,
			wantPassword:  "Lx+2035&asp",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI8GT1SFP,
		},
		{
			relPath:       "HRRF_V200.2.5_ZX310S-4T2XH_0422.bin",
			wantSize:      0x0EF5E8,
			wantActive:    0x0EF5E8,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV2_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Lx+2035&asp",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2XGT,
		},
		{
			relPath:       "S25G2109F-240710EN-U.bin",
			wantSize:      0x0CEEC0,
			wantActive:    0x0CEEC0,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_2,
			wantChipID:    0x83730000,
			wantBaud:      57600,
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI8GT1SFP,
		},
		{
			relPath:       "SWTG024AS-v2-RTL8372N.bin",
			wantSize:      0x80000,
			wantActive:    0x80000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileUnmanaged,
			wantKind:      ImageKindFullUnmanaged,
			wantOTPAlgo:   OTPAlgoNone,
			wantChipID:    0x83720000,
			wantBaud:      9600,
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "Hasivo-PoE-e59d1282.bin",
			wantSize:      0x0E18B4,
			wantActive:    0x0E18B4,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83730000,
			wantBaud:      57600,
			wantPassword:  "Hs2021cfgmg",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "SWTG124AS-v1.9.bin",
			wantSize:      0x200000,
			wantActive:    0x200000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindFullManaged,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "HRRF_V1.9.1_ZX-SWTGW218AS_0425.bin",
			wantSize:      0x0E18B4,
			wantActive:    0x0E18B4,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83730000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI8GT1SFP,
		},
		{
			relPath:       "C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin",
			wantSize:      0x0E18B4,
			wantActive:    0x0E18B4,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "RF_V1.9_HR-SWTGW124AS_0104.bin",
			wantSize:      0x0E18B4,
			wantActive:    0x0E18B4,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV1_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Switch321",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "HRRF_V200.1.31_ZX310S-4T2XT_0202_en.bin",
			wantSize:      0x0E332C,
			wantActive:    0x0E332C,
			wantContainer: ContainerUpdate,
			wantProfile:   ProfileRealtekOEM,
			wantKind:      ImageKindUpdate,
			wantChecksum:  true,
			wantOTPAlgo:   OTPAlgoV2_1,
			wantChipID:    0x83720000,
			wantBaud:      57600,
			wantPassword:  "Lx+2035&asp",
			wantIP:        "192.168.2.1",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "rtlplayground_v0_1_alpha_4c_2s.bin",
			wantSize:      0x80000,
			wantActive:    0x80000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRTLPlayground,
			wantKind:      ImageKindFullRTLPlayground,
			wantOTPAlgo:   OTPAlgoNone,
			wantChipID:    0x83720000,
			wantBaud:      115200,
			wantIP:        "192.168.10.247",
			wantBoard:     board.HRUI4GT2SFP,
		},
		{
			relPath:       "rtlplayground_v0_1_alpha_5_8c_1s.bin",
			wantSize:      0x80000,
			wantActive:    0x80000,
			wantContainer: ContainerFull,
			wantProfile:   ProfileRTLPlayground,
			wantKind:      ImageKindFullRTLPlayground,
			wantOTPAlgo:   OTPAlgoNone,
			wantChipID:    0x83730000,
			wantBaud:      115200,
			wantIP:        "192.168.10.247",
			wantBoard:     board.HRUI8GT1SFP,
		},
	}

	for _, tc := range tests {
		t.Run(tc.relPath, func(t *testing.T) {
			fullPath := filepath.Join(dumpsRoot, tc.relPath)
			testfw.Require(t, fullPath)
			_, info, err := LoadReadOnly(fullPath)
			if err != nil {
				t.Fatalf("LoadReadOnly(%q) error: %v", fullPath, err)
			}
			if info.Size != tc.wantSize {
				t.Errorf("Size = 0x%x, want 0x%x", info.Size, tc.wantSize)
			}
			if info.ActiveFlashSize != tc.wantActive {
				t.Errorf("ActiveFlashSize = 0x%x, want 0x%x", info.ActiveFlashSize, tc.wantActive)
			}
			if info.Container != tc.wantContainer {
				t.Errorf("Container = %v, want %v", info.Container, tc.wantContainer)
			}
			if info.Profile != tc.wantProfile {
				t.Errorf("Profile = %v, want %v", info.Profile, tc.wantProfile)
			}
			if info.ChipFamily != chip.FamilyRTL837x {
				t.Errorf("ChipFamily = %q, want %q", info.ChipFamily, chip.FamilyRTL837x)
			}
			if info.Kind != tc.wantKind {
				t.Errorf("Kind = %v, want %v", info.Kind, tc.wantKind)
			}
			if info.ChecksumValid != tc.wantChecksum {
				t.Errorf("ChecksumValid = %v, want %v (header=%+v, compPayload=0x%08x)", info.ChecksumValid, tc.wantChecksum, info.Header, info.ComputedPayloadSum)
			}
			if info.OTPAlgo != tc.wantOTPAlgo {
				t.Errorf("OTPAlgo = %v, want %v", info.OTPAlgo, tc.wantOTPAlgo)
			}
			if info.ExpectedChipID != tc.wantChipID {
				t.Errorf("ExpectedChipID = 0x%08X, want 0x%08X", info.ExpectedChipID, tc.wantChipID)
			}
			if info.SerialBaud != tc.wantBaud {
				t.Errorf("SerialBaud = %d, want %d", info.SerialBaud, tc.wantBaud)
			}
			if info.SerialPassword != tc.wantPassword {
				t.Errorf("SerialPassword = %q, want %q", info.SerialPassword, tc.wantPassword)
			}
			if gotIP := info.IP.String(); gotIP != tc.wantIP {
				t.Errorf("IP = %q, want %q", gotIP, tc.wantIP)
			}
			gotBoard, ok := ResolveBoard(info)
			if !ok {
				gotBoard, ok = board.DefaultForChip(info.ChipFamily, info.ExpectedChipID)
			}
			if !ok || gotBoard.Name != tc.wantBoard.Name || !slices.Equal(gotBoard.FrontToChip, tc.wantBoard.FrontToChip) {
				t.Errorf("board = (%+v, %v), want %+v", gotBoard, ok, tc.wantBoard)
			}
		})
	}
}

func TestPatchMAC(t *testing.T) {
	path := filepath.Join("..", "..", "firmwares", "SWTG118AS-v2.0.bin")
	testfw.Require(t, path)
	raw, info, err := LoadReadOnly(path)
	if err != nil {
		t.Fatalf("LoadReadOnly: %v", err)
	}
	img := bytes.Clone(raw)

	wantMAC, _ := net.ParseMAC("02:00:00:00:00:02")
	if err := patchMACAt(img, ConfigMACOffset, wantMAC); err != nil {
		t.Fatalf("patchMACAt: %v", err)
	}

	got, err := Inspect(img, info.Path)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !bytes.Equal(got.MAC, wantMAC) {
		t.Errorf("MAC = %s, want %s", got.MAC, wantMAC)
	}
	if !got.ChecksumValid {
		t.Error("patching MAC invalidated runtime checksum")
	}

	// Reject multicast and zero MACs.
	for _, bad := range []string{"01:00:5e:00:00:01", "ff:ff:ff:ff:ff:ff", "00:00:00:00:00:00"} {
		m, _ := net.ParseMAC(bad)
		if err := patchMACAt(img, ConfigMACOffset, m); err == nil {
			t.Errorf("patchMACAt(%s) succeeded, want error", bad)
		}
	}
}

func TestExpandUpdateToFullBounds(t *testing.T) {
	maxB3Len := ConfigMACOffset - FullPayloadBlock3Offset

	t.Run("largest fitting block 3", func(t *testing.T) {
		raw := makeSyntheticUpdate(t, syntheticUpdateOpts{
			totalSize: UpdatePayloadBlock3Offset + maxB3Len,
			skipSeal:  true,
		})
		raw[len(raw)-1] = 0x5A
		update, _, err := UpdateChecksum(raw)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}

		full, fullInfo, err := ExpandUpdateToFull(update)
		if err != nil {
			t.Fatalf("ExpandUpdateToFull rejected the largest fitting block 3: %v", err)
		}
		if len(full) != 0x200000 {
			t.Fatalf("expanded image length = 0x%x, want 0x200000", len(full))
		}
		if fullInfo.Kind != ImageKindFullManaged {
			t.Fatalf("expanded Kind = %v, want %v", fullInfo.Kind, ImageKindFullManaged)
		}
		if !fullInfo.ChecksumValid {
			t.Fatal("expanded image checksum is invalid")
		}
		if full[ConfigMACOffset-1] != 0x5A {
			t.Fatalf("byte before ConfigMACOffset = 0x%02x, want sentinel 0x5a", full[ConfigMACOffset-1])
		}
		wantMAC := []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}
		if !bytes.Equal(full[ConfigMACOffset:ConfigMACOffset+6], wantMAC) {
			t.Fatalf("MAC region = %x, want %x", full[ConfigMACOffset:ConfigMACOffset+6], wantMAC)
		}
		wantPSE := []byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x64}
		if !bytes.Equal(full[configHSPSEOffset:configHSPSEOffset+len(wantPSE)], wantPSE) {
			t.Fatalf("Hasivo PSE config = %x, want %x", full[configHSPSEOffset:configHSPSEOffset+len(wantPSE)], wantPSE)
		}
	})

	tests := []struct {
		name            string
		build           func() []byte
		wantErrContains string
	}{
		{
			name: "too short for block 3 header",
			build: func() []byte {
				return makeSyntheticUpdate(t, syntheticUpdateOpts{
					totalSize: UpdatePayloadBlock3Offset + HeaderLength - 1,
					skipSeal:  true,
				})
			},
			wantErrContains: "payload block 3 out of bounds",
		},
		{
			name: "missing block 3 runtime header",
			build: func() []byte {
				u := makeSyntheticUpdate(t, syntheticUpdateOpts{
					totalSize: UpdatePayloadBlock3Offset + HeaderLength + 16,
					skipSeal:  true,
				})
				clear(u[UpdatePayloadBlock3Offset : UpdatePayloadBlock3Offset+HeaderLength])
				return u
			},
			wantErrContains: "invalid payload block 3 header",
		},
		{
			name: "mismatched block 3 header length",
			build: func() []byte {
				u := makeSyntheticUpdate(t, syntheticUpdateOpts{
					totalSize: UpdatePayloadBlock3Offset + HeaderLength + 16,
					skipSeal:  true,
				})
				badHdr := RuntimeHeader{
					Magic:    HeaderMagic,
					Length:   uint32(len(u) - HeaderLength + 4),
					Reserved: HeaderReserved,
				}.Encode()
				copy(u[UpdatePayloadBlock3Offset:UpdatePayloadBlock3Offset+HeaderLength], badHdr[:])
				return u
			},
			wantErrContains: "does not match outer header length",
		},
		{
			name: "one byte into config region",
			build: func() []byte {
				return makeSyntheticUpdate(t, syntheticUpdateOpts{
					totalSize: UpdatePayloadBlock3Offset + maxB3Len + 1,
					skipSeal:  true,
				})
			},
			wantErrContains: "before the config region",
		},
		{
			name: "past 2 MB",
			build: func() []byte {
				return makeSyntheticUpdate(t, syntheticUpdateOpts{
					totalSize: 0x200000 + 1,
					skipSeal:  true,
				})
			},
			wantErrContains: "before the config region",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			update := tc.build()
			full, _, err := ExpandUpdateToFull(update)
			if err == nil {
				t.Fatalf("ExpandUpdateToFull accepted invalid update of 0x%x bytes", len(update))
			}
			if full != nil {
				t.Error("ExpandUpdateToFull returned a non-nil image with an error")
			}
			if !strings.Contains(err.Error(), tc.wantErrContains) {
				t.Fatalf("error %q does not contain %q", err, tc.wantErrContains)
			}
		})
	}
}

func TestInspectRTLPlaygroundMachineAndConfig(t *testing.T) {
	writeMachine := func(img []byte, off int, boardName string, is8373 byte, logToPhys [9]byte) {
		clear(img[off : off+rtlPlaygroundMachineSize])
		copy(img[off:off+30], boardName)
		img[off+30] = is8373
		copy(img[off+31:off+40], logToPhys[:])
		// sds_settings[0]: SDS_SFP (pin_detect=36, los=0xFF, tx_disable=0xFF, i2c=0, pad=0)
		img[off+40] = 1
		img[off+41] = 36
		img[off+42] = 0xFF
		img[off+43] = 0xFF
		// sds_settings[1]: SDS_SFP (pin_detect=38, los=0xFF, tx_disable=0xFF, i2c=0, pad=0)
		img[off+46] = 1
		img[off+47] = 38
		img[off+48] = 0xFF
		img[off+49] = 0xFF
		img[off+52] = 48   // reset_pin = GPIO48
		img[off+53] = 0x1B // high_leds (reserved bits 7:6 == 0)
		// port_led_set[9] all 0..3, led_mux_custom=0, led_mux[28] all 0
	}
	makeImage := func(boardName string, is8373 byte, logToPhys [9]byte, cfg, defaultCfg string) []byte {
		img := bytes.Repeat([]byte{0xFF}, 0x80000)
		img[0], img[1] = 0x00, 0x40
		copy(img[0x100:], []byte("A minimal prompt to explore the RTL8372"))
		writeMachine(img, 0x2000, boardName, is8373, logToPhys)
		if cfg != "" {
			copy(img[rtlPlaygroundConfigOffset:], cfg+"\x00")
		}
		if defaultCfg != "" {
			copy(img[rtlPlaygroundDefaultConfigOffset:], defaultCfg+"\x00")
		}
		return img
	}

	t.Run("rtl8372_with_user_config", func(t *testing.T) {
		img := makeImage("Horaco ZX-SWTG124AS", 0, [9]byte{0xFF, 0xFF, 0xFF, 6, 1, 2, 3, 4, 5}, "ip 10.20.30.40\ngw 10.20.30.1\n", "")
		info, err := Inspect(img, "synthetic-8372.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.Kind != ImageKindFullRTLPlayground || info.SerialBaud != 115200 || info.ExpectedChipID != 0x83720000 {
			t.Fatalf("unexpected info: kind=%v baud=%d chip=0x%08X", info.Kind, info.SerialBaud, info.ExpectedChipID)
		}
		if info.BoardName != "Horaco ZX-SWTG124AS" {
			t.Errorf("BoardName = %q, want %q", info.BoardName, "Horaco ZX-SWTG124AS")
		}
		if want := []uint8{4, 5, 6, 7, 8, 3}; !slices.Equal(info.BoardPortMap, want) {
			t.Errorf("BoardPortMap = %v, want %v", info.BoardPortMap, want)
		}
		if got := info.IP.String(); got != "10.20.30.40" {
			t.Errorf("IP = %q, want 10.20.30.40", got)
		}
	})

	t.Run("rtl8373_fallback_to_default_config", func(t *testing.T) {
		img := makeImage("Ampcom WAM902", 1, [9]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, "", "ip 192.168.50.2\n")
		info, err := Inspect(img, "synthetic-8373.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.ExpectedChipID != 0x83730000 || info.IP.String() != "192.168.50.2" {
			t.Fatalf("chip=0x%08X ip=%s, want 0x83730000 / 192.168.50.2", info.ExpectedChipID, info.IP)
		}
		if want := []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}; !slices.Equal(info.BoardPortMap, want) {
			t.Errorf("BoardPortMap = %v, want %v", info.BoardPortMap, want)
		}
	})

	t.Run("no_config_uses_compiled_default_ip", func(t *testing.T) {
		img := makeImage("Generic 8373", 1, [9]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, "", "")
		info, err := Inspect(img, "synthetic-default.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if got := info.IP.String(); got != "192.168.2.2" {
			t.Errorf("IP = %q, want 192.168.2.2", got)
		}
	})

	t.Run("decoy_prefix_does_not_shadow_real_machine_struct", func(t *testing.T) {
		img := makeImage("Real Board 8372", 0, [9]byte{0xFF, 0xFF, 0xFF, 6, 1, 2, 3, 4, 5}, "", "")
		// Place a partial 41-byte decoy earlier in Bank 0 whose trailing fields (high_leds/port_led_set) are invalid.
		decoy := 0x0500
		clear(img[decoy : decoy+41])
		copy(img[decoy:decoy+30], "Decoy String")
		img[decoy+30] = 1
		copy(img[decoy+31:decoy+40], []byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
		img[decoy+40] = 1
		info, err := Inspect(img, "decoy.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.BoardName != "Real Board 8372" || info.ExpectedChipID != 0x83720000 {
			t.Fatalf("decoy shadowed real struct: board=%q chip=0x%08X", info.BoardName, info.ExpectedChipID)
		}
	})

	t.Run("ambiguous_machine_structs_fall_back", func(t *testing.T) {
		img := makeImage("First Board", 0, [9]byte{0xFF, 0xFF, 0xFF, 6, 1, 2, 3, 4, 5}, "", "")
		writeMachine(img, 0x3000, "Second Board", 1, [9]byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
		info, err := Inspect(img, "ambiguous.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.BoardName != "" || len(info.BoardPortMap) != 0 {
			t.Fatalf("ambiguous structs should fall back cleanly, got board=%q map=%v", info.BoardName, info.BoardPortMap)
		}
	})

	t.Run("mac_from_machine_offset_and_laa_unicast", func(t *testing.T) {
		// 512KB image with validated mac_flash_offset pointing inside the image (0x7FC00) and an LAA unicast MAC.
		img := makeImage("Hobby Board", 0, [9]byte{0xFF, 0xFF, 0xFF, 6, 1, 2, 3, 4, 5}, "", "")
		const customMACOff = 0x7FC00
		binary.LittleEndian.PutUint32(img[0x2000+156:], customMACOff)
		wantMAC := net.HardwareAddr{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}
		copy(img[customMACOff:customMACOff+6], wantMAC)

		info, err := Inspect(img, "custom-mac-offset.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.MACOffset != customMACOff || !bytes.Equal(info.MAC, wantMAC) {
			t.Fatalf("MACOffset=0x%X MAC=%v, want 0x%X / %v", info.MACOffset, info.MAC, customMACOff, wantMAC)
		}
		overrideMAC := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x42}
		origSnap := bytes.Clone(img)
		patched, patchedInfo, err := OverrideMAC(img, info, overrideMAC)
		if err != nil {
			t.Fatalf("OverrideMAC(with-mac): %v", err)
		}
		if !bytes.Equal(img, origSnap) {
			t.Fatal("OverrideMAC mutated input slice")
		}
		if !bytes.Equal(patched[customMACOff:customMACOff+6], overrideMAC) || !bytes.Equal(patchedInfo.MAC, overrideMAC) {
			t.Fatalf("OverrideMAC patched MAC = %x (info.MAC=%v), want %v", patched[customMACOff:customMACOff+6], patchedInfo.MAC, overrideMAC)
		}

		// mac_flash_offset == 0 must NOT silently fall back to vendor ConfigMACOffset, even on a 2MB dump.
		dump2M := bytes.Repeat([]byte{0xFF}, 0x200000)
		copy(dump2M, img)
		binary.LittleEndian.PutUint32(dump2M[0x2000+156:], 0)
		copy(dump2M[ConfigMACOffset:ConfigMACOffset+6], []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55})
		infoZero, err := Inspect(dump2M, "dump-2m-zero-offset.bin")
		if err != nil {
			t.Fatalf("Inspect(2M zero offset): %v", err)
		}
		if infoZero.MACOffset != 0 || infoZero.MAC != nil {
			t.Fatalf("mac_flash_offset=0 should leave MAC unset, got offset=0x%X MAC=%v", infoZero.MACOffset, infoZero.MAC)
		}
		if _, _, err := OverrideMAC(dump2M, infoZero, overrideMAC); err == nil {
			t.Fatal("OverrideMAC succeeded on RTLPlayground image with mac_flash_offset=0, want error")
		}

		// Explicit mac_flash_offset == ConfigMACOffset on a 2MB dump extracts the MAC.
		binary.LittleEndian.PutUint32(dump2M[0x2000+156:], ConfigMACOffset)
		wantDumpMAC := net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
		info2M, err := Inspect(dump2M, "dump-2m.bin")
		if err != nil {
			t.Fatalf("Inspect(2M): %v", err)
		}
		if info2M.MACOffset != ConfigMACOffset || !bytes.Equal(info2M.MAC, wantDumpMAC) {
			t.Fatalf("2M MACOffset=0x%X MAC=%v, want 0x%X / %v", info2M.MACOffset, info2M.MAC, ConfigMACOffset, wantDumpMAC)
		}

		// Invalid trailing struct fields (flash_sio > 1) reject the machine struct rather than trusting unvalidated bytes.
		badStruct := bytes.Clone(dump2M)
		badStruct[0x2000+160] = 0xFF
		infoBad, err := Inspect(badStruct, "bad-trailing.bin")
		if err != nil {
			t.Fatalf("Inspect(bad trailing): %v", err)
		}
		if infoBad.BoardName != "" || infoBad.MACOffset != 0 || infoBad.MAC != nil {
			t.Fatalf("invalid trailing struct fields should be rejected, got board=%q offset=0x%X MAC=%v",
				infoBad.BoardName, infoBad.MACOffset, infoBad.MAC)
		}

		// Multicast / blank / all-zero MACs are rejected.
		for _, bad := range [][]byte{
			{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
			{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01},
			{0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		} {
			copy(dump2M[ConfigMACOffset:ConfigMACOffset+6], bad)
			got, err := Inspect(dump2M, "bad-mac.bin")
			if err != nil {
				t.Fatalf("Inspect(bad MAC): %v", err)
			}
			if got.MAC != nil {
				t.Fatalf("bad MAC %x was accepted as %v", bad, got.MAC)
			}
		}
	})
}
