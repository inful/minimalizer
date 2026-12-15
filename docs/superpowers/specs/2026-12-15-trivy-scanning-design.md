# Scanning a minimalizer image with Trivy

## Intent

A minimalizer image is `FROM scratch` plus the packaged tree. It holds no
operating system, so it holds no release file and no package database either.
Trivy answers `Detected OS family="none"` and finds nothing: the image cannot
be scanned.

This change makes the image scannable. The tool copies the release file and a
package list into the tree, and the package list holds **only the packages
whose files are actually in the image**. Trivy then reports the packages the
image really carries, and the vulnerabilities of those.

## What Trivy reads

Checked against Trivy `main` (v0.77) and proved with a scratch image built
from `debian:bookworm-slim` and one from `alpine:3.20`:

| Distro | Release file | Package database |
|---|---|---|
| Debian | `etc/debian_version` | `var/lib/dpkg/status` |
| Ubuntu | `etc/lsb-release` | `var/lib/dpkg/status` |
| Alpine | `etc/alpine-release` | `lib/apk/db/installed` |

`etc/os-release` is read by Trivy too, but only for the distributions that its
release analyzer knows by `ID`. Debian is not one of them, so `etc/os-release`
alone leaves a Debian image at `family="none"`. The file is copied anyway: it
names the base the image was built from, and other tools read it.

Both release files of a distro are harmless together: an Ubuntu image that
holds `etc/debian_version` (it says `trixie/sid`) is still detected as
`ubuntu 24.04`.

Proof, from the spike:

```
Detected OS  family="debian" version="12.15"
[debian] Detecting vulnerabilities...  os_version="12" pkg_num=4
Total: 39 (UNKNOWN: 2, LOW: 12, MEDIUM: 23, HIGH: 2, CRITICAL: 0)
```

## Goals

- Trivy finds the OS and the OS packages of a minimalizer image.
- The report names the packages that are in the image, not the whole base
  image. `apt` is not in a minimalizer image, so it must not be reported.
- The tree grows by the list of the packages it holds, not by the size of the
  package database of the stage: 7.7 KB for the 8 packages of an image with
  `bash` and `cp`, against 75 KB for the database of `debian:bookworm-slim`.

## Non-goals

- RHEL, CentOS, Rocky and Alma. Their database is a binary format (bdb or
  sqlite); filtering it is a different piece of work.
- Language packages. A jar, `node_modules` or a Python venv is not in the
  image at all - minimalizer copies binaries and their shared libraries, and
  nothing else. Trivy scans what is there.
- Packages of files that are copied into the image by hand. The tool only
  knows the files it packaged itself.

## The design

### The flag

`--os-metadata` writes the release file and the package list into the tree.

It needs `--package`: the package list is a file the tool writes, and the
plain mode only prints `COPY` statements for files that already exist. With
`--os-metadata` and no `--package` the tool says so and stops.

### What it does

1. Reads `/etc/os-release` of the stage to know the distribution. When the
   file is missing, the release file of the stage names it, and when that is
   missing too, the package database that is there names it - the packages
   are what a scanner needs, so a stage without a release file still gives
   an image that can be scanned.
2. Copies the release file of that distribution into the tree, and
   `/etc/os-release` as well:
   - Debian: `/etc/debian_version`
   - Ubuntu: `/etc/lsb-release`
   - Alpine: `/etc/alpine-release`
3. Builds the package list from the database of the stage and writes it to the
   path Trivy reads: `/var/lib/dpkg/status` or `/lib/apk/db/installed`.
4. Says on stderr what it kept, and warns when it kept nothing.

A stage without a package database is not an error: the release file is still
copied, and the tool warns that a scanner finds no OS packages.

### Which packages are kept

A package is kept when it owns a file that is in the image. The files in the
image are the ones the tool packaged: the libraries it resolved and the
binaries it was given.

The comparison is between the same *file*, not between the same path. dpkg
records the path as it was installed (`/bin/bash`) while the file lives at
`/usr/bin/bash`, because `/bin` is a link to `usr/bin` on a current Debian.
So both sides are resolved: the packaged files are resolved (the tool already
does this for every library), and a path from the database is resolved through
its folder, which is cached because there are few folders and many paths.

### dpkg

`/var/lib/dpkg/status` holds one paragraph per package, separated by empty
lines. A paragraph is kept as it is, so every field Trivy reads stays
(`Package`, `Version`, `Architecture`, `Maintainer`, `Depends`, `Status`).

The files of a package are in `/var/lib/dpkg/info/<name>.list`, or
`<name>:<arch>.list` for a package of an architecture (`libc6:arm64.list`).
Both names are tried.

A package whose `Status` is not `install ok installed` is left out, the same
way Trivy leaves it out.

### apk

`/lib/apk/db/installed` holds one paragraph per package as well, with the
fields on single lines: `P:` is the name, `F:` sets the folder, and every
`R:` names a file in that folder. The paragraphs are kept as they are.

The rule for the files is the one Trivy uses: `F:` sets the folder, `R:` names
a file in it.

### The tree

```
/rootfs
├── etc
│   ├── os-release
│   └── debian_version
└── var
    └── lib
        └── dpkg
            └── status
```

The package list is written with mode 0644. It is only written when it holds
at least one package.

## The files that change

| File | What |
|---|---|
| `main.go` | the `--os-metadata` flag, the check that it needs `--package` |
| `metadata.go` | new: the distribution, the release files, the trimmed list |
| `metadata_test.go` | new: the tests |
| `README.md` | the section on scanning |

## The tests

- A dpkg stage made of files: a `status` with three packages, the `info`
  folder with the `.list` and the `<name>:<arch>.list` of one of them. The
  packages that own a packaged file are kept, the others are not, and the
  paragraph is copied unchanged.
- The same for apk, with the `F:` and `R:` lines.
- The release file of the distribution is copied.
- A stage without a package database warns and does not fail.
- A list that would be empty is not written.
- A path of the database that is a link (`/bin` to `usr/bin`) still finds the
  package that owns the file.

## The caveats

- The list describes the files the tool packaged. A file copied into the image
  by hand is not in it, and the package it came from is not reported.
- The release file is the one of the stage. It names the distribution the
  image was built from, not the contents of the image.
- The version in the release file is the version of the distribution, so
  Trivy reports the vulnerabilities of that version for the packages it
  finds.
