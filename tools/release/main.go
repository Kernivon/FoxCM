// Command release builds self-contained FoxCM distribution archives.
//
// It cross-compiles the server for Windows amd64, Linux amd64 and Linux arm64,
// bundles config.env, static assets and templates, and writes a SHA256SUMS file.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type target struct {
	goos   string
	goarch string
	ext    string
	format string
}

var targets = []target{
	{goos: "windows", goarch: "amd64", ext: ".exe", format: "zip"},
	{goos: "linux", goarch: "amd64", format: "tar.gz"},
	{goos: "linux", goarch: "arm64", format: "tar.gz"},
}

var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]*$`)

func main() {
	root := flag.String("root", ".", "repository root")
	out := flag.String("out", "", "output directory (default <root>/build/release)")
	versionFlag := flag.String("version", "", "release version (default contents of VERSION)")
	flag.Parse()

	if err := run(*root, *out, *versionFlag); err != nil {
		fmt.Fprintln(os.Stderr, "release build failed:", err)
		os.Exit(1)
	}
}

func run(root, out, version string) error {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if version == "" {
		data, err := os.ReadFile(filepath.Join(absoluteRoot, "VERSION"))
		if err != nil {
			return fmt.Errorf("read VERSION: %w", err)
		}
		version = strings.TrimSpace(string(data))
	}
	if !versionPattern.MatchString(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	if out == "" {
		out = filepath.Join(absoluteRoot, "build", "release")
	}
	absoluteOut, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	stageRoot := filepath.Join(absoluteRoot, "build", "stage")
	if err := os.RemoveAll(stageRoot); err != nil {
		return fmt.Errorf("clean staging directory: %w", err)
	}
	if err := os.MkdirAll(absoluteOut, 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(stageRoot, 0755); err != nil {
		return err
	}
	defer os.RemoveAll(stageRoot)

	archives := make([]string, 0, len(targets))
	for _, item := range targets {
		name := fmt.Sprintf("foxcm-%s-%s-%s", version, item.goos, item.goarch)
		stage := filepath.Join(stageRoot, name)
		if err := os.MkdirAll(stage, 0755); err != nil {
			return err
		}
		binaryName := "foxcm" + item.ext
		fmt.Printf("building %s (%s/%s)...\n", name, item.goos, item.goarch)
		if err := buildBinary(absoluteRoot, filepath.Join(stage, binaryName), version, item); err != nil {
			return err
		}
		for _, file := range []string{"config.env", "README.md", "CHANGELOG.md", "LICENSE", "VERSION"} {
			if err := copyFile(filepath.Join(absoluteRoot, file), filepath.Join(stage, file), 0644); err != nil {
				return err
			}
		}
		if err := copyStatic(filepath.Join(absoluteRoot, "static"), filepath.Join(stage, "static")); err != nil {
			return err
		}
		if err := copyTree(filepath.Join(absoluteRoot, "internal", "foxcm", "templates"), filepath.Join(stage, "templates")); err != nil {
			return err
		}

		archiveName := name + "." + item.format
		archivePath := filepath.Join(absoluteOut, archiveName)
		var err error
		if item.format == "zip" {
			err = writeZip(stage, name, archivePath, binaryName)
		} else {
			err = writeTarGz(stage, name, archivePath, binaryName)
		}
		if err != nil {
			return err
		}
		archives = append(archives, archivePath)
	}

	sort.Strings(archives)
	if err := writeChecksums(absoluteOut, archives); err != nil {
		return err
	}
	fmt.Printf("release %s complete: %s\n", version, absoluteOut)
	for _, archive := range archives {
		fmt.Println(" -", filepath.Base(archive))
	}
	return nil
}

func buildBinary(root, output, version string, item target) error {
	args := []string{"build", "-trimpath", "-buildvcs=false",
		"-ldflags", fmt.Sprintf("-s -w -X foxcm/internal/foxcm.Version=%s", version), "-o", output, "./cmd/foxcm"}
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = buildEnv(item)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build %s/%s: %w", item.goos, item.goarch, err)
	}
	return nil
}

func buildEnv(item target) []string {
	env := os.Environ()
	wanted := map[string]string{
		"GOOS":        item.goos,
		"GOARCH":      item.goarch,
		"CGO_ENABLED": "0",
	}
	out := make([]string, 0, len(env)+len(wanted))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := wanted[strings.ToUpper(key)]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for key, value := range wanted {
		out = append(out, key+"="+value)
	}
	return out
}

func copyStatic(source, destination string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		// Local uploads are runtime data and must never leak into a release.
		if relative == "uploads" && info.IsDir() {
			return filepath.SkipDir
		}
		targetPath := filepath.Join(destination, relative)
		if info.IsDir() {
			return os.MkdirAll(targetPath, 0755)
		}
		return copyFile(path, targetPath, info.Mode().Perm())
	})
}

func copyTree(source, destination string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		targetPath := filepath.Join(destination, relative)
		if info.IsDir() {
			return os.MkdirAll(targetPath, 0755)
		}
		return copyFile(path, targetPath, info.Mode().Perm())
	})
}

func copyFile(source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open %s: %w", source, err)
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0644
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func walkReleaseFiles(stage string, visit func(relative string, info os.FileInfo) error) error {
	return filepath.Walk(stage, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(stage, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		return visit(filepath.ToSlash(relative), info)
	})
}

func archiveMode(relative string, info os.FileInfo, binaryName string) os.FileMode {
	if info.IsDir() {
		return 0755
	}
	if relative == binaryName {
		return 0755
	}
	// Source files are checked out on Windows during release builds too, where
	// the filesystem reports 0666. Keep bundled data files non-executable and
	// not world-writable, regardless of the build host.
	return 0644
}

func writeZip(stage, name, output, binaryName string) error {
	file, err := os.Create(output)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(file)
	walkErr := walkReleaseFiles(stage, func(relative string, info os.FileInfo) error {
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name + "/" + relative
		if info.IsDir() {
			header.Name += "/"
		} else {
			header.Method = zip.Deflate
		}
		header.SetMode(archiveMode(relative, info, binaryName))
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		input, err := os.Open(filepath.Join(stage, filepath.FromSlash(relative)))
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(entry, input)
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	closeErr := writer.Close()
	fileErr := file.Close()
	if walkErr != nil {
		_ = os.Remove(output)
		return walkErr
	}
	if closeErr != nil {
		return closeErr
	}
	return fileErr
}

func writeTarGz(stage, name, output, binaryName string) error {
	file, err := os.Create(output)
	if err != nil {
		return err
	}
	gzipWriter := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gzipWriter)
	walkErr := walkReleaseFiles(stage, func(relative string, info os.FileInfo) error {
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = name + "/" + relative
		if info.IsDir() {
			header.Name += "/"
		}
		header.Mode = int64(archiveMode(relative, info, binaryName))
		header.ModTime = time.Unix(0, 0).UTC()
		header.AccessTime = time.Time{}
		header.ChangeTime = time.Time{}
		header.Uid, header.Gid = 0, 0
		header.Uname, header.Gname = "", ""
		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		input, err := os.Open(filepath.Join(stage, filepath.FromSlash(relative)))
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tarWriter, input)
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	tarErr := tarWriter.Close()
	gzipErr := gzipWriter.Close()
	fileErr := file.Close()
	if walkErr != nil {
		_ = os.Remove(output)
		return walkErr
	}
	if tarErr != nil {
		return tarErr
	}
	if gzipErr != nil {
		return gzipErr
	}
	return fileErr
}

func writeChecksums(directory string, archives []string) error {
	var lines strings.Builder
	for _, archive := range archives {
		input, err := os.Open(archive)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, input)
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		fmt.Fprintf(&lines, "%s  %s\n", hex.EncodeToString(hash.Sum(nil)), filepath.Base(archive))
	}
	return os.WriteFile(filepath.Join(directory, "SHA256SUMS.txt"), []byte(lines.String()), 0644)
}
