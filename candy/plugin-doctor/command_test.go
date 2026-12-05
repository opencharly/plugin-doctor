package doctor

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/deploykit"
)

// captureStdout runs fn with os.Stdout redirected to a pipe and returns what it wrote.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestCheckBinaryFound(t *testing.T) {
	orig := execLookPath
	defer func() { execLookPath = orig }()

	execLookPath = func(name string) (string, error) {
		if name == "git" {
			return "/usr/bin/git", nil
		}
		return "", fmt.Errorf("not found: %s", name)
	}

	distro := Distro{ID: "arch", Name: "Arch Linux", Manager: "pacman -S"}
	result := checkBinary("git", distro)
	if result.Status != CheckOK {
		t.Errorf("Status = %d, want CheckOK (%d)", result.Status, CheckOK)
	}
	if result.Detail != "/usr/bin/git" {
		t.Errorf("Detail = %q, want %q", result.Detail, "/usr/bin/git")
	}
}

func TestCheckBinaryMissing(t *testing.T) {
	orig := execLookPath
	defer func() { execLookPath = orig }()

	execLookPath = func(name string) (string, error) {
		return "", fmt.Errorf("not found: %s", name)
	}

	distro := Distro{ID: "arch", Name: "Arch Linux", Manager: "pacman -S"}
	result := checkBinary("podman", distro)
	if result.Status != CheckMissing {
		t.Errorf("Status = %d, want CheckMissing (%d)", result.Status, CheckMissing)
	}
	if result.InstallHint != "pacman -S podman" {
		t.Errorf("InstallHint = %q, want %q", result.InstallHint, "pacman -S podman")
	}
}

// TestCheckISORunner proves the VM build's ISO-builder prerequisite is probed: it
// accepts ANY of xorriso/genisoimage/mkisofs (the three sdk/vmshared/cloud_init_iso.go
// WriteSeedISO tries in order) and reports missing with the xorriso install hint when
// none is present — the gap that let a doctor-green host fail a VM build at its last step.
func TestCheckISORunner(t *testing.T) {
	orig := execLookPath
	defer func() { execLookPath = orig }()

	// only mkisofs present -> OK, detail names it
	execLookPath = func(name string) (string, error) {
		if name == "mkisofs" {
			return "/usr/bin/mkisofs", nil
		}
		return "", fmt.Errorf("not found: %s", name)
	}
	distro := Distro{ID: "arch", Name: "Arch Linux", Manager: "pacman -S", hints: map[string]map[string]string{"xorriso": {"arch": "libisoburn"}}}
	if r := checkISORunner(distro); r.Status != CheckOK {
		t.Errorf("with mkisofs present: Status = %d, want CheckOK", r.Status)
	}

	// none present -> missing, with the xorriso install hint
	execLookPath = func(name string) (string, error) { return "", fmt.Errorf("not found: %s", name) }
	r := checkISORunner(distro)
	if r.Status != CheckMissing {
		t.Errorf("with no ISO builder: Status = %d, want CheckMissing", r.Status)
	}
	if r.InstallHint != "pacman -S libisoburn" {
		t.Errorf("InstallHint = %q, want %q", r.InstallHint, "pacman -S libisoburn")
	}
}

func TestGroupStatusOrLogic(t *testing.T) {
	// At least one OK -> group OK
	g := CheckGroup{
		Required: true,
		OrLogic:  true,
		Checks: []DoctorCheckResult{
			{Name: "docker", Status: CheckOK},
			{Name: "podman", Status: CheckMissing},
		},
	}
	if got := groupStatusSymbol(g); got != "OK" {
		t.Errorf("groupStatusSymbol = %q, want %q", got, "OK")
	}

	// None OK -> group fails
	g.Checks = []DoctorCheckResult{
		{Name: "docker", Status: CheckMissing},
		{Name: "podman", Status: CheckMissing},
	}
	if got := groupStatusSymbol(g); got != "!!" {
		t.Errorf("groupStatusSymbol = %q, want %q", got, "!!")
	}
}

func TestGroupStatusAllOK(t *testing.T) {
	g := CheckGroup{
		Required: false,
		Checks: []DoctorCheckResult{
			{Name: "git", Status: CheckOK},
			{Name: "go", Status: CheckOK},
		},
	}
	if got := groupStatusSymbol(g); got != "OK" {
		t.Errorf("groupStatusSymbol = %q, want %q", got, "OK")
	}
}

func TestGroupStatusPartialOptional(t *testing.T) {
	g := CheckGroup{
		Required: false,
		Checks: []DoctorCheckResult{
			{Name: "tailscale", Status: CheckOK},
			{Name: "cloudflared", Status: CheckMissing},
		},
	}
	if got := groupStatusSymbol(g); got != "!!" {
		t.Errorf("groupStatusSymbol = %q, want %q (partial optional)", got, "!!")
	}
}

func TestGroupStatusAllMissingOptional(t *testing.T) {
	g := CheckGroup{
		Required: false,
		Checks: []DoctorCheckResult{
			{Name: "tailscale", Status: CheckMissing},
			{Name: "cloudflared", Status: CheckMissing},
		},
	}
	if got := groupStatusSymbol(g); got != "--" {
		t.Errorf("groupStatusSymbol = %q, want %q", got, "--")
	}
}

func TestFormatCheckOK(t *testing.T) {
	ch := DoctorCheckResult{Name: "docker", Status: CheckOK, Version: "Docker version 29.3.0"}
	sym, line := formatCheck(ch)
	if sym != "+" {
		t.Errorf("symbol = %q, want %q", sym, "+")
	}
	if line != "docker -- Docker version 29.3.0" {
		t.Errorf("line = %q", line)
	}
}

func TestFormatCheckMissing(t *testing.T) {
	ch := DoctorCheckResult{Name: "podman", Status: CheckMissing, Detail: "not found", InstallHint: "pacman -S podman"}
	sym, line := formatCheck(ch)
	if sym != "-" {
		t.Errorf("symbol = %q, want %q", sym, "-")
	}
	if line != "podman -- not found (pacman -S podman)" {
		t.Errorf("line = %q", line)
	}
}

func TestDoctorOutputJSON(t *testing.T) {
	output := DoctorOutput{
		System: Distro{ID: "arch", Name: "Arch Linux", Manager: "pacman -S"},
		Groups: []CheckGroup{
			{
				Name:     "Container Engine",
				Required: true,
				OrLogic:  true,
				Checks: []DoctorCheckResult{
					{Name: "docker", Status: CheckOK, Version: "29.3.0"},
				},
			},
		},
		Hardware: &HardwareInfo{
			GPU:      false,
			GPUFlags: nil,
			Devices: []DeviceInfo{
				{Pattern: "/dev/kvm", Path: "/dev/kvm", Description: "KVM virtualization", Present: true},
			},
			ContainerFlags: []string{"--device", "/dev/kvm"},
		},
	}
	output.Summary.Installed = 1
	output.Summary.Devices = 1

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	var parsed DoctorOutput
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if parsed.System.ID != "arch" {
		t.Errorf("System.ID = %q, want %q", parsed.System.ID, "arch")
	}
	if len(parsed.Hardware.ContainerFlags) != 2 {
		t.Errorf("ContainerFlags len = %d, want 2", len(parsed.Hardware.ContainerFlags))
	}
	if parsed.Summary.Devices != 1 {
		t.Errorf("Summary.Devices = %d, want 1", parsed.Summary.Devices)
	}
}

// TestPackagedReportOmitsHardware is the C8 guard for the --packaged contract: the mode reports
// the installed package's declared dependencies ONLY, so the host hardware/capability section
// (GPU, devices, /dev/kvm) is not rendered. The control case proves the section still renders in
// the full report.
func TestPackagedReportOmitsHardware(t *testing.T) {
	d := Distro{ID: "arch", Name: "Arch Linux", Manager: "pacman -S"}
	groups := []CheckGroup{{
		Name:     "Packaged Dependencies (the installed charly package's declared depends)",
		Required: true,
		Checks:   []DoctorCheckResult{{Name: "glibc", Status: CheckOK, Detail: "installed"}},
	}}

	packaged := captureStdout(t, func() {
		if err := printHuman(d, groups, nil); err != nil {
			t.Errorf("printHuman: %v", err)
		}
	})
	for _, forbidden := range []string{"Hardware & Auto-Detected Devices", "NVIDIA GPU", "AMD GPU", "devices detected", "/dev/kvm"} {
		if strings.Contains(packaged, forbidden) {
			t.Errorf("packaged report must not render %q:\n%s", forbidden, packaged)
		}
	}
	for _, want := range []string{"Packaged Dependencies", "glibc -- installed", "Summary: 1 found, 0 missing, 0 warnings"} {
		if !strings.Contains(packaged, want) {
			t.Errorf("packaged report must contain %q:\n%s", want, packaged)
		}
	}

	full := captureStdout(t, func() {
		hw := &HardwareInfo{Devices: []DeviceInfo{{Path: "/dev/kvm", Description: "KVM virtualization", Present: true}}}
		if err := printHuman(d, groups, hw); err != nil {
			t.Errorf("printHuman: %v", err)
		}
	})
	if !strings.Contains(full, "Hardware & Auto-Detected Devices") || !strings.Contains(full, "devices detected") {
		t.Errorf("the full report must still render the hardware section:\n%s", full)
	}
}

// TestDoctorOutputJSONOmitsNilHardware proves the JSON contract: a packaged-mode output carries
// no hardware object, while the full report does.
func TestDoctorOutputJSONOmitsNilHardware(t *testing.T) {
	packaged, err := json.Marshal(DoctorOutput{Groups: []CheckGroup{}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(packaged), `"hardware"`) {
		t.Errorf("packaged JSON must omit hardware: %s", packaged)
	}
	full, err := json.Marshal(DoctorOutput{Hardware: &HardwareInfo{}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(full), `"hardware"`) {
		t.Errorf("full JSON must carry hardware: %s", full)
	}
}

// TestRunHardwareChecks proves the hardware report is rendered from the gathered raw facts:
// GPU/AMDGPU reflect the facts, and each device carries its description; a present device
// contributes its --device container flag.
func TestRunHardwareChecks(t *testing.T) {
	hr := hostReport{
		GPU: gpuFacts{GPU: false, AMDGPU: false},
		Devices: []DeviceInfo{
			{Pattern: "/dev/kvm", Path: "/dev/kvm", Present: true, Description: "KVM virtualization"},
			{Pattern: "/dev/dri/renderD*", Path: "/dev/dri/renderD*", Present: false, Description: "GPU render node"},
		},
	}
	hw := runHardwareChecks(hr)

	if hw.GPU {
		t.Error("expected GPU=false from the facts")
	}
	if hw.AMDGPU {
		t.Error("expected AMDGPU=false from the facts")
	}
	if len(hw.Devices) != 2 {
		t.Fatalf("expected 2 device entries, got %d", len(hw.Devices))
	}
	for _, d := range hw.Devices {
		if d.Description == "" {
			t.Errorf("device %q has no description", d.Path)
		}
	}
	// The present /dev/kvm contributes --device /dev/kvm; the absent renderD* does not.
	if len(hw.ContainerFlags) != 2 || hw.ContainerFlags[0] != "--device" || hw.ContainerFlags[1] != "/dev/kvm" {
		t.Errorf("ContainerFlags = %v, want [--device /dev/kvm]", hw.ContainerFlags)
	}
}

// TestCheckFuseAllowOther proves the encrypted-storage user_allow_other check (a pure host op the
// plugin runs itself) reports OK when set and a WARNING + fix hint when missing.
func TestCheckFuseAllowOther(t *testing.T) {
	withFuseConf := func(body string) {
		// checkFuseAllowOther's actual CHECK reads deploykit.FuseConfPath (the shared
		// deploykit.FuseAllowOtherEnabled, Cutover B unit 2); this package's own fuseConfPath
		// var now serves ONLY the Detail/InstallHint display text, so the test points the
		// deploykit var to make the check itself observe the fixture.
		orig := deploykit.FuseConfPath
		t.Cleanup(func() { deploykit.FuseConfPath = orig })
		p := filepath.Join(t.TempDir(), "fuse.conf")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		deploykit.FuseConfPath = p
	}

	withFuseConf("user_allow_other\n")
	if r := checkFuseAllowOther(); r.Status != CheckOK {
		t.Fatalf("enabled: status = %v, want CheckOK", r.Status)
	}
	withFuseConf("#user_allow_other\n")
	if r := checkFuseAllowOther(); r.Status != CheckWarning || r.InstallHint == "" {
		t.Fatalf("missing: status = %v hint = %q, want CheckWarning + a fix hint", r.Status, r.InstallHint)
	}
}
