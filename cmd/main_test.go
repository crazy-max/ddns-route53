package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

func TestRunRejectsMalformedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	require.NoError(t, os.WriteFile(path, []byte("route53: ["), 0o600))

	args, logger, level := os.Args, log.Logger, zerolog.GlobalLevel()
	t.Cleanup(func() {
		os.Args = args
		log.Logger = logger
		zerolog.SetGlobalLevel(level)
	})
	os.Args = []string{"ddns-route53", "--config", path, "--log-json", "--log-level", "error"}
	require.ErrorContains(t, run(), "cannot load configuration: failed to decode configuration from file "+path)
}
