package db

import (
	"embed"
	"fmt"
)

// migrationsFS embeds the database SQL files (schema_*.sql and the
// migration_*.sql history) so the binary no longer depends on a db/ directory
// next to the executable.
//
//go:embed migrations
var migrationsFS embed.FS

// ReadSchemaFile reads a schema SQL file ("schema_sqlite.sql" or
// "schema_mssql.sql") from the embedded migrations directory.
func ReadSchemaFile(name string) ([]byte, error) {
	b, err := migrationsFS.ReadFile("migrations/" + name)
	if err != nil {
		return nil, fmt.Errorf("read embedded schema %s: %w", name, err)
	}
	return b, nil
}
