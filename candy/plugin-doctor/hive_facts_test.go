package doctor

import (
	"encoding/json"
	"strings"
	"testing"
)

// fakeLookPath reports only the named binaries as present.
func fakeLookPath(present ...string) func(string) (string, error) {
	have := map[string]bool{}
	for _, p := range present {
		have[p] = true
	}
	return func(name string) (string, error) {
		if have[name] {
			return "/usr/bin/" + name, nil
		}
		return "", &fakeNotFound{name}
	}
}

type fakeNotFound struct{ name string }

func (e *fakeNotFound) Error() string { return e.name + ": not found" }

func TestHiveFactsMapping(t *testing.T) {
	hw := &HardwareInfo{
		GPU:    true,
		AMDGPU: true,
		Devices: []DeviceInfo{
			{Pattern: "/dev/kvm", Path: "/dev/kvm", Present: true},
			{Pattern: "/dev/fuse", Present: false},
			{Pattern: "/dev/dri/renderD*", Path: "/dev/dri/renderD128", Present: true},
		},
	}
	got := hiveFacts(Distro{ID: "fedora"}, hw, "amd64", fakeLookPath("podman", "virsh", "qemu-img"), false)
	if got == nil {
		t.Fatal("hiveFacts returned nil for a non-packaged report")
	}
	if got.Arch != "amd64" || got.Distro != "fedora" {
		t.Errorf("arch/distro = %q/%q, want amd64/fedora", got.Arch, got.Distro)
	}
	if strings.Join(got.GPU, ",") != "nvidia,amd" {
		t.Errorf("gpu = %v, want [nvidia amd]", got.GPU)
	}
	if strings.Join(got.Devices, ",") != "kvm,render" {
		t.Errorf("devices = %v, want [kvm render] (an absent device is not emitted)", got.Devices)
	}
	if strings.Join(got.Engines, ",") != "podman" {
		t.Errorf("engines = %v, want [podman]", got.Engines)
	}
	if strings.Join(got.VMBackends, ",") != "libvirt,qemu" {
		t.Errorf("vm backends = %v, want [libvirt qemu]", got.VMBackends)
	}
	if !got.VM || !got.Local {
		t.Errorf("vm/local = %v/%v, want true/true", got.VM, got.Local)
	}
}

func TestHiveFactsOmitUndetectable(t *testing.T) {
	got := hiveFacts(Distro{ID: "opensuse"}, &HardwareInfo{}, "", fakeLookPath(), true)
	if got == nil {
		t.Fatal("hiveFacts returned nil for a non-packaged report")
	}
	if got.Distro != "" {
		t.Errorf("an unsupported distro must emit no atom, got %q", got.Distro)
	}
	if len(got.GPU) != 0 || len(got.Devices) != 0 || len(got.Engines) != 0 || len(got.VMBackends) != 0 {
		t.Errorf("no detected fact may be invented: %+v", got)
	}
	if got.VM {
		t.Error("vm must be false with no backend present")
	}
	if got.Local {
		t.Error("local must be false inside a container")
	}
}

func TestHiveFactsNilInPackagedMode(t *testing.T) {
	if got := hiveFacts(Distro{ID: "fedora"}, nil, "amd64", fakeLookPath("podman"), false); got != nil {
		t.Errorf("--packaged must omit the hive block, got %+v", got)
	}
}

// Every probed device pattern maps to a spec _device word: a pattern added to hostfacts.go
// without its word here would silently drop a device atom from the profile.
func TestHiveDeviceWordsCoverProbePatterns(t *testing.T) {
	for _, pattern := range doctorData.DevicePatterns {
		if _, ok := hiveDeviceWords[pattern]; !ok {
			t.Errorf("device pattern %q has no hive word", pattern)
		}
	}
}

func TestDoctorOutputJSONCarriesHive(t *testing.T) {
	b, err := json.Marshal(DoctorOutput{Hive: &HiveFacts{Arch: "amd64", Distro: "fedora"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"hive":{"arch":"amd64","distro":"fedora"`) ||
		!strings.Contains(string(b), `"vm":false`) || !strings.Contains(string(b), `"local":false`) {
		t.Errorf("the JSON output must carry the hive block with the booleans: %s", b)
	}
}
