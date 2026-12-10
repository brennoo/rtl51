package firmware

import (
	"bytes"
	"fmt"
	"net"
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

	tplinkChipRTL8367C uint32 = 0x6367 // 5-port (105x)
	tplinkChipRTL8370B uint32 = 0x6368 // 8-port (108x)
)

var tplinkConfigMagicBytes = [4]byte{0x23, 0x89, 0x23, 0x89}

// Canonical TP-Link Easy Smart board port-map layouts.
var (
	BoardSpecTPLink5GT = BoardSpec{Name: "5GT", FrontToChip: []uint8{0, 1, 2, 3, 4}}
	BoardSpecTPLink8GT = BoardSpec{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
)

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
	return info.ExpectedChipID == tplinkChipRTL8367C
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

func (tplinkProfile) PopulateInfo(data []byte, info *ImageInfo) {
	info.ChipFamily = ChipFamilyRTL8367
	if info.Container == ContainerUpdate {
		info.Kind = ImageKindUpdate
	} else {
		info.Kind = ImageKindFullManaged
	}
	info.OTPAlgo = OTPAlgoNone
	info.SerialBaud = 38400
	info.IP = net.IPv4(192, 168, 0, 1)
	if tplinkIs5Port(*info) {
		info.ExpectedChipID = tplinkChipRTL8367C
	} else {
		info.ExpectedChipID = tplinkChipRTL8370B
	}

	if info.Kind == ImageKindFullManaged && len(data) >= ConfigMACOffset+6 {
		info.MACOffset = ConfigMACOffset
		info.MAC = bytes.Clone(data[ConfigMACOffset : ConfigMACOffset+6])
		if ip, _, ok := readFlashConfigIP(tplinkConfigMagicBytes, data, tplinkUserConfigOffset, true, true); ok {
			info.IP = net.IPv4(ip[0], ip[1], ip[2], ip[3])
		}
	}
}

func (tplinkProfile) SeedExpandedNVRAM(full []byte, info ImageInfo) error {
	copy(full[ConfigMACOffset:ConfigMACOffset+6], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	clear(full[tplinkFactoryOffset : tplinkFactoryOffset+tplinkFactorySize])

	model, hwRev := tplinkModelAndHWRev(info)
	copy(full[tplinkFactoryOffset:tplinkFactoryOffset+0x40], model)
	if hwRev > 0 {
		copy(full[tplinkFactoryOffset+0x40:tplinkFactoryOffset+0x80], fmt.Sprintf("%s %d.0", model, hwRev))
	}
	copy(full[tplinkFactoryOffset+0x80:tplinkFactoryOffset+tplinkFactorySize], "1.0.0")
	return nil
}

func (tplinkProfile) ResolveBoard(info ImageInfo) (BoardSpec, bool) {
	if tplinkIs5Port(info) {
		return BoardSpecTPLink5GT.clone(), true
	}
	return BoardSpecTPLink8GT.clone(), true
}

func (tplinkProfile) ReadLiveIP(xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool) {
	return scanLiveIP(tplinkConfigMagicBytes, true, xdata, flash, tplinkUserConfigOffset)
}
