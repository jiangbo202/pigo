package main

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveRetainsProjectAndThirdPartyLicenses(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	files, licensed, err := commonFiles()
	if err != nil {
		t.Fatal(err)
	}
	if !licensed {
		t.Fatal("project license missing")
	}
	path := filepath.Join(t.TempDir(), "licenses.tar.gz")
	if _, err := makeArchive(path, "pigo", files); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	contents := map[string]string{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		contents[header.Name] = string(data)
	}
	for name, want := range map[string]string{
		"LICENSE":                     "Copyright (c) 2026 Pigo contributors",
		"docs/THIRD_PARTY_NOTICES.md": "Copyright (c) 2026 Earendil Inc.",
		"THIRD-PARTY.md":              "Go runtime",
		"licenses/go/LICENSE":         "Copyright",
	} {
		if !strings.Contains(contents["pigo/"+name], want) {
			t.Errorf("archive missing expected license content in %s", name)
		}
	}
	notices, err := os.ReadFile("docs/THIRD_PARTY_NOTICES.md")
	if err != nil {
		t.Fatal(err)
	}
	if contents["pigo/docs/THIRD_PARTY_NOTICES.md"] != string(notices) {
		t.Fatal("third-party notices changed during packaging")
	}
}
