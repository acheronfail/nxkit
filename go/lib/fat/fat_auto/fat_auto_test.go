package fat_auto_test

import (
	"testing"

	"github.com/acheronfail/nxkit/lib/fat/backend/file"
	"github.com/acheronfail/nxkit/lib/fat/fat_auto"
	"github.com/acheronfail/nxkit/lib/fat/testdata"
	"github.com/stretchr/testify/require"
)

func TestOpen(t *testing.T) {
	backend, err := file.OpenFromPath(testdata.GetFatDiskImagePath(), true)
	require.NoError(t, err)

	fs, err := fat_auto.Open(backend, 0)
	require.NoError(t, err)
	defer fs.Close()
	require.Equal(t, testdata.TestFatType, fs.GetType())
}
