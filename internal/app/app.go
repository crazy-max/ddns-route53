package app

import (
	"context"
	stderrors "errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/crazy-max/ddns-route53/v2/internal/config"
	"github.com/crazy-max/ddns-route53/v2/internal/model"
	"github.com/crazy-max/ddns-route53/v2/internal/secret"
	"github.com/crazy-max/ddns-route53/v2/pkg/route53"
	"github.com/crazy-max/ddns-route53/v2/pkg/wanip"
	"github.com/dromara/carbon/v2"
	"github.com/pkg/errors"
	"github.com/robfig/cron/v3"
	"github.com/rs/zerolog/log"
)

var errAlreadyRunning = errors.New("update already running")

// DDNSRoute53 represents an active ddns-route53 object
type DDNSRoute53 struct {
	meta   model.Meta
	cfg    *config.Config
	cron   *cron.Cron
	r53    *route53.Client
	wip    *wanip.Client
	jobID  cron.EntryID
	locker atomic.Bool
	ipv4   bool
	ipv6   bool
}

// New creates new ddns-route53 instance
func New(ctx context.Context, meta model.Meta, cfg *config.Config) (*DDNSRoute53, error) {
	var err error
	var accessKeyID string
	var secretAccessKey string

	if cfg.Credentials != nil {
		accessKeyID, err = secret.GetSecret(cfg.Credentials.AccessKeyID, cfg.Credentials.AccessKeyIDFile)
		if err != nil {
			return nil, errors.Wrap(err, "cannot retrieve access key ID")
		}
		secretAccessKey, err = secret.GetSecret(cfg.Credentials.SecretAccessKey, cfg.Credentials.SecretAccessKeyFile)
		if err != nil {
			return nil, errors.Wrap(err, "cannot retrieve secret access key")
		}
	}

	r53, err := route53.New(ctx, accessKeyID, secretAccessKey, cfg.Cli.MaxRetries, cfg.Cli.MaxBackoffDelay)
	if err != nil {
		return nil, err
	}

	wanOpts := []wanip.Option{
		wanip.WithContext(ctx),
		wanip.WithInterfaceName(cfg.Cli.Ifname),
		wanip.WithUserAgent(meta.UserAgent),
		wanip.WithMaxRetries(cfg.Cli.MaxRetries),
	}
	if cfg.WanIP != nil && cfg.WanIP.Providers != nil {
		if len(cfg.WanIP.Providers.IPv4) > 0 {
			wanOpts = append(wanOpts, wanip.WithIPv4Providers(cfg.WanIP.Providers.IPv4))
		}
		if len(cfg.WanIP.Providers.IPv6) > 0 {
			wanOpts = append(wanOpts, wanip.WithIPv6Providers(cfg.WanIP.Providers.IPv6))
		}
	}

	ipv4, ipv6 := configIpFamilies(cfg)

	return &DDNSRoute53{
		meta: meta,
		cfg:  cfg,
		cron: cron.New(cron.WithParser(cron.NewParser(
			cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor),
		)),
		r53:  r53,
		wip:  wanip.New(wanOpts...),
		ipv4: ipv4,
		ipv6: ipv6,
	}, nil
}

// Start starts ddns-route53
func (c *DDNSRoute53) Start(ctx context.Context) error {
	if c.cfg.Cli.Schedule == "" {
		return c.update()
	}

	jobID, err := c.cron.AddJob(c.cfg.Cli.Schedule, c)
	if err != nil {
		return errors.Wrap(err, "invalid schedule")
	}
	c.Run()
	c.jobID = jobID
	log.Info().Msgf("Cron initialized with schedule %s", c.cfg.Cli.Schedule)

	c.cron.Start()
	log.Info().Msgf("Next run in %s (%s)",
		carbon.CreateFromStdTime(c.cron.Entry(c.jobID).Next).DiffAbsInString(),
		c.cron.Entry(c.jobID).Next)

	<-ctx.Done()
	<-c.cron.Stop().Done()
	return nil
}

// Run performs a scheduled update and logs its outcome on failure.
func (c *DDNSRoute53) Run() {
	if err := c.update(); err == errAlreadyRunning {
		log.Warn().Msg("Already running")
	} else if err != nil {
		log.Error().Err(err).Msg("Scheduled update failed")
	}
}

func (c *DDNSRoute53) update() error {
	var wanIPv4, wanIPv6 net.IP
	var runErr error

	if !c.locker.CompareAndSwap(false, true) {
		return errAlreadyRunning
	}
	defer c.locker.Store(false)
	if c.jobID > 0 {
		defer log.Info().Msgf("Next run in %s (%s)",
			carbon.CreateFromStdTime(c.cron.Entry(c.jobID).Next).DiffAbsInString(),
			c.cron.Entry(c.jobID).Next)
	}

	if c.ipv4 {
		var wanErr error
		wanIPv4, wanErr = c.wip.IPv4()
		wanLogger := log.Error
		if wanIPv4 != nil {
			wanLogger = log.Debug
			log.Info().Msgf("Current WAN IPv4: %s", wanIPv4)
		} else {
			runErr = errors.Wrap(wanErr, "cannot retrieve WAN IPv4 address")
		}
		var lookupErr *wanip.ProviderError
		if errors.As(wanErr, &lookupErr) {
			for _, failure := range lookupErr.Failures {
				wanLogger().Err(failure.Err).Str("provider-url", failure.URL).Msg("Cannot retrieve WAN IPv4 address")
			}
		} else if wanErr != nil {
			wanLogger().Err(wanErr).Msg("Cannot retrieve WAN IPv4 address")
		}
	}

	if c.ipv6 {
		var wanErr error
		wanIPv6, wanErr = c.wip.IPv6()
		wanLogger := log.Error
		if wanIPv6 != nil {
			wanLogger = log.Debug
			log.Info().Msgf("Current WAN IPv6: %s", wanIPv6)
		} else {
			runErr = stderrors.Join(runErr, errors.Wrap(wanErr, "cannot retrieve WAN IPv6 address"))
		}
		var lookupErr *wanip.ProviderError
		if errors.As(wanErr, &lookupErr) {
			for _, failure := range lookupErr.Failures {
				wanLogger().Err(failure.Err).Str("provider-url", failure.URL).Msg("Cannot retrieve WAN IPv6 address")
			}
		} else if wanErr != nil {
			wanLogger().Err(wanErr).Msg("Cannot retrieve WAN IPv6 address")
		}
	}

	if wanIPv4 == nil && wanIPv6 == nil {
		return runErr
	}

	for _, hz := range c.cfg.HostedZones {
		records, err := c.r53.ListRecords(hz.HostedZoneID)
		if err != nil {
			return stderrors.Join(runErr, errors.Wrap(err, "cannot list records"))
		}

		var r53Changes []awsr53types.Change
		for _, rs := range hz.RecordsSet {
			log.Info().Msgf("Now processing records for Hosted Zone ID %s", hz.HostedZoneID)
			var recordValue *string
			if rs.Type == awsr53types.RRTypeA {
				if wanIPv4 == nil {
					log.Error().Msgf("No WAN IPv4 address available to update %s record set", rs.Name)
					continue
				}
				if recordCurrentIP, err := c.r53.RecordIP(records, aws.String(rs.Name), rs.Type); err == nil && wanIPv4.Equal(recordCurrentIP) {
					log.Info().Msgf("WAN IPv4 has not changed for %s record set", rs.Name)
					continue
				}
				recordValue = aws.String(wanIPv4.String())
			} else if rs.Type == awsr53types.RRTypeAaaa {
				if wanIPv6 == nil {
					log.Error().Msgf("No WAN IPv6 address available to update %s record set", rs.Name)
					continue
				}
				if recordCurrentIP, err := c.r53.RecordIP(records, aws.String(rs.Name), rs.Type); err == nil && wanIPv6.Equal(recordCurrentIP) {
					log.Info().Msgf("WAN IPv6 has not changed for %s record set", rs.Name)
					continue
				}
				recordValue = aws.String(wanIPv6.String())
			}
			r53Changes = append(r53Changes, awsr53types.Change{
				Action: awsr53types.ChangeActionUpsert,
				ResourceRecordSet: &awsr53types.ResourceRecordSet{
					Name:            aws.String(rs.Name),
					Type:            rs.Type,
					TTL:             aws.Int64(rs.TTL),
					ResourceRecords: []awsr53types.ResourceRecord{{Value: recordValue}},
				},
			})
		}
		if len(r53Changes) == 0 {
			log.Warn().Msgf("No Route53 record set to update. Skipping...")
			continue
		}

		resp, err := c.r53.Update(r53Changes, hz.HostedZoneID, fmt.Sprintf("Updated by %s %s at %s",
			c.meta.Name,
			c.meta.Version,
			time.Now().Format("2006-01-02 15:04:05"),
		))
		if err != nil {
			return stderrors.Join(runErr, errors.Wrap(err, "cannot update record sets"))
		}

		log.Info().Interface("changes", resp).Msgf("%d record(s) set updated", len(r53Changes))
	}
	return runErr
}

func configIpFamilies(cfg *config.Config) (ipv4, ipv6 bool) {
	for _, hz := range cfg.HostedZones {
		for _, rs := range hz.RecordsSet {
			switch rs.Type {
			case awsr53types.RRTypeA:
				ipv4 = true
			case awsr53types.RRTypeAaaa:
				ipv6 = true
			}
		}
	}
	return ipv4, ipv6
}
