package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

const maxListedSessions = 200

const sessionExt = ".jsonl"

var aiTitleMarker = []byte(`"type":"ai-title"`)

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

type sessionStore struct {
	projectsDir string
	workDir     string
}

// SetSessionStore points session listing at projectsDir (Claude Code's
// projects directory) and the project directory workDir. Unset, listing uses
// $CLAUDE_CONFIG_DIR/projects or ~/.claude/projects, and the current directory.
func (a *Adapter) SetSessionStore(projectsDir, workDir string) {
	a.store = sessionStore{projectsDir: projectsDir, workDir: workDir}
}

// projectDirName is how Claude Code names a project's folder under projects:
// every character outside [A-Za-z0-9] in the absolute path becomes "-".
func projectDirName(workDir string) string {
	return nonAlnum.ReplaceAllString(workDir, "-")
}

func (s sessionStore) resolve() (dir string, err error) {
	projects, work := s.projectsDir, s.workDir
	if projects == "" {
		base := os.Getenv("CLAUDE_CONFIG_DIR")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("claudecode: home directory: %w", err)
			}
			base = filepath.Join(home, ".claude")
		}
		projects = filepath.Join(base, "projects")
	}
	if work == "" {
		work, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("claudecode: working directory: %w", err)
		}
	}
	return filepath.Join(projects, projectDirName(work)), nil
}

// ListSessions returns the sessions Claude Code stored for the current
// project, newest first, at most 200. Each session is a <id>.jsonl file; the
// title is the last ai-title line, empty when there is none. A project with no
// stored sessions returns an empty list. Titles can hold prompt text and are
// never logged.
func (a *Adapter) ListSessions(ctx context.Context) ([]adapters.SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := a.store.resolve()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claudecode: read sessions: %w", err)
	}

	type found struct {
		id  string
		mod time.Time
	}
	var files []found
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, sessionExt) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, found{id: strings.TrimSuffix(name, sessionExt), mod: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].id < files[j].id
	})
	if len(files) > maxListedSessions {
		files = files[:maxListedSessions]
	}

	out := make([]adapters.SessionInfo, 0, len(files))
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out = append(out, adapters.SessionInfo{ID: f.id, Title: lastTitle(filepath.Join(dir, f.id+sessionExt))})
	}
	return out, nil
}

func lastTitle(path string) string {
	f, err := os.Open(path) //nolint:gosec // path is a directory entry under the Claude projects folder
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	title := ""
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, aiTitleMarker) {
			var rec struct {
				Type    string `json:"type"`
				AITitle string `json:"aiTitle"`
			}
			if json.Unmarshal(line, &rec) == nil && rec.Type == "ai-title" && rec.AITitle != "" {
				title = rec.AITitle
			}
		}
		if err != nil {
			return title
		}
	}
}
