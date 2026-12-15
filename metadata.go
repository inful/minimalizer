package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The distributions whose package list a scanner reads.
const (
	distroDebian = "debian"
	distroUbuntu = "ubuntu"
	distroAlpine = "alpine"
)

// The files that name a distribution, and the package list that belongs to
// it.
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
// the release file it has, and a stage without a release file by the package
// database it has, because a scanner reads the same files.
func detectOSMeta(root string) osMeta {
	switch id := releaseValue(filepath.Join(root, osReleaseFile), "ID"); id {
	case distroDebian:
		return osMeta{distro: distroDebian, releaseFile: releaseFileDebian, dbSource: dbDpkg, imagePath: dbDpkg}
	case distroUbuntu:
		return osMeta{distro: distroUbuntu, releaseFile: releaseFileUbuntu, dbSource: dbDpkg, imagePath: dbDpkg}
	case distroAlpine:
		return osMeta{distro: distroAlpine, releaseFile: releaseFileAlpine, dbSource: dbApk, imagePath: dbApk}
	}
	// Without the ID, the release file of the stage names it. The lsb-release
	// comes first: an Ubuntu holds a debian_version too, and it says
	// "trixie/sid".
	if isUbuntu(root) {
		return osMeta{distro: distroUbuntu, releaseFile: releaseFileUbuntu, dbSource: dbDpkg, imagePath: dbDpkg}
	}
	if stageHas(root, releaseFileDebian) {
		return osMeta{distro: distroDebian, releaseFile: releaseFileDebian, dbSource: dbDpkg, imagePath: dbDpkg}
	}
	if stageHas(root, releaseFileAlpine) {
		return osMeta{distro: distroAlpine, releaseFile: releaseFileAlpine, dbSource: dbApk, imagePath: dbApk}
	}
	// Without a release file, the package database of the stage names it.
	// The image can still be scanned: the packages are what a scanner needs.
	if stageHas(root, dbDpkg) {
		return osMeta{dbSource: dbDpkg, imagePath: dbDpkg}
	}
	if stageHas(root, dbApk) {
		return osMeta{dbSource: dbApk, imagePath: dbApk}
	}
	return osMeta{}
}

// isUbuntu reports whether the stage holds the lsb-release of an Ubuntu.
// Every distribution of the Ubuntu family ships one, and only Ubuntu says
// so in it.
func isUbuntu(root string) bool {
	return releaseValue(filepath.Join(root, releaseFileUbuntu), "DISTRIB_ID") == "Ubuntu"
}

// stageHas reports whether the stage holds a file.
func stageHas(root, path string) bool {
	_, err := os.Stat(filepath.Join(root, path))
	return err == nil
}

// releaseValue reads the value of a key of a KEY=VALUE file of the stage,
// like /etc/os-release or /etc/lsb-release. It is empty when the file is not
// there or holds no key.
func releaseValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != key {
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
//
// The list holds one path per line, and a path can hold a space, so the
// lines are not split into words.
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
		var owned []string
		for _, line := range strings.Split(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				owned = append(owned, line)
			}
		}
		return owned, nil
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

// packageList returns the package list of the packages that are in the
// image. It is empty when the stage holds no package database.
func (m osMeta) packageList(root string, files map[string]bool) (string, error) {
	switch m.dbSource {
	case dbDpkg:
		return dpkgList(root, files)
	case dbApk:
		return apkList(root, files)
	default:
		return "", nil
	}
}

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
//
// root is the stage: "/" in a build, a folder in the tests. The paths of the
// packaged files are absolute in the stage, so they are absolute in root.
func writeOSMetadata(root, tree string, libs []lib, binaries []string) error {
	// The tree is locked while the metadata is written into it: the release
	// files are copied with a temporary file, and a second run that filled
	// the tree at the same time would remove it.
	unlock, err := lockTree(tree)
	if err != nil {
		return err
	}
	defer unlock()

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
	if meta.dbSource == "" || !stageHas(root, meta.dbSource) {
		if existingList(tree, meta.imagePath) != "" {
			fmt.Fprintf(os.Stderr, "minimalizer: warning: the stage holds no package database; the list the tree holds is the one of an earlier run\n")
			return nil
		}
		fmt.Fprintf(os.Stderr, "minimalizer: warning: the stage holds no package database, a scanner finds no OS packages in the image\n")
		return nil
	}
	// The list is read, merged and written under the lock of the tree.
	list = mergePackageLists(existingList(tree, meta.imagePath), list)
	if strings.TrimSpace(list) == "" {
		if meta.dbSource == dbDpkg && !stageHasFileLists(root) {
			fmt.Fprintf(os.Stderr, "minimalizer: warning: the stage holds no file lists for its packages, so none of them can be named; a scanner finds no OS packages in the image\n")
			return nil
		}
		fmt.Fprintf(os.Stderr, "minimalizer: warning: the image holds no package of the stage, a scanner finds no OS packages\n")
		return nil
	}
	dst := filepath.Join(tree, meta.imagePath)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
	}
	if err := writeList(dst, list); err != nil {
		return err
	}
	packages := len(splitParagraphs(list))
	if meta.distro == "" {
		fmt.Fprintf(os.Stderr, "minimalizer: the image holds %d packages of the stage\n", packages)
		return nil
	}
	fmt.Fprintf(os.Stderr, "minimalizer: the image holds %d packages of the %s stage\n", packages, meta.distro)
	return nil
}

// lockTree locks the tree, so that two runs that fill it at the same time do
// not overwrite each other's package list.
//
// The lock is on the folder of the tree: it is never renamed, so it holds
// for as long as the file is open. The lock is advisory - a run that does
// not ask for it is not stopped - and it is released when the tool is done
// or when it dies.
func lockTree(tree string) (func(), error) {
	if err := os.MkdirAll(tree, 0o755); err != nil {
		return nil, fmt.Errorf("creating %s: %w", tree, err)
	}
	d, err := os.Open(tree)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", tree, err)
	}
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("locking %s: %w", tree, err)
	}
	return func() {
		_ = syscall.Flock(int(d.Fd()), syscall.LOCK_UN)
		_ = d.Close()
	}, nil
}

// writeList replaces the package list of the tree.
//
// It writes a temporary file next to the list and renames it over it, so a
// run that is killed never leaves a cut-off list behind: the list is either
// the old one or the new one. The temporary file of a killed run is removed
// by the next run, with the other leftovers.
func writeList(dst, list string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("creating a temporary file in %s: %w", filepath.Dir(dst), err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(list); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	return os.Rename(tmp.Name(), dst)
}

// stageHasFileLists reports whether the stage holds the file lists of its
// dpkg packages. A stage that slimmed its package database away has none,
// and no package can be named then.
func stageHasFileLists(root string) bool {
	entries, err := os.ReadDir(filepath.Join(root, "var/lib/dpkg/info"))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".list") {
			return true
		}
	}
	return false
}

// existingList reads the package list the tree already holds. It is empty
// when the tree holds none.
func existingList(tree, path string) string {
	data, err := os.ReadFile(filepath.Join(tree, path))
	if err != nil {
		return ""
	}
	return string(data)
}

// mergePackageLists puts the paragraphs of two package lists together.
//
// A package of both lists is the one of the new list: its file is the one
// the tree holds, because the new run copied it over the old one.
func mergePackageLists(old, list string) string {
	newParagraphs := splitParagraphs(list)
	names := make(map[string]bool, len(newParagraphs))
	for _, paragraph := range newParagraphs {
		names[packageName(paragraph)] = true
	}
	paragraphs := make([]string, 0, len(newParagraphs))
	for _, paragraph := range splitParagraphs(old) {
		if names[packageName(paragraph)] {
			continue
		}
		paragraphs = append(paragraphs, paragraph)
	}
	return strings.Join(append(paragraphs, newParagraphs...), "\n\n")
}

// splitParagraphs splits a package list into its paragraphs, one per
// package. A list without a package has no paragraph.
func splitParagraphs(list string) []string {
	var paragraphs []string
	for _, paragraph := range strings.Split(list, "\n\n") {
		if strings.TrimSpace(paragraph) == "" {
			continue
		}
		paragraphs = append(paragraphs, paragraph)
	}
	return paragraphs
}

// packageName is the name of the package a paragraph describes: the Package
// field of a dpkg paragraph, the P field of an apk one.
func packageName(paragraph string) string {
	for _, line := range strings.Split(paragraph, "\n") {
		if name, ok := strings.CutPrefix(line, "Package: "); ok {
			return name
		}
		if name, ok := strings.CutPrefix(line, "P:"); ok {
			return name
		}
	}
	return ""
}
