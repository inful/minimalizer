package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stageRoot makes the folder of a stage and gives it back without the links
// in it: the folder of a test can live behind one, and the tool resolves
// the folders of the stage.
func stageRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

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

func TestDetectOSMetaFindsTheDistributionOfOSRelease(t *testing.T) {
	tests := []struct {
		name        string
		osRelease   string
		distro      string
		releaseFile string
		dbSource    string
	}{
		{"debian", "ID=debian\nVERSION_ID=\"12\"\n", distroDebian, releaseFileDebian, dbDpkg},
		{"ubuntu", "ID=ubuntu\nVERSION_ID=\"24.04\"\n", distroUbuntu, releaseFileUbuntu, dbDpkg},
		{"alpine", "ID=alpine\nVERSION_ID=\"3.20.10\"\n", distroAlpine, releaseFileAlpine, dbApk},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := stageRoot(t)
			writeStageFile(t, root, "etc/os-release", tc.osRelease)

			m := detectOSMeta(root)
			if m.distro != tc.distro {
				t.Errorf("distro = %q, want %q", m.distro, tc.distro)
			}
			if m.releaseFile != tc.releaseFile {
				t.Errorf("releaseFile = %q, want %q", m.releaseFile, tc.releaseFile)
			}
			if m.dbSource != tc.dbSource {
				t.Errorf("dbSource = %q, want %q", m.dbSource, tc.dbSource)
			}
			if m.imagePath != tc.dbSource {
				t.Errorf("imagePath = %q, want %q", m.imagePath, tc.dbSource)
			}
		})
	}
}

func TestDetectOSMetaWithoutOSRelease(t *testing.T) {
	root := stageRoot(t)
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
	m := detectOSMeta(stageRoot(t))
	if m.distro != "" {
		t.Errorf("distro = %q, want it to be empty", m.distro)
	}
	if m.releaseFile != "" {
		t.Errorf("releaseFile = %q, want it to be empty", m.releaseFile)
	}
	if m.dbSource != "" {
		t.Errorf("dbSource = %q, want it to be empty", m.dbSource)
	}
}

func TestDetectOSMetaNamesTheDistributionByItsDatabase(t *testing.T) {
	root := stageRoot(t)
	// A stage without a release file but with a package database: the
	// database names the distribution, so the image can still be scanned.
	writeStageFile(t, root, "var/lib/dpkg/status", "Package: bash\nStatus: install ok installed\n\n")

	m := detectOSMeta(root)
	if m.dbSource != dbDpkg {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbDpkg)
	}
	if m.imagePath != dbDpkg {
		t.Errorf("imagePath = %q, want %q", m.imagePath, dbDpkg)
	}
	if m.releaseFile != "" {
		t.Errorf("releaseFile = %q, want it to be empty", m.releaseFile)
	}
}

func TestDetectOSMetaNamesAlpineByItsDatabase(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "lib/apk/db/installed", "C:Q1aaa=\nP:busybox\nV:1.36.1-r2\n\n")

	m := detectOSMeta(root)
	if m.dbSource != dbApk {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbApk)
	}
}

func TestDetectOSMetaOfAnUbuntuWithoutOSRelease(t *testing.T) {
	root := stageRoot(t)
	// An Ubuntu holds /etc/debian_version too, and it says "trixie/sid".
	// The lsb-release names it, so it is read first.
	writeStageFile(t, root, "etc/lsb-release", "DISTRIB_ID=Ubuntu\nDISTRIB_RELEASE=24.04\n")
	writeStageFile(t, root, "etc/debian_version", "trixie/sid\n")

	m := detectOSMeta(root)
	if m.distro != distroUbuntu {
		t.Errorf("distro = %q, want %q", m.distro, distroUbuntu)
	}
	if m.releaseFile != releaseFileUbuntu {
		t.Errorf("releaseFile = %q, want %q", m.releaseFile, releaseFileUbuntu)
	}
}

func TestDetectOSMetaOfADistributionThatIsNotUbuntu(t *testing.T) {
	root := stageRoot(t)
	// Every distribution of the Ubuntu family ships an lsb-release, and
	// only Ubuntu says so in it.
	writeStageFile(t, root, "etc/lsb-release", "DISTRIB_ID=LinuxMint\nDISTRIB_RELEASE=22\n")
	writeStageFile(t, root, "var/lib/dpkg/status", "Package: bash\nStatus: install ok installed\n\n")

	m := detectOSMeta(root)
	if m.distro == distroUbuntu {
		t.Error("distro = ubuntu, want it to be something else")
	}
	if m.dbSource != dbDpkg {
		t.Errorf("dbSource = %q, want %q", m.dbSource, dbDpkg)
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

func TestReleaseValueReadsTheID(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "NAME=\"Debian GNU/Linux\"\nID=debian\nVERSION_ID=\"12\"\n")

	if id := releaseValue(filepath.Join(root, "etc/os-release"), "ID"); id != "debian" {
		t.Errorf("releaseValue() = %q, want %q", id, "debian")
	}
}

func TestReleaseValueOfAFileThatIsNotThere(t *testing.T) {
	if id := releaseValue(filepath.Join(stageRoot(t), "nowhere"), "ID"); id != "" {
		t.Errorf("releaseValue() = %q, want it to be empty", id)
	}
}

func TestReleaseValueWithoutTheKey(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "NAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\n")

	if id := releaseValue(filepath.Join(root, "etc/os-release"), "ID"); id != "" {
		t.Errorf("releaseValue() = %q, want it to be empty", id)
	}
}

func TestReleaseValueOfAnUbuntu(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "ID=ubuntu\nID_LIKE=debian\n")

	if id := releaseValue(filepath.Join(root, "etc/os-release"), "ID"); id != "ubuntu" {
		t.Errorf("releaseValue() = %q, want %q", id, "ubuntu")
	}
}

// dpkgStage makes a stage with a package database of three packages: bash,
// which owns /bin/bash, coreutils, which owns /bin/cp, and apt, which owns
// /usr/bin/apt.
func dpkgStage(t *testing.T) string {
	t.Helper()
	root := stageRoot(t)
	status := "Package: bash\nStatus: install ok installed\nArchitecture: amd64\nVersion: 5.2.15-2\n\n" +
		"Package: coreutils\nStatus: install ok installed\nArchitecture: amd64\nVersion: 9.1-1\n\n" +
		"Package: apt\nStatus: install ok installed\nArchitecture: amd64\nVersion: 2.6.1\n\n"
	writeStageFile(t, root, "var/lib/dpkg/status", status)
	writeStageFile(t, root, "var/lib/dpkg/info/bash.list", "/bin/bash\n/bin/sh\n")
	writeStageFile(t, root, "var/lib/dpkg/info/coreutils.list", "/bin/cp\n")
	writeStageFile(t, root, "var/lib/dpkg/info/apt.list", "/usr/bin/apt\n")
	return root
}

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
	root := stageRoot(t)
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
	root := stageRoot(t)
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
	root := stageRoot(t)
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

func TestDpkgListWithoutADatabase(t *testing.T) {
	list, err := dpkgList(stageRoot(t), map[string]bool{})
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if list != "" {
		t.Errorf("dpkgList() = %q, want it to be empty", list)
	}
}

func TestDpkgListFindsAPackageWhoseFileHasASpaceInItsName(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "var/lib/dpkg/status",
		"Package: weird\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1.0\n\n")
	// A path of a package can hold a space: the file list holds one path per
	// line, not one word per line.
	writeStageFile(t, root, "var/lib/dpkg/info/weird.list", "/opt/My App\n")
	files := map[string]bool{filepath.Join(root, "opt/My App"): true}

	list, err := dpkgList(root, files)
	if err != nil {
		t.Fatalf("dpkgList() error = %v", err)
	}
	if !strings.Contains(list, "Package: weird") {
		t.Errorf("dpkgList() = %q, want it to hold the weird package", list)
	}
}

func TestApkListKeepsThePackagesOfTheImage(t *testing.T) {
	root := stageRoot(t)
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
	root := stageRoot(t)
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

func TestApkListKeepsTheParagraphAsItIs(t *testing.T) {
	root := stageRoot(t)
	installed := "C:Q1ddd=\nP:busybox\nV:1.36.1-r2\nF:bin\nR:busybox\n"
	writeStageFile(t, root, "lib/apk/db/installed", installed)
	files := map[string]bool{filepath.Join(root, "bin/busybox"): true}

	list, err := apkList(root, files)
	if err != nil {
		t.Fatalf("apkList() error = %v", err)
	}
	if !strings.Contains(list, "V:1.36.1-r2") {
		t.Errorf("apkList() = %q, want it to keep the fields of the package", list)
	}
}

func TestApkListWithoutADatabase(t *testing.T) {
	list, err := apkList(stageRoot(t), map[string]bool{})
	if err != nil {
		t.Fatalf("apkList() error = %v", err)
	}
	if list != "" {
		t.Errorf("apkList() = %q, want it to be empty", list)
	}
}

func TestWriteOSMetadataWritesTheReleaseFilesAndThePackageList(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	writeStageFile(t, root, "etc/debian_version", "12.15\n")
	writeStageFile(t, root, "bin/bash", "binary")
	tree := stageRoot(t)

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
	if strings.Contains(string(data), "Package: apt") {
		t.Errorf("the package list = %q, want it to leave the apt package out", data)
	}
}

func TestWriteOSMetadataCopiesTheReleaseFile(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "etc/debian_version", "12.15\n")
	tree := stageRoot(t)

	if err := writeOSMetadata(root, tree, nil, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tree, "etc/debian_version"))
	if err != nil {
		t.Fatalf("etc/debian_version is not in the tree: %v", err)
	}
	if string(data) != "12.15\n" {
		t.Errorf("etc/debian_version = %q, want %q", data, "12.15\n")
	}
}

func TestWriteOSMetadataWithoutADatabase(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	tree := stageRoot(t)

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
	tree := stageRoot(t)

	// Nothing of the stage is in the image.
	if err := writeOSMetadata(root, tree, nil, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "var/lib/dpkg/status")); !os.IsNotExist(err) {
		t.Errorf("the package list is in the tree, want it to be left out: %v", err)
	}
}

func TestWriteOSMetadataOfAnUnknownStage(t *testing.T) {
	tree := stageRoot(t)

	if err := writeOSMetadata(stageRoot(t), tree, nil, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "var/lib/dpkg/status")); !os.IsNotExist(err) {
		t.Errorf("the package list is in the tree, want it to be left out: %v", err)
	}
}

func TestWriteOSMetadataKeepsThePackagesOfAnEarlierRun(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "bin/bash", "binary")
	writeStageFile(t, root, "bin/cp", "binary")
	tree := stageRoot(t)

	// The first run packages bash into the tree.
	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: filepath.Join(root, "bin/bash")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	// The second run packages cp into the same tree. The tree keeps the
	// files of the first run, so the list has to keep its packages too.
	libs = []lib{{kind: kindLib, dest: "/bin/cp", src: filepath.Join(root, "bin/cp")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tree, "var/lib/dpkg/status"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Package: bash") {
		t.Errorf("the package list = %q, want it to hold the bash package of the first run", data)
	}
	if !strings.Contains(string(data), "Package: coreutils") {
		t.Errorf("the package list = %q, want it to hold the coreutils package of the second run", data)
	}
}

func TestWriteOSMetadataSaysHowManyPackagesTheImageHolds(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	writeStageFile(t, root, "bin/bash", "binary")
	tree := stageRoot(t)

	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: filepath.Join(root, "bin/bash")}}
	out := captureStderr(t, func() {
		if err := writeOSMetadata(root, tree, libs, nil); err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	})
	if !strings.Contains(out, "1 packages of the debian stage") {
		t.Errorf("the message = %q, want it to name the package of the image", out)
	}
}

func TestWriteOSMetadataWarnsWhenTheStageHasNoDatabase(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	tree := stageRoot(t)

	out := captureStderr(t, func() {
		if err := writeOSMetadata(root, tree, nil, nil); err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	})
	if !strings.Contains(out, "the stage holds no package database") {
		t.Errorf("the message = %q, want it to say that the stage has no database", out)
	}
}

func TestWriteOSMetadataWarnsWhenTheImageHoldsNoPackage(t *testing.T) {
	root := dpkgStage(t)
	tree := stageRoot(t)

	out := captureStderr(t, func() {
		if err := writeOSMetadata(root, tree, nil, nil); err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	})
	if !strings.Contains(out, "the image holds no package of the stage") {
		t.Errorf("the message = %q, want it to say that the image holds no package", out)
	}
}

func TestWriteOSMetadataWritesThePackageListWithoutAReleaseFile(t *testing.T) {
	root := dpkgStage(t)
	tree := stageRoot(t)

	// The stage has no release file, only the package database. The
	// packages are what a scanner needs, so the list is written anyway.
	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: filepath.Join(root, "bin/bash")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tree, "var/lib/dpkg/status"))
	if err != nil {
		t.Fatalf("the package list is not in the tree: %v", err)
	}
	if !strings.Contains(string(data), "Package: bash") {
		t.Errorf("the package list = %q, want it to hold the bash package", data)
	}
}

func TestTheTreeOfAPackageRun(t *testing.T) {
	// The sequence of main(): the binaries and their libraries into the
	// tree, and the metadata of the image into it.
	root := dpkgStage(t)
	writeStageFile(t, root, "etc/debian_version", "12.15\n")
	writeStageFile(t, root, "bin/bash", "binary")
	tree := stageRoot(t)

	bin := filepath.Join(root, "bin/bash")
	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: bin}}
	if _, err := packageLibs(libs, []string{bin}, tree); err != nil {
		t.Fatalf("packageLibs() error = %v", err)
	}
	if err := writeOSMetadata(root, tree, libs, []string{bin}); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	for _, path := range []string{"etc/debian_version", "var/lib/dpkg/status"} {
		if _, err := os.Stat(filepath.Join(tree, path)); err != nil {
			t.Errorf("%s is not in the tree: %v", path, err)
		}
	}
}

func TestPackagedFilesHoldsTheLibrariesAndTheBinaries(t *testing.T) {
	root := stageRoot(t)
	library := filepath.Join(root, "usr/lib/libc.so.6")
	bin := filepath.Join(root, "bin/bash")
	files := packagedFiles([]lib{{kind: kindLib, dest: "/lib/libc.so.6", src: library}}, []string{bin})

	if !files[library] {
		t.Errorf("packagedFiles() = %v, want it to hold %q", files, library)
	}
	if !files[bin] {
		t.Errorf("packagedFiles() = %v, want it to hold %q", files, bin)
	}
}

func TestPackagedFilesHoldsTheFileBehindALink(t *testing.T) {
	root := stageRoot(t)
	target := filepath.Join(root, "usr/lib/libc.so.6")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("elf"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "lib/libc.so.6")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	files := packagedFiles([]lib{{kind: kindLib, dest: link, src: target}}, nil)
	if !files[target] {
		t.Errorf("packagedFiles() = %v, want it to hold %q", files, target)
	}
}

func TestDetectOSMetaWithoutOSReleaseFindsAlpine(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/alpine-release", "3.20.10\n")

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

func TestWriteOSMetadataWritesTheListOfAnApkStage(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "ID=alpine\nVERSION_ID=\"3.20.10\"\n")
	writeStageFile(t, root, "etc/alpine-release", "3.20.10\n")
	writeStageFile(t, root, "lib/apk/db/installed",
		"C:Q1aaa=\nP:busybox\nV:1.36.1-r2\nF:bin\nR:busybox\n\n"+
			"C:Q1bbb=\nP:musl\nV:1.2.5-r0\nF:lib\nR:ld-musl-aarch64.so.1\n\n")
	tree := stageRoot(t)

	libs := []lib{{kind: kindLib, dest: "/bin/busybox", src: filepath.Join(root, "bin/busybox")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(tree, "lib/apk/db/installed"))
	if err != nil {
		t.Fatalf("the package list is not in the tree: %v", err)
	}
	if !strings.Contains(string(data), "P:busybox") {
		t.Errorf("the package list = %q, want it to hold the busybox package", data)
	}
	if strings.Contains(string(data), "P:musl") {
		t.Errorf("the package list = %q, want it to leave the musl package out", data)
	}
}

func TestMergePackageListsTakesThePackageOfTheNewList(t *testing.T) {
	old := "Package: libc6\nStatus: install ok installed\nVersion: 2.36-9\n"
	list := "Package: libc6\nStatus: install ok installed\nVersion: 2.36-10\n"

	merged := mergePackageLists(old, list)
	if strings.Contains(merged, "2.36-9") {
		t.Errorf("mergePackageLists() = %q, want the version of the old list gone", merged)
	}
	if !strings.Contains(merged, "2.36-10") {
		t.Errorf("mergePackageLists() = %q, want the version of the new list", merged)
	}
	if n := strings.Count(merged, "Package: libc6"); n != 1 {
		t.Errorf("mergePackageLists() holds the package %d times, want once", n)
	}
}

func TestMergePackageListsOfAnApkStage(t *testing.T) {
	old := "C:Q1aaa=\nP:busybox\nV:1.36.1-r2\nF:bin\nR:busybox\n"
	list := "C:Q1bbb=\nP:busybox\nV:1.36.1-r3\nF:bin\nR:busybox\n"

	merged := mergePackageLists(old, list)
	if strings.Contains(merged, "1.36.1-r2") {
		t.Errorf("mergePackageLists() = %q, want the version of the old list gone", merged)
	}
	if !strings.Contains(merged, "1.36.1-r3") {
		t.Errorf("mergePackageLists() = %q, want the version of the new list", merged)
	}
	if n := strings.Count(merged, "P:busybox"); n != 1 {
		t.Errorf("mergePackageLists() holds the package %d times, want once", n)
	}
}

func TestLockTreeHoldsTheLockOfTheTree(t *testing.T) {
	tree := stageRoot(t)
	unlock, err := lockTree(tree)
	if err != nil {
		t.Fatalf("lockTree() error = %v", err)
	}
	defer unlock()

	// Another open file of the same folder must not get the lock.
	d, err := os.Open(tree)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		t.Error("the tree is not locked while the list is written")
	}
}

func TestWriteOSMetadataWaitsForTheLockOfTheTree(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "bin/bash", "binary")
	tree := stageRoot(t)
	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: filepath.Join(root, "bin/bash")}}

	// A run that holds the tree: the tool has to wait for it, or the two
	// runs would each write a list without the packages of the other.
	unlock, err := lockTree(tree)
	if err != nil {
		t.Fatalf("lockTree() error = %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- writeOSMetadata(root, tree, libs, nil) }()
	select {
	case <-done:
		t.Fatal("writeOSMetadata() wrote the list while another run held the tree")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writeOSMetadata() did not finish after the lock was released")
	}
}

func TestWriteOSMetadataLeavesTheListWhenItCannotReplaceIt(t *testing.T) {
	root := dpkgStage(t)
	writeStageFile(t, root, "bin/bash", "binary")
	tree := stageRoot(t)

	libs := []lib{{kind: kindLib, dest: "/bin/bash", src: filepath.Join(root, "bin/bash")}}
	if err := writeOSMetadata(root, tree, libs, nil); err != nil {
		t.Fatalf("writeOSMetadata() error = %v", err)
	}
	path := filepath.Join(tree, "var/lib/dpkg/status")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// The folder of the list cannot take a new file. A list that is written
	// in place would be cut off by a run that dies half way; one that is
	// replaced as a whole leaves the old list alone.
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	libs = []lib{{kind: kindLib, dest: "/bin/cp", src: filepath.Join(root, "bin/cp")}}
	if err := writeOSMetadata(root, tree, libs, nil); err == nil {
		t.Error("writeOSMetadata() error = nil, want it to say it cannot write the list")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("the list changed after a write that failed:\n%q\nwant\n%q", after, before)
	}
}

func TestWriteOSMetadataSaysTheListOfTheTreeStays(t *testing.T) {
	// A tree an earlier run filled, and a stage without a package database:
	// the list of the tree is the one of that run, so the image can still
	// be scanned.
	root := stageRoot(t)
	writeStageFile(t, root, "etc/os-release", "ID=debian\nVERSION_ID=\"12\"\n")
	tree := stageRoot(t)
	list := filepath.Join(tree, "var/lib/dpkg/status")
	if err := os.MkdirAll(filepath.Dir(list), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(list, []byte("Package: bash\nStatus: install ok installed\nVersion: 5.2.15-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := captureStderr(t, func() {
		if err := writeOSMetadata(root, tree, nil, nil); err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	})
	if !strings.Contains(out, "the list the tree holds is the one of an earlier run") {
		t.Errorf("the message = %q, want it to say that the list of the tree stays", out)
	}
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Package: bash") {
		t.Errorf("the list of the tree = %q, want it to be left as it is", data)
	}
}

func TestWriteOSMetadataSaysTheStageHasNoFileLists(t *testing.T) {
	root := stageRoot(t)
	writeStageFile(t, root, "var/lib/dpkg/status",
		"Package: bash\nStatus: install ok installed\nArchitecture: amd64\nVersion: 5.2.15-2\n\n")
	// The file lists of the packages are gone: a stage that slimmed its
	// package database away. No package can be named then.
	tree := stageRoot(t)

	out := captureStderr(t, func() {
		if err := writeOSMetadata(root, tree, nil, nil); err != nil {
			t.Fatalf("writeOSMetadata() error = %v", err)
		}
	})
	if !strings.Contains(out, "no file lists") {
		t.Errorf("the message = %q, want it to name the missing file lists", out)
	}
}
