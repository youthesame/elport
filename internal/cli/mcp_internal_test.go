package cli

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestClaudeDesktopConfigs(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }

	if got := claudeDesktopConfigs("darwin", home, getenv); len(got) != 0 {
		t.Fatalf("no Claude directory must mean no candidates: %v", got)
	}
	mac := mkdir(t, home, "Library", "Application Support", "Claude")
	if got := claudeDesktopConfigs("darwin", home, getenv); len(got) != 1 || got[0] != filepath.Join(mac, "claude_desktop_config.json") {
		t.Fatalf("darwin: %v", got)
	}
	linux := mkdir(t, home, ".config", "Claude")
	if got := claudeDesktopConfigs("linux", home, getenv); len(got) != 1 || got[0] != filepath.Join(linux, "claude_desktop_config.json") {
		t.Fatalf("linux: %v", got)
	}

	env["APPDATA"] = filepath.Join(home, "Roaming")
	env["LOCALAPPDATA"] = filepath.Join(home, "Local")
	classic := mkdir(t, home, "Roaming", "Claude")
	if got := claudeDesktopConfigs("windows", home, getenv); len(got) != 1 || got[0] != filepath.Join(classic, "claude_desktop_config.json") {
		t.Fatalf("windows classic: %v", got)
	}
	msix := mkdir(t, home, "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude")
	got := claudeDesktopConfigs("windows", home, getenv)
	if len(got) != 2 || got[1] != filepath.Join(msix, "claude_desktop_config.json") {
		t.Fatalf("windows classic + MSIX: %v", got)
	}

	if _, err := pickClaudeConfig(context.Background(), got, false, nil, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--config") {
		t.Fatalf("several candidates without a prompt must ask for --config: %v", err)
	}
	var out bytes.Buffer
	picked, err := pickClaudeConfig(context.Background(), got, true, bufio.NewReader(strings.NewReader("2\n")), &out)
	if err != nil || picked != got[1] || !strings.Contains(out.String(), "1) "+got[0]) {
		t.Fatalf("interactive choice: %q %v %q", picked, err, out.String())
	}
	if _, err := pickClaudeConfig(context.Background(), got, true, bufio.NewReader(strings.NewReader("9\n")), &out); err == nil {
		t.Fatal("out-of-range choice must fail")
	}
}

func TestStableExecutablePrefersPathSymlinkOverStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	cellarBin := mkdir(t, root, "Cellar", "elport", "1.2.3", "bin")
	real := filepath.Join(cellarBin, "elport")
	if err := os.WriteFile(real, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherBin := mkdir(t, root, "other")
	if err := os.WriteFile(filepath.Join(otherBin, "elport"), []byte("different"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := mkdir(t, root, "bin")
	link := filepath.Join(linkDir, "elport")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pathList := strings.Join([]string{cellarBin, otherBin, linkDir}, string(os.PathListSeparator))

	if got := stableExecutable(real, root, pathList, "darwin"); got != link {
		t.Fatalf("store path should map to the PATH symlink: %s", got)
	}
	if got := stableExecutable(link, root, pathList, "darwin"); got != link {
		t.Fatalf("symlink invocation should stay stable: %s", got)
	}
	if got := stableExecutable(real, root, otherBin, "darwin"); got != real {
		t.Fatalf("without a matching link, keep the executable: %s", got)
	}
	plain := filepath.Join(otherBin, "elport")
	if got := stableExecutable(plain, root, pathList, "darwin"); got != plain {
		t.Fatalf("non-store executables are kept as-is: %s", got)
	}
}
