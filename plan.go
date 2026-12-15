package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	kindLib    = "library"
	kindInterp = "interpreter"
	kindCache  = "cache"
)

// badPathChars would break the Dockerfile lines we print.
//
// The glob characters are in there because the source of a COPY is a glob: a
// path with a "*", a "?" or a "[" in it matches a different file, or none at
// all, and the build says nothing about it.
const badPathChars = " \t\n#\"'$[*?"

// badCommentChars would break out of a comment line we print.
const badCommentChars = "\r\n"

// tempPrefix is the name of the temporary file copyFile writes next to its
// destination. A run that is killed leaves it behind.
const tempPrefix = ".minimalizer-tmp-"

// markerName is the file next to the package folder that says the folder
// belongs to minimalizer, so it may be replaced on the next run.
//
// It lives NEXT TO the folder on purpose. Inside it, it would be copied into
// the image, and the statements would have to name every top folder of the
// tree — and those differ per platform (lib64 on amd64, lib on arm64), so
// one Dockerfile could not build both.
//
// The content is checked as well: a file that happens to have the same name
// does not give the tool permission to delete anything.
const markerName = ".minimalizer"

// markerContent marks a folder as minimalizer's own.
const markerContent = "minimalizer package folder\n"

// lib is one file that has to end up in the final image.
type lib struct {
	kind   string
	soname string
	dest   string // path the dynamic loader looks for
	src    string // real file in the builder stage
	size   int64
	usedBy []string
}

// defaultDirs are the directories the dynamic loader searches when there is
// neither a cache nor a search path in the binary to guide it.
var defaultDirs = []string{"/lib", "/usr/lib", "/lib64", "/usr/lib64", "/usr/local/lib", "/usr/local/lib64"}

// searchPaths are the places the loader looks for the libraries of one
// binary.
type searchPaths struct {
	needed  []string // the sonames the binary asks for itself
	rpath   []string // DT_RPATH: the libraries of the binary inherit it
	runpath []string // DT_RUNPATH: only the libraries the binary asks for
}

// collect resolves the shared libraries of every binary into a deduplicated
// and deterministic list.
func collect(binaries []string, withCache bool) ([]lib, error) {
	byDest := map[string]lib{}
	// The search paths of each binary, so a library is judged against the
	// binary that needs it and not against the ones that happen to be
	// analysed in the same run.
	paths := map[string]searchPaths{}
	for _, bin := range binaries {
		info, err := readELF(bin)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", bin, err)
		}
		paths[bin] = searchPathsFor(bin, info)

		deps, err := lddDeps(bin, info)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", bin, err)
		}
		if err := merge(byDest, deps, bin); err != nil {
			return nil, err
		}
	}

	libs := make([]lib, 0, len(byDest))
	for _, l := range byDest {
		libs = append(libs, l)
	}
	if withCache {
		c, err := resolveCache()
		if err != nil {
			return nil, err
		}
		if c != nil {
			libs = append(libs, *c)
		}
	}
	slices.SortFunc(libs, func(a, b lib) int {
		if rank(a) != rank(b) {
			return rank(a) - rank(b)
		}
		return strings.Compare(a.dest, b.dest)
	})

	warnNeedsCache(libs, paths, withCache)
	return libs, nil
}

// warnNeedsCache warns about every library that the loader can only find
// through its cache. The search paths of each binary are looked at on its
// own: a library that one binary finds through its rpath can still be a
// problem for another binary that has none.
//
// Nothing is said when the cache is copied into the image: the loader finds
// the library then.
func warnNeedsCache(libs []lib, paths map[string]searchPaths, withCache bool) {
	if withCache {
		return
	}
	for _, l := range libs {
		if l.kind != kindLib {
			continue
		}
		for _, bin := range l.usedBy {
			if needsCache(l, paths[bin]) {
				fmt.Fprintf(os.Stderr, "minimalizer: warning: %s is only found through the loader cache, the image may need --ld-cache to run %s\n", l.dest, bin)
				break
			}
		}
	}
}

// merge adds the dependencies of one binary to the files that have to be
// copied. A file that is already known keeps its first source, and the list
// of binaries that need it grows.
func merge(byDest map[string]lib, deps []dep, bin string) error {
	for _, d := range deps {
		if prev, ok := byDest[d.path]; ok {
			// Already resolved for another binary: only the list of
			// users grows. Resolving it again would repeat the same
			// file system work for every binary.
			if !slices.Contains(prev.usedBy, bin) {
				prev.usedBy = append(prev.usedBy, bin)
			}
			byDest[d.path] = prev
			continue
		}
		l, err := resolve(d)
		if err != nil {
			return fmt.Errorf("%s: %w", bin, err)
		}
		l.usedBy = []string{bin}
		byDest[l.dest] = l
	}
	return nil
}

// resolve turns an ldd entry into a copy instruction: the destination is the
// path the dynamic loader looks for, the source is the real file behind any
// symlink. The image has to hold regular files: a builder that copies the
// link instead of the file leaves the loader with nothing to open.
//
// The paths are not checked here: whether they can be written in a Dockerfile
// line depends on the mode the tool runs in.
func resolve(d dep) (lib, error) {
	resolved, err := filepath.EvalSymlinks(d.path)
	if err != nil {
		return lib{}, fmt.Errorf("cannot resolve %s: %w", d.path, err)
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		return lib{}, fmt.Errorf("cannot stat %s: %w", resolved, err)
	}
	if !fi.Mode().IsRegular() {
		return lib{}, fmt.Errorf("%s is not a regular file", resolved)
	}
	kind := kindLib
	if d.soname == "" {
		kind = kindInterp
	}
	return lib{kind: kind, soname: d.soname, dest: d.path, src: resolved, size: fi.Size()}, nil
}

// resolveCache resolves the loader cache, if the stage has one.
func resolveCache() (*lib, error) {
	const path = "/etc/ld.so.cache"
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("cannot stat %s: %w", path, err)
	}
	l, err := resolve(dep{path: path})
	if err != nil {
		return nil, err
	}
	l.kind = kindCache
	return &l, nil
}

// rank orders the output: the interpreter first, then the loader cache, then
// the libraries.
func rank(l lib) int {
	switch l.kind {
	case kindInterp:
		return 0
	case kindCache:
		return 1
	default:
		return 2
	}
}

// searchPathsFor returns the places the loader looks for the libraries of
// one binary.
func searchPathsFor(bin string, info elfInfo) searchPaths {
	abs, err := filepath.Abs(bin)
	if err != nil {
		abs = bin
	}
	dir := filepath.Dir(abs)
	return searchPaths{
		needed:  info.needed,
		rpath:   expandOrigin(info.rpath, dir),
		runpath: expandOrigin(info.runpath, dir),
	}
}

// expandOrigin replaces $ORIGIN in the search paths of a binary with the
// folder the binary is in: that is what the loader looks in, not a folder
// called "$ORIGIN".
//
// The loader takes ${ORIGIN} as well, so both forms are replaced. The braced
// one goes first: replacing "$ORIGIN" in "${ORIGIN}" would leave the braces
// behind.
func expandOrigin(dirs []string, dir string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = strings.ReplaceAll(d, "${ORIGIN}", dir)
		d = strings.ReplaceAll(d, "$ORIGIN", dir)
		out = append(out, d)
	}
	return out
}

// needsCache reports whether the loader can only find a library through its
// cache: it is neither in a default folder nor in a search path that applies
// to it.
//
// DT_RPATH is inherited by the libraries of the binary, DT_RUNPATH is not:
// it only applies to the libraries the binary asks for itself. A library of a
// library is therefore only covered by the rpath.
func needsCache(l lib, paths searchPaths) bool {
	if underAny(l.dest, defaultDirs) || underAny(l.dest, paths.rpath) {
		return false
	}
	// The runpath of the binary only applies to the libraries the binary
	// asks for itself. The libraries of a library do not inherit it.
	if slices.Contains(paths.needed, l.soname) && underAny(l.dest, paths.runpath) {
		return false
	}
	return true
}

// underAny reports whether a path is inside one of the folders.
func underAny(path string, dirs []string) bool {
	for _, dir := range dirs {
		if dir == "" {
			// An empty entry in a search path is not a folder. It must
			// not match every path, or it silences the warning for the
			// whole binary.
			continue
		}
		if path == dir || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

// checkCopyPath refuses a path that cannot be written in a COPY line. what
// names the kind of path in the message.
func checkCopyPath(what, path string) error {
	if strings.ContainsAny(path, badPathChars) {
		return fmt.Errorf("the %s %q cannot be used in a Dockerfile line", what, path)
	}
	return nil
}

// checkCommentPath refuses a path that cannot be written in a comment.
func checkCommentPath(path string) error {
	if strings.ContainsAny(path, badCommentChars) {
		return fmt.Errorf("the library path %q cannot be used in a Dockerfile comment", path)
	}
	return nil
}

// label describes a library in the generated comments.
func label(l lib) string {
	switch l.kind {
	case kindInterp:
		return "(ELF interpreter)"
	case kindCache:
		return "(loader cache)"
	default:
		return l.soname
	}
}

// writeComments prints one comment line per library. The paths are only in
// comments here, so a space in one is fine; a newline is not.
func writeComments(w io.Writer, libs []lib) error {
	for _, l := range libs {
		if err := checkCommentPath(l.dest); err != nil {
			return err
		}
		if err := checkCommentPath(l.src); err != nil {
			return err
		}
	}
	for _, l := range libs {
		if _, err := fmt.Fprintf(w, "# %s %s <- %s\n", label(l), l.dest, l.src); err != nil {
			return err
		}
	}
	return nil
}

// writeDockerfile prints comments and COPY statements that can be pasted into
// a Dockerfile. Here the paths go into COPY lines, so they have to be
// printable in one.
func writeDockerfile(w io.Writer, libs []lib, stage string) error {
	for _, l := range libs {
		if err := checkCopyPath("library", l.dest); err != nil {
			return err
		}
		if err := checkCopyPath("library", l.src); err != nil {
			return err
		}
	}
	if err := writeComments(w, libs); err != nil {
		return err
	}
	for _, l := range libs {
		if _, err := fmt.Fprintln(w, copyStatement(l, stage)); err != nil {
			return err
		}
	}
	return nil
}

// packageLibs copies the libraries and the binaries into dir, laid out as
// they have to be in the final image. The whole tree can then be moved into
// the scratch image with a single COPY --from, and it contains no symlinks.
//
// The tree is added to, not replaced, so several binaries can be packaged
// into the same folder by running the tool more than once. A folder that
// minimalizer did not make is never touched.
func packageLibs(libs []lib, binaries []string, dir string) (string, error) {
	treeAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %s: %w", dir, err)
	}
	// The marker lives next to the folder, so a symlinked folder would put
	// the marker next to the link: the tool would not recognise its own
	// tree then.
	if resolved, err := filepath.EvalSymlinks(treeAbs); err == nil {
		treeAbs = resolved
	} else if fi, lerr := os.Lstat(treeAbs); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		// A link that points nowhere: the folder it names is not there,
		// and making it would fail with "file exists".
		if _, serr := os.Stat(treeAbs); errors.Is(serr, os.ErrNotExist) {
			return "", fmt.Errorf("the package folder %s points to a folder that does not exist", treeAbs)
		}
	}
	// The statement the tool prints carries this path, so it has to be
	// printable in a Dockerfile line. The path the user gave is checked
	// before anything is written; this one is what ends up in the line.
	if err := checkCopyPath("package folder", treeAbs); err != nil {
		return "", err
	}
	if len(libs) == 0 && len(binaries) == 0 {
		// Nothing to copy, so there is no folder to make.
		return treeAbs, nil
	}
	// The tree is locked while it is filled. A second run that filled it at
	// the same time would remove the temporary files of this one, and would
	// copy its own files while this one is still at it.
	unlock, err := lockTree(treeAbs)
	if err != nil {
		return "", err
	}
	defer unlock()

	leftovers, err := prepareDir(treeAbs)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(treeAbs, 0o755); err != nil {
		if errors.Is(err, os.ErrPermission) && treeAbs == defaultRootfs {
			return "", fmt.Errorf("creating %s: %w (the default tree needs write access to /; use --package=DIR for another folder)", treeAbs, err)
		}
		return "", fmt.Errorf("creating %s: %w", treeAbs, err)
	}
	// A run that was killed while copying left temporary files behind.
	// They would end up in the image, so they go before anything is copied.
	for _, leftover := range leftovers {
		if err := os.Remove(leftover); err != nil {
			return "", fmt.Errorf("removing %s: %w", leftover, err)
		}
	}
	// Mark the folder before filling it, so a run that fails in the middle
	// can still be added to by the next one.
	if err := os.WriteFile(treeAbs+markerName, []byte(markerContent), 0o644); err != nil {
		return "", fmt.Errorf("writing the marker: %w", err)
	}
	for _, l := range libs {
		dst := filepath.Join(treeAbs, l.dest)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
		}
		if err := copyFile(l.src, dst); err != nil {
			return "", fmt.Errorf("copying %s: %w", l.src, err)
		}
	}
	for _, bin := range binaries {
		// The binary keeps the path it has in the builder, like the
		// libraries do. Two binaries with the same name therefore land in
		// different places, and the path in the image is the path where
		// the binary was built.
		binAbs, err := filepath.Abs(bin)
		if err != nil {
			return "", fmt.Errorf("cannot resolve %s: %w", bin, err)
		}
		dst := filepath.Join(treeAbs, binAbs)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
		}
		if fi, err := os.Stat(dst); err == nil && fi.IsDir() {
			return "", fmt.Errorf("%s is a folder in %s, cannot put the binary there", dst, treeAbs)
		}
		if err := copyFile(binAbs, dst); err != nil {
			return "", fmt.Errorf("copying %s: %w", bin, err)
		}
	}
	return treeAbs, nil
}

// prepareDir makes sure dir is a folder that belongs to minimalizer. It
// returns the temporary files of a run that was killed, which the caller
// has to delete before it copies anything.
func prepareDir(dir string) ([]string, error) {
	marker := dir + markerName
	ours := false
	if data, err := os.ReadFile(marker); err == nil {
		if string(data) != markerContent {
			// The file next to the folder is not ours. It must not be
			// overwritten either.
			return nil, fmt.Errorf("refusing to write into %s: %s is not a minimalizer marker file", dir, marker)
		}
		// we made this folder before, so we may add to it
		ours = true
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading %s: %w", marker, err)
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("reading %s: %w", dir, err)
		}
		if len(entries) == 0 {
			return nil, nil
		}
	}
	// The folder is ours, or it holds nothing but the temporary files of a
	// run that was killed. Those are empty as far as the user is concerned.
	leftovers, onlyLeftovers, err := scanTree(dir, ours)
	if err != nil {
		return nil, err
	}
	if !ours && !onlyLeftovers {
		return nil, fmt.Errorf("refusing to write into %s: it is not empty and minimalizer did not make it", dir)
	}
	return leftovers, nil
}

// scanTree walks dir once. It returns the temporary files of a run that was
// killed and whether the folder holds nothing else.
//
// keepGoing says whether every leftover has to be found. It is needed when
// the folder is the tool's own, because a leftover can sit in any folder.
// Otherwise the walk stops at the first file that is not a leftover: the
// answer is known then, and refusing must not walk the whole machine.
func scanTree(dir string, keepGoing bool) (leftovers []string, onlyLeftovers bool, err error) {
	onlyLeftovers = true
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), tempPrefix) {
			leftovers = append(leftovers, path)
			return nil
		}
		onlyLeftovers = false
		if !keepGoing {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return leftovers, onlyLeftovers, nil
}

// writePackage prints the statement that moves the packaged files into the
// final image. One statement for the whole tree, so the same Dockerfile
// builds every platform: the top folders of the tree differ per platform.
func writePackage(w io.Writer, libs []lib, binaries []string, dir, stage string) error {
	if len(libs) == 0 && len(binaries) == 0 {
		// Nothing to copy: the binary is static, and there is no folder
		// to point at.
		return nil
	}
	if err := writeComments(w, libs); err != nil {
		return err
	}
	for _, bin := range binaries {
		abs, err := filepath.Abs(bin)
		if err != nil {
			return err
		}
		// The path is printed in a comment, so it must not be able to
		// break out of it.
		if strings.ContainsAny(abs, badCommentChars) {
			return fmt.Errorf("the binary path %q cannot be used in a Dockerfile comment", abs)
		}
		if _, err := fmt.Fprintf(w, "# binary %s\n", abs); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "COPY --from=%s %s/ /\n", stage, dir)
	return err
}

// copyFile copies a file, keeping its permissions. It writes to a temporary
// file and renames it over the destination, so copying a file onto itself
// cannot empty it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), tempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), fi.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// jsonLib is one entry of the JSON report.
type jsonLib struct {
	Kind     string   `json:"kind"`
	Soname   string   `json:"soname,omitempty"`
	Path     string   `json:"path"`
	RealPath string   `json:"realPath"`
	Size     int64    `json:"size"`
	UsedBy   []string `json:"usedBy,omitempty"`
	Copy     string   `json:"copy"`
}

// jsonReport is the whole JSON report.
type jsonReport struct {
	Binaries  []string  `json:"binaries"`
	Libraries []jsonLib `json:"libraries"`
}

// writeJSON prints the report as JSON.
func writeJSON(w io.Writer, binaries []string, libs []lib, stage string) error {
	report := jsonReport{Binaries: binaries, Libraries: make([]jsonLib, 0, len(libs))}
	for _, l := range libs {
		// The copy field is a Dockerfile line, so the paths have to be
		// printable in one.
		if err := checkCopyPath("library", l.dest); err != nil {
			return err
		}
		if err := checkCopyPath("library", l.src); err != nil {
			return err
		}
		report.Libraries = append(report.Libraries, jsonLib{
			Kind:     l.kind,
			Soname:   l.soname,
			Path:     l.dest,
			RealPath: l.src,
			Size:     l.size,
			UsedBy:   l.usedBy,
			Copy:     copyStatement(l, stage),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// copyStatement is the Dockerfile statement that installs a library.
func copyStatement(l lib, stage string) string {
	return fmt.Sprintf("COPY --from=%s %s %s", stage, l.src, l.dest)
}
