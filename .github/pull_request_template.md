## What

<!-- One or two sentences. What changes, and why now. -->

## Checks

- [ ] `make ci` passes
- [ ] `make verify` passes: CI runs the scripts lint and the bare and
      `notoktop` suites on every pull request, and `make ci` runs neither
- [ ] `make vuln` passes if the change touches a path that triggers
      `vulnscan.yml`: a module file, Go or assembly source, an embedded
      prompt, rule, or web asset, the Makefile, `.go-version`, or a workflow
- [ ] `make cover` passes if the change removes tested code
- [ ] `make artifacts VERSION=ci` and `make smoke VERSION=ci` pass if the
      change touches the release path (a cross-compiled platform, the build
      flags, or what `dist/` inventories). CI runs both on Linux and macOS
- [ ] `make repro` passes if the change touches the release path
- [ ] `CHANGELOG.md` has an entry under `## Unreleased`, if the change is
      user-visible; internal refactors need none

## Notes

<!-- Anything a reviewer cannot read off the diff: a failure you could not
     reproduce, a tradeoff, or a deferred follow-up. -->
