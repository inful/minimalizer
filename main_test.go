package main

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeELF writes a file the tool reads as a binary: an ELF header for the
// machine of this host, so the tool does not skip it as a binary of another
// machine.
func writeELF(t *testing.T, path string) string {
	t.Helper()
	return writeELFFor(t, path, stageMachine())
}

// writeELFFor writes an ELF header for the given machine. The file has no
// program header and no section: it holds nothing but the header the tool
// reads.
func writeELFFor(t *testing.T, path string, machine elf.Machine) string {
	t.Helper()
	h := make([]byte, 64)
	copy(h, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	binary.LittleEndian.PutUint16(h[16:], 2)               // e_type: ET_EXEC
	binary.LittleEndian.PutUint16(h[18:], uint16(machine)) // e_machine
	binary.LittleEndian.PutUint32(h[20:], 1)               // e_version
	binary.LittleEndian.PutUint16(h[52:], 64)              // e_ehsize
	binary.LittleEndian.PutUint16(h[54:], 56)              // e_phentsize
	binary.LittleEndian.PutUint16(h[58:], 64)              // e_shentsize
	if err := os.WriteFile(path, h, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// otherMachine is a machine that is not the one of this host.
func otherMachine(t *testing.T) elf.Machine {
	t.Helper()
	if stageMachine() == elf.EM_AARCH64 {
		return elf.EM_X86_64
	}
	return elf.EM_AARCH64
}

func TestExpandBinaries(t *testing.T) {
	dir := t.TempDir()
	writeELF(t, filepath.Join(dir, "app"))
	writeELF(t, filepath.Join(dir, "worker"))
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	// a symlink that points nowhere: it is not a binary
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "dead")); err != nil {
		t.Fatal(err)
	}

	// A plain argument stays as it is, a pattern becomes the binaries it
	// matches. A file that is not a binary, a folder and a broken symlink
	// are skipped, and the same binary is not analysed twice.
	got, err := expandBinaries([]string{filepath.Join(dir, "app"), filepath.Join(dir, "*")})
	if err != nil {
		t.Fatalf("expandBinaries() error = %v", err)
	}
	want := []string{filepath.Join(dir, "app"), filepath.Join(dir, "worker")}
	if !slices.Equal(got, want) {
		t.Errorf("binaries = %v, want %v", got, want)
	}
}

func TestExpandBinariesTakesAFileWhoseNameHoldsAGlobCharacter(t *testing.T) {
	// The file is there, so it is that file and not a pattern: the glob
	// would read the bracket as "the character 1".
	dir := t.TempDir()
	bin := filepath.Join(dir, "lib[1]", "app")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	writeELF(t, bin)

	got, err := expandBinaries([]string{bin})
	if err != nil {
		t.Fatalf("expandBinaries() error = %v", err)
	}
	if !slices.Equal(got, []string{bin}) {
		t.Errorf("binaries = %v, want %v", got, []string{bin})
	}
}

func TestExpandBinariesRefusesWhatItCannotUse(t *testing.T) {
	dir := t.TempDir()
	// a file that is not a binary
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		arg  string
		want string
	}{
		{
			name: "a pattern that matches nothing",
			arg:  filepath.Join(dir, "nothing*"),
			want: "no file matches",
		},
		{
			name: "a pattern that matches no binary",
			arg:  filepath.Join(dir, "README*"),
			want: "no binary matches",
		},
		{
			name: "a broken pattern",
			arg:  filepath.Join(dir, "[app"),
			want: "not a valid pattern",
		},
		{
			name: "a double star",
			arg:  filepath.Join(dir, "**", "app"),
			want: "** is not supported",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := expandBinaries([]string{tc.arg}); err == nil {
				t.Fatalf("expandBinaries() did not fail on %q", tc.arg)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expandBinaries() error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestExpandBinariesSkipsAFileItCannotRead(t *testing.T) {
	// A file with the ELF magic and nothing else: the tool reads the
	// header, so it cannot use the file. It must be skipped, not fatal:
	// a folder of a distributor can hold one.
	dir := t.TempDir()
	writeELF(t, filepath.Join(dir, "app"))
	if err := os.WriteFile(filepath.Join(dir, "broken"), []byte("\x7fELF"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := expandBinaries([]string{filepath.Join(dir, "*")})
	if err != nil {
		t.Fatalf("expandBinaries() error = %v", err)
	}
	want := []string{filepath.Join(dir, "app")}
	if !slices.Equal(got, want) {
		t.Errorf("binaries = %v, want %v", got, want)
	}
}

func TestExpandBinariesSkipsABinaryOfAnotherMachine(t *testing.T) {
	// The loader of this stage cannot list the libraries of a binary
	// built for another machine, so the file is skipped.
	if stageMachine() == elf.EM_NONE {
		t.Skip("the machine of this host cannot be told")
	}
	dir := t.TempDir()
	writeELF(t, filepath.Join(dir, "app"))
	writeELFFor(t, filepath.Join(dir, "foreign"), otherMachine(t))

	got, err := expandBinaries([]string{filepath.Join(dir, "*")})
	if err != nil {
		t.Fatalf("expandBinaries() error = %v", err)
	}
	want := []string{filepath.Join(dir, "app")}
	if !slices.Equal(got, want) {
		t.Errorf("binaries = %v, want %v", got, want)
	}
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want options
	}{
		{
			name: "just a binary",
			args: []string{"/out/app"},
			want: options{stage: "builder", binaries: []string{"/out/app"}},
		},
		{
			name: "a stage name",
			args: []string{"--stage", "build", "/out/app"},
			want: options{stage: "build", binaries: []string{"/out/app"}},
		},
		{
			name: "package without a folder",
			args: []string{"--package", "/out/app"},
			want: options{stage: "builder", packageDir: defaultRootfs, binaries: []string{"/out/app"}},
		},
		{
			name: "package with a folder",
			args: []string{"--package=/out/rootfs", "/out/app"},
			want: options{stage: "builder", packageDir: "/out/rootfs", binaries: []string{"/out/app"}},
		},
		{
			name: "package turned off",
			args: []string{"--package=false", "/out/app"},
			want: options{stage: "builder", binaries: []string{"/out/app"}},
		},
		{
			name: "several binaries",
			args: []string{"/out/app", "/out/worker"},
			want: options{stage: "builder", binaries: []string{"/out/app", "/out/worker"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := parseArgs(tc.args)
			if err != nil {
				t.Fatalf("parseArgs() error = %v", err)
			}
			if opts.stage != tc.want.stage {
				t.Errorf("stage = %q, want %q", opts.stage, tc.want.stage)
			}
			if opts.packageDir != tc.want.packageDir {
				t.Errorf("packageDir = %q, want %q", opts.packageDir, tc.want.packageDir)
			}
			if strings.Join(opts.binaries, " ") != strings.Join(tc.want.binaries, " ") {
				t.Errorf("binaries = %v, want %v", opts.binaries, tc.want.binaries)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	bin := writeELF(t, filepath.Join(dir, "app"))

	tests := []struct {
		name string
		opts options
		want string
	}{
		{
			name: "a plain run",
			opts: options{stage: "builder", binaries: []string{bin}},
		},
		{
			name: "json and package together",
			opts: options{stage: "builder", asJSON: true, packageDir: defaultRootfs, binaries: []string{bin}},
			want: "cannot be combined",
		},
		{
			name: "an empty stage name",
			opts: options{stage: "", binaries: []string{bin}},
			want: "stage name cannot be empty",
		},
		{
			name: "a stage name with a slash",
			opts: options{stage: "a/b", binaries: []string{bin}},
			want: "cannot contain a slash",
		},
		{
			name: "a stage name with a space",
			opts: options{stage: "a b", binaries: []string{bin}},
			want: "not a Docker stage name",
		},
		{
			name: "a stage name with a bracket",
			opts: options{stage: "build[1", binaries: []string{bin}},
			want: "not a Docker stage name",
		},
		{
			name: "a stage name with a colon",
			opts: options{stage: "my:stage", binaries: []string{bin}},
			want: "not a Docker stage name",
		},
		{
			name: "a package folder with a space",
			opts: options{stage: "builder", packageDir: "/out/my tree", binaries: []string{bin}},
			want: "Dockerfile line",
		},
		{
			name: "a package folder with a newline",
			opts: options{stage: "builder", packageDir: "/out/tree\nRUN evil", binaries: []string{bin}},
			want: "Dockerfile line",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			err := validate(&opts)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("validate() error = %v, want none", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validate() did not fail, want an error about %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("validate() error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestCheckPackageForm(t *testing.T) {
	dir := t.TempDir()
	bin := writeELF(t, filepath.Join(dir, "app"))
	other := writeELF(t, filepath.Join(dir, "worker"))
	folder := filepath.Join(dir, "rootfs")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	// the old form: --package FOLDER BINARY. The folder exists.
	if err := checkPackageForm(defaultRootfs, []string{folder, bin}); err == nil {
		t.Error("checkPackageForm() did not catch an existing folder")
	}
	// the old form: the folder does not exist yet, the tool would create it.
	// The message has to name both cases: the folder of the tree, and a
	// binary that is not there.
	err := checkPackageForm(defaultRootfs, []string{filepath.Join(dir, "new"), bin})
	if err == nil {
		t.Fatal("checkPackageForm() did not catch a folder that does not exist yet")
	}
	if !strings.Contains(err.Error(), "if it is a binary, it has to be there") {
		t.Errorf("checkPackageForm() error = %v, want it to mention a missing binary", err)
	}
	// the old form in the other order: the binaries are sorted before they
	// reach here, so the folder is not the first one.
	if err := checkPackageForm(defaultRootfs, []string{bin, filepath.Join(dir, "new")}); err == nil {
		t.Error("checkPackageForm() did not catch a folder that does not exist yet, with the binary first")
	}
	// the new form: one binary.
	if err := checkPackageForm(defaultRootfs, []string{bin}); err != nil {
		t.Errorf("checkPackageForm() error = %v, want none", err)
	}
	// the new form: several binaries.
	if err := checkPackageForm(defaultRootfs, []string{bin, other}); err != nil {
		t.Errorf("checkPackageForm() error = %v, want none", err)
	}
	// the new form: the first binary is not an ELF file. The error about
	// the file itself is better than advice about the flag.
	script := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkPackageForm(defaultRootfs, []string{script, bin}); err != nil {
		t.Errorf("checkPackageForm() error = %v, want none", err)
	}
}

func TestReadELFRefusesAFileThatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	if _, err := readELF(filepath.Join(dir, "nowhere")); err == nil {
		t.Error("readELF() of a file that does not exist = nil, want an error")
	}
}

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
	err := validate(&options{stage: "builder", osMetadata: true})
	if err == nil || !strings.Contains(err.Error(), "--package") {
		t.Errorf("validate() error = %v, want it to ask for --package", err)
	}
}
