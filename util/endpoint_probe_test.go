package util

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEndpointProbePublicAddressPolicy(t *testing.T) {
	require.NoError(t, requirePublicProbeAddress("tcp", "192.0.2.10:443", nil))
	require.NoError(t, requirePublicProbeAddress("tcp", "[2001:db8::10]:443", nil))
	require.Error(t, requirePublicProbeAddress("tcp", "10.0.0.10:443", nil))
	require.Error(t, requirePublicProbeAddress("tcp", "not-an-ip:443", nil))
}
