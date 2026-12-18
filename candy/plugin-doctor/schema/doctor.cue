// plugin-doctor's OWN self-contained CUE schema — the SINGLE SOURCE for this plugin's served
// declaration surface (there is no schema-less plugin: every plugin ships a non-empty schema
// over Describe).
//
// SELF-CONTAINED and PACKAGE-LESS: it references no base def and carries no package clause, so
// it compiles STANDALONE — the property the SDK's serve-side compile needs and the property that
// lets the host splice `base ++ plugin` at the load gate; a self-contained schema that will not
// splice is a LOUD load failure.
//
// It DOCUMENTS the `subcommand: doctor` contract and its argument definition (#DoctorConfig, the
// `config` field of DESIGN's #RunInput, §4.2, S10).
//
// #DoctorConfig is the argument definition of subcommand:doctor: every field is one flag. An
// absent flag takes its declared default.
#DoctorConfig: {
	json:     bool | *false // output the report as JSON
	packaged: bool | *false // check only the installed charly package's declared dependencies
}

#DoctorPlugin: {
	// The subcommand word the plugin serves.
	subcommand: "doctor"

	// The run row's argument definition (#RunInput.config).
	config: #DoctorConfig

	// The apis the report uses, listed under `use:` in the candy (D-CAP-5): a request for one
	// nothing provides is answered `unmet`, and the report renders without that section.
	use: api: {
		gpu:        string & !=""
		credential: string & !=""
	}

	// The run row's contract, in one line (the public-docs surface).
	contract: string & !=""
}
