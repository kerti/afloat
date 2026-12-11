// The black-box HTTP conformance harness (issue #28). Its own module, on
// purpose: it does not import the backend, and a separate go.mod is what makes that
// structural rather than a rule people remember. If this ever imports
// github.com/kerti/afloat/backend/internal/..., the thing being tested has
// leaked into the thing doing the testing.
module github.com/kerti/afloat/conformance

go 1.27

require (
	go.yaml.in/yaml/v3 v3.0.6
	modernc.org/sqlite v1.64.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)
