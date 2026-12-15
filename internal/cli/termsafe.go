package cli

import (
	"bytes"
	"io"
	"os"
	"unicode/utf8"

	"golang.org/x/term"
)

type termWriter struct {
	f *os.File
}

func (w termWriter) Write(p []byte) (int, error) {
	if _, err := w.f.Write(sanitizeTerminal(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func termSafe(w io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return termWriter{f: f}
	}
	return w
}

func fileOf(w io.Writer) (*os.File, bool) {
	switch v := w.(type) {
	case *os.File:
		return v, true
	case termWriter:
		return v.f, true
	}
	return nil, false
}

var ownSGR = [][]byte{
	[]byte("\x1b[0m"), []byte("\x1b[31m"), []byte("\x1b[32m"), []byte("\x1b[33m"), []byte("\x1b[35m"), []byte("\x1b[36m"),
	[]byte("\x1b[38;5;240m"), []byte("\x1b[38;5;22m"), []byte("\x1b[38;5;28m"), []byte("\x1b[38;5;34m"), []byte("\x1b[38;5;40m"),
}

func sgrEnd(p []byte, i int) int {
	for _, seq := range ownSGR {
		if bytes.HasPrefix(p[i:], seq) {
			return i + len(seq)
		}
	}
	return 0
}

func sanitizeTerminal(p []byte) []byte {
	out := make([]byte, 0, len(p))
	for i := 0; i < len(p); {
		if end := sgrEnd(p, i); end > 0 {
			out = append(out, p[i:end]...)
			i = end
			continue
		}
		c := p[i]
		r, size := utf8.DecodeRune(p[i:])
		switch {
		case c == '\n' || c == '\t' || (c == '\r' && i+1 < len(p) && p[i+1] == '\n'):
			out = append(out, c)
		case c < 0x20:
			out = append(out, '^', c^0x40)
		case c == 0x7f:
			out = append(out, '^', '?')
		case (r >= 0x80 && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || (r == utf8.RuneError && size == 1):
			out = utf8.AppendRune(out, utf8.RuneError)
		default:
			out = append(out, p[i:i+size]...)
		}
		i += size
	}
	return out
}
