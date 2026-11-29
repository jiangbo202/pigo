package resources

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
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const maxPackageArchive = maxPackage + (4 << 20)

var githubRepository = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

// InstallSource installs a local directory or a versioned GitHub Release asset.
func InstallSource(ctx context.Context, scope *os.Root, source string, transport http.RoundTripper) (Package, error) {
	remote, ok := strings.CutPrefix(source, "github:")
	if !ok {
		return InstallInScope(scope, source)
	}
	path, version, pinned := strings.Cut(remote, "@")
	parts := strings.Split(path, "/")
	if len(parts) != 3 || !Name.MatchString(parts[0]) || !githubRepository.MatchString(parts[1]) ||
		parts[1] == "." || parts[1] == ".." || !Name.MatchString(parts[2]) ||
		!pinned || len(version) > 48 || !versionPattern.MatchString(version) {
		return Package{}, errors.New("expected github:OWNER/REPO/ID@VERSION with a pinned package version")
	}
	id := parts[2]
	base := "https://github.com/" + parts[0] + "/" + parts[1] + "/releases/download/" + id + "-v" + version + "/"
	client := &http.Client{Transport: transport, CheckRedirect: checkPackageRedirect}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	var sums bytes.Buffer
	if err := downloadPackageAsset(ctx, client, base+"SHA256SUMS", maxResource, &sums); err != nil {
		return Package{}, fmt.Errorf("download checksum: %w", err)
	}
	asset, expected, err := selectPackageAsset(sums.String(), id+"_"+version)
	if err != nil {
		return Package{}, err
	}
	stage, err := os.MkdirTemp("", "pigo-package-")
	if err != nil {
		return Package{}, err
	}
	defer os.RemoveAll(stage)
	archive, err := os.Create(filepath.Join(stage, "download.tar.gz"))
	if err != nil {
		return Package{}, err
	}
	defer archive.Close()
	hash := sha256.New()
	if err := downloadPackageAsset(ctx, client, base+asset, maxPackageArchive, io.MultiWriter(archive, hash)); err != nil {
		return Package{}, fmt.Errorf("download package %s: %w", asset, err)
	}
	if !bytes.Equal(hash.Sum(nil), expected) {
		return Package{}, errors.New("package archive SHA-256 mismatch")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return Package{}, err
	}
	directory := filepath.Join(stage, "package")
	if err := os.Mkdir(directory, 0700); err != nil {
		return Package{}, err
	}
	if err := unpackPackage(archive, directory); err != nil {
		return Package{}, fmt.Errorf("unpack package: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Package{}, err
	}
	return installInScope(scope, directory, id, version)
}

func selectPackageAsset(checksums, prefix string) (string, []byte, error) {
	const suffix = ".tar.gz"
	universal := prefix + suffix
	platform := runtime.GOOS + "_" + runtime.GOARCH
	native := prefix + "_" + platform + suffix
	digests := make(map[string][]byte)
	for line := range strings.Lines(checksums) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return "", nil, errors.New("invalid record in SHA256SUMS")
		}
		digest, err := hex.DecodeString(fields[0])
		if err != nil || len(digest) != sha256.Size {
			return "", nil, errors.New("invalid package SHA-256 checksum")
		}
		name := fields[1]
		if _, exists := digests[name]; exists {
			return "", nil, fmt.Errorf("duplicate checksum entry for %s", name)
		}
		digests[name] = digest
	}
	if digest, ok := digests[native]; ok {
		return native, digest, nil
	}
	if digest, ok := digests[universal]; ok {
		return universal, digest, nil
	}
	return "", nil, fmt.Errorf("no package for %s/%s: SHA256SUMS must contain one entry for %s or %s", runtime.GOOS, runtime.GOARCH, native, universal)
}

func checkPackageRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" {
		return errors.New("refused redirect for GitHub package download")
	}
	switch strings.ToLower(req.URL.Hostname()) {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return nil
	default:
		return errors.New("refused redirect outside GitHub release hosts")
	}
}

func downloadPackageAsset(ctx context.Context, client *http.Client, url string, max int64, dest io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > max {
		return errors.New("release asset exceeds size limit")
	}
	n, err := io.Copy(dest, io.LimitReader(resp.Body, max+1))
	if n > max {
		return errors.New("release asset exceeds size limit")
	}
	return err
}

func unpackPackage(archive io.Reader, directory string) error {
	decoded, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer decoded.Close()
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	stream := &io.LimitedReader{R: decoded, N: maxPackageArchive + 1}
	entries := tar.NewReader(stream)
	budget := int64(maxPackage + maxResource)
	for count := 0; ; count++ {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if count >= 4096 {
			return errors.New("too many package archive entries")
		}
		name := strings.TrimPrefix(header.Name, "./")
		if header.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
			if header.Name == "./" || header.Name == "." {
				continue
			}
		}
		if len(name) > 1024 || !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") {
			return errors.New("invalid package archive entry")
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > budget {
			return errors.New("package archive must contain bounded regular files")
		}
		path := filepath.FromSlash(name)
		if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|header.FileInfo().Mode().Perm()&0100)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, entries)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		budget -= header.Size
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return err
	}
	if stream.N == 0 {
		return errors.New("uncompressed package archive exceeds size limit")
	}
	return nil
}
