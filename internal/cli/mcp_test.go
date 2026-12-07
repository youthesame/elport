package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/cli"
	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
)

func mcpEnv(t *testing.T) (cli.Env, *httptest.Server, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("ELABFTW_BASE_URL", "")
	t.Setenv("ELABFTW_API_KEY", "")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v2/users/me" && r.Header.Get("Authorization") == "7-read-key" {
			_, _ = w.Write([]byte(`{"userid":7}`))
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	noTTY := false
	return cli.Env{
		WorkDir:    t.TempDir(),
		Keyring:    &memKeyring{},
		ClientOpts: []client.Option{client.WithRootCAs(pool)},
		IsTTY:      &noTTY,
		Executable: func() (string, error) { return "/usr/local/bin/elport", nil },
	}, srv, home
}

func TestMCPInstallLogsInAndWritesClaudeDesktopConfig(t *testing.T) {
	env, srv, _ := mcpEnv(t)
	cfgPath := filepath.Join(t.TempDir(), "nested", "claude_desktop_config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"theme":"dark","mcpServers":{"other":{"command":"x","args":["y"]},"elport":{"command":"old"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	stdin := strings.NewReader(srv.URL + "\n7-read-key\n")
	if code := cli.RunWithEnv(context.Background(), []string{"mcp", "install", "--profile", "lab", "--config", cfgPath}, stdin, &out, &errBuf, env); code != cli.ExitOK {
		t.Fatalf("mcp install: code=%d stdout=%q stderr=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), srv.URL+"/ucp.php?tab=3") || !strings.Contains(errBuf.String(), "read-only") {
		t.Errorf("login hint missing: %q", errBuf.String())
	}
	if _, _, key, _, err := config.ResolveUserOnly("lab", env.Keyring, nil); err != nil || key.Reveal() != "7-read-key" {
		t.Fatalf("profile lab not saved: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Theme      string `json:"theme"`
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("config is not JSON: %v\n%s", err, raw)
	}
	if got.Theme != "dark" || got.MCPServers["other"].Command != "x" || len(got.MCPServers["other"].Args) != 1 {
		t.Errorf("unknown keys or other servers lost: %s", raw)
	}
	elport := got.MCPServers["elport"]
	if elport.Command != "/usr/local/bin/elport" || strings.Join(elport.Args, " ") != "mcp --profile lab" {
		t.Errorf("elport server entry wrong: %+v", elport)
	}
	for _, want := range []string{
		cfgPath,
		"claude mcp add --scope user elport -- /usr/local/bin/elport mcp --profile lab",
		"codex mcp add elport -- /usr/local/bin/elport mcp --profile lab",
		`code --add-mcp '{"name":"elport","command":"/usr/local/bin/elport","args":["mcp","--profile","lab"]}'`,
		`"mcpServers"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestMCPInstallRefusesMalformedConfig(t *testing.T) {
	env, srv, _ := mcpEnv(t)
	if err := config.Login("default", srv.URL, config.NewAPIKey("7-read-key"), env.Keyring, nil); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "claude_desktop_config.json")
	for _, content := range []string{`{"mcpServers": `, `[1,2]`, `{"mcpServers":[]}`} {
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := run(env, "mcp", "install", "--config", cfgPath)
		if code != cli.ExitError || !strings.Contains(stderr, "refusing to modify") {
			t.Errorf("%s: code=%d stderr=%q", content, code, stderr)
		}
		if raw, _ := os.ReadFile(cfgPath); string(raw) != content {
			t.Errorf("malformed config was overwritten: %q", raw)
		}
	}
}

func TestMCPInstallWithoutClaudeDesktopPrintsSnippets(t *testing.T) {
	env, srv, home := mcpEnv(t)
	if err := config.Login("default", srv.URL, config.NewAPIKey("7-read-key"), env.Keyring, nil); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := run(env, "mcp", "install")
	if code != cli.ExitOK {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Claude Desktop was not found") || !strings.Contains(stdout, "--config") || !strings.Contains(stdout, "--profile default") {
		t.Errorf("unexpected stdout:\n%s", stdout)
	}
	for _, dir := range []string{filepath.Join(home, "Library", "Application Support", "Claude"), filepath.Join(home, ".config", "Claude"), filepath.Join(home, "AppData", "Roaming", "Claude")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("mcp install created a phantom Claude directory %s", dir)
		}
	}
}

func TestMCPInstallFailedLoginWritesNothing(t *testing.T) {
	env, srv, _ := mcpEnv(t)
	cfgPath := filepath.Join(t.TempDir(), "claude_desktop_config.json")
	code, _, stderr := runIn(env, srv.URL+"\nwrong\n", "mcp", "install", "--config", cfgPath)
	if code != cli.ExitError || !strings.Contains(stderr, "API 401") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("config written despite failed login")
	}
}

func TestMCPInstallPreservesDefaultProfileAfterLogout(t *testing.T) {
	env, srv, _ := mcpEnv(t)
	if err := config.Login("lab", srv.URL, config.NewAPIKey("7-read-key"), env.Keyring, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Logout("lab", env.Keyring); err != nil {
		t.Fatal(err)
	}
	if err := config.SetDefault("lab"); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "claude_desktop_config.json")
	code, stdout, stderr := runIn(env, srv.URL+"\n7-read-key\n", "mcp", "install", "--config", cfgPath)
	if code != cli.ExitOK {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"--profile"`) || !strings.Contains(string(raw), `"lab"`) || strings.Contains(string(raw), `"default"`) {
		t.Fatalf("expected profile lab in config, got:\n%s", raw)
	}
}

func runIn(env cli.Env, stdin string, args ...string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := cli.RunWithEnv(context.Background(), args, strings.NewReader(stdin), &out, &errBuf, env)
	return code, out.String(), errBuf.String()
}

func TestMCPParse(t *testing.T) {
	for _, args := range [][]string{
		{"mcp", "--config", "x.json"},
		{"mcp", "serve"},
		{"mcp", "install", "extra"},
		{"mcp", "install", "--config="},
	} {
		if code, _, _ := run(cli.Env{}, args...); code != cli.ExitUsage {
			t.Errorf("%v: exit = %d, want %d", args, code, cli.ExitUsage)
		}
	}
	code, stdout, _ := run(cli.Env{}, "mcp", "--help")
	if code != cli.ExitOK || !strings.Contains(stdout, "elport mcp [install]") || !strings.Contains(stdout, "--config") {
		t.Fatalf("mcp --help: %d %q", code, stdout)
	}
}

func TestMCPServeSpeaksOnlyJSONRPC(t *testing.T) {
	env, _, _ := mcpEnv(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- cli.RunWithEnv(context.Background(), []string{"mcp", "--profile", "lab"}, inR, outW, &errBuf, env)
		_ = outW.Close()
	}()
	go func() {
		_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`+"\n"+
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`+"\n")
	}()
	scanner := bufio.NewScanner(outR)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	var seen []string
	for len(seen) < 2 && scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil || msg["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC: %q", scanner.Text())
		}
		if _, ok := msg["id"]; ok {
			seen = append(seen, scanner.Text())
		}
	}
	_ = inW.Close()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	<-done
	if len(seen) != 2 || !strings.Contains(seen[1], `"get_attachment"`) {
		t.Fatalf("unexpected responses: %v", seen)
	}
	if errBuf.Len() != 0 {
		t.Fatalf("stderr must stay quiet: %q", errBuf.String())
	}
}
