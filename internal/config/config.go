package config

import (
	"fmt"
	"time"

	"github.com/kelseyhightower/envconfig"
)

type Config struct {
	App struct {
		Name string `envconfig:"APP_NAME" default:"Finny"`
		Port int    `envconfig:"PORT" default:"8080"`
	}

	DB struct {
		Host     string `envconfig:"DB_HOST" default:"localhost"`
		Port     int    `envconfig:"DB_PORT" default:"5432"`
		User     string `envconfig:"DB_USER" default:"postgres"`
		Password string `envconfig:"DB_PASSWORD" default:""`
		Name     string `envconfig:"DB_NAME" default:"finny"`

		// MigrateOnStart applies pending migrations before the API serves.
		// Turn it off to run migrations as a separate, deliberate step.
		MigrateOnStart bool `envconfig:"DB_MIGRATEONSTART" default:"true"`
	}

	Server struct {
		Timeout time.Duration `envconfig:"SERVER_TIMEOUT" default:"30s"`
	}

	// See knowledge-base.md §4 "Storage trust model" for why these exist.
	Storage struct {
		// LocalRoot confines every local backend's base_path.
		LocalRoot string `envconfig:"STORAGE_LOCALROOT" default:"./data/documents"`

		// AllowPrivateBackendHosts lets backends reach private addresses. Off by
		// default: base_url is user-supplied and the response is streamed back.
		AllowPrivateBackendHosts bool `envconfig:"STORAGE_ALLOWPRIVATEBACKENDHOSTS" default:"false"`
	}

	Auth struct {
		JWTSecret          string        `envconfig:"AUTH_JWTSECRET"          required:"true"`
		AccessTokenExpiry  time.Duration `envconfig:"AUTH_ACCESSTOKENEXPIRY"  default:"15m"`
		RefreshTokenExpiry time.Duration `envconfig:"AUTH_REFRESHTOKENEXPIRY" default:"168h"`
		CORSAllowedOrigin  string        `envconfig:"AUTH_CORSALLOWEDORIGIN"  default:"http://localhost:5173"`

		// TrustedProxies lists, comma-separated, the CIDRs of reverse proxies
		// in front of the API, e.g. "10.0.0.0/8" or "127.0.0.1/32". Set it
		// when the API runs behind one: rate limits then key on the client
		// address from X-Forwarded-For rather than the proxy's.
		TrustedProxies []string `envconfig:"AUTH_TRUSTEDPROXIES"`
	}
}

func (c *Config) ConnectionString() string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		c.DB.User, c.DB.Password, c.DB.Host, c.DB.Port, c.DB.Name)
}

func Load() (*Config, error) {
	var cfg Config
	if err := envconfig.Process("", &cfg); err != nil {
		return nil, fmt.Errorf("failed to process config: %w", err)
	}

	return &cfg, nil
}
