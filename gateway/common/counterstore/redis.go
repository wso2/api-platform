/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

// Package counterstore is the shared counter store in Redis (or Valkey), used by the
// policy engines and the gateway-controllers that share it.
package counterstore

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// DefaultRetention is how long a counter is kept after its last add when the
// configuration gives none.
const DefaultRetention = 40 * 24 * time.Hour

// AppliedReportTTL is how long a ReportID is remembered so a resent report is not
// applied twice. Engines resend within seconds.
const AppliedReportTTL = 10 * time.Minute

// Config is [counters.redis]: the Redis (or Valkey) every gateway that should see the
// same totals shares.
type Config struct {
	Enabled     bool          `koanf:"enabled"`
	Address     string        `koanf:"address"` // host:port
	Username    string        `koanf:"username"`
	Password    string        `koanf:"password"`
	DB          int           `koanf:"db"`
	KeyPrefix   string        `koanf:"key_prefix"`
	TLS         bool          `koanf:"tls"`
	DialTimeout time.Duration `koanf:"dial_timeout"`
	// Retry is the reconnect while Redis cannot be reached; counting goes on in memory.
	Retry RetryConfig `koanf:"retry_config"`
}

// DefaultConfig is [counters.redis] as it is unless configured: not used. Every gateway
// process takes its defaults from here, so they agree on the keys.
func DefaultConfig() Config {
	return Config{
		Address:     "localhost:6379",
		KeyPrefix:   "{apip}:",
		DialTimeout: 5 * time.Second,
		Retry:       RetryConfig{InitialDuration: time.Second, ProgressionFactor: 2, MaxDuration: 30 * time.Second},
	}
}

// ValidateSettings checks [counters] retention and [counters.redis].
func ValidateSettings(retention time.Duration, c Config) error {
	// Redis expiries are whole seconds: under a second would delete counters at once.
	if retention < 0 || (retention > 0 && retention < time.Second) {
		return fmt.Errorf("counters.retention must be 0 (40 days) or at least 1s, got %s", retention)
	}
	if c.Enabled && strings.TrimSpace(c.Address) == "" {
		return fmt.Errorf("counters.redis.address is required when counters.redis.enabled is true")
	}
	if !c.Enabled {
		return nil
	}
	r := c.Retry
	if r.InitialDuration <= 0 {
		return fmt.Errorf("counters.redis.retry_config.initial_duration must be positive, got: %s", r.InitialDuration)
	}
	if r.ProgressionFactor < 1 {
		return fmt.Errorf("counters.redis.retry_config.progression_factor must be at least 1, got: %g", r.ProgressionFactor)
	}
	if r.MaxDuration < r.InitialDuration {
		return fmt.Errorf("counters.redis.retry_config.max_duration (%s) must be at least counters.redis.retry_config.initial_duration (%s)", r.MaxDuration, r.InitialDuration)
	}
	return nil
}

// RetryConfig controls reconnecting to Redis after it cannot be reached, at start or
// later. The wait before each attempt starts at InitialDuration and is multiplied by
// ProgressionFactor after every attempt, up to MaxDuration; attempts go on until Redis is
// back.
type RetryConfig struct {
	InitialDuration   time.Duration `koanf:"initial_duration"`   // Wait before the first attempt (default: 1s)
	ProgressionFactor float64       `koanf:"progression_factor"` // Factor the wait is multiplied by after each attempt; 1 = constant (default: 2)
	MaxDuration       time.Duration `koanf:"max_duration"`       // Longest wait between attempts (default: 30s)
}

// syncScript applies a report once, notes the counters it changed and reads totals, in one
// round trip.
//
// KEYS[1] is the report marker, KEYS[2] the set of changed counters, KEYS[3..n+2] the
// counters added to and KEYS[n+3..] the counters read. ARGV[1] is the retention in
// seconds, ARGV[2] the marker's lifetime in seconds, ARGV[3] the number of adds n and
// ARGV[4..] their deltas.
var syncScript = redis.NewScript(`
local n = tonumber(ARGV[3])
if n > 0 and redis.call('SET', KEYS[1], '1', 'NX', 'EX', tonumber(ARGV[2])) then
  for i = 1, n do
    redis.call('INCRBYFLOAT', KEYS[2 + i], ARGV[3 + i])
    redis.call('EXPIRE', KEYS[2 + i], tonumber(ARGV[1]))
    redis.call('SADD', KEYS[2], KEYS[2 + i])
  end
  redis.call('EXPIRE', KEYS[2], tonumber(ARGV[1]))
end
local out = {}
for j = n + 3, #KEYS do
  out[#out + 1] = redis.call('GET', KEYS[j]) or '0'
end
return out
`)

// Redis is a Store in Redis (or Valkey), shared by every gateway using it. Under the key
// prefix: "<counter key text>" holds a counter, "changed" the counters added to since they
// were last sent on, and "report:<id>" marks an applied report.
//
// The braces of the default prefix are a cluster hash tag, so a report's keys share one
// slot and the script runs on one node.
type Redis struct {
	backend   Backend
	prefix    string
	retention time.Duration
}

// Backend is the few Redis operations the store makes, so tests can use an in-memory
// stand-in (storetest) instead of a Redis server.
type Backend interface {
	// Sync runs syncScript with keys and args and returns its result.
	Sync(ctx context.Context, keys []string, args []any) ([]string, error)
	// Scan returns every key matching the SCAN pattern.
	Scan(ctx context.Context, pattern string) ([]string, error)
	MGet(ctx context.Context, keys ...string) ([]any, error)
	Unlink(ctx context.Context, keys ...string) error
	// SAdd adds members to the set at key and sets how long it is kept.
	SAdd(ctx context.Context, key string, ttl time.Duration, members ...string) error
	// SRem removes members from the set at key.
	SRem(ctx context.Context, key string, members ...string) error
	// SetScan returns the members of the set at key matching the pattern.
	SetScan(ctx context.Context, key, pattern string) ([]string, error)
	// Get returns the value at key, and whether there is one.
	Get(ctx context.Context, key string) (string, bool, error)
	// DeleteIf deletes key while it holds value.
	DeleteIf(ctx context.Context, key, value string) error
	// Lease, Sender and Take run leaseScript, senderScript and takeScript.
	Lease(ctx context.Context, key, holder string, ttl time.Duration) (bool, error)
	Sender(ctx context.Context, key, newSource string) ([]string, error)
	Take(ctx context.Context, keys []string, args []any) (bool, error)
	Ping(ctx context.Context) error
	Close() error
}

// goRedis is the backend on a Redis (or Valkey) server.
type goRedis struct{ client *redis.Client }

func (g goRedis) Sync(ctx context.Context, keys []string, args []any) ([]string, error) {
	return syncScript.Run(ctx, g.client, keys, args...).StringSlice()
}

func (g goRedis) Scan(ctx context.Context, pattern string) ([]string, error) {
	var keys []string
	iter := g.client.Scan(ctx, 0, pattern, scanCount).Iterator()
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	return keys, iter.Err()
}

func (g goRedis) MGet(ctx context.Context, keys ...string) ([]any, error) {
	return g.client.MGet(ctx, keys...).Result()
}

func (g goRedis) Unlink(ctx context.Context, keys ...string) error {
	return g.client.Unlink(ctx, keys...).Err()
}

func (g goRedis) SRem(ctx context.Context, key string, members ...string) error {
	return g.client.SRem(ctx, key, anys(members)...).Err()
}

// anys is members as the client's variadic arguments take them.
func anys(members []string) []any {
	values := make([]any, len(members))
	for i, m := range members {
		values[i] = m
	}
	return values
}

func (g goRedis) Ping(ctx context.Context) error { return g.client.Ping(ctx).Err() }

func (g goRedis) Close() error { return g.client.Close() }

// redisLog routes the Redis client's own messages (dial retries, pool errors) through
// the structured logger at debug level: the failover store already logs what an operator
// needs (Redis unreachable, back again) as JSON, and the client's plain-text lines would
// otherwise break the JSON log.
type redisLog struct{}

func (redisLog) Printf(ctx context.Context, format string, v ...interface{}) {
	slog.DebugContext(ctx, "redis client", slog.String("message", fmt.Sprintf(format, v...)))
}

var setRedisLog sync.Once

// NewRedis connects to Redis.
func NewRedis(cfg Config, retention time.Duration) (*Redis, error) {
	if retention <= 0 {
		retention = DefaultRetention
	}
	opts := &redis.Options{
		Addr:        cfg.Address,
		Username:    cfg.Username,
		Password:    cfg.Password,
		DB:          cfg.DB,
		DialTimeout: cfg.DialTimeout,
	}
	if cfg.TLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	setRedisLog.Do(func() { redis.SetLogger(redisLog{}) })
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), cfg.DialTimeout+time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connecting to the counter store at %s: %w", cfg.Address, err)
	}
	return newRedisWithClient(client, cfg.KeyPrefix, retention), nil
}

func newRedisWithClient(client *redis.Client, prefix string, retention time.Duration) *Redis {
	return NewRedisWithBackend(goRedis{client: client}, prefix, retention)
}

// NewRedisWithBackend returns a store on backend.
func NewRedisWithBackend(backend Backend, prefix string, retention time.Duration) *Redis {
	return &Redis{backend: backend, prefix: prefix, retention: retention}
}

// Key is the Redis key of a counter.
func (r *Redis) Key(k counterproto.Key) string {
	return r.prefix + k.Text()
}

// ChangedKey is the Redis key of the set of changed counters (their Redis keys).
func (r *Redis) ChangedKey() string {
	return r.prefix + "changed"
}

// Sync applies adds once per (source, reportID) and returns the totals of keys.
func (r *Redis) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	marker := r.prefix + "report:" + source + "/" + reportID
	scriptKeys := make([]string, 0, 2+len(adds)+len(keys))
	scriptKeys = append(scriptKeys, marker, r.ChangedKey())
	args := make([]any, 0, 3+len(adds))
	args = append(args, int64(r.retention.Seconds()), int64(AppliedReportTTL.Seconds()), len(adds))
	for _, add := range adds {
		scriptKeys = append(scriptKeys, r.Key(add.Key))
		args = append(args, strconv.FormatFloat(add.Delta, 'f', -1, 64))
	}
	for _, k := range keys {
		scriptKeys = append(scriptKeys, r.Key(k))
	}
	raw, err := r.backend.Sync(ctx, scriptKeys, args)
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	if len(raw) != len(keys) {
		return nil, fmt.Errorf("counter store returned %d totals for %d keys", len(raw), len(keys))
	}
	totals := make([]counterproto.Total, len(keys))
	for i, k := range keys {
		total, err := strconv.ParseFloat(raw[i], 64)
		if err != nil {
			return nil, fmt.Errorf("counter store: total of %v is %q: %w", k, raw[i], err)
		}
		totals[i] = counterproto.Total{Key: k, Total: total}
	}
	return totals, nil
}

// scanCount is how many keys one SCAN step looks at.
const scanCount = 500

// globEscaper keeps a key part from acting as a SCAN pattern.
var globEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`)

// keysWithPrefix returns the Redis keys of namespace's counters whose ID starts with
// idPrefix.
func (r *Redis) keysWithPrefix(ctx context.Context, namespace, idPrefix string) ([]string, error) {
	pattern := globEscaper.Replace(r.prefix+counterproto.TextPrefix(namespace, idPrefix)) + "*"
	keys, err := r.backend.Scan(ctx, pattern)
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	return keys, nil
}

// parseKey reads a counter back from its Redis key.
func (r *Redis) parseKey(redisKey string) (counterproto.Key, bool) {
	rest, ok := strings.CutPrefix(redisKey, r.prefix)
	if !ok {
		return counterproto.Key{}, false
	}
	return counterproto.ParseKey(rest)
}

// Totals returns the matching counters.
func (r *Redis) Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	keys, err := r.keysWithPrefix(ctx, namespace, idPrefix)
	if err != nil {
		return nil, err
	}
	totals, _, err := r.read(ctx, keys)
	return totals, err
}

// read returns the counters at the Redis keys, and the keys holding none, as expired ones
// do.
func (r *Redis) read(ctx context.Context, keys []string) (totals []counterproto.Total, gone []string, err error) {
	for len(keys) > 0 {
		n := min(len(keys), scanCount)
		values, err := r.backend.MGet(ctx, keys[:n]...)
		if err != nil {
			return nil, nil, fmt.Errorf("counter store: %w", err)
		}
		for i, redisKey := range keys[:n] {
			key, ok := r.parseKey(redisKey)
			raw, isString := values[i].(string)
			if !isString {
				gone = append(gone, redisKey)
				continue
			}
			total, err := strconv.ParseFloat(raw, 64)
			if !ok || err != nil {
				continue // not a counter
			}
			totals = append(totals, counterproto.Total{Key: key, Total: total})
		}
		keys = keys[n:]
	}
	return totals, gone, nil
}

// Delete removes the matching counters.
func (r *Redis) Delete(ctx context.Context, namespace, idPrefix string) error {
	keys, err := r.keysWithPrefix(ctx, namespace, idPrefix)
	if err != nil {
		return err
	}
	for len(keys) > 0 {
		n := min(len(keys), scanCount)
		if err := r.backend.Unlink(ctx, keys[:n]...); err != nil {
			return fmt.Errorf("counter store: %w", err)
		}
		if err := r.backend.SRem(ctx, r.ChangedKey(), keys[:n]...); err != nil {
			return fmt.Errorf("counter store: %w", err)
		}
		keys = keys[n:]
	}
	return nil
}

// Ping checks Redis answers.
func (r *Redis) Ping(ctx context.Context) error { return r.backend.Ping(ctx) }

// Close closes the connection.
func (r *Redis) Close() error { return r.backend.Close() }
