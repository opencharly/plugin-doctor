package schema

import "github.com/opencharly/spec/schema"

// Report what this host lacks.
//
// Without a node it names each OS package that a plugin needs and this host does not have, and installs none. With one
// it names every host need and use of the node, and for a deployment whether this host can grant it.
#DoctorSubcommand: schema.#CommandRow & {deadline: "10m", argument: #DoctorArgument, place: ["node"]}

#DoctorArgument: {
	// The deployment, box or candy to report on.
	node?: schema.#Ref
}
