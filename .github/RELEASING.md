# Releasing (maintainers)

Internal: how a maintainer cuts a release. Contributors do not need it;
see [CONTRIBUTING.md](../CONTRIBUTING.md).

Releases are built by `.github/workflows/release.yml` from a version tag.

```mermaid
flowchart LR
    tag["git push origin v0.2.0"] --> test["test (ubuntu):<br/>gofmt, go vet, go test,<br/>go vet for darwin"]
    test --> build["build: scripts/release.sh<br/>linux amd64/arm64,<br/>darwin amd64/arm64"]
    build --> smoke["smoke test: unpack,<br/>sb version, build.sh --install"]
    smoke --> sums["SHA256SUMS"]
    sums --> pub["GitHub release<br/>(notes from the commits;<br/>a tag with '-' is a prerelease)"]
```

To cut one, from an up-to-date `main` whose CI is green:

```sh
git tag -a v0.2.0 -m "v0.2.0"
git push origin v0.2.0
```

- Tags are `vMAJOR.MINOR.PATCH`, optionally `-rc.1` and the like (a
  prerelease). The tag is the version: `sb version` prints it and the
  archive's `herdr-plugin.toml` carries it; the files in the repository are
  not edited.
- Each archive, `scranton-branch-herdr_<version>_<os>_<arch>.tar.gz`, is a
  plugin folder: `bin/sb` (static, CGO off, `-trimpath`), `herdr-plugin.toml`,
  `scripts/build.sh` (which installs the prebuilt binary), `scripts/install.sh`,
  README, LICENSE, NOTICE and `docs/`. The same commit gives the same bytes.
  WSL uses the linux archives.
- `SHA256SUMS` covers the archives and `install.sh`.
- From the web, without a terminal: Actions → Release → *Run workflow* on
  `main`, version `v0.2.0`, tick *publish*. It tests and builds, then
  creates the tag on that commit and publishes the release. It refuses a
  tag that already exists, a branch other than `main`, and a dry-run
  version.
- The same without *publish* is a dry run: it tests
  and builds, and keeps the archives as a workflow artifact for 14 days;
  nothing is published.
- macOS is frozen and never blocks a release: the darwin binaries are
  cross-compiled on Linux, best effort (a darwin build or vet that fails is
  a warning, and that archive is left out), and no macOS runner is used. The
  frozen macOS tests run only by hand in `ci.yml`.
- Pushing the same tag again (after deleting the release's assets or not)
  uploads the assets over the old ones.

Locally, `scripts/release.sh v0.2.0 darwin arm64 dist` builds one archive the
same way, and `SB_RELEASE_URL=file://$PWD/dist sh scripts/install.sh --version
v0.2.0` installs from it (after `cd dist && sha256sum *.tar.gz > SHA256SUMS`).
A source build stamps the version from `git describe` (`0.2.0-3-gabc1234`), or
`0.1.0-dev` without tags.
