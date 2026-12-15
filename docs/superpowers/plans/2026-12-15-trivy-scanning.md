# Scanning a minimalizer image with Trivy — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A flag that writes the distribution's release file and the package list of the packages that are actually in the image into the packaged tree, so Trivy can scan a `FROM scratch` image.

**Architecture:** A new file `metadata.go` holds everything about the OS metadata: which distribution the stage is, which release file names it, and how to build the package list of the packages that own a file of the image. The flag `--os-metadata` writes it into the tree that `--package` made. The package list is built by matching the files of the database against the files the tool packaged, by the file they name and not by the path they are written at.

**Tech Stack:** Go 1.26, standard library only. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-15-trivy-scanning-design.md`

## Global Constraints

- Go 1.26, standard library only. `go.mod` must not change.
- The code must build and the tests must pass on macOS (the development machine) as well as on Linux. The tool itself only runs on Linux; nothing new may depend on that.
- Every function that reads the stage takes the stage root as its first argument. In a build it is `"/"`, in the tests it is a folder made by `t.TempDir()`. Paths in a package database are relative to that root; paths of the packaged files are absolute in the root.
- The comments explain why, in the voice of the codebase: English, full sentences, a blank line before the comment block of a function.
- `golangci-lint` must pass: `errorlint`, `gocritic` (style and opinionated), `nakedret`, `prealloc`, `revive` (`var-naming`, `exported`). No underscores in names, `%w` when wrapping an error, `prealloc` for slices built in a loop.
- A usage error exits 2, a failure exits 1.
- The tool writes only into the tree it made; the marker file and the "never touch a folder of your own" rule stay as they are.
- The messages the tool prints start with `minimalizer: `, and a warning with `minimalizer: warning: `.

## Review Focus

The five inputs most likely to bite a person using this, none of them obvious from the spec:

1. A Debian stage where `/bin` is a link to `usr/bin`: the database says `/bin/bash`, the file is `/usr/bin/bash`. The package must still be found.
2. A package of an architecture: the file list is `libc6:arm64.list`, there is no `libc6.list`.
3. A package that was removed but is still in the database: `Status: deinstall ok config-files`. It must not be reported.
4. A stage without a package database at all (a distroless or scratch stage): the release file is still copied, the tool warns, and the build does not fail.
5. An apk package whose file lives in a subfolder: `F:usr/bin` and `R:curl` name `/usr/bin/curl`.

---

### Task 1: The flag

**Files:**
- Modify: `main.go` (the `options` struct, `parseArgs`, `validate`)
- Test: `main_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `options.osMetadata bool`, set by the flag `--os-metadata`.

- [ ] **Step 1: Write the failing test**

In `main_test.go`:

```go
func TestParseArgsReadsOSMetadata(t *testing.T) {
	opts, err := parseArgs([]string{"--os-metadata", "--package", "/bin/bash"})
	if err != nil {
		t.Fatalf("parseArgs() error = %v", err)
	}
	if !opts.osMetadata {
		t.Error("osMetadata = false, want true")
	}
}

func TestValidateRefusesOSMetadataWithoutPackage(t *testing.T) {
	err := validate(&options{osMetadata: true})
	if err == nil || !strings.Contains(err.Error(), "--package") {
		t.Errorf("validate() error = %v, want it to ask for --package", err)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -run 'TestParseArgsReadsOSMetadata|TestValidateRefusesOSMetadataWithoutPackage' ./...`
Expected: FAIL — `opts.osMetadata` does not exist (compile error).

- [ ] **Step 3: Implement the flag**

In `main.go`, add to the `options` struct:

```go
	osMetadata  bool // copy the release file and the package list into the tree
```

In `parseArgs`, next to the other flags:

```go
	osMeta := fs.Bool("os-metadata", false, "copy the release file and the package list of the packages that are in the image into the tree (needs --package)")
```

and after `opts.asJSON = *asJSON`:

```go
	opts.osMetadata = *osMeta
```

In `validate`, before the `if opts.packageDir != ""` block:

```go
	if opts.osMetadata && opts.packageDir == "" {
		// The package list is a file the tool writes, so it needs the
		// tree the tool writes into.
		return errors.New("--os-metadata needs --package: the package list is written into the tree")
	}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test -run 'TestParseArgsReadsOSMetadata|TestValidateRefusesOSMetadataWithoutPackage' ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add main.go main_test.go
git commit -m "feat(cli): the flag that asks for the metadata of the image"
```

---

### Task 2: The distribution of the stage and its release file

**Files:**
- Create: `metadata.go`
- Create: `metadata_test.go`

**Interfaces:**
- Consumes: `options.osMetadata` (Task 1) — not yet called, only the types are built here.
- Produces:
  ```go
  const (
      distroDebian = "debian"
      distroUbuntu = "ubuntu"
      distroAlpine = "alpine"
  )

  // osMeta is what the tool writes into the tree for a scanner.
  type osMeta struct {
      distro      string // debian, ubuntu, alpine or "" when the stage is unknown
      releaseFile string // the file that names the distribution, in the stage
      dbSource    string // the package list of the stage
      imagePath   string // where the package list has to be in the image
  }

  // detectOSMeta works out which distribution the stage holds. root is the
  // stage: "/" in a build, a folder in the tests.
  func detectOSMeta(root string) osMeta

  // releaseFiles are the files that name the distribution of the stage: the
  // one of the distribution and /etc/os-release, which other tools read.
  func (m osMeta) releaseFiles() []string
  ```

- [ ] **Step 1: Write the failing test**

In `metadata_test.go`, with a helper that writes a file into a stage:

```go
// writeStageFile writes a file of a stage and makes the folders it needs.
func writeStageFile(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
```

and the tests:

```go
func TestDetectOSMetaFindsDebian(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")

	m := detectOSMeta(root)
	if m.distro != distroDebian {
		t.Errorf("distro = %q, want %q", m.distro, distroDebian)
	}
	if m.releaseFile != "/etc/debian_version" {
		t.Errorf("releaseFile = %q, want /etc/debian_version", m.releaseFile)
	}
	if m.dbSource != "/var/lib/dpkg/status" {
		t.Errorf("dbSource = %q, want /var/lib/dpkg/status", m.dbSource)
	}
	if m.imagePath != "/var/lib/dpkg/status" {
		t.Errorf("imagePath = %q, want /var/lib/dpkg/status", m.imagePath)
	}
}

func TestDetectOSMetaFindsUbuntu(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\n")

	m := detectOSMeta(root)
	if m.distro != distroUbuntu {
		t.Errorf("distro = %q, want %q", m.distro, distroUbuntu)
	}
	if m.releaseFile != "/etc/lsb-release" {
		t.Errorf("releaseFile = %q, want /etc/lsb-release", m.releaseFile)
	}
}

func TestDetectOSMetaFindsAlpine(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=alpine\nVERSION_ID=\"3.20.10\"\n")

	m := detectOSMeta(root)
	if m.distro != distroAlpine {
		t.Errorf("distro = %q, want %q", m.distro, distroAlpine)
	}
	if m.releaseFile != "/etc/alpine-release" {
		t.Errorf("releaseFile = %q, want /etc/alpine-release", m.releaseFile)
	}
	if m.dbSource != "/lib/apk/db/installed" {
		t.Errorf("dbSource = %q, want /lib/apk/db/installed", m.dbSource)
	}
}

func TestDetectOSMetaWithoutOSRelease(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/debian_version", "12.15\n")

	m := detectOSMeta(root)
	if m.distro != distroDebian {
		t.Errorf("distro = %q, want %q", m.distro, distroDebian)
	}
}

func TestDetectOSMetaOfAnUnknownStage(t *testing.T) {
	m := detectOSMeta(t.TempDir())
	if m.distro != "" {
		t.Errorf("distro = %q, want it to be empty", m.distro)
	}
}

func TestReleaseFilesHoldTheReleaseFileAndOSRelease(t *testing.T) {
	m := osMeta{distro: distroDebian, releaseFile: releaseFileDebian}
	files := m.releaseFiles()
	want := map[string]bool{"/etc/os-release": true, "/etc/debian_version": true}
	if len(files) != len(want) {
		t.Fatalf("releaseFiles() = %v, want %d files", files, len(want))
	}
	for _, f := range files {
		if !want[f] {
			t.Errorf("releaseFiles() holds %q, want it to hold only the release file and /etc/os-release", f)
		}
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -run 'TestDetectOSMeta|TestReleaseFiles' ./...`
Expected: FAIL — `detectOSMeta` is not defined (compile error).

- [ ] **Step 3: Implement the detection**

In `metadata.go`:

```go
package main

import (
	"os"
	"path/filepath"
	"strings"
)

// The distributions whose package list a scanner reads.
const (
	distroDebian = "debian"
	distroUbuntu = "ubuntu"
	distroAlpine = "alpine"
)

// The files that name a distribution, and the package list that belongs to it.
const (
	releaseFileDebian = "/etc/debian_version"
	releaseFileUbuntu = "/etc/lsb-release"
	releaseFileAlpine = "/etc/alpine-release"
	osReleaseFile     = "/etc/os-release"

	dbDpkg = "/var/lib/dpkg/status"
	dbApk  = "/lib/apk/db/installed"
)

// osMeta is what the tool writes into the tree for a scanner: the file that
// names the distribution and the package list.
type osMeta struct {
	distro      string // debian, ubuntu, alpine or "" when the stage is unknown
	releaseFile string // the file that names the distribution, in the stage
	dbSource    string // the package list of the stage
	imagePath   string // where the package list has to be in the image
}

// detectOSMeta works out which distribution the stage holds. root is the
// stage: "/" in a build, a folder in the tests.
//
// The ID of /etc/os-release names it. A stage without that file is told by
// the release file it has, because a scanner reads the same files.
func detectOSMeta(root string) osMeta {
	switch id := osReleaseID(filepath.Join(root, osReleaseFile)); id {
	case distroDebian:
		return osMeta{distro: distroDebian, releaseFile: releaseFileDebian, dbSource: dbDpkg, imagePath: dbDpkg}
	case distroUbuntu:
		return osMeta{distro: distroUbuntu, releaseFile: releaseFileUbuntu, dbSource: dbDpkg, imagePath: dbDpkg}
	case distroAlpine:
		return osMeta{distro: distroAlpine, releaseFile: releaseFileAlpine, dbSource: dbApk, imagePath: dbApk}
	}
	// Without the ID, the release file of the stage names it.
	candidates := []struct {
		path   string
		distro string
		db     string
	}{
		{releaseFileDebian, distroDebian, dbDpkg},
		{releaseFileUbuntu, distroUbuntu, dbDpkg},
		{releaseFileAlpine, distroAlpine, dbApk},
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(filepath.Join(root, candidate.path)); err == nil {
			return osMeta{distro: candidate.distro, releaseFile: candidate.path, dbSource: candidate.db, imagePath: candidate.db}
		}
	}
	return osMeta{}
}

// osReleaseID reads the ID of an os-release file. It is empty when the file
// is not there or holds no ID.
func osReleaseID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "ID" {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return ""
}

// releaseFiles are the files that name the distribution of the stage: the
// one of the distribution and /etc/os-release, which other tools read.
//
// A scanner reads /etc/debian_version for Debian and /etc/lsb-release for
// Ubuntu: it takes the distribution from the ID of /etc/os-release only for
// the distributions it knows by it, and Debian is not one of them.
func (m osMeta) releaseFiles() []string {
	files := []string{osReleaseFile}
	if m.releaseFile != "" {
		files = append(files, m.releaseFile)
	}
	return files
}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test -run 'TestDetectOSMeta|TestReleaseFiles' ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add metadata.go metadata_test.go
git commit -m "feat(meta): the distribution of the stage and the file that names it"
```

---

### Task 3: The package list of a dpkg stage

**Files:**
- Modify: `metadata.go`
- Modify: `metadata_test.go`

**Interfaces:**
- Consumes: `detectOSMeta` and `osMeta` (Task 2).
- Produces:
  ```go
  // resolver turns a path of the stage into the path of the file it names.
  type resolver struct {
      root string
      dirs map[string]string
  }

  func newResolver(root string) *resolver

  // real returns the path of the file that path names. The folder is
  // resolved through the links of the stage, the name of the file is left as
  // it is.
  func (r *resolver) real(path string) string

  // dpkgList returns the paragraphs of the dpkg packages that own a file of
  // the image, as they are in the database of the stage.
  func dpkgList(root string, files map[string]bool) (string, error)
  ```

- [ ] **Step 1: Write the failing test**

In `metadata_test.go`, a fixture of a dpkg stage:

```go
// dpkgStage makes a stage with a package database of three packages: bash,
// which owns /bin/bash, coreutils, which owns /bin/cp, and apt, which owns
// /usr/bin/apt.
func dpkgStage(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	status := "Package: bash\nStatus: install ok installed\nArchitecture: amd64\nVersion: 5.2.15-2\n\n" +
		"Package: coreutils\nStatus: install ok installed\nArchitecture: amd64\nVersion: 9.1-1\n\n" +
		"Package: apt\nStatus: install ok installed\nArchitecture: amd64\nVersion: 2.6.1\n\n"
	writeStageFile(t, root, "var/lib/dpkg/status", status)
	writeStageFile(t, root, "var/lib/dpkg/info/bash.list", "/bin/bash\n/bin/sh\n")
	writeStageFile(t, root, "var/lib/dpkg/info/coreutils.list", "/bin/cp\n")
	writeStageFile(t, root, "var/lib/dpkg/info/apt.list", "/usr/bin/apt\n")
	return root
}
```

and the tests:

```go
func TestDpkgListKeepsThePackagesOfTheImage(t *testing.T) {
	root := dpkgStage(t)
	// The image holds /bin/bash and nothing else of the stage.
	files := map[string]bool{filepath.Join(root, "bin/bash"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if !strings.Contains(list, "Package: bash") {
		t.Errorf("dpkgList() = %q, want it to hold the bash package", list)
	}
	if strings.Contains(list, "Package: coreutils") {
		t.Errorf("dpkgList() = %q, want it to leave the coreutils package out", list)
	}
	if strings.Contains(list, "Package: apt") {
		t.Errorf("dpkgList() = %q, want it to leave the apt package out", list)
	}
}

func TestDpkgListKeepsTheParagraphAsItIs(t *testing.T) {
	root := dpkgStage(t)
	files := map[string]bool{filepath.Join(root, "bin/bash"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if !strings.Contains(list, "Version: 5.2.15-2") {
		t.Errorf("dpkgList() = %q, want it to keep the fields of the package", list)
	}
}

func TestDpkgListFindsThePackageOfAnArchitecture(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "var/lib/dpkg/status",
		"Package: libc6\nStatus: install ok installed\nArchitecture: arm64\nVersion: 2.36-9\n\n")
	// A package of an architecture has no list of its own: the name holds
	// the architecture.
	writeStageFile(t, root, "var/lib/dpkg/info/libc6:arm64.list", "/usr/lib/aarch64-linux-gnu/libc.so.6\n")
	files := map[string]bool{filepath.Join(root, "usr/lib/aarch64-linux-gnu/libc.so.6"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if !strings.Contains(list, "Package: libc6") {
		t.Errorf("dpkgList() = %q, want it to hold the libc6 package", list)
	}
}

func TestDpkgListLeavesOutAPackageThatIsNotInstalled(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "var/lib/dpkg/status",
		"Package: vim\nStatus: deinstall ok config-files\nArchitecture: amd64\nVersion: 9.0\n\n")
	writeStageFile(t, root, "var/lib/dpkg/info/vim.list", "/usr/bin/vim\n")
	files := map[string]bool{filepath.Join(root, "usr/bin/vim"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if strings.Contains(list, "Package: vim") {
		t.Errorf("dpkgList() = %q, want it to leave the removed package out", list)
	}
}

func TestDpkgListFollowsALinkInAFolder(t *testing.T) {
	root := t.TempDir()
	// On a current Debian /bin is a link to usr/bin, and the database
	// holds the path as it was installed.
	if err := os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("usr/bin", filepath.Join(root, "bin")); err != nil {
		t.Fatal(err)
	}
	writeStageFile(t, root, "usr/bin/bash", "binary")
	writeStageFile(t, root, "var/lib/dpkg/status",
		"Package: bash\nStatus: install ok installed\nArchitecture: amd64\nVersion: 5.2.15-2\n\n")
	writeStageFile(t, root, "var/lib/dpkg/info/bash.list", "/bin/bash\n")
	files := map[string]bool{filepath.Join(root, "usr/bin/bash"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if !strings.Contains(list, "Package: bash") {
		t.Errorf("dpkgList() = %q, want it to hold the bash package", list)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -run 'TestDpkgList' ./...`
Expected: FAIL — `dpkgList` is not defined (compile error).

- [ ] **Step 3: Implement the dpkg list**

In `metadata.go`, add:

```go
// resolver turns a path of the stage into the path of the file it names.
//
// dpkg records the path as it was installed (/bin/bash) while the file lives
// at /usr/bin/bash, because /bin is a link to usr/bin on a current Debian.
// The folders are cached: a database holds many paths in few folders.
type resolver struct {
	root string
	dirs map[string]string
}

func newResolver(root string) *resolver {
	return &resolver{root: root, dirs: map[string]string{}}
}

// real returns the path of the file that path names. The folder is resolved
// through the links of the stage, the name of the file is left as it is: the
// database holds the name the package installed, and the package holds the
// file under that name as well.
func (r *resolver) real(path string) string {
	dir, base := filepath.Split(path)
	resolved, ok := r.dirs[dir]
	if !ok {
		resolved = r.resolveDir(dir)
		r.dirs[dir] = resolved
	}
	if resolved == "" {
		return filepath.Join(r.root, path)
	}
	return filepath.Join(resolved, base)
}

// resolveDir follows the links of a folder of the stage. It gives up when
// the folder cannot be read: the file may be gone, and the path as it is
// still names it.
func (r *resolver) resolveDir(dir string) string {
	resolved, err := filepath.EvalSymlinks(filepath.Join(r.root, dir))
	if err != nil {
		return ""
	}
	return resolved
}

// dpkgList returns the paragraphs of the dpkg packages that own a file of
// the image, as they are in the database of the stage.
//
// The paragraphs are copied as they are, so every field a scanner reads
// stays.
func dpkgList(root string, files map[string]bool) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, dbDpkg))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading the package database: %w", err)
	}
	res := newResolver(root)
	kept := make([]string, 0, len(files))
	for _, paragraph := range strings.Split(string(data), "\n\n") {
		name, arch, status := dpkgFields(paragraph)
		if name == "" || !installed(status) {
			continue
		}
		owned, err := dpkgOwned(root, name, arch)
		if err != nil {
			return "", err
		}
		if !anyOwned(owned, res, files) {
			continue
		}
		kept = append(kept, paragraph)
	}
	return strings.Join(kept, "\n\n"), nil
}

// dpkgFields reads the name, the architecture and the status of a paragraph
// of the database.
func dpkgFields(paragraph string) (name, arch, status string) {
	for _, line := range strings.Split(paragraph, "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch key {
		case "Package":
			name = value
		case "Architecture":
			arch = value
		case "Status":
			status = value
		}
	}
	return name, arch, status
}

// installed reports whether the status of a package says that it is
// installed. A package that was removed is still in the database, with the
// files it had.
func installed(status string) bool {
	for _, word := range strings.Fields(status) {
		if word == "deinstall" || word == "purge" {
			return false
		}
	}
	return true
}

// dpkgOwned returns the files of a package. A package of an architecture has
// no list of its own: the name of the list holds the architecture.
func dpkgOwned(root, name, arch string) ([]string, error) {
	dir := filepath.Join(root, "var/lib/dpkg/info")
	for _, file := range []string{name + ".list", name + ":" + arch + ".list"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("reading the file list of %s: %w", name, err)
		}
		return strings.Fields(string(data)), nil
	}
	return nil, nil
}

// anyOwned reports whether one of the files of a package is in the image.
func anyOwned(owned []string, res *resolver, files map[string]bool) bool {
	for _, path := range owned {
		if files[res.real(path)] {
			return true
		}
	}
	return false
}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test -run 'TestDpkgList' ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add metadata.go metadata_test.go
git commit -m "feat(meta): the package list of a dpkg stage"
```

---

### Task 4: The package list of an apk stage

**Files:**
- Modify: `metadata.go`
- Modify: `metadata_test.go`

**Interfaces:**
- Consumes: `resolver` and `newResolver` (Task 3).
- Produces:
  ```go
  // apkList returns the paragraphs of the apk packages that own a file of
  // the image, as they are in the database of the stage.
  func apkList(root string, files map[string]bool) (string, error)
  ```

- [ ] **Step 1: Write the failing test**

In `metadata_test.go`:

```go
func TestApkListKeepsThePackagesOfTheImage(t *testing.T) {
	root := t.TempDir()
	installed := "C:Q1aaa=\nP:busybox\nV:1.36.1-r2\nF:bin\nR:busybox\n\n" +
		"C:Q1bbb=\nP:musl\nV:1.2.5-r0\nF:lib\nR:ld-musl-aarch64.so.1\n\n"
	writeStageFile(t, root, "lib/apk/db/installed", installed)
	files := map[string]bool{filepath.Join(root, "bin/busybox"): true}

	list, err := apkList(root, files)
	if err != nil {
		t.Fatalf("apkList() error = %v", err)
	}
	if !strings.Contains(list, "P:busybox") {
		t.Errorf("apkList() = %q, want it to hold the busybox package", list)
	}
	if strings.Contains(list, "P:musl") {
		t.Errorf("apkList() = %q, want it to leave the musl package out", list)
	}
}

func TestApkListUsesTheFolderOfTheFile(t *testing.T) {
	root := t.TempDir()
	installed := "C:Q1ccc=\nP:curl\nV:8.8.0-r0\nF:usr/bin\nR:curl\n\n"
	writeStageFile(t, root, "lib/apk/db/installed", installed)
	files := map[string]bool{filepath.Join(root, "usr/bin/curl"): true}

	list, err := apkList(root, files)
	if err != nil {
		t.Fatalf("apkList() error = %v", err)
	}
	if !strings.Contains(list, "P:curl") {
		t.Errorf("apkList() = %q, want it to hold the curl package", list)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -run 'TestApkList' ./...`
Expected: FAIL — `apkList` is not defined (compile error).

- [ ] **Step 3: Implement the apk list**

In `metadata.go`, add:

```go
// apkList returns the paragraphs of the apk packages that own a file of the
// image, as they are in the database of the stage.
//
// The database holds one paragraph per package. The fields are on lines of
// their own: F names a folder and every R after it names a file in it.
func apkList(root string, files map[string]bool) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, dbApk))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("reading the package database: %w", err)
	}
	res := newResolver(root)
	kept := make([]string, 0, len(files))
	for _, paragraph := range strings.Split(string(data), "\n\n") {
		if !apkOwns(paragraph, res, files) {
			continue
		}
		kept = append(kept, paragraph)
	}
	return strings.Join(kept, "\n\n"), nil
}

// apkOwns reports whether the package of a paragraph owns a file of the
// image.
func apkOwns(paragraph string, res *resolver, files map[string]bool) bool {
	dir := ""
	for _, line := range strings.Split(paragraph, "\n") {
		switch {
		case strings.HasPrefix(line, "F:"):
			dir = line[2:]
		case strings.HasPrefix(line, "R:"):
			path := filepath.Join(dir, line[2:])
			if files[res.real(path)] {
				return true
			}
		}
	}
	return false
}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test -run 'TestApkList' ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add metadata.go metadata_test.go
git commit -m "feat(meta): the package list of an apk stage"
```

---

### Task 5: Writing the metadata into the tree

**Files:**
- Modify: `metadata.go`
- Modify: `metadata_test.go`
- Modify: `main.go` (the call in `main`)

**Interfaces:**
- Consumes: `detectOSMeta`, `releaseFiles`, `dpkgList`, `apkList` (Tasks 2 to 4), `lib` and `copyFile` (the existing code).
- Produces:
  ```go
  // packagedFiles is the set of the files that are in the image: the path of
  // every one of them in the stage and the path of the file it names.
  func packagedFiles(libs []lib, binaries []string) map[string]bool

  // writeOSMetadata writes the release files and the package list into the
  // tree, so a scanner can find the distribution and the packages of the
  // image.
  func writeOSMetadata(root, tree string, libs []lib, binaries []string) error
  ```

- [ ] **Step 1: Write the failing test**

In `metadata_test.go`:

```go
func TestWriteOSMetadataWritesTheReleaseFilesAndThePackageList(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	writeStageFile(t, root, "etc/debian_version", "12.15\n")
	writeStageFile(t, root, "bin/bash", "binary")
	tree := t.TempDir()

	libs := []lib{{kind: kindLib, soname: "libc.so.6", dest: "/lib/libc.so.6", src: filepath.Join(root, "bin/bash")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}

	for _, path := range []string{"etc/os-release", "etc/debian_version", "var/lib/dpkg/status"} {
		if _, err := os.Stat(filepath.Join(tree, path)); err != nil {
			t.Errorf("%s is not in the tree: %v", path, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(tree, "var/lib/dpkg/status"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Package: bash") {
		t.Errorf("the package list = %q, want it to hold the bash package", data)
	}
}

func TestWriteOSMetadataWithoutADatabase(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	tree := t.TempDir()

	if err := writeOSMetadata(root, tree, nil, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "var/lib/dpkg/status")); !os.IsNotExist(err) {
		t.Errorf("the package list is in the tree, want it to be left out: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "etc/os-release")); err != nil {
		t.Errorf("etc/os-release is not in the tree: %v", err)
	}
}

func TestWriteOSMetadataWritesNoEmptyPackageList(t *testing.T) {
	root := dpkgStage(t)
	tree := t.TempDir()

	// Nothing of the stage is in the image.
	if err := writeOSMetadata(root, tree, nil, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "var/lib/dpkg/status")); !os.IsNotExist(err) {
		t.Errorf("the package list is in the tree, want it to be left out: %v", err)
	}
}

func TestPackagedFilesHoldsTheLibrariesAndTheBinaries(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "usr/lib/libc.so.6")
	bin := filepath.Join(root, "bin/bash")
	files := packagedFiles([]lib{{kind: kindLib, dest: "/lib/libc.so.6", src: lib}}, []string{bin})

	if !files[lib] {
		t.Errorf("packagedFiles() = %v, want it to hold %q", files, lib)
	}
	if !files[bin] {
		t.Errorf("packagedFiles() = %v, want it to hold %q", files, bin)
	}
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test -run 'TestWriteOSMetadata|TestPackagedFiles' ./...`
Expected: FAIL — `writeOSMetadata` is not defined (compile error).

- [ ] **Step 3: Implement the writing**

In `metadata.go`, add:

```go
// packagedFiles is the set of the files that are in the image: the path of
// every one of them in the stage and the path of the file it names.
//
// The library keeps the path the loader looks for and the path of the file
// behind it. A scanner compares the files of the image with the files of
// the database, and a link is a file of its own.
func packagedFiles(libs []lib, binaries []string) map[string]bool {
	files := map[string]bool{}
	add := func(path string) {
		if path == "" {
			return
		}
		files[path] = true
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			files[resolved] = true
		}
	}
	for _, l := range libs {
		add(l.dest)
		add(l.src)
	}
	for _, bin := range binaries {
		abs, err := filepath.Abs(bin)
		if err != nil {
			continue
		}
		add(abs)
	}
	return files
}

// writeOSMetadata writes the release files and the package list into the
// tree, so a scanner can find the distribution and the packages of the
// image.
//
// A stage without a package database is not an error: the release file is
// still written, and the tool says that a scanner finds no packages.
func writeOSMetadata(root, tree string, libs []lib, binaries []string) error {
	meta := detectOSMeta(root)
	for _, path := range meta.releaseFiles() {
		src := filepath.Join(root, path)
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("cannot stat %s: %w", src, err)
		}
		dst := filepath.Join(tree, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
		}
		if err := copyFile(src, dst); err != nil {
			return fmt.Errorf("copying %s: %w", src, err)
		}
	}

	list, err := meta.packageList(root, packagedFiles(libs, binaries))
	if err != nil {
		return err
	}
	if strings.TrimSpace(list) == "" {
		fmt.Fprintf(os.Stderr, "minimalizer: warning: the image holds no package of the stage, a scanner finds no OS packages\n")
		return nil
	}
	dst := filepath.Join(tree, meta.imagePath)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
	}
	if err := os.WriteFile(dst, []byte(list), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	fmt.Fprintf(os.Stderr, "minimalizer: the image holds %d packages of the %s stage\n", len(strings.Split(list, "\n\n")), meta.distro)
	return nil
}
```

And on `osMeta`, the dispatch to the two database formats:

```go
// packageList returns the package list of the packages that are in the
// image. It is empty when the stage holds no package database.
func (m osMeta) packageList(root string, files map[string]bool) (string, error) {
	switch m.distro {
	case distroDebian, distroUbuntu:
		return dpkgList(root, files)
	case distroAlpine:
		return apkList(root, files)
	default:
		return "", nil
	}
}
```

In `main.go`, in `main`, inside the `case opts.packageDir != "":` branch:

```go
		abs, err = packageLibs(libs, opts.binaries, opts.packageDir)
		if err == nil && opts.osMetadata {
			err = writeOSMetadata("/", abs, libs, opts.binaries)
		}
		if err == nil {
			err = writePackage(os.Stdout, libs, opts.binaries, abs, opts.stage)
		}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./...`
Expected: PASS — every test of the project passes.

- [ ] **Step 5: Run the whole gate**

Run: `gofmt -l . && go vet ./... && go test -race ./...`
Expected: no output from gofmt, no output from vet, PASS from the tests.

- [ ] **Step 6: Commit**

```bash
git add metadata.go metadata_test.go main.go
git commit -m "feat(meta): write the metadata of the image into the tree"
```

---

### Task 6: The README

**Files:**
- Modify: `README.md`

**Interfaces:**
- Consumes: the flag `--os-metadata` (Task 1) and what it writes (Task 5).
- Produces: nothing.

- [ ] **Step 1: Write the section**

Add to `README.md`, after the `## Caveats` heading is not the right place; put the new section after `## How it works` and before `## Caveats`, titled `## Scanning the image`.

The section says, in the voice of the README:

- A `FROM scratch` image holds no distribution, so a scanner finds nothing in it. The flag `--os-metadata` writes what a scanner needs into the tree: the file that names the distribution and the package list of the packages that are in the image.
- The flag needs `--package`, because the package list is a file the tool writes.
- The list holds only the packages whose files are in the image, so the report names the packages the image really carries and not the whole base image.
- The example:

```dockerfile
FROM debian:bookworm-slim AS tools
RUN minimalizer --package --os-metadata /bin/bash /usr/bin/curl
```

- What a scanner reads: `/etc/debian_version` for Debian, `/etc/lsb-release` for Ubuntu, `/etc/alpine-release` for Alpine, and the package list at `/var/lib/dpkg/status` or `/lib/apk/db/installed`.
- The three caveats: the list describes the files the tool packaged, so a file copied into the image by hand is not in it; the release file is the one of the stage; the language packages of an app are not in the image at all, because minimalizer copies binaries and their shared libraries and nothing else.

- [ ] **Step 2: Check the text**

The hooks of the repository run `markdownlint` and `typos` over the markdown files. Run them over the file that changed:

Run: `markdownlint README.md && typos README.md`
Expected: no findings.

If either tool is not installed, run `lefthook run` instead: it runs the whole gate of the repository (`gofmt`, `go vet`, `golangci-lint`, `go test -race`, `govulncheck`, `markdownlint`, `typos`, `gitleaks`, `shellcheck`).

- [ ] **Step 3: Commit**

```bash
git add README.md
git commit -m "docs(readme): scanning the image with a scanner"
```
