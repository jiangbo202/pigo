package resources

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type packageApproval struct {
	Version string `json:"version"`
	Digest  string `json:"digest"`
}

// Keep execution decisions outside project-controlled files. The canonical
// resource directory is part of the identity, so copies cannot inherit approval.
func approvalPath(project, id string) (string, error) {
	if !Name.MatchString(id) {
		return "", errors.New("invalid package ID")
	}
	real, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(real))
	return filepath.Join("package-approvals", fmtDigest(sum), id+".json"), nil
}

func fmtDigest(sum [32]byte) string { return fmt.Sprintf("%x", sum) }

// ApproveProjectPackage records a user's explicit local enable decision.
func ApproveProjectPackage(user, project, spec string) error {
	id, version, ok := strings.Cut(spec, "@")
	if !ok || !Name.MatchString(id) || !versionPattern.MatchString(version) || len(version) > 48 {
		return errors.New("choose a pinned package ID@VERSION")
	}
	root, err := os.OpenRoot(filepath.Join(project, "packages", id, version))
	if err != nil {
		return err
	}
	defer root.Close()
	info, data, err := manifest(root)
	if err != nil {
		return err
	}
	if info.ID != id || info.Version != version {
		return errors.New("package identity mismatch")
	}
	if err := verifyFiles(root, info, nil); err != nil {
		return err
	}
	path, err := approvalPath(project, id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(user, 0700); err != nil {
		return err
	}
	scope, err := os.OpenRoot(user)
	if err != nil {
		return err
	}
	defer scope.Close()
	if err := scope.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temporary := filepath.Join(filepath.Dir(path), ".approve-"+rand.Text())
	f, err := scope.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer scope.Remove(temporary)
	err = json.NewEncoder(f).Encode(packageApproval{Version: version, Digest: fmtDigest(sha256.Sum256(data))})
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return scope.Rename(temporary, path)
}

func RevokeProjectPackage(user, project, id string) error {
	path, err := approvalPath(project, id)
	if err != nil {
		return err
	}
	scope, err := os.OpenRoot(user)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer scope.Close()
	err = scope.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func projectApproval(user, project string, src source) (string, error) {
	path, err := approvalPath(project, src.packageInfo.ID)
	if err != nil {
		return "", err
	}
	scope, err := os.OpenRoot(user)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer scope.Close()
	f, err := scope.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 256 {
		return "", errors.New("invalid private package approval")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 257))
	if err != nil {
		return "", err
	}
	var approval packageApproval
	if len(raw) > 256 || json.Unmarshal(raw, &approval) != nil {
		return "", errors.New("invalid package approval")
	}
	if approval.Version != src.packageInfo.Version {
		return "", nil
	}
	return approval.Digest, nil
}
