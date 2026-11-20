package webuiopen

import _ "embed"

// AdminOpenAPI is the embedded OpenAPI 3.0 spec for the /api/ control plane.
//
//go:embed openapi.json
var AdminOpenAPI []byte
