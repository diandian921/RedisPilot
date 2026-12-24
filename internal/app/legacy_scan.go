package app

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/redis/go-redis/v9"
)

var errLegacyScan = errors.New("scan unverified: Redis 4/5 requires INFO server and INFO cluster to confirm standalone mode")
var legacyVersion = regexp.MustCompile(`^[45]\.[0-9]+\.[0-9]+$`)

// Match the server's error for the explicit HELLO 2 request only. ACL,
// transport and protocol failures must never authorize an INFO fallback.
func unknownHello(err error) bool {
	var serverErr redis.Error
	if !errors.As(err, &serverErr) {
		return false
	}
	msg := strings.TrimSpace(serverErr.Error())
	// Some Redis 4 endpoints omit the argument list entirely.
	return strings.EqualFold(msg, "ERR unknown command 'hello'") ||
		strings.EqualFold(msg, "ERR unknown command `hello`, with args beginning with: `2`,") ||
		strings.EqualFold(msg, "ERR unknown command 'hello', with args beginning with: '2',")
}

func infoField(body, field string) string {
	var result string
	found := false
	for line := range strings.SplitSeq(body, "\n") {
		k, v, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		if !strings.EqualFold(strings.TrimSpace(k), field) {
			continue
		}
		if found || !ok || k != field {
			return ""
		}
		found = true
		result = v
	}
	return result
}

// gate:function legacy-scan
func requireLegacyStandalone(ctx context.Context, conn *redis.Conn) error {
	server, err := conn.Info(ctx, "server").Result()
	if err != nil || !legacyVersion.MatchString(infoField(server, "redis_version")) || infoField(server, "redis_mode") != "standalone" {
		return errLegacyScan
	}
	cluster, err := conn.Info(ctx, "cluster").Result()
	if err != nil || infoField(cluster, "cluster_enabled") != "0" {
		return errLegacyScan
	}
	return nil
}
