package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var checksumLine = regexp.MustCompile(`(?m)^(checksum[ \t]*=[ \t]*)([0-9a-fA-F]{32})([ \t]*\r?)$`)

// Normalize the two archives emitted by fnpack: host file modes and timestamps
// differ between builds. fnOS checks the MD5 of the compressed app.tgz member.
func normalizeArchive(input io.Reader, outer bool) ([]byte, error) {
	gz, err := gzip.NewReader(input)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	r := tar.NewReader(gz)
	var output bytes.Buffer
	compress := gzip.NewWriter(&output)
	w := tar.NewWriter(compress)
	var manifest []byte
	var originalMD5, normalizedMD5 string
	write := func(name string, kind byte, data []byte) error {
		mode := int64(0644)
		if kind == tar.TypeDir || (outer && strings.HasPrefix(name, "cmd/")) || (!outer && name == "bin/openchamber") {
			mode = 0755
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Mode: mode, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := w.Write(data)
		return err
	}
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		// The target filesystem is Linux even when the package is built on Windows.
		h.Name = strings.ReplaceAll(h.Name, `\`, "/")
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return nil, fmt.Errorf("unexpected fnpack member type for %s", h.Name)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		if outer && h.Name == "manifest" {
			if manifest != nil || h.Typeflag != tar.TypeReg {
				return nil, fmt.Errorf("invalid fnpack manifest")
			}
			manifest = data
			continue // fnpack may write the manifest before or after app.tgz.
		}
		if outer && h.Name == "app.tgz" {
			if originalMD5 != "" || h.Typeflag != tar.TypeReg {
				return nil, fmt.Errorf("invalid fnpack app.tgz")
			}
			originalMD5 = fmt.Sprintf("%x", md5.Sum(data))
			data, err = normalizeArchive(bytes.NewReader(data), false)
			if err != nil {
				return nil, err
			}
			normalizedMD5 = fmt.Sprintf("%x", md5.Sum(data))
		}
		if err := write(h.Name, h.Typeflag, data); err != nil {
			return nil, err
		}
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return nil, err
	}
	if outer {
		matches := checksumLine.FindAllSubmatchIndex(manifest, 2)
		if len(matches) != 1 {
			return nil, fmt.Errorf("expected one checksum in the fnpack manifest")
		}
		checksum := manifest[matches[0][4]:matches[0][5]]
		if !strings.EqualFold(string(checksum), originalMD5) {
			return nil, fmt.Errorf("fnpack manifest checksum does not match app.tgz")
		}
		copy(checksum, normalizedMD5)
		if err := write("manifest", tar.TypeReg, manifest); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if err := compress.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
