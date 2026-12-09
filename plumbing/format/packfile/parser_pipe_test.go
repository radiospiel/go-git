package packfile_test

import (
	"io"
	"os"
	"testing"

	fixtures "github.com/go-git/go-git-fixtures/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/packfile"
	"github.com/go-git/go-git/v6/storage/memory"
)

func TestUpdateObjectStorageFromSourceThatCannotSeek(t *testing.T) {
	t.Parallel()

	f := fixtures.Basic().ByTag("packfile").One()
	pf, err := f.Packfile()
	require.NoError(t, err)
	data, err := io.ReadAll(pf)
	require.NoError(t, err)

	// A pipe is an os.File, which implements io.Seeker, and fails every Seek.
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer pr.Close()
	go func() {
		_, _ = pw.Write(data)
		_ = pw.Close()
	}()

	s := memory.NewStorage()
	require.NoError(t, packfile.UpdateObjectStorage(s, pr))

	iter, err := s.IterEncodedObjects(plumbing.AnyObject)
	require.NoError(t, err)
	var n int
	require.NoError(t, iter.ForEach(func(plumbing.EncodedObject) error {
		n++
		return nil
	}))
	assert.Equal(t, 31, n)
}
