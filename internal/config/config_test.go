package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crazy-max/gonfig/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadFile(t *testing.T) {
	cases := []struct {
		name     string
		cli      Cli
		wantData *Config
		wantErr  bool
	}{
		{
			name:    "Failed on non-existing file",
			wantErr: true,
		},
		{
			name: "Fail on wrong file format",
			cli: Cli{
				Cfgfile: "./fixtures/config.invalid.yml",
			},
			wantErr: true,
		},
		{
			name: "Success",
			cli: Cli{
				Cfgfile: "./fixtures/config.test.yml",
			},
			wantData: &Config{
				Cli: Cli{
					Cfgfile: "./fixtures/config.test.yml",
				},
				Credentials: &Credentials{
					AccessKeyID:     "ABCDEFGHIJKLMNO123456",
					SecretAccessKey: "abcdefgh123456IJKLMN+OPQRS7890+ABCDEFGH",
				},
				HostedZones: []HostedZone{
					{
						ID: "ABCEEFG123456789",
						Records: []Record{
							{
								Name: "ddns.example.com.",
								Type: "A",
								TTL:  300,
							},
							{
								Name: "ddns.example.com.",
								Type: "AAAA",
								TTL:  300,
							},
							{
								Name: "another.example2.com.",
								Type: "A",
								TTL:  600,
							},
						},
					},
				},
				WanIP: &WanIP{
					Providers: &WanIPProviders{
						IPv4: []string{"https://ipv4.example.com"},
						IPv6: []string{"https://ipv6.example.com"},
					},
				},
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(tt.cli)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantData, cfg)
		})
	}
}

func TestLoadMissingExplicitFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	defaultConfig := []byte("hostedZones:\n- id: ZTEST\n  records: [{name: home.example.org., type: A, ttl: 60}]\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ddns-route53.yml"), defaultConfig, 0o600))

	missing := filepath.Join(dir, "typo.yml")
	_, err := Load(Cli{Cfgfile: missing})
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, missing)
}

func TestLoadEnv(t *testing.T) {
	testCases := []struct {
		desc     string
		cli      Cli
		environ  []string
		expected any
		wantErr  bool
	}{
		{
			desc:     "no env vars",
			environ:  nil,
			expected: nil,
			wantErr:  true,
		},
		{
			desc: "one record set",
			environ: []string{
				"DDNSR53_CREDENTIALS_ACCESSKEYIDFILE=./fixtures/run_fixture_id",
				"DDNSR53_CREDENTIALS_SECRETACCESSKEYFILE=./fixtures/run_fixture_key",
				"DDNSR53_HOSTEDZONES_0_ID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TTL=300",
				"DDNSR53_WANIP_PROVIDERS_IPV4=https://ipv4.example.com,https://ipv4-backup.example.com",
				"DDNSR53_WANIP_PROVIDERS_IPV6=https://ipv6.example.com,https://ipv6-backup.example.com",
			},
			expected: &Config{
				Credentials: &Credentials{ //nolint:gosec // test asserts credential file paths, not embedded secrets
					AccessKeyIDFile:     "./fixtures/run_fixture_id",
					SecretAccessKeyFile: "./fixtures/run_fixture_key",
				},
				HostedZones: []HostedZone{
					{
						ID: "ABCEEFG123456789",
						Records: []Record{
							{
								Name: "ddns.example.com.",
								Type: "A",
								TTL:  300,
							},
						},
					},
				},
				WanIP: &WanIP{
					Providers: &WanIPProviders{
						IPv4: []string{"https://ipv4.example.com", "https://ipv4-backup.example.com"},
						IPv6: []string{"https://ipv6.example.com", "https://ipv6-backup.example.com"},
					},
				},
			},
			wantErr: false,
		},
		{
			desc: "two hosted zones",
			environ: []string{
				"DDNSR53_HOSTEDZONES_0_ID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TTL=300",
				"DDNSR53_HOSTEDZONES_1_ID=987654321GFEDCBA",
				"DDNSR53_HOSTEDZONES_1_RECORDS_0_NAME=ddns.example2.com.",
				"DDNSR53_HOSTEDZONES_1_RECORDS_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_1_RECORDS_0_TTL=300",
			},
			expected: &Config{
				HostedZones: []HostedZone{
					{
						ID: "ABCEEFG123456789",
						Records: []Record{
							{
								Name: "ddns.example.com.",
								Type: "A",
								TTL:  300,
							},
						},
					},
					{
						ID: "987654321GFEDCBA",
						Records: []Record{
							{
								Name: "ddns.example2.com.",
								Type: "A",
								TTL:  300,
							},
						},
					},
				},
			},
			wantErr: false,
		},
		{
			desc: "invalid wanip provider URL",
			environ: []string{
				"DDNSR53_HOSTEDZONES_0_ID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDS_0_TTL=300",
				"DDNSR53_WANIP_PROVIDERS_IPV4=mailto:test@example.com",
			},
			wantErr: true,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.desc, func(t *testing.T) {
			if tt.environ != nil {
				for _, environ := range tt.environ {
					n := strings.SplitN(environ, "=", 2)
					t.Setenv(n[0], n[1])
				}
			}

			cfg, err := Load(tt.cli)
			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.expected, cfg)
		})
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name string
		cli  Cli
	}{
		{
			name: "Success",
			cli: Cli{
				Cfgfile: "./fixtures/config.test.yml",
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(tt.cli)
			require.NoError(t, err)

			dec, err := env.Encode("DDNSR53_", cfg)
			require.NoError(t, err)
			for _, value := range dec {
				fmt.Printf(`%s=%s\n`, value.Name, value.Default)
			}
		})
	}
}

func TestValidateRoute53Requirements(t *testing.T) {
	t.Parallel()

	t.Run("missing route53 config", func(t *testing.T) {
		t.Parallel()

		cfg := &Config{}
		err := cfg.validate()
		require.EqualError(t, err, "empty hosted zone list")
	})

	t.Run("empty record set", func(t *testing.T) {
		t.Parallel()

		cfg := &Config{
			HostedZones: []HostedZone{
				{
					ID: "ABCEEFG123456789",
				},
			},
		}
		err := cfg.validate()
		require.EqualError(t, err, "hostedZones[0].records: at least one record is required")
	})
}

func TestValidateProviderURLs(t *testing.T) {
	t.Parallel()

	t.Run("host required", func(t *testing.T) {
		t.Parallel()

		err := validateProviderURLs("ipv4", []string{"https:///missing-host"})
		require.EqualError(t, err, `invalid wanip.providers.ipv4[0]: host required`)
	})

	t.Run("invalid url syntax", func(t *testing.T) {
		t.Parallel()

		err := validateProviderURLs("ipv6", []string{":"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid wanip.providers.ipv6[0]")
	})
}

func TestZoneSources(t *testing.T) {
	const zones = `hostedZones:
  - id: ZFIRST
    records: [{name: home.example.org., type: A, ttl: 60}]
  - id: ZSECOND
    records: [{name: home.example.org., type: A, ttl: 60}]
`
	path := filepath.Join(t.TempDir(), "zones.yml")
	require.NoError(t, os.WriteFile(path, []byte(zones), 0o600))
	for _, tc := range []struct{ name, env, wantErr string }{
		{
			name: "shared credentials from environment",
			env:  "DDNSR53_CREDENTIALS_ACCESSKEYID",
		},
		{
			name:    "mixed zone sources",
			env:     "DDNSR53_HOSTEDZONES_0_ID",
			wantErr: "define zones in one source",
		},
		{
			name:    "zone list environment variable with file zones",
			env:     "DDNSR53_HOSTEDZONES",
			wantErr: "define zones in one source",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, "test")
			cfg, err := Load(Cli{Cfgfile: path})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.ErrorContains(t, err, tc.env+":")
				return
			}
			require.NoError(t, err)
			require.Len(t, cfg.HostedZones, 2)
			require.Equal(t, "test", cfg.Credentials.AccessKeyID)
		})
	}
}

func TestDuplicateZonesAndRecords(t *testing.T) {
	r := Record{Name: "*.example.org.", Type: "A", TTL: 60}
	cfg := Config{HostedZones: []HostedZone{
		{ID: "Z1", Records: []Record{r}},
		{ID: "Z1", Records: []Record{r}},
	}}
	require.ErrorContains(t, cfg.validate(), "hostedZones[1].id: duplicate")
	cfg.HostedZones[1].ID = "/hostedzone/Z1"
	require.ErrorContains(t, cfg.validate(), "hostedZones[1].id: duplicate")
	for _, id := range []string{"", "/hostedzone/", "other/Z1"} {
		cfg.HostedZones[1].ID = id
		require.ErrorContains(t, cfg.validate(), "hostedZones[1].id: expected a hosted zone ID")
	}
	cfg.HostedZones[1].ID = "Z2"
	require.NoError(t, cfg.validate())
	r.Name = "\\052.EXAMPLE.ORG"
	cfg.HostedZones[1].Records = append(cfg.HostedZones[1].Records, r)
	require.ErrorContains(t, cfg.validate(), "hostedZones[1].records[1]: duplicate")
}
