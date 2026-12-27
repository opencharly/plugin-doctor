---
name: charly-doctor
description: |-
  What this host lacks for charly: `charly doctor` names the OS packages the plugins need and the host does not have. Use when a command fails for a missing program, and to compare a host with what the plugins of a project need.
---

# charly doctor

## The report

```bash
charly doctor                       # the OS packages the plugins need and this host lacks
charly doctor --format json         # the same, for a program
```

`charly doctor` works inside a project and outside one. It never installs anything.

| Line | Meaning | What to do |
|---|---|---|
| `<repository>: this host lacks <packages>` | a plugin that runs here needs packages that are not installed | install them with the package manager of the host |
| `Summary: <n> needed OS packages, <m> missing` | the count over all plugins, each package once | nothing, when `<m>` is 0 |

The packages have the names of this host's distribution. The exit status is 0 when the report was made, whatever it
says, so a check that wants a complete host reads the summary: `charly doctor | grep -qF ' 0 missing'`.

A program reads `{"plugin": {"<repository>": {"package": […], "missing": […]}}}`: for each plugin all packages it needs,
and those of them that are not installed.

## When it goes wrong

| Symptom | Cause | The one action |
|---|---|---|
| The command ends with the errors of a project | it does not load, so nobody knows its plugins | `charly box validate`, then again |
| `the packages of the system "…" cannot be asked for` | the host has no pacman, dpkg or rpm | ask the host's own package manager for the packages the plugins' `charly.yml` name |

## Cross-references

- `/charly-build:validate`: the plugins of a project, and whether it loads.
