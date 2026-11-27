package migrations

import "embed"

// FS embeds all SQL migration files into the Go binary.
//
//go:embed *.sql
var FS embed.FS
