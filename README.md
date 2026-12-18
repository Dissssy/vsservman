# vsm — Vintage Story server manager

Manages mods for a Vintage Story server hosted on Pelican, from a TUI or the CLI (and later a daemon).

```
go install github.com/Dissssy/vsservman/cmd/vsm@latest
```

This needs Go 1.27.5 or newer.

Run `vsm` with no command for the interactive interface. On first run it asks for the settings
(including the Pelican panel URL, a client API key and the server's identifier) and writes the
config, readable by root only since it holds the key. After that it has two tabs, with mods shown
as cards with their logos drawn in the terminal, and a side panel for the selected mod on wide
terminals:

- **Installed**: each mod with what the mod DB has for the server's game version. Remove, update
  and sync mods, edit the config, and check whether every mod supports another game version.
- **Browse**: the mod DB's mods that have a release for the server's game version (`v` shows every
  version), searched as you type and sortable. Queue mods with space and install the queue with `i`.

Enter opens a mod's page: its releases, description and screenshots. The mouse works too: click a
card to select it, click again to open it, and scroll with the wheel. Every change is shown as a
plan before it is applied.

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

vsm server status                 # state, uptime, RELEASE_VERSION, branch, image
vsm server start | restart        # power on and follow the console until the server is up
vsm server stop | kill
vsm server console                # follow the console; typed lines are sent as commands
vsm server backups                # list
vsm server backup [name]          # back up and wait for it
vsm server restore <backup-uuid>  # wipe and restore (server must be stopped)
vsm server vars                   # startup variables
vsm server set RELEASE_VERSION 1.22.7
vsm server image ["Dotnet 8"]     # list the egg's images, or switch
vsm server reinstall              # rerun the egg's install script (data/ is kept)
```

`add`, `remove` and `update` print a plan first and take `--dry-run` / `--yes`.

## How it works

- **Game version**: read from the server's `RELEASE_VERSION` startup variable on Pelican (official
  Vintage Story egg). It must be an exact version, not `latest`, so vsm knows what is installed.
- **Pelican**: vsm uses the panel's client API with `pelican_key`. The key may reach other servers
  (an admin's key does); vsm only ever addresses `pelican_server`.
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

- [x] Pelican client API: power, console websocket, backups, startup variables, image, reinstall
- [ ] Game update flow (TUI): check, back up, stop, set the version or reinstall, swap mods, start, watch the console
- [ ] On an unclean start: restore the snapshot, mark the release *dirty*, notify
- [ ] Notifications: Discord webhook and Home Assistant (instant crash alerts, and a scheduled digest of
      outdated mods / "all mods now support game X")
- [ ] Daemon mode and scheduling
- [x] Bubble Tea TUI: setup, mods, plans, game version check
- [x] TUI mod cards with logos, a mod DB browser with an install queue, and mod pages
- [ ] Client-side mods: track them and publish a modpack list, maybe serve them through a companion mod
- [ ] Store garbage collection, `vsm rollback`
