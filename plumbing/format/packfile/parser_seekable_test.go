package packfile

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/go-git/go-git/v6/plumbing"
)

// resolvedObserver records the objects the parser resolved.
type resolvedObserver struct {
	resolved []plumbing.Hash
}

func (o *resolvedObserver) OnHeader(uint32) error { return nil }

func (o *resolvedObserver) OnInflatedObjectHeader(plumbing.ObjectType, int64, int64) error {
	return nil
}

func (o *resolvedObserver) OnInflatedObjectContent(h plumbing.Hash, _ int64, _ uint32, _ []byte) error {
	o.resolved = append(o.resolved, h)
	return nil
}

func (o *resolvedObserver) OnFooter(plumbing.Hash) error { return nil }

func TestParserScannerHoldsDeltasOnlyOfSourcesThatCannotSeek(t *testing.T) {
	t.Parallel()

	base := []byte("base")
	target := []byte("target")
	pack, _ := buildTestPack(t,
		testPackObject{typ: plumbing.BlobObject, content: base},
		testPackObject{
			typ:       plumbing.REFDeltaObject,
			content:   buildDelta(len(base), len(target), insertOp(target)),
			reference: testObjectHash(plumbing.BlobObject, base),
		},
	)

	tests := []struct {
		name     string
		source   func() io.Reader
		wantHeld bool
	}{
		{
			name:   "source that seeks",
			source: func() io.Reader { return bytes.NewReader(pack) },
		},
		{
			name:     "source that cannot seek",
			source:   func() io.Reader { return io.MultiReader(bytes.NewReader(pack)) },
			wantHeld: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			scanner := NewParser(tc.source()).scanner
			var deltas int
			for scanner.Scan() {
				if scanner.Data().Section != ObjectSection {
					continue
				}
				oh := scanner.Data().Value().(ObjectHeader)
				if oh.Type.IsDelta() {
					deltas++
					assert.Equal(t, tc.wantHeld, oh.content != nil)
				}
			}
			require.NoError(t, scanner.Error())
			assert.Equal(t, 1, deltas)

			// Held or not, the delta is resolved.
			observer := &resolvedObserver{}
			_, err := NewParser(tc.source(), WithScannerObservers(observer)).Parse()
			require.NoError(t, err)
			assert.Contains(t, observer.resolved, testObjectHash(plumbing.BlobObject, target))
		})
	}
}
