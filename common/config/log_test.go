package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestParseZapLevel(t *testing.T) {
	tests := []struct {
		level string
		want  zapcore.Level
	}{
		{level: "debug", want: zap.DebugLevel},
		{level: "info", want: zap.InfoLevel},
		{level: "warn", want: zap.WarnLevel},
		{level: "error", want: zap.ErrorLevel},
		{level: "fatal", want: zap.FatalLevel},
		{level: "unknown", want: zap.InfoLevel},
	}

	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			assert.Equal(t, tt.want, parseZapLevel(tt.level))
		})
	}
}

func TestNewZapLogger(t *testing.T) {
	t.Run("writes to configured output file", func(t *testing.T) {
		outFile := filepath.Join(t.TempDir(), "test.log")
		cfg := &Logger{
			Level:      "info",
			OutputFile: outFile,
		}

		logger, err := cfg.NewZapLogger()
		require.NoError(t, err)
		require.NotNil(t, logger)

		_, err = os.Stat(outFile)
		require.NoError(t, err)
	})

	t.Run("supports stdout override, custom level key, and console encoding", func(t *testing.T) {
		cfg := &Logger{
			Stdout:     true,
			Level:      "debug",
			OutputFile: filepath.Join(t.TempDir(), "unused.log"),
			LevelKey:   "severity",
			Encoding:   "console",
		}

		logger, err := cfg.NewZapLogger()
		require.NoError(t, err)
		require.NotNil(t, logger)
	})

	t.Run("rejects unsupported encoding", func(t *testing.T) {
		cfg := &Logger{
			Level:    "info",
			Encoding: "xml",
		}

		logger, err := cfg.NewZapLogger()
		require.Error(t, err)
		assert.Nil(t, logger)
	})
}
