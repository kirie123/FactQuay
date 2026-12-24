package postgres

import _ "embed"

//go:embed schema.sql
var Schema string

//go:embed grants.sql
var Grants string
