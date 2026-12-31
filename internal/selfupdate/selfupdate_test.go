package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseTag(t *testing.T) {
	for raw, want := range map[string]string{
		"v0.2.2":         "v0.2.2",
		"0.2.2":          "v0.2.2",
		"v1.0.0":         "v1.0.0",
		"v0.3.0-rc.1":    "v0.3.0-rc.1",
		"v10.20.30":      "v10.20.30",
		"v0.2.0-alpha.0": "v0.2.0-alpha.0",
	} {
		v, err := ParseTag(raw)
		if err != nil || v.String() != want {
			t.Errorf("ParseTag(%q) = %v, %v; want %s", raw, v, err, want)
		}
	}
	for raw, wantErr := range map[string]string{
		"v0.1.9":         "legacy Python",
		"v0.0.1":         "unreleased snapshot",
		"0.0.0-rc.1":     "unreleased snapshot",
		"v01.2.3":        "invalid",
		"v0.02.3":        "invalid",
		"v0.2.03":        "invalid",
		"v0.3.0-rc.01":   "invalid",
		"v0.3.0-gamma.1": "invalid",
		"v0.3.0-rc":      "invalid",
		"v0.3.0-rc.1.2":  "invalid",
		"":               "invalid",
		"dev":            "invalid",
		"abc1234":        "invalid",
		"v1.2":           "invalid",
		"v1.2.3.4":       "invalid",
		"v+1.2.3":        "invalid",
		"vv1.2.3":        "invalid",
		"v1.2.3+meta":    "invalid",
	} {
		if _, err := ParseTag(raw); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("ParseTag(%q) error = %v, want %q", raw, err, wantErr)
		}
	}
}

func TestVersionCompare(t *testing.T) {
	ordered := []string{"v0.2.0-alpha.1", "v0.2.0-alpha.2", "v0.2.0-alpha.10", "v0.2.0-beta.0", "v0.2.0-rc.1", "v0.2.0", "v0.2.1", "v0.10.0", "v1.0.0-rc.1", "v1.0.0"}
	for i := range ordered {
		for j := range ordered {
			a, _ := ParseTag(ordered[i])
			b, _ := ParseTag(ordered[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Compare(b); got != want {
				t.Errorf("%s vs %s = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}

func writeExe(t *testing.T, dir string, rel string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestClassify(t *testing.T) {
	dir := t.TempDir()
	plain := writeExe(t, dir, "bin/elport")
	cask := writeExe(t, dir, "opt/homebrew/Caskroom/elport/0.2.2/elport")
	cellar := writeExe(t, dir, "home/linuxbrew/.linuxbrew/cellar/elport/elport")
	wingetUser := writeExe(t, dir, "AppData/Local/Microsoft/WinGet/Packages/youthesame.elport_Microsoft.Winget.Source_8wekyb3d8bbwe/elport.exe")
	wingetMachine := writeExe(t, dir, "Program Files/WinGet/Packages/youthesame.elport_Microsoft.Winget.Source_8wekyb3d8bbwe/elport.exe")

	cases := []struct {
		name, stamped, module, exe string
		manager, display           string
		comparable, replaceable    bool
	}{
		{"release", "0.2.2", "", plain, "", "v0.2.2", true, true},
		{"homebrew cask", "0.2.2", "", cask, "Homebrew", "v0.2.2", true, false},
		{"homebrew cellar", "0.2.2", "", cellar, "Homebrew", "v0.2.2", true, false},
		{"winget user", "0.2.2", "", wingetUser, "WinGet", "v0.2.2", true, false},
		{"winget machine", "0.2.2", "", wingetMachine, "WinGet", "v0.2.2", true, false},
		{"nix release", "abc1234", "", "/nix/store/abc-elport/bin/elport", "Nix", "abc1234", false, false},
		{"go install", "", "v0.2.2", plain, "go install", "v0.2.2", true, false},
		{"go install pseudo", "", "v0.0.0-20260101000000-abcdef123456", plain, "go install", "v0.0.0-20260101000000-abcdef123456", false, false},
		{"devel", "", "(devel)", plain, "", "dev", false, false},
		{"unstamped", "", "", plain, "", "dev", false, false},
		{"dev", "dev", "", plain, "", "dev", false, false},
		{"snapshot", "0.0.0-snapshot.abc1234", "", plain, "", "0.0.0-snapshot.abc1234", false, false},
		{"missing exe", "0.2.2", "", filepath.Join(dir, "nope"), "", "v0.2.2", true, false},
		{"directory exe", "0.2.2", "", dir, "", "v0.2.2", true, false},
		{"empty exe", "0.2.2", "", "", "", "v0.2.2", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := Classify(tc.stamped, tc.module, tc.exe)
			if inst.Manager != tc.manager || inst.Display != tc.display || inst.Comparable != tc.comparable || (inst.Refusal == nil) != tc.replaceable {
				t.Fatalf("Classify = %+v", inst)
			}
			if tc.manager != "" && !strings.Contains(inst.Refusal.Error(), inst.Advice) {
				t.Fatalf("refusal %q lacks advice %q", inst.Refusal, inst.Advice)
			}
		})
	}

	link := filepath.Join(dir, "link")
	if err := os.Symlink(cask, link); err == nil {
		if inst := Classify("0.2.2", "", link); inst.Manager != "Homebrew" {
			t.Fatalf("symlink into Caskroom not resolved: %+v", inst)
		}
	}
}

func sumLine(data []byte, name string) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:]) + "  " + name + "\n"
}

func TestChecksumFor(t *testing.T) {
	good := sumLine([]byte("a"), "elport_0.3.0_linux_amd64.tar.gz") + sumLine([]byte("b"), "elport_0.3.0_darwin_arm64.tar.gz")
	sum, err := checksumFor([]byte(good), "elport_0.3.0_darwin_arm64.tar.gz")
	want := sha256.Sum256([]byte("b"))
	if err != nil || !bytes.Equal(sum, want[:]) {
		t.Fatalf("checksumFor = %x, %v", sum, err)
	}
	for name, tc := range map[string]struct{ sums, want string }{
		"missing":   {good, "no entry"},
		"duplicate": {good + sumLine([]byte("c"), "elport_0.3.0_windows_amd64.zip") + sumLine([]byte("c"), "elport_0.3.0_windows_amd64.zip"), "more than once"},
		"short":     {"abcd  elport_0.3.0_windows_amd64.zip\n", "malformed"},
		"nonhex":    {strings.Repeat("z", 64) + "  elport_0.3.0_windows_amd64.zip\n", "malformed"},
	} {
		if _, err := checksumFor([]byte(tc.sums), "elport_0.3.0_windows_amd64.zip"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

type entry struct {
	name string
	body string
	kind byte
}

func makeTarGz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Typeflag: kind}
		if kind == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if kind == tar.TypeSymlink {
			hdr.Linkname = "/etc/passwd"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if kind == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch e.kind {
		case tar.TypeDir:
			hdr.SetMode(os.ModeDir | 0o755)
		case tar.TypeSymlink:
			hdr.SetMode(os.ModeSymlink | 0o777)
		default:
			hdr.SetMode(0o755)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractBinary(t *testing.T) {
	extras := []entry{{name: "LICENSE", body: "mit"}, {name: "README.md", body: "readme"}, {name: "README_JA.md", body: "ja"}}
	for _, format := range []struct {
		name  string
		isZip bool
		bin   string
		make  func(*testing.T, ...entry) []byte
	}{
		{"tar.gz", false, "elport", makeTarGz},
		{"zip", true, "elport.exe", makeZip},
	} {
		t.Run(format.name, func(t *testing.T) {
			ok := format.make(t, append(extras, entry{name: format.bin, body: "NEWBIN"})...)
			if got, err := extractBinary(ok, format.isZip, format.bin); err != nil || string(got) != "NEWBIN" {
				t.Fatalf("extract = %q, %v", got, err)
			}
			dotted := format.make(t, entry{name: "./" + format.bin, body: "NEWBIN"})
			if got, err := extractBinary(dotted, format.isZip, format.bin); err != nil || string(got) != "NEWBIN" {
				t.Fatalf("extract ./ = %q, %v", got, err)
			}
			for name, tc := range map[string]struct {
				entries []entry
				want    string
			}{
				"missing":   {extras, "has no"},
				"nested":    {[]entry{{name: "dir/" + format.bin, body: "x"}}, "has no"},
				"duplicate": {[]entry{{name: format.bin, body: "a"}, {name: format.bin, body: "b"}}, "more than once"},
				"empty":     {[]entry{{name: format.bin, body: ""}}, "empty"},
				"symlink":   {[]entry{{name: format.bin, kind: tar.TypeSymlink}}, "not a regular file"},
				"directory": {[]entry{{name: format.bin + "/", kind: tar.TypeDir}}, "not a regular file"},
			} {
				if _, err := extractBinary(format.make(t, tc.entries...), format.isZip, format.bin); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s: err = %v, want %q", name, err, tc.want)
				}
			}
			if _, err := extractBinary([]byte("garbage"), format.isZip, format.bin); err == nil {
				t.Error("garbage archive accepted")
			}
		})
	}
}

func writeRepeated(w io.Writer, b byte, total int64) error {
	chunk := bytes.Repeat([]byte{b}, 64<<10)
	for rem := total; rem > 0; {
		n := min(rem, int64(len(chunk)))
		if _, err := w.Write(chunk[:n]); err != nil {
			return err
		}
		rem -= n
	}
	return nil
}

func makeFastTarGz(t *testing.T, entries ...struct {
	name string
	fill byte
	size int64
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o755, Size: e.size, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if err := writeRepeated(tw, e.fill, e.size); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeFastZip(t *testing.T, name string, fill byte, size int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestSpeed)
	})
	hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRepeated(w, fill, size); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractBinarySizeCaps(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates large archives")
	}
	type sized struct {
		name string
		fill byte
		size int64
	}
	t.Run("zip binary cap", func(t *testing.T) {
		t.Parallel()
		archive := makeFastZip(t, "elport.exe", 'x', maxBinaryBytes+1)
		if _, err := extractBinary(archive, true, "elport.exe"); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("zip cap err = %v", err)
		}
	})
	t.Run("tar binary cap", func(t *testing.T) {
		t.Parallel()
		archive := makeFastTarGz(t, sized{name: "elport", fill: 'x', size: maxBinaryBytes + 1})
		if _, err := extractBinary(archive, false, "elport"); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("tar binary cap err = %v", err)
		}
	})
	t.Run("tar stream cap", func(t *testing.T) {
		t.Parallel()
		archive := makeFastTarGz(t,
			sized{name: "README.md", fill: 'y', size: maxDecompressedSize},
			sized{name: "elport", fill: 'x', size: 1},
		)
		if _, err := extractBinary(archive, false, "elport"); err == nil || !errors.Is(err, errTooLarge) {
			t.Fatalf("tar stream cap err = %v", err)
		}
	})
}

func TestPlatformAsset(t *testing.T) {
	v, _ := ParseTag("v0.3.0-rc.1")
	for _, tc := range []struct{ goos, goarch, asset, bin string }{
		{"darwin", "arm64", "elport_0.3.0-rc.1_darwin_arm64.tar.gz", "elport"},
		{"linux", "amd64", "elport_0.3.0-rc.1_linux_amd64.tar.gz", "elport"},
		{"windows", "arm64", "elport_0.3.0-rc.1_windows_arm64.zip", "elport.exe"},
	} {
		asset, bin, _, err := platformAsset(tc.goos, tc.goarch, v)
		if err != nil || asset != tc.asset || bin != tc.bin {
			t.Errorf("%s/%s = %s %s %v", tc.goos, tc.goarch, asset, bin, err)
		}
	}
	for _, p := range [][2]string{{"freebsd", "amd64"}, {"linux", "386"}, {"windows", "arm"}} {
		if _, _, _, err := platformAsset(p[0], p[1], v); err == nil {
			t.Errorf("%v accepted", p)
		}
	}
}

type fakeFetcher struct {
	latest    string
	files     map[string][]byte
	downloads []string
}

func (f *fakeFetcher) LatestTag(context.Context) (string, error) {
	if f.latest == "" {
		return "", errors.New("no latest")
	}
	return f.latest, nil
}

func (f *fakeFetcher) Download(_ context.Context, tag, asset string, maxBytes int64) ([]byte, error) {
	f.downloads = append(f.downloads, tag+"/"+asset)
	data, ok := f.files[tag+"/"+asset]
	if !ok {
		return nil, fmt.Errorf("download %s/%s: HTTP 404", tag, asset)
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("too large")
	}
	return data, nil
}

func (f *fakeFetcher) addRelease(t *testing.T, tag string, bin string) {
	t.Helper()
	ver := strings.TrimPrefix(tag, "v")
	archive := makeTarGz(t, entry{name: "LICENSE", body: "mit"}, entry{name: "elport", body: bin})
	asset := "elport_" + ver + "_linux_amd64.tar.gz"
	f.files[tag+"/"+asset] = archive
	f.files[tag+"/checksums.txt"] = []byte(sumLine([]byte("other"), "elport_"+ver+"_darwin_arm64.tar.gz") + sumLine(archive, asset))
}

func newFake(t *testing.T) *fakeFetcher {
	f := &fakeFetcher{latest: "v0.3.0", files: map[string][]byte{}}
	f.addRelease(t, "v0.3.0", "BIN-0.3.0")
	f.addRelease(t, "v0.2.1", "BIN-0.2.1")
	return f
}

func baseOpts(f *fakeFetcher, exe string) Options {
	return Options{Fetcher: f, Stamped: "0.2.2", Executable: exe, GOOS: "linux", GOARCH: "amd64", AssumeYes: true}
}

func runSU(t *testing.T, opts Options) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), opts, &out)
	return out.String(), err
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunUpdatesToLatest(t *testing.T) {
	exe := writeExe(t, t.TempDir(), "elport")
	f := newFake(t)
	out, err := runSU(t, baseOpts(f, exe))
	if err != nil || !strings.Contains(out, "updated "+exe+": v0.2.2 -> v0.3.0") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if got := readFile(t, exe); got != "BIN-0.3.0" {
		t.Fatalf("binary = %q", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(exe))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(exe)
		if st.Mode().Perm() != 0o755 {
			t.Fatalf("mode = %v", st.Mode())
		}
	}
}

func TestRunMonotonicAndExplicit(t *testing.T) {
	exe := writeExe(t, t.TempDir(), "elport")
	f := newFake(t)

	opts := baseOpts(f, exe)
	opts.Stamped = "0.3.0"
	out, err := runSU(t, opts)
	if err != nil || !strings.Contains(out, "already on v0.3.0") {
		t.Fatalf("same: out=%q err=%v", out, err)
	}

	opts.Stamped = "0.4.0"
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(out, "up to date") || readFile(t, exe) != "old" {
		t.Fatalf("ahead must not downgrade: out=%q err=%v", out, err)
	}

	opts.Version = "0.2.1"
	opts.Check = true
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(out, "downgrade available: v0.4.0 -> v0.2.1") || readFile(t, exe) != "old" {
		t.Fatalf("check downgrade: out=%q err=%v", out, err)
	}

	opts.Check = false
	opts.AssumeYes = false
	var asked string
	opts.Confirm = func(_ context.Context, q string) (bool, error) {
		asked = q
		return true, nil
	}
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(asked, "downgrade "+exe+": v0.4.0 -> v0.2.1") || !strings.Contains(out, "downgraded") || readFile(t, exe) != "BIN-0.2.1" {
		t.Fatalf("downgrade: asked=%q out=%q err=%v", asked, out, err)
	}
}

func TestRunCheck(t *testing.T) {
	exe := writeExe(t, t.TempDir(), "elport")
	f := newFake(t)
	opts := baseOpts(f, exe)
	opts.Check = true
	opts.AssumeYes = false
	out, err := runSU(t, opts)
	if err != nil || !strings.Contains(out, "update available: v0.2.2 -> v0.3.0") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	for _, d := range f.downloads {
		if !strings.HasSuffix(d, "checksums.txt") {
			t.Fatalf("--check downloaded %s", d)
		}
	}

	opts.Stamped = "dev"
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(out, "current build: dev (version comparison unavailable); release: v0.3.0") {
		t.Fatalf("dev check: out=%q err=%v", out, err)
	}

	opts.Stamped = "abc1234"
	opts.Executable = "/nix/store/abc-elport/bin/elport"
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(out, "comparison unavailable") || !strings.Contains(out, "installed via Nix") {
		t.Fatalf("nix check: out=%q err=%v", out, err)
	}

	opts.Stamped = ""
	opts.ModuleVersion = "v0.2.2"
	opts.Executable = exe
	out, err = runSU(t, opts)
	if err != nil || !strings.Contains(out, "update available") || !strings.Contains(out, "go install github.com/youthesame/elport/cmd/elport@latest") {
		t.Fatalf("go install check: out=%q err=%v", out, err)
	}

	opts.Version = "v0.9.9"
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "v0.9.9") {
		t.Fatalf("nonexistent version err = %v", err)
	}

	f.files["v0.3.0/checksums.txt"] = []byte(sumLine([]byte("x"), "elport_0.3.0_darwin_arm64.tar.gz"))
	opts.Version = ""
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "no entry for elport_0.3.0_linux_amd64.tar.gz") {
		t.Fatalf("missing asset err = %v", err)
	}

	f.latest = "v0.1.9"
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "legacy Python") {
		t.Fatalf("legacy latest err = %v", err)
	}
}

func TestRunRefusals(t *testing.T) {
	dir := t.TempDir()
	exe := writeExe(t, dir, "elport")
	cask := writeExe(t, dir, "Caskroom/elport/elport")
	f := newFake(t)

	for name, mutate := range map[string]func(*Options){
		"homebrew":   func(o *Options) { o.Executable = cask },
		"go install": func(o *Options) { o.Stamped, o.ModuleVersion = "", "v0.2.2" },
		"dev":        func(o *Options) { o.Stamped = "dev" },
		"snapshot":   func(o *Options) { o.Stamped = "0.0.0-snapshot.abc" },
		"no exe":     func(o *Options) { o.Executable = "" },
	} {
		f.downloads = nil
		opts := baseOpts(f, exe)
		mutate(&opts)
		if _, err := runSU(t, opts); err == nil {
			t.Errorf("%s: replacement allowed", name)
		}
		if len(f.downloads) != 0 {
			t.Errorf("%s: refused build contacted releases: %v", name, f.downloads)
		}
	}
	if readFile(t, exe) != "old" || readFile(t, cask) != "old" {
		t.Fatal("refused update modified a binary")
	}

	opts := baseOpts(f, exe)
	opts.AssumeYes = false
	f.downloads = nil
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("non-tty err = %v", err)
	}
	opts.Confirm = func(context.Context, string) (bool, error) { return false, nil }
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancel err = %v", err)
	}
	for _, d := range f.downloads {
		if !strings.HasSuffix(d, "checksums.txt") {
			t.Fatalf("archive downloaded before confirmation: %s", d)
		}
	}

	opts = baseOpts(f, exe)
	opts.GOOS = "freebsd"
	if _, err := runSU(t, opts); err == nil || !strings.Contains(err.Error(), "freebsd") {
		t.Fatalf("unsupported platform err = %v", err)
	}

	f.files["v0.3.0/elport_0.3.0_linux_amd64.tar.gz"] = makeTarGz(t, entry{name: "elport", body: "EVIL"})
	if _, err := runSU(t, baseOpts(f, exe)); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("checksum mismatch err = %v", err)
	}
	if readFile(t, exe) != "old" {
		t.Fatal("mismatched archive replaced the binary")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestReplaceExecutablePOSIX(t *testing.T) {
	dir := t.TempDir()
	exe := writeExe(t, dir, "elport")
	if err := os.Chmod(exe, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := replaceExecutable(exe, []byte("new"), false, os.Rename, os.Remove); err != nil {
		t.Fatal(err)
	}
	if readFile(t, exe) != "new" {
		t.Fatal("not replaced")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(exe); st.Mode().Perm() != 0o750 {
			t.Fatalf("mode not preserved: %v", st.Mode())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}

	failing := func(string, string) error { return errors.New("boom") }
	if err := replaceExecutable(exe, []byte("newer"), false, failing, os.Remove); err == nil || readFile(t, exe) != "new" {
		t.Fatalf("failed rename: err=%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temp file left after failure: %v", entries)
	}
}

func TestReplaceExecutableWindowsFlow(t *testing.T) {
	exe := writeExe(t, t.TempDir(), "elport.exe")
	dir := filepath.Dir(exe)
	old := filepath.Join(dir, ".elport.exe.old")
	if err := os.WriteFile(old, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceExecutable(exe, []byte("new"), true, os.Rename, os.Remove); err != nil {
		t.Fatal(err)
	}
	if readFile(t, exe) != "new" {
		t.Fatal("not replaced")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old binary not cleaned up: %v", err)
	}

	calls := 0
	rollbackOK := func(a, b string) error {
		calls++
		if calls == 2 {
			return errors.New("install blocked")
		}
		return os.Rename(a, b)
	}
	err := replaceExecutable(exe, []byte("newer"), true, rollbackOK, os.Remove)
	if err == nil || !strings.Contains(err.Error(), "install blocked") || readFile(t, exe) != "new" {
		t.Fatalf("rollback: err=%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("leftover files after rollback: %v", entries)
	}

	calls = 0
	rollbackFails := func(a, b string) error {
		calls++
		if calls >= 2 {
			return fmt.Errorf("rename %d failed", calls)
		}
		return os.Rename(a, b)
	}
	err = replaceExecutable(exe, []byte("newest"), true, rollbackFails, os.Remove)
	kept := oldFiles(t, dir)
	if err == nil || !strings.Contains(err.Error(), "rename 2 failed") || !strings.Contains(err.Error(), "rename 3 failed") || len(kept) != 1 || !strings.Contains(err.Error(), kept[0]) {
		t.Fatalf("failed rollback err = %v (old files %v)", err, kept)
	}
	if readFile(t, kept[0]) != "new" {
		t.Fatal("previous binary not preserved at old path")
	}
}

func oldFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".elport.exe.old*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestReplaceExecutableWindowsSurvivesLockedOldBinary(t *testing.T) {
	exe := writeExe(t, t.TempDir(), "elport.exe")
	dir := filepath.Dir(exe)
	locked := map[string]bool{}
	renameLikeWindows := func(a, b string) error {
		if locked[b] {
			return fmt.Errorf("rename %s: Access is denied", b)
		}
		return os.Rename(a, b)
	}
	removeLocked := func(p string) error {
		if strings.Contains(filepath.Base(p), ".old") {
			locked[p] = true
			return fmt.Errorf("remove %s: The process cannot access the file because it is being used by another process", p)
		}
		return os.Remove(p)
	}

	if err := replaceExecutable(exe, []byte("v2"), true, renameLikeWindows, removeLocked); err != nil {
		t.Fatalf("first update: %v", err)
	}
	first := oldFiles(t, dir)
	if readFile(t, exe) != "v2" || len(first) != 1 || readFile(t, first[0]) != "old" {
		t.Fatalf("first update left %v", first)
	}

	if err := replaceExecutable(exe, []byte("v3"), true, renameLikeWindows, removeLocked); err != nil {
		t.Fatalf("second update with the first old binary still locked: %v", err)
	}
	if readFile(t, exe) != "v3" || len(oldFiles(t, dir)) != 2 {
		t.Fatalf("second update: exe=%q old=%v", readFile(t, exe), oldFiles(t, dir))
	}

	if err := replaceExecutable(exe, []byte("v4"), true, os.Rename, os.Remove); err != nil {
		t.Fatalf("third update: %v", err)
	}
	if readFile(t, exe) != "v4" || len(oldFiles(t, dir)) != 0 {
		t.Fatalf("unlocked old binaries must be cleaned up: %v", oldFiles(t, dir))
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}
