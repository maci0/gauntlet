# Security policy

## Reporting a vulnerability

Report a suspected vulnerability privately through GitHub's private
vulnerability reporting for this repository: open the repository's
**Security** tab and choose **Report a vulnerability**. That path keeps
the report private until a fix is ready. Do not open a public issue for
a suspected vulnerability.

There is no other disclosure contact in this file, and no response-time
promise is made here. If private reporting is unavailable to you, say so
in a public issue without describing the vulnerability, and a private
channel can be arranged from there.

## Supported versions

Only the latest release is supported. `gauntlet update` and the README
install both resolve `releases/latest`, there is no backport branch,
and a security fix ships as a new patch tag, so a consumer must be on
the latest release to receive it. Older tags stay downloadable and
immutable: a reported issue is reproduced against them, and a run's
journal is read with the version that wrote it. This matches the
[supported-versions policy](CONTRIBUTING.md#supported-versions) in
CONTRIBUTING.md.

## Scope

Gauntlet is a local CLI that dispatches review prompts to installed AI
coding agents. The trust boundaries, assets, and known gaps are drawn
in [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md); read it before
reporting a boundary issue, so the report can name the boundary it
crosses. A finding about a single vulnerability belongs in a private
report; this file does not duplicate the threat model.
