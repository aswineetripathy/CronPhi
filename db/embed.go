// Package db embeds the versioned SQL migrations so the binary can migrate on deploy.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
