package testfw

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestManifestAndReadmeConsistency(t *testing.T) {
	manifest, err := Manifest()
	if err != nil {
		t.Fatalf("Manifest(): %v", err)
	}

	var ciNames, localNames []string
	for name, entry := range manifest {
		if entry.CIRequired {
			ciNames = append(ciNames, name)
		} else {
			localNames = append(localNames, name)
		}
	}
	if len(localNames) != 0 {
		t.Fatalf("local-only fixture count = %d (%v), want 0 (all fixtures must be in firmwares.txt)", len(localNames), localNames)
	}

	root, err := repoRoot()
	if err != nil {
		t.Fatalf("repoRoot(): %v", err)
	}
	manifestTxtRaw, err := os.ReadFile(filepath.Join(root, "firmwares", "firmwares.txt"))
	if err != nil {
		t.Fatalf("read firmwares/firmwares.txt: %v", err)
	}
	wantCI := 0
	for line := range strings.SplitSeq(string(manifestTxtRaw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		wantCI++
	}
	if len(ciNames) != wantCI {
		t.Fatalf("CIRequired manifest count = %d, want %d (non-comment lines in firmwares.txt)", len(ciNames), wantCI)
	}

	readmeRaw, err := os.ReadFile(filepath.Join(root, "firmwares", "README.md"))
	if err != nil {
		t.Fatalf("read firmwares/README.md: %v", err)
	}

	rowBinRe := regexp.MustCompile(`^\|\s*` + "`" + `([^` + "`" + `]+\.bin)` + "`")
	readmeBins := make(map[string]bool)
	for line := range strings.SplitSeq(string(readmeRaw), "\n") {
		m := rowBinRe.FindStringSubmatch(strings.TrimSpace(line))
		if m != nil {
			readmeBins[m[1]] = true
		}
	}

	ciSet := make(map[string]bool, len(ciNames))
	for _, name := range ciNames {
		ciSet[name] = true
	}
	if !maps.Equal(readmeBins, ciSet) {
		t.Fatalf("firmwares/README.md table entries %v != firmwares.txt CIRequired entries %v", readmeBins, ciSet)
	}
}

func TestVerifyPresentFirmwares(t *testing.T) {
	manifest, err := Manifest()
	if err != nil {
		t.Fatalf("Manifest(): %v", err)
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatalf("repoRoot(): %v", err)
	}

	for name := range manifest {
		p := filepath.Join(root, "firmwares", name)
		if !Available(p) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			Require(t, p)
		})
	}
}

type recordingTB struct {
	testing.TB
	fatal   bool
	skipped bool
	msg     string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.fatal = true
	r.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *recordingTB) Skipf(format string, args ...any) {
	r.skipped = true
	r.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func runRequireProbe(t *testing.T, path string, ci bool) (fatal, skipped bool, msg string) {
	t.Helper()
	rec := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		requireWithEnv(rec, path, ci)
	}()
	<-done
	return rec.fatal, rec.skipped, rec.msg
}

func TestRequireEnforcement(t *testing.T) {
	tmp := t.TempDir()

	t.Run("unpinned filename fails", func(t *testing.T) {
		p := filepath.Join(tmp, "unknown.bin")
		fatal, skipped, msg := runRequireProbe(t, p, false)
		if !fatal || skipped || !strings.Contains(msg, "no pinned SHA-256") {
			t.Fatalf("got fatal=%v skipped=%v msg=%q, want fatal unpinned error", fatal, skipped, msg)
		}
	})

	t.Run("corrupted bytes fail with sha256 mismatch", func(t *testing.T) {
		p := filepath.Join(tmp, "SWTG118AS-v1.0-unmanaged.bin")
		if err := os.WriteFile(p, []byte("corrupted"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		fatal, skipped, msg := runRequireProbe(t, p, false)
		if !fatal || skipped || !strings.Contains(msg, "SHA-256 mismatch") {
			t.Fatalf("got fatal=%v skipped=%v msg=%q, want SHA-256 mismatch fatal", fatal, skipped, msg)
		}
	})

	t.Run("missing CIRequired image skips locally and fails in CI", func(t *testing.T) {
		p := filepath.Join(tmp, "SWTG118AS-v2.0.bin")
		fatalLocal, skippedLocal, _ := runRequireProbe(t, p, false)
		if fatalLocal || !skippedLocal {
			t.Fatalf("local missing: fatal=%v skipped=%v, want skip", fatalLocal, skippedLocal)
		}
		fatalCI, skippedCI, msgCI := runRequireProbe(t, p, true)
		if !fatalCI || skippedCI || !strings.Contains(msgCI, "required CI firmware image") {
			t.Fatalf("CI missing: fatal=%v skipped=%v msg=%q, want fatal", fatalCI, skippedCI, msgCI)
		}
	})

	t.Run("missing TP-Link fixture skips locally and fails in CI", func(t *testing.T) {
		p := filepath.Join(tmp, "TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin")
		fatalLocal, skippedLocal, _ := runRequireProbe(t, p, false)
		if fatalLocal || !skippedLocal {
			t.Fatalf("local missing: fatal=%v skipped=%v, want skip", fatalLocal, skippedLocal)
		}
		fatalCI, skippedCI, msgCI := runRequireProbe(t, p, true)
		if !fatalCI || skippedCI || !strings.Contains(msgCI, "required CI firmware image") {
			t.Fatalf("CI missing: fatal=%v skipped=%v msg=%q, want fatal", fatalCI, skippedCI, msgCI)
		}
	})
}
