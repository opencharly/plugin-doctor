package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/plugin-doctor/params"
	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/ospackage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

func run(ctx context.Context, c sdk.Command, a params.DoctorArgument) error {
	core, ok := sdk.ExecutorFromContext(ctx)
	if !ok {
		var err error
		if core, err = sdk.ExecutorFromHost(""); err != nil {
			return callerror.Errorf("unavailable", "%s", err)
		}
	}
	var report interface{ text(io.Writer) error }
	var err error
	if a.Node == "" {
		report, err = packages(ctx, core)
	} else {
		report, err = node(ctx, core, a.Node)
	}
	if err != nil {
		return err
	}
	if c.Format == "json" {
		return json.NewEncoder(c.Stdout).Encode(report)
	}
	return report.text(c.Stdout)
}

// pluginReport is the OS packages one plugin needs, and those of them this host lacks.
type pluginReport struct {
	Package []spec.OsPackage `json:"package"`
	Missing []spec.OsPackage `json:"missing"`
}

// hostReport is the report on this host, by the repository of each plugin (D-STORE-9).
type hostReport struct {
	Plugin map[string]pluginReport `json:"plugin"`
}

func packages(ctx context.Context, core *sdk.Executor) (hostReport, error) {
	value, err := core.Get(ctx, spec.StoreKeyWire{PluginPackage: &struct{}{}})
	if err != nil {
		return hostReport{}, err
	}
	needed := *value.PluginPackage
	missing, err := ospackage.Missing(ctx, needs(needed))
	if err != nil {
		return hostReport{}, err
	}
	report := hostReport{Plugin: map[string]pluginReport{}}
	for repo, plugin := range needed {
		report.Plugin[repo] = pluginReport{
			Package: plugin.Package,
			Missing: slices.DeleteFunc(append([]spec.OsPackage{}, plugin.Package...), func(p spec.OsPackage) bool { return !slices.Contains(missing, p) }),
		}
	}
	return report, nil
}

// needs are the packages of all plugins, each one once.
func needs(plugins spec.PluginPackageSet) []spec.OsPackage {
	var all []spec.OsPackage
	for _, plugin := range plugins {
		all = append(all, plugin.Package...)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

func (r hostReport) text(out io.Writer) error {
	need, lack := map[spec.OsPackage]bool{}, map[spec.OsPackage]bool{}
	var b strings.Builder
	for _, repo := range slices.Sorted(maps.Keys(r.Plugin)) {
		plugin := r.Plugin[repo]
		for _, p := range plugin.Package {
			need[p] = true
		}
		for _, p := range plugin.Missing {
			lack[p] = true
		}
		if len(plugin.Missing) > 0 {
			fmt.Fprintf(&b, "%s: this host lacks %s\n", repo, list(plugin.Missing))
		}
	}
	fmt.Fprintf(&b, "Summary: %d needed OS packages, %d missing\n", len(need), len(lack))
	_, err := io.WriteString(out, b.String())
	return err
}

func list(names []spec.OsPackage) string {
	var words []string
	for _, n := range names {
		words = append(words, string(n))
	}
	return strings.Join(words, ", ")
}

// node reports on a deployment as core's `grant` store does, and on a box or a candy, which that store denies, by its
// resolved value (D-HW-3).
func node(ctx context.Context, core *sdk.Executor, name spec.Ref) (interface{ text(io.Writer) error }, error) {
	value, err := core.Get(ctx, spec.StoreKeyWire{Grant: &spec.GrantKey{Identity: name}})
	if err == nil {
		return grantReport(*value.Grant), nil
	}
	if status.Code(err) != codes.PermissionDenied {
		return nil, err
	}
	resolved, err := core.Project(ctx, string(name))
	if err != nil {
		return nil, err
	}
	return needReport{Need: resolved.Value["need"], Use: resolved.Value["use"]}, nil
}

type grantReport spec.GrantReport

func (r grantReport) text(out io.Writer) error {
	var b strings.Builder
	for _, item := range r.Item {
		fmt.Fprintf(&b, "granted %s (%s)\n", item.Need, item.Node)
	}
	for _, use := range r.Unbound {
		fmt.Fprintf(&b, "goes without %s (%s)\n", use.Need, use.Node)
	}
	for _, need := range r.Unmet {
		fmt.Fprintf(&b, "cannot grant %s (%s)\n", need.Need, need.Node)
	}
	fmt.Fprintf(&b, "Summary: %d granted, %d uses it goes without, %d needs this host cannot grant\n", len(r.Item), len(r.Unbound), len(r.Unmet))
	_, err := io.WriteString(out, b.String())
	return err
}

// needReport is the needs and uses of a box or a candy: by capability type, then by name.
type needReport struct {
	Need any `json:"need,omitempty"`
	Use  any `json:"use,omitempty"`
}

func (r needReport) text(out io.Writer) error {
	var b strings.Builder
	for _, line := range names(r.Need) {
		fmt.Fprintf(&b, "needs %s\n", line)
	}
	for _, line := range names(r.Use) {
		fmt.Fprintf(&b, "uses %s\n", line)
	}
	fmt.Fprintf(&b, "Summary: %d needs, %d uses\n", len(names(r.Need)), len(names(r.Use)))
	_, err := io.WriteString(out, b.String())
	return err
}

// names are the entries of `need:` or `use:`, each as `<type>: <name>`.
func names(entries any) []string {
	var out []string
	byType, _ := entries.(map[string]any)
	for of, named := range byType {
		each, _ := named.(map[string]any)
		for name := range each {
			out = append(out, of+": "+name)
		}
	}
	slices.Sort(out)
	return out
}
