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

	configFile := fmt.Sprintf(`route53:
  hostedZoneID: %s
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
