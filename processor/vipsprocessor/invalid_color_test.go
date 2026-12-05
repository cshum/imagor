package vipsprocessor

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cshum/imagor"
	"github.com/stretchr/testify/assert"
)

// A color: source that is not a colour skips the loader, so there is no image
// to decode. It must be refused, not crash the process.
func TestInvalidColorImageIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []Option
		path    string
	}{
		{"name", nil, "/unsafe/400x400/color:hello"},
		{"short hex", nil, "/unsafe/400x400/color:12345"},
		{"trailing path", nil, "/unsafe/400x400/color:ff8800/testdata/photo.jpg"},
		{"fit-in", nil, "/unsafe/fit-in/400x400/color:hello"},
		{"no size", nil, "/unsafe/color:hello"},
		{"preview", nil, "/unsafe/400x400/filters:preview()/color:hello"},
		{"meta", nil, "/unsafe/meta/400x400/color:hello"},
		{"nested path", nil, "/unsafe/400x400/path:200x200/color:hello"},
		{"unlimited", []Option{WithUnlimited(true)}, "/unsafe/400x400/color:hello"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := imagor.New(imagor.WithUnsafe(true), imagor.WithProcessors(NewProcessor(tc.options...)))
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}
