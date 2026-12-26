# plugin-doctor

The command `charly doctor`: what this host lacks for charly.

## What it provides

- `subcommand:doctor`: the OS packages the plugins need and this host does not have, or the host needs and uses of one
  node.

## Use it

The command is built into charly.

```console
$ charly doctor
opencharly/plugin-vm: this host lacks qemu-img
Summary: 14 needed OS packages, 1 missing

$ charly doctor web
granted device: kvm (web)
goes without gpu: any (layer-cuda)
Summary: 1 granted, 1 uses it goes without, 0 needs this host cannot grant
```

`--format json` gives the same to a program. Neither report installs or changes anything.

Full reference: https://opencharly.ai/reference/plugin/github-com-opencharly-plugin-doctor/plugin-doctor/

## OpenCharly

**The hive coding tool for you and your agents.**

- Documentation: https://opencharly.ai
- Development happens in the [opencharly/opencharly](https://github.com/opencharly/opencharly) umbrella: its README is the development setup, its `AGENTS.md` is the rulebook.
- Issues: file them in this repository, through the org issue form.
