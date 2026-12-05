package doctor

import (
	"context"
	"fmt"
	osexec "os/exec"
	"testing"
)

func TestParseDepends(t *testing.T) {
	cases := []struct {
		name, family, out string
		want              []string
	}{
		{
			name:   "arch",
			family: "arch",
			out:    "Name            : charly\nDepends On      : glibc  podman  gocryptfs>=2.4\n",
			want:   []string{"glibc", "podman", "gocryptfs"},
		},
		{
			name:   "rpm",
			family: "fedora",
			out:    "rpmlib(CompressedFileNames) <= 3.0.1-1\n/usr/bin/sh\nlibc.so.6()(64bit)\nlibc.so.6(GLIBC_2.34)(64bit)\nrtld(GNU_HASH)\npodman >= 4.0\nskopeo\n",
			want:   []string{"podman", "skopeo"},
		},
		{
			name:   "dpkg",
			family: "debian",
			out:    "Package: charly\nDepends: glibc (>= 2.34), podman | docker.io, gocryptfs (>= 2.0)\n",
			want:   []string{"glibc", "podman", "gocryptfs"},
		},
		{
			name:   "alpine",
			family: "alpine",
			out:    "so:libc.musl-x86_64.so.1\npodman\n",
			want:   []string{"so:libc.musl-x86_64.so.1", "podman"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseDepends(tc.family, tc.out)
			if len(got) != len(tc.want) {
				t.Fatalf("parseDepends(%s) = %v, want %v", tc.family, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("parseDepends(%s)[%d] = %q, want %q", tc.family, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestPackagedDependencyChecks(t *testing.T) {
	orig := execCommand
	defer func() { execCommand = orig }()
	execCommand = func(_ context.Context, name string, args ...string) (string, error) {
		switch {
		case name == "pacman" && len(args) == 2 && args[0] == "-Qi":
			return "Depends On      : glibc  podman\n", nil
		case name == "pacman" && len(args) == 2 && args[0] == "-Q" && args[1] == "glibc":
			return "glibc 2.38-1\n", nil
		case name == "pacman" && len(args) == 2 && args[0] == "-Q" && args[1] == "podman":
			return "", fmt.Errorf("exit status 1")
		}
		return "", fmt.Errorf("unexpected command %s %v", name, args)
	}
	groups := packagedDependencyChecks(context.Background(), Distro{ID: "arch", Manager: "pacman -S"})
	if len(groups) != 1 || !groups[0].Required {
		t.Fatalf("groups = %+v, want one required group", groups)
	}
	checks := groups[0].Checks
	if len(checks) != 2 {
		t.Fatalf("checks = %+v, want the two declared depends", checks)
	}
	if checks[0].Name != "glibc" || checks[0].Status != CheckOK {
		t.Errorf("check 0 = %+v, want glibc OK", checks[0])
	}
	if checks[1].Name != "podman" || checks[1].Status != CheckMissing {
		t.Errorf("check 1 = %+v, want podman Missing", checks[1])
	}
	if checks[1].InstallHint != "pacman -S podman" {
		t.Errorf("InstallHint = %q, want pacman -S podman", checks[1].InstallHint)
	}
}

func TestPackagedDependencyChecksUnknownFamily(t *testing.T) {
	groups := packagedDependencyChecks(context.Background(), Distro{ID: "plan9"})
	if len(groups) != 1 || len(groups[0].Checks) != 1 {
		t.Fatalf("groups = %+v, want one group with the metadata warning", groups)
	}
	if groups[0].Checks[0].Status != CheckWarning {
		t.Errorf("status = %d, want CheckWarning for a distro with no package-manager query", groups[0].Checks[0].Status)
	}
}

func TestPackagedFailure(t *testing.T) {
	if err := packagedFailure(packagedDependencyChecks(context.Background(), Distro{ID: "plan9"})); err == nil {
		t.Fatal("an unreadable package metadata must fail the packaged mode")
	}
	ok := []CheckGroup{{Name: "ok", Required: true, Checks: []DoctorCheckResult{{Name: "glibc", Status: CheckOK}}}}
	if err := packagedFailure(ok); err != nil {
		t.Fatalf("a fully installed dependency set must pass, got %v", err)
	}
	// The primary target condition: a declared dependency that is NOT installed must fail the
	// mode. A regression that narrowed the condition to CheckWarning alone would pass every other
	// test (the live bed proves only the all-installed success path).
	missing := []CheckGroup{{Name: "packaged", Required: true, Checks: []DoctorCheckResult{
		{Name: "glibc", Status: CheckOK, Detail: "installed"},
		{Name: "podman", Status: CheckMissing, Detail: "not found", InstallHint: "pacman -S podman"},
	}}}
	if err := packagedFailure(missing); err == nil {
		t.Fatal("a missing declared dependency must fail the packaged mode")
	}
}

// TestPackagedDependencyChecksLivePacman runs the REAL boundary: pacman on this host. When the
// charly package is not installed, the mode must report the metadata warning; when it is, the
// checks must be the declared depends, not that warning.
func TestPackagedDependencyChecksLivePacman(t *testing.T) {
	if _, err := osexec.LookPath("pacman"); err != nil {
		t.Skip("no pacman on this host")
	}
	groups := packagedDependencyChecks(context.Background(), Distro{ID: "arch", Manager: "pacman -S"})
	if len(groups) != 1 || len(groups[0].Checks) == 0 {
		t.Fatalf("packagedDependencyChecks = %+v, want one group with checks", groups)
	}
	_, qerr := osexec.Command("pacman", "-Qi", "charly").CombinedOutput()
	if qerr != nil {
		if groups[0].Checks[0].Status != CheckWarning {
			t.Fatalf("charly is not installed as a package: want the metadata warning, got %+v", groups[0].Checks[0])
		}
		return
	}
	if groups[0].Checks[0].Name == "charly package metadata" {
		t.Fatal("charly is installed as a package: want its depends, got the metadata warning")
	}
}
