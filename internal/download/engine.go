// Package download installs the tested version of CamillaDSP in our own folder.
package download

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"easycamilla/internal/atomicfile"
)

// Version is the CamillaDSP release that we test with.
const Version = "4.1.3"

type file struct{ url, sha256 string }

const base = "https://github.com/HEnquist/camilladsp/releases/download/v" + Version + "/camilladsp-linux-pipewire-"

var files = map[string]file{
	"amd64": {base + "amd64.tar.gz", "04388dfbf0999732c51a972fa7c3dc7fa17437333124af7918022445c459851a"},
	"arm64": {base + "aarch64.tar.gz", "ca8b6cc32bda29bd7cb38f7bcda5fcc6f5e69690b3d0efaa23b6c3c05c45696c"},
}

// EnginePath is where Engine puts the program.
func EnginePath(data string) string {
	return filepath.Join(data, "engine", Version, "camilladsp")
}

// Engine downloads CamillaDSP, verifies it and installs it under data.
func Engine(ctx context.Context, data string) error {
	f, ok := files[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("there is no CamillaDSP download for %s processors", runtime.GOARCH)
	}
	return fetch(ctx, f, EnginePath(data))
}

func fetch(ctx context.Context, f file, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return err
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("the download failed: %w", err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("the download failed: %s", r.Status)
	}
	const limit = 64 << 20
	b, err := io.ReadAll(io.LimitReader(r.Body, limit))
	if err != nil {
		return fmt.Errorf("the download failed: %w", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != f.sha256 {
		return errors.New("the download is damaged or was changed, nothing is installed")
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return err
	}
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err != nil {
			return fmt.Errorf("no camilladsp in the download: %w", err)
		}
		if h.Typeflag != tar.TypeReg || filepath.Base(h.Name) != "camilladsp" {
			continue
		}
		program, err := io.ReadAll(io.LimitReader(t, limit))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(to+".new", program); err != nil {
			return err
		}
		if err := os.Chmod(to+".new", 0o755); err != nil {
			return err
		}
		return os.Rename(to+".new", to)
	}
}
