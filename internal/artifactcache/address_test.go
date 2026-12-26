package artifactcache

import (
	"net"
	"net/url"
	"strconv"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func TestIPv6CacheURL(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	require.NoError(t, probe.Close())
	h, err := StartHandler(t.TempDir(), "", "::1", 0, log.StandardLogger())
	require.NoError(t, err)
	defer h.Close()
	u, err := url.Parse(h.ExternalURL())
	require.NoError(t, err)
	require.Equal(t, "::1", u.Hostname())
	require.Equal(t, strconv.Itoa(h.GetActualPort()), u.Port())
}
