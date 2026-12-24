// Package config reads the storage service settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/baseveo/baseveo-go/gatewayauth"
)

const defaultMaxFileSize = 50 << 20

// Config holds the storage service settings.
type Config struct {
	Port string
	// DatabaseURL connects as the login role requests run from, which can reach nothing but
	// the three request roles.
	DatabaseURL string
	// OwnerDatabaseURL connects as the owner of the storage schema: for the migrations, and
	// for the service's own queries, which run no project SQL.
	OwnerDatabaseURL string
	// GatewaySecret is what the gateway sends to show that a request comes from it.
	GatewaySecret    string
	StoragePath      string
	MaxFileSize      int64
	StatementTimeout time.Duration
}

// Port returns the port the service listens on. It needs no other setting, for the healthcheck
// command.
func Port(lookup func(string) (string, bool)) string {
	return valueOr(lookup, "PORT", "8004")
}

// Load reads the settings through lookup (os.LookupEnv in production) and reports every problem at once.
func Load(lookup func(string) (string, bool)) (Config, error) {
	var problems []error

	settings := Config{
		Port:             Port(lookup),
		DatabaseURL:      valueOr(lookup, "DATABASE_URL", ""),
		OwnerDatabaseURL: valueOr(lookup, "OWNER_DATABASE_URL", ""),
		GatewaySecret:    valueOr(lookup, "GATEWAY_SECRET", ""),
		StoragePath:      valueOr(lookup, "STORAGE_PATH", "/data"),
	}
	if settings.DatabaseURL == "" {
		problems = append(problems, errors.New("DATABASE_URL is required"))
	}
	if settings.OwnerDatabaseURL == "" {
		problems = append(problems, errors.New("OWNER_DATABASE_URL is required: the owner runs the migrations, and DATABASE_URL is now the login role requests run from"))
	}
	if len(settings.GatewaySecret) < gatewayauth.MinimumSecretBytes {
		problems = append(problems, fmt.Errorf("GATEWAY_SECRET must be at least %d bytes", gatewayauth.MinimumSecretBytes))
	}

	maxFileSize, err := strconv.ParseInt(valueOr(lookup, "MAX_FILE_SIZE", strconv.Itoa(defaultMaxFileSize)), 10, 64)
	if err != nil || maxFileSize <= 0 {
		problems = append(problems, errors.New("MAX_FILE_SIZE must be a positive number of bytes"))
	}
	settings.MaxFileSize = maxFileSize

	statementTimeout, err := time.ParseDuration(valueOr(lookup, "STATEMENT_TIMEOUT", "10s"))
	if err != nil || statementTimeout < time.Millisecond {
		problems = append(problems, errors.New("STATEMENT_TIMEOUT must be a duration of at least 1ms, such as 10s"))
	}
	settings.StatementTimeout = statementTimeout

	if len(problems) > 0 {
		return Config{}, errors.Join(problems...)
	}
	return settings, nil
}

func valueOr(lookup func(string) (string, bool), name, fallback string) string {
	if value, found := lookup(name); found && value != "" {
		return value
	}
	return fallback
}
