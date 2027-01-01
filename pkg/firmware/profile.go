package firmware

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/brennoo/rtl51/pkg/board"
)

// ProfileID identifies the vendor firmware profile matched during image inspection.
type ProfileID string

const (
	ProfileUnknown         ProfileID = ""
	ProfileRealtekOEM      ProfileID = "realtek-oem"
	ProfileRTLPlayground   ProfileID = "rtlplayground"
	ProfileUnmanaged       ProfileID = "unmanaged"
	ProfileTPLinkEasySmart ProfileID = "tplink-easysmart"
)

// Profile defines static firmware identification and metadata extraction for a vendor image family.
type Profile interface {
	ID() ProfileID
	Match(data []byte, kind ContainerKind, hdr *RuntimeHeader) bool
	PopulateInfo(data []byte, info *ImageInfo)
}

// HeaderMatcher identifies and validates RuntimeHeader (Magic, Reserved) pairs owned by a profile.
// Return matched=false when h.Magic does not belong to the profile's magic family at all.
type HeaderMatcher interface {
	ValidateHeader(h RuntimeHeader) (matched bool, err error)
}

// UpdateSeeder populates profile-specific NVRAM defaults when expanding an update image
// and returns structured descriptions of every modified byte range.
type UpdateSeeder interface {
	SeedExpandedNVRAM(full []byte, info ImageInfo) ([]FlashPatch, error)
}

// FlashSectorRange describes a contiguous range of flash bytes (4 KB sector aligned)
// that a firmware profile legitimately writes during normal operation (config, logs, branding).
type FlashSectorRange struct {
	Start   int    `json:"start"`
	Length  int    `json:"length"`
	Purpose string `json:"purpose"`
}

// WriteSectorProvider reports the flash sector ranges a firmware profile legitimately writes.
type WriteSectorProvider interface {
	LegitimateWriteSectors(info ImageInfo) []FlashSectorRange
}

// FlashPatchKind classifies a pre-boot in-memory modification applied during image expansion,
// NVRAM seeding, MAC override, or FlashProvisioner.ProvisionFlash.
type FlashPatchKind string

const (
	FlashPatchVectorStubs        FlashPatchKind = "vector-stubs"
	FlashPatchHandoffStub        FlashPatchKind = "handoff-stub"
	FlashPatchSeededMAC          FlashPatchKind = "seeded-mac"
	FlashPatchSeededPSE          FlashPatchKind = "seeded-pse"
	FlashPatchSeededFactory      FlashPatchKind = "seeded-factory"
	FlashPatchMACOverride        FlashPatchKind = "mac-override"
	FlashPatchOTPProvision       FlashPatchKind = "otp-provision"
	FlashPatchSignCheckPublicKey FlashPatchKind = "signcheck-public-key"
	FlashPatchSignCheckSignature FlashPatchKind = "signcheck-signature"
	FlashPatchRuntimeChecksum    FlashPatchKind = "runtime-header-checksum"
)

// FlashPatch describes a contiguous byte range rewritten before boot.
// Offset and Length denote a byte range in FlashImage.Data, except for FlashPatchOTPProvision,
// where they denote SecReg[0][Offset:Offset+Length]. SyntheticCode marks emulator-authored
// 8051 code ranges (in CommonCode, CODE PC = Offset - 2).
type FlashPatch struct {
	Kind          FlashPatchKind `json:"kind"`
	Offset        int            `json:"offset"`
	Length        int            `json:"length"`
	SyntheticCode bool           `json:"synthetic_code,omitzero"`
	Summary       string         `json:"summary"`
}

func (p FlashPatch) String() string {
	return p.Summary
}

// FlashImage holds an in-memory flash buffer alongside provisioned SPI NOR UID, security registers, JEDEC ID,
// SFDP contents, and structured descriptions of any pre-boot in-memory image patches applied during provisioning.
// A nil JEDECID leaves FlashController to select its size-based Winbond default.
type FlashImage struct {
	Data            []byte
	UID             [8]byte
	SecReg          [3][256]byte
	SecRegZeroAlias bool
	JEDECID         *[3]byte
	SFDP            [256]byte
	Patches         []FlashPatch
}

func (img *FlashImage) applyPatch(offset int, replacement []byte, kind FlashPatchKind, summary string) error {
	if offset < 0 || offset > len(img.Data) || len(replacement) > len(img.Data)-offset {
		return fmt.Errorf("flash patch %s out of bounds (offset=0x%x, len=0x%x, size=0x%x)",
			kind, offset, len(replacement), len(img.Data))
	}
	dst := img.Data[offset : offset+len(replacement)]
	if bytes.Equal(dst, replacement) {
		return nil
	}
	copy(dst, replacement)
	img.Patches = append(img.Patches, FlashPatch{
		Kind:    kind,
		Offset:  offset,
		Length:  len(replacement),
		Summary: summary,
	})
	return nil
}

// FlashProvisioner prepares the initial SPI NOR flash buffer, UID, and OTP security sector for a firmware image.
type FlashProvisioner interface {
	ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error)
}

// BoardResolver maps a firmware image's signatures or metadata to its physical board profile.
type BoardResolver interface {
	ResolveBoard(info ImageInfo) (board.Profile, bool)
}

// LiveIPReader extracts the configured management IPv4 address from live XDATA or flash NVRAM.
type LiveIPReader interface {
	ReadLiveIP(xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool)
}

// specificProfiles lists profiles with positive content or header signatures.
// Match evaluation is order-independent: overlapping matches fail loudly as ambiguous.
var specificProfiles = []Profile{
	oemProfile{},
	tplinkProfile{},
	rtlPlaygroundProfile{},
}

// fallbackFullProfile handles unheaded full dumps that match no positive-signature profile.
var fallbackFullProfile Profile = unmanagedProfile{}

func validateHeaderWith(profiles []Profile, h RuntimeHeader) (Profile, bool, error) {
	var validMatches []Profile
	var firstErr error
	for _, p := range profiles {
		hm, ok := p.(HeaderMatcher)
		if !ok {
			continue
		}
		matched, err := hm.ValidateHeader(h)
		if !matched {
			continue
		}
		if err == nil {
			validMatches = append(validMatches, p)
		} else if firstErr == nil {
			firstErr = err
		}
	}
	if len(validMatches) > 1 {
		return nil, true, fmt.Errorf("ambiguous runtime header magic 0x%08x", h.Magic)
	}
	if len(validMatches) == 1 {
		return validMatches[0], true, nil
	}
	if firstErr != nil {
		return nil, true, firstErr
	}
	return nil, false, nil
}

func matchProfile(data []byte, kind ContainerKind, hdr *RuntimeHeader) (Profile, error) {
	return matchProfileWith(specificProfiles, fallbackFullProfile, data, kind, hdr)
}

func matchProfileWith(specific []Profile, fallback Profile, data []byte, kind ContainerKind, hdr *RuntimeHeader) (Profile, error) {
	var matches []Profile
	for _, p := range specific {
		if p.Match(data, kind, hdr) {
			matches = append(matches, p)
		}
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("ambiguous firmware image matched multiple profiles: %s, %s", matches[0].ID(), matches[1].ID())
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if fallback != nil && fallback.Match(data, kind, hdr) {
		return fallback, nil
	}
	return nil, fmt.Errorf("no matching firmware profile for container %s", kind)
}

func profileByID(id ProfileID) (Profile, bool) {
	for _, p := range specificProfiles {
		if p.ID() == id {
			return p, true
		}
	}
	if fallbackFullProfile != nil && fallbackFullProfile.ID() == id {
		return fallbackFullProfile, true
	}
	return nil, false
}

func populateOTP(data []byte, info *ImageInfo) {
	otpAlgo, err := detectOTPAlgo(data, info.Container, info.Header)
	if err != nil {
		info.Warnings = append(info.Warnings, fmt.Sprintf("OTP algorithm detection skipped: %v", err))
	}
	info.OTPAlgo = otpAlgo
}

func defaultFlashImage(raw []byte, prior []FlashPatch) FlashImage {
	img := FlashImage{
		Data:    bytes.Clone(raw),
		UID:     defaultUIDV1,
		Patches: slices.Clone(prior),
	}
	for r := range img.SecReg {
		for i := range img.SecReg[r] {
			img.SecReg[r][i] = 0xFF
		}
	}
	for i := range img.SFDP {
		img.SFDP[i] = 0xFF
	}
	return img
}

func provisionOTP(img *FlashImage, algo OTPAlgo) error {
	v2 := false
	switch algo {
	case OTPAlgoV1_1, OTPAlgoV1_2:
	case OTPAlgoV2_1, OTPAlgoV2_2:
		img.UID = defaultUIDV2
		v2 = true
	default:
		return nil
	}
	otpBytes, err := GenerateOTP(algo, img.UID)
	if err != nil {
		return err
	}
	// Realtek OEM firmwares target FM25Q16A Security Register 0 at 0x000000 via SPI 0x48,
	// so provision SecReg[0] and enable the 0x000000 alias alongside W25Q16JV 0x001000.
	img.SecRegZeroAlias = true
	otpLen := len(otpBytes)
	if v2 {
		// v100.x/v200.x firmware formats the 32 encrypted bytes as 64 lowercase ASCII hex characters
		// and compares them against the 64 bytes at offset 0 of the Security Register (command 0x48).
		hex.Encode(img.SecReg[0][:64], otpBytes)
		otpLen = 64
	} else {
		copy(img.SecReg[0][:], otpBytes)
	}
	img.Patches = append(img.Patches, FlashPatch{
		Kind:    FlashPatchOTPProvision,
		Offset:  0,
		Length:  otpLen,
		Summary: fmt.Sprintf("provisioned SPI NOR UID (%x) and OTP SecReg[0][0x00..0x%02X] (%s)", img.UID, otpLen-1, algo),
	})
	return nil
}

// ProvisionFlash clones raw and populates SPI NOR UID/OTP defaults according to the image's profile,
// carrying forward any prior patches recorded in info.Patches.
func ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error) {
	if prof, ok := profileByID(info.Profile); ok {
		if fp, ok := prof.(FlashProvisioner); ok {
			return fp.ProvisionFlash(raw, info)
		}
	}
	img := defaultFlashImage(raw, info.Patches)
	if err := provisionOTP(&img, info.OTPAlgo); err != nil {
		return FlashImage{}, err
	}
	return img, nil
}

// LegitimateWriteSectors returns the 4 KB-aligned flash sector ranges that info's firmware profile
// legitimately writes during normal operation, or nil if unknown/unmanaged.
func LegitimateWriteSectors(info ImageInfo) []FlashSectorRange {
	if prof, ok := profileByID(info.Profile); ok {
		if wp, ok := prof.(WriteSectorProvider); ok {
			return slices.Clone(wp.LegitimateWriteSectors(info))
		}
	}
	return nil
}

// ResolveBoard returns the board port layout for info when known from image metadata or profile signatures.
func ResolveBoard(info ImageInfo) (board.Profile, bool) {
	if len(info.BoardPortMap) > 0 {
		return board.RTLPlayground(info.BoardName, info.BoardPortMap), true
	}
	if prof, ok := profileByID(info.Profile); ok {
		if br, ok := prof.(BoardResolver); ok {
			return br.ResolveBoard(info)
		}
	}
	return board.Profile{}, false
}

// ReadLiveIP inspects live 8051 XDATA or flash NVRAM to read the switch's configured IPv4 address.
func ReadLiveIP(info ImageInfo, xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool) {
	if prof, ok := profileByID(info.Profile); ok {
		if lr, ok := prof.(LiveIPReader); ok {
			return lr.ReadLiveIP(xdata, flash)
		}
	}
	return [4]byte{}, false, false
}

func validLiveIP(ip [4]byte) bool {
	return ip[0] != 0 && ip[0] != 0xFF && ip[3] != 0 && ip[3] != 0xFF
}

func scanLiveIP(magicBytes [4]byte, requireDHCPFlag bool, xdata, flash []byte, flashConfigOff int) (ip [4]byte, dhcpPending, ok bool) {
	foundInXDATA := false
	for rem := xdata; len(rem) >= 9; {
		_, after, found := bytes.Cut(rem, magicBytes[:])
		if !found || len(after) < 5 {
			break
		}
		foundInXDATA = true
		ipBytes := [4]byte{after[1], after[2], after[3], after[4]}
		if ipBytes == [4]byte{0, 0, 0, 0} {
			if !requireDHCPFlag || after[0] == 1 {
				dhcpPending = true
			}
		} else if validLiveIP(ipBytes) {
			return ipBytes, false, true
		}
		rem = after
	}
	if foundInXDATA {
		return [4]byte{}, dhcpPending, false
	}
	return readFlashConfigIP(magicBytes, flash, flashConfigOff, requireDHCPFlag, false)
}

func readFlashConfigIP(magicBytes [4]byte, flash []byte, flashConfigOff int, requireDHCPFlag, requireStaticDHCP bool) (ip [4]byte, dhcpPending, ok bool) {
	if len(flash) < flashConfigOff+9 ||
		!bytes.Equal(flash[flashConfigOff:flashConfigOff+4], magicBytes[:]) {
		return [4]byte{}, false, false
	}
	dhcpFlag := flash[flashConfigOff+4]
	ipBytes := [4]byte(flash[flashConfigOff+5 : flashConfigOff+9])
	if ipBytes == [4]byte{0, 0, 0, 0} && requireDHCPFlag && dhcpFlag == 1 {
		return [4]byte{}, true, false
	}
	if requireStaticDHCP && dhcpFlag != 0 {
		return [4]byte{}, false, false
	}
	if validLiveIP(ipBytes) {
		return ipBytes, false, true
	}
	return [4]byte{}, false, false
}
