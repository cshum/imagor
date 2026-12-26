---
description: Extract image format, resolution and Exif metadata via the /meta endpoint, and compute BlurHash, ThumbHash and average color.
keywords:
  - imagor metadata
  - imagor exif
  - imagor meta endpoint
  - imagor blurhash
  - imagor thumbhash
---

# Metadata and Exif

## Metadata Endpoint

imagor provides a metadata endpoint that extracts information such as image format, resolution and Exif metadata.
Under the hood, it tries to retrieve data just enough to extract the header, without reading and processing the whole image in memory.

To use the metadata endpoint, add `/meta` right after the URL signature hash before the image operations. Example:

```
http://localhost:8000/unsafe/meta/fit-in/50x50/raw.githubusercontent.com/cshum/imagor/master/testdata/Canon_40D.jpg
```

```jsonc
{
  "format": "jpeg",
  "content_type": "image/jpeg",
  "width": 50,
  "height": 34,
  "orientation": 1,
  "pages": 1,
  "bands": 3,
  "exif": {
    "ApertureValue": "368640/65536",
    "ColorSpace": 1,
    "ComponentsConfiguration": "Y Cb Cr -",
    "Compression": 6,
    "DateTime": "2008:07:31 10:38:11",
    "ISOSpeedRatings": 100,
    "Make": "Canon",
    "MeteringMode": 5,
    "Model": "Canon EOS 40D",
    //...
  }
}
```

### Filter Report

`filters` reports what the processor did with each filter in the URL, so you can see which filters applied and which were skipped. The field is always present, empty when there is nothing to report, so a client can tell this release from one that predates it.

```
http://localhost:8000/unsafe/meta/200x200/filters:blur(5):rotate()/raw.githubusercontent.com/cshum/imagor/master/testdata/Canon_40D.jpg
```

```jsonc
{
  // ...
  "filters": [
    { "name": "blur", "processed": true },
    { "name": "rotate", "processed": false }
  ]
}
```

- **`processed: true`** — the filter applied.
- **`processed: false`** — the filter was recognised but left the image unchanged. `blur()` with no sigma is one such case.
- **Absent** — the filter did not run: the name is not handled here, or it is disabled, or `vips-max-filter-ops` dropped it. Compare with the filters in your URL to spot a typo.

A filter can repeat, and each occurrence gets its own entry in URL order, so the same name can report different results.

`image()` loads its argument as an image and processes it in its own right, so the filters inside it are reported under it rather than beside it. They ran on other pixels, and a nested path can nest again.

```jsonc
{
  "filters": [
    {
      "name": "image",
      "processed": true,
      "filters": [ { "name": "blur", "processed": true } ]
    },
    { "name": "quality", "processed": true }
  ]
}
```

## Params Endpoint

Prepending `/params` to the existing endpoint returns the endpoint attributes in JSON form, useful for previewing the endpoint parameters. Example:
```bash
curl 'http://localhost:8000/params/g5bMqZvxaQK65qFPaP1qlJOTuLM=/fit-in/500x400/0x20/filters:fill(white)/raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png'
```

## Metadata Filters

These filters add computed values to the metadata response. They require the full image to be downloaded and decoded.

### `blurhash(x,y)`

Computes a [BlurHash](https://blurha.sh) string for the image. `x` and `y` are the horizontal and vertical component counts (between 1 and 9). Higher values produce more detail at the cost of a longer hash string.

```
http://localhost:8000/unsafe/meta/filters:blurhash(4,3)/raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png
```

```jsonc
{
  // ...
  "blurhash": "LGF5]+Yk^6#M@-5c,1J5@[or[Q6."
}
```

### `thumbhash()`

Computes a [ThumbHash](https://evanw.github.io/thumbhash/) string for the image, returned as a base64-encoded string. ThumbHash produces better color reproduction and supports transparency, and requires no configuration parameters.

```
http://localhost:8000/unsafe/meta/filters:thumbhash()/raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png
```

```jsonc
{
  // ...
  "thumbhash": "3OcRJYB4d3h/iIeHeEh3eIhw+j3A"
}
```

### `avgcolor()`

Computes the average color of the image as an `average_color` object with `r`, `g`, and `b` integer fields (0–255).

For images with an alpha channel, transparent pixels will be filled with black. If you'd like to control the fill color, you can use `avgcolor()` in conjunction with the `background_color()` filter.

```
http://localhost:8000/unsafe/meta/filters:avgcolor()/raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png
```

```jsonc
{
  // ...
  "average_color": { "r": 99, "g": 172, "b": 229 }
}
```

## Custom Metadata Annotators

Go plugins can extend `/meta` with custom fields by implementing `imagor.MetadataAnnotator`. Each annotator registers the filter name returned by `Name()` and runs only when a `/meta` URL includes that filter.

```go
type MetadataAnnotator interface {
	Startup(ctx context.Context) error
	Name() string
	Annotate(ctx context.Context, imagePath string, blob *imagor.Blob, args string) (any, error)
	Shutdown(ctx context.Context) error
}
```

`Name()` must return a non-empty string with no whitespace, control characters, or `:()/,` delimiters. Each name must be unique and must not collide with any built-in filter. The processor validates all registered annotator names during `Startup` and returns an error on any conflict.

Wire an annotator into `imagor.New` with `imagor.WithMetadataAnnotator` or `imagor.WithMetadataAnnotators`. Pass `imagor.WithProcessors` before those options so the processor exists when they run:

```go
app := imagor.New(
	imagor.WithProcessors(vipsprocessor.NewProcessor()),
	imagor.WithMetadataAnnotator(myOCRAnnotator),
)
```

`Annotate` receives the processed image as an 8-bit sRGB or sRGBA `imagor.BlobTypeMemory` blob after resize, crop, and image filters. Call `blob.Memory()` to read the raw pixel buffer, width, height, and band count. For animated images, imagor exports frame 0. The pixel buffer returned by `blob.Memory()` is shared across all annotators in a single `/meta` request, so treat it as read-only. If your annotator caches results, include the processed dimensions, transforms, and `args` in the cache key rather than keying on `imagePath` alone.

Request the annotator through `/meta` with a matching filter name:

```text
http://localhost:8000/unsafe/meta/filters:ocr()/raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png
```

When `Annotate` returns a non-nil value, imagor stores it under `annotations[Name()]`:

```jsonc
{
  // ...
  "annotations": {
    "ocr": { "text": "hello world" }
  },
  "filters": [
    { "name": "ocr", "processed": true }
  ]
}
```

Returning `(nil, nil)` does not write a value to `annotations`, preserves any earlier value on repeated occurrences, and marks that entry in `filters` as `"processed": false`. Returning a non-nil error fails the `/meta` request and preserves `imagor.Error` status codes and context timeouts. You can disable any annotator filter with `-vips-disable-filters` or `vipsprocessor.WithDisableFilters`. When `-vips-max-filter-ops` or `vipsprocessor.WithMaxFilterOps` is set, it also caps the number of annotator invocations per `/meta` request and omits dropped occurrences from `filters`.
