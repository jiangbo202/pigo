package resources

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

const maxPackage = 128 << 20

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)

type Package struct {
	ID      string            `json:"id"`
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
}

type Installed struct {
	ID, Version      string
	Active           bool
	activationDigest string
}

// ActivePackage is the selected version and any newer local version in its scope.
type ActivePackage struct {
	ID, Version, Scope, NewerVersion string
}

func manifest(root *os.Root) (Package, []byte, error) {
	var packageInfo Package
	info, err := root.Lstat("package.json")
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxResource {
		return packageInfo, nil, errors.New("invalid package.json")
	}
	data, err := root.ReadFile("package.json")
	if err != nil {
		return packageInfo, nil, err
	}
	if len(data) > maxResource || json.Unmarshal(data, &packageInfo) != nil || !Name.MatchString(packageInfo.ID) ||
		!versionPattern.MatchString(packageInfo.Version) || len(packageInfo.Version) > 48 || len(packageInfo.Files) == 0 || len(packageInfo.Files) > 512 {
		return packageInfo, nil, errors.New("invalid package ID, version or file manifest")
	}
	for path, digest := range packageInfo.Files {
		sum, err := hex.DecodeString(digest)
		if !fs.ValidPath(path) || path == "." || path == "package.json" || strings.Contains(path, "\\") || err != nil || len(sum) != sha256.Size {
			return packageInfo, nil, errors.New("invalid file path or SHA-256 digest in package manifest")
		}
	}
	return packageInfo, data, nil
}

func Install(user, directory string) (Package, error) {
	if err := os.MkdirAll(user, 0700); err != nil {
		return Package{}, err
	}
	scope, err := os.OpenRoot(user)
	if err != nil {
		return Package{}, err
	}
	defer scope.Close()
	return InstallInScope(scope, directory)
}

func InstallInScope(scope *os.Root, directory string) (Package, error) {
	return installInScope(scope, directory, "", "")
}

func installInScope(scope *os.Root, directory, expectedID, expectedVersion string) (Package, error) {
	src, err := os.OpenRoot(directory)
	if err != nil {
		return Package{}, err
	}
	defer src.Close()
	p, data, err := manifest(src)
	if err != nil {
		return p, err
	}
	if expectedID != "" && (p.ID != expectedID || p.Version != expectedVersion) {
		return p, fmt.Errorf("expected package %s@%s, got %s@%s", expectedID, expectedVersion, p.ID, p.Version)
	}
	base := filepath.Join("packages", p.ID)
	if err := scope.MkdirAll(base, 0700); err != nil {
		return p, err
	}
	destination := filepath.Join(base, p.Version)
	if _, err := scope.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return p, errors.New("that package version is already installed")
	}
	stage := filepath.Join(base, ".install-"+rand.Text())
	if err := scope.Mkdir(stage, 0700); err != nil {
		return p, err
	}
	defer scope.RemoveAll(stage)
	target, err := scope.OpenRoot(stage)
	if err != nil {
		return p, err
	}
	defer target.Close()
	if err := verifyFiles(src, p, target); err != nil {
		return p, err
	}
	if err := target.WriteFile("package.json", data, 0600); err != nil {
		return p, err
	}
	return p, scope.Rename(stage, destination)
}

func verifyFiles(root *os.Root, p Package, destination *os.Root) error {
	seen := map[string]bool{}
	budget := int64(maxPackage)
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path == "package.json" {
			return err
		}
		digest, ok := p.Files[path]
		if !ok || !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected or non-regular package entry %q", path)
		}
		info, err := entry.Info()
		if err != nil || info.Size() > budget {
			return errors.New("package size exceeds limit")
		}
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !os.SameFile(info, actual) {
			return errors.New("package file changed during open")
		}
		hash := sha256.New()
		var target io.Writer = hash
		var dst *os.File
		if destination != nil {
			out := filepath.FromSlash(path)
			if err := destination.MkdirAll(filepath.Dir(out), 0700); err != nil {
				return err
			}
			dst, err = destination.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|info.Mode().Perm()&0100)
			if err != nil {
				return err
			}
			target = io.MultiWriter(hash, dst)
		}
		n, err := io.Copy(target, io.LimitReader(f, budget+1))
		if dst != nil {
			err = errors.Join(err, dst.Close())
		}
		if err != nil {
			return err
		}
		if n > budget || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest) {
			return fmt.Errorf("package digest or size mismatch: %q", path)
		}
		budget -= n
		seen[path] = true
		return nil
	})
	if err == nil && len(seen) != len(p.Files) {
		return errors.New("listed package files are missing")
	}
	return err
}

func Activate(user, spec string) error {
	scope, err := os.OpenRoot(user)
	if err != nil {
		return err
	}
	defer scope.Close()
	return ActivateInScope(scope, spec)
}

func ActivateInScope(scope *os.Root, spec string) error {
	id, version, ok := strings.Cut(spec, "@")
	if !ok || !Name.MatchString(id) || !versionPattern.MatchString(version) || len(version) > 48 {
		return errors.New("choose a pinned package ID@VERSION")
	}
	base := filepath.Join("packages", id)
	root, err := scope.OpenRoot(filepath.Join(base, version))
	if err != nil {
		return err
	}
	defer root.Close()
	info, data, err := manifest(root)
	if err != nil || info.ID != id || info.Version != version {
		return errors.New("package identity mismatch")
	}
	if err := verifyFiles(root, info, nil); err != nil {
		return err
	}
	temporary := filepath.Join(base, ".activate-"+rand.Text())
	f, err := scope.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer scope.Remove(temporary)
	activation := version + "\n"
	for path := range info.Files {
		if strings.HasPrefix(path, "extensions/") && strings.HasSuffix(path, "/extension.json") {
			activation += fmt.Sprintf("%x\n", sha256.Sum256(data))
			break
		}
	}
	_, err = f.WriteString(activation)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return scope.Rename(temporary, filepath.Join(base, "active"))
}

func Disable(user, id string) error {
	scope, err := os.OpenRoot(user)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer scope.Close()
	return DisableInScope(scope, id)
}

func DisableInScope(scope *os.Root, id string) error {
	if !Name.MatchString(id) {
		return errors.New("invalid package ID")
	}
	err := scope.Remove(filepath.Join("packages", id, "active"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func InstalledPackages(user string) ([]Installed, error) {
	scope, err := os.OpenRoot(user)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	return InstalledPackagesInScope(scope)
}

func InstalledPackagesInScope(scope *os.Root) ([]Installed, error) {
	const dir = "packages"
	folders, err := fs.ReadDir(scope.FS(), dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result []Installed
	for _, folder := range folders {
		if !folder.IsDir() || !Name.MatchString(folder.Name()) {
			continue
		}
		p := filepath.Join(dir, folder.Name())
		active, digest, err := activeVersion(scope, p)
		if err != nil {
			return nil, err
		}
		versions, err := fs.ReadDir(scope.FS(), p)
		if err != nil {
			return nil, err
		}
		for _, version := range versions {
			if version.IsDir() && versionPattern.MatchString(version.Name()) {
				item := Installed{ID: folder.Name(), Version: version.Name(), Active: active == version.Name()}
				if item.Active {
					item.activationDigest = digest
				}
				result = append(result, item)
			}
		}
	}
	slices.SortFunc(result, func(a, b Installed) int { return strings.Compare(a.ID+"@"+a.Version, b.ID+"@"+b.Version) })
	return result, nil
}

func activeVersion(scope *os.Root, dir string) (version, digest string, err error) {
	const limit = 128
	path := filepath.Join(dir, "active")
	info, err := scope.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return "", "", errors.New("invalid package activation file")
	}
	file, err := scope.Open(path)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	version, digest, _ = strings.Cut(strings.TrimSpace(string(data)), "\n")
	if err != nil || len(data) > limit || !versionPattern.MatchString(version) {
		return "", "", errors.New("invalid package activation version")
	}
	if digest != "" {
		sum, err := hex.DecodeString(digest)
		if err != nil || len(sum) != sha256.Size {
			return "", "", errors.New("invalid package activation digest")
		}
	}
	return version, digest, nil
}

func checkActivatedCode(src source) error {
	root, err := os.OpenRoot(src.root)
	if err != nil {
		return err
	}
	defer root.Close()
	info, data, err := manifest(root)
	if err != nil || info.ID != src.packageInfo.ID || info.Version != src.packageInfo.Version ||
		fmt.Sprintf("%x", sha256.Sum256(data)) != src.activationDigest {
		return errors.New("activated package does not match its approved manifest")
	}
	return verifyFiles(root, info, nil)
}

func enabledPackages(root, scope string, priority int) ([]source, error) {
	items, err := InstalledPackages(root)
	if err != nil {
		return nil, err
	}
	newest := make(map[string]string)
	stable := make(map[string]string)
	for _, item := range items {
		version := "v" + item.Version
		if !semver.IsValid(version) {
			continue
		}
		if semver.Compare(version, newest[item.ID]) > 0 {
			newest[item.ID] = version
		}
		if semver.Prerelease(version) == "" && semver.Compare(version, stable[item.ID]) > 0 {
			stable[item.ID] = version
		}
	}
	label := "package "
	if scope == "project" {
		label = "project package "
	}
	var sources []source
	for _, item := range items {
		if !item.Active {
			continue
		}
		info := ActivePackage{ID: item.ID, Version: item.Version, Scope: scope}
		version := "v" + item.Version
		candidate := newest[item.ID]
		if semver.Prerelease(version) == "" {
			candidate = stable[item.ID]
		}
		if semver.IsValid(version) && semver.Compare(candidate, version) > 0 {
			info.NewerVersion = strings.TrimPrefix(candidate, "v")
		}
		sources = append(sources, source{
			root: filepath.Join(root, "packages", item.ID, item.Version), origin: label + item.ID + "@" + item.Version,
			priority: priority, packageInfo: info, activationDigest: item.activationDigest,
		})
	}
	return sources, nil
}
