package db

import (
	"embed"
	"fmt"
)

// migrationsFS embeds the database SQL files (the numbered migration variants
// under migrations/ -- 0001_initial, 0002_v2_0_0 -- and the reference schema
// files) so the binary no longer depends on a db/ directory next to the
// executable.
//
//go:embed migrations
var migrationsFS embed.FS

// ReadSchemaFile reads a reference schema SQL file ("schema_sqlite.sql" or
// "schema_mssql.sql") from the embedded migrations directory. It is used by the
// baseline/upgrade tests as the "old path" golden reference against which the
// 0001_initial baseline migration is verified.
func ReadSchemaFile(name string) ([]byte, error) {
	b, err := migrationsFS.ReadFile("migrations/" + name)
	if err != nil {
		return nil, fmt.Errorf("read embedded schema %s: %w", name, err)
	}
	return b, nil
}
