package firmware

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"

	"github.com/brennoo/rtl51/pkg/chip"
)

const (
	ConfigMACOffset     = 0x1fc000
	configWebDumbOffset = 0x1fc026
	configHSPSEOffset   = 0x1fc028 // 9-byte Hasivo factory PSE config: 1B valid + 4B bt_no + 4B power_bank (W)
	ConfigUserOffset    = 0x1fe000
	ConfigUserIPOffset  = 0x1fe005 // User config IPv4 address offset (after 4-byte configMagic + 1-byte DHCP flag)

	configMagic uint32 = 0x23792379 // sys_config struct magic
)

// ImageKind classifies a switch firmware image.
type ImageKind int

const (
	ImageKindUnknown ImageKind = iota
	ImageKindFullManaged
	ImageKindFullUnmanaged
	ImageKindUpdate
	ImageKindFullRTLPlayground
)

func (k ImageKind) String() string {
	switch k {
	case ImageKindFullManaged:
		return "full-managed"
	case ImageKindFullUnmanaged:
		return "full-unmanaged"
	case ImageKindUpdate:
		return "update"
	case ImageKindFullRTLPlayground:
		return "full-rtlplayground"
	default:
		return "unknown"
	}
}

// FactoryInfo holds human-readable factory identity strings parsed from NVRAM (e.g., TP-Link 0x1FD000).
type FactoryInfo struct {
	Model           string `json:"model,omitempty"`
	HardwareVersion string `json:"hardware_version,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
}

// SignCheckInfo summarizes RSA-1024 SignCheck presence, verification status, and pre-boot patch behavior.
type SignCheckInfo struct {
	PublicKeyBlobs   int    `json:"public_key_blobs"`
	PublicKeyOffsets []int  `json:"public_key_offsets,omitempty"`
	SignaturePresent bool   `json:"signature_present,omitzero"`
	PatchedOnBoot    bool   `json:"patched_on_boot,omitzero"`
	Status           string `json:"status"`

	// updateLayoutErr caches validateUpdateLayout's result to avoid recomputing it.
	updateLayoutErr error
}

// ImageInfo holds metadata extracted from a firmware image via content inspection.
type ImageInfo struct {
	Path               string
	Size               int
	ActiveFlashSize    int // e.g., 0x200000 when upper 2MB of a 4MB dump is 0xFF
	Container          ContainerKind
	Profile            ProfileID
	ChipFamily         chip.Family
	Kind               ImageKind
	Header             *RuntimeHeader
	ComputedHeaderSum  uint32
	ComputedPayloadSum uint32
	ChecksumValid      bool
	OTPAlgo            OTPAlgo
	ExpectedChipID     uint32
	SerialBaud         int
	SerialPassword     string
	MAC                net.HardwareAddr
	MACOffset          int // flash byte offset of MAC (0 if image has no flash MAC slot)
	IP                 net.IP
	WebDumbMode        *[2]byte
	BoardName          string         // optional board name from RTLPlayground struct machine
	BoardPortMap       []uint8        // optional 1-based front-to-chip port map from RTLPlayground struct machine
	Factory            *FactoryInfo   // optional NVRAM factory metadata (e.g., TP-Link 0x1FD000)
	SignCheck          *SignCheckInfo // optional RSA-1024 SignCheck status
	Patches            []FlashPatch   // pre-boot modifications applied prior to ProvisionFlash (expansion, seeding, MAC override)
	Warnings           []string       // non-fatal structural or bootability warnings surfaced by Inspect
}

// IPv4 returns the 4-byte IPv4 address from Info.IP when set and valid.
func (i ImageInfo) IPv4() ([4]byte, bool) {
	if ip4 := i.IP.To4(); len(ip4) == 4 {
		return [4]byte(ip4), true
	}
	return [4]byte{}, false
}

// LoadReadOnly reads a firmware file into memory and returns it with its parsed ImageInfo.
// The underlying file is never modified.
func LoadReadOnly(path string) ([]byte, ImageInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, ImageInfo{}, err
	}
	info, err := Inspect(data, path)
	return data, info, err
}

// Inspect analyzes an in-memory firmware image using strictly content-based signatures.
func Inspect(data []byte, path string) (ImageInfo, error) {
	info := ImageInfo{
		Path:            path,
		Size:            len(data),
		ActiveFlashSize: ActiveFlashSize(data),
	}

	container, hdr, err := resolveContainer(data)
	if err != nil {
		return info, err
	}
	info.Container = container
	info.Header = hdr

	prof, err := matchProfile(data, container, hdr)
	if err != nil {
		return info, err
	}
	info.Profile = prof.ID()

	if info.Header != nil {
		payloadSum, err := calcPayloadSum(data, container, info.Header.Length)
		if err != nil {
			return info, err
		}
		info.ComputedPayloadSum = payloadSum
		hCopy := *info.Header
		hCopy.PayloadSum = payloadSum
		info.ComputedHeaderSum = hCopy.calcHeaderSum()
		info.ChecksumValid = (info.Header.PayloadSum == info.ComputedPayloadSum) &&
			(info.Header.HeaderSum == info.Header.calcHeaderSum())
	}

	prof.PopulateInfo(data, &info)
	if info.Container == ContainerUpdate {
		var updateErr error
		if info.SignCheck != nil {
			updateErr = info.SignCheck.updateLayoutErr
		} else {
			updateErr = validateUpdateLayout(data)
		}
		if updateErr != nil {
			info.Warnings = append(info.Warnings, fmt.Sprintf("unbootable update layout: %v", updateErr))
		}
	}
	return info, nil
}

// patchMACAt overwrites the 6-byte switch MAC address at offset in a flash image.
func patchMACAt(data []byte, offset int, mac net.HardwareAddr) error {
	if len(mac) != 6 {
		return fmt.Errorf("invalid MAC %q: must be 6 bytes", mac)
	}
	if !isValidUnicastMAC(mac) {
		return fmt.Errorf("invalid MAC %s: must be a non-zero unicast address", mac)
	}
	if offset < 0 || offset+6 > len(data) {
		return fmt.Errorf("image too small (%d bytes) for MAC config at 0x%x", len(data), offset)
	}
	copy(data[offset:offset+6], mac)
	return nil
}

func isValidUnicastMAC(mac []byte) bool {
	return len(mac) == 6 && mac[0]&1 == 0 && !bytes.Equal(mac, make([]byte, 6))
}

// UpdateChecksum recalculates and updates the RuntimeHeader checksums on a cloned byte slice.
// It never mutates the input slice in place.
func sealRuntimeHeader(data []byte, container ContainerKind, hdr RuntimeHeader) (RuntimeHeader, [HeaderLength]byte, error) {
	payloadSum, err := calcPayloadSum(data, container, hdr.Length)
	if err != nil {
		return RuntimeHeader{}, [HeaderLength]byte{}, err
	}
	hdr.PayloadSum = payloadSum
	hdr.HeaderSum = hdr.calcHeaderSum()
	return hdr, hdr.Encode(), nil
}

func UpdateChecksum(data []byte) ([]byte, RuntimeHeader, error) {
	out := bytes.Clone(data)
	container, hdr, err := resolveContainer(out)
	if err != nil {
		return nil, RuntimeHeader{}, err
	}
	if hdr == nil {
		return nil, RuntimeHeader{}, errors.New("image does not contain a runtime header")
	}
	sealed, enc, err := sealRuntimeHeader(out, container, *hdr)
	if err != nil {
		return nil, RuntimeHeader{}, err
	}
	if container == ContainerUpdate {
		copy(out[:HeaderLength], enc[:])
		copy(out[UpdatePayloadBlock3Offset:UpdatePayloadBlock3Offset+HeaderLength], enc[:])
	} else {
		copy(out[FullPayloadBlock3Offset:FullPayloadBlock3Offset+HeaderLength], enc[:])
	}
	return out, sealed, nil
}

// ExpandUpdateToFull converts a standalone Runtime Update image into a bootable 2 MB Full Flash layout
// so rtl51 can boot vendor web-upgrade .bin files directly without a SPI dump.
func ExpandUpdateToFull(update []byte) ([]byte, ImageInfo, error) {
	info, err := Inspect(update, "")
	if err != nil {
		return nil, info, err
	}
	if info.Container != ContainerUpdate {
		return nil, info, errors.New("image is not a standalone update image")
	}

	full, patches, err := assembleFullFlash(update)
	if err != nil {
		return nil, info, err
	}
	if prof, ok := profileByID(info.Profile); ok {
		if seeder, ok := prof.(UpdateSeeder); ok {
			seedPatches, err := seeder.SeedExpandedNVRAM(full, info)
			if err != nil {
				return nil, info, err
			}
			patches = append(patches, seedPatches...)
		}
	}

	fullInfo, err := Inspect(full, info.Path)
	if err != nil {
		return nil, fullInfo, err
	}
	fullInfo.Patches = patches
	return full, fullInfo, nil
}

// OverrideMAC returns an in-memory copy of rawImage with its flash hardware MAC address
// replaced by mac, leaving the input slice unmodified.
func OverrideMAC(rawImage []byte, info ImageInfo, mac net.HardwareAddr) ([]byte, ImageInfo, error) {
	if len(mac) == 0 {
		return rawImage, info, nil
	}
	if info.Kind == ImageKindFullUnmanaged {
		return nil, info, errors.New("MAC override is not supported on unmanaged firmware images")
	}
	if info.Kind == ImageKindFullRTLPlayground && info.MACOffset == 0 {
		return nil, info, errors.New("MAC override is not supported on RTLPlayground images without a flash MAC offset")
	}

	var img []byte
	var macOffset int
	var patches []FlashPatch
	if info.Container == ContainerUpdate {
		var expandedInfo ImageInfo
		var err error
		img, expandedInfo, err = ExpandUpdateToFull(rawImage)
		if err != nil {
			return nil, info, err
		}
		macOffset = expandedInfo.MACOffset
		patches = expandedInfo.Patches
	} else {
		img = bytes.Clone(rawImage)
		macOffset = info.MACOffset
		patches = slices.Clone(info.Patches)
	}
	if macOffset == 0 {
		macOffset = ConfigMACOffset
	}
	changed := macOffset >= 0 && macOffset+6 <= len(img) && !bytes.Equal(img[macOffset:macOffset+6], mac)
	if err := patchMACAt(img, macOffset, mac); err != nil {
		return nil, info, err
	}
	if changed {
		patches = append(patches, FlashPatch{
			Kind:    FlashPatchMACOverride,
			Offset:  macOffset,
			Length:  6,
			Summary: fmt.Sprintf("overrode switch MAC at flash 0x%06X..0x%06X to %s", macOffset, macOffset+5, mac),
		})
	}
	newInfo, err := Inspect(img, info.Path)
	if err != nil {
		return nil, info, err
	}
	newInfo.Patches = patches
	return img, newInfo, nil
}
