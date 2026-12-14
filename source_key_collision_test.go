package imagor_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumparan/imagor"
	"github.com/kumparan/imagor/loader/httploader"
	"github.com/kumparan/imagor/storage/filestorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A source URL whose dot segments fold onto another URL must not be stored
// under that URL's key, or one host's bytes are served for the other.
func TestSourceDotSegmentsDoNotShareStorageKey(t *testing.T) {
	var legitHits int
	legit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legitHits++
		_, _ = w.Write([]byte("LEGIT"))
	}))
	defer legit.Close()
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("EVIL"))
	}))
	defer evil.Close()

	app := imagor.New(
		imagor.WithLoaders(httploader.New()),
		imagor.WithStorages(filestorage.New(t.TempDir())),
		imagor.WithResultStorages(filestorage.New(t.TempDir())),
		imagor.WithUnsafe(true),
	)
	srv := httptest.NewServer(app)
	defer srv.Close()

	get := func(image string) (int, string) {
		res, err := http.Get(srv.URL + "/unsafe/" + image)
		require.NoError(t, err)
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		time.Sleep(50 * time.Millisecond) // storage save is asynchronous
		return res.StatusCode, string(body)
	}

	legitHost := strings.TrimPrefix(legit.URL, "http://")
	dotted := evil.URL + "/../../http:/" + legitHost + "/x.jpg"
	clean := legit.URL + "/x.jpg"

	code, body := get(dotted)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "EVIL", body)

	code, body = get(clean)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "LEGIT", body)
	assert.Equal(t, 1, legitHits)

	// the dotted URL is not cached either, so evil is asked again
	code, body = get("fit-in/" + dotted)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "EVIL", body)
	code, body = get("fit-in/" + clean)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "LEGIT", body)
}
