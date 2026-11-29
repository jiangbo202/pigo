package resources

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, path, value string) {
	t.Helper()
	target := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func content(name, body string) string {
	return "---\nname: " + name + "\ndescription: fixture metadata\n---\n" + body + "\n"
}

func packageFixture(t *testing.T, id, version, value string) string {
	t.Helper()
	root := t.TempDir()
	path := "skills/demo/SKILL.md"
	write(t, root, path, value)
	p := Package{ID: id, Version: version, Files: map[string]string{path: fmt.Sprintf("%x", sha256.Sum256([]byte(value)))}}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "package.json", string(data))
	return root
}

func TestPackagesUpgradeRollback(t *testing.T) {
	user := t.TempDir()
	old := packageFixture(t, "demo", "1.0.0", content("demo", "v1"))
	next := packageFixture(t, "demo", "2.0.0", content("demo", "v2"))
	for _, path := range []string{old, next} {
		if _, err := Install(user, path); err != nil {
			t.Fatal(err)
		}
	}
	want := func(value string) {
		t.Helper()
		catalog, err := Discover(user, "")
		if err != nil {
			t.Fatal(err)
		}
		if value == "" && len(catalog.Items) == 0 {
			return
		}
		item, err := catalog.Find("skills", "demo")
		if err != nil {
			t.Fatal(err)
		}
		body, err := item.Body()
		if err != nil || body != value {
			t.Fatalf("body=%q error=%v", body, err)
		}
	}
	want("")
	for _, phase := range []struct{ version, body string }{{"1.0.0", "v1"}, {"2.0.0", "v2"}, {"1.0.0", "v1"}} {
		if err := Activate(user, "demo@"+phase.version); err != nil {
			t.Fatal(err)
		}
		want(phase.body)
	}
	bad := packageFixture(t, "demo", "3.0.0", content("demo", "v3"))
	write(t, bad, "skills/demo/SKILL.md", content("demo", "tampered"))
	if _, err := Install(user, bad); err == nil {
		t.Fatal("accepted tampered package")
	}
	if err := Activate(user, "demo@3.0.0"); err == nil {
		t.Fatal("activated failed installation")
	}
	want("v1")
	if err := Disable(user, "demo"); err != nil {
		t.Fatal(err)
	}
	want("")
}

func TestResourcesPrecedenceAndLazyBody(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	for _, id := range []string{"one", "two"} {
		if _, err := Install(user, packageFixture(t, id, "1.0.0", content("demo", id))); err != nil {
			t.Fatal(err)
		}
		if err := Activate(user, id+"@1.0.0"); err != nil {
			t.Fatal(err)
		}
	}
	cat, err := Discover(user, "")
	if err != nil || len(cat.Items) != 0 || len(cat.Warnings) != 1 {
		t.Fatalf("conflict: %+v, %v", cat, err)
	}
	write(t, user, "skills/demo/SKILL.md", content("demo", "user body"))
	write(t, project, "skills/demo/SKILL.md", content("demo", "project body"))
	write(t, project, "templates/release.md", content("release", "Release {{.version}}"))
	cat, err = Discover(user, project)
	if err != nil {
		t.Fatal(err)
	}
	item, err := cat.Find("skills", "demo")
	if err != nil || item.Origin != "trusted project" || strings.Contains(item.Description, "body") {
		t.Fatalf("metadata: %+v, %v", item, err)
	}
	write(t, project, "skills/demo/SKILL.md", content("demo", "read on demand"))
	body, err := item.Body()
	if err != nil || body != "read on demand" {
		t.Fatalf("body=%q, %v", body, err)
	}
	tpl, err := cat.Find("templates", "release")
	if err != nil {
		t.Fatal(err)
	}
	if value, err := tpl.Render(map[string]string{"version": "1.1.0"}); err != nil || value != "Release 1.1.0" {
		t.Fatalf("value=%q, %v", value, err)
	}
	if _, err := tpl.Render(nil); err == nil {
		t.Fatal("accepted missing parameter")
	}
}

func TestResourcesRejectSymlinksAndBadMetadata(t *testing.T) {
	user := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte(content("path", "secret")), 0600); err != nil {
		t.Fatal(err)
	}
	write(t, user, "skills/broken/SKILL.md", "missing header")
	if err := os.MkdirAll(filepath.Join(user, "skills/path"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(user, "skills/path/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	cat, err := Discover(user, "")
	if err != nil || len(cat.Items) != 0 || len(cat.Warnings) != 2 {
		t.Fatalf("warnings=%+v, %v", cat, err)
	}
}

func TestDiscoveredPackageUpdatesUseActiveScopeAndSemanticVersion(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	for _, version := range []string{"1.9.0", "1.10.0", "2.0.0-rc.1"} {
		if _, err := Install(user, packageFixture(t, "demo", version, content("demo", version))); err != nil {
			t.Fatal(err)
		}
	}
	if err := Activate(user, "demo@1.9.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(project, packageFixture(t, "demo", "1.0.0", content("demo", "project"))); err != nil {
		t.Fatal(err)
	}
	if err := Activate(project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	catalog, err := Discover(user)
	if err != nil || len(catalog.Packages) != 1 || catalog.Packages[0].NewerVersion != "1.10.0" {
		t.Fatalf("expected newer local stable version: %+v, %v", catalog.Packages, err)
	}
	catalog, err = Discover(user, project)
	if err != nil || len(catalog.Packages) != 1 || catalog.Packages[0].Scope != "project" || catalog.Packages[0].NewerVersion != "" {
		t.Fatalf("a user version must not advertise an update for the project package: %+v, %v", catalog.Packages, err)
	}
}

func TestExecutablePackageActivationApprovesPinnedFiles(t *testing.T) {
	user, pkg := t.TempDir(), t.TempDir()
	const path = "extensions/demo/extension.json"
	const body = "{}"
	write(t, pkg, path, body)
	write(t, pkg, "package.json", fmt.Sprintf(`{"id":"demo","version":"1.0.0","files":{"%s":"%x"}}`, path, sha256.Sum256([]byte(body))))
	if _, err := Install(user, pkg); err != nil {
		t.Fatal(err)
	}
	write(t, user, "packages/demo/active", "1.0.0\n")
	check := func(allowed bool, warnings int) {
		t.Helper()
		catalog, err := Discover(user)
		if err != nil {
			t.Fatal(err)
		}
		item, err := catalog.Find("extensions", "demo")
		if err != nil || item.AutoStart != allowed || len(catalog.Warnings) != warnings {
			t.Fatalf("extension = %+v, warnings = %v, error = %v", item, catalog.Warnings, err)
		}
	}
	check(false, 0)
	if err := Activate(user, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	check(true, 0)
	write(t, user, filepath.Join("packages/demo/1.0.0", path), "changed")
	check(false, 1)
}
