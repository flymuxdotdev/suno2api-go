package configs

import _ "embed"

// DefaultYAML is the built-in bootstrap configuration template used when no
// external config file is supplied or discovered.
//
//go:embed config.yaml
var DefaultYAML []byte
