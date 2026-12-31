package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const releasesPage = "https://github.com/youthesame/elport/releases"

type ReleaseFetcher interface {
	LatestTag(ctx context.Context) (string, error)
	Download(ctx context.Context, tag, assetName string, maxBytes int64) ([]byte, error)
}

type Options struct {
	Fetcher       ReleaseFetcher
	Check         bool
	Version       string
	AssumeYes     bool
	Confirm       func(ctx context.Context, question string) (bool, error)
	Stamped       string
	ModuleVersion string
	Executable    string
	GOOS, GOARCH  string
}

type Install struct {
	Path       string
	Manager    string
	Advice     string
	Display    string
	Current    Version
	Comparable bool
	Refusal    error
}

func resolveExecutable(p string) (string, error) {
	if p == "" {
		return "", errors.New("executable path is unknown")
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	st, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", resolved)
	}
	return resolved, nil
}

func Classify(stamped, moduleVersion, executable string) Install {
	inst := Install{Path: executable, Display: "dev"}
	resolved, pathErr := resolveExecutable(executable)
	if pathErr == nil {
		inst.Path = resolved
	}
	slash := filepath.ToSlash(inst.Path)
	lower := strings.ToLower(slash)
	versionSource := stamped
	switch {
	case strings.Contains(lower, "/caskroom/") || strings.Contains(lower, "/cellar/"):
		inst.Manager, inst.Advice = "Homebrew", "brew upgrade --cask youthesame/tap/elport"
	case strings.Contains(lower, "/winget/packages/"):
		inst.Manager, inst.Advice = "WinGet", "winget upgrade --id youthesame.elport --exact"
	case strings.HasPrefix(slash, "/nix/store/"):
		inst.Manager, inst.Advice = "Nix", "nix profile upgrade elport (or update your flake input)"
	case stamped == "" && moduleVersion != "" && moduleVersion != "(devel)":
		inst.Manager, inst.Advice = "go install", "go install github.com/youthesame/elport/cmd/elport@latest"
		versionSource = moduleVersion
	}
	if versionSource != "" {
		inst.Display = versionSource
		if v, err := ParseTag(versionSource); err == nil {
			inst.Current, inst.Comparable, inst.Display = v, true, v.String()
		}
	}
	switch {
	case inst.Manager != "":
		inst.Refusal = fmt.Errorf("elport was installed via %s; update with: %s", inst.Manager, inst.Advice)
	case !inst.Comparable:
		inst.Refusal = fmt.Errorf("elport %s is a development or custom build; self-update replaces only release builds (download one from %s)", inst.Display, releasesPage)
	case pathErr != nil:
		inst.Refusal = fmt.Errorf("cannot resolve the running elport executable: %w", pathErr)
	}
	return inst
}

func platformAsset(goos, goarch string, v Version) (asset, binName string, isZip bool, err error) {
	if goarch != "amd64" && goarch != "arm64" {
		return "", "", false, fmt.Errorf("no release build for %s/%s", goos, goarch)
	}
	prefix := fmt.Sprintf("elport_%s_%s_%s", strings.TrimPrefix(v.String(), "v"), goos, goarch)
	switch goos {
	case "darwin", "linux":
		return prefix + ".tar.gz", "elport", false, nil
	case "windows":
		return prefix + ".zip", "elport.exe", true, nil
	}
	return "", "", false, fmt.Errorf("no release build for %s/%s", goos, goarch)
}

type relation int

const (
	unknown relation = iota
	same
	ahead
	newer
	older
)

func Run(ctx context.Context, opts Options, stdout io.Writer) error {
	inst := Classify(opts.Stamped, opts.ModuleVersion, opts.Executable)
	if !opts.Check && inst.Refusal != nil {
		return inst.Refusal
	}

	explicit := opts.Version != ""
	tag := opts.Version
	if !explicit {
		latest, err := opts.Fetcher.LatestTag(ctx)
		if err != nil {
			return err
		}
		tag = latest
	}
	target, err := ParseTag(tag)
	if err != nil {
		return fmt.Errorf("release %s: %w", tag, err)
	}
	if explicit {
		tag = target.String()
	}
	asset, binName, isZip, err := platformAsset(opts.GOOS, opts.GOARCH, target)
	if err != nil {
		return err
	}
	sums, err := opts.Fetcher.Download(ctx, tag, "checksums.txt", maxChecksumsBytes)
	if err != nil {
		return fmt.Errorf("release %s: %w", tag, err)
	}
	want, err := checksumFor(sums, asset)
	if err != nil {
		return fmt.Errorf("release %s: %w", tag, err)
	}

	rel := unknown
	if inst.Comparable {
		switch c := inst.Current.Compare(target); {
		case c == 0:
			rel = same
		case c < 0:
			rel = newer
		case explicit:
			rel = older
		default:
			rel = ahead
		}
	}
	from := inst.Display

	var status string
	switch rel {
	case same:
		status = fmt.Sprintf("elport %s is already on %s", from, tag)
	case ahead:
		status = fmt.Sprintf("elport %s is up to date (latest release: %s)", from, tag)
	case newer:
		status = fmt.Sprintf("update available: %s -> %s", from, tag)
	case older:
		status = fmt.Sprintf("downgrade available: %s -> %s", from, tag)
	default:
		status = fmt.Sprintf("current build: %s (version comparison unavailable); release: %s", from, tag)
	}
	if opts.Check || rel == same || rel == ahead {
		_, _ = fmt.Fprintln(stdout, status)
		if inst.Manager != "" {
			_, _ = fmt.Fprintf(stdout, "installed via %s; update with: %s\n", inst.Manager, inst.Advice)
		}
		return nil
	}

	verb := "update"
	if rel == older {
		verb = "downgrade"
	}
	change := fmt.Sprintf("%s %s: %s -> %s", verb, inst.Path, from, tag)
	if !opts.AssumeYes {
		if opts.Confirm == nil {
			return fmt.Errorf("self-update requires confirmation (%s); re-run with --yes", change)
		}
		ok, err := opts.Confirm(ctx, change+"?")
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("self-update cancelled")
		}
	}

	archive, err := opts.Fetcher.Download(ctx, tag, asset, maxArchiveBytes)
	if err != nil {
		return fmt.Errorf("release %s: %w", tag, err)
	}
	if got := sha256.Sum256(archive); !bytes.Equal(got[:], want) {
		return fmt.Errorf("%s does not match its SHA-256 in checksums.txt; nothing was replaced", asset)
	}
	bin, err := extractBinary(archive, isZip, binName)
	if err != nil {
		return fmt.Errorf("%s: %w", asset, err)
	}
	if err := replaceExecutable(inst.Path, bin, opts.GOOS == "windows", os.Rename, os.Remove); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%sd %s: %s -> %s\n", verb, inst.Path, from, tag)
	_, _ = fmt.Fprintln(stdout, "restart any running MCP client (such as Claude Desktop) so elport mcp uses the new binary")
	return nil
}
