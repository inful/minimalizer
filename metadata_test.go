package main

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestDetectOSMetaFindsDebian(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")

	m := detectOSMeta(root)
	if m.distro != distroDebian {
		t.Errorf("distro = %q, want %q", m.distro, distroDebian)
	}
	if m.releaseFile != releaseFileDebian {
		t.Errorf("releaseFile = %q, want %q", m.releaseFile, releaseFileDebian)
	}
	if m.dbSource != dbDpkg {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbDpkg)
	}
	if m.imagePath != dbDpkg {
		t.Errorf("imagePath = %q, want %q", m.imagePath, dbDpkg)
	}
}

func TestDetectOSMetaFindsUbuntu(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\n")

	m := detectOSMeta(root)
	if m.distro != distroUbuntu {
		t.Errorf("distro = %q, want %q", m.distro, distroUbuntu)
	}
	if m.releaseFile != releaseFileUbuntu {
		t.Errorf("releaseFile = %q, want %q", m.releaseFile, releaseFileUbuntu)
	}
	if m.dbSource != dbDpkg {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbDpkg)
	}
}

func TestDetectOSMetaFindsAlpine(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=alpine\nVERSION_ID=\"3.20.10\"\n")

	m := detectOSMeta(root)
	if m.distro != distroAlpine {
		t.Errorf("distro = %q, want %q", m.distro, distroAlpine)
	}
	if m.releaseFile != releaseFileAlpine {
		t.Errorf("releaseFile = %q, want %q", m.releaseFile, releaseFileAlpine)
	}
	if m.dbSource != dbApk {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbApk)
	}
}

func TestDetectOSMetaWithoutOSRelease(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/debian_version", "12.15\n")

	m := detectOSMeta(root)
	if m.distro != distroDebian {
		t.Errorf("distro = %q, want %q", m.distro, distroDebian)
	}
	if m.releaseFile != releaseFileDebian {
		t.Errorf("releaseFile = %q, want %q", m.releaseFile, releaseFileDebian)
	}
}

func TestDetectOSMetaOfAnUnknownStage(t *testing.T) {
	m := detectOSMeta(t.TempDir())
	if m.distro != "" {
		t.Errorf("distro = %q, want it to be empty", m.distro)
	}
	if m.releaseFile != "" {
		t.Errorf("releaseFile = %q, want it to be empty", m.releaseFile)
	}
}

func TestReleaseFilesHoldTheReleaseFileAndOSRelease(t *testing.T) {
	m := osMeta{distro: distroDebian, releaseFile: releaseFileDebian}
	files := m.releaseFiles()
	want := map[string]bool{osReleaseFile: true, releaseFileDebian: true}
	if len(files) != len(want) {
		t.Fatalf("releaseFiles() = %v, want %d files", files, len(want))
	}
	for _, f := range files {
		if !want[f] {
			t.Errorf("releaseFiles() holds %q, want it to hold only the release file and /etc/os-release", f)
		}
	}
}

func TestReleaseFilesOfAnUnknownStage(t *testing.T) {
	files := osMeta{}.releaseFiles()
	if len(files) != 1 || files[0] != osReleaseFile {
		t.Errorf("releaseFiles() = %v, want it to hold only %q", files, osReleaseFile)
	}
}

func TestOSReleaseIDReadsTheID(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "NAME=\"Debian GNU/Linux\"\nID=debian\nVERSION_ID=\"12\"\n")

	if id := osReleaseID(filepath.Join(root, "etc/os-release")); id != "debian" {
		t.Errorf("osReleaseID() = %q, want %q", id, "debian")
	}
}

func TestOSReleaseIDOfAFileThatIsNotThere(t *testing.T) {
	if id := osReleaseID(filepath.Join(t.TempDir(), "nowhere")); id != "" {
		t.Errorf("osReleaseID() = %q, want it to be empty", id)
	}
}

func TestOSReleaseIDWithoutAnID(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "NAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\n")

	if id := osReleaseID(filepath.Join(root, "etc/os-release")); id != "" {
		t.Errorf("osReleaseID() = %q, want it to be empty", id)
	}
}

func TestOSReleaseIDOfAnUbuntu(t *testing.T) {
	root := t.TempDir()
	writeStageFile(t, root, "etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")

	if id := osReleaseID(filepath.Join(root, "etc/os-release")); id != "ubuntu" {
		t.Errorf("osReleaseID() = %q, want %q", id, "ubuntu")
	}
}
