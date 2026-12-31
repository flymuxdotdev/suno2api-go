package data

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Redis modes.
const (
	redisStandalone = "standalone"
	redisSentinel   = "sentinel"
	redisCluster    = "cluster"
)

// newRedis connects in the configured mode and pings, so a wrong address or
// password fails at startup. All three clients share redis.UniversalClient;
// code that uses it must stay cluster-safe: a MULTI transaction (or a
// multi-key command) may only touch keys in one hash slot, while plain
// pipelines may span slots.
func newRedis(ctx context.Context, c *conf.Data_Redis) (redis.UniversalClient, error) {
	var tlsConfig *tls.Config
	if c.GetTls() {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	dial, read, write := duration(c.GetDialTimeout(), 5*time.Second), duration(c.GetReadTimeout(), 0), duration(c.GetWriteTimeout(), 0)
	addrs := splitAddrs(c.GetAddrs())

	var rdb redis.UniversalClient
	switch mode := c.GetMode(); mode {
	case redisStandalone, "":
		if c.GetAddr() == "" && len(addrs) == 0 && c.GetMasterName() == "" {
			return nil, nil
		}
		if c.GetAddr() == "" {
			return nil, fmt.Errorf("data: redis.addr is required in standalone mode")
		}
		rdb = redis.NewClient(&redis.Options{
			Network: c.GetNetwork(), Addr: c.GetAddr(),
			Username: c.GetUsername(), Password: c.GetPassword(), DB: int(c.GetDb()),
			TLSConfig: tlsConfig, DialTimeout: dial, ReadTimeout: read, WriteTimeout: write,
		})
	case redisSentinel:
		if len(addrs) == 0 || c.GetMasterName() == "" {
			return nil, fmt.Errorf("data: redis.addrs (the sentinels) and redis.master_name are required in sentinel mode")
		}
		rdb = redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName: c.GetMasterName(), SentinelAddrs: addrs,
			SentinelUsername: c.GetSentinelUsername(), SentinelPassword: c.GetSentinelPassword(),
			Username: c.GetUsername(), Password: c.GetPassword(), DB: int(c.GetDb()),
			TLSConfig: tlsConfig, DialTimeout: dial, ReadTimeout: read, WriteTimeout: write,
		})
	case redisCluster:
		if len(addrs) == 0 {
			return nil, fmt.Errorf("data: redis.addrs (some cluster nodes) are required in cluster mode")
		}
		if c.GetDb() != 0 {
			return nil, fmt.Errorf("data: redis.db must be 0 in cluster mode")
		}
		rdb = redis.NewClusterClient(&redis.ClusterOptions{
			Addrs:    addrs,
			Username: c.GetUsername(), Password: c.GetPassword(),
			TLSConfig: tlsConfig, DialTimeout: dial, ReadTimeout: read, WriteTimeout: write,
		})
	default:
		return nil, fmt.Errorf("data: redis.mode must be standalone, sentinel or cluster, not %q", mode)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		rdb.Close()
		return nil, fmt.Errorf("data: connect to redis (%s): %w", modeName(c.GetMode()), err)
	}
	return rdb, nil
}

// splitAddrs flattens entries that are comma-separated lists and drops
// empty ones (an unset ${REDIS_ADDRS:} placeholder).
func splitAddrs(entries []string) []string {
	var out []string
	for _, e := range entries {
		for _, a := range strings.Split(e, ",") {
			if a = strings.TrimSpace(a); a != "" {
				out = append(out, a)
			}
		}
	}
	return out
}

func modeName(mode string) string {
	if mode == "" {
		return redisStandalone
	}
	return mode
}

func duration(d *durationpb.Duration, def time.Duration) time.Duration {
	if d == nil {
		return def
	}
	return d.AsDuration()
}

// redisKey joins parts into a key, e.g. redisKey("session", hash) →
// "session:<hash>". Every Redis key is built here, so names stay consistent.
func redisKey(parts ...string) string {
	return strings.Join(parts, ":")
}

// releaseLockScript deletes KEYS[1] only when its value still matches the
// caller's owner token, so a holder whose lease expired cannot clear a newer
// holder's lock.
var releaseLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	return redis.call('DEL', KEYS[1])
end
return 0
`)

// scanKeys calls fn for every key matching pattern. A cluster is scanned
// node by node (SCAN only sees the node it runs on); fn gets the client of
// the node holding the key.
func scanKeys(ctx context.Context, rdb redis.UniversalClient, pattern string, fn func(client redis.Cmdable, key string) error) error {
	scan := func(ctx context.Context, client *redis.Client) error {
		iter := client.Scan(ctx, 0, pattern, 500).Iterator()
		for iter.Next(ctx) {
			if err := fn(client, iter.Val()); err != nil {
				return err
			}
		}
		return iter.Err()
	}
	if cluster, ok := rdb.(*redis.ClusterClient); ok {
		return cluster.ForEachMaster(ctx, scan)
	}
	if client, ok := rdb.(*redis.Client); ok {
		return scan(ctx, client)
	}
	return fmt.Errorf("data: cannot scan with %T", rdb)
}
