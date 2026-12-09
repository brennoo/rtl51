// Package testfw resolves reference firmware images for tests and enforces their pinned SHA-256 digests.
// The images aren't part of the repository; see firmwares/firmwares.txt.
package testfw

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Entry describes a reference firmware image with a pinned SHA-256 digest.
type Entry struct {
	Name       string
	URL        string
	SHA256     string
	CIRequired bool
}

var pinnedLocalFixtures = []Entry{
	{
		Name:   "TL-SG108E_V5_Flash.bin",
		SHA256: "51cf01622104768faad5925cca5ffca48ec51669e5f667756ea614870ef03443",
	},
	{
		Name:   "SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
		SHA256: "484f9bdcc159c61f594be7d01a25164e516200b14b2414e7da32f434ca9102e2",
	},
	{
		Name:   "TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
		SHA256: "98994cca956273d1243e7bbc07b5d04274b3338f1f1f28d351352ad95956ed55",
	},
	{
		Name:   "TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
		SHA256: "89526227218c5556add3a053e53f2d61237dab883e3df9b58fdb270099391e8b",
	},
	{
		Name:   "TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
		SHA256: "abdb582bab431c7497dc801d13799e9801ac0344bdf639968ba19f73c1a9ee03",
	},
}

func repoRoot() (string, error) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("resolve caller path for internal/testfw")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..")), nil
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

var loadManifest = sync.OnceValues(func() (map[string]Entry, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(root, "firmwares", "firmwares.txt")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestPath, err)
	}

	out := make(map[string]Entry)
	lineNo := 0
	for rawLine := range strings.SplitSeq(string(raw), "\n") {
		lineNo++
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) != 3 {
			return nil, fmt.Errorf("%s:%d: expected 3 comma-separated fields, got %d", manifestPath, lineNo, len(parts))
		}
		url := strings.TrimSpace(parts[0])
		name := strings.TrimSpace(parts[1])
		sha := strings.TrimSpace(parts[2])
		if url == "" || name == "" || !isLowerHex64(sha) {
			return nil, fmt.Errorf("%s:%d: invalid entry (url=%q name=%q sha=%q)", manifestPath, lineNo, url, name, sha)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate entry %q", manifestPath, lineNo, name)
		}
		out[name] = Entry{
			Name:       name,
			URL:        url,
			SHA256:     sha,
			CIRequired: true,
		}
	}

	for _, e := range pinnedLocalFixtures {
		if e.Name == "" || !isLowerHex64(e.SHA256) {
			return nil, fmt.Errorf("invalid local fixture entry (name=%q sha=%q)", e.Name, e.SHA256)
		}
		if _, dup := out[e.Name]; dup {
			return nil, fmt.Errorf("local fixture %q duplicates an entry in %s", e.Name, manifestPath)
		}
		out[e.Name] = e
	}
	return out, nil
})

// Manifest returns a copy of the pinned reference firmware manifest keyed by filename.
func Manifest() (map[string]Entry, error) {
	m, err := loadManifest()
	if err != nil {
		return nil, err
	}
	return maps.Clone(m), nil
}

type cacheKey struct {
	absPath string
	size    int64
	modNano int64
}

var hashCache sync.Map // map[cacheKey]string

func fileSHA256(path string, fi os.FileInfo) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	key := cacheKey{
		absPath: abs,
		size:    fi.Size(),
		modNano: fi.ModTime().UnixNano(),
	}
	if cached, ok := hashCache.Load(key); ok {
		return cached.(string), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	hashCache.Store(key, sum)
	return sum, nil
}

// Require verifies that path is a pinned reference image and that its SHA-256 matches.
// Missing images skip locally, fail in CI when CIRequired is true, and unpinned or mismatched images always fail.
func Require(t testing.TB, path string) {
	t.Helper()
	requireWithEnv(t, path, os.Getenv("CI") == "true")
}

func requireWithEnv(t testing.TB, path string, ci bool) {
	t.Helper()
	manifest, err := loadManifest()
	if err != nil {
		t.Fatalf("load firmware manifest: %v", err)
	}

	base := filepath.Base(path)
	entry, ok := manifest[base]
	if !ok {
		t.Fatalf("firmware image %s (%q) has no pinned SHA-256 in firmwares/firmwares.txt or internal/testfw", path, base)
	}

	fi, err := os.Stat(path)
	if err != nil {
		if ci && entry.CIRequired {
			t.Fatalf("required CI firmware image %s not available: %v", path, err)
		}
		t.Skipf("firmware image %s not available (see firmwares/firmwares.txt): %v", path, err)
	}

	gotHex, err := fileSHA256(path, fi)
	if err != nil {
		t.Fatalf("hash firmware image %s: %v", path, err)
	}
	if gotHex != entry.SHA256 {
		t.Fatalf("firmware image %s SHA-256 mismatch: got %s, want %s", path, gotHex, entry.SHA256)
	}
}

// Available reports whether the firmware image at path exists.
func Available(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
