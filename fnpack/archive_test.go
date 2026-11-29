package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"fmt"
	"io"
	"testing"
)

type member struct {
	name string
	data []byte
	mode int64
}

func fixture(t *testing.T, entries ...member) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, entry := range entries {
		if err := w.WriteHeader(&tar.Header{Name: entry.name, Mode: entry.mode, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func members(t *testing.T, data []byte) map[string]member {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	r := tar.NewReader(z)
	entries := map[string]member{}
	for {
		h, err := r.Next()
		if err == io.EOF {
			return entries
		}
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		entries[h.Name] = member{h.Name, contents, h.Mode}
	}
}

func TestFPKChecksumAndModes(t *testing.T) {
	app := fixture(t, member{`bin\openchamber`, []byte("program"), 0600})
	manifest := func(sum [md5.Size]byte) []byte {
		return fmt.Appendf(nil, "desc = 中文说明\nchecksum = %x\n", sum)
	}
	pack := func(sum [md5.Size]byte) []byte {
		return fixture(t, member{"manifest", manifest(sum), 0600}, member{"app.tgz", app, 0600}, member{`cmd\main`, []byte("script"), 0600})
	}
	if _, err := normalizeArchive(bytes.NewReader(pack([md5.Size]byte{})), true); err == nil {
		t.Fatal("accepted an invalid checksum")
	}
	output, err := normalizeArchive(bytes.NewReader(pack(md5.Sum(app))), true)
	if err != nil {
		t.Fatal(err)
	}
	outer := members(t, output)
	inner := outer["app.tgz"].data
	if !bytes.Equal(outer["manifest"].data, manifest(md5.Sum(inner))) {
		t.Fatal("manifest or app.tgz checksum changed incorrectly")
	}
	program := members(t, inner)["bin/openchamber"]
	if program.mode != 0755 || string(program.data) != "program" || outer["cmd/main"].mode != 0755 {
		t.Fatal("lost Linux paths, payload or executable permissions")
	}
	if again, err := normalizeArchive(bytes.NewReader(output), true); err != nil || !bytes.Equal(again, output) {
		t.Fatalf("normalization changed the result on second pass: %v", err)
	}
}
