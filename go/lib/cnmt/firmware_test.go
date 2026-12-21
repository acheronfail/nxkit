package cnmt

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequiredSystemVersion(t *testing.T) {
	data := make([]byte, 0x38)
	data[14] = 0x18
	binary.LittleEndian.PutUint32(data[0x28:], 0x5c600000)
	for _, kind := range []byte{0x80, 0x81, 0x82, 0x83, 0x84} {
		data[12] = kind
		m, err := Parse(data)
		require.NoError(t, err)
		if kind == 0x80 || kind == 0x81 {
			require.Equal(t, "23.6.0", m.RequiredSystemVersion.String())
		} else {
			require.Zero(t, m.RequiredSystemVersion)
		}
	}
	data[12], data[14] = 0x81, 8
	m, err := Parse(data)
	require.NoError(t, err)
	require.Zero(t, m.RequiredSystemVersion)
	v, ok := ParseSystemVersion("23.5.11")
	require.True(t, ok)
	require.Equal(t, SystemVersion(0x5c5b0000), v)
	require.Equal(t, "23.5.11", v.String())
	for _, bad := range []string{"", "23.5", "23.5.-1", "23.5.0x", "23.5.16", "23.64.0", "64.0.0"} {
		_, ok := ParseSystemVersion(bad)
		require.False(t, ok, bad)
	}
}
