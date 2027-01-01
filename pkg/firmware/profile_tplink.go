package firmware

import (
	"bytes"
	"fmt"
	"net"
	"strings"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
)

const (
	tplinkMagicNonPoEPrefix uint32 = 0x12341000
	tplinkReservedNonPoE    uint32 = 0x332255FF
	tplinkMagicPoEPrefix    uint32 = 0x50451000
	tplinkReservedPoE       uint32 = 0x332256FF

	tplinkSignOffset       = 0x1FC026
	tplinkSignLength       = 128
	tplinkFactoryOffset    = 0x1FD000
	tplinkFactorySize      = 0xC0 // 0x1FD000..0x1FD0BF (model @ +0x00, hw ver @ +0x40, fw ver @ +0x80)
	tplinkUserConfigOffset = 0x1FF000
)

var tplinkConfigMagics = [][4]byte{
	{0x23, 0x89, 0x23, 0x89}, // v4 Easy Smart sys_config magic
	{0x23, 0x53, 0x23, 0x53}, // v5 Easy Smart sys_config magic ("#S#S")
}

type tplinkProfile struct{}

func (tplinkProfile) ID() ProfileID {
	return ProfileTPLinkEasySmart
}

func (tplinkProfile) ValidateHeader(h RuntimeHeader) (bool, error) {
	switch h.Magic & 0xFFFFF000 {
	case tplinkMagicNonPoEPrefix:
		if h.Reserved != tplinkReservedNonPoE {
			return true, fmt.Errorf("invalid header reserved: 0x%08x (expected 0x%08x)", h.Reserved, tplinkReservedNonPoE)
		}
		return true, nil
	case tplinkMagicPoEPrefix:
		if h.Reserved != tplinkReservedPoE {
			return true, fmt.Errorf("invalid header reserved: 0x%08x (expected 0x%08x)", h.Reserved, tplinkReservedPoE)
		}
		return true, nil
	}
	return false, nil
}

func (p tplinkProfile) Match(_ []byte, _ ContainerKind, hdr *RuntimeHeader) bool {
	if hdr == nil {
		return false
	}
	matched, err := p.ValidateHeader(*hdr)
	return matched && err == nil
}

func tplinkIs5Port(info ImageInfo) bool {
	if info.Header != nil && (info.Header.Magic>>4)&0xFF == 0x05 {
		return true
	}
	return info.ExpectedChipID == uint32(chip.IDRTL8367C)
}

func tplinkModelAndHWRev(info ImageInfo) (model string, hwRev uint32) {
	isPoE := info.Header != nil && info.Header.Magic&0xFFFFF000 == tplinkMagicPoEPrefix
	if info.Header != nil {
		hwRev = info.Header.Magic & 0x0F
	}
	switch {
	case tplinkIs5Port(info) && isPoE:
		model = "TL-SG105PE"
	case tplinkIs5Port(info):
		model = "TL-SG105E"
	case isPoE:
		model = "TL-SG108PE"
	default:
		model = "TL-SG108E"
	}
	return model, hwRev
}

func readFactoryString(b []byte) string {
	end := len(b)
	for i, c := range b {
		if c == 0x00 || c == 0xFF {
			end = i
			break
		}
		if c < 0x20 || c > 0x7E {
			return ""
		}
	}
	return strings.TrimSpace(string(b[:end]))
}

func (tplinkProfile) PopulateInfo(data []byte, info *ImageInfo) {
	info.ChipFamily = chip.FamilyRTL8367
	if info.Container == ContainerUpdate {
		info.Kind = ImageKindUpdate
	} else {
		info.Kind = ImageKindFullManaged
	}
	info.OTPAlgo = OTPAlgoNone
	info.SerialBaud = 38400
	info.IP = net.IPv4(192, 168, 0, 1)
	if tplinkIs5Port(*info) {
		info.ExpectedChipID = uint32(chip.IDRTL8367C)
	} else {
		info.ExpectedChipID = uint32(chip.IDRTL8370B)
	}

	if info.Kind == ImageKindFullManaged && len(data) >= ConfigMACOffset+6 {
		info.MACOffset = ConfigMACOffset
		if mac := data[ConfigMACOffset : ConfigMACOffset+6]; isValidUnicastMAC(mac) {
			info.MAC = bytes.Clone(mac)
		}
		for _, magic := range tplinkConfigMagics {
			if ip, _, ok := readFlashConfigIP(magic, data, tplinkUserConfigOffset, true, true); ok {
				info.IP = net.IPv4(ip[0], ip[1], ip[2], ip[3])
				break
			}
		}
	}

	if info.Kind == ImageKindFullManaged && len(data) >= tplinkFactoryOffset+tplinkFactorySize {
		model := readFactoryString(data[tplinkFactoryOffset : tplinkFactoryOffset+0x40])
		hwVer := readFactoryString(data[tplinkFactoryOffset+0x40 : tplinkFactoryOffset+0x80])
		fwVer := readFactoryString(data[tplinkFactoryOffset+0x80 : tplinkFactoryOffset+tplinkFactorySize])
		if model != "" || hwVer != "" || fwVer != "" {
			info.Factory = &FactoryInfo{
				Model:           model,
				HardwareVersion: hwVer,
				FirmwareVersion: fwVer,
			}
		}
	}

	info.SignCheck = inspectSignCheck(data, info.Container)
}

func (tplinkProfile) SeedExpandedNVRAM(full []byte, info ImageInfo) ([]FlashPatch, error) {
	copy(full[ConfigMACOffset:ConfigMACOffset+6], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	clear(full[tplinkFactoryOffset : tplinkFactoryOffset+tplinkFactorySize])

	model, hwRev := tplinkModelAndHWRev(info)
	copy(full[tplinkFactoryOffset:tplinkFactoryOffset+0x40], model)
	if hwRev > 0 {
		copy(full[tplinkFactoryOffset+0x40:tplinkFactoryOffset+0x80], fmt.Sprintf("%s %d.0", model, hwRev))
	}
	copy(full[tplinkFactoryOffset+0x80:tplinkFactoryOffset+tplinkFactorySize], "1.0.0")
	return []FlashPatch{
		{
			Kind:    FlashPatchSeededMAC,
			Offset:  ConfigMACOffset,
			Length:  6,
			Summary: fmt.Sprintf("seeded default MAC AA:BB:CC:DD:EE:FF at flash 0x%06X..0x%06X", ConfigMACOffset, ConfigMACOffset+5),
		},
		{
			Kind:    FlashPatchSeededFactory,
			Offset:  tplinkFactoryOffset,
			Length:  tplinkFactorySize,
			Summary: fmt.Sprintf("seeded TP-Link factory identity (%s) at flash 0x%06X..0x%06X", model, tplinkFactoryOffset, tplinkFactoryOffset+tplinkFactorySize-1),
		},
	}, nil
}

func (tplinkProfile) LegitimateWriteSectors(_ ImageInfo) []FlashSectorRange {
	return []FlashSectorRange{
		{Start: 0x1FC000, Length: 0x1000, Purpose: "factory-mac-signcheck-nvram"},
		{Start: 0x1FD000, Length: 0x1000, Purpose: "factory-identity-nvram"},
		{Start: 0x1FF000, Length: 0x1000, Purpose: "user-config-nvram"},
	}
}

func (tplinkProfile) ResolveBoard(info ImageInfo) (board.Profile, bool) {
	if tplinkIs5Port(info) {
		return board.TPLink5GT.Clone(), true
	}
	return board.TPLink8GT.Clone(), true
}

func (tplinkProfile) ReadLiveIP(xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool) {
	for _, magic := range tplinkConfigMagics {
		if ip, pending, ok := scanLiveIP(magic, true, xdata, flash, tplinkUserConfigOffset); ok || pending {
			return ip, pending, ok
		}
	}
	return [4]byte{}, false, false
}
