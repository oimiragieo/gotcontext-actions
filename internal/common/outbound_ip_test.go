package common

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreferredIP(t *testing.T) {
	v6 := outboundAddress{net.ParseIP("2001:db8::1"), net.Interface{Name: "eth1"}}
	v4 := outboundAddress{net.ParseIP("192.0.2.1"), net.Interface{Name: "eth0"}}
	require.Nil(t, preferredIP(nil))
	require.Equal(t, v6.IP, preferredIP([]outboundAddress{v6}))
	require.Equal(t, v4.IP, preferredIP([]outboundAddress{v6, v4}))
}
