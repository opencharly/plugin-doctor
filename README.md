# plugin-doctor

The command `charly doctor`: what this host lacks for charly.

## What it provides

- `subcommand:doctor`: the OS packages the plugins need and this host does not have.

## Use it

```console
$ charly doctor
opencharly/plugin-vm: this host lacks qemu-img
Summary: 14 needed OS packages, 1 missing
```

`--format json` gives the same to a program. It installs and changes nothing.

Full reference: https://opencharly.ai/reference/plugin/github-com-opencharly-plugin-doctor/plugin-doctor/

## OpenCharly

- Documentation: https://opencharly.ai
- Development happens in the [opencharly/opencharly](https://github.com/opencharly/opencharly) umbrella: its README is the development setup, its `AGENTS.md` is the rulebook.
- Issues: file them in this repository, through the org issue form.
