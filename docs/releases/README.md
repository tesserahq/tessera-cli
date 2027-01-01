# Publishing Tessera CLI

The Homebrew formula belongs in the existing public `tesserahq/homebrew-tap` repository as `Formula/tessera.rb`. Do not create a separate Tessera tap or change the Floppy formula.

The initial `v0.1.0-beta.1` is an installable preview of issue #3, bringing forward only the distribution portion of #14. It does not complete #14 or establish live Auth0/staging acceptance. `v0.1.0-beta.2` ships the Custos, Orcha, Sendly, and Modela command slices, verified against fixtures; live staging acceptance is still pending. `v0.1.0-beta.3` adds `tessera skills` and Looply connectivity. `v0.1.0-beta.4` shares one login across services with the same Auth0 audience. `v0.1.0-beta.5` adds Indexa management. Do not mark the initial full release complete until its dependent service slices and acceptance checks are finished.

## Release procedure

1. Run `go vet ./...` and `go test -race ./...` with the Go version in `go.mod`. CI does this on Linux for pull requests and on both macOS and Linux for `main`, so wait for the `main` run to pass before tagging. It also builds a native archive, verifies its checksum, and tests the extracted executable against local fixtures. No keyring or live service credentials are used.
2. Add release notes at `docs/releases/v<VERSION>.md`, documenting the actual supported features and prerequisites. Commit all intended source changes and push them. Check that CI passes for that commit.
3. Create and push a SemVer tag for that exact commit, for example:

   ```sh
   git tag v0.1.0-beta.1
   git push origin v0.1.0-beta.1
   ```

4. The Release workflow verifies the tag, runs tests, and uses `scripts/release.py` to cross-compile four CGO-free archives: macOS (`darwin`) and Linux, each arm64/amd64. Every archive contains the versioned binary, README, and agent skill. Archive metadata is normalized; each platform has its own SHA-256. The workflow tests the packaged Linux amd64 executable, then publishes the archives, `SHA256SUMS`, and generated `tessera.rb`. Prerelease tags are explicitly marked prerelease and are not GitHub's latest stable release. Homebrew installs the version selected by its formula even when GitHub marks it prerelease.
5. Update the tap only after the release assets exist. Download the generated `tessera.rb` into a temporary directory, inspect it, and copy it to `Formula/tessera.rb` in the tap checkout. Verify its four URLs/checksums against the uploaded `SHA256SUMS`; do not reuse another architecture's hash. Commit and push that formula update. The release workflow cannot write to the separate tap using its repository-scoped GitHub token; this step deliberately needs no extra stored publishing token.
6. Run `brew install tesserahq/tap/tessera` (or `brew update && brew upgrade tessera` for an existing installation), then `brew test tessera`. Confirm `tessera version --agent`, offline machine help, and a fixture-backed read using the installed binary. Run the fixture suite with `TESSERA_TEST_BINARY="$(brew --prefix tessera)/bin/tessera" go test -count=1 ./internal/cli`.

To retry a failed release workflow for an existing tag before a release has been published, use its manual `tag` input. It will not overwrite an existing published release. Fix source problems under a new version/tag rather than moving an existing release tag or replacing its archives.

## Local packaging

```sh
python3 scripts/release.py --version 0.1.0-beta.1 --output /tmp/tessera-release
```

The output directory must be empty. Go and Python 3 are maintainer dependencies only; customers install the prebuilt binary. For a native smoke build, append `--target darwin/arm64` or another supported target. A formula is generated only when all four archives are built. Local packages are a verification aid; use the formula/checksums from the published release when updating the tap.
