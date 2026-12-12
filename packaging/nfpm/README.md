# Native packages for the 8 collector

One `nfpm.yaml` → `.deb` (Debian/Ubuntu, `apt`), `.apk` (Alpine), `.rpm`
(Fedora/RHEL), for `linux/amd64` and `linux/arm64`. The payload is the same
static, build-sha-stamped collector that `scripts/release-assets.sh` ships, plus a
systemd unit that runs it as a service on `:7070`.

## Build

```sh
brew install nfpm            # or: go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
packaging/nfpm/build-packages.sh 0.0.5                # at a tag
packaging/nfpm/build-packages.sh 0.0.5 pre0aa59fb     # pre-tag check build
```

Packages and `SHA256SUMS` land in `dist/packages/<version>/`. The script refuses a
dirty tree (the stamp must name real source); `ALLOW_DIRTY=1` stamps `<sha>-dirty`.

## Install

| OS | Command | Service |
|---|---|---|
| Debian / Ubuntu | `sudo apt install ./eight-collector_<v>_amd64.deb` | `postinst` enables + starts `eight-collector.service` |
| Alpine | `sudo apk add --allow-untrusted ./eight-collector_<v>_aarch64.apk` | no systemd; run `eight-collector -listen :7070` (OpenRC unit: follow-up) |
| Fedora / RHEL | `sudo rpm -i eight-collector-<v>-1.x86_64.rpm` | same unit as the .deb |

The service runs with `HOME=/var/lib/eight-collector` (a `StateDirectory`), so the
collector's `~/.8` ledger lives there. To run it as your own user instead:
`systemctl edit eight-collector` → `[Service] User=<you>` and `Environment=HOME=…`.

## What is verified

- **Alpine aarch64** (a colima VM): `apk add` → `eight-collector --badflag` exits 2 →
  `eight-collector -listen 127.0.0.1:7071` → `/health` returns
  `{"alive":true,"build":"0aa59fb",…}` → `apk del` leaves nothing behind. The build
  stamp survives packaging: a packaged collector is never `unstamped`.
- **.deb structure**: `control` (Package/Version/Architecture/Installed-Size/Maintainer),
  `postinst` + `prerm`, payload `/usr/bin/eight-collector` + the unit, inspected with
  `ar` + `tar`. An `apt install` on a Debian/Ubuntu host is the remaining check.
- `.rpm` builds; not installed anywhere yet.

## Not here

- `snapcraft.yaml` (snapd) is a separate packaging path; see `packaging/snap/` when it lands.
- The other three arms (http-mcp, pilot, adapters) are not packaged yet; the same
  `nfpm.yaml` pattern applies once `release-assets.sh` builds their binaries.
- Publishing these as GitHub Release assets belongs to the cut (`scripts/cut-release.sh`).
