package logging

import (
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/crazy-max/ddns-route53/v2/internal/config"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

func TestConfigure(t *testing.T) {
	stdout, logger, level := os.Stdout, log.Logger, zerolog.GlobalLevel()
	t.Cleanup(func() {
		os.Stdout = stdout
		log.Logger = logger
		zerolog.SetGlobalLevel(level)
	})
	t.Setenv("NO_COLOR", "")
	require.NoError(t, os.Unsetenv("NO_COLOR"))

	for _, tc := range []struct {
		name string
		json bool
	}{
		{
			name: "console",
		},
		{
			name: "JSON with caller",
			json: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, err := os.CreateTemp(t.TempDir(), "log")
			require.NoError(t, err)
			defer output.Close()
			os.Stdout = output
			Configure(config.Cli{LogJSON: tc.json, LogCaller: tc.json, LogNoColor: true, LogLevel: "warn"})
			log.Info().Msg("filtered message")
			log.Warn().Msg("visible message")

			_, err = output.Seek(0, io.SeekStart)
			require.NoError(t, err)
			data, err := io.ReadAll(output)
			require.NoError(t, err)
			if tc.json {
				var entry struct {
					Caller  string
					Level   string
					Message string
				}
				require.NoError(t, json.Unmarshal(data, &entry))
				require.Contains(t, entry.Caller, "logger_test.go:")
				require.Equal(t, "warn", entry.Level)
				require.Equal(t, "visible message", entry.Message)
			} else {
				require.Contains(t, string(data), "visible message")
				require.NotContains(t, string(data), "filtered message")
				require.NotContains(t, string(data), "\x1b[")
			}
		})
	}
}
