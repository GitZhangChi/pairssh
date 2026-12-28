// Package the binaries without recording local paths, usernames, timestamps,
// extended attributes or anything outside the explicit list of release files.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		log.Fatal("usage: package STAGING_DIR OS-ARCH ...")
	}
	docs := []string{
		"LICENSE", "README.md", "README.zh-CN.md", "SECURITY.md", "CONTRIBUTING.md", "THIRD_PARTY_NOTICES.md",
		"docs/architecture.md", "docs/configuration.md", "docs/deployment.md",
	}
	for _, target := range os.Args[2:] {
		if err := pack(os.Args[1], target, docs); err != nil {
			log.Fatal(target, ": ", err)
		}
	}
}

func pack(dir, target string, docs []string) (err error) {
	suffix, ext := ".tar.gz", ""
	if strings.HasPrefix(target, "windows-") {
		suffix, ext = ".zip", ".exe"
	}
	f, err := os.Create(filepath.Join(dir, "pairssh-"+target+suffix))
	if err != nil {
		return err
	}
	closeWriter := func(w io.Closer) { err = errors.Join(err, w.Close()) }
	defer closeWriter(f)

	var header func(string, fs.FileMode, int64) (io.Writer, error)
	if suffix == ".zip" {
		zw := zip.NewWriter(f)
		defer closeWriter(zw)
		header = func(name string, mode fs.FileMode, _ int64) (io.Writer, error) {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
			h.SetMode(mode)
			return zw.CreateHeader(h)
		}
	} else {
		gz := gzip.NewWriter(f)
		defer closeWriter(gz)
		tw := tar.NewWriter(gz)
		defer closeWriter(tw)
		header = func(name string, mode fs.FileMode, size int64) (io.Writer, error) {
			return tw, tw.WriteHeader(&tar.Header{Name: name, Mode: int64(mode), Size: size})
		}
	}
	add := func(path, name string, mode fs.FileMode) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		w, err := header(name, mode, int64(len(data)))
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	for _, app := range []string{"pairssh", "pairsshd"} {
		if err := add(filepath.Join(dir, app+"-"+target+ext), app+ext, 0755); err != nil {
			return err
		}
	}
	for _, doc := range docs {
		if err := add(doc, doc, 0644); err != nil {
			return err
		}
	}
	return nil
}
