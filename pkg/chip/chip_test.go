package chip

import (
	"slices"
	"testing"
)

func TestSpecCompletenessAndModels(t *testing.T) {
	families := slices.Collect(AllFamilies())
	if len(families) == 0 {
		t.Fatal("AllFamilies yielded no families")
	}

	for _, f := range families {
		spec, ok := SpecForFamily(f)
		if !ok {
			t.Fatalf("SpecForFamily(%q) returned false", f)
		}
		if spec.Family != f || spec.DisplayName == "" || spec.ReferenceDoc == "" {
			t.Fatalf("invalid Spec metadata for %q: %+v", f, spec)
		}
		modelCount := 0
		for m := range spec.Models() {
			modelCount++
			if m.Name == "" || m.FrontPorts == 0 || m.FrontPortMask == 0 || m.NumChipPorts <= m.CPUPort {
				t.Fatalf("invalid ModelSpec in %q: %+v", f, m)
			}
			got, ok := ModelByID(f, m.ID)
			if !ok || got.ID != m.ID {
				t.Fatalf("ModelByID(%q, 0x%X) = (%+v, %v)", f, m.ID, got, ok)
			}
		}
		if modelCount == 0 {
			t.Fatalf("Spec %q has no models", f)
		}
		for feat := range AllFeatures() {
			capSpec, exists := spec.Caps.Get(feat.ID)
			if !exists {
				t.Errorf("Spec %q missing capability entry for %q", f, feat.ID)
				continue
			}
			if !capSpec.Status.Valid() {
				t.Errorf("Spec %q feature %q has invalid status %q", f, feat.ID, capSpec.Status)
			}
		}
	}

	// RTL8372N variant (0x83727000) matches ModelRTL8372 via IDMask 0xFFFF0000.
	if !ModelRTL8372.Matches(0x83727000) || ModelRTL8372.Matches(0x83730000) {
		t.Fatal("ModelRTL8372.Matches failed")
	}
	if m, ok := ModelByID(FamilyRTL837x, 0x83727000); !ok || m.ID != IDRTL8372 {
		t.Fatalf("ModelByID(RTL837x, 0x83727000) = (%+v, %v), want IDRTL8372", m, ok)
	}
	if _, ok := SpecForFamily(FamilyUnknown); ok {
		t.Fatal("SpecForFamily(FamilyUnknown) returned true")
	}
}
