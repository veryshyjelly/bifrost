// Package config loads private runtime settings without exposing their values in errors.
package config

import (
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/veryshyjelly/bifrost/internal/schedule"
)

// Config contains the settings needed by the persistence and diagnostic runtime.
// Runtime adds the provider and codec settings required by explicit dispatch.
type Config struct {
	DatabaseURL                            string
	EncryptionKey                          [32]byte
	AdminToken                             string
	AccountID                              string
	Port                                   int
	BindHost                               string
	IngressEnabled                         bool
	OpenWASession, WebhookSecret           string
	OwnerID, ManagementChatID, MasterBotID int64
	CommandTTL, ControlTTL                 time.Duration
	SyncCron, SyncTimezone                 string
}

// ListenAddress preserves the default wildcard listener unless a bind IP is set.
func (c Config) ListenAddress() string {
	return net.JoinHostPort(c.BindHost, strconv.Itoa(c.Port))
}

// Load validates persistence, diagnostic and optional ingress settings. Provider
// identity fields are required only when ingress is explicitly enabled.
func Load(getenv func(string) string) (Config, error) {
	return load(getenv, false)
}

func load(getenv func(string) string, native bool) (Config, error) {
	c := Config{DatabaseURL: getenv("DATABASE_URL"), AdminToken: getenv("BRIDGE_ADMIN_TOKEN"), AccountID: getenv("BIFROST_ACCOUNT_ID"), Port: 3210}
	u, err := url.Parse(c.DatabaseURL)
	if err != nil || u == nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.Path == "" || u.Path == "/" {
		return Config{}, errors.New("DATABASE_URL must name a PostgreSQL database")
	}
	key, err := hex.DecodeString(getenv("BRIDGE_ENCRYPTION_KEY"))
	if err != nil || len(key) != 32 {
		return Config{}, errors.New("BRIDGE_ENCRYPTION_KEY must contain 32 bytes in hex")
	}
	copy(c.EncryptionKey[:], key)
	cron, err := schedule.New(getenv("SYNC_CRON"), getenv("SYNC_TIMEZONE"))
	if err != nil {
		return Config{}, errors.New("SYNC_CRON or SYNC_TIMEZONE is invalid")
	}
	c.SyncCron, c.SyncTimezone = cron.Expression(), cron.Timezone()
	for _, setting := range []struct {
		name string
		def  int
		dest *time.Duration
	}{{"COMMAND_TTL_SECONDS", 60, &c.CommandTTL}, {"CONTROL_TTL_SECONDS", 600, &c.ControlTTL}} {
		seconds := setting.def
		if value := getenv(setting.name); value != "" {
			n, err := strconv.ParseInt(value, 10, 32)
			if err != nil || n < 5 || n > 86400 {
				return Config{}, errors.New(setting.name + " must be between 5 and 86400 seconds")
			}
			seconds = int(n)
		}
		*setting.dest = time.Duration(seconds) * time.Second
	}
	if len(c.AdminToken) < 32 {
		return Config{}, errors.New("BRIDGE_ADMIN_TOKEN must contain at least 32 characters")
	}
	if p := getenv("BRIDGE_PORT"); p != "" {
		c.Port, err = strconv.Atoi(p)
		if err != nil || c.Port < 1 || c.Port > 65535 {
			return Config{}, errors.New("BRIDGE_PORT must be between 1 and 65535")
		}
	}
	c.BindHost = getenv("BRIDGE_BIND_HOST")
	if c.BindHost != "" && net.ParseIP(c.BindHost) == nil {
		return Config{}, errors.New("BRIDGE_BIND_HOST must be an IP address")
	}
	if flag := getenv("BRIDGE_INGRESS_ENABLED"); flag != "" {
		c.IngressEnabled, err = strconv.ParseBool(flag)
		if err != nil {
			return Config{}, errors.New("BRIDGE_INGRESS_ENABLED must be true or false")
		}
	}
	if c.IngressEnabled {
		if native {
			c.OpenWASession = getenv("BIFROST_SESSION_ID")
			if c.OpenWASession == "" {
				return Config{}, errors.New("native runtime requires BIFROST_SESSION_ID")
			}
		} else {
			c.OpenWASession, c.WebhookSecret = getenv("OPENWA_SESSION_ID"), getenv("OPENWA_WEBHOOK_SECRET")
		}
		c.OwnerID, err = strconv.ParseInt(getenv("TELEGRAM_OWNER_ID"), 10, 64)
		if err != nil || c.OwnerID <= 0 || c.OwnerID > 9007199254740991 {
			return Config{}, errors.New("TELEGRAM_OWNER_ID must be a positive safe integer")
		}
		c.ManagementChatID, err = strconv.ParseInt(getenv("TELEGRAM_MANAGEMENT_CHAT_ID"), 10, 64)
		if err != nil || c.ManagementChatID >= 0 || c.ManagementChatID < -9007199254740991 {
			return Config{}, errors.New("TELEGRAM_MANAGEMENT_CHAT_ID must be a negative safe integer")
		}
		bot, token, ok := strings.Cut(getenv("TELEGRAM_MASTER_TOKEN"), ":")
		c.MasterBotID, err = strconv.ParseInt(bot, 10, 64)
		if !ok || token == "" || err != nil || c.MasterBotID <= 0 || c.MasterBotID > 9007199254740991 {
			return Config{}, errors.New("TELEGRAM_MASTER_TOKEN must identify the master bot")
		}
		if !native && (c.OpenWASession == "" || len(c.WebhookSecret) < 32) {
			return Config{}, errors.New("ingress requires OPENWA_SESSION_ID and a 32-character OPENWA_WEBHOOK_SECRET")
		}
	}
	return c, nil
}
