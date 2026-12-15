package config

import (
	"errors"
	"strconv"
	"time"

	"github.com/veryshyjelly/bifrost/internal/providers"
)

// Runtime is loaded only for explicit dispatch. Diagnostic serve retains its
// independent opt-in ingress configuration and requires no provider secrets.
type Runtime struct {
	Config
	OpenWAURL, OpenWAKey, TelegramURL, CloudURL, MasterToken, Callback string
	TelegramCallback                                                   string
	MediaRoot, TelegramRoot, Python, Chromium                          string
	MaxBytes                                                           int64
	HistoryLimit                                                       int
	DeliveryInterval                                                   time.Duration
	NoSandbox                                                          bool
}

func (Runtime) String() string   { return "runtime configuration (private)" }
func (Runtime) GoString() string { return "config.Runtime{private}" }

// LoadRuntime validates dispatch settings on top of Load. It reads through the
// supplied environment lookup without starting providers or background workers.
func LoadRuntime(getenv func(string) string) (Runtime, error) {
	return loadRuntime(getenv, false)
}

// NativeRuntime is for isolated composition, not a fallback for run.
type NativeRuntime struct {
	Runtime
	DeviceURL, ExpectedPhone string
}

func LoadNativeRuntime(getenv func(string) string) (NativeRuntime, error) {
	for _, name := range []string{"OPENWA_API_KEY", "OPENWA_URL", "OPENWA_SESSION_ID", "OPENWA_WEBHOOK_SECRET"} {
		if getenv(name) != "" {
			return NativeRuntime{}, errors.New("native runtime refuses OpenWA settings")
		}
	}
	c, err := loadRuntime(getenv, true)
	if err != nil {
		return NativeRuntime{}, err
	}
	n := NativeRuntime{Runtime: c, DeviceURL: getenv("BIFROST_DEVICE_DATABASE_URL"), ExpectedPhone: getenv("BIFROST_EXPECTED_PHONE")}
	if n.DeviceURL == "" || n.DeviceURL == c.DatabaseURL || n.ExpectedPhone == "" || c.EncryptionKey == [32]byte{} {
		return NativeRuntime{}, errors.New("native runtime requires a separate device database, expected phone and nonzero key")
	}
	return n, nil
}

func loadRuntime(getenv func(string) string, native bool) (Runtime, error) {
	base, err := load(func(k string) string {
		if k == "BRIDGE_INGRESS_ENABLED" {
			return "true"
		}
		return getenv(k)
	}, native)
	if err != nil {
		return Runtime{}, err
	}
	if base.AccountID == "" {
		return Runtime{}, errors.New("runtime requires the permanent BIFROST_ACCOUNT_ID")
	}
	value := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := Runtime{Config: base, TelegramURL: value("TELEGRAM_API_URL", "http://telegram-api:8081"), CloudURL: value("TELEGRAM_CLOUD_URL", "https://api.telegram.org"), MasterToken: getenv("TELEGRAM_MASTER_TOKEN"), Callback: value("BRIDGE_CALLBACK_URL", "http://bifrost:3210"), MediaRoot: value("BRIDGE_MEDIA", "./media"), TelegramRoot: value("TELEGRAM_DATA_ROOT", "/telegram-data"), Python: getenv("STICKER_PYTHON"), Chromium: getenv("STICKER_CHROMIUM"), MaxBytes: 100 << 20, HistoryLimit: 20, DeliveryInterval: 1100 * time.Millisecond}
	c.TelegramCallback = value("TELEGRAM_CALLBACK_URL", c.Callback)
	if !native {
		c.OpenWAURL = value("OPENWA_URL", "http://openwa:2785")
		c.OpenWAKey = getenv("OPENWA_API_KEY")
		if !providers.ValidURL(c.OpenWAURL) {
			return Runtime{}, errors.New("runtime provider or callback URL is invalid")
		}
		if c.OpenWAKey == "" {
			return Runtime{}, errors.New("runtime requires OPENWA_API_KEY")
		}
	}
	for _, url := range []string{c.TelegramURL, c.CloudURL, c.Callback, c.TelegramCallback} {
		if !providers.ValidURL(url) {
			return Runtime{}, errors.New("runtime provider or callback URL is invalid")
		}
	}
	if raw := getenv("MAX_MEDIA_BYTES"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1024 || n > 1<<53-1 {
			return Runtime{}, errors.New("MAX_MEDIA_BYTES must be a positive safe byte budget")
		}
		c.MaxBytes = n
	}
	if raw := getenv("HISTORY_LIMIT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 2000 {
			return Runtime{}, errors.New("HISTORY_LIMIT must be between 0 and 2000")
		}
		c.HistoryLimit = n
	}
	if raw := getenv("DELIVERY_INTERVAL_MS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 100 {
			return Runtime{}, errors.New("DELIVERY_INTERVAL_MS must be at least 100")
		}
		c.DeliveryInterval = time.Duration(n) * time.Millisecond
	}
	if raw := getenv("STICKER_CHROMIUM_NO_SANDBOX"); raw != "" {
		c.NoSandbox, err = strconv.ParseBool(raw)
		if err != nil {
			return Runtime{}, errors.New("STICKER_CHROMIUM_NO_SANDBOX must be boolean")
		}
	}
	return c, nil
}
