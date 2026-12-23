// Package localoverlay reads and applies package-scoped plans in a caller-owned
// local checkout. It performs no network operations.
package localoverlay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
	"github.com/arran4/gentoo-overlay-publisher/overlay"
	"github.com/arran4/gentoo-overlay-publisher/version"
)

const maxFileSize = 8 << 20

// Checkout points to a local overlay directory controlled exclusively by the
// caller for the duration of planning and application. Base identifies the
// revision the caller checked out; it does not resolve or fetch a Git revision.
// The caller owns checkout, commit, push and review operations.
type Checkout struct {
	Directory string
	Base      string
}

// Read gathers the complete package tree, overlay layout and relevant cache
// entries into the snapshot expected by overlay.Plan.
func (c Checkout) Read(policy config.Resolved) (overlay.Snapshot, error) {
	root, err := os.OpenRoot(c.Directory)
	if err != nil {
		return overlay.Snapshot{}, fmt.Errorf("open local overlay directory: %w", err)
	}
	defer root.Close()
	files := make(map[string][]byte)
	packageDir := policy.PackageDir()
	if !safeName(packageDir) || policy.OverlayPath != "" && !safeName(policy.OverlayPath) {
		return overlay.Snapshot{}, errors.New("invalid local overlay package path")
	}
	if exists, err := inspectPath(root, packageDir, true); err != nil {
		return overlay.Snapshot{}, err
	} else if exists {
		if err := fs.WalkDir(root.FS(), packageDir, func(name string, item fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if item.IsDir() {
				return nil
			}
			if !safeName(name) || !item.Type().IsRegular() {
				return errors.New("package contains a non-regular file or unsafe name")
			}
			data, err := readFile(root, name)
			if err == nil {
				files[name] = data
			}
			return err
		}); err != nil {
			return overlay.Snapshot{}, fmt.Errorf("read complete package tree: %w", err)
		}
	}

	layout := path.Join(policy.OverlayPath, "metadata/layout.conf")
	if present, err := inspectPath(root, layout, false); err != nil {
		return overlay.Snapshot{}, err
	} else if present {
		files[layout], err = readFile(root, layout)
		if err != nil {
			return overlay.Snapshot{}, err
		}
	}

	cacheDir := path.Join(policy.OverlayPath, "metadata/md5-cache", policy.Category)
	if present, err := inspectPath(root, cacheDir, true); err != nil {
		return overlay.Snapshot{}, err
	} else if present {
		entries, err := fs.ReadDir(root.FS(), cacheDir)
		if err != nil {
			return overlay.Snapshot{}, fmt.Errorf("read existing package cache: %w", err)
		}
		pkg := policy.PackageName()
		for _, entry := range entries {
			if !isPackageCacheEntry(pkg, entry.Name()) {
				continue
			}
			if !entry.Type().IsRegular() {
				return overlay.Snapshot{}, errors.New("package cache contains a non-regular entry")
			}
			name := path.Join(cacheDir, entry.Name())
			files[name], err = readFile(root, name)
			if err != nil {
				return overlay.Snapshot{}, err
			}
		}
	}

	hash := sha256.New()
	fmt.Fprintf(hash, "%d:%s", len(c.Base), c.Base)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(hash, "%d:%s%d:", len(name), name, len(files[name]))
		hash.Write(files[name])
	}
	return overlay.Snapshot{Revision: fmt.Sprintf("%x", hash.Sum(nil)), Complete: true, Files: files}, nil
}

func readFile(root *os.Root, name string) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open overlay file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileSize {
		return nil, errors.New("overlay file changed type or exceeds the supported size")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileSize+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errors.New("could not read complete overlay file")
	}
	return data, nil
}

func safeName(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00\r\n") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func inspectPath(root *os.Root, name string, directory bool) (bool, error) {
	if !safeName(name) {
		return false, errors.New("unsafe overlay file path")
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("inspect overlay path: %w", err)
		}
		if directory || i < len(parts)-1 {
			if !info.IsDir() {
				return false, errors.New("overlay path traverses a non-directory or symbolic link")
			}
		} else if !info.Mode().IsRegular() {
			return false, errors.New("overlay path refers to a non-regular file or symbolic link")
		}
	}
	return true, nil
}

// Apply checks the snapshot before staging the patch and again before writing.
// Git checks patch preimages and rejects paths through symbolic links.
func (c Checkout) Apply(ctx context.Context, policy config.Resolved, plan overlay.ChangeSet) error {
	fresh, err := c.Read(policy)
	if err != nil {
		return err
	}
	if err := plan.Validate(fresh); err != nil {
		return err
	}
	if len(plan.Edits) == 0 {
		return nil
	}
	staging, err := os.MkdirTemp("", "gentoo-overlay-patch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, side := range []string{"old", "new"} {
		if err := os.Mkdir(filepath.Join(staging, side), 0o700); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(c.Directory)
	if err != nil {
		return err
	}
	defer root.Close()

	for _, edit := range plan.Edits {
		if !AllowedEdit(policy, edit.Path) {
			return errors.New("change set includes an unrelated path")
		}
		present, err := inspectPath(root, edit.Path, false)
		if err != nil {
			return err
		}
		old, recorded := fresh.Files[edit.Path]
		if present != recorded || edit.Delete && !recorded {
			return errors.New("target file existence changed after planning")
		}
		mode := fs.FileMode(0o644)
		if present {
			info, err := root.Lstat(edit.Path)
			if err != nil {
				return err
			}
			if info.Mode()&0o111 != 0 {
				mode = 0o755
			}
			if err := writeStaged(staging, "old", edit.Path, old, mode); err != nil {
				return err
			}
		}
		if !edit.Delete {
			if err := writeStaged(staging, "new", edit.Path, edit.Data, mode); err != nil {
				return err
			}
		}
	}
	cmd := gitCommand(ctx, "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", "old", "new")
	cmd.Dir = staging
	delta, err := cmd.Output()
	if e := new(exec.ExitError); err != nil && (!errors.As(err, &e) || e.ExitCode() != 1) {
		return errors.New("could not prepare local overlay patch")
	}
	if len(delta) == 0 {
		return nil
	}
	// The patch preimages cover edited files. Layout and retained versions can
	// also affect planning even though the patch leaves them untouched.
	ready, err := c.Read(policy)
	if err != nil {
		return err
	}
	if err := plan.Validate(ready); err != nil {
		return err
	}
	cmd = gitCommand(ctx, "apply", "-p2", "--whitespace=nowarn")
	cmd.Dir = c.Directory
	cmd.Stdin = bytes.NewReader(delta)
	if err := cmd.Run(); err != nil {
		return errors.New("local overlay patch did not apply; check for concurrent changes and replan")
	}
	return nil
}

func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(env string) bool {
		return strings.HasPrefix(env, "GIT_") || strings.HasPrefix(env, "GENTOO_OVERLAY_TOKEN=") ||
			strings.HasPrefix(env, "GENTOO_SOURCE_TOKEN=")
	})
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd
}

func writeStaged(dir, side, filename string, data []byte, mode fs.FileMode) error {
	full := filepath.Join(dir, side, filepath.FromSlash(filename))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return os.WriteFile(full, data, mode)
}

// AllowedEdit reports whether a path is in the selected package or its cache.
func AllowedEdit(policy config.Resolved, name string) bool {
	if !safeName(name) {
		return false
	}
	if strings.HasPrefix(name, policy.PackageDir()+"/") {
		return true
	}
	cache := path.Join(policy.OverlayPath, "metadata/md5-cache", policy.Category)
	return path.Dir(name) == cache && isPackageCacheEntry(policy.PackageName(), path.Base(name))
}

func isPackageCacheEntry(pkg, name string) bool {
	value, ok := strings.CutPrefix(name, pkg+"-")
	if !ok {
		return false
	}
	_, err := version.Parse(value)
	return err == nil
}
