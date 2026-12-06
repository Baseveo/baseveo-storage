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
	Port        string
	DatabaseURL string
	// GatewaySecret is what the gateway sends to show that a request comes from it.
	GatewaySecret    string
	StoragePath      string
	MaxFileSize      int64
	StatementTimeout time.Duration
}

// Load reads the settings through lookup (os.LookupEnv in production) and reports every problem at once.
func Load(lookup func(string) (string, bool)) (Config, error) {
	var problems []error

	settings := Config{
		Port:          valueOr(lookup, "PORT", "8004"),
		DatabaseURL:   valueOr(lookup, "DATABASE_URL", ""),
		GatewaySecret: valueOr(lookup, "GATEWAY_SECRET", ""),
		StoragePath:   valueOr(lookup, "STORAGE_PATH", "/data"),
	}
	if settings.DatabaseURL == "" {
		problems = append(problems, errors.New("DATABASE_URL is required"))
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
