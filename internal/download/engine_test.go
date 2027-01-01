package download

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func archive(name string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	t := tar.NewWriter(z)
	_ = t.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: 7, Mode: 0o600})
	_, _ = t.Write([]byte("program"))
	_ = t.Close()
	_ = z.Close()
	return b.Bytes()
}

func TestFetch(t *testing.T) {
	for name, c := range map[string]struct {
		body   []byte
		status int
		tamper bool
		ok     bool
	}{
		"ok":        {archive("camilladsp"), 200, false, true},
		"changed":   {archive("camilladsp"), 200, true, false},
		"missing":   {archive("readme"), 200, false, false},
		"not found": {[]byte("no"), 404, false, false},
	} {
		sum := sha256.Sum256(c.body)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			if c.tamper {
				c.body = append(bytes.Clone(c.body), 0)
			}
			_, _ = w.Write(c.body)
		}))
		to := filepath.Join(t.TempDir(), "engine", "camilladsp")
		err := fetch(context.Background(), file{srv.URL, hex.EncodeToString(sum[:])}, to)
		srv.Close()
		info, statErr := os.Stat(to)
		if (err == nil) != c.ok || (statErr == nil) != c.ok {
			t.Errorf("%s: %v, %v", name, err, statErr)
		}
		if c.ok && info.Mode().Perm() != 0o755 {
			t.Errorf("mode %v", info.Mode())
		}
	}
}
