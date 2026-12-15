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
			return osMeta{
				distro:      candidate.distro,
				releaseFile: candidate.path,
				dbSource:    candidate.db,
				imagePath:   candidate.db,
			}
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
