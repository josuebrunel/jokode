package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/appdir"
	"github.com/josuebrunel/jokod/internal/domain"
)

const checkpointKeep = 20

var ErrNoCheckpoint = errors.New("no checkpoints to undo")

type CheckpointMeta struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id,omitempty"`
	Turn      int       `json:"turn"`
	CreatedAt time.Time `json:"created_at"`
	Project   string    `json:"project"`
	Files     int       `json:"files"`
	Dirs      []string  `json:"dirs,omitempty"`
}

func projectDirForRoot(root *os.Root) string {
	if root != nil {
		if name := root.Name(); name != "" {
			if abs, err := filepath.Abs(name); err == nil {
				return abs
			}
			return filepath.Clean(name)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	if abs, err := filepath.Abs(wd); err == nil {
		return abs
	}
	return wd
}

func checkpointBaseDir(projectDir string) (string, error) {
	base, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		abs = filepath.Clean(projectDir)
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(base, "checkpoints", hex.EncodeToString(sum[:8])), nil
}

func newCheckpointID(baseDir string, now time.Time) string {
	stamp := now.UnixNano()
	for {
		id := fmt.Sprintf("%020d", stamp)
		if _, err := os.Stat(filepath.Join(baseDir, id)); os.IsNotExist(err) {
			return id
		}
		stamp++
	}
}

// createCheckpoint snapshots regular files in the project tree before a turn
// that may change files. It skips .git, .jokod, vendor, node_modules and
// symlinks (the same boundaries as project navigation).
func createCheckpoint(root *os.Root, projectDir, sessionID string, turn int) (*CheckpointMeta, error) {
	if root == nil {
		return nil, fmt.Errorf("workspace root is not available")
	}
	baseDir, err := checkpointBaseDir(projectDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp(baseDir, ".tmp-")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	filesDir := filepath.Join(tmpDir, "files")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return nil, err
	}
	meta := CheckpointMeta{
		ID:        newCheckpointID(baseDir, time.Now()),
		SessionID: sessionID,
		Turn:      turn,
		CreatedAt: time.Now().UTC(),
		Project:   projectDir,
	}
	var copyErr error
	err = walkProject(root, ".", nil, func(rel string, info os.FileInfo) bool {
		if info.IsDir() {
			if rel != "." {
				meta.Dirs = append(meta.Dirs, rel)
			}
			return true
		}
		if !info.Mode().IsRegular() {
			return true
		}
		src, err := root.Open(rel)
		if err != nil {
			copyErr = fmt.Errorf("read %s: %w", rel, err)
			return false
		}
		dstPath := filepath.Join(filesDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			_ = src.Close()
			copyErr = err
			return false
		}
		dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			_ = src.Close()
			copyErr = err
			return false
		}
		_, err = io.Copy(dst, src)
		closeErr := dst.Close()
		_ = src.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			copyErr = fmt.Errorf("copy %s: %w", rel, err)
			return false
		}
		_ = os.Chmod(dstPath, info.Mode().Perm())
		meta.Files++
		return true
	})
	if err != nil {
		return nil, err
	}
	if copyErr != nil {
		return nil, copyErr
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(tmpDir, "meta.json"), data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, filepath.Join(baseDir, meta.ID)); err != nil {
		return nil, err
	}
	cleanup = false
	pruneCheckpoints(baseDir, checkpointKeep)
	return &meta, nil
}

func pruneCheckpoints(baseDir string, keep int) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}
	var dirs []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dirs = append(dirs, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for i := keep; i < len(dirs); i++ {
		_ = os.RemoveAll(filepath.Join(baseDir, dirs[i]))
	}
}

func latestCheckpointDir(baseDir string) (string, *CheckpointMeta, error) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, ErrNoCheckpoint
		}
		return "", nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		dir := filepath.Join(baseDir, name)
		data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue
		}
		var meta CheckpointMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			continue
		}
		if meta.ID == "" {
			meta.ID = name
		}
		return dir, &meta, nil
	}
	return "", nil, ErrNoCheckpoint
}

// undoLatestCheckpoint restores the newest checkpoint for projectDir and
// consumes it so a repeated undo walks further back.
// CheckpointBaseDir returns the checkpoint directory for a project.
func CheckpointBaseDir(projectDir string) (string, error) { return checkpointBaseDir(projectDir) }

// LatestCheckpointDir returns the newest checkpoint directory and metadata.
func LatestCheckpointDir(baseDir string) (string, *CheckpointMeta, error) {
	return latestCheckpointDir(baseDir)
}

// CreateCheckpoint snapshots the workspace before a state-changing turn.
func CreateCheckpoint(root *os.Root, projectDir, sessionID string, turn int) (*CheckpointMeta, error) {
	return createCheckpoint(root, projectDir, sessionID, turn)
}

func undoLatestCheckpoint(root *os.Root, projectDir string) (*CheckpointMeta, error) {
	if root == nil {
		return nil, fmt.Errorf("workspace root is not available")
	}
	baseDir, err := checkpointBaseDir(projectDir)
	if err != nil {
		return nil, err
	}
	cpDir, meta, err := latestCheckpointDir(baseDir)
	if err != nil {
		return nil, err
	}
	filesDir := filepath.Join(cpDir, "files")
	snapshot := make(map[string]os.FileMode)
	snapshotDirs := make(map[string]bool)
	for _, dir := range meta.Dirs {
		snapshotDirs[dir] = true
	}
	err = filepath.WalkDir(filesDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(filesDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		snapshot[rel] = info.Mode().Perm()
		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			snapshotDirs[dir] = true
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	var currentFiles, currentDirs []string
	err = walkProject(root, ".", nil, func(rel string, info os.FileInfo) bool {
		if rel == "." {
			return true
		}
		if info.IsDir() {
			currentDirs = append(currentDirs, rel)
		} else if info.Mode().IsRegular() {
			currentFiles = append(currentFiles, rel)
		}
		return true
	})
	if err != nil {
		return nil, err
	}

	// Remove files created after the checkpoint.
	for _, rel := range currentFiles {
		if _, ok := snapshot[rel]; ok {
			continue
		}
		if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove %s: %w", rel, err)
		}
	}

	// Restore original files and recreate original directories.
	for _, rel := range sortedKeys(snapshot) {
		mode := snapshot[rel]
		if info, err := root.Lstat(rel); err == nil && info.IsDir() {
			if err := root.RemoveAll(rel); err != nil {
				return nil, fmt.Errorf("replace directory %s: %w", rel, err)
			}
		}
		if parent := path.Dir(rel); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return nil, fmt.Errorf("create directory %s: %w", parent, err)
			}
		}
		srcPath := filepath.Join(filesDir, filepath.FromSlash(rel))
		src, err := os.Open(srcPath)
		if err != nil {
			return nil, err
		}
		dst, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = src.Close()
			return nil, fmt.Errorf("restore %s: %w", rel, err)
		}
		_, copyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		_ = src.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("restore %s: %w", rel, copyErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("restore %s: %w", rel, closeErr)
		}
		if err := root.Chmod(rel, mode); err != nil {
			return nil, fmt.Errorf("chmod %s: %w", rel, err)
		}
	}
	dirs := make([]string, 0, len(snapshotDirs))
	for dir := range snapshotDirs {
		dirs = append(dirs, dir)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return pathDepth(dirs[i]) < pathDepth(dirs[j])
	})
	for _, dir := range dirs {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create directory %s: %w", dir, err)
		}
	}

	// Remove newly created empty directories, deepest first.
	sort.Slice(currentDirs, func(i, j int) bool {
		di, dj := pathDepth(currentDirs[i]), pathDepth(currentDirs[j])
		if di != dj {
			return di > dj
		}
		return currentDirs[i] > currentDirs[j]
	})
	for _, dir := range currentDirs {
		if snapshotDirs[dir] {
			continue
		}
		_ = root.Remove(dir)
	}
	if err := os.RemoveAll(cpDir); err != nil {
		return nil, fmt.Errorf("remove checkpoint: %w", err)
	}
	return meta, nil
}

func (a *Agent) shouldCreateCheckpoint(calls []domain.ToolCall) bool {
	if a == nil || a.Root == nil {
		return false
	}
	for _, tc := range calls {
		if !parallelToolCall(tc) {
			return true
		}
	}
	return false
}

func (a *Agent) createTurnCheckpoint(turn int) {
	if a == nil || a.Root == nil {
		return
	}
	meta, err := createCheckpoint(a.Root, projectDirForRoot(a.Root), a.SessionID, turn)
	if err != nil {
		a.Trace.Log("checkpoint.create.failed", map[string]any{"turn": turn, "error": err.Error()})
		if a.Send != nil {
			a.Send(WarnMsg("Could not create checkpoint: " + err.Error()))
		}
		return
	}
	a.Trace.Log("checkpoint.create", map[string]any{
		"id": meta.ID, "turn": turn, "files": meta.Files, "session_id": meta.SessionID,
	})
}

func (a *Agent) UndoLastCheckpoint() (*CheckpointMeta, error) {
	if a == nil || a.Root == nil {
		return nil, fmt.Errorf("workspace root is not available")
	}
	return undoLatestCheckpoint(a.Root, projectDirForRoot(a.Root))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func pathDepth(p string) int {
	if p == "." || p == "" {
		return 0
	}
	return strings.Count(p, "/") + 1
}

// UndoLatestCheckpoint restores the latest workspace checkpoint.
func UndoLatestCheckpoint(root *os.Root, projectDir string) (*CheckpointMeta, error) {
	return undoLatestCheckpoint(root, projectDir)
}
