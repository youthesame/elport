//go:build windows

package selfupdate

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const helperEnv = "ELPORT_SELFUPDATE_HELPER_NEW"

func TestMain(m *testing.M) {
	if newBin := os.Getenv(helperEnv); newBin != "" {
		code := 0
		if err := helperReplaceSelf(newBin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func helperReplaceSelf(newBin string) error {
	data, err := os.ReadFile(newBin)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return replaceExecutable(self, data, true, os.Rename, os.Remove)
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsReplacesRunningExecutable(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "v2", "main.go")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Print(\"elport-v2\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newBin := filepath.Join(dir, "v2.exe")
	build := exec.Command("go", "build", "-o", newBin, src)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	installDir := filepath.Join(dir, "install")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(installDir, "elport.exe")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyFile(t, self, target)
	staleOld := filepath.Join(installDir, ".elport.exe.old")
	if err := os.WriteFile(staleOld, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	for round := range 2 {
		if round == 1 {
			copyFile(t, self, target)
		}
		run := exec.Command(target, "-test.run=^$")
		run.Env = append(os.Environ(), helperEnv+"="+newBin)
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("round %d: self-replacement failed: %v\n%s", round, err, out)
		}
		out, err := exec.Command(target).Output()
		if err != nil || strings.TrimSpace(string(out)) != "elport-v2" {
			t.Fatalf("round %d: replaced binary output = %q, %v", round, out, err)
		}
	}
	entries, err := os.ReadDir(installDir)
	if err != nil {
		t.Fatal(err)
	}
	olds := 0
	for _, e := range entries {
		if strings.Contains(e.Name(), ".new-") {
			t.Fatalf("staged temp file left behind: %s", e.Name())
		}
		if e.Name() == ".elport.exe.old" {
			t.Fatalf("stale fixed-name old binary not cleaned up")
		}
		if strings.HasPrefix(e.Name(), ".elport.exe.old-") {
			olds++
		}
	}
	if olds > 1 {
		t.Fatalf("earlier unlocked old binaries must be cleaned up, found %d", olds)
	}
}
