# plugin-doctor

The `charly doctor` host-dependency-status surface for OpenCharly — the
command plugin (`subcommand:doctor`), served out of process.

The plugin owns the command end to end: the flag grammar (`--json`), the entire
check list + group orchestration (container engine / build infra / service
management / VMs / VFIO / encrypted storage / secret storage / tunnels / merge &
registry / shell & TTY / podman machine), the pass/warn/fail verdicts, the human
+ JSON report formatting, the exit code, AND the pure host ops it runs itself
(binary probes, file reads).

## What it provides

| Capability | Surface |
|---|---|
| `subcommand:doctor` | the `charly doctor` CLI |

It uses two apis, listed under `use:` in the candy: `api:gpu` (the GPU and VFIO
probes) and `api:credential` (the credential-store health). The report renders
without a section whose api nothing provides.

## How to use it

Charly serves the command from its pinned doctor plugin — no candy composition is needed:

```bash
charly doctor
charly doctor --json
charly doctor --packaged
```

`charly doctor` exits 0 and prints the host-dependency report (or exits non-zero
when a required dependency is missing); `--json` emits the same report as JSON, and `--packaged` checks only the installed charly package's declared dependencies.

## Layout

- `candy/plugin-doctor/` — the plugin module: `plugin.go` (`NewServer()` /
  `CliMain`), `run.go` (the `run` row), `command.go` (the CLI + check
  orchestration), `hostfacts.go` (the `api:gpu` / `api:credential` requests), `data.go` / `data.yml` (the embedded tables), `schema/doctor.cue`
  (the self-contained `#DoctorPlugin`), the Go tests, `cmd/serve/main.go`.
- `charly.yml` — the root project manifest (`discover: candy`) plus the
  `check-doctor-local` disposable local bed.
- `.github/workflows/tag-on-merge.yml` — the CalVer tag at every merge commit.

## Related

- Owning skill: `/charly-core:charly-doctor` — the host-dependency checker and
  hardware detector for `charly doctor`, projected from this candy's own `skill:`
  entity; the body is `.agents/skills/charly-doctor/SKILL.md`.
- `/charly-internals:plugin` — the plugin/provider model, including the `subcommand`
  role and the `run` row.
- [`opencharly/charly`](https://github.com/opencharly/charly) — the charly CLI.
