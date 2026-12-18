# AGENTS.md — plugin-doctor

Standalone plugin repo owning the `charly doctor` command
(`subcommand:doctor`, served out of process as the Charly service's `run` row). The plugin is a Go module at `candy/plugin-doctor/` (module path
`github.com/opencharly/plugin-doctor/candy/plugin-doctor`); the root `charly.yml`
declares `discover: candy` (so the repo is a project and its candy is scanned)
plus the `check-doctor-local` host witness bed and the
`check-doctor-packaged-pod` package-installed bed.

Canonical files:

- `candy/plugin-doctor/charly.yml` — the `plugin-doctor:` candy entity
  (`plugin:` block, `plan:` check).
- `candy/plugin-doctor/plugin.go` / `run.go` — `NewServer()` / `CliMain` and
  the `run` row that streams the report as stdout chunks and an exit frame.
- `candy/plugin-doctor/command.go` — the `charly doctor` CLI + the check-list
  group orchestration.
- `candy/plugin-doctor/hostfacts.go` — the `api:gpu` / `api:credential`
  requests.
- `candy/plugin-doctor/data.go` / `data.yml` — the embedded install-hint /
  device / distro tables.
- `candy/plugin-doctor/schema/doctor.cue` — the self-contained `#DoctorPlugin`.
- `charly.yml` — the root project manifest. Its top-level keys are `discover:`
  (the `candy` scan) plus the `check-doctor-app` template, the
  `check-doctor-local` disposable local bed (the host witness), and the
  `check-doctor-packaged` support image + `check-doctor-packaged-pod` bed (the
  package-installed `--packaged` witness).
- `.github/workflows/tag-on-merge.yml` — the CalVer tag at every merge commit.
- `README.md` — user overview only; never agent guidance.

## Load these skills first (R0)

- `/charly-core:charly-doctor` — the host-dependency checker and hardware
  detector for `charly doctor`, OWNED HERE: the candy carries the `skill:` entity
  and the prose in `.agents/skills/charly-doctor/SKILL.md`. Load before changing
  the check list or report.
- `/charly-internals:plugin` — the plugin authoring reference: the `plugin:`
  block, the `command` + `verb` provider classes, the per-plugin CUE-schema
  contract.
- `/charly-internals:git-workflow` — before any git/PR action.

## Build / validate / test

- `go build ./...` in `candy/plugin-doctor/` — compile the plugin module.
- `go test ./...` in `candy/plugin-doctor/` — the plugin's Go tests (the command,
  data, distro, run-row, and schema-serve seams).
- `charly box validate` at the repo root — the structural check (the candy +
  `plugin:` block, CUE schema).
- The merge gate is the **org-wide** `charly/pr-validator` (required check
  `validate / validate`, defined in `opencharly/.github`); this repo has **no**
  per-repo candy gate.
- The host witness is the `check-doctor-local` disposable local bed (declared in
  `charly.yml`): `charly doctor` exits 0 and prints the host-dependency report.
- The package-installed witness is `check-doctor-packaged-pod`: its support image
  installs the PUBLISHED charly Arch package (real `pacman -Qi charly` metadata)
  and builds this worktree's out-of-process plugin, and the bed proves
  `plugin-doctor --packaged` reads the package's real declared depends and finds
  every one installed. A packaged charly binary serves `charly doctor` from the
  welded plugin pinned in charly's `scripts/host-command-plugins.txt`, so the
  `--packaged` flag reaches the packaged binary once that pin names a release
  carrying it.

## Modify this repo

- Edit the `plugin-doctor:` candy entity, the Go source, and
  `schema/doctor.cue` **together** — the schema is the served declaration
  surface.
- The report writes to an `io.Writer`: the `run` row streams it as stdout chunks,
  `CliMain` writes it to stdout. Never print to `os.Stdout` from the report path.
- The GPU/VFIO probes and the credential-store health are the apis `api:gpu` and
  `api:credential`, listed under `use:` in the candy (D-CAP-5) and requested with
  `sdk.Executor.Call`; an api nothing provides is answered `unmet` and its section
  is left out. Their messages belong to the owners' modules (D-API-1): this plugin
  never copies one. The install-hint / distro-family / device-description /
  device-pattern tables are this plugin's own embed (`data.go` / `data.yml`).
  `CliMain` has no host service, so it renders without those two sections.

## Landing

- PR-only. Every change lands through a pull request; the org-required
  `charly/pr-validator` validates the diff and body and arms native auto-merge on
  PASS. Direct pushes to `main` are blocked.
- History is `git log`: one squash commit per PR, whose message is the PR title and
  body, at its CalVer tag.
- The authoritative rulebook is the umbrella `AGENTS.md` in
  `opencharly/opencharly` and `charly/AGENTS.md` in the charly repo. Do not
  restate its rules here.
