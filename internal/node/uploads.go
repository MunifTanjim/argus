package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/MunifTanjim/argus/internal/api"
)

const (
	uploadMaxTotal      = 64 << 20
	uploadTTL           = time.Hour
	uploadSweepInterval = uploadTTL / 4
)

type uploadEntry struct {
	sessionID string
	path      string
	size      int64
	created   time.Time
}

// uploadStore holds uploaded images on disk until they expire, are removed, or
// are evicted to stay under a total size.
type uploadStore struct {
	dir      string
	maxTotal int64
	ttl      time.Duration
	now      func() time.Time
	newID    func() string

	mu      sync.Mutex
	entries map[string]*uploadEntry
	total   int64
	swept   bool
}

func newUploadStore(dir string, maxTotal int64, ttl time.Duration, now func() time.Time) *uploadStore {
	return &uploadStore{
		dir: dir, maxTotal: maxTotal, ttl: ttl, now: now, newID: newID,
		entries: map[string]*uploadEntry{},
	}
}

// uploadDir picks the upload dir: under runtimeDir, or a per-user dir under
// tempDir when that path has whitespace. Claude attaches pasted paths only
// when each space-separated piece is a whole path.
func uploadDir(runtimeDir, tempDir string) string {
	dir := filepath.Join(runtimeDir, "uploads")
	if !hasWhitespace(dir) {
		return dir
	}
	return filepath.Join(tempDir, fmt.Sprintf("argus-%d-uploads", os.Getuid()))
}

func hasWhitespace(s string) bool {
	return strings.IndexFunc(s, unicode.IsSpace) >= 0
}

// ensureUploadDir creates dir 0700 if missing, and refuses it unless it is a
// real directory, not a symlink, owned by this user with mode 0700.
func ensureUploadDir(dir string) error {
	if hasWhitespace(dir) {
		return errors.New("upload directory path contains whitespace")
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		fi, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("upload directory is not a directory")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return errors.New("upload directory is not owned by this user")
	}
	if fi.Mode().Perm() != 0o700 {
		return fmt.Errorf("upload directory mode is %v, want 0700", fi.Mode().Perm())
	}
	return nil
}

// clearStaleUploads removes regular files left by an earlier run; ids are only
// held in memory, so they can never be reached again. Symlinks are not followed.
func clearStaleUploads(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// Put stores an image for a session and returns its opaque id.
func (u *uploadStore) Put(sessionID string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("empty upload")
	}
	if len(data) > api.MaxUploadSize {
		return "", fmt.Errorf("upload exceeds %d bytes", api.MaxUploadSize)
	}
	ext, ok := api.ImageExts[http.DetectContentType(data)]
	if !ok {
		return "", errors.New("unsupported file type")
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	if err := ensureUploadDir(u.dir); err != nil {
		return "", err
	}
	u.sweepLocked()
	u.evictLocked(int64(len(data)))

	id := u.newID()
	path := filepath.Join(u.dir, id+ext)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	u.entries[id] = &uploadEntry{sessionID: sessionID, path: path, size: int64(len(data)), created: u.now()}
	u.total += int64(len(data))
	return id, nil
}

// Path returns the file path for an id uploaded by sessionID.
func (u *uploadStore) Path(sessionID, id string) (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	e, ok := u.entries[id]
	if !ok || e.sessionID != sessionID {
		return "", false
	}
	if u.now().Sub(e.created) > u.ttl {
		u.removeLocked(id)
		return "", false
	}
	return e.path, true
}

// Remove deletes an upload.
func (u *uploadStore) Remove(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.removeLocked(id)
}

func (u *uploadStore) removeLocked(id string) {
	e, ok := u.entries[id]
	if !ok {
		return
	}
	_ = os.Remove(e.path)
	u.total -= e.size
	delete(u.entries, id)
}

// run clears files left by an earlier run, then drops expired uploads every
// interval until ctx is done.
func (u *uploadStore) run(ctx context.Context, every time.Duration) {
	u.sweep()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.expire()
		}
	}
}

// sweep clears stale files once, if the upload dir exists and is safe. A
// missing dir has nothing to clear.
func (u *uploadStore) sweep() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.swept {
		return
	}
	if _, err := os.Lstat(u.dir); errors.Is(err, os.ErrNotExist) {
		u.swept = true
		return
	}
	if ensureUploadDir(u.dir) == nil {
		u.sweepLocked()
	}
}

func (u *uploadStore) sweepLocked() {
	if !u.swept {
		clearStaleUploads(u.dir)
		u.swept = true
	}
}

// expire drops expired uploads.
func (u *uploadStore) expire() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.expireLocked()
}

func (u *uploadStore) expireLocked() {
	now := u.now()
	for id, e := range u.entries {
		if now.Sub(e.created) > u.ttl {
			u.removeLocked(id)
		}
	}
}

// evictLocked drops expired uploads, then the oldest until adding incoming
// bytes fits under maxTotal.
func (u *uploadStore) evictLocked(incoming int64) {
	u.expireLocked()
	for u.total+incoming > u.maxTotal && len(u.entries) > 0 {
		oldest := ""
		for id, e := range u.entries {
			if oldest == "" || e.created.Before(u.entries[oldest].created) {
				oldest = id
			}
		}
		u.removeLocked(oldest)
	}
}

func (d *Node) handleFileUpload(ctx context.Context, params json.RawMessage) (any, error) {
	p, ok := api.CBORParams[api.FileUploadParams](ctx)
	if !ok {
		var err error
		if p, err = api.Decode[api.FileUploadParams](params); err != nil {
			return nil, err
		}
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, fmt.Errorf("unknown session: %s", p.SessionID)
	}
	if _, ok := d.imagePrompter(s); !ok {
		return nil, fmt.Errorf("%s: %w", s.ID, api.ErrCannotAttachImage)
	}
	id, err := d.uploads.Put(p.SessionID, p.Data)
	if err != nil {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: err.Error()}
	}
	return api.FileUploadResult{ID: id}, nil
}
