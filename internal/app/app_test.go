package app

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/crazy-max/cron/v3"
	"github.com/crazy-max/ddns-route53/v3/internal/config"
	"github.com/crazy-max/ddns-route53/v3/internal/model"
	"github.com/crazy-max/ddns-route53/v3/pkg/route53"
	"github.com/crazy-max/ddns-route53/v3/pkg/wanip"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

func TestNewRejectsIncompleteCredentials(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	missing := filepath.Join(dir, "missing")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "ambient-id")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")

	for _, tc := range []struct {
		name        string
		credentials config.Credentials
		wantErr     string
	}{
		{
			name:        "ID only",
			credentials: config.Credentials{AccessKeyID: "test"},
			wantErr:     "both the AWS access key ID and secret access key",
		},
		{
			name:        "secret only",
			credentials: config.Credentials{SecretAccessKey: "test"},
			wantErr:     "both the AWS access key ID and secret access key",
		},
		{
			name:        "missing ID file",
			credentials: config.Credentials{AccessKeyIDFile: missing},
			wantErr:     "cannot retrieve access key ID",
		},
		{
			name:        "missing secret file",
			credentials: config.Credentials{SecretAccessKeyFile: missing},
			wantErr:     "cannot retrieve secret access key",
		},
		{
			name:        "empty ID file",
			credentials: config.Credentials{AccessKeyIDFile: empty},
			wantErr:     "is empty",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(t.Context(), model.Meta{}, &config.Config{
				Credentials: &tc.credentials,
			})
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestRunLogsEachWANProviderFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		recordType r53types.RRType
		fallback   bool
	}{
		{
			name:       "IPv4",
			recordType: r53types.RRTypeA,
		},
		{
			name:       "IPv6",
			recordType: r53types.RRTypeAaaa,
		},
		{
			name:       "IPv4 fallback",
			recordType: r53types.RRTypeA,
			fallback:   true,
		},
		{
			name:       "IPv6 fallback",
			recordType: r53types.RRTypeAaaa,
			fallback:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			previousLogger := log.Logger
			log.Logger = zerolog.New(&output)
			t.Cleanup(func() {
				log.Logger = previousLogger
			})

			providers := []string{":first-provider", ":second-provider"}
			ddns := testApp("", config.Record{Type: tc.recordType})
			family := "IPv4"
			if tc.recordType == r53types.RRTypeAaaa {
				family = "IPv6"
			}
			expectedLevel := "error"
			if tc.fallback {
				expectedLevel = "debug"
				ip := "203.0.113.42"
				network, address := "tcp4", "127.0.0.1:0"
				if tc.recordType == r53types.RRTypeAaaa {
					ip = "2001:db8::42"
					network, address = "tcp6", "[::1]:0"
				}
				listener, err := (&net.ListenConfig{}).Listen(context.Background(), network, address)
				if err != nil && tc.recordType == r53types.RRTypeAaaa {
					t.Skipf("IPv6 loopback unavailable: %v", err)
				}
				require.NoError(t, err)
				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, ip)
				}))
				srv.Listener = listener
				srv.Start()
				t.Cleanup(srv.Close)
				providers = append(providers, srv.URL)

				// Prevent Route53 requests after a successful WAN lookup.
				ctx, cancel := context.WithCancelCause(context.Background())
				t.Cleanup(func() { cancel(nil) })
				ddns.r53, err = route53.New(ctx, "test", "test", 0, 0)
				require.NoError(t, err)
				cancel(nil)
			}
			ddns.wip = wanip.New(
				wanip.WithIPv4Providers(providers),
				wanip.WithIPv6Providers(providers),
			)

			require.NotPanics(t, ddns.Run)

			decoder := json.NewDecoder(&output)
			var loggedProviders []string
			var updateErrors []string
			for {
				var record struct {
					Level       string `json:"level"`
					Message     string `json:"message"`
					Error       string `json:"error"`
					ProviderURL string `json:"provider-url"`
				}
				err := decoder.Decode(&record)
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				if record.ProviderURL == "" {
					if record.Level == "error" {
						updateErrors = append(updateErrors, record.Error)
					}
					continue
				}
				require.Equal(t, expectedLevel, record.Level)
				require.Equal(t, "Cannot retrieve WAN "+family+" address", record.Message)
				require.Contains(t, record.Error, record.ProviderURL)
				loggedProviders = append(loggedProviders, record.ProviderURL)
			}
			require.Equal(t, providers[:2], loggedProviders)
			if tc.fallback {
				require.Len(t, updateErrors, 1)
				require.Contains(t, updateErrors[0], "cannot list records")
			}
		})
	}
}

func TestRunCreatesMissingAAAAWhenIPv4LookupFails(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}

	wan := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "2001:db8::42")
		}),
		ReadHeaderTimeout: time.Second,
	}

	go func() {
		_ = wan.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = wan.Close()
	})

	type dnsChange struct {
		Action string
		Name   string `xml:"ResourceRecordSet>Name"`
		Type   string `xml:"ResourceRecordSet>Type"`
		Value  string `xml:"ResourceRecordSet>ResourceRecords>ResourceRecord>Value"`
		TTL    int64  `xml:"ResourceRecordSet>TTL"`
	}

	var updates [][]dnsChange
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Path != "/2013-04-01/hostedzone/ZSECOND/rrset" {
			t.Errorf("unexpected Route 53 request: %s %s", r.Method, r.URL.Path)
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `<ListResourceRecordSetsResponse><IsTruncated>false</IsTruncated>
				<ResourceRecordSets><ResourceRecordSet><Name>current.example.org.</Name><Type>AAAA</Type>
				<ResourceRecords><ResourceRecord><Value>2001:db8::42</Value></ResourceRecord></ResourceRecords>
				</ResourceRecordSet></ResourceRecordSets></ListResourceRecordSetsResponse>`)
			return
		}
		var batch struct {
			Changes []dnsChange `xml:"ChangeBatch>Changes>Change"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Errorf("decode change batch: %v", err)
			http.Error(w, "invalid XML", http.StatusBadRequest)
			return
		}
		updates = append(updates, batch.Changes)
		_, _ = io.WriteString(w, `<ChangeResourceRecordSetsResponse/>`)
	}))
	t.Cleanup(api.Close)

	t.Setenv("AWS_ENDPOINT_URL_ROUTE_53", api.URL)
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "false")
	t.Setenv("AWS_USE_FIPS_ENDPOINT", "false")
	t.Setenv("AWS_USE_DUALSTACK_ENDPOINT", "false")
	t.Setenv("AWS_CA_BUNDLE", "")
	awsDir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(awsDir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(awsDir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")

	cfg := &config.Config{
		Cli:         config.Cli{MaxRetries: 1},
		Credentials: &config.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
		HostedZones: []config.HostedZone{
			{
				ID: "ZTEST",
				Records: []config.Record{
					{Name: "v4.example.org.", Type: "A", TTL: 60},
				},
			},
			{
				ID: "ZSECOND",
				Records: []config.Record{
					{Name: "other.example.org.", Type: "A", TTL: 60},
					{Name: "current.example.org.", Type: "AAAA", TTL: 60},
					{Name: "new.example.org.", Type: "AAAA", TTL: 300},
				},
			},
		},
		WanIP: &config.WanIP{Providers: &config.WanIPProviders{
			IPv4: []string{":unavailable"},
			IPv6: []string{"http://" + listener.Addr().String()},
		}},
	}
	updater, err := New(t.Context(), model.Meta{}, cfg)
	require.NoError(t, err)

	require.ErrorContains(t, updater.Start(t.Context()), "cannot retrieve WAN IPv4 address")
	api.Close()
	require.Len(t, updates, 1)
	require.Len(t, updates[0], 1)
	change := updates[0][0]
	require.Equal(t, "UPSERT", change.Action)
	require.Equal(t, "new.example.org.", change.Name)
	require.Equal(t, "AAAA", change.Type)
	require.Equal(t, "2001:db8::42", change.Value)
	require.EqualValues(t, 300, change.TTL)
}

func TestStartRejectsInvalidScheduleBeforeLookup(t *testing.T) {
	t.Parallel()

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid schedule triggered a WAN lookup")
		http.Error(w, "unexpected lookup", http.StatusBadRequest)
	}))
	defer provider.Close()

	updater := testApp("invalid", config.Record{Type: r53types.RRTypeA})
	updater.wip = wanip.New(wanip.WithIPv4Providers([]string{provider.URL}))
	require.ErrorContains(t, updater.Start(t.Context()), "invalid schedule")
}

func TestStartWithoutScheduleReturns(t *testing.T) {
	t.Parallel()

	done := make(chan error, 1)
	go func() {
		done <- testApp("").Start(context.Background())
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not return without a schedule")
	}
}

func TestStartWaitsForContextCancellation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	done := make(chan error, 1)
	go func() {
		updater := testApp("* * * * *", config.Record{Type: r53types.RRTypeA})
		updater.wip = wanip.New(wanip.WithIPv4Providers([]string{":unavailable"}))
		done <- updater.Start(ctx)
	}()

	select {
	case err := <-done:
		t.Fatalf("Start returned before shutdown: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	cancel(context.Canceled)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Start did not stop after context cancellation")
	}
}

func testApp(schedule string, records ...config.Record) *DDNSRoute53 {
	return &DDNSRoute53{
		cfg: &config.Config{
			Cli: config.Cli{
				Schedule: schedule,
			},
			HostedZones: []config.HostedZone{{ID: "ZTEST", Records: records}},
		},
		cron: cron.New(cron.WithParser(cron.NewParser(
			cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor),
		)),
	}
}
