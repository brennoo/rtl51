package fabric

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFrameParseClassifyAndEncode(t *testing.T) {
	dst := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}
	src := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}

	t.Run("UntaggedClassifyAndTagInsert", func(t *testing.T) {
		raw := make([]byte, 20)
		copy(raw[0:6], dst[:])
		copy(raw[6:12], src[:])
		binary.BigEndian.PutUint16(raw[12:14], 0x0800)

		f, ok := ParseFrame(raw)
		if !ok || f.Tagged || f.Etype != 0x0800 || !bytes.Equal(f.Dst(), dst[:]) || !bytes.Equal(f.Src(), src[:]) {
			t.Fatalf("ParseFrame(untagged) = %+v, ok=%v", f, ok)
		}
		if vid, taggedVID := f.ClassifyVID(42); vid != 42 || taggedVID {
			t.Fatalf("ClassifyVID = (%d, %v), want (42, false)", vid, taggedVID)
		}

		encTagged := f.Encode(true, 100)
		if len(encTagged) != 60 || binary.BigEndian.Uint16(encTagged[12:14]) != 0x8100 || binary.BigEndian.Uint16(encTagged[14:16]) != 100 || binary.BigEndian.Uint16(encTagged[16:18]) != 0x0800 {
			t.Fatalf("Encode(tagged, 100) malformed: len=%d hdr=%x", len(encTagged), encTagged[:20])
		}
		encUntagged := f.Encode(false, 100)
		if len(encUntagged) != 60 || binary.BigEndian.Uint16(encUntagged[12:14]) != 0x0800 {
			t.Fatalf("Encode(untagged) malformed: len=%d hdr=%x", len(encUntagged), encUntagged[:16])
		}
	})

	t.Run("TaggedAndPriorityTagClassifyAndPCPPreservation", func(t *testing.T) {
		buildTagged := func(tci uint16) []byte {
			raw := make([]byte, 64)
			copy(raw[0:6], dst[:])
			copy(raw[6:12], src[:])
			binary.BigEndian.PutUint16(raw[12:14], 0x8100)
			binary.BigEndian.PutUint16(raw[14:16], tci)
			binary.BigEndian.PutUint16(raw[16:18], 0x0806)
			return raw
		}

		// Priority tag (VID 0, PCP 5 = 0xA000) classifies to PVID with taggedVID=false and preserves PCP on Encode.
		prio, ok := ParseFrame(buildTagged(0xA000))
		if !ok || !prio.Tagged || prio.Etype != 0x0806 {
			t.Fatalf("ParseFrame(prio) = %+v, ok=%v", prio, ok)
		}
		if vid, taggedVID := prio.ClassifyVID(7); vid != 7 || taggedVID {
			t.Fatalf("ClassifyVID(prio) = (%d, %v), want (7, false)", vid, taggedVID)
		}
		reencoded := prio.Encode(true, 7)
		if gotTCI := binary.BigEndian.Uint16(reencoded[14:16]); gotTCI != 0xA007 {
			t.Fatalf("Encode(prio -> VID 7) TCI = 0x%04X, want 0xA007", gotTCI)
		}
		stripped := prio.Encode(false, 7)
		if len(stripped) != 60 || binary.BigEndian.Uint16(stripped[12:14]) != 0x0806 {
			t.Fatalf("Encode(untag) malformed: len=%d hdr=%x", len(stripped), stripped[:16])
		}

		// Explicit tagged VID > 0.
		tagged, ok := ParseFrame(buildTagged(0x4123))
		if !ok {
			t.Fatal("ParseFrame(tagged) failed")
		}
		if vid, taggedVID := tagged.ClassifyVID(7); vid != 0x123 || !taggedVID {
			t.Fatalf("ClassifyVID(tagged) = (%d, %v), want (0x123, true)", vid, taggedVID)
		}

		// ClassifyVIDWithVID0 honors vid0AsTagged for priority-tagged frames while leaving untagged and VID>0 unchanged.
		rawUntagged := make([]byte, 60)
		copy(rawUntagged[0:6], dst[:])
		copy(rawUntagged[6:12], src[:])
		binary.BigEndian.PutUint16(rawUntagged[12:14], 0x0800)
		untagged, ok := ParseFrame(rawUntagged)
		if !ok {
			t.Fatal("ParseFrame(untagged) failed")
		}
		if vid, taggedVID := untagged.ClassifyVIDWithVID0(7, true); vid != 7 || taggedVID {
			t.Fatalf("ClassifyVIDWithVID0(untagged, true) = (%d, %v), want (7, false)", vid, taggedVID)
		}
		if vid, taggedVID := prio.ClassifyVIDWithVID0(7, false); vid != 7 || taggedVID {
			t.Fatalf("ClassifyVIDWithVID0(prio, false) = (%d, %v), want (7, false)", vid, taggedVID)
		}
		if vid, taggedVID := prio.ClassifyVIDWithVID0(7, true); vid != 0 || !taggedVID {
			t.Fatalf("ClassifyVIDWithVID0(prio, true) = (%d, %v), want (0, true)", vid, taggedVID)
		}
		if vid, taggedVID := tagged.ClassifyVIDWithVID0(7, true); vid != 0x123 || !taggedVID {
			t.Fatalf("ClassifyVIDWithVID0(tagged, true) = (%d, %v), want (0x123, true)", vid, taggedVID)
		}
	})

	t.Run("RuntRejected", func(t *testing.T) {
		if _, ok := ParseFrame(make([]byte, 13)); ok {
			t.Fatal("expected runt < 14 bytes to be rejected")
		}
		truncTag := make([]byte, 16)
		binary.BigEndian.PutUint16(truncTag[12:14], 0x8100)
		if _, ok := ParseFrame(truncTag); ok {
			t.Fatal("expected truncated 802.1Q tag < 18 bytes to be rejected")
		}
	})

	t.Run("AcceptFrameType", func(t *testing.T) {
		if !AcceptAll.AcceptsFrame(false) || !AcceptAll.AcceptsFrame(true) {
			t.Fatal("AcceptAll rejected a frame")
		}
		if AcceptTaggedOnly.AcceptsFrame(false) || !AcceptTaggedOnly.AcceptsFrame(true) {
			t.Fatal("AcceptTaggedOnly wrong decision")
		}
		if !AcceptUntaggedOnly.AcceptsFrame(false) || AcceptUntaggedOnly.AcceptsFrame(true) {
			t.Fatal("AcceptUntaggedOnly wrong decision")
		}
		if !AcceptFrameType(3).AcceptsFrame(false) || !AcceptFrameType(3).AcceptsFrame(true) {
			t.Fatal("out-of-range AcceptFrameType did not default to AcceptAll")
		}
	})

	t.Run("EncodeEgress", func(t *testing.T) {
		rawTagged := make([]byte, 64)
		copy(rawTagged[0:6], dst[:])
		copy(rawTagged[6:12], src[:])
		binary.BigEndian.PutUint16(rawTagged[12:14], 0x8100)
		binary.BigEndian.PutUint16(rawTagged[14:16], 0x400A)
		binary.BigEndian.PutUint16(rawTagged[16:18], 0x0800)
		tf, ok := ParseFrame(rawTagged)
		if !ok {
			t.Fatal("ParseFrame(rawTagged) failed")
		}

		// Original respects untag flag.
		if got := tf.EncodeEgress(EgressTagOriginal, 20, false, false); binary.BigEndian.Uint16(got[12:14]) != 0x8100 || binary.BigEndian.Uint16(got[14:16]) != 0x4014 {
			t.Fatalf("EgressTagOriginal tagged: hdr=%x", got[:18])
		}
		if got := tf.EncodeEgress(EgressTagOriginal, 20, true, false); binary.BigEndian.Uint16(got[12:14]) != 0x0800 {
			t.Fatalf("EgressTagOriginal untag: hdr=%x", got[:16])
		}
		// KeepFormat preserves tag presence with classified VID.
		if got := tf.EncodeEgress(EgressTagKeepFormat, 20, true, false); binary.BigEndian.Uint16(got[12:14]) != 0x8100 || binary.BigEndian.Uint16(got[14:16]) != 0x4014 {
			t.Fatalf("EgressTagKeepFormat tagged: hdr=%x", got[:18])
		}
		// Priority emits VID 0 preserving PCP/DEI.
		if got := tf.EncodeEgress(EgressTagPriority, 20, true, false); binary.BigEndian.Uint16(got[12:14]) != 0x8100 || binary.BigEndian.Uint16(got[14:16]) != 0x4000 {
			t.Fatalf("EgressTagPriority: hdr=%x", got[:18])
		}
		// RealKeepFormat and keep=true clone raw frame unmodified.
		if got := tf.EncodeEgress(EgressTagRealKeepFormat, 20, true, false); !bytes.Equal(got, rawTagged) {
			t.Fatalf("EgressTagRealKeepFormat did not clone raw frame")
		}
		if got := tf.EncodeEgress(EgressTagOriginal, 20, true, true); !bytes.Equal(got, rawTagged) {
			t.Fatalf("keep=true did not clone raw frame")
		}

		// Untagged frame with KeepFormat stays untagged.
		rawUntagged := make([]byte, 20)
		copy(rawUntagged[0:6], dst[:])
		copy(rawUntagged[6:12], src[:])
		binary.BigEndian.PutUint16(rawUntagged[12:14], 0x0800)
		uf, ok := ParseFrame(rawUntagged)
		if !ok {
			t.Fatal("ParseFrame(rawUntagged) failed")
		}
		if got := uf.EncodeEgress(EgressTagKeepFormat, 20, false, false); len(got) != 60 || binary.BigEndian.Uint16(got[12:14]) != 0x0800 {
			t.Fatalf("EgressTagKeepFormat untagged: len=%d hdr=%x", len(got), got[:16])
		}
		if got := uf.EncodeEgress(EgressTagRealKeepFormat, 20, false, false); len(got) != 60 || !bytes.Equal(got[:20], rawUntagged) {
			t.Fatalf("EgressTagRealKeepFormat short frame not padded to 60B: len=%d", len(got))
		}
		if got := uf.EncodeEgress(EgressTagOriginal, 20, true, true); len(got) != 60 || !bytes.Equal(got[:20], rawUntagged) {
			t.Fatalf("keep=true short frame not padded to 60B: len=%d", len(got))
		}
	})
}
