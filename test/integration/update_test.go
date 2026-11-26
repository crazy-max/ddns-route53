//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/crazy-max/ddns-route53/v2/internal/app"
	appconfig "github.com/crazy-max/ddns-route53/v2/internal/config"
	"github.com/crazy-max/ddns-route53/v2/internal/model"
	"github.com/stretchr/testify/require"
)

func TestUpdateRecordsCLI(t *testing.T) {
	testUpdateRecords(t, func(path string) {
		cmd := exec.CommandContext(t.Context(), "ddns-route53", "--config", path, "--max-retries", "1")
		output, err := cmd.CombinedOutput()
		t.Logf("%s", output)
		require.NoError(t, err)
	})
}

func TestOneShotExitStatus(t *testing.T) {
	const current = `<ListResourceRecordSetsResponse><IsTruncated>false</IsTruncated>
		<ResourceRecordSets><ResourceRecordSet><Name>home.example.org.</Name><Type>A</Type>
		<ResourceRecords><ResourceRecord><Value>192.0.2.42</Value></ResourceRecord></ResourceRecords>
		</ResourceRecordSet></ResourceRecordSets></ListResourceRecordSetsResponse>`
	for _, tc := range []struct {
		name      string
		wanIP     string
		denyPage  int
		wantError string
	}{
		{
			name:  "already current after provider fallback",
			wanIP: "192.0.2.42",
		},
		{
			name:      "no usable provider",
			wantError: "cannot retrieve WAN IPv4 address",
		},
		{
			name:      "listing denied",
			wanIP:     "192.0.2.42",
			denyPage:  1,
			wantError: "cannot list records",
		},
		{
			name:      "second page denied",
			wanIP:     "192.0.2.42",
			denyPage:  2,
			wantError: "cannot list records",
		},
		{
			name:      "update denied",
			wanIP:     "192.0.2.43",
			wantError: "cannot update record sets",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/first":
					http.NotFound(w, r)
				case r.URL.Path == "/wan":
					fmt.Fprint(w, tc.wanIP)
				case r.Method == http.MethodGet && tc.denyPage == 0:
					fmt.Fprint(w, current)
				case r.Method == http.MethodGet && tc.denyPage == 2 && !r.URL.Query().Has("name"):
					fmt.Fprint(w, `<ListResourceRecordSetsResponse><IsTruncated>true</IsTruncated>
						<NextRecordName>home.example.org.</NextRecordName><NextRecordType>A</NextRecordType>
						</ListResourceRecordSetsResponse>`)
				case r.Method == http.MethodPost && tc.denyPage != 0:
					t.Error("received a Route 53 update after listing failed")
					w.WriteHeader(http.StatusForbidden)
				default:
					http.Error(w, `<ErrorResponse><Error><Code>AccessDenied</Code></Error></ErrorResponse>`, http.StatusForbidden)
				}
			}))
			defer srv.Close()
			t.Setenv("AWS_ENDPOINT_URL_ROUTE_53", srv.URL)
			path := filepath.Join(t.TempDir(), "config.yml")
			cfg := fmt.Sprintf(`hostedZones:
  - hostedZoneID: ZTEST
    recordsSet: [{name: home.example.org., type: A, ttl: 60}]
wanip:
  providers: {ipv4: ["%s/first", "%s/wan"]}
`, srv.URL, srv.URL)
			require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
			cmd := exec.CommandContext(t.Context(), "ddns-route53", "--config", path, "--max-retries", "1", "--log-json", "--log-level", "error")
			output, err := cmd.CombinedOutput()
			if tc.wantError == "" {
				require.NoError(t, err, "%s", output)
				return
			}
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr, "%s", output)
			require.Equal(t, 1, exitErr.ExitCode())
			require.Contains(t, string(output), tc.wantError)
			if tc.denyPage != 0 || tc.wantError == "cannot update record sets" {
				require.Contains(t, string(output), "AccessDenied")
				require.Equal(t, 1, strings.Count(string(output), "\n"), "%s", output)
			}
		})
	}
}

func TestUpdateRecordsApp(t *testing.T) {
	testUpdateRecords(t, func(path string) {
		cfg, err := appconfig.Load(appconfig.Cli{Cfgfile: path, MaxRetries: 1})
		require.NoError(t, err)
		updater, err := app.New(t.Context(), model.Meta{Name: "ddns-route53"}, cfg)
		require.NoError(t, err)
		require.NoError(t, updater.Start(t.Context()))
	})
}

func testUpdateRecords(t *testing.T, run func(string)) {
	t.Helper()
	ctx := t.Context()
	const wanIP = "192.0.2.42"

	// Both the setup client and the packaged CLI must use the emulator.
	require.NotEmpty(t, os.Getenv("AWS_ENDPOINT_URL"))

	cfg, err := config.LoadDefaultConfig(ctx)
	require.NoError(t, err)

	client := route53.NewFromConfig(cfg)
	zone, err := client.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name:            aws.String("example.org."),
		CallerReference: aws.String(t.Name()),
	})
	require.NoError(t, err)

	zoneID := strings.TrimPrefix(aws.ToString(zone.HostedZone.Id), "/hostedzone/")
	stale := aRecord("stale.example.org.", "192.0.2.1", 60)
	current := aRecord("current.example.org.", wanIP, 120)
	unrelated := aRecord("unrelated.example.org.", "192.0.2.10", 900)
	_, err = client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch: &types.ChangeBatch{Changes: []types.Change{
			{Action: types.ChangeActionCreate, ResourceRecordSet: &stale},
			{Action: types.ChangeActionCreate, ResourceRecordSet: &current},
			{Action: types.ChangeActionCreate, ResourceRecordSet: &unrelated},
		}},
	})
	require.NoError(t, err)

	wan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, wanIP)
	}))
	defer wan.Close()

	configFile := fmt.Sprintf(`hostedZones:
  - hostedZoneID: %s
    recordsSet:
      - name: current.example.org.
        type: A
        ttl: 300
      - name: stale.example.org.
        type: A
        ttl: 300
      - name: new.example.org.
        type: A
        ttl: 600
wanip:
  providers:
    ipv4: ["%s"]
`, zoneID, wan.URL)
	path := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, os.WriteFile(path, []byte(configFile), 0600))
	run(path)

	list, err := client.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
	})
	require.NoError(t, err)

	var records []types.ResourceRecordSet
	for _, record := range list.ResourceRecordSets {
		if record.Type == types.RRTypeA {
			records = append(records, record)
		}
	}
	require.ElementsMatch(t, []types.ResourceRecordSet{
		aRecord("stale.example.org.", wanIP, 300),
		aRecord("new.example.org.", wanIP, 600),
		current,
		unrelated,
	}, records)
}

func aRecord(name, ip string, ttl int64) types.ResourceRecordSet {
	return types.ResourceRecordSet{
		Name:            aws.String(name),
		Type:            types.RRTypeA,
		TTL:             aws.Int64(ttl),
		ResourceRecords: []types.ResourceRecord{{Value: aws.String(ip)}},
	}
}
