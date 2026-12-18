# vsm — Vintage Story server manager

Manages mods for a Vintage Story server hosted on Pelican, from a TUI or the CLI (and later a daemon).

```
go install github.com/Dissssy/vsservman/cmd/vsm@latest
```

This needs Go 1.27.5 or newer.

Run `vsm` with no command for the interactive interface. On first run it asks for the settings
and writes the config; afterwards it lists the installed mods with what the mod DB has for your
game version, and lets you add, remove, update and sync them, edit the config, and check whether
every mod supports another game version. Every change is shown as a plan before it is applied.

```
vsm                               # interactive interface
vsm init                          # write a commented example /etc/vsm/vsm.toml (or -c / $VSM_CONFIG)
vsm add carryon                   # by slug
vsm add carryon@1.14.3            # pinned
vsm add carryon --pre             # allow dev/pre/rc releases for this mod
vsm add https://mods.vintagestory.at/download/113014/CarryOn-1.22.0_v1.14.3.zip
vsm add https://example.com/some-mod.zip
vsm remove carryon                # also prunes dependencies nothing else needs
vsm list | outdated | update | sync
vsm check [1.23.0|latest]         # does every mod have a release for that game version?
```

`add`, `remove` and `update` print a plan first and take `--dry-run` / `--yes`.

## How it works

- **Store** (`store_dir`): every downloaded zip, keyed by mod DB file id, kept for rollback.
  The zips are hard-linked into `mods_dir`, not symlinked, because the server's container can't see host paths.
  If the store and the volume are on different filesystems, the files are copied instead.
- **Lock** (`lock_file`): each mod is either *explicit* (you asked for it) or a *dependency*, with `required_by`.
  Dependencies come from `modinfo.json` inside each zip, and anything no longer reachable from an explicit mod is removed.
  Files in `Mods/` that vsm didn't install are never touched.
- **Release choice**: the newest *version* (not the newest upload) whose tags include the game version.
  Stable releases are preferred; a prerelease is only used when you opt in, or when a dependent requires one.
  An optional fallback allows a release tagged for a sibling patch version, with a warning.
  An installed, still-compatible release is never downgraded unless it is pinned.

## Roadmap

- [ ] Pelican client API: power, console websocket, backups, startup variable for the game version
- [ ] Game update flow (TUI): check, back up, stop, set the version or reinstall, swap mods, start, watch the console
- [ ] On an unclean start: restore the snapshot, mark the release *dirty*, notify
- [ ] Notifications: Discord webhook and Home Assistant (instant crash alerts, and a scheduled digest of
      outdated mods / "all mods now support game X")
- [ ] Daemon mode and scheduling
- [x] Bubble Tea TUI: setup, mods, plans, game version check
- [ ] Client-side mods: track them and publish a modpack list, maybe serve them through a companion mod
- [ ] Store garbage collection, `vsm rollback`
