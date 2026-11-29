package builder

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ContextHashLabel is the image label recording which runner build context
// (the docker/ folder) a local-github-runner image was built from.
const ContextHashLabel = "runzero.context-hash"

// ContextHash fingerprints a Docker build context: SHA-256 over every regular
// file under dir (dot-directories skipped), ordered by slash-separated relative
// path, each fed as path NUL content NUL. Returns the first 12 hex chars.
func ContextHash(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}

	var files []string
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	rels := make(map[string]string, len(files))
	keys := make([]string, 0, len(files))
	for _, f := range files {
		rel, err := filepath.Rel(dir, f)
		if err != nil {
			return "", err
		}
		rel = filepath.ToSlash(rel)
		rels[rel] = f
		keys = append(keys, rel)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, rel := range keys {
		data, err := os.ReadFile(rels[rel])
		if err != nil {
			return "", err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// findDockerDir locates the runner build context (the folder holding the
// runner Dockerfile), on the host or mounted into the autoscaler container.
func findDockerDir() string {
	for _, cand := range []string{"docker", "/workspace/docker", "../docker"} {
		if _, err := os.Stat(filepath.Join(cand, "Dockerfile")); err == nil {
			return cand
		}
	}
	return "docker"
}

// containerBuildArgs returns the `docker` arguments building the runner image
// for arch from dir, labelled with the context hash when one is known.
func containerBuildArgs(arch, dir, hash string) []string {
	args := []string{"build", "--platform", "linux/" + arch, "-t", "local-github-runner:" + arch}
	if hash != "" {
		args = append(args, "--label", ContextHashLabel+"="+hash)
	}
	return append(args, dir)
}
