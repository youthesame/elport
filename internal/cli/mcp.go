package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/fsx"
	"github.com/youthesame/elport/internal/mcp"
)

func inManagedStore(p string) bool {
	s := filepath.ToSlash(p)
	return strings.Contains(s, "/Cellar/") || strings.Contains(s, "/Caskroom/") || strings.Contains(s, "/nix/store/")
}

func stableExecutable(exe, home, pathList, goos string) string {
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		resolved = exe
	}
	if !inManagedStore(resolved) {
		return exe
	}
	target, err := os.Stat(resolved)
	if err != nil {
		return exe
	}
	name := "elport"
	if goos == "windows" {
		name += ".exe"
	}
	var candidates []string
	for _, dir := range filepath.SplitList(pathList) {
		if dir != "" {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	candidates = append(candidates, "/opt/homebrew/bin/elport", "/usr/local/bin/elport", filepath.Join(home, ".nix-profile", "bin", "elport"))
	for _, c := range candidates {
		if !filepath.IsAbs(c) || inManagedStore(c) {
			continue
		}
		if st, err := os.Stat(c); err == nil && os.SameFile(st, target) {
			return c
		}
	}
	return exe
}

func (e Env) stableExecutable() string {
	exe, err := e.executable()
	if err != nil || exe == "" {
		return "elport"
	}
	home, _ := fsx.HomeDir()
	return stableExecutable(exe, home, os.Getenv("PATH"), e.goos())
}

func runMCP(ctx context.Context, cmd *Command, stdin io.Reader, stdout, stderr io.Writer, env Env) error {
	if stdin == nil {
		return errors.New("stdin unavailable for the MCP stdio transport")
	}
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprintln(stderr, "elport mcp speaks MCP over stdin/stdout for an MCP client; to configure clients, run: elport mcp install")
	}
	return mcp.Run(ctx, mcp.Options{
		Profile:    cmd.Profile,
		Keyring:    env.keyring(),
		ClientOpts: env.ClientOpts,
		Executable: env.stableExecutable(),
		Version:    versionString(),
	}, stdin, stdout)
}

func claudeDesktopConfigs(goos, home string, getenv func(string) string) []string {
	var dirs []string
	switch goos {
	case "darwin":
		dirs = []string{filepath.Join(home, "Library", "Application Support", "Claude")}
	case "windows":
		if appData := getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "Claude"))
		}
		if local := getenv("LOCALAPPDATA"); local != "" {
			matches, _ := filepath.Glob(filepath.Join(local, "Packages", "Claude_*", "LocalCache", "Roaming", "Claude"))
			sort.Strings(matches)
			dirs = append(dirs, matches...)
		}
	default:
		dirs = []string{filepath.Join(home, ".config", "Claude")}
	}
	var out []string
	for _, d := range dirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, filepath.Join(d, "claude_desktop_config.json"))
		}
	}
	return out
}

func pickClaudeConfig(ctx context.Context, candidates []string, canPrompt bool, reader *bufio.Reader, stdout io.Writer) (string, error) {
	switch len(candidates) {
	case 0:
		return "", nil
	case 1:
		return candidates[0], nil
	}
	if !canPrompt || reader == nil {
		return "", fmt.Errorf("found several Claude Desktop configurations (%s); choose one with --config <path>", strings.Join(candidates, ", "))
	}
	_, _ = fmt.Fprintln(stdout, "Several Claude Desktop installations were found; which configuration should elport update?")
	for i, c := range candidates {
		_, _ = fmt.Fprintf(stdout, "  %d) %s\n", i+1, c)
	}
	_, _ = fmt.Fprintf(stdout, "choice [1-%d]: ", len(candidates))
	line, err := readLineCtx(ctx, reader)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(candidates) {
		return "", fmt.Errorf("invalid choice %q; re-run, or pass --config <path>", strings.TrimSpace(line))
	}
	return candidates[n-1], nil
}

type mcpServerEntry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func marshalJSON(v any, indent bool) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func writeClaudeConfig(path string, entry mcpServerEntry) error {
	top := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(raw)) > 0:
		if err := json.Unmarshal(raw, &top); err != nil || top == nil {
			return fmt.Errorf("refusing to modify %s: it is not a JSON object; fix it by hand or pass --config <path>", path)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	servers := map[string]json.RawMessage{}
	if rawServers, ok := top["mcpServers"]; ok {
		if err := json.Unmarshal(rawServers, &servers); err != nil || servers == nil {
			return fmt.Errorf("refusing to modify %s: mcpServers is not a JSON object", path)
		}
	}
	servers["elport"] = marshalJSON(entry, false)
	top["mcpServers"] = marshalJSON(servers, false)
	return fsx.AtomicWriteFile(path, append(marshalJSON(top, true), '\n'), 0o600)
}

func singleQuote(goos, s string) string {
	if goos == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteArg(goos, s string) string {
	safeChars := "@%+=:,./-_"
	if goos == "windows" {
		safeChars += `\`
	}
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(safeChars, r)) {
			safe = false
			break
		}
	}
	switch {
	case safe:
		return s
	case goos == "windows":
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	default:
		return singleQuote(goos, s)
	}
}

func printClientSnippets(w io.Writer, entry mcpServerEntry, goos string) {
	argv := append([]string{entry.Command}, entry.Args...)
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = quoteArg(goos, a)
	}
	command := strings.Join(quoted, " ")
	vscode := marshalJSON(struct {
		Name string `json:"name"`
		mcpServerEntry
	}{"elport", entry}, false)
	block := marshalJSON(map[string]any{"mcpServers": map[string]any{"elport": entry}}, true)
	_, _ = fmt.Fprintf(w, "\nOther MCP clients (the same read-only server):\n"+
		"  Claude Code:  claude mcp add --scope user elport -- %s\n"+
		"  Codex CLI:    codex mcp add elport -- %s\n"+
		"  VS Code:      code --add-mcp %s\n"+
		"  Cursor, Google Antigravity, and other clients with an mcpServers JSON file:\n%s\n",
		command, command, singleQuote(goos, string(vscode)), block)
}

func runMCPInstall(ctx context.Context, cmd *Command, stdin io.Reader, stdout, stderr io.Writer, env Env) error {
	var reader *bufio.Reader
	if stdin != nil {
		reader = bufio.NewReader(stdin)
	}
	profile, _, _, _, err := config.ResolveUserOnly(cmd.Profile, env.keyring(), stderr)
	if err != nil {
		if profile == "" {
			return err
		}
		if reader == nil {
			return fmt.Errorf("%v; run elport login first", err)
		}
		_, _ = fmt.Fprintf(stderr, "profile %s is not logged in yet: %v\n", profile, err)
		if err := interactiveLogin(ctx, profile, stdin, reader, stdout, stderr, env, true); err != nil {
			return err
		}
	}
	entry := mcpServerEntry{Command: env.stableExecutable(), Args: []string{"mcp", "--profile", profile}}

	target := cmd.ConfigPath
	if target == "" {
		home, err := fsx.HomeDir()
		if err != nil {
			return err
		}
		target, err = pickClaudeConfig(ctx, claudeDesktopConfigs(env.goos(), home, os.Getenv), env.canPrompt(stdin, stdout), reader, stdout)
		if err != nil {
			return err
		}
	}
	if target == "" {
		_, _ = fmt.Fprintln(stdout, "Claude Desktop was not found; nothing was written. To configure it anyway, re-run with --config <path to claude_desktop_config.json>.")
	} else {
		if err := writeClaudeConfig(target, entry); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Claude Desktop: added the elport server to %s; restart Claude Desktop to load it.\n", target)
	}
	printClientSnippets(stdout, entry, env.goos())
	return nil
}
