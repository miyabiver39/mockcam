package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MediaDirEnv names the environment variable that overrides the directory
// file sources may be read from.
const MediaDirEnv = "MOCKCAM_MEDIA_DIR"

// mediaExtensions are the file types offered as video sources.
var mediaExtensions = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".ts": true, ".avi": true,
	".webm": true, ".m4v": true, ".h264": true, ".h265": true, ".264": true, ".265": true,
}

// MediaDir returns the directory that holds file sources.
func MediaDir() string {
	if dir := os.Getenv(MediaDirEnv); dir != "" {
		return filepath.Clean(dir)
	}
	if os.PathSeparator == '\\' {
		return "media"
	}
	return "/media"
}

// ResolveMediaPath maps a profile's source_path (a name relative to MediaDir,
// or an absolute path inside it) to a path on disk. Paths that leave the media
// directory are rejected, so a management client cannot stream arbitrary files.
func ResolveMediaPath(source string) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", errors.New("source_path is empty")
	}
	root, err := filepath.Abs(MediaDir())
	if err != nil {
		return "", err
	}
	path := filepath.FromSlash(source)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	// Resolve symlinks when the file exists, so a link cannot point outside.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
			root, path = realRoot, real
		}
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source_path %q must be a file inside the media directory %s", source, MediaDir())
	}
	return path, nil
}

// ListMedia returns the video files in MediaDir (one level of subdirectories
// included), as slash-separated names relative to it. A missing directory
// yields an empty list.
func ListMedia() []string {
	root := MediaDir()
	out := []string{}
	for _, pattern := range []string{"*", filepath.Join("*", "*")} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			continue
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || info.IsDir() || !mediaExtensions[strings.ToLower(filepath.Ext(m))] {
				continue
			}
			if rel, err := filepath.Rel(root, m); err == nil {
				out = append(out, filepath.ToSlash(rel))
			}
		}
	}
	sort.Strings(out)
	return out
}
