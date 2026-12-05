package postgres

import "time"

// SetSchemaCheckTimeout shortens the deadline on the whole check for one test.
func SetSchemaCheckTimeout(d time.Duration) (restore func()) {
	old := schemaCheckTimeout
	schemaCheckTimeout = d
	return func() { schemaCheckTimeout = old }
}
