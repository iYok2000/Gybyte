// Package config loads runtime configuration from environment variables.
package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env      string
	HTTPAddr string

	DatabaseURL string

	RedisAddr     string
	RedisPassword string
	RedisDB       int

	// 32-byte keys, base64 encoded in env.
	DataEncryptionKey []byte // AES-256-GCM for channel secrets and sender names
	PIIHashKey        []byte // HMAC-SHA256 for sender-name alias keys

	SessionCookieName string
	SessionTTL        time.Duration
	CookieSecure      bool
	AllowedOrigins    []string

	LineAPIBase       string
	LineDataAPIBase   string
	LineTokenTTL      time.Duration
	WebhookMaxBytes   int64
	ContentMaxBytes   int64
	HTTPClientTimeout time.Duration

	EasySlipBaseURL string
	EasySlipAPIKey  string

	S3Endpoint  string
	S3Region    string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3UseSSL    bool

	// LINE Reply API quota (rules effective 1 Feb 2027).
	ReplyMonthlyLimit     int
	ReplyGroupMultiplier  int
	ReplyDegradeThreshold float64
	ReplyMaxTokenAge      time.Duration
	QuotaTimezone         *time.Location

	// Matching.
	MatchGrace          time.Duration
	MatchTextLookback   time.Duration
	MatchFollowupWindow time.Duration
	TextContextTTL      time.Duration
	MaxAdvanceMonths    int

	WorkerConcurrency int
	BankPendingRetry  time.Duration
	BankPendingTries  int
}

func Load() (*Config, error) {
	var errs []string
	fail := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }

	c := &Config{
		Env:               str("APP_ENV", "development"),
		HTTPAddr:          str("HTTP_ADDR", ":8080"),
		DatabaseURL:       str("DATABASE_URL", ""),
		RedisAddr:         str("REDIS_ADDR", "localhost:6379"),
		RedisPassword:     str("REDIS_PASSWORD", ""),
		SessionCookieName: str("SESSION_COOKIE_NAME", "gb_session"),
		LineAPIBase:       strings.TrimRight(str("LINE_API_BASE", "https://api.line.me"), "/"),
		LineDataAPIBase:   strings.TrimRight(str("LINE_DATA_API_BASE", "https://api-data.line.me"), "/"),
		EasySlipBaseURL:   strings.TrimRight(str("EASYSLIP_BASE_URL", "https://api.easyslip.com"), "/"),
		EasySlipAPIKey:    str("EASYSLIP_API_KEY", ""),
		S3Endpoint:        str("S3_ENDPOINT", ""),
		S3Region:          str("S3_REGION", "auto"),
		S3Bucket:          str("S3_BUCKET", "gybyte-slips"),
		S3AccessKey:       str("S3_ACCESS_KEY", ""),
		S3SecretKey:       str("S3_SECRET_KEY", ""),
	}

	var err error
	if c.RedisDB, err = integer("REDIS_DB", 0); err != nil {
		fail("%v", err)
	}
	if c.DataEncryptionKey, err = key32("DATA_ENCRYPTION_KEY"); err != nil {
		fail("%v", err)
	}
	if c.PIIHashKey, err = key32("PII_HASH_KEY"); err != nil {
		fail("%v", err)
	}
	if c.SessionTTL, err = duration("SESSION_TTL", 7*24*time.Hour); err != nil {
		fail("%v", err)
	}
	if c.CookieSecure, err = boolean("COOKIE_SECURE", c.Env == "production"); err != nil {
		fail("%v", err)
	}
	c.AllowedOrigins = list("ALLOWED_ORIGINS", "http://localhost:3000")
	if c.LineTokenTTL, err = duration("LINE_TOKEN_CACHE_TTL", 12*time.Minute); err != nil {
		fail("%v", err)
	}
	if c.WebhookMaxBytes, err = int64v("WEBHOOK_MAX_BODY_BYTES", 1<<20); err != nil {
		fail("%v", err)
	}
	if c.ContentMaxBytes, err = int64v("LINE_CONTENT_MAX_BYTES", 10<<20); err != nil {
		fail("%v", err)
	}
	if c.HTTPClientTimeout, err = duration("HTTP_CLIENT_TIMEOUT", 15*time.Second); err != nil {
		fail("%v", err)
	}
	if c.S3UseSSL, err = boolean("S3_USE_SSL", true); err != nil {
		fail("%v", err)
	}
	if c.ReplyMonthlyLimit, err = integer("REPLY_MONTHLY_LIMIT", 25000); err != nil {
		fail("%v", err)
	}
	if c.ReplyGroupMultiplier, err = integer("REPLY_GROUP_MULTIPLIER", 1); err != nil || c.ReplyGroupMultiplier < 1 {
		fail("REPLY_GROUP_MULTIPLIER must be an integer >= 1")
	}
	if c.ReplyDegradeThreshold, err = float("REPLY_DEGRADE_THRESHOLD", 0.80); err != nil ||
		c.ReplyDegradeThreshold <= 0 || c.ReplyDegradeThreshold > 1 {
		fail("REPLY_DEGRADE_THRESHOLD must be in (0, 1]")
	}
	if c.ReplyMaxTokenAge, err = seconds("REPLY_MAX_TOKEN_AGE_SECONDS", 50); err != nil {
		fail("%v", err)
	}
	tz := str("QUOTA_TIMEZONE", "Asia/Bangkok")
	if c.QuotaTimezone, err = time.LoadLocation(tz); err != nil {
		fail("QUOTA_TIMEZONE: %v", err)
	}
	if c.MatchGrace, err = seconds("MATCH_GRACE_SECONDS", 20); err != nil {
		fail("%v", err)
	}
	if c.MatchGrace >= c.ReplyMaxTokenAge {
		fail("MATCH_GRACE_SECONDS must be lower than REPLY_MAX_TOKEN_AGE_SECONDS")
	}
	if c.MatchTextLookback, err = seconds("MATCH_TEXT_LOOKBACK_SECONDS", 120); err != nil {
		fail("%v", err)
	}
	if c.MatchFollowupWindow, err = seconds("MATCH_FOLLOWUP_WINDOW_SECONDS", 300); err != nil {
		fail("%v", err)
	}
	if c.TextContextTTL, err = duration("TEXT_CONTEXT_TTL", 10*time.Minute); err != nil {
		fail("%v", err)
	}
	if c.MaxAdvanceMonths, err = integer("MAX_ADVANCE_MONTHS", 12); err != nil {
		fail("%v", err)
	}
	if c.WorkerConcurrency, err = integer("WORKER_CONCURRENCY", 10); err != nil {
		fail("%v", err)
	}
	if c.BankPendingRetry, err = duration("BANK_PENDING_RETRY_DELAY", 3*time.Minute); err != nil {
		fail("%v", err)
	}
	if c.BankPendingTries, err = integer("BANK_PENDING_MAX_TRIES", 3); err != nil {
		fail("%v", err)
	}

	if c.DatabaseURL == "" {
		fail("DATABASE_URL is required")
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("config: %s", strings.Join(errs, "; "))
	}
	return c, nil
}

func str(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func list(k, def string) []string {
	var out []string
	for _, p := range strings.Split(str(k, def), ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, strings.TrimRight(p, "/"))
		}
	}
	return out
}

func integer(k string, def int) (int, error) {
	v := str(k, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return n, nil
}

func int64v(k string, def int64) (int64, error) {
	v := str(k, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return n, nil
}

func float(k string, def float64) (float64, error) {
	v := str(k, "")
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return f, nil
}

func boolean(k string, def bool) (bool, error) {
	v := str(k, "")
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %w", k, err)
	}
	return b, nil
}

func duration(k string, def time.Duration) (time.Duration, error) {
	v := str(k, "")
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return d, nil
}

func seconds(k string, def int) (time.Duration, error) {
	n, err := integer(k, def)
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, fmt.Errorf("%s must be >= 0", k)
	}
	return time.Duration(n) * time.Second, nil
}

func key32(k string) ([]byte, error) {
	v := str(k, "")
	if v == "" {
		return nil, fmt.Errorf("%s is required (32 random bytes, base64)", k)
	}
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid base64: %w", k, err)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("%s must decode to 32 bytes, got %d", k, len(b))
	}
	return b, nil
}
