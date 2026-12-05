package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplacePigo(t *testing.T) {
	proxy := t.TempDir()
	cache := t.TempDir()
	older := buildUpdateFixture(t, proxy, cache, "v0.1.0")
	newer := buildUpdateFixture(t, proxy, cache, "v0.2.0")
	for _, tt := range []struct {
		name, wantVersion, wantOutput   string
		initial, candidate              []byte
		wantErr, buildErr, changeTarget bool
	}{
		{"upgrade", "v0.2.0", "Updated Pigo to v0.2.0", older, newer, false, false, false},
		{"already installed", "v0.2.0", "already installed", newer, newer, false, false, false},
		{"no downgrade", "v0.2.0", "available version v0.1.0 is older", newer, older, false, false, false},
		{"failed build", "v0.1.0", "fixture build failed", older, nil, true, true, false},
		{"invalid candidate", "v0.1.0", "inspect candidate Pigo", older, []byte("not a binary"), true, false, false},
		{"concurrent replacement", "v0.2.0", "installed Pigo changed", older, older, true, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "pigo")
			if err := os.WriteFile(target, tt.initial, 0700); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err := replacePigo(t.Context(), target, &output, func(_ context.Context, stage string) error {
				if tt.buildErr {
					return errors.New("fixture build failed")
				}
				if tt.changeTarget {
					other := filepath.Join(dir, "replacement")
					if err := os.WriteFile(other, newer, 0700); err != nil {
						return err
					}
					if err := os.Rename(other, target); err != nil {
						return err
					}
					// The candidate would be newer than the originally opened
					// binary, so the identity check must reject replacement.
					return os.WriteFile(filepath.Join(stage, "pigo"), newer, 0755)
				}
				return os.WriteFile(filepath.Join(stage, "pigo"), tt.candidate, 0755)
			})
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), tt.wantOutput) {
					t.Fatalf("expected %q error, got %v", tt.wantOutput, err)
				}
			} else if err != nil || !strings.Contains(output.String(), tt.wantOutput) {
				t.Fatalf("expected %q, got %q and %v", tt.wantOutput, &output, err)
			}
			info, err := buildinfo.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if info.Main.Version != tt.wantVersion {
				t.Fatalf("installed version = %s, want %s", info.Main.Version, tt.wantVersion)
			}
			stat, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if mode := stat.Mode().Perm(); mode != 0700 {
				t.Fatalf("installed mode = %o, want 0700", mode)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("update did not clean up: %v (%v)", entries, err)
			}
		})
	}
	t.Run("second updater and cancellation", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "pigo")
		if err := os.WriteFile(target, older, 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := replacePigo(ctx, target, io.Discard, func(ctx context.Context, stage string) error {
			extra := replacePigo(ctx, target, io.Discard, func(context.Context, string) error {
				t.Error("second updater entered the build stage")
				return nil
			})
			if extra == nil || !strings.Contains(extra.Error(), "another Pigo update") {
				t.Errorf("unexpected concurrent update result: %v", extra)
			}
			cancel()
			return os.WriteFile(filepath.Join(stage, "pigo"), newer, 0755)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled update: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(got, older) {
			t.Fatalf("canceled update changed the binary: %v", err)
		}
	})
}

// Install a tiny module with Pigo's path and genuine Go version metadata.
// A file-based module proxy keeps the fixture independent of GitHub.
func buildUpdateFixture(t *testing.T, proxy, cache, version string) []byte {
	t.Helper()
	dst := filepath.Join(proxy, filepath.FromSlash(pigoModule), "@v")
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	mod := "module " + pigoModule + "\n\ngo 1.25\n"
	for name, body := range map[string]string{
		version + ".info": `{"Version":"` + version + `","Time":"2025-01-01T00:00:00Z"}`,
		version + ".mod":  mod,
		"list":            version + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for name, body := range map[string]string{"go.mod": mod, "cmd/pigo/main.go": "package main\nfunc main() {}\n"} {
		file, err := z.Create(pigoModule + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, version+".zip"), archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	url := (&url.URL{Scheme: "file", Path: proxy}).String()
	cmd := exec.CommandContext(t.Context(), "go", "install", pigoCommand+"@"+version)
	cmd.Dir = bin
	cmd.Env = append(os.Environ(), "GOBIN="+bin, "GOMODCACHE="+cache, "GOPROXY="+url,
		"GOSUMDB=off", "GONOPROXY=none", "GOWORK=off", "GOFLAGS=-modcacherw")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build update fixture: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(bin, "pigo"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}
