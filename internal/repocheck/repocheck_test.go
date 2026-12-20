package repocheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/compatgen"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/machine"
)

const modulePrefix = "github.com/brennoo/rtl51/"

func repoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func isNonTestGoFile(name string) bool {
	return strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
}

func collectNonTestGoFiles(t *testing.T, dir string, recursive bool) []string {
	t.Helper()
	if !recursive {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatalf("readdir %s: %v", dir, err)
		}
		var files []string
		for _, entry := range entries {
			if !entry.IsDir() && isNonTestGoFile(entry.Name()) {
				files = append(files, filepath.Join(dir, entry.Name()))
			}
		}
		return files
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("stat %s: %v", dir, err)
	}
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && isNonTestGoFile(d.Name()) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return files
}

func nonTestGoFiles(t *testing.T, dir string) []string {
	t.Helper()
	return collectNonTestGoFiles(t, dir, true)
}

func packageImports(t *testing.T, dir string) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	out := make(map[string][]string)
	for _, path := range collectNonTestGoFiles(t, dir, false) {
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports %s: %v", path, err)
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, path, err)
			}
			out[p] = append(out[p], path)
		}
	}
	return out
}

func checkMarkdownRelativeLinks(t *testing.T, mdPath string) {
	t.Helper()
	base := filepath.Base(mdPath)
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read %s: %v", mdPath, err)
	}
	mdLinkRe := regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	inlineCodeRe := regexp.MustCompile("`[^`]*`")

	inFence := false
	lineNo := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		lineNo++
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}

		cleaned := inlineCodeRe.ReplaceAllString(line, "")
		for _, m := range mdLinkRe.FindAllStringSubmatch(cleaned, -1) {
			target := strings.TrimSpace(m[1])
			if target == "" ||
				strings.HasPrefix(target, "http://") ||
				strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") ||
				strings.HasPrefix(target, "#") {
				continue
			}
			if pathOnly, _, ok := strings.Cut(target, " "); ok {
				target = pathOnly
			}
			filePart, _, _ := strings.Cut(target, "#")
			if filePart == "" {
				continue
			}
			resolved := filepath.Join(filepath.Dir(mdPath), filePart)
			if _, err := os.Stat(resolved); err != nil {
				t.Errorf("%s:%d: broken relative link %q (resolved %s): %v", base, lineNo, target, resolved, err)
			}
		}
	}
}

func TestReferenceDocsLinksAndIndex(t *testing.T) {
	root := repoRoot(t)
	refDir := filepath.Join(root, "docs", "reference")
	readmePath := filepath.Join(refDir, "README.md")
	readmeRaw, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	readmeText := string(readmeRaw)

	mdFiles, err := filepath.Glob(filepath.Join(refDir, "*.md"))
	if err != nil {
		t.Fatalf("glob docs/reference/*.md: %v", err)
	}
	if len(mdFiles) == 0 {
		t.Fatal("no markdown files found in docs/reference")
	}

	for _, mdPath := range mdFiles {
		base := filepath.Base(mdPath)
		if base != "README.md" && !strings.Contains(readmeText, base) {
			t.Errorf("%s is not indexed in docs/reference/README.md", base)
		}
		checkMarkdownRelativeLinks(t, mdPath)
	}

	rootReadmePath := filepath.Join(root, "README.md")
	rootReadmeRaw, err := os.ReadFile(rootReadmePath)
	if err != nil {
		t.Fatalf("read %s: %v", rootReadmePath, err)
	}
	if !strings.Contains(string(rootReadmeRaw), "docs/compatibility.md") {
		t.Errorf("README.md does not link to docs/compatibility.md")
	}
	checkMarkdownRelativeLinks(t, rootReadmePath)
}

func TestPackageImportDAG(t *testing.T) {
	root := repoRoot(t)

	allowedByPkg := map[string]map[string]bool{
		"pkg/mcs51":       {},
		"pkg/chip":        {},
		"pkg/chip/regmap": {},
		"pkg/board": {
			"pkg/chip": true,
		},
		"pkg/firmware": {
			"pkg/mcs51": true,
			"pkg/chip":  true,
			"pkg/board": true,
		},
		"pkg/soc": {
			"pkg/mcs51": true,
			"pkg/chip":  true,
			"pkg/board": true,
		},
		"pkg/netbridge": {
			"pkg/soc": true,
		},
		"pkg/fabric": {
			"pkg/mcs51": true,
			"pkg/chip":  true,
			"pkg/soc":   true,
		},
		"pkg/fabric/rtl837x": {
			"pkg/mcs51":       true,
			"pkg/chip":        true,
			"pkg/chip/regmap": true,
			"pkg/soc":         true,
			"pkg/fabric":      true,
		},
		"pkg/fabric/rtl8367": {
			"pkg/mcs51":       true,
			"pkg/chip":        true,
			"pkg/chip/regmap": true,
			"pkg/soc":         true,
			"pkg/fabric":      true,
		},
		"pkg/machine": {
			"pkg/mcs51":          true,
			"pkg/chip":           true,
			"pkg/board":          true,
			"pkg/firmware":       true,
			"pkg/soc":            true,
			"pkg/fabric":         true,
			"pkg/fabric/rtl837x": true,
			"pkg/fabric/rtl8367": true,
		},
		"internal/compatgen": {
			"pkg/chip":     true,
			"pkg/board":    true,
			"pkg/firmware": true,
		},
		"internal/compatgen/cmd/compatgen": {
			"internal/compatgen": true,
		},
		"internal/conformance/soc": {
			"pkg/soc":       true,
			"pkg/board":     true,
			"pkg/netbridge": true,
		},
		"internal/conformance/fabric": {
			"pkg/fabric": true,
			"pkg/soc":    true,
			"pkg/chip":   true,
		},
		"internal/testfw": {},
		"cmd/rtl51": {
			"pkg/chip":      true,
			"pkg/board":     true,
			"pkg/firmware":  true,
			"pkg/soc":       true,
			"pkg/netbridge": true,
			"pkg/machine":   true,
		},
	}

	discovered := make(map[string]bool)
	for _, top := range []string{"cmd", "pkg", "internal"} {
		topDir := filepath.Join(root, top)
		if _, err := os.Stat(topDir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(topDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "internal/repocheck" {
				return filepath.SkipDir
			}
			if len(collectNonTestGoFiles(t, path, false)) > 0 {
				discovered[rel] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", top, err)
		}
	}

	for pkgRel := range discovered {
		allowed, ok := allowedByPkg[pkgRel]
		if !ok {
			t.Errorf("package %s is missing from allowedByPkg in TestPackageImportDAG", pkgRel)
			continue
		}
		dir := filepath.Join(root, pkgRel)
		for imp, files := range packageImports(t, dir) {
			rel, ok := strings.CutPrefix(imp, modulePrefix)
			if !ok {
				continue
			}
			if !allowed[rel] {
				t.Errorf("%s has disallowed internal import %s (found in %v)", pkgRel, rel, files)
			}
		}
	}

	for pkgRel := range allowedByPkg {
		if !discovered[pkgRel] {
			t.Errorf("allowedByPkg lists %s which no longer contains non-test Go files on disk", pkgRel)
		}
	}
}

func TestNoGlobalInitRegistries(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	dirs := []string{
		"cmd",
		"internal/compatgen",
		"internal/conformance",
		"internal/testfw",
		"pkg/chip",
		"pkg/board",
		"pkg/firmware",
		"pkg/mcs51",
		"pkg/soc",
		"pkg/netbridge",
		"pkg/fabric",
		"pkg/machine",
	}
	for _, rel := range dirs {
		for _, path := range nonTestGoFiles(t, filepath.Join(root, rel)) {
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && fn.Recv == nil && fn.Name.Name == "init" {
					t.Errorf("%s defines forbidden func init()", path)
				}
			}
		}
	}
}

func countInterfaceMethods(ifaces map[string]*ast.InterfaceType, name string, visiting map[string]bool) int {
	iface, ok := ifaces[name]
	if !ok || visiting[name] {
		return 0
	}
	visiting[name] = true
	defer delete(visiting, name)

	count := 0
	for _, field := range iface.Methods.List {
		if len(field.Names) > 0 {
			count += len(field.Names)
			continue
		}
		if ident, ok := field.Type.(*ast.Ident); ok {
			count += countInterfaceMethods(ifaces, ident.Name, visiting)
		} else {
			count++
		}
	}
	return count
}

func parsePackageInterfaces(t *testing.T, dir string) map[string]*ast.InterfaceType {
	t.Helper()
	fset := token.NewFileSet()
	ifaces := make(map[string]*ast.InterfaceType)
	for _, path := range nonTestGoFiles(t, dir) {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if it, ok := ts.Type.(*ast.InterfaceType); ok && ast.IsExported(ts.Name.Name) {
					ifaces[ts.Name.Name] = it
				}
			}
		}
	}
	return ifaces
}

func TestInterfaceMethodBudgets(t *testing.T) {
	root := repoRoot(t)

	fwIfaces := parsePackageInterfaces(t, filepath.Join(root, "pkg", "firmware"))
	for name := range fwIfaces {
		n := countInterfaceMethods(fwIfaces, name, make(map[string]bool))
		maxMethods := 2
		if name == "Profile" {
			maxMethods = 4
		}
		if n > maxMethods {
			t.Errorf("pkg/firmware.%s has %d methods, budget is <= %d", name, n, maxMethods)
		}
	}

	if _, err := os.Stat(filepath.Join(root, "pkg", "soc", "soc.go")); err == nil {
		socIfaces := parsePackageInterfaces(t, filepath.Join(root, "pkg", "soc"))
		socBudgets := map[string]int{
			"PortIO":              4,
			"SerialConsole":       2,
			"FlashExporter":       2,
			"PcapCapturer":        3,
			"Stepper":             4,
			"NetHost":             8,
			"Traceable":           2,
			"UnsupportedReporter": 2,
		}
		for name, maxMethods := range socBudgets {
			if _, ok := socIfaces[name]; !ok {
				t.Errorf("pkg/soc/soc.go missing expected interface %s", name)
				continue
			}
			if n := countInterfaceMethods(socIfaces, name, make(map[string]bool)); n > maxMethods {
				t.Errorf("pkg/soc.%s has %d methods, budget is <= %d", name, n, maxMethods)
			}
		}
	}
}

var forbiddenVendorInts = map[uint64]bool{
	0x23792379: true,
	0x23892389: true,
	0x23532353: true,
	0x1FC000:   true,
	0x1FC026:   true,
	0x1FC028:   true,
	0x1FC0A5:   true,
	0x1FC0A6:   true,
	0x1FD000:   true,
	0x1FD040:   true,
	0x1FD080:   true,
	0x1FD0BF:   true,
	0x1FD0C0:   true,
	0x1FE000:   true,
	0x1FE005:   true,
	0x1FF000:   true,
	0x1FF005:   true,
	0x12341000: true,
	0x31415352: true,
	0x50451000: true,
	0x332256FF: true,
	0x0477CC16: true,
	0x04889A82: true,
	0x03D09468: true,
	0x041DC260: true,
	0x04516487: true,
	0x037BF5AD: true,
}

var forbiddenVendorStrings = []string{
	"Hs2021cfgmg",
	"Switch321",
	"Lx+2035&asp",
	"PUBLICKEYBLOB",
	"RSA1",
	"BgIA",
	"TL-SG105E",
	"TL-SG108E",
	"TL-SG108PE",
	"SG108PE",
}

var forbiddenFirmwareSelectors = map[string]bool{
	"OTPAlgo":             true,
	"OTPAlgoNone":         true,
	"OTPAlgoV1_1":         true,
	"OTPAlgoV1_2":         true,
	"OTPAlgoV2_1":         true,
	"OTPAlgoV2_2":         true,
	"GenerateOTP":         true,
	"DefaultUIDV1":        true,
	"DefaultUIDV2":        true,
	"ConfigMagic":         true,
	"ConfigMACOffset":     true,
	"ConfigWebDumbOffset": true,
	"ConfigFactoryOffset": true,
	"ConfigUserOffset":    true,
	"ConfigUserIPOffset":  true,
	"ConfigHSPSEOffset":   true,
}

func scanVendorPurityFile(fset *token.FileSet, f *ast.File) []string {
	fwAliases := map[string]bool{"firmware": true}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err == nil && p == modulePrefix+"pkg/firmware" {
			if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
				fwAliases[imp.Name.Name] = true
			}
		}
	}

	var violations []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BasicLit:
			pos := fset.Position(node.Pos())
			switch node.Kind {
			case token.INT:
				if v, err := strconv.ParseUint(node.Value, 0, 64); err == nil && forbiddenVendorInts[v] {
					violations = append(violations, fmt.Sprintf("%s:%d: forbidden vendor integer literal %s", pos.Filename, pos.Line, node.Value))
				}
			case token.STRING:
				if s, err := strconv.Unquote(node.Value); err == nil {
					for _, bad := range forbiddenVendorStrings {
						if strings.Contains(s, bad) {
							violations = append(violations, fmt.Sprintf("%s:%d: forbidden vendor string %q", pos.Filename, pos.Line, bad))
						}
					}
				}
			}
		case *ast.SelectorExpr:
			if ident, ok := node.X.(*ast.Ident); ok && fwAliases[ident.Name] && forbiddenFirmwareSelectors[node.Sel.Name] {
				pos := fset.Position(node.Pos())
				violations = append(violations, fmt.Sprintf("%s:%d: forbidden selector %s.%s", pos.Filename, pos.Line, ident.Name, node.Sel.Name))
			}
		}
		return true
	})
	return violations
}

func TestSiliconVendorPurity(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()

	checkDir := func(rel string) {
		t.Helper()
		for _, path := range nonTestGoFiles(t, filepath.Join(root, rel)) {
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, v := range scanVendorPurityFile(fset, f) {
				t.Error(v)
			}
		}
	}

	for _, rel := range []string{"pkg/chip", "pkg/board", "pkg/soc", "pkg/fabric"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			checkDir(rel)
		}
	}
}

func TestCompatibilityMatrixUpToDate(t *testing.T) {
	root := repoRoot(t)
	compatPath := filepath.Join(root, "docs", "compatibility.md")
	gotBytes, err := os.ReadFile(compatPath)
	if err != nil {
		t.Fatalf("read %s: %v (run `go generate ./internal/compatgen`)", compatPath, err)
	}
	want := compatgen.Render()
	if string(gotBytes) != want {
		t.Fatalf("docs/compatibility.md is out of date; run `go generate ./internal/compatgen`")
	}
	checkMarkdownRelativeLinks(t, compatPath)
}

func TestChipFamilyCoverage(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "pkg", "chip", "chip.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse pkg/chip/chip.go: %v", err)
	}

	var declared []chip.Family
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		var blockType string
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if vs.Type != nil {
				if id, ok := vs.Type.(*ast.Ident); ok {
					blockType = id.Name
				} else {
					blockType = ""
				}
			} else if len(vs.Values) > 0 {
				blockType = ""
			}
			if blockType != "Family" {
				continue
			}
			for i, name := range vs.Names {
				if name.Name == "FamilyUnknown" || !ast.IsExported(name.Name) || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquote Family const %s: %v", name.Name, err)
				}
				declared = append(declared, chip.Family(val))
			}
		}
	}
	if len(declared) == 0 {
		t.Fatal("discovered zero Family constants in pkg/chip/chip.go")
	}

	families := slices.Collect(chip.AllFamilies())
	for _, df := range declared {
		if !slices.Contains(families, df) {
			t.Errorf("chip.Family constant %q is missing from chip.AllFamilies()", df)
		}
	}
	for _, fam := range families {
		if !slices.Contains(declared, fam) {
			t.Errorf("chip.AllFamilies() returned undeclared family %q", fam)
		}
		spec, ok := chip.SpecForFamily(fam)
		if !ok {
			t.Errorf("chip.SpecForFamily(%q) returned false", fam)
			continue
		}
		for feat := range chip.AllFeatures() {
			c, exists := spec.Caps.Get(feat.ID)
			if !exists {
				t.Errorf("family %q missing feature %q in Spec.Caps", fam, feat.ID)
				continue
			}
			if !c.Status.Valid() {
				t.Errorf("family %q feature %q has invalid status %q", fam, feat.ID, c.Status)
			}
		}
		if desc, ok := machine.DescriptorForFamily(fam); !ok || desc.FabricCtor == nil {
			t.Errorf("machine.DescriptorForFamily(%q) missing or has nil FabricCtor", fam)
		}
	}
	for desc := range machine.FamilyDescriptors() {
		if !slices.Contains(declared, desc.Family) {
			t.Errorf("machine.FamilyDescriptors() returned undeclared family %q", desc.Family)
		}
	}
}

func TestCountInterfaceMethodsBudget(t *testing.T) {
	const snippet = `package sample
type PortIO interface {
	A()
	B()
	C()
	D()
}
type NetHost interface {
	PortIO
	E()
	F()
	G()
	H()
	I()
}
type BloatedNetHost interface {
	PortIO
	E()
	F()
	G()
	H()
	I()
	J()
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", snippet, 0)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	ifaces := make(map[string]*ast.InterfaceType)
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts := spec.(*ast.TypeSpec)
			ifaces[ts.Name.Name] = ts.Type.(*ast.InterfaceType)
		}
	}
	if got := countInterfaceMethods(ifaces, "NetHost", make(map[string]bool)); got != 9 {
		t.Fatalf("NetHost method count = %d, want 9", got)
	}
	if got := countInterfaceMethods(ifaces, "BloatedNetHost", make(map[string]bool)); got != 10 {
		t.Fatalf("BloatedNetHost method count = %d, want 10 (> 9 budget)", got)
	}
}

func TestSiliconVendorPurityScannerSelfTest(t *testing.T) {
	const snippet = `package sample
import fw "github.com/brennoo/rtl51/pkg/firmware"
const magic = 0x23792379
const sigOff = 0x1FC026
const modelOff = 0x1FD000
const hwVerOff = 0x1FD040
const rsaLE = 0x31415352
const pass = "Hs2021cfgmg"
const keyMagic = "RSA1"
const keyB64Prefix = "BgIA"
const tplinkModel = "TL-SG108E"
func f() {
	_, _ = fw.GenerateOTP(0, [8]byte{})
	_ = fw.ConfigMACOffset
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "sample.go", snippet, 0)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	got := strings.Join(scanVendorPurityFile(fset, f), "\n")
	for _, want := range []string{"0x23792379", "0x1FC026", "0x1FD000", "0x1FD040", "0x31415352", "Hs2021cfgmg", "RSA1", "BgIA", "TL-SG108E", "fw.GenerateOTP", "fw.ConfigMACOffset"} {
		if !strings.Contains(got, want) {
			t.Fatalf("scanner missed %q in:\n%s", want, got)
		}
	}
}
