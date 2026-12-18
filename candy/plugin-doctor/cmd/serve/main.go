// Command serve is the entrypoint of the doctor plugin: dual-mode sdk.Main (serve OR CLI). Core
// starts it as `<binary> serve` and the plugin serves the subcommand:doctor rows of the one
// Charly service on CHARLY_PLUGIN_SOCKET; run directly as a CLI it executes CliMain.
package main

import (
	doctor "github.com/opencharly/plugin-doctor/candy/plugin-doctor"
	"github.com/opencharly/sdk"
)

func main() { sdk.Main(doctor.NewServer(), doctor.CliMain) }
