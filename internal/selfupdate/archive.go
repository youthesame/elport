package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

const (
	maxChecksumsBytes   = 1 << 20
	maxArchiveBytes     = 64 << 20
	maxDecompressedSize = 64 << 20
	maxBinaryBytes      = 64 << 20
)

var errTooLarge = errors.New("archive exceeds the size limit")

func checksumFor(sums []byte, asset string) ([]byte, error) {
	var found []byte
	count := 0
	for line := range strings.Lines(string(sums)) {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != asset {
			continue
		}
		count++
		sum, err := hex.DecodeString(fields[0])
		if err != nil || len(sum) != 32 {
			return nil, fmt.Errorf("checksums.txt has a malformed SHA-256 for %s", asset)
		}
		found = sum
	}
	switch count {
	case 0:
		return nil, fmt.Errorf("checksums.txt has no entry for %s", asset)
	case 1:
		return found, nil
	default:
		return nil, fmt.Errorf("checksums.txt lists %s more than once", asset)
	}
}

type capReader struct {
	r io.Reader
	n int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.n <= 0 {
		var b [1]byte
		if n, err := c.r.Read(b[:]); n == 0 && err != nil {
			return 0, err
		}
		return 0, errTooLarge
	}
	if int64(len(p)) > c.n {
		p = p[:c.n]
	}
	n, err := c.r.Read(p)
	c.n -= int64(n)
	return n, err
}

func readBinary(r io.Reader, binName string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBinaryBytes+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read %s from archive: %w", binName, err)
	case len(data) > maxBinaryBytes:
		return nil, fmt.Errorf("%s in archive exceeds %d bytes", binName, maxBinaryBytes)
	case len(data) == 0:
		return nil, fmt.Errorf("%s in archive is empty", binName)
	}
	return data, nil
}

func extractBinary(archive []byte, isZip bool, binName string) ([]byte, error) {
	if isZip {
		return extractZip(archive, binName)
	}
	return extractTar(archive, binName)
}

func extractZip(archive []byte, binName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	var match *zip.File
	for _, f := range zr.File {
		if path.Clean(f.Name) != binName {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("archive contains %s more than once", binName)
		}
		match = f
	}
	if match == nil {
		return nil, fmt.Errorf("archive has no %s", binName)
	}
	if !match.Mode().IsRegular() {
		return nil, fmt.Errorf("archive entry %s is not a regular file", binName)
	}
	rc, err := match.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return readBinary(rc, binName)
}

func extractTar(archive []byte, binName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open tar.gz archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(&capReader{r: gz, n: maxDecompressedSize})
	var bin []byte
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if !found {
				return nil, fmt.Errorf("archive has no %s", binName)
			}
			return bin, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read tar.gz archive: %w", err)
		}
		if path.Clean(hdr.Name) != binName {
			continue
		}
		if found {
			return nil, fmt.Errorf("archive contains %s more than once", binName)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("archive entry %s is not a regular file", binName)
		}
		bin, err = readBinary(tr, binName)
		if err != nil {
			return nil, err
		}
		found = true
	}
}
