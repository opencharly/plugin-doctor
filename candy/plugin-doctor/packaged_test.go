package doctor

import (
	"context"
	"fmt"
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
			out:    "rpmlib(CompressedFileNames) <= 3.0.1-1\n/usr/bin/sh\npodman >= 4.0\nskopeo\n",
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
