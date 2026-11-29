package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

type packageTransportFunc func(*http.Request) (*http.Response, error)

func (f packageTransportFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitHubPackageInstall(t *testing.T) {
	t.Chdir(t.TempDir())
	const source = "github:demo/extensions/sample@1.0.0"
	const base = "https://github.com/demo/extensions/releases/download/sample-v1.0.0/"
	const asset = "sample_1.0.0.tar.gz"
	const redirected = "https://release-assets.githubusercontent.com/example"
	const otherPlatform = "sample_1.0.0_other_os.tar.gz"
	native := "sample_1.0.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	for _, tc := range []struct {
		name, manifestVersion, checksumName, redirect, failure string
		enableFlag                                             string
		local                                                  bool
		archives                                               []string
		download                                               string
	}{
		{name: "enable by default", manifestVersion: "1.0.0"},
		{name: "install without enabling", manifestVersion: "1.0.0", enableFlag: "--enable=false"},
		{name: "accept explicit enable", manifestVersion: "1.0.0", enableFlag: "--enable"},
		{name: "invalid checksum", manifestVersion: "1.0.0", checksumName: "other.tar.gz", failure: "one entry for"},
		{name: "checksum mismatch", manifestVersion: "1.0.0", failure: "SHA-256 mismatch"},
		{name: "select native archive", manifestVersion: "1.0.0", archives: []string{otherPlatform, native}, download: native},
		{name: "prefer native over universal", manifestVersion: "1.0.0", archives: []string{asset, native}, download: native},
		{name: "use universal fallback", manifestVersion: "1.0.0", archives: []string{otherPlatform, asset}, download: asset},
		{name: "missing native archive", manifestVersion: "1.0.0", archives: []string{otherPlatform}, failure: "no package for"},
		{name: "duplicate native checksum", manifestVersion: "1.0.0", archives: []string{native, native}, failure: "duplicate checksum"},
		{name: "incorrect package version", manifestVersion: "2.0.0", failure: "expected package sample@1.0.0"},
		{name: "refuse non-GitHub redirect", manifestVersion: "1.0.0", redirect: "https://example.invalid/asset", failure: "outside GitHub"},
		{name: "require local trust before downloading", manifestVersion: "1.0.0", local: true, failure: "trust this project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			app := stage4App(t, nil, "", &out, &diag)
			archive := testPackageArchive(t, tc.manifestVersion)
			digest := sha256.Sum256(archive)
			if tc.failure == "SHA-256 mismatch" {
				digest = sha256.Sum256([]byte("different release"))
			}
			checksumName := asset
			if tc.checksumName != "" {
				checksumName = tc.checksumName
			}
			download := asset
			if tc.download != "" {
				download = tc.download
			}
			checksums := fmt.Sprintf("%x  %s\n", digest, checksumName)
			if len(tc.archives) > 0 {
				var sums strings.Builder
				for _, name := range tc.archives {
					sum := sha256.Sum256([]byte(name))
					if name == download {
						sum = digest
					}
					fmt.Fprintf(&sums, "%x  %s\n", sum, name)
				}
				checksums = sums.String()
			}
			var requests []string
			app.packageTransport = packageTransportFunc(func(req *http.Request) (*http.Response, error) {
				url := req.URL.String()
				requests = append(requests, url)
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
				switch url {
				case base + "SHA256SUMS":
					resp.Body = io.NopCloser(strings.NewReader(checksums))
				case base + download:
					resp.StatusCode = http.StatusFound
					location := redirected
					if tc.redirect != "" {
						location = tc.redirect
					}
					resp.Header.Set("Location", location)
					resp.Body = http.NoBody
				case redirected:
					resp.Body = io.NopCloser(bytes.NewReader(archive))
				default:
					t.Fatalf("unexpected request %s", url)
				}
				return resp, nil
			})
			agent := t.TempDir()
			args := []string{"--agent-dir", agent, "package", "install", source}
			if tc.enableFlag != "" {
				args = append(args, tc.enableFlag)
			}
			if tc.local {
				args = append(args, "--local")
			}
			code := app.Run(t.Context(), args)
			if tc.failure != "" {
				if code != exitRun || !strings.Contains(diag.String(), tc.failure) {
					t.Fatalf("exit=%d, diagnostics=%q", code, diag.String())
				}
				if tc.local && len(requests) != 0 {
					t.Fatalf("downloaded before checking trust: %v", requests)
				}
			} else if code != exitOK || len(requests) != 3 {
				t.Fatalf("exit=%d, diagnostics=%q, requests=%v", code, diag.String(), requests)
			}
			out.Reset()
			if code := app.Run(t.Context(), []string{"--agent-dir", agent, "package", "list"}); code != exitOK {
				t.Fatalf("listing failed: %s", diag.String())
			}
			want := "sample@1.0.0\tactive\n"
			if tc.failure != "" {
				want = ""
			} else if tc.enableFlag == "--enable=false" {
				want = "sample@1.0.0\tinactive\n"
			}
			if out.String() != want {
				t.Fatalf("expected %q, got %q", want, out.String())
			}
		})
	}
}

func testPackageArchive(t *testing.T, version string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(gz)
	const theme = `{"prompt":"cyan","status":"green"}`
	manifest := fmt.Sprintf(`{"id":"sample","version":%q,"files":{"themes/sample.json":"%x"}}`,
		version, sha256.Sum256([]byte(theme)))
	for name, body := range map[string]string{"package.json": manifest, "themes/sample.json": theme} {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(archive, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}
