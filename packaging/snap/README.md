# The 8 collector as a snap (DRAFT, UNTESTED)

`snapcraft.yaml` packages the collector for snapd hosts (Ubuntu and friends) as a
classic-confined snap with a `collector` service on `:7070` and the CLI as
`eight-collector`. It was authored on a host without snapcraft; **nothing here is
verified until it is built and installed on an Ubuntu host.** The native
`.deb/.apk/.rpm` path (`packaging/nfpm/`) has a live install on record; this one does not yet.

## Build (Ubuntu 24.04, snapcraft with LXD or multipass)

```sh
sudo snap install snapcraft --classic
sudo snap install lxd && sudo lxd init --auto      # or: sudo snap install multipass
cd 8 && snapcraft                                  # -> eight-collector_<git-version>_<arch>.snap
```

## Install and check

```sh
sudo snap install --dangerous --classic ./eight-collector_*.snap
snap services eight-collector            # collector: enabled, active
curl -s localhost:7070/health            # {"alive":true,"build":"<sha>",...}
eight-collector --badflag; echo $?       # usage banner, exit 2
```

## The live-update check (ledger #10638 Q2)

With minds running against the host, rebuild the snap from a newer commit and
`sudo snap refresh --dangerous --classic ./eight-collector_*.snap`. The daemon
restarts onto the new build; the ledger lives under `$SNAP_COMMON` (not the
versioned `$SNAP_DATA`), so every record written before the refresh is still
there after it. Verify: `/health` reports the new `build`, and `/social` still
returns the pre-refresh acts.

## Why classic

The collector is a witness: it lists tmux panes and attaches to the host's browser
brokers. Strict confinement cannot see those, so a strict snap would run
witness-only on every host. Classic confinement is the honest shape; it needs
store approval to publish, and `--dangerous --classic` to install locally.

## Open items

- Build it. Then move STATUS from DRAFT to verified here and in `snapcraft.yaml`.
- The go snap track (`go/1.27/stable`) must exist; otherwise switch to
  `build-packages: [golang-go]` and check the toolchain satisfies `go.mod`.
- The other three arms are not in this snap.
