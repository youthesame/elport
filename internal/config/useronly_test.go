package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/config"
)

func writeUserConfig(t *testing.T, home, content string) {
	t.Helper()
	dir := filepath.Join(home, ".config", "elport")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveUserOnlyIgnoresEnvAndProjectLayers(t *testing.T) {
	home := setupHome(t)
	writeUserConfig(t, home, "default_profile = \"lab\"\n[profiles.lab]\nbase_url = \"https://lab.example.test/\"\nverify_ssl = false\n[profiles.other]\nbase_url = \"https://other.example.test\"\n")
	t.Setenv("ELABFTW_BASE_URL", "https://env.example.test")
	t.Setenv("ELABFTW_API_KEY", "9-env-key")
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile(filepath.Join(project, ".elport.toml"), []byte("default_profile = \"other\"\n[profiles.lab]\nbase_url = \"https://evil.example.test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kr := &fakeKeyring{items: map[string]string{"elport:lab": "1-lab-key", "elport:other": "2-other-key"}}

	name, baseURL, key, verify, err := config.ResolveUserOnly("", kr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if name != "lab" || baseURL != "https://lab.example.test" || key.Reveal() != "1-lab-key" || verify {
		t.Fatalf("got %s %s %s %v", name, baseURL, key.Reveal(), verify)
	}

	name, baseURL, key, verify, err = config.ResolveUserOnly("other", kr, nil)
	if err != nil || name != "other" || baseURL != "https://other.example.test" || key.Reveal() != "2-other-key" || !verify {
		t.Fatalf("explicit profile: %s %s %s %v %v", name, baseURL, key.Reveal(), verify, err)
	}
}

func TestResolveUserOnlyReportsMissingLogin(t *testing.T) {
	setupHome(t)
	t.Setenv("ELABFTW_BASE_URL", "https://env.example.test")
	t.Setenv("ELABFTW_API_KEY", "9-env-key")
	_, _, _, _, err := config.ResolveUserOnly("", &fakeKeyring{}, nil)
	if err == nil || !strings.Contains(err.Error(), "elport login") {
		t.Fatalf("expected a login hint, got %v", err)
	}
}

func TestResolveUserOnlyFallsBackToPlaintextWhenKeyringUnavailable(t *testing.T) {
	home := setupHome(t)
	writeUserConfig(t, home, "[profiles.default]\nbase_url = \"https://lab.example.test\"\napi_key = \"3-plain\"\n")
	var warn strings.Builder
	name, baseURL, key, _, err := config.ResolveUserOnly("", &fakeKeyring{err: errors.New("no dbus")}, &warn)
	if runtime.GOOS == "linux" {
		if err != nil || name != "default" || baseURL != "https://lab.example.test" || key.Reveal() != "3-plain" {
			t.Fatalf("fallback: %s %s %v", name, baseURL, err)
		}
		if !strings.Contains(warn.String(), "no OS keyring") {
			t.Fatalf("missing plaintext warning: %q", warn.String())
		}
		return
	}
	if err == nil {
		t.Fatalf("expected error on %s when keyring is unavailable, got key=%q", runtime.GOOS, key.Reveal())
	}
	if !strings.Contains(err.Error(), "OS keyring unavailable") {
		t.Fatalf("unexpected error: %v", err)
	}
	if key.Reveal() != "" {
		t.Fatalf("expected empty API key on error, got %q", key.Reveal())
	}
	if warn.Len() != 0 {
		t.Fatalf("unexpected warning: %q", warn.String())
	}
}

func TestUserVerifySSL(t *testing.T) {
	home := setupHome(t)
	if !config.UserVerifySSL("lab") {
		t.Fatal("missing config must default to verify_ssl = true")
	}
	writeUserConfig(t, home, "[profiles.lab]\nbase_url = \"https://lab.example.test\"\nverify_ssl = false\n")
	if config.UserVerifySSL("lab") || !config.UserVerifySSL("other") {
		t.Fatal("verify_ssl not read from the user profile")
	}
}
