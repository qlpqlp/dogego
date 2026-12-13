package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dogego/version"
)

type artifact struct {
	File     string `json:"file"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

type releaseManifest struct {
	Name            string     `json:"name"`
	Version         string     `json:"version"`
	CoreBaseVersion string     `json:"core_base_version"`
	Generated       string     `json:"generated"`
	Artifacts       []artifact `json:"artifacts"`
}

func runManifest(args []string) error {
	fset := newFlags("manifest")
	dist := fset.String("dist", "dist", "directory with release files")
	_ = fset.Parse(args)
	var arts []artifact
	err := filepath.WalkDir(*dist, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "work" && path != *dist {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		lname := strings.ToLower(name)
		if name == "checksums.txt" || name == "manifest.json" || strings.HasSuffix(lname, ".sha256") {
			return nil
		}
		platform, arch, kind := classify(name)
		if platform == "" {
			return nil
		}
		sum, size, err := fileSHA256(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path+".sha256", []byte(sum), 0o644); err != nil {
			return err
		}
		rel, _ := filepath.Rel(*dist, path)
		arts = append(arts, artifact{
			File: filepath.ToSlash(rel), Name: name,
			Platform: platform, Arch: arch, Kind: kind,
			Size: size, SHA256: sum,
		})
		return nil
	})
	if err != nil {
		return err
	}
	if len(arts) == 0 {
		return fmt.Errorf("manifest: no release files under %s", *dist)
	}
	sort.Slice(arts, func(i, j int) bool { return arts[i].File < arts[j].File })
	var sums strings.Builder
	for _, a := range arts {
		fmt.Fprintf(&sums, "%s  %s\n", a.SHA256, a.Name)
	}
	if err := os.WriteFile(filepath.Join(*dist, "checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		return err
	}
	m := releaseManifest{
		Name:            version.ClientName,
		Version:         releaseVersion(),
		CoreBaseVersion: version.CoreBaseVersion,
		Generated:       time.Now().UTC().Format(time.RFC3339),
		Artifacts:       arts,
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dist, "manifest.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("manifest: %d artifacts in %s\n", len(arts), *dist)
	return nil
}

// classify maps release file names (see packaging/README) to platform, arch and kind.
func classify(name string) (platform, arch, kind string) {
	l := strings.ToLower(name)
	if !strings.Contains(l, "dogego") {
		return "", "", ""
	}
	switch {
	case strings.Contains(l, "arm64") || strings.Contains(l, "aarch64"):
		arch = "arm64"
	case strings.Contains(l, "amd64") || strings.Contains(l, "x86_64") || strings.Contains(l, "x64"):
		arch = "amd64"
	default:
		return "", "", ""
	}
	switch {
	case strings.Contains(l, "setup") && strings.HasSuffix(l, ".exe"):
		return "windows", arch, "installer"
	case strings.HasSuffix(l, ".dmg"):
		return "macos", arch, "disk-image"
	case strings.HasSuffix(l, ".deb"):
		return "linux", arch, "deb"
	case strings.HasSuffix(l, ".rpm"):
		return "linux", arch, "rpm"
	case strings.HasSuffix(l, ".appimage"):
		return "linux", arch, "appimage"
	case strings.Contains(l, "windows"):
		return "windows", arch, "binary"
	case strings.Contains(l, "darwin"):
		return "macos", arch, "binary"
	case strings.Contains(l, "linux"):
		return "linux", arch, "binary"
	}
	return "", "", ""
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
