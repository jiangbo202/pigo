package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"

	"github.com/jiangbo202/pigo/internal/extensions"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/tools"
)

type resourceFlags struct {
	list, packages, preview, local                              bool
	installEnable                                               bool
	install, enable, disable, skill, template, arguments, theme string
	extensions                                                  []string
}

func (r *resourceFlags) register(f *pflag.FlagSet) {
	f.BoolVar(&r.list, "resources", false, "list available skills, templates, themes and extensions")
	f.BoolVar(&r.packages, "packages", false, "list installed package versions")
	f.BoolVar(&r.preview, "preview-template", false, "expand a template without calling a model")
	f.StringVar(&r.install, "package-install", "", "install and activate a local or GitHub package")
	f.StringVar(&r.enable, "package-enable", "", "activate a pinned package ID@VERSION and authorize its executable tools")
	f.StringVar(&r.disable, "package-disable", "", "deactivate a package by ID")
	f.StringVar(&r.skill, "use-skill", "", "include a skill in this prompt")
	f.StringVar(&r.template, "template", "", "expand a named prompt template")
	f.StringVar(&r.arguments, "template-args", "", "JSON object of template parameters")
	f.StringVar(&r.theme, "theme", "", "use a named terminal color theme")
	f.Func("allow-extension", "authorize a named executable extension (repeatable)", func(name string) error {
		if !resources.Name.MatchString(name) {
			return errors.New("invalid extension ID")
		}
		r.extensions = append(r.extensions, name)
		return nil
	})
}

func (r resourceFlags) actions() int {
	n := 0
	for _, present := range []bool{r.list, r.packages, r.preview, r.install != "", r.enable != "", r.disable != ""} {
		if present {
			n++
		}
	}
	return n
}

func (r *invocation) discoverResources() error {
	if r.modelProfile != "" {
		return nil
	}
	var projects []string
	trusted, err := r.workspace.Trusted(r.agentDir)
	if err != nil {
		return err
	}
	if trusted {
		for _, dir := range r.workspace.ProjectDirs() {
			path := filepath.Join(dir, ".pigo")
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return errors.New("project .pigo resources must live in a real directory")
			}
			projects = append(projects, path)
		}
	}
	r.resources, err = resources.Discover(r.agentDir, projects...)
	r.notices(r.resources.Warnings)
	return err
}

func (r invocation) resourceAction(ctx context.Context) error {
	f := r.rf
	switch {
	case f.install != "" || f.enable != "" || f.disable != "" || f.packages:
		return r.packageAction(ctx)
	case f.preview:
		text, err := r.render(f.template, f.arguments)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(r.Output, terminalText(text))
		return err
	default:
		if width := r.listTableWidth(); width > 0 {
			rows := make([][]string, 0, len(r.resources.Items))
			for _, item := range r.resources.Items {
				rows = append(rows, []string{item.Kind, item.Name, item.Origin, item.Description})
			}
			return r.printListTable(width, []string{"TYPE", "NAME", "SOURCE", "DESCRIPTION"}, rows, 3, 2, 1)
		}
		for _, item := range r.resources.Items {
			if _, err := fmt.Fprintf(r.Output, "%s\t%s\t%s\t%s\n", item.Kind, item.Name, terminalText(item.Origin), terminalText(item.Description)); err != nil {
				return err
			}
		}
		return nil
	}
}

func (r invocation) packageScope(create bool) (*os.Root, error) {
	if !r.rf.local {
		if create {
			if err := os.MkdirAll(r.agentDir, 0700); err != nil {
				return nil, err
			}
		}
		return os.OpenRoot(r.agentDir)
	}
	trusted, err := r.workspace.Trusted(r.agentDir)
	if err != nil {
		return nil, err
	}
	if !trusted {
		return nil, errors.New("trust this project with --trust-workspace before managing local packages")
	}
	root, err := os.OpenRoot(r.workspace.CWD)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const dotDir = ".pigo"
	info, err := root.Lstat(dotDir)
	if errors.Is(err, os.ErrNotExist) && create {
		if err := root.Mkdir(dotDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = root.Lstat(dotDir)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("project .pigo packages must live in a real directory")
	}
	return root.OpenRoot(dotDir)
}

func (r invocation) packageAction(ctx context.Context) error {
	f := r.rf
	scope, err := r.packageScope(f.install != "")
	if errors.Is(err, os.ErrNotExist) && (f.packages || f.disable != "") {
		if width := r.listTableWidth(); f.packages && width > 0 {
			return r.printListTable(width, nil, nil)
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer scope.Close()
	switch {
	case f.install != "":
		pkg, err := resources.InstallSource(ctx, scope, f.install, r.packageTransport)
		if err != nil {
			return err
		}
		spec := pkg.ID + "@" + pkg.Version
		if f.installEnable {
			if err := r.enablePackage(scope, spec); err != nil {
				return fmt.Errorf("installed %s, but enabling failed: %w", spec, err)
			}
			_, err := fmt.Fprintf(r.Output, "installed and enabled %s\n", spec)
			return err
		}
		_, err = fmt.Fprintf(r.Output, "installed %s\n", spec)
		return err
	case f.enable != "":
		return r.enablePackage(scope, f.enable)
	case f.disable != "":
		if f.local {
			if err := resources.RevokeProjectPackage(r.agentDir, scope.Name(), f.disable); err != nil {
				return err
			}
		}
		return resources.DisableInScope(scope, f.disable)
	default:
		items, err := resources.InstalledPackagesInScope(scope)
		if err != nil {
			return err
		}
		width := r.listTableWidth()
		rows := make([][]string, 0, len(items))
		for _, item := range items {
			status := "inactive"
			if item.Active {
				status = "active"
			}
			if width > 0 {
				rows = append(rows, []string{item.ID, item.Version, status})
				continue
			}
			if _, err := fmt.Fprintf(r.Output, "%s@%s\t%s\n", item.ID, item.Version, status); err != nil {
				return err
			}
		}
		if width > 0 {
			return r.printListTable(width, []string{"PACKAGE", "VERSION", "STATUS"}, rows, 0)
		}
		return nil
	}
}

func (r invocation) enablePackage(scope *os.Root, spec string) error {
	if err := resources.ActivateInScope(scope, spec); err != nil {
		return err
	}
	if r.rf.local {
		return resources.ApproveProjectPackage(r.agentDir, scope.Name(), spec)
	}
	return nil
}

func (r invocation) render(name, raw string) (string, error) {
	item, err := r.resources.Find("templates", name)
	if err != nil {
		return "", err
	}
	args := map[string]string{}
	if raw != "" && (len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &args) != nil || args == nil) {
		return "", errors.New("template arguments must be a JSON object of strings")
	}
	return item.Render(args)
}

func (r invocation) includeSkill(name, prompt string) (string, error) {
	item, err := r.resources.Find("skills", name)
	if err != nil {
		return "", err
	}
	body, err := item.Body()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Use the following selected skill (%s) for this request.\n\n%s\n\n%s", name, body, prompt), nil
}

type resourceContext struct {
	skills  string
	project string
	reviews []extensions.Extension
}

func (r invocation) projectContextWorkspace() (string, error) {
	if r.readOnly {
		return "", nil
	}
	trusted, err := r.workspace.Trusted(r.agentDir)
	if err != nil || !trusted {
		return "", err
	}
	return r.workspace.CWD, nil
}

func (r invocation) addResources(ctx context.Context, registry *tools.Registry, projectWorkspace string, allowReview bool) (resourceContext, error) {
	var result resourceContext
	if registry == nil && projectWorkspace == "" && !allowReview {
		return result, nil
	}
	if registry != nil {
		skills, err := r.registerSkillTools(registry)
		if err != nil {
			return result, err
		}
		result.skills = skills
	}
	if r.localToolsOnly() {
		return result, nil
	}
	var project strings.Builder
	register := func(probe extensionProbe) error {
		if probe.err == nil && probe.extension.ID == "" {
			return nil
		}
		if registry != nil {
			if err := r.registerProbedExtension(registry, probe); err != nil {
				return err
			}
		} else if probe.err != nil {
			return nil
		}
		if probe.contextErr != nil {
			r.notices([]string{fmt.Sprintf("extension %s project context unavailable: %v", probe.extension.ID, probe.contextErr)})
		}
		if probe.project != "" {
			section := fmt.Sprintf("%s historical reference:\n%s\n", probe.extension.ID, probe.project)
			if project.Len()+len(section) <= extensions.MaxProjectContextBytes {
				project.WriteString(section)
			}
		}
		if allowReview && probe.extension.ReviewsSessions() {
			result.reviews = append(result.reviews, probe.extension)
		}
		return nil
	}
	seen := map[string]bool{}
	for _, name := range r.rf.extensions {
		if seen[name] {
			continue
		}
		seen[name] = true
		item, err := r.resources.Find("extensions", name)
		if err != nil {
			if registry == nil {
				continue
			}
			return result, err
		}
		if err := register(probeExtension(ctx, item, projectWorkspace, registry != nil, allowReview)); err != nil {
			return result, err
		}
	}
	var automatic []resources.Item
	for _, item := range r.resources.Items {
		if item.AutoStart && !seen[item.Name] {
			automatic = append(automatic, item)
		}
	}
	const maxConcurrentProbes = 4
	for start := 0; start < len(automatic); start += maxConcurrentProbes {
		items := automatic[start:min(start+maxConcurrentProbes, len(automatic))]
		probes := make([]extensionProbe, len(items))
		var group sync.WaitGroup
		for i, item := range items {
			group.Go(func() { probes[i] = probeExtension(ctx, item, projectWorkspace, registry != nil, allowReview) })
		}
		group.Wait()
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		for _, probe := range probes {
			if err := register(probe); err != nil {
				if errors.Is(err, extensions.ErrBashApproval) {
					return result, err
				}
				r.notices([]string{err.Error() + "; extension skipped"})
			}
		}
	}
	result.project = project.String()
	return result, ctx.Err()
}

func (r invocation) registerSkillTools(registry *tools.Registry) (string, error) {
	for _, tool := range r.HostTools {
		if err := registry.Add(tool); err != nil {
			return "", err
		}
	}
	var skills []string
	for _, item := range r.resources.Items {
		if item.Kind == "skills" {
			skills = append(skills, fmt.Sprintf("- %s (%s, %s): %s", item.Name, item.Origin, item.Path, item.Description))
		}
	}
	if len(skills) > 0 {
		tool := tools.ExtensionTool{
			Name: "load_skill", Description: "Read the full instructions for a listed skill by name", Permission: tools.Read,
			Fields: []tools.Field{{Name: "name", Type: "string", Required: true, Max: 48}},
			Run: func(_ context.Context, raw json.RawMessage) model.Outcome {
				var args struct{ Name string }
				_ = json.Unmarshal(raw, &args)
				item, err := r.resources.Find("skills", args.Name)
				if err != nil {
					return model.Outcome{Status: model.ToolFailed, Output: err.Error()}
				}
				body, err := item.Body()
				if err != nil {
					return model.Outcome{Status: model.ToolFailed, Output: err.Error()}
				}
				return model.Outcome{Status: model.ToolOK, Output: body}
			},
		}
		if err := registry.Add(tool); err != nil {
			return "", err
		}
	}
	if len(skills) > 0 {
		return "\n\nAvailable skills (load details only when needed):\n" + strings.Join(skills, "\n"), nil
	}
	return "", nil
}

type extensionProbe struct {
	extension  extensions.Extension
	elapsed    time.Duration
	err        error
	project    string
	contextErr error
}

func probeExtension(ctx context.Context, item resources.Item, projectWorkspace string, toolsEnabled, allowReview bool) extensionProbe {
	e, err := extensions.Load(item)
	if err != nil {
		return extensionProbe{err: fmt.Errorf("extension %s: %w", item.Name, err)}
	}
	if !toolsEnabled && !(projectWorkspace != "" && e.ProjectContext) && !(allowReview && e.ReviewsSessions()) {
		return extensionProbe{}
	}
	started := time.Now()
	project, contextErr, err := e.ProbeProject(ctx, projectWorkspace)
	if errors.Is(err, resources.ErrPackageInactive) {
		return extensionProbe{}
	}
	if err != nil {
		err = fmt.Errorf("extension %s handshake: %w", item.Name, err)
	}
	return extensionProbe{extension: e, elapsed: time.Since(started), err: err, project: project, contextErr: contextErr}
}

func (r invocation) registerProbedExtension(registry *tools.Registry, probe extensionProbe) error {
	e := probe.extension
	if r.settings.LogLevel == "debug" && e.ID != "" {
		var names []string
		if len(e.BashApprovalPatterns) != 0 {
			names = append(names, "bash approval")
		}
		for _, tool := range e.Tools {
			names = append(names, tool.Name+"("+string(tool.Permission)+")")
		}
		r.notices([]string{fmt.Sprintf("probed authorized extension %s %s from %s at %s; capabilities: %s; handshake_ms=%d ok=%t",
			e.ID, e.Version, e.Item.Origin, e.Item.Path, strings.Join(names, ", "), probe.elapsed.Milliseconds(), probe.err == nil)})
	}
	if probe.err != nil {
		return probe.err
	}
	return e.Register(registry)
}
