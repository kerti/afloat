package config

import (
	"fmt"

	"github.com/caarlos0/env/v11"
)

// portOnly is the one variable `afloat healthcheck` reads. It lives in its own
// file because scripts/check-env-docs.sh reads the `env:` tags of config.go
// alone and takes each name once: a second PORT tag there would fail its
// default check. TestLoadPortDefaultMatchesLoad pins the two defaults together.
type portOnly struct {
	Port int `env:"PORT" envDefault:"16730"`
}

// LoadPort reads PORT and nothing else, for the one caller that must work
// without a AFLOAT_DATABASE_PATH: `afloat healthcheck` runs inside the container's
// HEALTHCHECK, probing a server whose configuration it does not share. The
// value is validated exactly as Load validates it.
func LoadPort() (int, error) {
	if err := checkRenamed(nil); err != nil {
		return 0, err
	}
	var p portOnly
	if err := env.Parse(&p); err != nil {
		return 0, fmt.Errorf("parse environment: %w", err)
	}
	if err := validatePort(p.Port); err != nil {
		return 0, err
	}
	return p.Port, nil
}

func validatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("PORT %d is not a valid port", port)
	}
	return nil
}
