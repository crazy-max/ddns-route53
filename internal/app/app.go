package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/crazy-max/cron/v3"
	"github.com/crazy-max/ddns-route53/v3/internal/config"
	"github.com/crazy-max/ddns-route53/v3/internal/model"
	"github.com/crazy-max/ddns-route53/v3/internal/secret"
	"github.com/crazy-max/ddns-route53/v3/pkg/route53"
	"github.com/crazy-max/ddns-route53/v3/pkg/wanip"
	"github.com/dromara/carbon/v2"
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
}

// New creates new ddns-route53 instance
func New(ctx context.Context, meta model.Meta, cfg *config.Config) (*DDNSRoute53, error) {
	var err error
	var accessKeyID string
	var secretAccessKey string

	if cfg.Credentials != nil {
		accessKeyID, err = secret.GetSecret(cfg.Credentials.AccessKeyID, cfg.Credentials.AccessKeyIDFile)
		if err != nil {
			return nil, fmt.Errorf("cannot retrieve access key ID: %w", err)
		}
		secretAccessKey, err = secret.GetSecret(cfg.Credentials.SecretAccessKey, cfg.Credentials.SecretAccessKeyFile)
		if err != nil {
			return nil, fmt.Errorf("cannot retrieve secret access key: %w", err)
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

	return &DDNSRoute53{
		meta: meta,
		cfg:  cfg,
		cron: cron.New(cron.WithParser(cron.NewParser(
			cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor),
		)),
		r53: r53,
		wip: wanip.New(wanOpts...),
	}, nil
}

// Start starts ddns-route53
func (c *DDNSRoute53) Start(ctx context.Context) error {
	if c.cfg.Cli.Schedule == "" {
		return c.update()
	}

	jobID, err := c.cron.AddJob(c.cfg.Cli.Schedule, c)
	if err != nil {
		return fmt.Errorf("invalid schedule: %w", err)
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
	if err := c.update(); errors.Is(err, errAlreadyRunning) {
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

	if c.cfg.HasRecordType(awsr53types.RRTypeA) {
		var wanErr error
		wanIPv4, wanErr = c.wip.IPv4()
		wanLogger := log.Error
		if wanIPv4 != nil {
			wanLogger = log.Debug
			log.Info().Msgf("Current WAN IPv4: %s", wanIPv4)
		} else {
			runErr = fmt.Errorf("cannot retrieve WAN IPv4 address: %w", wanErr)
		}
		if lookupErr, ok := errors.AsType[*wanip.ProviderError](wanErr); ok {
			for _, failure := range lookupErr.Failures {
				wanLogger().Err(failure.Err).Str("provider-url", failure.URL).Msg("Cannot retrieve WAN IPv4 address")
			}
		} else if wanErr != nil {
			wanLogger().Err(wanErr).Msg("Cannot retrieve WAN IPv4 address")
		}
	}

	if c.cfg.HasRecordType(awsr53types.RRTypeAaaa) {
		var wanErr error
		wanIPv6, wanErr = c.wip.IPv6()
		wanLogger := log.Error
		if wanIPv6 != nil {
			wanLogger = log.Debug
			log.Info().Msgf("Current WAN IPv6: %s", wanIPv6)
		} else {
			runErr = errors.Join(runErr, fmt.Errorf("cannot retrieve WAN IPv6 address: %w", wanErr))
		}
		if lookupErr, ok := errors.AsType[*wanip.ProviderError](wanErr); ok {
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

	for _, zone := range c.cfg.HostedZones {
		if err := c.updateZone(zone, wanIPv4, wanIPv6); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("hosted zone %s: %w", zone.ID, err))
		}
	}

	return runErr
}

func (c *DDNSRoute53) updateZone(zone config.HostedZone, ipv4, ipv6 net.IP) error {
	logger := log.With().Str("hosted-zone-id", zone.ID).Logger()

	var records []awsr53types.ResourceRecordSet
	var listed bool
	var changes []awsr53types.Change

	for _, record := range zone.Records {
		ip := ipv4
		if record.Type == awsr53types.RRTypeAaaa {
			ip = ipv6
		}
		if ip == nil {
			logger.Error().Msgf("No WAN address available to update %s record %s", record.Type, record.Name)
			continue
		}

		if !listed {
			var err error
			records, err = c.r53.ListRecords(zone.ID)
			if err != nil {
				return fmt.Errorf("cannot list records: %w", err)
			}
			listed = true
		}

		current, err := c.r53.RecordIP(records, aws.String(record.Name), record.Type)
		if err == nil && ip.Equal(current) {
			logger.Info().Msgf("%s record %s is current", record.Type, record.Name)
			continue
		}

		changes = append(changes, awsr53types.Change{
			Action: awsr53types.ChangeActionUpsert,
			ResourceRecordSet: &awsr53types.ResourceRecordSet{
				Name:            aws.String(record.Name),
				Type:            record.Type,
				TTL:             aws.Int64(record.TTL),
				ResourceRecords: []awsr53types.ResourceRecord{{Value: aws.String(ip.String())}},
			},
		})
	}
	if len(changes) == 0 {
		logger.Info().Msg("No Route 53 records to update")
		return nil
	}

	comment := fmt.Sprintf("Updated by %s %s at %s", c.meta.Name, c.meta.Version, time.Now().Format("2006-01-02 15:04:05"))

	resp, err := c.r53.Update(zone.ID, changes, comment)
	if err != nil {
		return fmt.Errorf("cannot update record sets: %w", err)
	}

	logger.Info().Interface("changes", resp).Msgf("%d record(s) set updated", len(changes))
	return nil
}
