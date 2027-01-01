package firmware

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/binary"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
)

func makeSyntheticTPLinkUpdate(t *testing.T, magic, reserved uint32, b3Extra []byte) []byte {
	t.Helper()
	return makeSyntheticUpdate(t, syntheticUpdateOpts{
		magic:    magic,
		reserved: reserved,
		b1Fill:   new(byte(0x11)),
		b2Fill:   new(byte(0x22)),
		b3Fill:   new(byte(0x33)),
		mutate: func(raw []byte) {
			copy(raw[UpdatePayloadBlock3Offset+HeaderLength:], b3Extra)
		},
	})
}

func makeSyntheticTPLinkFullWithKey(t *testing.T, magic, reserved uint32, pub *rsa.PublicKey) []byte {
	t.Helper()
	upd := makeSyntheticTPLinkUpdate(t, magic, reserved, nil)
	full, _, err := assembleFullFlash(upd)
	if err != nil {
		t.Fatalf("assembleFullFlash: %v", err)
	}
	encBlob, err := encodePublicKeyBlob([8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0xA4, 0x00, 0x00}, pub)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob: %v", err)
	}
	// Embed PUBLICKEYBLOB inside PayloadBlock3 region and re-seal RuntimeHeader checksums.
	const blobOff = FullPayloadBlock3Offset + HeaderLength + 0x40
	copy(full[blobOff:blobOff+publicKeyBlobBase64Len], encBlob[:])
	sealed, _, err := UpdateChecksum(full)
	if err != nil {
		t.Fatalf("UpdateChecksum: %v", err)
	}
	return sealed
}

func TestTPLinkHeaderValidation(t *testing.T) {
	p := tplinkProfile{}

	for _, tc := range []struct {
		name     string
		magic    uint32
		reserved uint32
		matched  bool
		wantErr  string
	}{
		{"valid_105e_v4", 0x12341054, 0x332255FF, true, ""},
		{"valid_108e_v5", 0x12341085, 0x332255FF, true, ""},
		{"valid_108pe_v5", 0x50451085, 0x332256FF, true, ""},
		{"bad_reserved_nonpoe", 0x12341085, 0x332256FF, true, "invalid header reserved"},
		{"bad_reserved_poe", 0x50451085, 0x332255FF, true, "invalid header reserved"},
		{"oem_magic_not_claimed", 0x12345678, 0x332255FF, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matched, err := p.ValidateHeader(RuntimeHeader{Magic: tc.magic, Reserved: tc.reserved})
			if matched != tc.matched {
				t.Fatalf("matched = %v, want %v (err=%v)", matched, tc.matched, err)
			}
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	// Verify 0x12341085 and OEM magic bad reserved, plus unrelated magic diagnostics via resolveContainer.
	bad := makeSyntheticTPLinkUpdate(t, 0x12341085, 0x332255FF, nil)
	binary.BigEndian.PutUint32(bad[16:20], 0x11111111)
	if _, _, err := resolveContainer(bad); err == nil || !strings.Contains(err.Error(), "invalid header reserved") {
		t.Fatalf("resolveContainer(0x12341085 bad reserved) = %v, want invalid header reserved", err)
	}
	badOEM := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
	encOEM := RuntimeHeader{Magic: HeaderMagic, Length: 32, Reserved: 0x11111111}.Encode()
	copy(badOEM[:HeaderLength], encOEM[:])
	if _, _, err := resolveContainer(badOEM); err == nil || !strings.Contains(err.Error(), "invalid header reserved") {
		t.Fatalf("resolveContainer(HeaderMagic bad reserved) = %v, want invalid header reserved", err)
	}
	unrel := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
	binary.BigEndian.PutUint32(unrel[:4], 0xCAFEBABE)
	if _, _, err := resolveContainer(unrel); err == nil || !strings.Contains(err.Error(), "unrecognized image magic 0xfeca") {
		t.Fatalf("resolveContainer(0xCAFEBABE) = %v, want unrecognized image magic 0xfeca", err)
	}
	badLen := bytes.Repeat([]byte{0xFF}, HeaderLength+32)
	encLen := RuntimeHeader{Magic: 0x50451085, Length: 64, Reserved: 0x332256FF}.Encode()
	copy(badLen[:HeaderLength], encLen[:])
	if _, _, err := resolveContainer(badLen); err == nil || !strings.Contains(err.Error(), "update header length") {
		t.Fatalf("resolveContainer(mismatched length) = %v, want update header length error", err)
	}
}

func TestTPLinkInspectExpandUpdateAndOverrideMAC(t *testing.T) {
	t.Run("105x_5port_update_and_expand", func(t *testing.T) {
		upd := makeSyntheticTPLinkUpdate(t, 0x12341054, 0x332255FF, nil)
		info, err := Inspect(upd, "sg105e.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.Profile != ProfileTPLinkEasySmart || info.ChipFamily != chip.FamilyRTL8367 || info.Kind != ImageKindUpdate {
			t.Fatalf("unexpected info identity: %+v", info)
		}
		if !info.ChecksumValid || info.ExpectedChipID != 0x6367 || info.SerialBaud != 38400 || info.IP.String() != "192.168.0.1" {
			t.Fatalf("unexpected 105E metadata: %+v", info)
		}
		if spec, ok := ResolveBoard(info); !ok || spec.Name != "5GT" || !slices.Equal(spec.FrontToChip, []uint8{0, 1, 2, 3, 4}) {
			t.Fatalf("ResolveBoard(105E) = (%+v, %v)", spec, ok)
		}

		// UpdateChecksum must preserve 0x12341054 magic and 0x332255FF reserved.
		reSealed, h, err := UpdateChecksum(upd)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}
		if h.Magic != 0x12341054 || h.Reserved != 0x332255FF || !bytes.Equal(reSealed, upd) {
			t.Fatalf("UpdateChecksum altered TP-Link header: %+v", h)
		}

		full, fullInfo, err := ExpandUpdateToFull(upd)
		if err != nil {
			t.Fatalf("ExpandUpdateToFull: %v", err)
		}
		if fullInfo.Kind != ImageKindFullManaged || fullInfo.Profile != ProfileTPLinkEasySmart || !fullInfo.ChecksumValid {
			t.Fatalf("expanded info = %+v", fullInfo)
		}
		if model := string(bytes.TrimRight(full[0x1FD000:0x1FD040], "\x00")); model != "TL-SG105E" {
			t.Fatalf("seeded model = %q, want TL-SG105E", model)
		}
		if hwVer := string(bytes.TrimRight(full[0x1FD040:0x1FD080], "\x00")); hwVer != "TL-SG105E 4.0" {
			t.Fatalf("seeded hwVer = %q, want TL-SG105E 4.0", hwVer)
		}
		if fwVer := string(bytes.TrimRight(full[0x1FD080:0x1FD0C0], "\x00")); fwVer != "1.0.0" {
			t.Fatalf("seeded fwVer = %q, want 1.0.0", fwVer)
		}
		if !bytes.Equal(fullInfo.MAC, []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}) {
			t.Fatalf("seeded MAC = %x", fullInfo.MAC)
		}
	})

	t.Run("108pe_8port_poe_override_mac_and_ip", func(t *testing.T) {
		upd := makeSyntheticTPLinkUpdate(t, 0x50451085, 0x332256FF, nil)
		info, err := Inspect(upd, "sg108pe.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if info.ExpectedChipID != 0x6368 || info.Header.Magic != 0x50451085 || !info.ChecksumValid {
			t.Fatalf("unexpected 108PE info: %+v", info)
		}
		if spec, ok := ResolveBoard(info); !ok || spec.Name != "8GT" || !slices.Equal(spec.FrontToChip, []uint8{0, 1, 2, 3, 4, 5, 6, 7}) {
			t.Fatalf("ResolveBoard(108PE) = (%+v, %v)", spec, ok)
		}

		newMAC := net.HardwareAddr{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}
		full, fullInfo, err := OverrideMAC(upd, info, newMAC)
		if err != nil {
			t.Fatalf("OverrideMAC: %v", err)
		}
		if fullInfo.Path != "sg108pe.bin" || !bytes.Equal(fullInfo.MAC, newMAC) || !fullInfo.ChecksumValid {
			t.Fatalf("OverrideMAC info = %+v", fullInfo)
		}
		if model := string(bytes.TrimRight(full[0x1FD000:0x1FD040], "\x00")); model != "TL-SG108PE" {
			t.Fatalf("seeded model = %q, want TL-SG108PE", model)
		}

		// Flash user config at 0x1FF000 overrides default IP when DHCP == 0 (both v4 and v5 magics).
		for _, tc := range []struct {
			name   string
			magic  uint32
			wantIP string
		}{
			{"v4", 0x23892389, "192.168.50.10"},
			{"v5", 0x23532353, "192.168.60.10"},
		} {
			binary.BigEndian.PutUint32(full[0x1FF000:0x1FF004], tc.magic)
			full[0x1FF004] = 0
			ip := net.ParseIP(tc.wantIP).To4()
			copy(full[0x1FF005:0x1FF009], ip)
			reInfo, err := Inspect(full, "sg108pe.bin")
			if err != nil {
				t.Fatalf("Inspect(%s static IP): %v", tc.name, err)
			}
			if reInfo.IP.String() != tc.wantIP {
				t.Fatalf("%s reInfo.IP = %s, want %s", tc.name, reInfo.IP, tc.wantIP)
			}

			// DHCP == 1 must keep the default 192.168.0.1 in Inspect even if a stale IP is present.
			full[0x1FF004] = 1
			dhcpInfo, err := Inspect(full, "sg108pe.bin")
			if err != nil {
				t.Fatalf("Inspect(%s DHCP=1): %v", tc.name, err)
			}
			if dhcpInfo.IP.String() != "192.168.0.1" {
				t.Fatalf("%s dhcpInfo.IP = %s, want 192.168.0.1", tc.name, dhcpInfo.IP)
			}
		}
	})
}

func TestTPLinkReadLiveIP(t *testing.T) {
	info := ImageInfo{Profile: ProfileTPLinkEasySmart}
	for _, tc := range []struct {
		name  string
		magic uint32
	}{
		{"v4", 0x23892389},
		{"v5", 0x23532353},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flash := make([]byte, 0x200000)
			binary.BigEndian.PutUint32(flash[0x1FF000:], tc.magic)
			flash[0x1FF004] = 0
			copy(flash[0x1FF005:0x1FF009], []byte{192, 168, 0, 55})

			ip, pending, ok := ReadLiveIP(info, make([]byte, 128), flash)
			if !ok || pending || ip != ([4]byte{192, 168, 0, 55}) {
				t.Fatalf("flash ReadLiveIP = (%v, %v, %v)", ip, pending, ok)
			}

			xdata := make([]byte, 128)
			binary.BigEndian.PutUint32(xdata[16:], tc.magic)
			xdata[20] = 1 // dhcp == 1 with 0.0.0.0 -> dhcpPending
			if _, pending, ok := ReadLiveIP(info, xdata, flash); ok || !pending {
				t.Fatalf("xdata dhcpPending = (%v, %v), want pending=true, ok=false", pending, ok)
			}

			copy(xdata[21:25], []byte{10, 0, 0, 88})
			if ip, pending, ok := ReadLiveIP(info, xdata, flash); !ok || pending || ip != ([4]byte{10, 0, 0, 88}) {
				t.Fatalf("xdata leased IP = (%v, %v, %v)", ip, pending, ok)
			}

			if tc.name == "v5" {
				// Trailing v5 credential/header sentinel "#S#S\x00\x0001234" must not yield a false-positive IP.
				trailing := make([]byte, 128)
				copy(trailing[16:], "#S#S\x00\x0001234")
				if ip, pending, ok := ReadLiveIP(info, trailing, nil); ok || pending {
					t.Fatalf("trailing #S#S sentinel yielded (%v, %v, %v), want (zero, false, false)", ip, pending, ok)
				}
			}
		})
	}
}

func TestSignCheckKeyAndSignature(t *testing.T) {
	priv := emulatorSignCheckKey()
	if priv.N.BitLen() != 1024 {
		t.Fatalf("modulus bit length = %d, want 1024", priv.N.BitLen())
	}
	modBE := priv.N.Bytes()
	if len(modBE) != 128 || modBE[0] < 0x80 {
		t.Fatalf("modulus invariant violated: len=%d msb=0x%02X", len(modBE), modBE[0])
	}

	// Verify Base64 PUBLICKEYBLOB round-trip and little-endian PKCS#1 v1.5 SHA-1 signature.
	hdr := [8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0xA4, 0x00, 0x00}
	enc, err := encodePublicKeyBlob(hdr, &priv.PublicKey)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob: %v", err)
	}
	rawBlob, decPub, ok := decodePublicKeyBlob(enc[:])
	if !ok || rawBlob[127+20] != modBE[0] || decPub.N.Cmp(priv.N) != 0 || decPub.E != priv.E {
		t.Fatalf("decodePublicKeyBlob mismatch: ok=%v", ok)
	}

	sigLE, err := signSignCheckUID(priv, defaultUIDV1)
	if err != nil {
		t.Fatalf("signSignCheckUID: %v", err)
	}
	if !verifySignCheckSignature(decPub, defaultUIDV1, sigLE[:]) {
		t.Fatal("verifySignCheckSignature failed on valid UID signature")
	}

	// Cross-check against standard big-endian rsa.VerifyPKCS1v15 on uid_buf = uid64>>32 || uid64>>26.
	sigBE := slices.Clone(sigLE[:])
	slices.Reverse(sigBE)
	uidBuf := signCheckUIDBuf(defaultUIDV1)
	digest := sha1.Sum(uidBuf[:])
	if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA1, digest[:], sigBE); err != nil {
		t.Fatalf("std rsa.VerifyPKCS1v15 failed: %v", err)
	}

	// Create a second throwaway deterministic key as the embedded donor public key.
	donorPriv := emulatorSignCheckKeyWithSeedForTest(t)
	full := makeSyntheticTPLinkFullWithKey(t, 0x12341085, 0x332255FF, &donorPriv.PublicKey)
	info, err := Inspect(full, "synthetic-tplink.bin")
	if err != nil {
		t.Fatalf("Inspect(synthetic-tplink): %v", err)
	}

	provisioned, err := ProvisionFlash(full, info)
	if err != nil {
		t.Fatalf("ProvisionFlash: %v", err)
	}
	reInfo, err := Inspect(provisioned.Data, "")
	if err != nil {
		t.Fatalf("Inspect(provisioned): %v", err)
	}
	if !reInfo.ChecksumValid || reInfo.Header.Magic != 0x12341085 {
		t.Fatalf("re-sealed checksum/magic invalid after SignCheck swap: %+v", reInfo)
	}
	blobs := findPublicKeyBlobs(provisioned.Data)
	if len(blobs) != 1 || blobs[0].pub.N.Cmp(priv.N) != 0 {
		t.Fatalf("embedded PUBLICKEYBLOB was not swapped to emulator key: count=%d", len(blobs))
	}
	if !verifySignCheckSignature(blobs[0].pub, provisioned.UID, provisioned.Data[0x1FC026:0x1FC0A6]) {
		t.Fatal("written signature at 0x1FC026..0x1FC0A5 does not verify against provisioned UID")
	}
	if len(provisioned.Patches) != 3 ||
		provisioned.Patches[0].Kind != FlashPatchSignCheckPublicKey ||
		provisioned.Patches[0].Offset != FullPayloadBlock3Offset+HeaderLength+0x40 ||
		provisioned.Patches[0].Length != publicKeyBlobBase64Len ||
		!strings.Contains(provisioned.Patches[0].Summary, "PUBLICKEYBLOB") ||
		provisioned.Patches[1].Kind != FlashPatchSignCheckSignature ||
		provisioned.Patches[1].Offset != tplinkSignOffset ||
		provisioned.Patches[1].Length != tplinkSignLength ||
		!strings.Contains(provisioned.Patches[1].Summary, "0x1FC026..0x1FC0A5") ||
		provisioned.Patches[2].Kind != FlashPatchRuntimeChecksum ||
		provisioned.Patches[2].Offset != FullPayloadBlock3Offset ||
		provisioned.Patches[2].Length != HeaderLength ||
		!strings.Contains(provisioned.Patches[2].Summary, "runtime header checksum") {
		t.Fatalf("unexpected provisioned.Patches = %+v", provisioned.Patches)
	}

	// Re-running ProvisionFlash when the image already carries a valid signature for defaultUIDV1 preserves it untouched.
	// Clear checksum validity first by copying data? No, exact byte-for-byte preservation even if already valid:
	donorValid := slices.Clone(full)
	donorSig, err := signSignCheckUID(donorPriv, defaultUIDV1)
	if err != nil {
		t.Fatalf("signSignCheckUID(donor): %v", err)
	}
	copy(donorValid[0x1FC026:0x1FC0A6], donorSig[:])
	preserved, err := ProvisionFlash(donorValid, info)
	if err != nil {
		t.Fatalf("ProvisionFlash(donor): %v", err)
	}
	if !bytes.Equal(preserved.Data, donorValid) {
		t.Fatal("ProvisionFlash modified an image whose donor SignCheck signature already verified for UID")
	}
	if len(preserved.Patches) != 0 {
		t.Fatalf("expected zero patches on already-valid donor image, got %v", preserved.Patches)
	}

	// With 2+ differently-keyed PUBLICKEYBLOBs, a signature valid against blobs[1] must also be recognized
	// as already valid by both Inspect and ProvisionFlash without overwriting the image.
	secondKey, err := deriveSignCheckKey("rtl51-test-second-blob-key-v1")
	if err != nil {
		t.Fatalf("deriveSignCheckKey(second): %v", err)
	}
	secondBlob, err := encodePublicKeyBlob([8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0x24, 0x00, 0x00}, &secondKey.PublicKey)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob(second): %v", err)
	}
	twoBlobRaw := slices.Clone(full)
	const secondBlobOff = FullPayloadBlock3Offset + HeaderLength + 0x180
	copy(twoBlobRaw[secondBlobOff:secondBlobOff+publicKeyBlobBase64Len], secondBlob[:])
	twoBlobSealed, _, err := UpdateChecksum(twoBlobRaw)
	if err != nil {
		t.Fatalf("UpdateChecksum(twoBlob): %v", err)
	}
	secondSig, err := signSignCheckUID(secondKey, defaultUIDV1)
	if err != nil {
		t.Fatalf("signSignCheckUID(second): %v", err)
	}
	copy(twoBlobSealed[0x1FC026:0x1FC0A6], secondSig[:])

	twoBlobInfo, err := Inspect(twoBlobSealed, "two-blob.bin")
	if err != nil {
		t.Fatalf("Inspect(twoBlob): %v", err)
	}
	if twoBlobInfo.SignCheck == nil || twoBlobInfo.SignCheck.PublicKeyBlobs != 2 || twoBlobInfo.SignCheck.Status != "valid" {
		t.Fatalf("Inspect(twoBlob) SignCheck = %+v, want 2 blobs with status=valid", twoBlobInfo.SignCheck)
	}
	twoBlobProv, err := ProvisionFlash(twoBlobSealed, twoBlobInfo)
	if err != nil {
		t.Fatalf("ProvisionFlash(twoBlob): %v", err)
	}
	if !bytes.Equal(twoBlobProv.Data, twoBlobSealed) || len(twoBlobProv.Patches) != 0 {
		t.Fatalf("ProvisionFlash overwrote image valid against blobs[1]: patches=%v", twoBlobProv.Patches)
	}

	// OTPAlgoV2_1 must still provision defaultUIDV2 + real OTP bytes and sign against defaultUIDV2.
	otpInfo := info
	otpInfo.OTPAlgo = OTPAlgoV2_1
	otpProv, err := ProvisionFlash(full, otpInfo)
	if err != nil {
		t.Fatalf("ProvisionFlash(OTPAlgoV2_1): %v", err)
	}
	if otpProv.UID != defaultUIDV2 {
		t.Fatalf("otpProv.UID = %x, want defaultUIDV2 (%x)", otpProv.UID, defaultUIDV2)
	}
	if bytes.Equal(otpProv.SecReg[0][:64], bytes.Repeat([]byte{0xFF}, 64)) {
		t.Fatal("otpProv.SecReg[0][:64] remained erased 0xFF despite OTPAlgoV2_1")
	}
	if !otpProv.SecRegZeroAlias {
		t.Fatal("otpProv.SecRegZeroAlias = false, want true")
	}
	otpBlobs := findPublicKeyBlobs(otpProv.Data)
	if len(otpBlobs) != 1 || !verifySignCheckSignature(otpBlobs[0].pub, defaultUIDV2, otpProv.Data[0x1FC026:0x1FC0A6]) {
		t.Fatal("OTPAlgoV2_1 SignCheck signature failed verification against defaultUIDV2")
	}
	if len(otpProv.Patches) != 4 || otpProv.Patches[0].Kind != FlashPatchOTPProvision {
		t.Fatalf("expected 4 patches (OTP + 3 SignCheck) for OTPAlgoV2_1 donor image, got %+v", otpProv.Patches)
	}
}

func TestFindPublicKeyBlobsHardening(t *testing.T) {
	priv := emulatorSignCheckKey()
	encKeyx, err := encodePublicKeyBlob([8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0xA4, 0x00, 0x00}, &priv.PublicKey)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob(KEYX): %v", err)
	}
	encSign, err := encodePublicKeyBlob([8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0x24, 0x00, 0x00}, &priv.PublicKey)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob(SIGN): %v", err)
	}

	var buf []byte
	buf = append(buf, bytes.Repeat([]byte("BgIA"), 1024)...)
	buf = append(buf, encKeyx[:]...)
	buf = append(buf, []byte("BgIAbad")...)
	buf = append(buf, encSign[:]...)

	blobs := findPublicKeyBlobs(buf)
	if len(blobs) != 2 {
		t.Fatalf("findPublicKeyBlobs found %d blobs, want 2", len(blobs))
	}
	if blobs[0].blobHeader[5] != 0xA4 || blobs[1].blobHeader[5] != 0x24 {
		t.Fatalf("unexpected blob headers: %x, %x", blobs[0].blobHeader, blobs[1].blobHeader)
	}
	if blobs[0].pub.N.Cmp(priv.N) != 0 || blobs[1].pub.N.Cmp(priv.N) != 0 {
		t.Fatal("decoded modulus mismatch")
	}
}

func emulatorSignCheckKeyWithSeedForTest(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	priv, err := deriveSignCheckKey("rtl51-test-donor-key-v1")
	if err != nil {
		t.Fatalf("deriveSignCheckKey: %v", err)
	}
	return priv
}

func TestInspectAndProvisionTPLinkFixtures(t *testing.T) {
	cases := []struct {
		relPath       string
		wantContainer ContainerKind
		wantChipID    uint32
		wantBoard     string
		wantMagic     uint32
	}{
		{
			relPath:       "SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
			wantContainer: ContainerUpdate,
			wantChipID:    0x6368,
			wantBoard:     "8GT",
			wantMagic:     0x50451085,
		},
		{
			relPath:       "TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
			wantContainer: ContainerUpdate,
			wantChipID:    0x6368,
			wantBoard:     "8GT",
			wantMagic:     0x12341084,
		},
		{
			relPath:       "TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
			wantContainer: ContainerUpdate,
			wantChipID:    0x6367,
			wantBoard:     "5GT",
			wantMagic:     0x12341055,
		},
		{
			relPath:       "TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
			wantContainer: ContainerUpdate,
			wantChipID:    0x6367,
			wantBoard:     "5GT",
			wantMagic:     0x12341054,
		},
	}

	for _, tc := range cases {
		t.Run(tc.relPath, func(t *testing.T) {
			p := filepath.Join("..", "..", "firmwares", tc.relPath)
			testfw.Require(t, p)

			raw, info, err := LoadReadOnly(p)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}
			if info.Container != tc.wantContainer || info.Profile != ProfileTPLinkEasySmart || info.ChipFamily != chip.FamilyRTL8367 {
				t.Fatalf("unexpected container/profile/family: %+v", info)
			}
			if !info.ChecksumValid || info.Header == nil || info.Header.Magic != tc.wantMagic {
				t.Fatalf("header/checksum mismatch: header=%+v valid=%v", info.Header, info.ChecksumValid)
			}
			if info.ExpectedChipID != tc.wantChipID || info.SerialBaud != 38400 {
				t.Fatalf("chipID/baud = (0x%04X, %d)", info.ExpectedChipID, info.SerialBaud)
			}
			if spec, ok := ResolveBoard(info); !ok || spec.Name != tc.wantBoard {
				t.Fatalf("ResolveBoard = (%+v, %v), want %s", spec, ok, tc.wantBoard)
			}

			full := raw
			fullInfo := info
			if info.Container == ContainerUpdate {
				full, fullInfo, err = ExpandUpdateToFull(raw)
				if err != nil {
					t.Fatalf("ExpandUpdateToFull: %v", err)
				}
			}
			prov, err := ProvisionFlash(full, fullInfo)
			if err != nil {
				t.Fatalf("ProvisionFlash: %v", err)
			}
			blobs := findPublicKeyBlobs(prov.Data)
			if len(blobs) == 0 {
				t.Fatal("no embedded PUBLICKEYBLOB found in provisioned flash")
			}
			if !verifySignCheckSignature(blobs[0].pub, prov.UID, prov.Data[0x1FC026:0x1FC0A6]) {
				t.Fatal("provisioned SignCheck signature failed verification")
			}
			reInfo, err := Inspect(prov.Data, "")
			if err != nil || !reInfo.ChecksumValid || reInfo.Header.Magic != tc.wantMagic {
				t.Fatalf("post-provision Inspect = (%+v, %v)", reInfo, err)
			}
		})
	}
}

func TestTPLinkFactoryAndSignCheckMetadata(t *testing.T) {
	priv := emulatorSignCheckKey()
	full := makeSyntheticTPLinkFullWithKey(t, 0x12341085, 0x332255FF, &priv.PublicKey)
	copy(full[tplinkFactoryOffset:], "TL-SG108E\x00")
	copy(full[tplinkFactoryOffset+0x40:], "TL-SG108E 5.0\x00")
	copy(full[tplinkFactoryOffset+0x80:], "1.0.0 Build 20200101\x00")

	preInfo, err := Inspect(full, "sg108e_raw.bin")
	if err != nil {
		t.Fatalf("Inspect(pre): %v", err)
	}
	if preInfo.Factory == nil || preInfo.Factory.Model != "TL-SG108E" ||
		preInfo.Factory.HardwareVersion != "TL-SG108E 5.0" ||
		preInfo.Factory.FirmwareVersion != "1.0.0 Build 20200101" {
		t.Fatalf("Factory = %+v", preInfo.Factory)
	}
	wantBlobOffsets := []int{FullPayloadBlock3Offset + HeaderLength + 0x40}
	if preInfo.SignCheck == nil || preInfo.SignCheck.PublicKeyBlobs != 1 ||
		!slices.Equal(preInfo.SignCheck.PublicKeyOffsets, wantBlobOffsets) ||
		!preInfo.SignCheck.PatchedOnBoot ||
		preInfo.SignCheck.SignaturePresent || preInfo.SignCheck.Status != "unsigned (re-signed on boot)" {
		t.Fatalf("SignCheck(pre) = %+v", preInfo.SignCheck)
	}

	prov, err := ProvisionFlash(full, preInfo)
	if err != nil {
		t.Fatalf("ProvisionFlash: %v", err)
	}
	if len(prov.Patches) != 1 ||
		prov.Patches[0].Kind != FlashPatchSignCheckSignature ||
		prov.Patches[0].Offset != tplinkSignOffset ||
		prov.Patches[0].Length != tplinkSignLength ||
		!strings.Contains(prov.Patches[0].Summary, "0x1FC026..0x1FC0A5") {
		t.Fatalf("expected signature-only patch when emulator key already embedded, got %+v", prov.Patches)
	}
	postInfo, err := Inspect(prov.Data, "sg108e_prov.bin")
	if err != nil {
		t.Fatalf("Inspect(post): %v", err)
	}
	if postInfo.SignCheck == nil || !postInfo.SignCheck.SignaturePresent ||
		postInfo.SignCheck.PatchedOnBoot ||
		!slices.Equal(postInfo.SignCheck.PublicKeyOffsets, wantBlobOffsets) ||
		postInfo.SignCheck.Status != "valid" {
		t.Fatalf("SignCheck(post) = %+v", postInfo.SignCheck)
	}

	donorPriv := emulatorSignCheckKeyWithSeedForTest(t)
	donorBlob, err := encodePublicKeyBlob([8]byte{0x06, 0x02, 0x00, 0x00, 0x00, 0xA4, 0x00, 0x00}, &donorPriv.PublicKey)
	if err != nil {
		t.Fatalf("encodePublicKeyBlob(donor): %v", err)
	}

	t.Run("valid_update_container_reports_patched_on_boot_via_expand", func(t *testing.T) {
		upd := makeSyntheticTPLinkUpdate(t, 0x12341085, 0x332255FF, donorBlob[:])
		updInfo, err := Inspect(upd, "sg108e_up.bin")
		if err != nil {
			t.Fatalf("Inspect(upd): %v", err)
		}
		if updInfo.SignCheck == nil || !updInfo.SignCheck.PatchedOnBoot ||
			updInfo.SignCheck.Status != "pubkey-present (re-signed on boot)" {
			t.Fatalf("SignCheck(valid update) = %+v", updInfo.SignCheck)
		}
		expFull, expInfo, err := ExpandUpdateToFull(upd)
		if err != nil {
			t.Fatalf("ExpandUpdateToFull(upd): %v", err)
		}
		expProv, err := ProvisionFlash(expFull, expInfo)
		if err != nil {
			t.Fatalf("ProvisionFlash(expanded): %v", err)
		}
		if len(expProv.Patches) != 7 ||
			expProv.Patches[0].Kind != FlashPatchVectorStubs || !expProv.Patches[0].SyntheticCode ||
			expProv.Patches[1].Kind != FlashPatchHandoffStub || !expProv.Patches[1].SyntheticCode ||
			expProv.Patches[2].Kind != FlashPatchSeededMAC || expProv.Patches[2].SyntheticCode ||
			expProv.Patches[3].Kind != FlashPatchSeededFactory || expProv.Patches[3].SyntheticCode ||
			expProv.Patches[4].Kind != FlashPatchSignCheckPublicKey || expProv.Patches[4].SyntheticCode ||
			expProv.Patches[5].Kind != FlashPatchSignCheckSignature || expProv.Patches[5].SyntheticCode ||
			expProv.Patches[6].Kind != FlashPatchRuntimeChecksum || expProv.Patches[6].SyntheticCode {
			t.Fatalf("expected 7 patches after ExpandUpdateToFull + ProvisionFlash, got %+v", expProv.Patches)
		}
	})

	t.Run("oversized_update_container_not_patched_and_checksum_preserved", func(t *testing.T) {
		// Build a 2 MB ContainerUpdate image (>= tplinkSignOffset+tplinkSignLength, exceeding maxB3Len).
		oversizedUpd := makeSyntheticUpdate(t, syntheticUpdateOpts{
			magic:     0x12341085,
			reserved:  0x332255FF,
			totalSize: 0x200000,
			b1Fill:    new(byte(0x11)),
			b2Fill:    new(byte(0x22)),
			b3Fill:    new(byte(0x44)),
			mutate: func(raw []byte) {
				copy(raw[UpdatePayloadBlock3Offset+HeaderLength+0x40:], donorBlob[:])
				copy(raw[tplinkFactoryOffset:], "NOT-NVRAM-MODEL\x00")
			},
		})

		ovInfo, err := Inspect(oversizedUpd, "oversized_up.bin")
		if err != nil {
			t.Fatalf("Inspect(oversized update): %v", err)
		}
		if ovInfo.Container != ContainerUpdate {
			t.Fatalf("Container = %v, want ContainerUpdate", ovInfo.Container)
		}
		if ovInfo.Factory != nil {
			t.Fatalf("expected nil Factory on ContainerUpdate, got %+v", ovInfo.Factory)
		}
		if ovInfo.SignCheck == nil || ovInfo.SignCheck.PatchedOnBoot ||
			ovInfo.SignCheck.SignaturePresent || !strings.Contains(ovInfo.SignCheck.Status, "unbootable update") {
			t.Fatalf("SignCheck(oversized update) = %+v, want unpatched unbootable-update status", ovInfo.SignCheck)
		}
		if len(ovInfo.Warnings) != 1 || !strings.Contains(ovInfo.Warnings[0], "unbootable update layout") {
			t.Fatalf("Warnings(oversized update) = %v, want unbootable update layout warning", ovInfo.Warnings)
		}

		// Even when info.Container is left unset (ContainerUnknown), ProvisionFlash must resolve framing
		// from raw directly and leave ContainerUpdate untouched rather than patching without checksum repair.
		ovProv, err := ProvisionFlash(oversizedUpd, ImageInfo{Profile: ProfileTPLinkEasySmart})
		if err != nil {
			t.Fatalf("ProvisionFlash(oversized update): %v", err)
		}
		if len(ovProv.Patches) != 0 || !bytes.Equal(ovProv.Data, oversizedUpd) {
			t.Fatalf("ProvisionFlash mutated ContainerUpdate image: patches=%+v", ovProv.Patches)
		}
	})

	t.Run("truncated_full_without_sign_slot_not_patched", func(t *testing.T) {
		truncFull := bytes.Clone(full[:tplinkSignOffset+tplinkSignLength-1])
		truncInfo, err := Inspect(truncFull, "trunc_full.bin")
		if err != nil {
			t.Fatalf("Inspect(truncFull): %v", err)
		}
		if truncInfo.SignCheck == nil || truncInfo.SignCheck.PatchedOnBoot || !strings.Contains(truncInfo.SignCheck.Status, "truncated before 0x1FC026") {
			t.Fatalf("SignCheck(truncFull) = %+v, want unpatched truncated status", truncInfo.SignCheck)
		}
		truncProv, err := ProvisionFlash(truncFull, truncInfo)
		if err != nil {
			t.Fatalf("ProvisionFlash(truncFull): %v", err)
		}
		if len(truncProv.Patches) != 0 || !bytes.Equal(truncProv.Data, truncFull) {
			t.Fatalf("ProvisionFlash mutated truncated full image: patches=%+v", truncProv.Patches)
		}
	})
}
