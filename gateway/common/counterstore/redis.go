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
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// DefaultRetention is how long a counter is kept after its last add.
const DefaultRetention = 40 * 24 * time.Hour

// DefaultChangedRetention is how long the list of changed counters is kept without a
// gateway-controller reading it. The counters themselves stay.
const DefaultChangedRetention = time.Hour

// dialTimeout bounds connecting to Redis.
const dialTimeout = 5 * time.Second

// DefaultRetry is the wait between attempts to reach Redis again.
var DefaultRetry = RetryConfig{InitialDuration: time.Second, ProgressionFactor: 2, MaxDuration: 30 * time.Second}

// AppliedReportTTL is how long a ReportID is remembered so a resent report is not
// applied twice. Engines resend within seconds.
const AppliedReportTTL = 10 * time.Minute

// Config is [redis]: the Redis (or Valkey) every gateway that should see the
// same totals shares.
type Config struct {
	Enabled   bool      `koanf:"enabled"`
	Address   string    `koanf:"address"` // host:port
	Username  string    `koanf:"username"`
	Password  string    `koanf:"password"`
	DB        int       `koanf:"db"`
	KeyPrefix string    `koanf:"key_prefix"`
	TLS       TLSConfig `koanf:"tls"`
}

// TLSConfig is [redis.tls]: the settings of the rate-limit policies' Redis
// ([policy_configurations.ratelimit_v1.redis.tls]). The others are not read while Enabled
// is false.
type TLSConfig struct {
	Enabled            bool   `koanf:"enabled"`
	CAFile             string `koanf:"ca_file"`     // PEM CA bundle; empty = system trust store
	ServerName         string `koanf:"server_name"` // empty = host of Address
	InsecureSkipVerify bool   `koanf:"insecure_skip_verify"`
	CertFile           string `koanf:"cert_file"` // client certificate for mTLS; set together with KeyFile
	KeyFile            string `koanf:"key_file"`  // client private key for mTLS; set together with CertFile
}

// clientConfig returns the TLS configuration of the connection, nil without TLS. It reads
// the files, so ValidateSettings finds a wrong path, a CA file without a certificate or a
// certificate and key that do not match when the gateway starts.
func (c TLSConfig) clientConfig() (*tls.Config, error) {
	if !c.Enabled {
		return nil, nil
	}
	config := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         c.ServerName,
		InsecureSkipVerify: c.InsecureSkipVerify, // #nosec G402 -- off by default; opt-in warns on connecting
	}
	if c.CAFile != "" {
		caPEM, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, fmt.Errorf("reading redis.tls.ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("redis.tls.ca_file %q contains no valid PEM certificates", c.CAFile)
		}
		config.RootCAs = pool
	}
	if c.CertFile != "" || c.KeyFile != "" {
		if c.CertFile == "" || c.KeyFile == "" {
			return nil, errors.New("redis.tls.cert_file and redis.tls.key_file must be set together")
		}
		pair, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("loading redis.tls.cert_file and redis.tls.key_file: %w", err)
		}
		config.Certificates = []tls.Certificate{pair}
	}
	return config, nil
}

// DefaultConfig is [redis] as it is unless configured: not used. Every gateway
// process takes its defaults from here, so they agree on the keys.
func DefaultConfig() Config {
	return Config{Address: "localhost:6379", KeyPrefix: "{apip}:"}
}

// ValidateSettings checks [redis].
func ValidateSettings(c Config) error {
	if c.Enabled && strings.TrimSpace(c.Address) == "" {
		return fmt.Errorf("redis.address is required when redis.enabled is true")
	}
	if c.Enabled {
		if _, err := c.TLS.clientConfig(); err != nil {
			return err
		}
	}
	return nil
}

// RetryConfig controls reconnecting to Redis after it cannot be reached, at start or
// later. The wait before each attempt starts at InitialDuration and is multiplied by
// ProgressionFactor after every attempt, up to MaxDuration; attempts go on until Redis is
// back.
type RetryConfig struct {
	InitialDuration   time.Duration // Wait before the first attempt
	ProgressionFactor float64       // Factor the wait is multiplied by after each attempt; 1 = constant
	MaxDuration       time.Duration // Longest wait between attempts
}

// A counter is one field of a hash: a hash holds the counters of one budget usage in one
// period, or of one combination of cost values in one month.
const (
	spendHash = "budget"
	costHash  = "cost"

	spendFieldSpent           = "spent"
	spendFieldUnpriced        = "unpriced"
	costFieldUSD              = "cost"
	costFieldMissingPrice     = "missing"
	costFieldUsageUnavailable = "unavailable"
	// sourceField is the ID a cost hash is given when it is made (see cost.go).
	sourceField = "id"
)

// fields says which hash and field the counters of a namespace are (the namespaces of
// common/budgetspend). Any other namespace has hashes of its own name, with one field.
var fields = map[string]struct{ hash, field string }{
	"budget":                 {spendHash, spendFieldSpent},
	"budget-unpriced":        {spendHash, spendFieldUnpriced},
	"cost":                   {costHash, costFieldUSD},
	"cost-missing-price":     {costHash, costFieldMissingPrice},
	"cost-usage-unavailable": {costHash, costFieldUsageUnavailable},
}

func fieldOf(namespace string) (hash, field string) {
	if f, ok := fields[namespace]; ok {
		return f.hash, f.field
	}
	return namespace, "value"
}

// syncScript applies a report once, notes the hashes it changed and reads totals, in one
// round trip.
//
// KEYS[1] is the report marker, KEYS[2] the set of changed hashes, KEYS[3..n+2] the hashes
// added to and KEYS[n+3..] the hashes read. ARGV[1] is the retention in seconds, ARGV[2]
// the marker's lifetime in seconds and ARGV[3] the number of adds n. Then come, for each
// add, its field, its delta and the ID to give the hash if this makes it ("" for none: a
// hash made before hashes had one keeps having none), and for each read its field. The last argument is how long a new list of changed hashes is kept,
// in seconds.
var syncScript = redis.NewScript(`
local n = tonumber(ARGV[3])
if n > 0 and redis.call('SET', KEYS[1], '1', 'NX', 'EX', tonumber(ARGV[2])) then
  for i = 1, n do
    local key = KEYS[2 + i]
    local made = redis.call('EXISTS', key) == 0
    redis.call('HINCRBYFLOAT', key, ARGV[3 * i + 1], ARGV[3 * i + 2])
    if made and ARGV[3 * i + 3] ~= '' then
      redis.call('HSET', key, 'id', ARGV[3 * i + 3])
    end
    redis.call('EXPIRE', key, tonumber(ARGV[1]))
    redis.call('SADD', KEYS[2], key)
  end
  -- Only a new list gets an expiry here: it is the controller reading it that renews it.
  if redis.call('TTL', KEYS[2]) < 0 then
    redis.call('EXPIRE', KEYS[2], tonumber(ARGV[#ARGV]))
  end
end
local out = {}
for j = n + 3, #KEYS do
  out[#out + 1] = redis.call('HGET', KEYS[j], ARGV[3 * n + 1 + j - n]) or '0'
end
return out
`)

// Redis is a Store in Redis (or Valkey), shared by every gateway using it. Under the key
// prefix: "budget:<usage>:<period start>" and "cost:<values>:<month>" are the hashes the
// counters are in, "changed" holds the hashes added to since they were last sent on, and
// "report:<id>" marks an applied report.
//
// The braces of the default prefix are a cluster hash tag, so a report's keys share one
// slot and the script runs on one node.
type Redis struct {
	backend   Backend
	prefix    string
	retention time.Duration
	// changedFor is how long the list of changed hashes is kept without being read.
	changedFor time.Duration
}

// Backend is the few Redis operations the store makes, so tests can use an in-memory
// stand-in (storetest) instead of a Redis server.
type Backend interface {
	// Sync runs syncScript with keys and args and returns its result.
	Sync(ctx context.Context, keys []string, args []any) ([]string, error)
	// Scan returns every key matching the SCAN pattern.
	Scan(ctx context.Context, pattern string) ([]string, error)
	// HGetAll returns the fields of the hash at each key; none for a key that is gone.
	HGetAll(ctx context.Context, keys []string) ([]map[string]string, error)
	// SAdd adds members to the set at key and sets how long it is kept.
	SAdd(ctx context.Context, key string, ttl time.Duration, members ...string) error
	// SRem removes members from the set at key.
	SRem(ctx context.Context, key string, members ...string) error
	// Expire sets how long the key is kept; nothing for a key that does not exist.
	Expire(ctx context.Context, key string, ttl time.Duration) error
	// SetScan returns the members of the set at key matching the pattern.
	SetScan(ctx context.Context, key, pattern string) ([]string, error)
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

func (g goRedis) HGetAll(ctx context.Context, keys []string) ([]map[string]string, error) {
	cmds := make([]*redis.MapStringStringCmd, len(keys))
	if _, err := g.client.Pipelined(ctx, func(p redis.Pipeliner) error {
		for i, key := range keys {
			cmds[i] = p.HGetAll(ctx, key)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]map[string]string, len(keys))
	for i, cmd := range cmds {
		out[i] = cmd.Val()
	}
	return out, nil
}

func (g goRedis) SetScan(ctx context.Context, key, pattern string) ([]string, error) {
	var members []string
	iter := g.client.SScan(ctx, key, 0, pattern, scanCount).Iterator()
	for iter.Next(ctx) {
		members = append(members, iter.Val())
	}
	return members, iter.Err()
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

func (g goRedis) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return g.client.Expire(ctx, key, ttl).Err()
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
	tlsConfig, err := cfg.TLS.clientConfig()
	if err != nil {
		return nil, err
	}
	opts := &redis.Options{
		Addr:        cfg.Address,
		Username:    cfg.Username,
		Password:    cfg.Password,
		DB:          cfg.DB,
		DialTimeout: dialTimeout,
		TLSConfig:   tlsConfig,
	}
	setRedisLog.Do(func() { redis.SetLogger(redisLog{}) })
	client := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout+time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connecting to the counter store at %s: %w", cfg.Address, err)
	}
	if tlsConfig != nil && tlsConfig.InsecureSkipVerify {
		slog.Warn("redis.tls.insecure_skip_verify is on: the Redis server's certificate is not verified. Use it for testing only.",
			slog.String("address", cfg.Address))
	}
	noteKeyPrefix(cfg.KeyPrefix)
	return newRedisWithClient(client, cfg.KeyPrefix, retention), nil
}

// defaultPrefixNotice makes noteKeyPrefix log once per process: the controller opens the
// store again each time it reconnects.
var defaultPrefixNotice sync.Once

// noteKeyPrefix says, once, that the key prefix is still the default. Counters are named
// without the organization, so gateways of different organizations that share one Redis and
// one prefix add their spend together.
func noteKeyPrefix(prefix string) {
	if prefix != DefaultConfig().KeyPrefix {
		return
	}
	defaultPrefixNotice.Do(func() {
		slog.Warn("redis.key_prefix is the default. Give each organization its own key_prefix if "+
			"organizations share this Redis: counters of the same name are added together",
			slog.String("key_prefix", prefix))
	})
}

func newRedisWithClient(client *redis.Client, prefix string, retention time.Duration) *Redis {
	return NewRedisWithBackend(goRedis{client: client}, prefix, retention)
}

// NewRedisWithBackend returns a store on backend.
func NewRedisWithBackend(backend Backend, prefix string, retention time.Duration) *Redis {
	return &Redis{backend: backend, prefix: prefix, retention: retention, changedFor: DefaultChangedRetention}
}

// Key is the Redis key of the hash a counter is in.
func (r *Redis) Key(k counterproto.Key) string {
	name, _ := fieldOf(k.Namespace)
	return r.hashKey(name, k.ID, k.Window)
}

func (r *Redis) hashKey(name, id string, window int64) string {
	return r.prefix + counterproto.Key{Namespace: name, ID: id, Window: window}.Text()
}

// ChangedKey is the Redis key of the set of changed hashes (their Redis keys).
func (r *Redis) ChangedKey() string {
	return r.prefix + "changed"
}

// Sync applies adds once per (source, reportID) and returns the totals of keys.
func (r *Redis) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	marker := r.prefix + "report:" + source + "/" + reportID
	scriptKeys := make([]string, 0, 2+len(adds)+len(keys))
	scriptKeys = append(scriptKeys, marker, r.ChangedKey())
	args := make([]any, 0, 3+3*len(adds)+len(keys))
	args = append(args, int64(r.retention.Seconds()), int64(AppliedReportTTL.Seconds()), len(adds))
	newID := "" // one is enough: a total is told apart by its hash and its ID
	for _, add := range adds {
		name, field := fieldOf(add.Key.Namespace)
		id := ""
		if name == costHash || name == spendHash {
			if newID == "" {
				newID = rand.Text()
			}
			id = newID
		}
		scriptKeys = append(scriptKeys, r.Key(add.Key))
		args = append(args, field, strconv.FormatFloat(add.Delta, 'f', -1, 64), id)
	}
	for _, k := range keys {
		_, field := fieldOf(k.Namespace)
		scriptKeys = append(scriptKeys, r.Key(k))
		args = append(args, field)
	}
	args = append(args, int64(r.changedFor.Seconds()))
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
			return nil, fmt.Errorf("counter store: a total in namespace %q is not a number", k.Namespace)
		}
		totals[i] = counterproto.Total{Key: k, Total: total}
	}
	return totals, nil
}

// scanCount is how many keys one SCAN step looks at.
const scanCount = 500

// globEscaper keeps a key part from acting as a SCAN pattern.
var globEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`)

// pattern matches the hashes of name whose ID starts with idPrefix.
func (r *Redis) pattern(name, idPrefix string) string {
	return globEscaper.Replace(r.prefix+counterproto.TextPrefix(name, idPrefix)) + "*"
}

// parseKey reads a hash's name, ID and window back from its Redis key.
func (r *Redis) parseKey(redisKey string) (counterproto.Key, bool) {
	rest, ok := strings.CutPrefix(redisKey, r.prefix)
	if !ok {
		return counterproto.Key{}, false
	}
	return counterproto.ParseKey(rest)
}

// read returns the hashes at the Redis keys, leaving out those that are gone.
func (r *Redis) read(ctx context.Context, keys []string) ([]hash, error) {
	var hashes []hash
	for len(keys) > 0 {
		n := min(len(keys), scanCount)
		values, err := r.backend.HGetAll(ctx, keys[:n])
		if err != nil {
			return nil, fmt.Errorf("counter store: %w", err)
		}
		for i, redisKey := range keys[:n] {
			if key, ok := r.parseKey(redisKey); ok && len(values[i]) > 0 {
				hashes = append(hashes, hash{key: key, fields: values[i]})
			}
		}
		keys = keys[n:]
	}
	return hashes, nil
}

// keysOf returns the Redis keys of the hashes holding namespace's counters whose ID starts
// with idPrefix, and the field they are.
func (r *Redis) keysOf(ctx context.Context, namespace, idPrefix string) ([]string, string, error) {
	name, field := fieldOf(namespace)
	keys, err := r.backend.Scan(ctx, r.pattern(name, idPrefix))
	if err != nil {
		return nil, "", fmt.Errorf("counter store: %w", err)
	}
	return keys, field, nil
}

// Totals returns the matching counters.
func (r *Redis) Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	keys, field, err := r.keysOf(ctx, namespace, idPrefix)
	if err != nil {
		return nil, err
	}
	hashes, err := r.read(ctx, keys)
	if err != nil {
		return nil, err
	}
	var totals []counterproto.Total
	for _, h := range hashes {
		total, err := strconv.ParseFloat(h.fields[field], 64)
		if err != nil {
			continue // the hash has no such counter
		}
		totals = append(totals, counterproto.Total{
			Key: counterproto.Key{Namespace: namespace, ID: h.key.ID, Window: h.key.Window}, Total: total,
		})
	}
	return totals, nil
}

// Ping checks Redis answers.
func (r *Redis) Ping(ctx context.Context) error { return r.backend.Ping(ctx) }

// Close closes the connection.
func (r *Redis) Close() error { return r.backend.Close() }
