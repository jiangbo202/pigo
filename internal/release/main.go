// Command release builds versioned Pigo archives.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:beta|rc)\.(0|[1-9][0-9]*))?$`)

var releaseTargets = [][2]string{{"darwin", "arm64"}, {"linux", "amd64"}}

type buildInfo struct {
	Version        string `json:"version"`
	Commit         string `json:"commit"`
	GOOS           string `json:"goos"`
	GOARCH         string `json:"goarch"`
	Toolchain      string `json:"toolchain"`
	Provenance     string `json:"provenance"`
	ProjectLicense bool   `json:"project_license_included"`
}

type archiveFile struct {
	path, source string
	data         []byte
	mode         int64
}

func main() {
	version := flag.String("version", "", "version including v prefix; when using Git it must identify a tag at HEAD")
	out := flag.String("out", "", "new output directory (defaults to dist/<tag>)")
	local := flag.Bool("local", false, "build from the local source tree without a Git tag")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "release: unexpected arguments")
		os.Exit(2)
	}
	if err := build(*version, *out, *local); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func build(version, out string, local bool) error {
	if _, err := os.Stat("go.mod"); err != nil {
		return errors.New("run from the Pigo module root")
	}
	commit, provenance := "", "git-tag"
	if local {
		provenance = "local-source"
		sum, err := sourceID()
		if err != nil {
			return err
		}
		commit = "local-" + sum
	} else {
		var err error
		if version == "" {
			version, err = command("git", "describe", "--tags", "--exact-match", "--match", "v[0-9]*", "HEAD")
			if err != nil {
				return errors.New("build from an exact release tag, or pass --local --version with a prerelease")
			}
		}
		status, err := command("git", "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			return err
		}
		if status != "" {
			return errors.New("tagged releases require a clean working tree")
		}
		commit, err = command("git", "rev-parse", "HEAD")
		if err != nil {
			return err
		}
	}
	if !releaseTag.MatchString(version) {
		return errors.New("version must use vX.Y.Z, vX.Y.Z-beta.N or vX.Y.Z-rc.N")
	}
	if !local {
		tagged, err := command("git", "rev-parse", "--verify", "refs/tags/"+version+"^{commit}")
		if err != nil || tagged != commit {
			return errors.New("requested release tag must point to HEAD")
		}
	}
	stable := !strings.Contains(version, "-")
	if stable {
		if local {
			return errors.New("stable releases require an exact Git tag")
		}
		if info, err := os.Lstat("LICENSE"); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("stable releases require a project LICENSE")
		}
	}
	if out == "" {
		out = filepath.Join("dist", version)
	}
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("output path already exists: %s", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".pigo-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	work, err := os.MkdirTemp("", "pigo-release-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	toolchain, err := command("go", "env", "GOVERSION")
	if err != nil {
		return err
	}
	if _, err := command("go", "mod", "download"); err != nil {
		return err
	}
	common, projectLicense, err := commonFiles()
	if err != nil {
		return err
	}
	if !projectLicense {
		fmt.Fprintln(os.Stderr, "release: Pigo LICENSE is missing; these archives are private verification candidates")
	}
	notes, err := os.ReadFile("docs/CHANGELOG.md")
	if err != nil {
		return err
	}
	notes = append([]byte(fmt.Sprintf("# Pigo %s\n\nBuild provenance: `%s` · `%s`\n\n", version, provenance, commit)), notes...)
	common = append(common, archiveFile{path: "RELEASE-NOTES.md", data: notes, mode: 0644})
	if err := os.WriteFile(filepath.Join(stage, "RELEASE-NOTES.md"), notes, 0644); err != nil {
		return err
	}
	var checksums strings.Builder
	const cliPackage = "github.com/jiangbo202/pigo/internal/cli"
	for _, target := range releaseTargets {
		goos, arch := target[0], target[1]
		binary := filepath.Join(work, "pigo")
		ldflags := fmt.Sprintf("-s -w -buildid= -X %s.Version=%s -X %s.Commit=%s",
			cliPackage, strings.TrimPrefix(version, "v"), cliPackage, commit)
		cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags", ldflags, "-o", binary, "./cmd/pigo")
		cmd.Env = buildEnv(goos, arch)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("build %s/%s: %w", goos, arch, err)
		}
		info := buildInfo{version, commit, goos, arch, toolchain, provenance, projectLicense}
		metadata, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			return err
		}
		files := append(slices.Clone(common), archiveFile{path: "pigo", source: binary, mode: 0755}, archiveFile{path: "BUILDINFO.json", data: append(metadata, '\n'), mode: 0644})
		name := fmt.Sprintf("pigo_%s_%s_%s", version, goos, arch)
		output := name + ".tar.gz"
		sum, err := makeArchive(filepath.Join(stage, output), name, files)
		if err != nil {
			return err
		}
		fmt.Fprintf(&checksums, "%x  %s\n", sum, output)
	}
	if err := os.WriteFile(filepath.Join(stage, "SHA256SUMS"), []byte(checksums.String()), 0644); err != nil {
		return err
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err := os.Rename(stage, out); err != nil {
		return err
	}
	fmt.Println("Candidate archives:", out)
	return nil
}

func buildEnv(goos, arch string) []string {
	var env []string
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		switch name {
		case "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOEXPERIMENT", "GOAMD64", "GOARM64":
		default:
			env = append(env, value)
		}
	}
	return append(env, "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0", "GOFLAGS=", "GOEXPERIMENT=", "GOAMD64=v1", "GOARM64=v8.0")
}

func command(name string, args ...string) (string, error) {
	result, err := exec.Command(name, args...).Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(result)), nil
}

func sourceID() (string, error) {
	hash := sha256.New()
	for _, path := range []string{"cmd", "internal", "sdk", "examples", "testdata", "scripts", "docs", ".github", "go.mod", "go.sum", "README.md", ".gitignore", "LICENSE"} {
		if path == "LICENSE" {
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		err := filepath.WalkDir(path, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() && entry.Name() == "__pycache__" {
				return filepath.SkipDir
			}
			if err != nil || entry.IsDir() {
				return err
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("not a regular source file: %s", name)
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(hash, "%s\x00%o\x00%x\n", filepath.ToSlash(name), info.Mode().Perm(), sha256.Sum256(data))
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)[:8]), nil
}

func commonFiles() ([]archiveFile, bool, error) {
	var files []archiveFile
	paths := []string{"README.md", "docs/assets/pigo-gopher.png", "docs/README.md", "docs/README.en.md", "docs/CHANGELOG.md", "docs/SECURITY.md", "docs/THIRD_PARTY_NOTICES.md",
		"docs/install.md", "docs/install.en.md", "docs/usage.md", "docs/architecture.md", "docs/development.md", "docs/testing.md",
		"docs/extensions.md", "docs/extensions/quickstart.md", "docs/extensions/protocol-v1.md", "docs/extensions/publishing.md",
		"examples/rpc_client.py",
		"examples/essentials/package.json", "examples/essentials/extensions/essentials/extension.json",
		"examples/essentials/extensions/essentials/inspect-text", "examples/essentials/skills/test-failures/SKILL.md",
		"examples/essentials/templates/release-notes.md", "examples/essentials/themes/dusk.json",
		"testdata/repair/go.mod", "testdata/repair/total.go", "testdata/repair/total_test.go",
		"testdata/repair/samples/notes.txt", "testdata/repair/samples/large.txt",
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, false, err
		}
		if !info.Mode().IsRegular() {
			return nil, false, fmt.Errorf("invalid bundled file %s", path)
		}
		mode := int64(0644)
		if info.Mode()&0111 != 0 {
			mode = 0755
		}
		files = append(files, archiveFile{path: path, source: path, mode: mode})
	}
	projectLicense := false
	if info, err := os.Lstat("LICENSE"); err == nil {
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, false, errors.New("project LICENSE must be a nonempty regular file")
		}
		projectLicense = true
		files = append(files, archiveFile{path: "LICENSE", source: "LICENSE", mode: 0644})
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	licenses, err := dependentLicenses()
	files = append(files, licenses...)
	return files, projectLicense, err
}

func dependentLicenses() ([]archiveFile, error) {
	root, err := command("go", "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	type module struct {
		Path, Version, Dir string
		Main               bool
		Replace            *module
	}
	modules := make(map[string]module)
	for _, target := range releaseTargets {
		cmd := exec.Command("go", "list", "-mod=readonly", "-deps", "-json", "./cmd/pigo")
		cmd.Env = buildEnv(target[0], target[1])
		raw, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("list dependencies for %s/%s: %w", target[0], target[1], err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		for {
			var pkg struct{ Module *module }
			if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, err
			}
			if pkg.Module != nil && !pkg.Module.Main {
				modules[pkg.Module.Path] = *pkg.Module
			}
		}
	}
	var files []archiveFile
	var metadata strings.Builder
	fmt.Fprintln(&metadata, "# Third-party notices")
	add := func(label, name, version, dir string) error {
		license := ""
		for _, name := range []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				license = candidate
				break
			}
		}
		if license == "" {
			return fmt.Errorf("missing LICENSE for %s", name)
		}
		dest := "licenses/" + label + "/"
		files = append(files, archiveFile{path: dest + "LICENSE", source: license, mode: 0644})
		for _, name := range []string{"PATENTS", "NOTICE", "NOTICE.txt", "NOTICE.md"} {
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				files = append(files, archiveFile{path: dest + name, source: path, mode: 0644})
			}
		}
		fmt.Fprintf(&metadata, "\n- %s %s · [%sLICENSE](%sLICENSE)\n", name, version, dest, dest)
		return nil
	}
	if err := add("go", "Go runtime", "", root); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(modules))
	for name := range modules {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		m := modules[name]
		if m.Replace != nil {
			return nil, fmt.Errorf("release dependency uses a replacement: %s", m.Path)
		}
		if err := add(m.Path, m.Path, m.Version, m.Dir); err != nil {
			return nil, err
		}
	}
	files = append(files, archiveFile{path: "THIRD-PARTY.md", data: []byte(metadata.String()), mode: 0644})
	return files, nil
}

func makeArchive(path, prefix string, files []archiveFile) ([32]byte, error) {
	var sum [32]byte
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return sum, err
	}
	hash := sha256.New()
	zip := gzip.NewWriter(io.MultiWriter(f, hash))
	tw := tar.NewWriter(zip)
	slices.SortFunc(files, func(a, b archiveFile) int { return strings.Compare(a.path, b.path) })
	for _, file := range files {
		if err = archiveEntry(tw, prefix, file); err != nil {
			break
		}
	}
	err = errors.Join(err, tw.Close(), zip.Close(), f.Close())
	copy(sum[:], hash.Sum(nil))
	return sum, err
}

func archiveEntry(tw *tar.Writer, prefix string, file archiveFile) error {
	var input io.Reader = bytes.NewReader(file.data)
	size := int64(len(file.data))
	if file.source != "" {
		f, err := os.Open(file.source)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		input, size = f, info.Size()
	}
	header := tar.Header{Name: prefix + "/" + file.path, Mode: file.mode, Size: size, Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatPAX}
	if err := tw.WriteHeader(&header); err != nil {
		return err
	}
	_, err := io.Copy(tw, input)
	return err
}
