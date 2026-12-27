package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/plugin-doctor/params"
	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/ospackage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

func run(ctx context.Context, c sdk.Command, _ params.DoctorArgument) error {
	core, ok := sdk.ExecutorFromContext(ctx)
	if !ok {
		var err error
		if core, err = sdk.ExecutorFromHost(""); err != nil {
			return callerror.Errorf("unavailable", "%s", err)
		}
	}
	report, err := packages(ctx, core)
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
	if value.PluginPackage == nil {
		return hostReport{}, callerror.Errorf("internal", "core answered with no `plugin_package`")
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
			Missing: slices.DeleteFunc(slices.Clone(plugin.Package), func(p spec.OsPackage) bool { return !slices.Contains(missing, p) }),
		}
	}
	return report, nil
}

// needs are the packages of all plugins.
func needs(plugins spec.PluginPackageSet) []spec.OsPackage {
	var all []spec.OsPackage
	for _, plugin := range plugins {
		all = append(all, plugin.Package...)
	}
	return all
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
