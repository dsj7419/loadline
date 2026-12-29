package store

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
)

// SchemaStays reports whether Open leaves the schema of the history at path as
// it is: it is this version's, or a newer one, which Open refuses. It is false
// for a history that is not there or cannot be read. It changes neither the
// database nor its log.
func SchemaStays(ctx context.Context, path string) bool {
	db, err := sql.Open("sqlite", readOnlyURI(path))
	if err != nil {
		return false
	}
	defer func() { _ = db.Close() }()
	version, err := schemaVersion(ctx, db)
	return err == nil && version >= len(migrations)
}

// readOnlyURI names the database at path for a connection that writes nothing.
// Any other moves what the log holds into the database as it closes.
func readOnlyURI(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // before a drive letter
	}
	uri := url.URL{Scheme: "file", Path: slashed, RawQuery: "mode=ro&_busy_timeout=5000"}
	return uri.String()
}
