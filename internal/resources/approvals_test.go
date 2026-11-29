package resources

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func executableFixture(t *testing.T) string {
	t.Helper()
	pkg := t.TempDir()
	const path = "extensions/demo/extension.json"
	const body = "{}"
	write(t, pkg, path, body)
	write(t, pkg, "package.json", fmt.Sprintf(`{"id":"demo","version":"1.0.0","files":{"%s":"%x"}}`, path, sha256.Sum256([]byte(body))))
	return pkg
}

func projectExtension(t *testing.T, user, project string) Item {
	t.Helper()
	catalog, err := Discover(user, project)
	if err != nil {
		t.Fatal(err)
	}
	item, err := catalog.Find("extensions", "demo")
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestProjectCannotAuthorizeItsOwnExecutablePackage(t *testing.T) {
	user, project, copy := t.TempDir(), t.TempDir(), t.TempDir()
	pkg := executableFixture(t)
	for _, dir := range []string{project, copy} {
		if _, err := Install(dir, pkg); err != nil {
			t.Fatal(err)
		}
		// A repository author can generate a completely valid activation digest.
		if err := Activate(dir, "demo@1.0.0"); err != nil {
			t.Fatal(err)
		}
		if projectExtension(t, user, dir).AutoStart {
			t.Fatal("project granted itself execution permission")
		}
	}
	if err := ApproveProjectPackage(user, project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	approved := projectExtension(t, user, project)
	if !approved.AutoStart {
		t.Fatal("explicit local approval was ignored")
	}
	if projectExtension(t, user, copy).AutoStart {
		t.Fatal("copied project inherited execution approval")
	}
	if projectExtension(t, t.TempDir(), project).AutoStart {
		t.Fatal("another user profile inherited execution approval")
	}
	if err := approved.VerifyCode(); err != nil {
		t.Fatal(err)
	}

	// Forge both package contents and the project-side activation after approval.
	manifest := filepath.Join(project, "packages/demo/1.0.0/package.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var p Package
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	const changed = "{\"changed\":true}"
	write(t, project, "packages/demo/1.0.0/extensions/demo/extension.json", changed)
	for path := range p.Files {
		p.Files[path] = fmt.Sprintf("%x", sha256.Sum256([]byte(changed)))
	}
	raw, err = json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write(t, project, "packages/demo/1.0.0/package.json", string(raw))
	if err := Activate(project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	if projectExtension(t, user, project).AutoStart {
		t.Fatal("rewriting the project digest bypassed the user approval")
	}
	if err := approved.VerifyCode(); err == nil {
		t.Fatal("cached extension accepted post-discovery changes")
	}
}

func TestProjectPackageRevocationSurvivesActivationRestore(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	if _, err := Install(project, executableFixture(t)); err != nil {
		t.Fatal(err)
	}
	if err := Activate(project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := ApproveProjectPackage(user, project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := RevokeProjectPackage(user, project, "demo"); err != nil {
		t.Fatal(err)
	}
	if err := Activate(project, "demo@1.0.0"); err != nil {
		t.Fatal(err)
	}
	if projectExtension(t, user, project).AutoStart {
		t.Fatal("project restored revoked execution approval")
	}
}
