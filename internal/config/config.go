package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/crazy-max/gonfig"
	"github.com/go-playground/validator/v10"
	"github.com/rs/zerolog/log"
)

// Config holds configuration details
type Config struct {
	Cli Cli `yaml:"-" json:"-" label:"-" file:"-"`

	Credentials *Credentials `yaml:"credentials,omitempty" json:"credentials,omitempty" validate:"omitempty"`
	HostedZones []HostedZone `yaml:"hostedZones,omitempty" json:"hostedZones,omitempty" validate:"dive"`
	WanIP       *WanIP       `yaml:"wanip,omitempty" json:"wanip,omitempty" validate:"omitempty"`
}

// Credentials holds data necessary for AWS configuration
type Credentials struct {
	AccessKeyID         string `yaml:"accessKeyID,omitempty" json:"accessKeyID,omitempty" validate:"omitempty"`
	AccessKeyIDFile     string `yaml:"accessKeyIDFile,omitempty" json:"accessKeyIDFile,omitempty" validate:"omitempty,file"`
	SecretAccessKey     string `yaml:"secretAccessKey,omitempty" json:"secretAccessKey,omitempty" validate:"omitempty"`
	SecretAccessKeyFile string `yaml:"secretAccessKeyFile,omitempty" json:"secretAccessKeyFile,omitempty" validate:"omitempty,file"`
}

// HostedZone identifies a Route 53 hosted zone and the records to update.
type HostedZone struct {
	ID      string   `yaml:"id,omitempty" json:"id,omitempty"`
	Records []Record `yaml:"records,omitempty" json:"records,omitempty" validate:"dive"`
}

// Record describes an A or AAAA record to update.
type Record struct {
	Name string          `yaml:"name,omitempty" json:"name,omitempty" validate:"required"`
	Type r53types.RRType `yaml:"type,omitempty" json:"type,omitempty" validate:"required,oneof=A AAAA"`
	TTL  int64           `yaml:"ttl,omitempty" json:"ttl,omitempty" validate:"required,min=1"`
}

// WanIP holds WAN IP source configuration.
type WanIP struct {
	Providers *WanIPProviders `yaml:"providers,omitempty" json:"providers,omitempty" validate:"omitempty"`
}

// WanIPProviders holds configurable WAN IP lookup providers.
type WanIPProviders struct {
	IPv4 []string `yaml:"ipv4,omitempty" json:"ipv4,omitempty" validate:"omitempty,dive,required"`
	IPv6 []string `yaml:"ipv6,omitempty" json:"ipv6,omitempty" validate:"omitempty,dive,required"`
}

// Load returns Configuration struct
func Load(cli Cli) (*Config, error) {
	cfg := &Config{Cli: cli}

	fileLoader := gonfig.NewFileLoader(gonfig.FileLoaderConfig{
		Filename:                cli.Cfgfile,
		RequireExplicitFilename: true,
		Finder: gonfig.Finder{
			BasePaths: []string{
				"/etc/ddns-route53/ddns-route53",
				"$XDG_CONFIG_HOME/ddns-route53",
				"$HOME/.config/ddns-route53",
				"./ddns-route53",
			},
			Extensions: []string{"yaml", "yml"},
		},
	})
	if found, err := fileLoader.Load(cfg); err != nil {
		return nil, err
	} else if !found {
		log.Debug().Msg("No configuration file found")
	} else {
		log.Info().Msgf("Configuration loaded from file: %s", fileLoader.GetFilename())
	}

	if cfg.HostedZones != nil {
		for _, entry := range os.Environ() {
			if strings.HasPrefix(entry, "DDNSR53_HOSTEDZONES") {
				name, _, _ := strings.Cut(entry, "=")
				return nil, fmt.Errorf("hostedZones is configured in both %s and %s: define zones in one source", fileLoader.GetFilename(), name)
			}
		}
	}

	envLoader := gonfig.NewEnvLoader(gonfig.EnvLoaderConfig{
		Prefix: "DDNSR53_",
	})
	if found, err := envLoader.Load(cfg); err != nil {
		return nil, err
	} else if !found {
		log.Debug().Msg("No DDNSR53_* environment variables defined")
	} else {
		log.Info().Msgf("Configuration loaded from %d environment variables", len(envLoader.GetVars()))
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// HasRecordType reports whether any configured zone contains a record of typ.
func (cfg *Config) HasRecordType(typ r53types.RRType) bool {
	for _, zone := range cfg.HostedZones {
		for _, record := range zone.Records {
			if record.Type == typ {
				return true
			}
		}
	}
	return false
}

func (cfg *Config) validate() error {
	if len(cfg.HostedZones) == 0 {
		return errors.New("empty hosted zone list")
	}

	if err := validator.New().Struct(cfg); err != nil {
		return err
	}

	zones := make(map[string]bool)
	for i, hz := range cfg.HostedZones {
		// Route 53 also returns IDs with a /hostedzone/ prefix.
		id := strings.TrimPrefix(hz.ID, "/hostedzone/")
		if id == "" || strings.Contains(id, "/") {
			return fmt.Errorf("hostedZones[%d].id: expected a hosted zone ID", i)
		}
		if zones[id] {
			return fmt.Errorf("hostedZones[%d].id: duplicate hosted zone %q", i, hz.ID)
		}
		zones[id] = true
		if len(hz.Records) == 0 {
			return fmt.Errorf("hostedZones[%d].records: at least one record is required", i)
		}
		seen := make(map[string]bool)
		for j, r := range hz.Records {
			name := strings.ToLower(strings.TrimSuffix(r.Name, "."))
			name = strings.ReplaceAll(name, `\052`, "*")
			key := name + "/" + string(r.Type)
			if seen[key] {
				return fmt.Errorf("hostedZones[%d].records[%d]: duplicate %s record %q", i, j, r.Type, r.Name)
			}
			seen[key] = true
		}
	}
	if cfg.WanIP != nil && cfg.WanIP.Providers != nil {
		if err := validateProviderURLs("ipv4", cfg.WanIP.Providers.IPv4); err != nil {
			return err
		}
		if err := validateProviderURLs("ipv6", cfg.WanIP.Providers.IPv6); err != nil {
			return err
		}
	}

	return nil
}

func validateProviderURLs(family string, values []string) error {
	for i, raw := range values {
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("invalid wanip.providers.%s[%d]: %w", family, i, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("invalid wanip.providers.%s[%d]: unsupported scheme %q", family, i, u.Scheme)
		}
		if u.Host == "" {
			return fmt.Errorf("invalid wanip.providers.%s[%d]: host required", family, i)
		}
	}
	return nil
}
