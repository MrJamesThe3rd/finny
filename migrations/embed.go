// Package migrations embeds the SQL migrations into every binary that needs
// them, so the API and the seeder can bring a fresh database up to date with
// no goose CLI installed and no migrations directory beside the binary.
package migrations

import "embed"

// FS holds every migration file, applied in filename (timestamp) order.
//
//go:embed *.sql
var FS embed.FS
