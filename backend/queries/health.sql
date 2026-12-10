-- Readiness probe for GET /health. A round-trip through the pool proves more
-- than a bare Ping: it takes the connection, executes, and scans, which is the
-- path every real query takes. A pool that is exhausted or pointed at a file the
-- process cannot read fails here and passes a bare Ping.

-- name: Ping :one
SELECT CAST(1 AS INTEGER) AS ok;
