---
name: charly-doctor
description: |-
  What this host lacks for charly: `charly doctor` names the OS packages the plugins need and the host does not have, and `charly doctor <node>` the host needs and uses of a node. Use when a command fails for a missing program, before a deployment that needs a GPU, a device or a privilege, and to compare a host with what a project needs.
---

# charly doctor

## The two reports

```bash
charly doctor                       # the OS packages the plugins need and this host lacks
charly doctor <node>                # the host needs and uses of a deployment, a box or a candy
charly doctor --format json         # the same, for a program
```

`charly doctor` works inside a project and outside one. It never installs anything.

| Line | Meaning | What to do |
|---|---|---|
| `<repository>: this host lacks <packages>` | a plugin that runs here needs packages that are not installed | install them with the package manager of the host |
| `Summary: <n> needed OS packages, <m> missing` | the count over all plugins, each package once | nothing, when `<m>` is 0 |
| `granted <need> (<node>)` | the driver of the deployment grants it; `<node>` wrote it | nothing |
| `goes without <use> (<node>)` | a use this host cannot grant: the deployment starts without it | nothing, unless you expect it |
| `cannot grant <need> (<node>)` | a need this host cannot grant: the deployment does not start | change the host, or the driver in the local document |
| `needs <type>: <name>`, `uses <type>: <name>` | a box or a candy: what it asks for. No host is involved | — |

The exit status is 0 when the report was made, whatever it says. A check that wants a complete host looks for
` 0 missing` in the summary.

## When it goes wrong

| Symptom | Cause | The one action |
|---|---|---|
| The command ends with the errors of a project | it does not load, so nobody knows its plugins | `charly box validate`, then again |
| `the packages of the system "…" cannot be asked for` | the host has no pacman, dpkg or rpm | ask the host's own package manager for the packages the plugins' `charly.yml` name |

## Cross-references

- `/charly-build:validate`: the plugins of a project, and whether it loads.
- `/charly-core:charly-status`: what a running deployment was granted.
