---
description: Extends imagor with ONNX Runtime face and object detection for smart crop, privacy redaction, and region metadata.
keywords:
  - imagorvision
  - imagor face detection
  - imagor object detection
  - imagor onnx
  - imagor smart crop
  - imagor privacy redaction
  - imagor meta detected regions
---

# imagorvision

[![Test Status](https://github.com/cshum/imagorvision/workflows/test/badge.svg)](https://github.com/cshum/imagorvision/actions/workflows/test.yml)
[![Docker Hub](https://img.shields.io/badge/docker-shumc/imagorvision-blue.svg)](https://hub.docker.com/r/shumc/imagorvision/) <iframe src="https://ghbtns.com/github-btn.html?user=cshum&repo=imagorvision&type=star&count=true" frameBorder="0" scrolling="0" width="110" height="20" title="Star cshum/imagorvision on GitHub"></iframe>

`imagorvision` adds ONNX Runtime face and object detection to imagor. It includes an embedded YuNet face detector enabled by default for smart cropping and privacy redaction, and loads external ONNX object detection models (YOLOX, YOLOv8, YOLOv9, YOLO11, YOLO12, YOLOv5, YOLOv10, RT-DETR, and D-FINE).

- **Face and object smart crop.** Detected faces and objects replace libvips attention heuristics as the smart crop anchor.
- **Privacy redaction.** Blur, pixelate, or fill detected regions with `redact()` and `redact_oval()`.
- **Bring your own ONNX model.** Mount any supported YOLO, RT-DETR, or D-FINE `.onnx` file without rebuilding the image.
- **Metadata API.** Inspect detected bounding boxes, scores, and class names through imagor `/meta`.
- **Self-hosted.** Inference runs locally on CPU through ONNX Runtime with no third-party API calls.

`imagorvision` implements the imagor [`Detector` interface](https://github.com/cshum/imagor/blob/master/detector.go), integrating with imagor [loader, storage and result storage](./storage.md), and supporting all [image endpoint](./image-endpoint.md) operations and [filters](./filters.md) out of the box.

:::info
**GitHub:** [cshum/imagorvision](https://github.com/cshum/imagorvision)  
**Docker Hub:** [shumc/imagorvision](https://hub.docker.com/r/shumc/imagorvision/)  
**GHCR:** [ghcr.io/cshum/imagorvision](https://github.com/cshum/imagorvision/pkgs/container/imagorvision)  
**Docker Variants:** [ghcr.io/cshum/imagorvision-mozjpeg](https://github.com/cshum/imagorvision/pkgs/container/imagorvision-mozjpeg), [ghcr.io/cshum/imagorvision-magick](https://github.com/cshum/imagorvision/pkgs/container/imagorvision-magick)
:::

## Quick Start

Start the server. The embedded YuNet face detector is enabled by default:

```bash
docker run -p 8000:8000 shumc/imagorvision -imagor-unsafe
```

## Docker Variants

`imagorvision` publishes three Docker image families:

- `shumc/imagorvision` and `ghcr.io/cshum/imagorvision`: default variant. Recommended baseline.
- `ghcr.io/cshum/imagorvision-mozjpeg`: `mozjpeg` variant for deployments that want the MozJPEG-backed JPEG stack.
- `ghcr.io/cshum/imagorvision-magick`: `magick` variant for deployments that need ImageMagick support.

All variants include ONNX Runtime and the embedded YuNet face detector.

Original image:

```text
https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
```

<img src="/img/imagorvision/people.jpg" width="300" />

Try these URLs:

```text
http://localhost:8000/unsafe/500x250/smart/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
http://localhost:8000/unsafe/500x250/smart/filters:draw_detections()/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
http://localhost:8000/unsafe/500x250/smart/filters:redact()/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
http://localhost:8000/unsafe/500x250/smart/filters:redact(pixelate)/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
http://localhost:8000/unsafe/500x250/smart/filters:redact(black)/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
http://localhost:8000/unsafe/500x250/smart/filters:redact_oval()/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
```

<table>
  <tr>
    <th width="50%"><code>500x250/smart</code></th>
    <th width="50%"><code>500x250/smart/filters:draw_detections()</code></th>
  </tr>
  <tr>
    <td><img src="/img/imagorvision/demo-smart-crop.jpg" /></td>
    <td><img src="/img/imagorvision/demo-draw-detections.jpg" /></td>
  </tr>
  <tr>
    <th><code>filters:redact()</code></th>
    <th><code>filters:redact(pixelate)</code></th>
  </tr>
  <tr>
    <td><img src="/img/imagorvision/demo-redact-blur.jpg" /></td>
    <td><img src="/img/imagorvision/demo-redact-pixelate.jpg" /></td>
  </tr>
  <tr>
    <th><code>filters:redact(black)</code></th>
    <th><code>filters:redact_oval()</code></th>
  </tr>
  <tr>
    <td><img src="/img/imagorvision/demo-redact-black.jpg" /></td>
    <td><img src="/img/imagorvision/demo-redact-oval.jpg" /></td>
  </tr>
</table>

## Object Detection

Mount a directory containing any supported ONNX object model (YOLOX, YOLOv8, YOLOv9, YOLO11, YOLO12, YOLOv5, YOLOv10, RT-DETR, or D-FINE) and pass `-vision-object-model`. `imagorvision` detects the model architecture, input size, and default score threshold automatically. The embedded face detector stays enabled alongside `-vision-object-model` by default:

```bash
docker run -p 8000:8000 \
  -v /path/to/models:/models:ro \
  shumc/imagorvision \
  -imagor-unsafe \
  -vips-detector-probe-size 640 \
  -vision-object-model /models/yolo11n.onnx
```

Face and object regions merge with distinct colors per class in `draw_detections()`. To run object detection without face detection, pass `-vision-disable-face-detector` or set `VISION_DISABLE_FACE_DETECTOR=1`.

<table>
  <tr>
    <th><code>500x738/filters:draw_detections()</code> (face + object)</th>
  </tr>
  <tr>
    <td><img src="/img/imagorvision/demo-objects.jpg" /></td>
  </tr>
</table>

Supported object detection architectures (`-vision-object-type auto` inspects model tensors at startup):

| Architecture | `-vision-object-type` | Default score threshold |
|---|---|---|
| YOLOX (Megvii) | `yolox` | `0.25` |
| YOLOv8, YOLOv9, YOLO11, YOLO12 | `yolov8`, `yolov9`, `yolo11`, `yolo12` | `0.25` |
| YOLOv5 | `yolov5` | `0.25` |
| YOLOv10 (NMS-free) | `yolov10` | `0.25` |
| RT-DETR and D-FINE (PyTorch and Hugging Face exports) | `rtdetr`, `dfine` | `0.5` |

See the [imagorvision ONNX models guide](https://github.com/cshum/imagorvision/blob/main/docs/models.md) for custom label files, class filtering, dynamic-shape YOLOX exports, and tuning.

## Filters

`imagorvision` drives the built-in imagor detection filters. See [Filters](./filters.md) for the full filter reference.

- `draw_detections()` draws color-coded bounding boxes for all detected regions. Each class name hashes to a consistent color.
- `redact([mode[, strength]])` obscures all regions returned by active detectors. `mode` accepts `blur` (default, sigma `15`), `pixelate` (block size `10`), or any color name or hex value such as `black`, `white`, or `ff0000`.
- `redact_oval([mode[, strength]])` applies an elliptical mask with the same modes and defaults as `redact()`.

When `-vision-object-model` is set, `redact()` and `redact_oval()` obscure both faces and objects. Pass `-vision-disable-face-detector` for object-only redaction.

## Metadata

Prepend `/meta` to inspect detected regions as JSON in output-image pixel coordinates. Detection runs only when the URL requests `smart`, `draw_detections()`, `redact()`, or `redact_oval()`:

```text
http://localhost:8000/unsafe/meta/smart/https://raw.githubusercontent.com/cshum/imagorvision/main/testdata/people.jpg
```

```json
{
  "format": "jpeg",
  "content_type": "image/jpeg",
  "width": 2000,
  "height": 2950,
  "detected_regions": [
    { "left": 1227, "top": 704, "right": 1367, "bottom": 894, "score": 0.932, "name": "face" },
    { "left": 667, "top": 645, "right": 815, "bottom": 831, "score": 0.9118, "name": "face" },
    { "left": 1127, "top": 639, "right": 1685, "bottom": 2513, "score": 0.896, "name": "person" },
    { "left": 272, "top": 574, "right": 1018, "bottom": 2728, "score": 0.8711, "name": "person" }
  ]
}
```

## Detection Cache

`imagorvision` maintains an optional per-detector in-memory cache backed by [ristretto](https://github.com/dgraph-io/ristretto), keyed by source image path:

```dotenv
VISION_CACHE_SIZE=500  # max cached entries per detector (0 disables caching)
VISION_CACHE_TTL=1h    # cache TTL (0 keeps entries until evicted by capacity)
```

`draw_detections()`, `redact()`, and `redact_oval()` bypass the cache.

## Docker Compose Example

```yaml
services:
  imagorvision:
    image: shumc/imagorvision:latest
    environment:
      PORT: 8000
      IMAGOR_SECRET: mysecret
      VIPS_DETECTOR_PROBE_SIZE: 640
      VISION_OBJECT_MODEL: /models/yolo11n.onnx
      VISION_CACHE_SIZE: 500
      VISION_CACHE_TTL: 1h
    volumes:
      - ./models:/models:ro
    ports:
      - "8000:8000"
```

## Configuration

The table below lists `imagorvision` flags and environment variables. See [Configuration](./configuration.md) for shared server and libvips flags, including `-vips-detector-probe-size` (default `400`).

| Flag | Env var | Default | Description |
|---|---|---|---|
| `-vision-disable-face-detector` | `VISION_DISABLE_FACE_DETECTOR` | `false` | Disable ONNX YuNet face detection. |
| `-vision-face-model` | `VISION_FACE_MODEL` | `""` | Custom YuNet ONNX file path. Defaults to the embedded YuNet model unless face detection is disabled. |
| `-vision-face-score-threshold` | `VISION_FACE_SCORE_THRESHOLD` | `0.6` | Minimum face confidence score in `[0, 1]`. |
| `-vision-face-iou-threshold` | `VISION_FACE_IOU_THRESHOLD` | `0.3` | Face NMS IoU threshold in `[0, 1]`. |
| `-vision-object-model` | `VISION_OBJECT_MODEL` | `""` | Path to an ONNX object detection model. |
| `-vision-object-type` | `VISION_OBJECT_TYPE` | `auto` | Architecture (`auto`, `rtdetr`, `dfine`, `yolox`, `yolov8`, `yolov9`, `yolo11`, `yolo12`, `yolov5`, `yolov10`). |
| `-vision-object-labels` | `VISION_OBJECT_LABELS` | `""` | Path to a newline-delimited class labels file (defaults to COCO-80). |
| `-vision-object-input-size` | `VISION_OBJECT_INPUT_SIZE` | `0` | Square input size in pixels (`0` auto-detects static shape or defaults to `640`). |
| `-vision-object-score-threshold` | `VISION_OBJECT_SCORE_THRESHOLD` | `-1` | Minimum object confidence score in `[0, 1]` (`-1` uses `0.5` for RT-DETR and D-FINE, `0.25` for YOLO). |
| `-vision-object-iou-threshold` | `VISION_OBJECT_IOU_THRESHOLD` | `0.45` | YOLO NMS IoU threshold in `[0, 1]`. |
| `-vision-object-classes` | `VISION_OBJECT_CLASSES` | `""` | Comma-separated class name allowlist (case-insensitive). |
| `-vision-threads` | `VISION_THREADS` | `1` | ONNX Runtime intra-op threads per session. |
| `-vision-cache-size` | `VISION_CACHE_SIZE` | `0` | Per-detector result cache capacity in entries (`0` disables caching). |
| `-vision-cache-ttl` | `VISION_CACHE_TTL` | `0` | Result cache TTL (`0` keeps entries until evicted by capacity). |
