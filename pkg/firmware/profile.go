package firmware

import "fmt"

// ChipFamily identifies the switch SoC silicon architecture targeted by a firmware image.
type ChipFamily string

const (
	ChipFamilyUnknown ChipFamily = ""
	ChipFamilyRTL837x ChipFamily = "rtl837x"
	ChipFamilyRTL8367 ChipFamily = "rtl8367"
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

// UpdateSeeder populates profile-specific NVRAM defaults when expanding an update image.
type UpdateSeeder interface {
	SeedExpandedNVRAM(full []byte, info ImageInfo) error
}

// specificProfiles lists profiles with positive content or header signatures.
// Match evaluation is order-independent: overlapping matches fail loudly as ambiguous.
var specificProfiles = []Profile{
	oemProfile{},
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
