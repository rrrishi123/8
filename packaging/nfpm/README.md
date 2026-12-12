# Native packages for the 8 collector

One `nfpm.yaml` → `.deb` (Debian/Ubuntu, `apt`), `.apk` (Alpine), `.rpm`
(Fedora/RHEL), for `linux/amd64` and `linux/arm64`. The payload is the same
static, build-sha-stamped collector that `scripts/release-assets.sh` ships, plus a
systemd **user** unit that runs it as a service on `127.0.0.1:7070`.

## Build

```sh
brew install nfpm            # or: go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
packaging/nfpm/build-packages.sh 0.0.5                # at a tag
packaging/nfpm/build-packages.sh 0.0.5 pre0aa59fb     # pre-tag check build
```

Packages and `SHA256SUMS` land in `dist/packages/<version>/`. The script refuses a
dirty tree (the stamp must name real source); `ALLOW_DIRTY=1` stamps `<sha>-dirty`.

## Install

| OS | Install | Run as a service |
|---|---|---|
| Debian / Ubuntu | `sudo apt install ./eight-collector_<v>_amd64.deb` | `systemctl --user enable --now eight-collector` |
| Fedora / RHEL | `sudo rpm -i eight-collector-<v>-1.x86_64.rpm` | same |
| Alpine | `sudo apk add --allow-untrusted ./eight-collector_<v>_aarch64.apk` | no systemd: `eight-collector -listen 127.0.0.1:7070` (OpenRC unit: follow-up) |

### Why a user unit, loopback, `Restart=always`

- **User unit.** The collector witnesses *your* tmux panes and browser brokers,
  which live in your session (`/tmp/tmux-<uid>/`). A root system service cannot see
  them and would witness nothing; a user unit runs as you, inherits your real
  `$HOME`, and keeps the ledger in `~/.8` like every other install. A root `postinst`
  cannot enable a unit in your session, so it prints the opt-in instead.
- **Loopback.** A witness on `*:7070` is an unauthenticated endpoint on your LAN.
  The unit binds `127.0.0.1`; to serve other hosts, `systemctl --user edit
  eight-collector` and set `ExecStart=/usr/bin/eight-collector -listen :7070 -token <secret>`.
- **`Restart=always`.** Like `eight-collector watch`: revive on any exit, not only on failure.

## What is verified

- **Alpine aarch64** (a colima VM): `apk add` → `eight-collector --badflag` exits 2 →
  `eight-collector -listen 127.0.0.1:7071` → `/health` returns
  `{"alive":true,"build":"0aa59fb",…}` → `apk del` leaves nothing behind. The build
  stamp survives packaging: a packaged collector is never `unstamped`.
- **.deb structure**: `control`, `postinst` + `prerm`, payload `/usr/bin/eight-collector`
  + the unit, inspected with `ar` + `tar`.
- **Not yet**: an `apt install` + `systemctl --user enable --now` on a Debian/Ubuntu
  host (the unit has not been exercised by systemd anywhere), and `.rpm` on Fedora.

## Not here

- `snapcraft.yaml` (snapd) is a separate packaging path: `packaging/snap/`.
- The other three arms (http-mcp, pilot, adapters) are not packaged yet; the same
  `nfpm.yaml` pattern applies once `release-assets.sh` builds their binaries.
- Publishing these as GitHub Release assets belongs to the cut (`scripts/cut-release.sh`).
