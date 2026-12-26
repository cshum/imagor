package imagor

import (
	"context"
	"testing"

	"github.com/cshum/imagor/imagorpath"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMetadataAnnotator struct {
	name string
}

func (s *stubMetadataAnnotator) Startup(_ context.Context) error  { return nil }
func (s *stubMetadataAnnotator) Name() string                     { return s.name }
func (s *stubMetadataAnnotator) Shutdown(_ context.Context) error { return nil }
func (s *stubMetadataAnnotator) Annotate(_ context.Context, _ string, _ *Blob, _ string) (any, error) {
	return nil, nil
}

type annotatorCapableProcessor struct {
	annotators []MetadataAnnotator
}

func (p *annotatorCapableProcessor) Startup(_ context.Context) error  { return nil }
func (p *annotatorCapableProcessor) Shutdown(_ context.Context) error { return nil }
func (p *annotatorCapableProcessor) Process(_ context.Context, b *Blob, _ imagorpath.Params, _ LoadFunc) (*Blob, error) {
	return b, nil
}
func (p *annotatorCapableProcessor) AddMetadataAnnotator(a MetadataAnnotator) {
	p.annotators = append(p.annotators, a)
}

type plainProcessor struct{}

func (p *plainProcessor) Startup(_ context.Context) error  { return nil }
func (p *plainProcessor) Shutdown(_ context.Context) error { return nil }
func (p *plainProcessor) Process(_ context.Context, b *Blob, _ imagorpath.Params, _ LoadFunc) (*Blob, error) {
	return b, nil
}

func TestWithMetadataAnnotator(t *testing.T) {
	t.Run("wires into every MetadataAnnotatorAdder processor", func(t *testing.T) {
		p1 := &annotatorCapableProcessor{}
		p2 := &plainProcessor{}
		p3 := &annotatorCapableProcessor{}
		a := &stubMetadataAnnotator{name: "ocr"}

		New(
			WithProcessors(p1, p2, p3),
			WithMetadataAnnotator(a),
		)

		require.Len(t, p1.annotators, 1)
		assert.Equal(t, a, p1.annotators[0])
		require.Len(t, p3.annotators, 1)
		assert.Equal(t, a, p3.annotators[0])
	})

	t.Run("nil annotator is a no-op", func(t *testing.T) {
		p := &annotatorCapableProcessor{}
		New(
			WithProcessors(p),
			WithMetadataAnnotator(nil),
		)
		assert.Empty(t, p.annotators)
	})
}

func TestWithMetadataAnnotators(t *testing.T) {
	t.Run("wires multiple annotators and skips nil entries", func(t *testing.T) {
		p1 := &annotatorCapableProcessor{}
		p2 := &plainProcessor{}
		p3 := &annotatorCapableProcessor{}
		a1 := &stubMetadataAnnotator{name: "ocr"}
		a2 := &stubMetadataAnnotator{name: "embedding"}

		New(
			WithProcessors(p1, p2, p3),
			WithMetadataAnnotators(nil, a1, nil, a2, nil),
		)

		require.Equal(t, []MetadataAnnotator{a1, a2}, p1.annotators)
		require.Equal(t, []MetadataAnnotator{a1, a2}, p3.annotators)
	})
}
