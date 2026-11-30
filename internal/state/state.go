package state

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/youthesame/elport/internal/fsx"
)

func Dir(create bool) (string, error) {
	cfgDir, err := fsx.ConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cfgDir, "state")
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(dir, 0o700); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}

func Key(base, entity, eid string) string {
	raw := strings.TrimRight(base, "/") + "|" + entity + "|" + eid
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func Path(base, entity, eid string) (string, error) {
	dir, err := Dir(false)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, Key(base, entity, eid)), nil
}

func Load(base, entity, eid string) (map[string]any, error) {
	p, err := Path(base, entity, eid)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var data map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		return nil, nil
	}
	return data, nil
}

func Save(base, entity, eid string, data map[string]any) error {
	dir, err := Dir(true)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, Key(base, entity, eid))
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(data); err != nil {
		return err
	}
	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return fsx.AtomicWriteFileFixedPerm(p, out, 0o600)
}

type Entry struct {
	StatePath string
	Path      string
	BaseURL   string
	Entity    string
	ID        int
	Verified  bool
}

func isStateKey(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func ListEntries() ([]Entry, error) {
	dir, err := Dir(false)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, item := range items {
		name := item.Name()
		if !item.Type().IsRegular() || !isStateKey(name) {
			continue
		}
		p := filepath.Join(dir, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		var fields struct {
			Path    json.RawMessage `json:"path"`
			BaseURL json.RawMessage `json:"base_url"`
			Entity  json.RawMessage `json:"entity"`
			ID      json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			continue
		}
		e := Entry{StatePath: p}
		_ = json.Unmarshal(fields.Path, &e.Path)
		_ = json.Unmarshal(fields.BaseURL, &e.BaseURL)
		_ = json.Unmarshal(fields.Entity, &e.Entity)
		var id int
		if len(fields.ID) > 0 && json.Unmarshal(fields.ID, &id) == nil && id > 0 {
			e.ID = id
		}
		e.Verified = e.BaseURL != "" && e.Entity != "" && e.ID > 0 && Key(e.BaseURL, e.Entity, strconv.Itoa(e.ID)) == name
		out = append(out, e)
	}
	return out, nil
}
