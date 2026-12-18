package doctor

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

// hostfacts.go — the raw host facts the report renders: (1) the GPU/VFIO probes, requested from
// api:gpu; (2) the credential-store health, requested from api:credential; (3) the distro identity
// (a local os-release read), the device-glob report and the install-hint / device-description /
// distro tables — this plugin's own embed (data.go/data.yml). The two apis are the only requests
// that leave the process; each is a `use:` of the candy (D-CAP-5), so a request for one nothing
// provides is answered `unmet` (D-API-2) and its section is left out.

//go:embed data.yml
var embeddedData []byte

type doctorDataDoc struct {
	InstallHints          map[string]map[string]string `yaml:"install_hints"`
	DeviceDescriptions    map[string]string            `yaml:"device_descriptions"`
	DevicePatterns        []string                     `yaml:"device_patterns"`
	DistroPackageManagers map[string]string            `yaml:"distro_package_managers"`
	DistroFamilyMap       map[string]string            `yaml:"distro_family_map"`
}

var doctorData = parseEmbeddedData()

func parseEmbeddedData() doctorDataDoc {
	var doc doctorDataDoc
	if err := yaml.Unmarshal(embeddedData, &doc); err != nil {
		panic("plugin-doctor: embedded data.yml unparseable: " + err.Error())
	}
	if len(doc.InstallHints) == 0 || len(doc.DeviceDescriptions) == 0 || len(doc.DevicePatterns) == 0 ||
		len(doc.DistroPackageManagers) == 0 || len(doc.DistroFamilyMap) == 0 {
		panic("plugin-doctor: embedded data.yml missing a directive")
	}
	return doc
}

// osReleasePath is the path to the os-release file, overridable for testing.
var osReleasePath = "/etc/os-release"

// detectDistro reads /etc/os-release and returns the detected distribution.
func detectDistro() Distro {
	data, err := os.ReadFile(osReleasePath)
	if err != nil {
		return Distro{ID: "unknown", Name: "Unknown", hints: doctorData.InstallHints, family: doctorData.DistroFamilyMap}
	}
	return parseOsRelease(string(data))
}

func parseOsRelease(content string) Distro {
	d := Distro{ID: "unknown", Name: "Unknown", hints: doctorData.InstallHints, family: doctorData.DistroFamilyMap}
	for line := range strings.SplitSeq(content, "\n") {
		if after, ok := strings.CutPrefix(line, "ID="); ok {
			d.ID = strings.Trim(after, "\"")
		}
		if after, ok := strings.CutPrefix(line, "NAME="); ok {
			d.Name = strings.Trim(after, "\"")
		}
	}
	d.Manager = doctorData.DistroPackageManagers[d.ID]
	return d
}

// probeDevices globs every known device pattern and attaches its human description.
func probeDevices() []DeviceInfo {
	var out []DeviceInfo
	for _, pattern := range doctorData.DevicePatterns {
		desc := doctorData.DeviceDescriptions[pattern]
		matches, _ := filepath.Glob(pattern)
		if len(matches) > 0 {
			for _, m := range matches {
				out = append(out, DeviceInfo{Pattern: pattern, Path: m, Present: true, Description: desc})
			}
		} else {
			out = append(out, DeviceInfo{Pattern: pattern, Path: pattern, Present: false, Description: desc})
		}
	}
	return out
}

// vfioPciAvailable reports whether the vfio-pci driver is present on the host (a byte-for-byte
// copy of charly/gpu_allocate.go's helper of the same name — that copy is now DEAD there, its
// one caller having been this seam; gpu_allocate.go is another wave's active file, so its
// cleanup rides that wave, not this one).
func vfioPciAvailable() bool {
	for _, p := range []string{"/sys/bus/pci/drivers/vfio-pci", "/sys/module/vfio_pci"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// --- GPU/VFIO detection: the api:gpu the doctor uses (D-CAP-5) -----------------------------

// apiGPU and apiCredential are the api keys the plugin lists under `use:` in its candy. A
// request for a `use:`d api nothing provides is answered `unmet` and never reaches a plugin
// (D-API-2), so the doctor proceeds without that section.
const (
	apiGPU        = "api:gpu"
	apiCredential = "api:credential"
)

func gpuProbe(ctx context.Context, exec *sdk.Executor, action string, group int) spec.GpuProbeReply {
	if exec == nil {
		return spec.GpuProbeReply{}
	}
	in, err := sdk.NewCallInput(spec.GpuProbeInput{Action: action, Group: group})
	if err != nil {
		return spec.GpuProbeReply{}
	}
	resJSON, err := exec.Call(ctx, apiGPU, in)
	if err != nil {
		return spec.GpuProbeReply{}
	}
	var reply spec.GpuProbeReply
	if len(resJSON) > 0 {
		_ = json.Unmarshal(resJSON, &reply)
	}
	return reply
}

// gpuFacts is the subset of GPU/VFIO facts the doctor report renders, gathered via a handful of
// api:gpu requests.
type gpuFacts struct {
	GPU              bool
	AMDGPU           bool
	AMDGFXVersion    string
	GPUFlags         []string
	Vfio             *spec.VFIOReport
	MemlockSoft      uint64
	MemlockHard      uint64
	VfioPciAvailable bool
	GroupAccessible  map[string]bool
}

func gatherGPUFacts(ctx context.Context, exec *sdk.Executor, engine string) gpuFacts {
	var f gpuFacts

	f.GPU = gpuProbe(ctx, exec, "detect-gpu", 0).Bool
	if f.GPU {
		if engine == "" {
			if _, err := execLookPath("podman"); err == nil {
				engine = "podman"
			} else if _, err := execLookPath("docker"); err == nil {
				engine = "docker"
			}
		}
		if engine != "" {
			f.GPUFlags = container.GPURunArgs(engine)
		}
	}
	f.AMDGPU = gpuProbe(ctx, exec, "detect-amd-gpu", 0).Bool
	if f.AMDGPU {
		f.AMDGFXVersion = gpuProbe(ctx, exec, "amd-gfx-version", 0).Str
	}

	vfio := gpuProbe(ctx, exec, "detect-vfio", 0)
	f.Vfio = vfio.Vfio
	if f.Vfio == nil {
		f.Vfio = &spec.VFIOReport{}
	}
	memlock := gpuProbe(ctx, exec, "memlock", 0)
	f.MemlockSoft, f.MemlockHard = memlock.MemlockSoft, memlock.MemlockHard
	f.VfioPciAvailable = vfioPciAvailable()
	f.GroupAccessible = map[string]bool{}
	for _, g := range f.Vfio.GPUs {
		if g.IOMMUGroup >= 0 {
			f.GroupAccessible[strconv.Itoa(g.IOMMUGroup)] = gpuProbe(ctx, exec, "vfio-group-accessible", g.IOMMUGroup).Bool
		}
	}
	return f
}

// --- Credential-store health: the api:credential the doctor uses (D-CAP-5) ------------------

// credentialHealthInput / credentialHealthReply are the api:credential `health` request and
// reply. The messages are the owner's (D-API-1): plugin-secrets defines them in its own module
// when it serves the api, and this plugin imports that definition then (D-SCH-2).
type credentialHealthInput struct {
	Method string `json:"method"`
}

type credentialHealthReply struct {
	Health *spec.CredentialHealth `json:"health,omitempty"`
	Error  string                 `json:"error,omitempty"`
}

func gatherCredentialHealth(ctx context.Context, exec *sdk.Executor) (*spec.CredentialHealth, string) {
	if exec == nil {
		return nil, "no host reverse channel"
	}
	in, err := sdk.NewCallInput(credentialHealthInput{Method: "health"})
	if err != nil {
		return nil, err.Error()
	}
	resJSON, err := exec.Call(ctx, apiCredential, in)
	if err != nil {
		return nil, fmt.Sprintf(
			"credential api (%s) is not provided — declare candy/plugin-secrets in the project's plugin: list: %v", apiCredential, err)
	}
	var reply credentialHealthReply
	if len(resJSON) > 0 {
		if uerr := json.Unmarshal(resJSON, &reply); uerr != nil {
			return nil, uerr.Error()
		}
	}
	if reply.Error != "" {
		return nil, reply.Error
	}
	return reply.Health, ""
}

// hostConfigPath returns the runtime config path for the "Config permissions" check — pure
// host-env file I/O, exactly the pattern candy/plugin-settings already calls directly (no
// core seam needed).
func hostConfigPath() string {
	p, err := hostenv.RuntimeConfigPath()
	if err != nil {
		return ""
	}
	return p
}

// hostReport bundles every raw host fact the doctor report renders.
type hostReport struct {
	Distro        Distro
	Devices       []DeviceInfo
	GPU           gpuFacts
	Credential    *spec.CredentialHealth
	CredentialErr string
	ConfigPath    string
}

// gatherHostReport is the doctor report's single entry point for every raw host fact: distro
// identity (local os-release read), the device-glob report (local, this plugin's own embed),
// GPU/VFIO detection (api:gpu), credential-store health (api:credential), and the runtime config
// path (direct hostenv call).
// exec is nil on the out-of-process CliMain path — every leg here degrades gracefully (see
// gpuProbe/gatherCredentialHealth).
func gatherHostReport(ctx context.Context, exec *sdk.Executor, engine string) hostReport {
	cred, credErr := gatherCredentialHealth(ctx, exec)
	return hostReport{
		Distro:        detectDistro(),
		Devices:       probeDevices(),
		GPU:           gatherGPUFacts(ctx, exec, engine),
		Credential:    cred,
		CredentialErr: credErr,
		ConfigPath:    hostConfigPath(),
	}
}
