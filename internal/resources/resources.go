package resources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"text/template"
	"unicode/utf8"
)

const maxResource = 64 << 10

var Name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)

type Item struct {
	Kind, Name, Description, Origin, Path string
	AutoStart                             bool
	root, relative                        string
	approval                              *source
}

type Catalog struct {
	Items    []Item
	Warnings []string
	Packages []ActivePackage
}

type source struct {
	root, origin     string
	priority         int
	packageInfo      ActivePackage
	activationDigest string
}

func Discover(user string, projects ...string) (Catalog, error) {
	packages, err := enabledPackages(user, "user", 0)
	if err != nil {
		return Catalog{}, err
	}
	var approvalWarnings []string
	sources := []source{{root: user, origin: "user", priority: 1}}
	chosen := make(map[string]source)
	for _, item := range packages {
		chosen[item.packageInfo.ID] = item
	}
	for i, project := range projects {
		if project == "" {
			continue
		}
		priority := 2 + 2*i
		items, err := enabledPackages(project, "project", priority)
		if err != nil {
			return Catalog{}, err
		}
		for _, item := range items {
			projectDigest := item.activationDigest
			item.activationDigest, err = projectApproval(user, project, item)
			if err != nil {
				return Catalog{}, err
			}
			if projectDigest != "" && item.activationDigest == "" {
				approvalWarnings = append(approvalWarnings, item.origin+": executable tools require user authorization; run pigo package enable "+item.packageInfo.ID+"@"+item.packageInfo.Version+" --local")
			}
			chosen[item.packageInfo.ID] = item
		}
		sources = append(sources, source{root: project, origin: "trusted project", priority: priority + 1})
	}
	catalog := Catalog{Warnings: approvalWarnings}
	for _, id := range slices.Sorted(maps.Keys(chosen)) {
		selected := chosen[id]
		sources = append(sources, selected)
		catalog.Packages = append(catalog.Packages, selected.packageInfo)
	}
	slices.SortStableFunc(sources, func(a, b source) int { return a.priority - b.priority })
	type ranked struct {
		item     Item
		priority int
		conflict bool
	}
	found := map[string]ranked{}
	for _, src := range sources {
		if src.activationDigest != "" {
			if err := checkActivatedCode(src); err != nil {
				catalog.Warnings = append(catalog.Warnings, src.origin+": "+err.Error()+"; automatic tool loading skipped")
				src.activationDigest = ""
			}
		}
		for _, kind := range []string{"skills", "templates", "themes", "extensions"} {
			items, warnings, err := scan(src, kind)
			if err != nil {
				return catalog, err
			}
			catalog.Warnings = append(catalog.Warnings, warnings...)
			for _, item := range items {
				key := kind + "/" + item.Name
				id := key
				if kind == "extensions" {
					id = "extension/" + item.Name
					if old, ok := found[id]; ok {
						catalog.Warnings = append(catalog.Warnings, "conflicting executable extension "+item.Name+" from "+old.item.Origin+" and "+item.Origin)
						old.conflict = true
						found[id] = old
						continue
					}
				}
				old, exists := found[id]
				switch {
				case !exists || old.priority < src.priority:
					found[id] = ranked{item: item, priority: src.priority}
				case old.priority == src.priority:
					old.conflict = true
					found[id] = old
					catalog.Warnings = append(catalog.Warnings, "conflicting "+key+" from "+old.item.Origin+" and "+item.Origin)
				}
			}
		}
	}
	for _, entry := range found {
		if !entry.conflict {
			catalog.Items = append(catalog.Items, entry.item)
		}
	}
	slices.SortFunc(catalog.Items, func(a, b Item) int { return strings.Compare(a.Kind+"/"+a.Name, b.Kind+"/"+b.Name) })
	slices.Sort(catalog.Warnings)
	return catalog, nil
}

func scan(src source, kind string) ([]Item, []string, error) {
	root, err := os.OpenRoot(src.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	dir, err := root.Open(kind)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, nil, err
	}
	var found []Item
	var warnings []string
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(kind, name)
		switch kind {
		case "skills":
			if !entry.IsDir() {
				continue
			}
			path = filepath.Join(path, "SKILL.md")
		case "extensions":
			if !entry.IsDir() {
				continue
			}
			path = filepath.Join(path, "extension.json")
		case "templates", "themes":
			if !entry.Type().IsRegular() {
				continue
			}
			ext := ".md"
			if kind == "themes" {
				ext = ".json"
			}
			var ok bool
			name, ok = strings.CutSuffix(name, ext)
			if !ok {
				continue
			}
		}
		if !Name.MatchString(name) {
			continue
		}
		item := Item{Kind: kind, Name: name, AutoStart: kind == "extensions" && src.activationDigest != "", Origin: src.origin, Path: filepath.Join(src.root, path), root: src.root, relative: path}
		if item.AutoStart {
			pinned := src
			item.approval = &pinned
		}
		if kind == "skills" || kind == "templates" {
			meta, err := item.metadata()
			if err != nil || meta["name"] != name || strings.TrimSpace(meta["description"]) == "" {
				warnings = append(warnings, "invalid "+kind+" metadata: "+item.Path)
				continue
			}
			item.Description = meta["description"]
		}
		found = append(found, item)
	}
	return found, warnings, nil
}

func (c Catalog) Find(kind, name string) (Item, error) {
	for _, item := range c.Items {
		if item.Kind == kind && item.Name == name {
			return item, nil
		}
	}
	return Item{}, fmt.Errorf("unknown %s resource %q", kind, name)
}

func (item Item) open() (*os.File, error) {
	root, err := os.OpenRoot(item.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(item.relative)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxResource {
		return nil, errors.New("resource must be a regular file of at most 64 KiB")
	}
	file, err := root.OpenFile(item.relative, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		file.Close()
		return nil, errors.New("resource changed during open")
	}
	return file, nil
}

func (item Item) metadata() (map[string]string, error) {
	f, err := item.open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return frontmatter(bufio.NewReader(io.LimitReader(f, 4096)))
}

func frontmatter(reader *bufio.Reader) (map[string]string, error) {
	first, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(first) != "---" {
		return nil, errors.New("missing metadata opener")
	}
	meta := map[string]string{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, errors.New("missing metadata terminator")
		}
		line = strings.TrimSpace(line)
		if line == "---" {
			return meta, nil
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || !Name.MatchString(key) || meta[key] != "" || !utf8.ValidString(value) {
			return nil, errors.New("invalid metadata")
		}
		meta[key] = strings.TrimSpace(value)
	}
}

func (item Item) Read() ([]byte, error) {
	f, err := item.open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxResource+1))
	if err == nil && (len(data) > maxResource || !utf8.Valid(data)) {
		return nil, errors.New("invalid resource text")
	}
	return data, err
}

func (item Item) Body() (string, error) {
	data, err := item.Read()
	if err != nil {
		return "", err
	}
	reader := bufio.NewReader(bytes.NewReader(data))
	meta, err := frontmatter(reader)
	if err != nil || meta["name"] != item.Name {
		return "", errors.New("resource identity changed")
	}
	rest, err := io.ReadAll(reader)
	return strings.TrimSpace(string(rest)), err
}

type limitedWriter struct{ bytes.Buffer }

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.Len()+len(p) > maxResource {
		return 0, errors.New("expanded template exceeds 64 KiB")
	}
	return w.Buffer.Write(p)
}

func (item Item) Render(args map[string]string) (string, error) {
	body, err := item.Body()
	if err != nil {
		return "", err
	}
	t, err := template.New(item.Name).Option("missingkey=error").Parse(body)
	if err != nil {
		return "", err
	}
	var out limitedWriter
	if err := t.Execute(&out, args); err != nil {
		return "", err
	}
	return out.String(), nil
}

type Theme struct {
	Prompt string `json:"prompt"`
	Status string `json:"status"`
}

func (item Item) Theme() (Theme, error) {
	var theme Theme
	data, err := item.Read()
	if err != nil {
		return theme, err
	}
	if err := json.Unmarshal(data, &theme); err != nil {
		return theme, err
	}
	if _, ok := colors[theme.Prompt]; !ok {
		return theme, errors.New("invalid theme prompt color")
	}
	if _, ok := colors[theme.Status]; !ok {
		return theme, errors.New("invalid theme status color")
	}
	return theme, nil
}

var colors = map[string]string{"": "", "default": "", "blue": "34", "cyan": "36", "green": "32", "yellow": "33", "magenta": "35", "red": "31", "gray": "90", "bright-magenta": "95", "bright-cyan": "96"}

func Color(text, name string) string {
	if code := colors[name]; code != "" {
		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}
	return text
}

func (item Item) Executable(relative string) (string, error) {
	if !fs.ValidPath(relative) || relative == "." || filepath.Clean(relative) != relative {
		return "", errors.New("invalid extension entry path")
	}
	dir := filepath.Dir(item.Path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// Never rely on the meaning of a symlink for code execution.
	for path := relative; path != "."; path = filepath.Dir(path) {
		info, err := root.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("extension entry must not traverse symlinks")
		}
		if path == relative && (!info.Mode().IsRegular() || info.Mode()&0111 == 0) {
			return "", errors.New("extension entry is not executable")
		}
	}
	return filepath.Join(dir, relative), nil
}

// VerifyCode rechecks approved package contents before each process launch.
func (item Item) VerifyCode() error {
	if item.approval != nil {
		return checkActivatedCode(*item.approval)
	}
	return nil
}

// VerifyActivation checks whether an approved package is still enabled after
// the host built its catalog, without reloading other resources.
func (item Item) VerifyActivation() error {
	if item.approval == nil {
		return ErrPackageInactive
	}
	approved := item.approval
	root, err := os.OpenRoot(filepath.Dir(filepath.Dir(approved.root)))
	if err != nil {
		return err
	}
	defer root.Close()
	version, digest, err := activeVersion(root, approved.packageInfo.ID)
	if err != nil {
		return err
	}
	if version != approved.packageInfo.Version || digest != approved.activationDigest {
		return ErrPackageInactive
	}
	return nil
}

var ErrPackageInactive = errors.New("extension package is no longer enabled at its approved version")
