package selfupdate

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type renameFunc func(oldpath, newpath string) error

type removeFunc func(path string) error

func replaceExecutable(target string, data []byte, windows bool, rename renameFunc, remove removeFunc) error {
	dir, base := filepath.Dir(target), filepath.Base(target)
	mode := fs.FileMode(0o755)
	if st, err := os.Stat(target); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+base+".new-*")
	if err != nil {
		return fmt.Errorf("stage new binary next to %s: %w", target, err)
	}
	tmpPath := tmp.Name()
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(tmpPath)
		}
	}()
	_, err = tmp.Write(data)
	var chmodErr error
	if !windows {
		chmodErr = tmp.Chmod(mode)
	}
	if err := errors.Join(err, chmodErr, tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("stage new binary: %w", err)
	}

	if !windows {
		if err := rename(tmpPath, target); err != nil {
			return fmt.Errorf("replace %s: %w", target, err)
		}
		installed = true
		return nil
	}

	oldPrefix := "." + base + ".old"
	oldPath := filepath.Join(dir, oldPrefix+"-"+rand.Text())
	if err := rename(target, oldPath); err != nil {
		return fmt.Errorf("move running binary aside: %w", err)
	}
	if err := rename(tmpPath, target); err != nil {
		if rerr := rename(oldPath, target); rerr != nil {
			return fmt.Errorf("install new binary: %v; restoring the previous binary also failed: %v; the previous binary is at %s", err, rerr, oldPath)
		}
		return fmt.Errorf("install new binary: %w", err)
	}
	installed = true
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), oldPrefix) {
				_ = remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	return nil
}
