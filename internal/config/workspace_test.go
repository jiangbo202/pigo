package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceInstructionsTrustAndOrder(t *testing.T) {
	root, user := t.TempDir(), t.TempDir()
	cwd := filepath.Join(root, "a", "b")
	for _, dir := range []string{cwd, filepath.Join(root, ".git"), filepath.Join(root, "sibling")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range map[string]string{
		filepath.Join(user, "AGENTS.md"):            "USER_INSTRUCTIONS",
		filepath.Join(user, "APPEND_SYSTEM.md"):     "USER_APPEND",
		filepath.Join(root, "AGENTS.md"):            "ROOT_INSTRUCTIONS",
		filepath.Join(root, "a", "AGENTS.md"):       "PARENT_INSTRUCTIONS",
		filepath.Join(cwd, "AGENTS.md"):             "CURRENT_INSTRUCTIONS",
		filepath.Join(root, "sibling", "AGENTS.md"): "SIBLING_INSTRUCTIONS",
	} {
		writeInstruction(t, path, text, 0600)
	}
	w, err := FindWorkspace(cwd)
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || w.Root != real {
		t.Fatalf("workspace root %q, err %v", w.Root, err)
	}
	read := func() string {
		t.Helper()
		got, err := w.Instructions(user, "CLI_APPEND")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if before := read(); strings.Contains(before, "ROOT_INSTRUCTIONS") || !strings.Contains(before, "USER_INSTRUCTIONS") {
		t.Fatalf("incorrect untrusted scope: %s", before)
	}
	if err := w.SetTrust(user, true); err != nil {
		t.Fatal(err)
	}
	loaded := read()
	previous := -1
	for _, want := range []string{"USER_APPEND", "CLI_APPEND", "USER_INSTRUCTIONS", "ROOT_INSTRUCTIONS", "PARENT_INSTRUCTIONS", "CURRENT_INSTRUCTIONS"} {
		i := strings.Index(loaded, want)
		if i <= previous {
			t.Fatalf("wrong or missing instruction %q in %s", want, loaded)
		}
		previous = i
	}
	if strings.Contains(loaded, "SIBLING_INSTRUCTIONS") {
		t.Fatal("loaded sibling instructions")
	}
	if err := w.SetTrust(user, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(), "CURRENT_INSTRUCTIONS") {
		t.Fatal("loaded instructions after trust revocation")
	}
}

func TestWorkspaceInstructionBounds(t *testing.T) {
	for _, test := range []struct {
		name string
		want string
		set  func(*testing.T, string)
	}{
		{"large", "exceeds", func(t *testing.T, path string) {
			writeInstruction(t, path, strings.Repeat("a", maxInstructionBytes+1), 0600)
		}},
		{"unreadable", "readable", func(t *testing.T, path string) { writeInstruction(t, path, "restricted", 0000) }},
		{"external symlink", "regular file", func(t *testing.T, path string) {
			external := filepath.Join(t.TempDir(), "external")
			writeInstruction(t, external, "external", 0600)
			if err := os.Symlink(external, path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, user := t.TempDir(), t.TempDir()
			w, err := FindWorkspace(root)
			if err != nil {
				t.Fatal(err)
			}
			test.set(t, filepath.Join(root, "AGENTS.md"))
			if _, err := w.Instructions(user, ""); err != nil {
				t.Fatalf("untrusted instructions should be ignored: %v", err)
			}
			if err := w.SetTrust(user, true); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Instructions(user, ""); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %s, got %v", test.want, err)
			}
		})
	}
}

func writeInstruction(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}
