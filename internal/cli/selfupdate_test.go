package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/cli"
	"github.com/youthesame/elport/internal/selfupdate"
)

type fakeReleases struct {
	files map[string][]byte
}

func (f fakeReleases) LatestTag(context.Context) (string, error) {
	return "v0.3.0", nil
}

func (f fakeReleases) Download(_ context.Context, tag, asset string, _ int64) ([]byte, error) {
	data, ok := f.files[tag+"/"+asset]
	if !ok {
		return nil, fmt.Errorf("HTTP 404 for %s/%s", tag, asset)
	}
	return data, nil
}

func newFakeReleases(t *testing.T) fakeReleases {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("BIN-0.3.0")
	if err := tw.WriteHeader(&tar.Header{Name: "elport", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	asset := "elport_0.3.0_linux_amd64.tar.gz"
	sum := sha256.Sum256(buf.Bytes())
	return fakeReleases{files: map[string][]byte{
		"v0.3.0/" + asset:      buf.Bytes(),
		"v0.3.0/checksums.txt": []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n"),
	}}
}

func selfUpdateEnv(t *testing.T, tty bool, stamped, exe string) cli.Env {
	t.Helper()
	f := newFakeReleases(t)
	return cli.Env{
		WorkDir: t.TempDir(),
		IsTTY:   &tty,
		SelfUpdate: func(o *selfupdate.Options) {
			o.Fetcher = f
			o.Stamped = stamped
			o.ModuleVersion = ""
			o.Executable = exe
			o.GOOS, o.GOARCH = "linux", "amd64"
		},
	}
}

func fakeExe(t *testing.T, rel string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func runSelfUpdate(t *testing.T, env cli.Env, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), append([]string{"self-update"}, args...), strings.NewReader(stdin), &out, &errBuf, env)
	return code, out.String(), errBuf.String()
}

func exeBody(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSelfUpdateHelpAndUsage(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := cli.Run([]string{"--help"}, nil, &out, &errBuf); code != cli.ExitOK || !strings.Contains(out.String(), "  self-update ") || !strings.Contains(out.String(), "self-update --check") {
		t.Fatalf("root help missing self-update: %q", out.String())
	}
	out.Reset()
	if code := cli.Run([]string{"self-update", "--help"}, nil, &out, &errBuf); code != cli.ExitOK || !strings.Contains(out.String(), "usage: elport self-update") || !strings.Contains(out.String(), "--yes") {
		t.Fatalf("self-update --help = %d %q", code, out.String())
	}
	for _, args := range [][]string{
		{"self-update", "now"},
		{"self-update", "--version="},
		{"self-update", "--version"},
		{"self-update", "--version", "bad"},
		{"self-update", "--version", "v0.1.5"},
		{"self-update", "--version", "v0.0.1"},
	} {
		errBuf.Reset()
		if code := cli.Run(args, nil, &out, &errBuf); code != cli.ExitUsage {
			t.Errorf("%v exit = %d, want %d (stderr=%q)", args, code, cli.ExitUsage, errBuf.String())
		}
	}
}

func TestSelfUpdateCheckIgnoresReadOnly(t *testing.T) {
	t.Setenv("ELPORT_READ_ONLY", "1")
	exe := fakeExe(t, "bin/elport")
	code, out, errOut := runSelfUpdate(t, selfUpdateEnv(t, false, "0.2.2", exe), "", "--check")
	if code != cli.ExitOK || !strings.Contains(out, "update available: v0.2.2 -> v0.3.0") || exeBody(t, exe) != "old" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}

	cask := fakeExe(t, "Caskroom/elport/0.2.2/elport")
	code, out, _ = runSelfUpdate(t, selfUpdateEnv(t, false, "0.2.2", cask), "", "--check")
	if code != cli.ExitOK || !strings.Contains(out, "brew upgrade --cask youthesame/tap/elport") {
		t.Fatalf("managed --check code=%d out=%q", code, out)
	}
	code, _, errOut = runSelfUpdate(t, selfUpdateEnv(t, true, "0.2.2", cask), "y\n", "--yes")
	if code != cli.ExitError || !strings.Contains(errOut, "brew upgrade") || exeBody(t, cask) != "old" {
		t.Fatalf("managed replace code=%d err=%q", code, errOut)
	}
}

func TestSelfUpdateConfirmation(t *testing.T) {
	exe := fakeExe(t, "bin/elport")

	code, _, errOut := runSelfUpdate(t, selfUpdateEnv(t, false, "0.2.2", exe), "y\n")
	if code != cli.ExitError || !strings.Contains(errOut, "--yes") || exeBody(t, exe) != "old" {
		t.Fatalf("non-tty code=%d err=%q", code, errOut)
	}

	code, out, errOut := runSelfUpdate(t, selfUpdateEnv(t, true, "0.2.2", exe), "n\n")
	if code != cli.ExitError || !strings.Contains(out, "update "+exe+": v0.2.2 -> v0.3.0? [y/N]") || !strings.Contains(errOut, "cancelled") || exeBody(t, exe) != "old" {
		t.Fatalf("cancel code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = runSelfUpdate(t, selfUpdateEnv(t, true, "0.2.2", exe), "yes\n")
	if code != cli.ExitOK || !strings.Contains(out, "updated "+exe) || exeBody(t, exe) != "BIN-0.3.0" {
		t.Fatalf("accept code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, _ = runSelfUpdate(t, selfUpdateEnv(t, false, "0.3.0", exe), "")
	if code != cli.ExitOK || !strings.Contains(out, "already on v0.3.0") {
		t.Fatalf("up to date code=%d out=%q", code, out)
	}

	code, _, errOut = runSelfUpdate(t, selfUpdateEnv(t, false, "dev", exe), "", "-y")
	if code != cli.ExitError || !strings.Contains(errOut, "development or custom build") {
		t.Fatalf("dev build code=%d err=%q", code, errOut)
	}
}
