package firmware

import "github.com/brennoo/rtl51/pkg/chip"

type unmanagedProfile struct{}

func (unmanagedProfile) ID() ProfileID {
	return ProfileUnmanaged
}

func (unmanagedProfile) Match(data []byte, kind ContainerKind, hdr *RuntimeHeader) bool {
	if kind != ContainerFull || hdr != nil {
		return false
	}
	for _, p := range specificProfiles {
		if p.Match(data, kind, hdr) {
			return false
		}
	}
	return true
}

func (unmanagedProfile) PopulateInfo(data []byte, info *ImageInfo) {
	info.Kind = ImageKindFullUnmanaged
	info.ChipFamily = chip.FamilyRTL837x
	info.OTPAlgo = detectOTPAlgo(data)
	info.ExpectedChipID = detectRTL837xChipID(data)
	info.SerialBaud = 9600
	info.IP = detectRTL837xDefaultIP(data)
}
