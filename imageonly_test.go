package imagor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cshum/imagor/imagorpath"
	"github.com/stretchr/testify/assert"
)

const svgFile = `<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"></svg>`

var nonImages = map[string]string{
	"json":                   `{"name":"a file that is not an image"}`,
	"json array":             `[{"name":"a file that is not an image"}]`,
	"csv":                    "name,email,phone\nfoo,foo@example.com,123\n",
	"number table":           "3 2\n10 20 30\n40 50 60\n",
	"text like a bmp":        "BMW sales report: name,email,phone\nfoo bar baz\n",
	"text like a gif":        "GIF89a is how this plain text file happens to start\n",
	"short text":             "foo",
	"pdf":                    "%PDF-1.4\n%\xE2\xE3\xCF\xD3\n1 0 obj\n<</Type/Catalog>>\nendobj\n",
	"xml listing":            `<?xml version="1.0" encoding="UTF-8"?><Files><File>a.jpg</File></Files>`,
	"html":                   "<!DOCTYPE html><html><body>an svg <svg></svg></body></html>",
	"zip":                    "PK\x03\x04\x14\x00\x00\x00\x08\x00" + strings.Repeat("\x01", 40),
	"mp4":                    "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom" + strings.Repeat("\x00", 40),
	"unknown binary content": strings.Repeat("\x01\x02\x00", 40),
}

// newImageOnlyApp has one source file and a processor that renders whatever it is given
func newImageOnlyApp(content, contentType string, options ...Option) *Imagor {
	return New(append([]Option{
		WithUnsafe(true),
		WithImageOnly(true),
		WithLoaders(loaderFunc(func(r *http.Request, image string) (*Blob, error) {
			if image != "file" {
				return nil, ErrNotFound
			}
			blob := NewBlobFromBytes([]byte(content))
			if contentType != "" {
				blob.SetContentType(contentType)
			}
			return blob, nil
		})),
		WithProcessors(processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
			if p.Width == 1 { // stands for a watermark() of the source file
				if _, err := load("file"); err != nil {
					return nil, err
				}
			}
			return NewBlobFromBytes([]byte("rendered")), nil
		})),
	}, options...)...)
}

func getPath(app *Imagor, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.com/unsafe/"+path, nil))
	return w
}

func TestImageOnlyRejectsNonImages(t *testing.T) {
	for name, content := range nonImages {
		// the source claiming to be an image must not matter
		for _, contentType := range []string{"", "image/png"} {
			t.Run(name+" "+contentType, func(t *testing.T) {
				store := newMapStore()
				app := newImageOnlyApp(content, contentType, WithStorages(store))
				w := getPath(app, "filters:raw()/file")
				assert.Equal(t, 406, w.Code)
				assert.Equal(t, jsonStr(ErrUnsupportedFormat), w.Body.String())
				assert.Empty(t, store.SaveCnt, "a rejected file must not be copied to the storage")

				app = newImageOnlyApp(content, contentType)
				app.Processors = nil
				assert.Equal(t, 406, getPath(app, "file").Code, "no processor")
			})
		}
	}
}

// libvips turns these into pictures, so they have to be stopped before the processor
func TestImageOnlyRejectsRenderableNonImages(t *testing.T) {
	for _, name := range []string{"pdf", "number table", "json", "csv"} {
		t.Run(name, func(t *testing.T) {
			app := newImageOnlyApp(nonImages[name], "image/png")
			assert.Equal(t, 406, getPath(app, "file").Code)
			assert.Equal(t, 406, getPath(app, "meta/file").Code)
		})
		t.Run(name+" as watermark", func(t *testing.T) {
			app := newImageOnlyApp(nonImages[name], "")
			ctx := context.Background()
			photo := NewBlobFromMemory([]byte{1, 2, 3}, 1, 1, 3)
			_, err := app.ServeBlob(ctx, photo, imagorpath.Params{})
			assert.NoError(t, err)
			_, err = app.ServeBlob(ctx, photo, imagorpath.Params{Width: 1})
			assert.Equal(t, ErrUnsupportedFormat, err)
		})
	}
}

func TestImageOnlyServesImages(t *testing.T) {
	for _, file := range []string{
		"demo1.jpg", "gopher.png", "dancing-banana.gif", "demo3.webp", "gopher-front.avif",
		"gopher-front.heif", "gopher.tiff", "gopher.jp2", "jxl-isobmff.jxl", "lena_gray.bmp", "test.svg",
	} {
		// object storages often store a generic type
		for _, contentType := range []string{"", "binary/octet-stream"} {
			t.Run(file+" "+contentType, func(t *testing.T) {
				buf, err := os.ReadFile("testdata/" + file)
				assert.NoError(t, err)
				app := newImageOnlyApp(string(buf), contentType)
				w := getPath(app, "filters:raw()/file")
				assert.Equal(t, 200, w.Code)
				assert.Equal(t, len(buf), w.Body.Len())
				assert.Equal(t, "rendered", getPath(app, "file").Body.String())
			})
		}
	}
}

func TestImageOnlyLeavesUnknownFormatsToProcessor(t *testing.T) {
	for name, content := range map[string]string{
		"heif brand BlobType does not know": "\x00\x00\x00\x18ftypheix\x00\x00\x00\x00mif1heix" + strings.Repeat("\x00", 40),
		"svg after a long comment":          "<!-- " + strings.Repeat("licence ", 100) + "-->" + svgFile,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, 200, getPath(newImageOnlyApp(content, ""), "file").Code)
		})
	}
}

func TestImageOnlyResultStorage(t *testing.T) {
	png, err := os.ReadFile("testdata/gopher.png")
	assert.NoError(t, err)
	store := newMapStore()
	store.Map["other.json"] = NewBlobFromBytes([]byte(nonImages["json"]))
	store.Map["saved.png"] = NewBlobFromBytes(png)
	store.Map["meta/saved.png"] = NewBlobFromBytes([]byte(`{"format":"png","width":1,"height":1}`))
	app := newImageOnlyApp("", "", WithResultStorages(store))

	assert.Equal(t, 404, getPath(app, "other.json").Code, "a file imagor did not save there")
	assert.Equal(t, 200, getPath(app, "saved.png").Code)
	assert.Equal(t, 200, getPath(app, "meta/saved.png").Code)
}

func TestImageOnlyOff(t *testing.T) {
	app := newImageOnlyApp(nonImages["json"], "", WithImageOnly(false))
	w := getPath(app, "filters:raw()/file")
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, nonImages["json"], w.Body.String())
}

func TestImageOnlyRawOnError(t *testing.T) {
	png, err := os.ReadFile("testdata/gopher.png")
	assert.NoError(t, err)
	fail := processorFunc(func(ctx context.Context, blob *Blob, p imagorpath.Params, load LoadFunc) (*Blob, error) {
		return blob, ErrUnsupportedFormat
	})
	for _, tt := range []struct{ name, content, body string }{
		{"zip", nonImages["zip"], jsonStr(ErrUnsupportedFormat)},
		{"image", string(png), string(png)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newImageOnlyApp(tt.content, "", WithResponseRawOnError(true))
			app.Processors = []Processor{fail}
			w := getPath(app, "file")
			assert.Equal(t, 406, w.Code)
			assert.Equal(t, tt.body, w.Body.String())
		})
	}
}
