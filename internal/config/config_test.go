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
						HostedZoneID: "ABCEEFG123456789",
						RecordsSet: RecordsSet{
							RecordSet{
								Name: "ddns.example.com.",
								Type: "A",
								TTL:  300,
							},
							RecordSet{
								Name: "ddns.example.com.",
								Type: "AAAA",
								TTL:  300,
							},
							RecordSet{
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
	defaultConfig := []byte("route53:\n  hostedZoneID: ZTEST\n  recordsSet: [{name: home.example.org., type: A, ttl: 60}]\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ddns-route53.yml"), defaultConfig, 0o600))

	missing := filepath.Join(dir, "typo.yml")
	_, err := Load(Cli{Cfgfile: missing})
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
				"DDNSR53_HOSTEDZONES_0_HOSTEDZONEID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TTL=300",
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
						HostedZoneID: "ABCEEFG123456789",
						RecordsSet: RecordsSet{
							RecordSet{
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
				"DDNSR53_HOSTEDZONES_0_HOSTEDZONEID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TTL=300",
				"DDNSR53_HOSTEDZONES_1_HOSTEDZONEID=987654321GFEDCBA",
				"DDNSR53_HOSTEDZONES_1_RECORDSSET_0_NAME=ddns.example2.com.",
				"DDNSR53_HOSTEDZONES_1_RECORDSSET_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_1_RECORDSSET_0_TTL=300",
			},
			expected: &Config{
				HostedZones: []HostedZone{
					{
						HostedZoneID: "ABCEEFG123456789",
						RecordsSet: RecordsSet{
							RecordSet{
								Name: "ddns.example.com.",
								Type: "A",
								TTL:  300,
							},
						},
					},
					{
						HostedZoneID: "987654321GFEDCBA",
						RecordsSet: RecordsSet{
							RecordSet{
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
				"DDNSR53_HOSTEDZONES_0_HOSTEDZONEID=ABCEEFG123456789",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_NAME=ddns.example.com.",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TYPE=A",
				"DDNSR53_HOSTEDZONES_0_RECORDSSET_0_TTL=300",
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
					HostedZoneID: "ABCEEFG123456789",
				},
			},
		}
		err := cfg.validate()
		require.EqualError(t, err, "empty record set")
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
