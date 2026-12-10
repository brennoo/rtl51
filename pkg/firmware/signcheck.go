package firmware

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"sync"
)

const (
	publicKeyBlobBase64Len = 200
	publicKeyBlobRawLen    = 148
	rsa1MagicLE            = 0x31415352 // "RSA1" in little-endian Microsoft PUBLICKEYBLOB
	signCheckKeyBits       = 1024
	signCheckKeyBytes      = signCheckKeyBits / 8
	signCheckPubExp        = 65537
)

type sha256DRBG struct {
	seed    [32]byte
	counter uint64
}

func newSHA256DRBG(label string) *sha256DRBG {
	return &sha256DRBG{seed: sha256.Sum256([]byte(label))}
}

func (d *sha256DRBG) next512BitPrime() *big.Int {
	var blkIn [40]byte
	copy(blkIn[:32], d.seed[:])
	var candBytes [64]byte
	one := big.NewInt(1)
	exp := big.NewInt(signCheckPubExp)
	var pm1, gcd big.Int

	for {
		for off := 0; off < len(candBytes); off += 32 {
			binary.LittleEndian.PutUint64(blkIn[32:], d.counter)
			d.counter++
			sum := sha256.Sum256(blkIn[:])
			copy(candBytes[off:off+32], sum[:])
		}
		// Setting top two bits on both 512-bit factors guarantees N = p*q has bit 1023 == 1 (MSB >= 0x80).
		candBytes[0] |= 0xC0
		candBytes[len(candBytes)-1] |= 0x01
		p := new(big.Int).SetBytes(candBytes[:])
		if !p.ProbablyPrime(20) {
			continue
		}
		pm1.Sub(p, one)
		if gcd.GCD(nil, nil, exp, &pm1); gcd.Cmp(one) == 0 {
			return p
		}
	}
}

func deriveSignCheckKey(label string) (*rsa.PrivateKey, error) {
	drbg := newSHA256DRBG(label)
	p := drbg.next512BitPrime()
	var q *big.Int
	for {
		q = drbg.next512BitPrime()
		if q.Cmp(p) != 0 {
			break
		}
	}
	n := new(big.Int).Mul(p, q)
	one := big.NewInt(1)
	p1 := new(big.Int).Sub(p, one)
	q1 := new(big.Int).Sub(q, one)
	phi := new(big.Int).Mul(p1, q1)
	d := new(big.Int).ModInverse(big.NewInt(signCheckPubExp), phi)

	priv := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: signCheckPubExp},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	priv.Precompute()
	if err := priv.Validate(); err != nil {
		return nil, fmt.Errorf("invalid deterministic SignCheck key: %w", err)
	}
	mod := priv.N.Bytes()
	if priv.N.BitLen() != signCheckKeyBits || len(mod) != signCheckKeyBytes || mod[0] < 0x80 {
		return nil, fmt.Errorf("SignCheck key invariant violated: bits=%d len=%d msb=0x%02x", priv.N.BitLen(), len(mod), mod[0])
	}
	return priv, nil
}

var emulatorSignCheckKey = sync.OnceValue(func() *rsa.PrivateKey {
	priv, err := deriveSignCheckKey("rtl51-emulator-signcheck-rsa1024-v1")
	if err != nil {
		panic(err)
	}
	return priv
})

func decodePublicKeyBlob(b64 []byte) (raw [publicKeyBlobRawLen]byte, pub *rsa.PublicKey, ok bool) {
	if len(b64) != publicKeyBlobBase64Len ||
		b64[198] != '=' || b64[199] != '=' ||
		!bytes.Equal(b64[11:21], []byte("SU0ExAAQAA")) {
		return raw, nil, false
	}
	var decoded [150]byte // base64.StdEncoding.DecodedLen(publicKeyBlobBase64Len)
	nDecoded, err := base64.StdEncoding.Decode(decoded[:], b64)
	if err != nil || nDecoded != publicKeyBlobRawLen {
		return raw, nil, false
	}
	copy(raw[:], decoded[:publicKeyBlobRawLen])

	if raw[0] != 0x06 || raw[1] != 0x02 || raw[2] != 0x00 || raw[3] != 0x00 {
		return raw, nil, false
	}
	if binary.LittleEndian.Uint32(raw[8:12]) != rsa1MagicLE {
		return raw, nil, false
	}
	if binary.LittleEndian.Uint32(raw[12:16]) != signCheckKeyBits {
		return raw, nil, false
	}
	pubExp := binary.LittleEndian.Uint32(raw[16:20])
	if pubExp <= 1 || pubExp&1 == 0 {
		return raw, nil, false
	}
	modBE := slices.Clone(raw[20:publicKeyBlobRawLen])
	slices.Reverse(modBE)
	n := new(big.Int).SetBytes(modBE)
	if n.Sign() <= 0 {
		return raw, nil, false
	}
	return raw, &rsa.PublicKey{N: n, E: int(pubExp)}, true
}

func encodePublicKeyBlob(blobHeader [8]byte, pub *rsa.PublicKey) ([publicKeyBlobBase64Len]byte, error) {
	var out [publicKeyBlobBase64Len]byte
	if pub == nil || pub.N == nil || pub.N.BitLen() != signCheckKeyBits {
		return out, fmt.Errorf("SignCheck key must be %d-bit", signCheckKeyBits)
	}
	modBE := pub.N.Bytes()
	if len(modBE) != signCheckKeyBytes || modBE[0] < 0x80 {
		return out, fmt.Errorf("SignCheck modulus MSB must be >= 0x80 (got len=%d msb=0x%02x)", len(modBE), modBE[0])
	}

	var raw [publicKeyBlobRawLen]byte
	copy(raw[0:8], blobHeader[:])
	binary.LittleEndian.PutUint32(raw[8:12], rsa1MagicLE)
	binary.LittleEndian.PutUint32(raw[12:16], signCheckKeyBits)
	binary.LittleEndian.PutUint32(raw[16:20], uint32(pub.E))
	modLE := slices.Clone(modBE)
	slices.Reverse(modLE)
	copy(raw[20:publicKeyBlobRawLen], modLE)

	base64.StdEncoding.Encode(out[:], raw[:])
	return out, nil
}

type embeddedPublicKeyBlob struct {
	offset     int
	blobHeader [8]byte
	pub        *rsa.PublicKey
}

func findPublicKeyBlobs(data []byte) []embeddedPublicKeyBlob {
	prefix := []byte("BgIA")
	var found []embeddedPublicKeyBlob
	for pos := 0; pos+publicKeyBlobBase64Len <= len(data); {
		before, _, ok := bytes.Cut(data[pos:], prefix)
		if !ok {
			break
		}
		idx := pos + len(before)
		if idx+publicKeyBlobBase64Len > len(data) {
			break
		}
		if raw, pub, valid := decodePublicKeyBlob(data[idx : idx+publicKeyBlobBase64Len]); valid {
			found = append(found, embeddedPublicKeyBlob{
				offset:     idx,
				blobHeader: [8]byte(raw[:8]),
				pub:        pub,
			})
			pos = idx + publicKeyBlobBase64Len
		} else {
			pos = idx + len(prefix)
		}
	}
	return found
}

func signCheckUIDBuf(uid [8]byte) [8]byte {
	u64 := binary.BigEndian.Uint64(uid[:])
	var uidBuf [8]byte
	binary.BigEndian.PutUint32(uidBuf[0:4], uint32(u64>>32))
	binary.BigEndian.PutUint32(uidBuf[4:8], uint32(u64>>26))
	return uidBuf
}

func verifySignCheckSignature(pub *rsa.PublicKey, uid [8]byte, sigLE []byte) bool {
	if pub == nil || len(sigLE) != signCheckKeyBytes {
		return false
	}
	sigBE := slices.Clone(sigLE)
	slices.Reverse(sigBE)
	uidBuf := signCheckUIDBuf(uid)
	digest := sha1.Sum(uidBuf[:])
	return rsa.VerifyPKCS1v15(pub, crypto.SHA1, digest[:], sigBE) == nil
}

func signSignCheckUID(priv *rsa.PrivateKey, uid [8]byte) ([signCheckKeyBytes]byte, error) {
	var sigLE [signCheckKeyBytes]byte
	uidBuf := signCheckUIDBuf(uid)
	digest := sha1.Sum(uidBuf[:])
	sigBE, err := rsa.SignPKCS1v15(nil, priv, crypto.SHA1, digest[:])
	if err != nil {
		return sigLE, err
	}
	if len(sigBE) != signCheckKeyBytes {
		return sigLE, fmt.Errorf("unexpected RSA signature length %d", len(sigBE))
	}
	copy(sigLE[:], sigBE)
	slices.Reverse(sigLE[:])
	return sigLE, nil
}

func (tplinkProfile) ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error) {
	img := defaultFlashImage(raw)
	if err := provisionOTP(&img, info.OTPAlgo); err != nil {
		return FlashImage{}, err
	}
	if len(img.Data) < tplinkSignOffset+tplinkSignLength {
		return img, nil
	}
	blobs := findPublicKeyBlobs(img.Data)
	if len(blobs) == 0 {
		return img, nil
	}
	if verifySignCheckSignature(blobs[0].pub, img.UID, img.Data[tplinkSignOffset:tplinkSignOffset+tplinkSignLength]) {
		return img, nil
	}

	priv := emulatorSignCheckKey()
	for _, b := range blobs {
		enc, err := encodePublicKeyBlob(b.blobHeader, &priv.PublicKey)
		if err != nil {
			return FlashImage{}, err
		}
		copy(img.Data[b.offset:b.offset+publicKeyBlobBase64Len], enc[:])
	}
	sigLE, err := signSignCheckUID(priv, img.UID)
	if err != nil {
		return FlashImage{}, err
	}
	copy(img.Data[tplinkSignOffset:tplinkSignOffset+tplinkSignLength], sigLE[:])

	if container, hdr, err := resolveContainer(img.Data); err == nil && hdr != nil {
		if _, err := updateChecksumInPlace(img.Data, container, *hdr); err != nil {
			return FlashImage{}, err
		}
	}
	return img, nil
}
