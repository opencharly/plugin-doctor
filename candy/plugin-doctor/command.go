package doctor

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
)

// command.go — the `charly doctor` command. The plugin OWNS the ENTIRE host-dependency report end to
// end: the check list, the group orchestration, the pass/warn/fail verdicts, the human + JSON
// formatting, the exit code, the host operations it runs itself (binary probes via exec.LookPath /
// exec.Command, file reads via os.Stat / os.ReadFile), and the distro/install-hint/device data tables
// (this plugin's own embed, data.go/data.yml). The GPU/VFIO probes and the credential-store health
// are the apis api:gpu and api:credential (hostfacts.go), which the candy lists under `use:`.
//
// The report writes to an io.Writer: the run row streams it as stdout chunks (run.go) and CliMain
// writes it to os.Stdout. A request for an api nothing provides is answered `unmet`, and the report
// renders without that section; CliMain has no host service, so it renders without the two sections.

// execLookPath wraps os/exec.LookPath; a package var so tests swap it (mirrors core's exec_LookPath).
var execLookPath = osexec.LookPath

// fuseConfPath is the fuse.conf location; a package var so tests point it elsewhere.
var fuseConfPath = "/etc/fuse.conf"

// DoctorCheckStatus represents the result of a single dependency check.
type DoctorCheckStatus int

const (
	CheckOK      DoctorCheckStatus = iota // installed and working
	CheckMissing                          // not found
	CheckWarning                          // found but with caveats
	CheckInfo                             // informational (hardware, not a dep)
	CheckAbsent                           // hardware not present (neutral)
)

// DoctorCheckResult holds the outcome of a single check.
type DoctorCheckResult struct {
	Name        string            `json:"name"`
	Status      DoctorCheckStatus `json:"status"`
	Version     string            `json:"version,omitempty"`
	Detail      string            `json:"detail,omitempty"`
	InstallHint string            `json:"install_hint,omitempty"`
}

// CheckGroup organizes checks by feature area.
type CheckGroup struct {
	Name     string              `json:"name"`
	Required bool                `json:"required"`
	OrLogic  bool                `json:"or_logic,omitempty"` // at least one check must pass
	Checks   []DoctorCheckResult `json:"checks"`
}

// HardwareInfo holds device detection results for JSON output.
type HardwareInfo struct {
	GPU            bool         `json:"gpu"`
	AMDGPU         bool         `json:"amd_gpu"`
	AMDGFXVersion  string       `json:"amd_gfx_version,omitempty"`
	GPUFlags       []string     `json:"gpu_flags"`
	Devices        []DeviceInfo `json:"devices"`
	ContainerFlags []string     `json:"container_flags"`
}

// DeviceInfo describes a single detected/absent device.
type DeviceInfo struct {
	Pattern     string `json:"pattern"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description"`
	Present     bool   `json:"present"`
}

// Distro is the HOST distribution plus the install-hint tables the plugin renders hints from. The three scalar fields mirror core's Distro (no json tags → JSON keys
// ID/Name/Manager); the two maps are unexported so they never leak into --json output.
type Distro struct {
	ID      string
	Name    string
	Manager string
	hints   map[string]map[string]string
	family  map[string]string
}

// distroFamily maps a distro ID to its base family for install-hint lookup. An unlisted distro maps to
// itself.
func (d Distro) distroFamily(id string) string {
	if fam, ok := d.family[id]; ok {
		return fam
	}
	return id
}

// installHint returns a distro-appropriate install command for the given binary (empty manager → the
// bare binary name).
func (d Distro) installHint(binary string) string {
	if d.Manager == "" {
		return binary
	}
	if pkgMap, ok := d.hints[binary]; ok {
		// Try exact distro ID first
		if pkg, ok := pkgMap[d.ID]; ok {
			// AUR packages include their own install command
			if strings.Contains(pkg, "AUR:") {
				return strings.TrimSpace(pkg[strings.Index(pkg, "AUR:")+4:])
			}
			return fmt.Sprintf("%s %s", d.Manager, pkg)
		}
		// Try distro family
		family := d.distroFamily(d.ID)
		if pkg, ok := pkgMap[family]; ok {
			if strings.Contains(pkg, "AUR:") {
				return strings.TrimSpace(pkg[strings.Index(pkg, "AUR:")+4:])
			}
			return fmt.Sprintf("%s %s", d.Manager, pkg)
		}
	}
	return fmt.Sprintf("%s %s", d.Manager, binary)
}

// DoctorOutput is the JSON output structure. Hardware is nil in --packaged mode: that mode
// reports only the installed package's declared dependencies, not the host's capabilities.
type DoctorOutput struct {
	System   Distro        `json:"system"`
	Groups   []CheckGroup  `json:"groups"`
	Hardware *HardwareInfo `json:"hardware,omitempty"`
	Summary  struct {
		Installed int `json:"installed"`
		Missing   int `json:"missing"`
		Warnings  int `json:"warnings"`
		Devices   int `json:"devices"`
	} `json:"summary"`
	// Hive is the machine profile a hive member can prove work with, matched against an
	// issue's requires: labels. It is nil in --packaged mode (that mode reports only the
	// installed package's declared dependencies).
	Hive *HiveFacts `json:"hive,omitempty"`
}

// HiveFacts is the host-capability profile reported to the coordination tools. Every value is
// a word from the shipped spec vocabulary; a fact the doctor cannot detect is OMITTED, never
// guessed. The umbrella maps these facts to the org's requires: labels (the mapping lives
// there, so this plugin carries no issue-label vocabulary).
type HiveFacts struct {
	Arch             string   `json:"arch,omitempty"`              // amd64 | arm64
	Distro           string   `json:"distro,omitempty"`            // a spec.DistroIDs value
	GPU              []string `json:"gpu,omitempty"`               // nvidia | amd
	Devices          []string `json:"devices,omitempty"`           // the present spec _device words
	Engines          []string `json:"engines,omitempty"`           // podman | docker | containerd whose backend answers
	InstalledEngines []string `json:"installed_engines,omitempty"` // client binaries on PATH, for diagnostics only
	VMBackends       []string `json:"vm_backends,omitempty"`       // libvirt | qemu | krun
	VM               bool     `json:"vm"`                          // any VM backend present
	Local            bool     `json:"local"`                       // not inside a container
}

// hiveDeviceWords projects the probed device patterns onto the spec's closed _device words
// (spec/schema/capability.cue). The pattern is the host path the doctor probes; the word is
// the capability vocabulary the label axis uses.
var hiveDeviceWords = map[string]string{
	"/dev/dri/renderD*": "render",
	"/dev/kfd":          "kfd",
	"/dev/kvm":          "kvm",
	"/dev/vhost-net":    "vhost_net",
	"/dev/vhost-vsock":  "vsock",
	"/dev/fuse":         "fuse",
	"/dev/net/tun":      "tun",
	"/dev/hwrng":        "hwrng",
}

// hostArch is the host's machine architecture in the spec _platform words.
func hostArch() string {
	out, err := osexec.Command("uname", "-m").Output()
	if err != nil {
		return ""
	}
	switch strings.TrimSpace(string(out)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}

// inContainerHost reports whether this process runs inside a container boundary (the standard
// container-env markers). A session inside one cannot promise a host-level `local` proof.
func inContainerHost() bool {
	for _, p := range []string{"/run/.containerenv", "/.dockerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// engineInfo runs the client binary's `info` to ask whether the engine's backend answers; a
// package var so tests inject an unreachable daemon.
var engineInfo = func(bin string) error { return osexec.Command(bin, "info").Run() }

// engineUsableProbe reports whether an engine word's backend answers. The containerd engine word
// drives the nerdctl CLI, so its client binary is nerdctl.
func engineUsableProbe(engine string) bool {
	bin := engine
	if engine == "containerd" {
		bin = "nerdctl"
	}
	if _, err := execLookPath(bin); err != nil {
		return false
	}
	return engineInfo(bin) == nil
}

// hiveFacts derives the profile from the facts the doctor already gathered plus the engine probes.
// lookPath, arch, inContainer and engineUsable are parameters so the mapping is unit-tested
// without the host.
func hiveFacts(distro Distro, hw *HardwareInfo, arch string, lookPath func(string) (string, error), inContainer bool, engineUsable func(string) bool) *HiveFacts {
	if hw == nil {
		return nil
	}
	h := &HiveFacts{Arch: arch, Local: !inContainer}
	// Only a distro in the CLOSED vocabulary is reported; an unsupported derivative emits no
	// distro atom (an issue needing one then correctly does not match).
	if slices.Contains(spec.DistroIDs, distro.ID) {
		h.Distro = distro.ID
	}
	if hw.GPU {
		h.GPU = append(h.GPU, "nvidia")
	}
	if hw.AMDGPU {
		h.GPU = append(h.GPU, "amd")
	}
	seenDevice := map[string]bool{}
	for _, d := range hw.Devices {
		if !d.Present {
			continue
		}
		if word, ok := hiveDeviceWords[d.Pattern]; ok && !seenDevice[word] {
			h.Devices = append(h.Devices, word)
			seenDevice[word] = true
		}
	}
	for _, engine := range []string{"podman", "docker", "containerd"} {
		if _, err := lookPath(engine); err == nil {
			h.InstalledEngines = append(h.InstalledEngines, engine)
			if engineUsable(engine) {
				h.Engines = append(h.Engines, engine)
			}
		}
	}
	if _, err := lookPath("virsh"); err == nil {
		h.VMBackends = append(h.VMBackends, "libvirt")
	}
	if _, err := lookPath("qemu-img"); err == nil {
		h.VMBackends = append(h.VMBackends, "qemu")
	}
	if _, err := lookPath("krun"); err == nil {
		h.VMBackends = append(h.VMBackends, "krun")
	}
	h.VM = len(h.VMBackends) > 0
	return h
}

// runDoctorCLI parses the doctor flags, gathers the raw host facts ONCE (hostfacts.go), then
// runs the ENTIRE report (checks, verdicts, formatting, exit code) against those facts. exec is
// nil on the out-of-process CliMain path — every host-fact leg degrades gracefully rather than
// erroring outright (the GPU/credential peer calls no-op to zero values, distro/device
// detection is plain host I/O either way), so the report still renders, just without the two
// peer-plugin-backed sections.
func runDoctorCLI(ctx context.Context, exec *sdk.Executor, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output as JSON")
	packaged := fs.Bool("packaged", false, "Check only the installed charly package's declared dependencies")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runDoctor(ctx, exec, DoctorConfig{JSON: *jsonOut, Packaged: *packaged}, out)
}

// DoctorConfig is the Go twin of #DoctorConfig: the argument definition of subcommand:doctor,
// held in DESIGN's #RunInput.config.
type DoctorConfig struct {
	JSON     bool `json:"json"`
	Packaged bool `json:"packaged"`
}

// runDoctor is the ONE report path shared by the CLI and the run row: it gathers the raw host
// facts ONCE (hostfacts.go), then renders the report to out.
func runDoctor(ctx context.Context, exec *sdk.Executor, cfg DoctorConfig, out io.Writer) error {
	hr := gatherHostReport(ctx, exec, "")
	var (
		groups   []CheckGroup
		hardware *HardwareInfo
	)
	if cfg.Packaged {
		// --packaged reports the installed package's declared dependencies ONLY: the host's
		// hardware/capability section is not rendered (nor its devices counted), matching the
		// flag's contract.
		groups = packagedDependencyChecks(ctx, hr.Distro)
	} else {
		groups = runDoctorChecks(hr.Distro, hr)
		hw := runHardwareChecks(hr)
		hardware = &hw
	}

	if cfg.JSON {
		if err := printJSON(out, hr.Distro, groups, hardware); err != nil {
			return err
		}
	} else if err := printHuman(out, hr.Distro, groups, hardware); err != nil {
		return err
	}
	if cfg.Packaged {
		if err := packagedFailure(groups); err != nil {
			return err
		}
	}
	return nil
}

// packagedFailure returns an error when any packaged-dependency check is not OK — a missing
// dependency, or package metadata that could not be read (the mode's primary target condition).
func packagedFailure(groups []CheckGroup) error {
	for _, g := range groups {
		for _, ch := range g.Checks {
			if ch.Status != CheckOK {
				return fmt.Errorf("the charly package's declared dependencies are not verified: %s", ch.Name)
			}
		}
	}
	return nil
}

// execCommand runs one host command and returns its combined output; the tests override it so the
// package-manager parsing is exercised without a real package manager.
var execCommand = func(ctx context.Context, name string, args ...string) (string, error) {
	out, err := osexec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// packagedDependencyChecks reads the INSTALLED charly package's declared depends from the host's
// package manager and asserts each is installed. It is the artifact check a packaging install-test
// runs: the package's own depends, not the container's host capabilities.
func packagedDependencyChecks(ctx context.Context, distro Distro) []CheckGroup {
	family := distro.distroFamily(distro.ID)
	deps, err := installedPackageDepends(ctx, family)
	checks := make([]DoctorCheckResult, 0, len(deps)+1)
	for _, dep := range deps {
		ch := DoctorCheckResult{Name: dep}
		if packageInstalled(ctx, family, dep) {
			ch.Status = CheckOK
			ch.Detail = "installed"
		} else {
			ch.Status = CheckMissing
			ch.InstallHint = distro.installHint(dep)
		}
		checks = append(checks, ch)
	}
	if err != nil {
		checks = append(checks, DoctorCheckResult{
			Name:   "charly package metadata",
			Status: CheckWarning,
			Detail: err.Error(),
		})
	}
	return []CheckGroup{{
		Name:     "Packaged Dependencies (the installed charly package's declared depends)",
		Required: true,
		Checks:   checks,
	}}
}

// installedPackageDepends queries the host package manager for the charly package's declared depends.
func installedPackageDepends(ctx context.Context, family string) ([]string, error) {
	name, args, err := packageQuery(family, true)
	if err != nil {
		return nil, err
	}
	out, err := execCommand(ctx, name, args...)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return parseDepends(family, out), nil
}

// packageInstalled reports whether pkg is installed, through the family's package manager.
func packageInstalled(ctx context.Context, family, pkg string) bool {
	name, args, err := packageQuery(family, false)
	if err != nil {
		return false
	}
	_, err = execCommand(ctx, name, append(args, pkg)...)
	return err == nil
}

// packageQuery returns the manager command for the family: the charly package's metadata query, or
// the per-package installed probe (the caller appends the package).
func packageQuery(family string, metadata bool) (string, []string, error) {
	switch family {
	case "arch":
		if metadata {
			return "pacman", []string{"-Qi", "charly"}, nil
		}
		return "pacman", []string{"-Q"}, nil
	case "fedora", "rhel":
		if metadata {
			return "rpm", []string{"-qR", "charly"}, nil
		}
		return "rpm", []string{"-q"}, nil
	case "debian", "ubuntu":
		if metadata {
			return "dpkg", []string{"-s", "charly"}, nil
		}
		return "dpkg", []string{"-s"}, nil
	case "alpine":
		if metadata {
			return "apk", []string{"info", "-R", "charly"}, nil
		}
		return "apk", []string{"info", "-e"}, nil
	}
	return "", nil, fmt.Errorf("no packaged-dependency query for distro family %q", family)
}

// parseDepends parses the manager's depends output into package names: the first alternative only,
// version constraints stripped, in order and deduplicated.
func parseDepends(family, out string) []string {
	var deps []string
	add := func(dep string) {
		dep = strings.TrimSpace(dep)
		if i := strings.IndexAny(dep, "<>="); i > 0 {
			dep = dep[:i]
		}
		if i := strings.IndexByte(dep, ' '); i > 0 {
			dep = dep[:i]
		}
		if dep != "" {
			deps = append(deps, dep)
		}
	}
	switch family {
	case "arch":
		for line := range strings.SplitSeq(out, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "Depends On") {
				continue
			}
			if _, v, ok := strings.Cut(line, ":"); ok {
				for dep := range strings.FieldsSeq(v) {
					add(dep)
				}
			}
		}
	case "fedora", "rhel":
		for line := range strings.SplitSeq(out, "\n") {
			line = strings.TrimSpace(line)
			// Skip the capability provides (`libc.so.6()(64bit)`, `rtld(GNU_HASH)`,
			// `rpmlib(...)`) and the file deps: they are not package names to probe with rpm -q.
			if line == "" || strings.Contains(line, "(") || strings.HasPrefix(line, "/") {
				continue
			}
			for field := range strings.FieldsSeq(line) {
				add(field)
				break
			}
		}
	case "debian", "ubuntu":
		inDepends := false
		for line := range strings.SplitSeq(out, "\n") {
			switch {
			case strings.HasPrefix(line, "Depends:"):
				inDepends = true
				line = strings.TrimPrefix(line, "Depends:")
			case inDepends && strings.HasPrefix(line, " "):
				// folded continuation
			default:
				inDepends = false
				continue
			}
			for alt := range strings.SplitSeq(line, ",") {
				alt = strings.SplitN(alt, "|", 2)[0]
				if i := strings.IndexByte(alt, '('); i > 0 {
					alt = alt[:i]
				}
				add(alt)
			}
		}
	case "alpine":
		for line := range strings.SplitSeq(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			for field := range strings.FieldsSeq(line) {
				add(field)
				break
			}
		}
	}
	seen := make(map[string]bool, len(deps))
	unique := deps[:0]
	for _, d := range deps {
		if !seen[d] {
			seen[d] = true
			unique = append(unique, d)
		}
	}
	return unique
}

// runDoctorChecks runs all dependency checks and returns grouped results.
func runDoctorChecks(distro Distro, hr hostReport) []CheckGroup {
	groups := []CheckGroup{
		{
			Name:     "Container Engine (required -- at least one)",
			Required: true,
			OrLogic:  true,
			Checks: []DoctorCheckResult{
				checkBinary("docker", distro),
				checkBinary("podman", distro),
			},
		},
		{
			Name:     "Build Infrastructure (recommended)",
			Required: false,
			Checks:   buildInfraChecks(distro),
		},
		{
			Name:     "Service Management (quadlet mode)",
			Required: false,
			Checks: []DoctorCheckResult{
				checkBinary("systemctl", distro),
				checkQuadletPodman(distro),
			},
		},
		{
			Name:     "Virtual Machines",
			Required: false,
			Checks:   vmChecks(distro),
		},
		{
			Name:     "NVIDIA CDI (GPU device injection)",
			Required: false,
			Checks:   cdiChecks(distro),
		},
		{
			Name:     "VFIO / GPU passthrough",
			Required: false,
			Checks:   vfioChecks(hr.GPU),
		},
		{
			Name:     "Encrypted Storage",
			Required: false,
			Checks: []DoctorCheckResult{
				checkBinary("gocryptfs", distro),
				checkBinary("fusermount3", distro),
				checkBinary("systemd-ask-password", distro),
				checkFuseAllowOther(),
			},
		},
		{
			Name:     "Secret Storage",
			Required: false,
			Checks:   secretStorageChecks(hr),
		},
		{
			Name:     "Tunnels",
			Required: false,
			Checks: []DoctorCheckResult{
				checkBinary("tailscale", distro),
				checkBinary("cloudflared", distro),
			},
		},
		{
			Name:     "Merge & Registry",
			Required: false,
			Checks: []DoctorCheckResult{
				checkBinary("skopeo", distro),
			},
		},
		{
			Name:     "Shell & TTY",
			Required: false,
			Checks: []DoctorCheckResult{
				checkBinary("script", distro),
			},
		},
	}

	// Only show podman machine group if podman is installed
	if _, err := execLookPath("podman"); err == nil {
		groups = append(groups, CheckGroup{
			Name:     "Podman Machine",
			Required: false,
			Checks: []DoctorCheckResult{
				checkGvproxyDoctor(distro),
				checkAardvarkNetns(),
			},
		})
	}

	return groups
}

func buildInfraChecks(distro Distro) []DoctorCheckResult {
	checks := []DoctorCheckResult{
		checkGo(),
		checkBinary("git", distro),
	}
	// Only check buildx if docker is available
	if _, err := execLookPath("docker"); err == nil {
		checks = append(checks, checkBuildxBuilder())
	}
	// transient_store lifts the podman store-lock ceiling for concurrent bed/build runs
	if _, err := execLookPath("podman"); err == nil {
		checks = append(checks, checkTransientStore())
	}
	return checks
}

func vmChecks(distro Distro) []DoctorCheckResult {
	qemuBin := vmshared.QemuSystemBinary()
	checks := []DoctorCheckResult{
		checkBinary(qemuBin, distro),
		checkBinary("qemu-img", distro),
		checkVirtiofsd(distro),
		checkISORunner(distro),
		checkBinary("virsh", distro),
		checkBinary("ssh", distro),
		checkLibvirtSocket(distro),
	}
	return checks
}

// vfioChecks reports host readiness for VFIO GPU passthrough, rendered from the api:gpu probe's raw
// VFIO facts (the same DetectVFIO probe `charly vm gpu` consumes).
func vfioChecks(gpu gpuFacts) []DoctorCheckResult {
	var rep spec.VFIOReport
	if gpu.Vfio != nil {
		rep = *gpu.Vfio
	}
	var checks []DoctorCheckResult

	if rep.IOMMUEnabled {
		detail := "enabled"
		if rep.IOMMUKind != "" {
			detail = rep.IOMMUKind + " — enabled"
		}
		checks = append(checks, DoctorCheckResult{Name: "IOMMU", Status: CheckOK, Detail: detail})
	} else {
		checks = append(checks, DoctorCheckResult{
			Name:        "IOMMU",
			Status:      CheckWarning,
			Detail:      "not enabled (/sys/kernel/iommu_groups empty)",
			InstallHint: "add intel_iommu=on or amd_iommu=on plus iommu=pt to the kernel cmdline, then reboot",
		})
	}

	if gpu.VfioPciAvailable {
		checks = append(checks, DoctorCheckResult{Name: "vfio-pci driver", Status: CheckOK})
	} else {
		checks = append(checks, DoctorCheckResult{
			Name:        "vfio-pci driver",
			Status:      CheckWarning,
			Detail:      "not loaded",
			InstallHint: "sudo modprobe vfio-pci (libvirt managed='yes' loads it on VM start)",
		})
	}

	// memlock — VFIO pins all guest RAM; a rootless session needs a high limit.
	hard := gpu.MemlockHard
	if memlockUnlimited(hard) {
		checks = append(checks, DoctorCheckResult{Name: "memlock limit", Status: CheckOK, Detail: "unlimited"})
	} else if hard >= 16<<30 {
		checks = append(checks, DoctorCheckResult{Name: "memlock limit", Status: CheckOK, Detail: fmt.Sprintf("%d MiB", hard>>20)})
	} else {
		checks = append(checks, DoctorCheckResult{
			Name:        "memlock limit",
			Status:      CheckWarning,
			Detail:      fmt.Sprintf("%d MiB — too low for GPU passthrough (needs >= guest RAM)", hard>>20),
			InstallHint: "raise RLIMIT_MEMLOCK for the libvirt session (limits.d 'hard memlock unlimited' + re-login)",
		})
	}

	if len(rep.GPUs) == 0 {
		checks = append(checks, DoctorCheckResult{Name: "passthrough GPU", Status: CheckAbsent, Detail: "none detected"})
		return checks
	}
	for _, g := range rep.GPUs {
		grp := "no IOMMU group"
		access := ""
		if g.IOMMUGroup >= 0 {
			grp = fmt.Sprintf("group %d", g.IOMMUGroup)
			// GroupAccessible is string-keyed (the SDD conversion reshaped
			// the wire map from map[int]bool to map[string]bool — the SAME
			// decimal-string keys encoding/json already produced for the
			// former int-keyed map, so the wire bytes are unchanged).
			if gpu.GroupAccessible[strconv.Itoa(g.IOMMUGroup)] {
				access = ", /dev/vfio rw"
			} else {
				access = fmt.Sprintf(", /dev/vfio/%d NOT accessible (charly udev install)", g.IOMMUGroup)
			}
		}
		drv := g.Driver
		if drv == "" {
			drv = "unbound"
		}
		checks = append(checks, DoctorCheckResult{
			Name:   g.Addr,
			Status: CheckInfo,
			Detail: fmt.Sprintf("%s:%s %s — driver=%s, %s%s", trim0x(g.VendorID), trim0x(g.DeviceID), g.ClassLabel, drv, grp, access),
		})
	}
	return checks
}

// checkISORunner probes for an ISO-9660 builder. `charly vm build` renders the
// cloud-init NoCloud seed ISO via sdk/vmshared/cloud_init_iso.go WriteSeedISO,
// which requires ANY of xorriso (preferred), genisoimage, or mkisofs on PATH.
// Without one the build succeeds through the rootfs + disk + bootloader + initramfs
// and then fails at the very last step, so a VM dependency section that omits it is
// green on a host that cannot finish a VM build. Reports the first available, naming
// it, so the satisfied requirement is visible.
func checkISORunner(distro Distro) DoctorCheckResult {
	for _, name := range []string{"xorriso", "genisoimage", "mkisofs"} {
		if path, err := execLookPath(name); err == nil {
			return DoctorCheckResult{
				Name:   "iso-builder",
				Status: CheckOK,
				Detail: name + " (" + path + ")",
			}
		}
	}
	return DoctorCheckResult{
		Name:        "iso-builder",
		Status:      CheckMissing,
		Detail:      "no xorriso/genisoimage/mkisofs on PATH",
		InstallHint: distro.installHint("xorriso"),
	}
}

// checkVirtiofsd checks for virtiofsd which may be installed outside PATH.
// On Arch Linux it installs to /usr/lib/virtiofsd, on RHEL to /usr/libexec/virtiofsd.
func checkVirtiofsd(distro Distro) DoctorCheckResult {
	if path, err := execLookPath("virtiofsd"); err == nil {
		return DoctorCheckResult{
			Name:   "virtiofsd",
			Status: CheckOK,
			Detail: path,
		}
	}
	// Check non-PATH locations where distros install virtiofsd
	for _, path := range []string{"/usr/lib/virtiofsd", "/usr/libexec/virtiofsd"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return DoctorCheckResult{
				Name:   "virtiofsd",
				Status: CheckOK,
				Detail: path,
			}
		}
	}
	return DoctorCheckResult{
		Name:        "virtiofsd",
		Status:      CheckMissing,
		Detail:      "not found",
		InstallHint: distro.installHint("virtiofsd"),
	}
}

// checkBinary checks if a binary exists in PATH and tries to get its version.
func checkBinary(name string, distro Distro) DoctorCheckResult {
	path, err := execLookPath(name)
	if err != nil {
		return DoctorCheckResult{
			Name:        name,
			Status:      CheckMissing,
			Detail:      "not found",
			InstallHint: distro.installHint(name),
		}
	}
	version := getBinaryVersion(name)
	return DoctorCheckResult{
		Name:    name,
		Status:  CheckOK,
		Version: version,
		Detail:  path,
	}
}

// checkGo checks for Go and validates the version.
func checkGo() DoctorCheckResult {
	path, err := execLookPath("go")
	if err != nil {
		return DoctorCheckResult{
			Name:        "go",
			Status:      CheckMissing,
			Detail:      "not found (required to build charly from source)",
			InstallHint: "install Go 1.25.3+",
		}
	}
	version := getBinaryVersion("go")
	return DoctorCheckResult{
		Name:    "go",
		Status:  CheckOK,
		Version: version,
		Detail:  path,
	}
}

// checkQuadletPodman checks if podman is available for quadlet mode.
func checkQuadletPodman(distro Distro) DoctorCheckResult {
	if _, err := execLookPath("podman"); err != nil {
		return DoctorCheckResult{
			Name:        "podman (for quadlet)",
			Status:      CheckWarning,
			Detail:      "quadlet mode requires podman",
			InstallHint: distro.installHint("podman"),
		}
	}
	return DoctorCheckResult{
		Name:   "podman (for quadlet)",
		Status: CheckOK,
		Detail: "available",
	}
}

// checkBuildxBuilder checks if Docker buildx is available.
func checkBuildxBuilder() DoctorCheckResult {
	cmd := osexec.Command("docker", "buildx", "version")
	out, err := cmd.Output()
	if err != nil {
		return DoctorCheckResult{
			Name:        "docker buildx",
			Status:      CheckMissing,
			Detail:      "not available",
			InstallHint: "install docker-buildx",
		}
	}
	version := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	return DoctorCheckResult{
		Name:    "docker buildx",
		Status:  CheckOK,
		Version: version,
	}
}

// checkTransientStore reports whether podman's container store runs in TRANSIENT mode
// (container run-state in a per-boot tmpfs runroot DB). charly's disposable check beds
// churn many CONCURRENT container ops (build stages, `podman run --rm` probes, pod
// create, teardown `rm`); with the default persistent store that concurrency contends
// on the single graphroot sqlite write lock past its busy-timeout and ops fail with
// `Error: beginning transaction: database is locked` (measured ceiling ~14-20 concurrent
// beds; transient_store lifts it — the same maxjobs-22 roster went from every-bed-locked
// to 0 locks, 32/37 pass). A single serial `charly check run` never contends, so OFF is
// a WARNING (not an error) with the exact fix. Images stay persistent in graphroot
// either way; only container run-state is tmpfs (recreated from quadlets on reboot,
// volume data persists).
func checkTransientStore() DoctorCheckResult {
	out, err := osexec.Command("podman", "info", "--format", "{{.Store.TransientStore}}").Output()
	if err != nil {
		return DoctorCheckResult{Name: "transient_store", Status: CheckWarning, Detail: "could not query podman store"}
	}
	if strings.TrimSpace(string(out)) == "true" {
		return DoctorCheckResult{Name: "transient_store", Status: CheckOK, Detail: "on -- concurrent check-run/build store-lock contention removed"}
	}
	return DoctorCheckResult{
		Name:        "transient_store",
		Status:      CheckWarning,
		Detail:      "off -- concurrent `charly check run`/builds can hit `database is locked` (podman store-lock); harmless for serial runs",
		InstallHint: `printf '[storage]\ntransient_store = true\n' >> ~/.config/containers/storage.conf  # container state -> tmpfs; recreates from quadlets on reboot, volume data persists`,
	}
}

// checkLibvirtSocket checks if the libvirt session socket exists.
func checkLibvirtSocket(distro Distro) DoctorCheckResult {
	sockPath := vmshared.LibvirtSessionSocket()
	if _, err := os.Stat(sockPath); err == nil {
		return DoctorCheckResult{
			Name:   "libvirt session socket",
			Status: CheckOK,
			Detail: sockPath,
		}
	}

	// Determine the best hint based on what's available
	hint := "systemctl --user enable --now libvirtd.socket"

	// On Arch/modern distros, user-level libvirtd.socket may not exist.
	// Check if system-level virtqemud is available instead.
	if distro.distroFamily(distro.ID) == "arch" {
		hint = "sudo systemctl enable --now virtqemud.socket && sudo usermod -aG libvirt $USER"
	}

	return DoctorCheckResult{
		Name:        "libvirt session socket",
		Status:      CheckMissing,
		Detail:      sockPath,
		InstallHint: hint,
	}
}

// checkAardvarkNetns detects a STRANDED aardvark-dns: the process is alive, but it is
// serving inside a network namespace podman no longer uses, so container-name resolution
// silently fails for every container on the host.
//
// How it happens: podman tears the rootless network namespace down when the container count
// reaches zero and creates a fresh one on the next start. aardvark-dns is not restarted with
// it, so it keeps listening on the bridge address inside the DEAD namespace. Nothing looks
// wrong -- the process exists, the bridge exists in the new namespace, and the zone file is
// correct and current -- but 10.89.0.1:53 has no listener where containers actually query.
// Every subsequent `getent hosts <peer>` returns empty, which surfaces far from the cause as
// "cannot resolve <name>" inside a bed.
//
// A disposable bed triggers this routinely: its teardown removes the last containers on an
// otherwise idle host. That is why the symptom appears AFTER a green run rather than during it.
//
// Presence checks cannot catch this, which is the point of comparing namespaces instead.
func checkAardvarkNetns() DoctorCheckResult {
	pid := aardvarkPID()
	var got string
	if pid != "" {
		got, _ = os.Readlink("/proc/" + pid + "/ns/net")
	}
	want, _ := podmanRootlessNetns()
	return aardvarkVerdict(pid, got, want)
}

// aardvarkVerdict is the decision, split from the /proc and podman reads so the stranded
// case can be exercised without reproducing it on a live host -- which would mean breaking
// DNS for every container to test a check.
func aardvarkVerdict(pid, got, want string) DoctorCheckResult {
	const name = "aardvark-dns namespace"

	// Not running is not a fault: podman starts it on demand with the first container.
	if pid == "" {
		return DoctorCheckResult{Name: name, Status: CheckOK, Detail: "not running (started on demand)"}
	}
	// Without both namespaces there is no comparison to make; do not invent a verdict.
	if got == "" || want == "" {
		return DoctorCheckResult{Name: name, Status: CheckOK, Detail: "pid " + pid + " (namespace comparison unavailable)"}
	}
	if got == want {
		return DoctorCheckResult{Name: name, Status: CheckOK, Detail: "pid " + pid + " in " + got}
	}
	return DoctorCheckResult{
		Name:   name,
		Status: CheckMissing,
		Detail: "STRANDED: aardvark pid " + pid + " serves " + got + " but podman uses " + want +
			" — container-name DNS is dead for every container",
		InstallHint: "kill -9 " + pid + " && rm -f ${XDG_RUNTIME_DIR}/containers/networks/aardvark-dns/aardvark.pid" +
			" && podman network reload --all",
	}
}

// aardvarkPID returns the pid of a running aardvark-dns, or "" — by scanning /proc rather
// than shelling out to pgrep, whose -f form also matches the caller's own command line.
func aardvarkPID() string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid := e.Name()
		if pid == "" || pid[0] < '0' || pid[0] > '9' {
			continue
		}
		b, err := os.ReadFile("/proc/" + pid + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		if strings.Contains(strings.ReplaceAll(string(b), "\x00", " "), "aardvark-dns") {
			return pid
		}
	}
	return ""
}

// podmanRootlessNetns returns the namespace podman currently uses for rootless networking.
func podmanRootlessNetns() (string, error) {
	out, err := osexec.Command("podman", "unshare", "--rootless-netns",
		"readlink", "/proc/self/ns/net").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// checkGvproxyDoctor checks gvproxy availability (same logic as checkGvproxy in machine.go).
func checkGvproxyDoctor(distro Distro) DoctorCheckResult {
	if _, err := execLookPath("gvproxy"); err == nil {
		path, _ := execLookPath("gvproxy")
		return DoctorCheckResult{
			Name:   "gvproxy",
			Status: CheckOK,
			Detail: path,
		}
	}
	for _, path := range []string{"/usr/libexec/podman/gvproxy", "/usr/local/libexec/podman/gvproxy", "/usr/lib/podman/gvproxy"} {
		if _, err := os.Stat(path); err == nil {
			return DoctorCheckResult{
				Name:   "gvproxy",
				Status: CheckOK,
				Detail: path,
			}
		}
	}
	return DoctorCheckResult{
		Name:        "gvproxy",
		Status:      CheckMissing,
		Detail:      "not found",
		InstallHint: distro.installHint("gvproxy"),
	}
}

// getBinaryVersion tries to get the version string from a binary.
func getBinaryVersion(name string) string {
	cmd := osexec.Command(name, "--version")
	out, err := cmd.Output()
	if err != nil {
		// Some tools use "version" instead of "--version"
		cmd = osexec.Command(name, "version")
		out, err = cmd.Output()
		if err != nil {
			return ""
		}
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}

// runHardwareChecks renders the HardwareInfo report from the gathered raw GPU/device facts,
// computing the container-flag set (the derived verdict) plugin-side.
func runHardwareChecks(hr hostReport) HardwareInfo {
	hw := HardwareInfo{}

	hw.GPU = hr.GPU.GPU
	if hw.GPU {
		hw.GPUFlags = hr.GPU.GPUFlags
		hw.ContainerFlags = append(hw.ContainerFlags, hw.GPUFlags...)
	}

	hw.AMDGPU = hr.GPU.AMDGPU
	if hw.AMDGPU {
		hw.AMDGFXVersion = hr.GPU.AMDGFXVersion
		hw.ContainerFlags = append(hw.ContainerFlags, "--group-add", "keep-groups")
	}

	hw.Devices = hr.Devices
	for _, d := range hr.Devices {
		if d.Present {
			hw.ContainerFlags = append(hw.ContainerFlags, "--device", d.Path)
		}
	}

	return hw
}

// reportWriter writes the human report to the run row's output and keeps the first write
// error, so a closed stream fails the report instead of being dropped.
type reportWriter struct {
	w   io.Writer
	err error
}

func (r *reportWriter) printf(format string, a ...any) {
	if r.err == nil {
		_, r.err = fmt.Fprintf(r.w, format, a...)
	}
}

func (r *reportWriter) println(a ...any) {
	if r.err == nil {
		_, r.err = fmt.Fprintln(r.w, a...)
	}
}

func printHuman(out io.Writer, distro Distro, groups []CheckGroup, hw *HardwareInfo) error {
	rw := &reportWriter{w: out}
	rw.println("charly doctor")
	rw.println("=========")
	rw.printf("System: %s (%s)\n", distro.Name, managerShort(distro.Manager))
	rw.println()

	installed, missing, warnings := 0, 0, 0
	requiredFailed := false

	for _, g := range groups {
		groupStatus := groupStatusSymbol(g)
		rw.printf("[%s] %s\n", groupStatus, g.Name)

		for _, ch := range g.Checks {
			symbol, line := formatCheck(ch)
			rw.printf("  [%s] %s\n", symbol, line)
			switch ch.Status {
			case CheckOK:
				installed++
			case CheckMissing:
				missing++
				if g.Required && !g.OrLogic {
					requiredFailed = true
				}
			case CheckWarning:
				warnings++
			}
		}

		// For OR-logic groups, check if at least one passed
		if g.Required && g.OrLogic {
			anyOK := false
			for _, ch := range g.Checks {
				if ch.Status == CheckOK {
					anyOK = true
					break
				}
			}
			if !anyOK {
				requiredFailed = true
			}
		}

		rw.println()
	}

	// Hardware section — only in the full report; --packaged renders the package group alone.
	deviceCount := 0
	if hw != nil {
		rw.println("[OK] Hardware & Auto-Detected Devices")
		if hw.GPU {
			rw.printf("  [+] NVIDIA GPU -- detected (%s)\n", strings.Join(hw.GPUFlags, " "))
		} else {
			rw.println("  [ ] NVIDIA GPU -- not detected")
		}
		if hw.AMDGPU {
			label := "detected (--group-add keep-groups)"
			if hw.AMDGFXVersion != "" {
				label = fmt.Sprintf("detected gfx %s (--group-add keep-groups)", hw.AMDGFXVersion)
			}
			rw.printf("  [+] AMD GPU -- %s\n", label)
		} else {
			rw.println("  [ ] AMD GPU -- not detected")
		}

		for _, d := range hw.Devices {
			if d.Present {
				rw.printf("  [+] %s -- %s\n", d.Path, d.Description)
				deviceCount++
			} else {
				rw.printf("  [ ] %s -- not present\n", d.Path)
			}
		}

		if hw.GPU {
			deviceCount++
		}
		if hw.AMDGPU {
			deviceCount++
		}

		rw.println()
		if len(hw.ContainerFlags) > 0 {
			rw.printf("  Containers will receive: %s\n", strings.Join(hw.ContainerFlags, " "))
		} else {
			rw.println("  No devices will be passed to containers")
		}
		rw.println("  Disable with: --no-auto-detect")
		rw.println()

		rw.printf("Summary: %d found, %d missing, %d warnings, %d devices detected\n",
			installed, missing, warnings, deviceCount)
	} else {
		rw.printf("Summary: %d found, %d missing, %d warnings\n", installed, missing, warnings)
	}

	if rw.err != nil {
		return rw.err
	}
	if requiredFailed {
		return fmt.Errorf("required dependencies missing")
	}
	return nil
}

func printJSON(out io.Writer, distro Distro, groups []CheckGroup, hw *HardwareInfo) error {
	output := DoctorOutput{
		System:   distro,
		Groups:   groups,
		Hardware: hw,
		Hive:     hiveFacts(distro, hw, hostArch(), execLookPath, inContainerHost(), engineUsableProbe),
	}

	deviceCount := 0
	if hw != nil {
		if hw.GPU {
			deviceCount++
		}
		if hw.AMDGPU {
			deviceCount++
		}
		for _, d := range hw.Devices {
			if d.Present {
				deviceCount++
			}
		}
	}

	for _, g := range groups {
		for _, ch := range g.Checks {
			switch ch.Status {
			case CheckOK:
				output.Summary.Installed++
			case CheckMissing:
				output.Summary.Missing++
			case CheckWarning:
				output.Summary.Warnings++
			}
		}
	}
	output.Summary.Devices = deviceCount

	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(output)
}

func groupStatusSymbol(g CheckGroup) string {
	if g.OrLogic {
		// At least one must pass
		for _, ch := range g.Checks {
			if ch.Status == CheckOK {
				return "OK"
			}
		}
		if g.Required {
			return "!!"
		}
		return "--"
	}

	allOK := true
	anyOK := false
	for _, ch := range g.Checks {
		if ch.Status != CheckOK {
			allOK = false
		} else {
			anyOK = true
		}
	}
	if allOK {
		return "OK"
	}
	if g.Required {
		return "!!"
	}
	if anyOK {
		return "!!"
	}
	return "--"
}

func formatCheck(ch DoctorCheckResult) (string, string) {
	switch ch.Status {
	case CheckOK:
		parts := []string{ch.Name}
		if ch.Version != "" {
			parts = append(parts, "--", ch.Version)
		}
		if ch.Detail != "" && ch.Version == "" {
			parts = append(parts, "--", ch.Detail)
		}
		return "+", strings.Join(parts, " ")
	case CheckMissing:
		line := ch.Name + " -- " + ch.Detail
		if ch.InstallHint != "" {
			line += " (" + ch.InstallHint + ")"
		}
		return "-", line
	case CheckWarning:
		line := ch.Name + " -- " + ch.Detail
		if ch.InstallHint != "" {
			line += " (" + ch.InstallHint + ")"
		}
		return "!", line
	default:
		return " ", ch.Name
	}
}

func managerShort(manager string) string {
	if manager == "" {
		return "unknown package manager"
	}
	return manager
}

// checkFuseAllowOther reports whether fuse.conf enables user_allow_other — required for the
// `gocryptfs -allow_other` every charly encrypted-volume mount uses (rootless-podman keep-id
// access). Missing → a WARNING with the exact fix, so `charly doctor` flags the prereq
// proactively instead of leaving the operator to hit the raw fusermount3 error at mount time.
// A pure host op the plugin runs itself (os.ReadFile).
func checkFuseAllowOther() DoctorCheckResult {
	if deploykit.FuseAllowOtherEnabled() {
		return DoctorCheckResult{Name: "user_allow_other", Status: CheckOK, Detail: fuseConfPath}
	}
	return DoctorCheckResult{
		Name:        "user_allow_other",
		Status:      CheckWarning,
		Detail:      "not enabled in " + fuseConfPath + " (encrypted volumes will fail to mount)",
		InstallHint: "echo user_allow_other | sudo tee -a " + fuseConfPath,
	}
}

// fuseAllowOtherEnabled DELETED (Cutover B unit 2) — a duplicate of the now-shared
// deploykit.FuseAllowOtherEnabled (sdk/deploykit/enc_probe.go); checkFuseAllowOther calls that
// directly. fuseConfPath stays HERE as a plain path constant for the Detail/InstallHint message
// text (not logic duplication — deploykit's own equivalent var is unexported and serves the
// actual check, this one only formats a display string).

// secretStorageChecks returns checks for the credential/secret storage subsystem, rendered from the
// api:credential health reply (the keyring + Secret Service probing lives in candy/plugin-secrets).
// The config-file PERMISSIONS check is a pure host op the plugin runs itself (os.Stat) against the
// reported config path.
func secretStorageChecks(hr hostReport) []DoctorCheckResult {
	var checks []DoctorCheckResult

	h := hr.Credential
	if h == nil {
		return append(checks, DoctorCheckResult{
			Name:        "Secret backend",
			Status:      CheckWarning,
			Detail:      fmt.Sprintf("credential plugin unavailable: %s", hr.CredentialErr),
			InstallHint: "Install candy/plugin-secrets alongside charly (/usr/lib/charly/plugins), or run from a project composing it",
		})
	}

	// Check 1: Secret backend availability
	switch {
	case h.KeyringAvailable && !h.KeyringLocked:
		checks = append(checks, DoctorCheckResult{Name: "Secret backend", Status: CheckOK, Version: "system keyring"})
	case h.KeyringLocked:
		checks = append(checks, DoctorCheckResult{
			Name:        "Secret backend",
			Status:      CheckWarning,
			Version:     "system keyring (LOCKED)",
			Detail:      "keyring is locked — credentials unavailable until unlocked",
			InstallHint: "Unlock your keyring, or run: charly settings set secret_backend config",
		})
	case h.ConfiguredBackend == "config":
		checks = append(checks, DoctorCheckResult{Name: "Secret backend", Status: CheckOK, Version: "config file (explicit)"})
	default:
		checks = append(checks, DoctorCheckResult{
			Name:        "Secret backend",
			Status:      CheckWarning,
			Detail:      "config file (no keyring available)",
			InstallHint: "Install gnome-keyring or keepassxc for secure credential storage, or run: charly settings set secret_backend config",
		})
	}

	// Check 2: Config file permissions (config path from hostConfigPath).
	if hr.ConfigPath != "" {
		if info, statErr := os.Stat(hr.ConfigPath); statErr == nil {
			perm := info.Mode().Perm()
			if perm&0077 == 0 {
				checks = append(checks, DoctorCheckResult{Name: "Config permissions", Status: CheckOK, Version: fmt.Sprintf("%04o", perm)})
			} else {
				checks = append(checks, DoctorCheckResult{
					Name:        "Config permissions",
					Status:      CheckWarning,
					Detail:      fmt.Sprintf("%04o (world-readable)", perm),
					InstallHint: fmt.Sprintf("Run: chmod 600 %s", hr.ConfigPath),
				})
			}
		}
	}

	// Check 3: Plaintext credentials count
	if h.PlaintextCount == 0 {
		checks = append(checks, DoctorCheckResult{Name: "Plaintext credentials", Status: CheckOK, Version: "0"})
	} else {
		checks = append(checks, DoctorCheckResult{
			Name:        "Plaintext credentials",
			Status:      CheckWarning,
			Detail:      fmt.Sprintf("%d in config.yml", h.PlaintextCount),
			InstallHint: "Run: charly secrets migrate-secrets --dry-run",
		})
	}

	// Check 4: Secret Service collection health + Check 5: shadow index consistency.
	checks = append(checks, keyringCollectionChecks(h)...)
	checks = append(checks, keyringIndexChecks(h)...)
	return checks
}

// keyringCollectionChecks renders the Secret Service collection-health DoctorCheckResult
// from the seam's health reply. Skips silently when there's no session bus / no
// collections (already covered by "Secret backend" above).
func keyringCollectionChecks(h *spec.CredentialHealth) []DoctorCheckResult {
	if h.CollErr != "" {
		return []DoctorCheckResult{{
			Name:        "Secret Service collections",
			Status:      CheckWarning,
			Detail:      fmt.Sprintf("cannot list collections: %s", h.CollErr),
			InstallHint: "Check that your Secret Service provider (gnome-keyring, keepassxc) is running correctly",
		}}
	}
	if h.NoSession {
		return nil
	}
	if len(h.BrokenColls) == 0 {
		return []DoctorCheckResult{{
			Name:    "Secret Service collections",
			Status:  CheckOK,
			Version: fmt.Sprintf("%d healthy", len(h.HealthyColls)),
			Detail:  strings.Join(h.HealthyColls, ", "),
		}}
	}
	return []DoctorCheckResult{{
		Name:    "Secret Service collections",
		Status:  CheckWarning,
		Version: fmt.Sprintf("%d healthy + %d broken", len(h.HealthyColls), len(h.BrokenColls)),
		Detail: fmt.Sprintf(
			"charly will iterate and skip broken. Broken: %s. Healthy: %s",
			strings.Join(h.BrokenColls, ", "), strings.Join(h.HealthyColls, ", ")),
		InstallHint: "Consider cleaning stale entries in your Secret Service provider (e.g. KeePassXC → Tools → Settings → Secret Service Integration → Exposed Databases)",
	}}
}

// keyringIndexChecks renders the config.yml KeyringKeys shadow-index consistency
// DoctorCheckResult from the seam's health reply (indexed entries not retrievable from
// any collection indicate drift).
func keyringIndexChecks(h *spec.CredentialHealth) []DoctorCheckResult {
	if h.IndexTotal == 0 {
		return nil
	}
	if len(h.IndexMissing) == 0 {
		return []DoctorCheckResult{{
			Name:    "Keyring index consistency",
			Status:  CheckOK,
			Version: fmt.Sprintf("%d/%d", h.IndexTotal, h.IndexTotal),
		}}
	}
	return []DoctorCheckResult{{
		Name:    "Keyring index consistency",
		Status:  CheckWarning,
		Version: fmt.Sprintf("%d indexed, %d missing", h.IndexTotal, len(h.IndexMissing)),
		Detail: fmt.Sprintf(
			"indexed but not found in any collection: %s", strings.Join(h.IndexMissing, ", ")),
		InstallHint: "Re-store with `charly secrets set <service> <key>` or prune stale index entries",
	}}
}

// memlockUnlimited reports whether the hard limit is effectively unlimited (a cross-module twin of the
// core helper; core keeps its own copy for vm_gpu_cmd, so this is not in-module duplication).
func memlockUnlimited(hard uint64) bool { return hard >= 1<<62 }

// trim0x drops a leading 0x for compact "vendor:device" display (cross-module twin of the core helper).
func trim0x(s string) string { return strings.TrimPrefix(s, "0x") }
