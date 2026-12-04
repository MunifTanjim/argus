package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/transcript"
)

const (
	transcriptDiskVersion = 1
	transcriptDiskKeep    = 50
	staleTempAge          = time.Minute
)

// transcriptDisk caches transcripts on disk, one file per key.
type transcriptDisk struct {
	dir  string
	keep int
}

type transcriptDiskFile struct {
	Version        int                `json:"version"`
	AgentSessionID string             `json:"agentSessionId"`
	Entries        []transcript.Entry `json:"entries"`
}

func newTranscriptDisk() *transcriptDisk {
	return &transcriptDisk{dir: config.GetCachePath("transcripts"), keep: transcriptDiskKeep}
}

func (d *transcriptDisk) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(d.dir, hex.EncodeToString(sum[:])+".json")
}

// load returns the cached entries for key. A file saved under a different
// non-empty agent session id is ignored; unreadable or unknown-version files
// are deleted.
func (d *transcriptDisk) load(key, agentSessionID string) ([]transcript.Entry, bool) {
	p := d.path(key)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var f transcriptDiskFile
	if err := json.Unmarshal(data, &f); err != nil || f.Version != transcriptDiskVersion {
		_ = os.Remove(p)
		return nil, false
	}
	if f.AgentSessionID != "" && agentSessionID != "" && f.AgentSessionID != agentSessionID {
		return nil, false
	}
	return f.Entries, true
}

// save writes the entries atomically, then evicts old files.
func (d *transcriptDisk) save(key, agentSessionID string, entries []transcript.Entry) error {
	data, err := json.Marshal(transcriptDiskFile{
		Version:        transcriptDiskVersion,
		AgentSessionID: agentSessionID,
		Entries:        entries,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(d.dir, "*.json.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), d.path(key)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	d.evict()
	return nil
}

func (d *transcriptDisk) evict() {
	ents, err := os.ReadDir(d.dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || e.IsDir() {
			continue
		}
		p := filepath.Join(d.dir, e.Name())
		switch {
		case strings.HasSuffix(e.Name(), ".json.tmp"):
			if time.Since(info.ModTime()) > staleTempAge {
				_ = os.Remove(p)
			}
		case strings.HasSuffix(e.Name(), ".json"):
			files = append(files, file{p, info.ModTime()})
		}
	}
	if len(files) <= d.keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files[d.keep:] {
		_ = os.Remove(f.path)
	}
}
