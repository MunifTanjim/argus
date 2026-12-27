package node

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

var (
	pngData  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 16)...)
	jpegData = append([]byte("\xff\xd8\xff\xe0"), make([]byte, 16)...)
	gifData  = append([]byte("GIF89a"), make([]byte, 16)...)
	webpData = append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), make([]byte, 16)...)
)

func testUploadStore(t *testing.T, maxTotal int64, now func() time.Time) (*uploadStore, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "uploads")
	return newUploadStore(dir, maxTotal, time.Hour, now), dir
}

func TestUploadStorePutAcceptsImageTypes(t *testing.T) {
	u, dir := testUploadStore(t, 1<<20, time.Now)
	cases := map[string]struct {
		data []byte
		ext  string
	}{
		"png":  {pngData, ".png"},
		"jpeg": {jpegData, ".jpg"},
		"gif":  {gifData, ".gif"},
		"webp": {webpData, ".webp"},
	}
	for name, c := range cases {
		id, err := u.Put("s1", c.data)
		if err != nil {
			t.Fatalf("%s: Put: %v", name, err)
		}
		p, ok := u.Path("s1", id)
		if !ok {
			t.Fatalf("%s: Path not found", name)
		}
		if !filepath.IsAbs(p) || filepath.Dir(p) != dir || filepath.Ext(p) != c.ext {
			t.Errorf("%s: path = %q", name, p)
		}
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, c.data) {
			t.Errorf("%s: content mismatch (err %v)", name, err)
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: file mode = %v", name, fi.Mode().Perm())
		}
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v", fi.Mode().Perm())
	}
}

func TestUploadStoreRejectsNonImageAndOversize(t *testing.T) {
	u, _ := testUploadStore(t, 64<<20, time.Now)
	big := append(append([]byte{}, pngData...), make([]byte, api.MaxUploadSize)...)
	for name, data := range map[string][]byte{
		"text":     []byte("hello"),
		"oversize": big,
		"empty":    nil,
	} {
		if _, err := u.Put("s1", data); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestUploadStoreScopesBySession(t *testing.T) {
	u, _ := testUploadStore(t, 1<<20, time.Now)
	id, err := u.Put("s1", pngData)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := u.Path("other", id); ok {
		t.Error("other session resolved the id")
	}
	if _, ok := u.Path("s1", "nope"); ok {
		t.Error("unknown id resolved")
	}
}

func TestUploadStoreRemove(t *testing.T) {
	u, _ := testUploadStore(t, 1<<20, time.Now)
	id, _ := u.Put("s1", pngData)
	p, _ := u.Path("s1", id)
	u.Remove(id)
	if _, ok := u.Path("s1", id); ok {
		t.Error("id still resolves after Remove")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("file still present: %v", err)
	}
}

func TestUploadStoreExpiresAndEvicts(t *testing.T) {
	t.Run("expiry", func(t *testing.T) {
		now := time.Unix(1000, 0)
		u, _ := testUploadStore(t, 1<<20, func() time.Time { return now })
		id, _ := u.Put("s1", pngData)
		p, _ := u.Path("s1", id)
		now = now.Add(time.Hour + time.Second)
		if _, ok := u.Path("s1", id); ok {
			t.Error("expired id still resolves")
		}
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expired file still present: %v", err)
		}
	})
	t.Run("size", func(t *testing.T) {
		now := time.Unix(1000, 0)
		u, _ := testUploadStore(t, int64(2*len(pngData)), func() time.Time { return now })
		a, _ := u.Put("s1", pngData)
		now = now.Add(time.Second)
		b, _ := u.Put("s1", pngData)
		now = now.Add(time.Second)
		pa, _ := u.Path("s1", a)
		c, err := u.Put("s1", pngData)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := u.Path("s1", a); ok {
			t.Error("oldest not evicted")
		}
		if _, err := os.Stat(pa); !os.IsNotExist(err) {
			t.Errorf("evicted file still present: %v", err)
		}
		for _, id := range []string{b, c} {
			if _, ok := u.Path("s1", id); !ok {
				t.Errorf("%s evicted unexpectedly", id)
			}
		}
	})
}

func TestUploadStoreNeverOverwritesOrFollowsSymlink(t *testing.T) {
	u, dir := testUploadStore(t, 1<<20, time.Now)
	u.newID = func() string { return "fixed" }
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "fixed.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Put("s1", pngData); err == nil {
		t.Fatal("Put through symlink succeeded")
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("symlink target modified: %q", got)
	}
}

func TestHandleFileUploadJSONAndCBOR(t *testing.T) {
	d := newTestNode(t)
	d.uploads, _ = testUploadStore(t, 1<<20, time.Now)
	d.adapters["claude"] = &fakeImagePrompter{canAttach: true}
	// The images are pasted into the pane, so the pane's mux must paste them.
	d.clients[session.TmuxServerDefault] = tmux.New("upload-test")
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{
		HasPane: true, Server: session.TmuxServerDefault, PaneID: "%1",
		AgentSessionID: "s1", Frontend: session.FrontendTmux,
	}})
	var sid string
	for _, s := range d.reg.Snapshot() {
		sid = s.ID
	}
	if sid == "" {
		t.Fatal("session not registered")
	}

	check := func(t *testing.T, res any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		id := res.(api.FileUploadResult).ID
		p, ok := d.uploads.Path(sid, id)
		if !ok {
			t.Fatal("id does not resolve")
		}
		if got, _ := os.ReadFile(p); !bytes.Equal(got, pngData) {
			t.Error("content mismatch")
		}
	}

	t.Run("json", func(t *testing.T) {
		params, _ := json.Marshal(api.FileUploadParams{SessionID: sid, Data: pngData})
		res, err := d.handleFileUpload(context.Background(), params)
		check(t, res, err)
	})
	t.Run("cbor", func(t *testing.T) {
		b, err := api.CBORMarshal(api.FileUploadParams{SessionID: sid, Data: pngData})
		if err != nil {
			t.Fatal(err)
		}
		ctx, rerr := api.WithCBORParams(context.Background(), api.MethodFileUpload, b)
		if rerr != nil {
			t.Fatal(rerr)
		}
		res, err := d.handleFileUpload(ctx, nil)
		check(t, res, err)
	})
	t.Run("unknown session", func(t *testing.T) {
		params, _ := json.Marshal(api.FileUploadParams{SessionID: "nope", Data: pngData})
		_, err := d.handleFileUpload(context.Background(), params)
		if err == nil || err.Error() != "unknown session: nope" {
			t.Errorf("err = %v", err)
		}
	})
}

func TestUploadStoreClearsStaleFilesAtStart(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "old.png")
	if err := os.WriteFile(stale, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.png")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	u := newUploadStore(dir, 1<<20, time.Hour, time.Now)
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("constructor removed stale file: %v", err)
	}
	id, err := u.Put("s1", pngData)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file remains: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Error("file outside dir was touched")
	}
	if _, ok := u.Path("s1", id); !ok {
		t.Error("new upload swept")
	}
	if _, err := u.Put("s1", pngData); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.Path("s1", id); !ok {
		t.Error("second Put swept earlier upload")
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("dir removed: %v", err)
	}
}

func TestUploadDirAvoidsWhitespace(t *testing.T) {
	tmp := t.TempDir()
	if got, want := uploadDir("/run/user/1/argus", tmp), "/run/user/1/argus/uploads"; got != want {
		t.Errorf("uploadDir = %q, want %q", got, want)
	}
	want := filepath.Join(tmp, fmt.Sprintf("argus-%d-uploads", os.Getuid()))
	if got := uploadDir("/Users/me/Library/Application Support/argus", tmp); got != want {
		t.Errorf("uploadDir = %q, want %q", got, want)
	}
}

func TestUploadStoreRefusesUnsafeDir(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	wide := filepath.Join(root, "wide")
	if err := os.Mkdir(wide, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(root, "has space")
	for name, dir := range map[string]string{"symlink": link, "wide mode": wide, "whitespace": spaced} {
		u := newUploadStore(dir, 1<<20, time.Hour, time.Now)
		if _, err := u.Put("s1", pngData); err == nil {
			t.Errorf("%s: Put succeeded", name)
		}
		if entries, _ := os.ReadDir(real); len(entries) != 0 {
			t.Errorf("%s: wrote through the symlink", name)
		}
	}
	if fi, err := os.Stat(wide); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("wide dir mode changed: %v %v", fi.Mode().Perm(), err)
	}
	if _, err := os.Lstat(spaced); !os.IsNotExist(err) {
		t.Errorf("whitespace dir created: %v", err)
	}
}

func TestUploadStoreRunSweepsAtStartAndExpires(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "old.png")
	if err := os.WriteFile(stale, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	now := time.Unix(1000, 0)
	u := newUploadStore(dir, 1<<20, time.Hour, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	u.sweep()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file remains: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Error("file outside dir was touched")
	}

	id, err := u.Put("s1", pngData)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := u.Path("s1", id)
	mu.Lock()
	now = now.Add(time.Hour + time.Second)
	mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		u.run(ctx, time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expired upload not removed by run")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after cancel")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.entries) != 0 || u.total != 0 {
		t.Errorf("entries = %d, total = %d", len(u.entries), u.total)
	}
}

func TestUploadStoreSweepSkipsMissingAndUnsafeDir(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	newUploadStore(missing, 1<<20, time.Hour, time.Now).sweep()
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("sweep created the dir: %v", err)
	}

	wide := filepath.Join(root, "wide")
	if err := os.Mkdir(wide, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o755); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(wide, "old.png")
	if err := os.WriteFile(kept, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	newUploadStore(wide, 1<<20, time.Hour, time.Now).sweep()
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("sweep cleared an unsafe dir: %v", err)
	}
}
