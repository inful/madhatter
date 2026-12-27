package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigFromEnv_Defaults(t *testing.T) {
	t.Setenv("NOTIFY_BASE_URL", "")
	t.Setenv("NOTIFY_CHANNELS", "")
	t.Setenv("NOTIFY_EMAIL_ENABLED", "")
	t.Setenv("NOTIFY_SMTP_HOST", "")
	t.Setenv("NOTIFY_SMTP_FROM", "")
	t.Setenv("NOTIFY_OUTBOX_POLL_INTERVAL", "")
	t.Setenv("NOTIFY_OUTBOX_MAX_ATTEMPTS", "")
	t.Setenv("NOTIFY_OUTBOX_BACKOFF_BASE", "")

	cfg := LoadConfigFromEnv()

	assert.Equal(t, "http://localhost:8080", cfg.BaseURL)
	assert.Equal(t, []string{ChannelLog}, cfg.EnabledChannels,
		"with email off the log channel is the delivery mechanism, so a notification is not dropped")
	assert.False(t, cfg.Email.Enabled)
	assert.Equal(t, "MadHatter Rota <noreply@example.com>", cfg.Email.From)
	assert.Equal(t, 30*time.Second, cfg.Outbox.PollInterval)
	assert.Equal(t, 7, cfg.Outbox.MaxAttempts)
	assert.Equal(t, 30*time.Second, cfg.Outbox.BackoffBase)
}

func TestLoadConfigFromEnv_Overrides(t *testing.T) {
	t.Setenv("NOTIFY_BASE_URL", "https://rota.example.com")
	t.Setenv("NOTIFY_CHANNELS", "email,log")
	t.Setenv("NOTIFY_EMAIL_ENABLED", "true")
	t.Setenv("NOTIFY_SMTP_HOST", "smtp.example.com:587")
	t.Setenv("NOTIFY_SMTP_FROM", "Rota <noreply@example.com>")
	t.Setenv("NOTIFY_OUTBOX_POLL_INTERVAL", "5s")
	t.Setenv("NOTIFY_OUTBOX_MAX_ATTEMPTS", "10")
	t.Setenv("NOTIFY_OUTBOX_BACKOFF_BASE", "1m")

	cfg := LoadConfigFromEnv()

	assert.Equal(t, "https://rota.example.com", cfg.BaseURL)
	assert.Equal(t, []string{ChannelEmail, ChannelLog}, cfg.EnabledChannels)
	assert.True(t, cfg.Email.Enabled)
	assert.Equal(t, "smtp.example.com:587", cfg.Email.Host)
	assert.Equal(t, "Rota <noreply@example.com>", cfg.Email.From)
	assert.Equal(t, 5*time.Second, cfg.Outbox.PollInterval)
	assert.Equal(t, 10, cfg.Outbox.MaxAttempts)
	assert.Equal(t, time.Minute, cfg.Outbox.BackoffBase)
}

// TestConfig_Validate_NoChannels pins that an empty channel list is
// refused.
//
// An empty list means the notifier writes no outbox row at all: the
// notification is not sent, not logged and not reported. The server
// starts clean and every cover assignment, leave approval and WFH
// decision goes silent. NOTIFY_CHANNELS="," produces exactly this
// list — the variable is set, so the default is not applied, and
// every name it holds is empty.
func TestConfig_Validate_NoChannels(t *testing.T) {
	cfg := Config{
		Outbox: OutboxConfig{
			PollInterval: time.Second,
			MaxAttempts:  1,
			BackoffBase:  time.Second,
		},
	} // no channels: a notification would go nowhere
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOTIFY_CHANNELS")
}

// TestLoadConfigFromEnv_SeparatorsOnlyAreRefused pins that a
// NOTIFY_CHANNELS value that names no channel is caught by the
// validation rather than accepted as "no channels".
func TestLoadConfigFromEnv_SeparatorsOnlyAreRefused(t *testing.T) {
	t.Setenv("NOTIFY_CHANNELS", " , ,")
	t.Setenv("NOTIFY_EMAIL_ENABLED", "false")

	cfg := LoadConfigFromEnv()

	assert.Empty(t, cfg.EnabledChannels)
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOTIFY_CHANNELS")
}

func TestConfig_Validate_EmailEnabled_MissingHost(t *testing.T) {
	cfg := Config{
		EnabledChannels: []string{ChannelEmail},
		Email:           EmailConfig{Enabled: true, From: "x@y.z"},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOTIFY_SMTP_HOST")
}

func TestConfig_Validate_EmailEnabled_MissingFrom(t *testing.T) {
	cfg := Config{
		EnabledChannels: []string{ChannelEmail},
		Email:           EmailConfig{Enabled: true, Host: "smtp.example.com:25"},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOTIFY_SMTP_FROM")
}

func TestConfig_Validate_EmailListedButFlagOff(t *testing.T) {
	cfg := Config{
		EnabledChannels: []string{ChannelEmail},
		Email:           EmailConfig{Enabled: false, Host: "smtp.example.com:25", From: "x@y.z"},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NOTIFY_EMAIL_ENABLED")
}

func TestConfig_Validate_UnknownChannel(t *testing.T) {
	cfg := Config{
		EnabledChannels: []string{"telegram"},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "telegram")
}

// TestConfig_Validate_LogChannelNeedsNoConfig pins that the log
// channel is a channel like any other: it needs no SMTP settings, so
// a deployment with email switched off can still enable it.
func TestConfig_Validate_LogChannelNeedsNoConfig(t *testing.T) {
	cfg := Config{
		EnabledChannels: []string{ChannelLog},
		Outbox: OutboxConfig{
			PollInterval: time.Second,
			MaxAttempts:  1,
			BackoffBase:  time.Second,
		},
	}
	assert.NoError(t, cfg.Validate())
}

func TestConfig_Validate_BadOutbox(t *testing.T) {
	cfg := Config{Outbox: OutboxConfig{PollInterval: 0, MaxAttempts: 1, BackoffBase: time.Second}}
	err := cfg.Validate()
	require.Error(t, err)

	cfg = Config{Outbox: OutboxConfig{PollInterval: time.Second, MaxAttempts: 0, BackoffBase: time.Second}}
	err = cfg.Validate()
	require.Error(t, err)
}

// TestLoadConfigFromEnv_ChannelList pins the channel-list parsing.
// The parts are trimmed with the shared string helpers and the empty
// ones are dropped, so a stray newline or a double comma in
// NOTIFY_CHANNELS does not turn into an unknown channel name.
func TestLoadConfigFromEnv_ChannelList(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{ChannelEmail, []string{ChannelEmail}},
		{ChannelEmail + "," + ChannelLog, []string{ChannelEmail, ChannelLog}},
		{"  " + ChannelEmail + "  ,  " + ChannelLog + "  ", []string{ChannelEmail, ChannelLog}},
		{ChannelEmail + ",," + ChannelLog, []string{ChannelEmail, ChannelLog}},
		{ChannelEmail + "\n", []string{ChannelEmail}},
		{ChannelEmail + "\r\n", []string{ChannelEmail}},
	}
	for _, tc := range cases {
		t.Setenv("NOTIFY_CHANNELS", tc.in)
		cfg := LoadConfigFromEnv()
		assert.Equal(t, tc.want, cfg.EnabledChannels, "NOTIFY_CHANNELS=%q", tc.in)
	}
}
