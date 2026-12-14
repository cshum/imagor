package uploadloader

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumparan/imagor"
)

func TestUploadLoader_New(t *testing.T) {
	loader := New()
	if loader.MaxAllowedSize != 32<<20 {
		t.Errorf("expected default MaxAllowedSize to be 32MB, got %d", loader.MaxAllowedSize)
	}
	if loader.Accept != "image/*" {
		t.Errorf("expected default Accept to be 'image/*', got %s", loader.Accept)
	}
	if loader.FormFieldName != "image" {
		t.Errorf("expected default FormFieldName to be 'image', got %s", loader.FormFieldName)
	}
}

func TestUploadLoader_NewWithOptions(t *testing.T) {
	loader := New(
		WithMaxAllowedSize(10<<20),
		WithAccept("image/jpeg,image/png"),
		WithFormFieldName("file"),
	)
	if loader.MaxAllowedSize != 10<<20 {
		t.Errorf("expected MaxAllowedSize to be 10MB, got %d", loader.MaxAllowedSize)
	}
	if loader.Accept != "image/jpeg,image/png" {
		t.Errorf("expected Accept to be 'image/jpeg,image/png', got %s", loader.Accept)
	}
	if loader.FormFieldName != "file" {
		t.Errorf("expected FormFieldName to be 'file', got %s", loader.FormFieldName)
	}
}

func TestUploadLoader_Get_NonPOST(t *testing.T) {
	loader := New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Error("expected nil blob for non-POST request")
	}
	if err != imagor.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestUploadLoader_Get_InvalidKey(t *testing.T) {
	loader := New()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("test"))
	req.Header.Set("Content-Type", "image/jpeg")

	// Test with non-empty key - should return ErrInvalid
	blob, err := loader.Get(req, "some-key")
	if blob != nil {
		t.Error("expected nil blob for non-empty key")
	}
	if err != imagor.ErrInvalid {
		t.Errorf("expected ErrInvalid, got %v", err)
	}
}

func TestUploadLoader_Get_EmptyKeyValid(t *testing.T) {
	loader := New()
	imageData := []byte("fake-jpeg-data")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(imageData))
	req.Header.Set("Content-Type", "image/jpeg")
	req.ContentLength = int64(len(imageData))

	// Test with empty key - should work normally
	blob, err := loader.Get(req, "")
	if err != nil {
		t.Errorf("unexpected error with empty key: %v", err)
	}
	if blob == nil {
		t.Fatal("expected blob with empty key, got nil")
	}
}

func TestUploadLoader_Get_MissingContentType(t *testing.T) {
	loader := New()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("test"))

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Error("expected nil blob for missing Content-Type")
	}
	if err == nil || !strings.Contains(err.Error(), "missing Content-Type header") {
		t.Errorf("expected missing Content-Type error, got %v", err)
	}
}

func TestUploadLoader_RawUpload_Success(t *testing.T) {
	loader := New()
	imageData := []byte("fake-jpeg-data")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(imageData))
	req.Header.Set("Content-Type", "image/jpeg")
	req.ContentLength = int64(len(imageData))

	blob, err := loader.Get(req, "")
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if blob == nil {
		t.Fatal("expected blob, got nil")
	}

	// Read blob data
	reader, size, err := blob.NewReader()
	if err != nil {
		t.Errorf("unexpected error reading blob: %v", err)
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		t.Errorf("unexpected error reading data: %v", err)
	}

	if !bytes.Equal(data, imageData) {
		t.Errorf("expected data %v, got %v", imageData, data)
	}
	if size != int64(len(imageData)) {
		t.Errorf("expected size %d, got %d", len(imageData), size)
	}
	if blob.ContentType() != "image/jpeg" {
		t.Errorf("expected content type 'image/jpeg', got %s", blob.ContentType())
	}

	reader2, _, err := blob.NewReader()
	if err != nil {
		t.Errorf("unexpected error creating second reader: %v", err)
	}
	defer reader2.Close()

	data2, err := io.ReadAll(reader2)
	if err != nil {
		t.Errorf("unexpected error reading second reader: %v", err)
	}
	if !bytes.Equal(data2, imageData) {
		t.Errorf("expected second reader data %v, got %v", imageData, data2)
	}
}

func TestUploadLoader_RawUpload_UnsupportedFormat(t *testing.T) {
	loader := New(WithAccept("image/jpeg"))
	imageData := []byte("fake-png-data")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(imageData))
	req.Header.Set("Content-Type", "image/png")

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Error("expected nil blob for unsupported format")
	}
	if err != imagor.ErrUnsupportedFormat {
		t.Errorf("expected ErrUnsupportedFormat, got %v", err)
	}
}

func TestUploadLoader_RawUpload_SizeExceeded(t *testing.T) {
	loader := New(WithMaxAllowedSize(10))
	imageData := []byte("this-is-longer-than-10-bytes")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(imageData))
	req.Header.Set("Content-Type", "image/jpeg")
	req.ContentLength = int64(len(imageData))

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Error("expected nil blob for size exceeded")
	}
	if err != imagor.ErrMaxSizeExceeded {
		t.Errorf("expected ErrMaxSizeExceeded, got %v", err)
	}
}

func TestUploadLoader_MultipartUpload_Success(t *testing.T) {
	loader := New()

	// Create multipart form
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Create form file with proper content type header
	h := make(map[string][]string)
	h["Content-Type"] = []string{"image/jpeg"}
	part, err := writer.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="image"; filename="test.jpg"`},
		"Content-Type":        {"image/jpeg"},
	})
	if err != nil {
		t.Fatal(err)
	}

	imageData := []byte("fake-jpeg-data")
	_, err = part.Write(imageData)
	if err != nil {
		t.Fatal(err)
	}

	err = writer.Close()
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	blob, err := loader.Get(req, "")
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if blob == nil {
		t.Fatal("expected blob, got nil")
	}

	// Read blob data
	reader, _, err := blob.NewReader()
	if err != nil {
		t.Errorf("unexpected error reading blob: %v", err)
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		t.Errorf("unexpected error reading data: %v", err)
	}

	if !bytes.Equal(data, imageData) {
		t.Errorf("expected data %v, got %v", imageData, data)
	}

	reader2, _, err := blob.NewReader()
	if err != nil {
		t.Errorf("unexpected error creating second reader: %v", err)
	}
	defer reader2.Close()

	data2, err := io.ReadAll(reader2)
	if err != nil {
		t.Errorf("unexpected error reading second reader: %v", err)
	}
	if !bytes.Equal(data2, imageData) {
		t.Errorf("expected second reader data %v, got %v", imageData, data2)
	}
}

func TestUploadLoader_MultipartUpload_MissingField(t *testing.T) {
	loader := New()

	// Create multipart form with wrong field name
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("wrong_field", "test.jpg")
	if err != nil {
		t.Fatal(err)
	}

	_, err = part.Write([]byte("fake-jpeg-data"))
	if err != nil {
		t.Fatal(err)
	}

	err = writer.Close()
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Error("expected nil blob for missing field")
	}
	if err == nil || !strings.Contains(err.Error(), "failed to get form file") {
		t.Errorf("expected form file error, got %v", err)
	}
}

func TestUploadLoader_ValidateContentType(t *testing.T) {
	tests := []struct {
		name        string
		accept      string
		contentType string
		expected    bool
	}{
		{"no restrictions accepts anything", "", "application/octet-stream", true},
		{"accept all", "*/*", "image/jpeg", true},
		{"exact match", "image/jpeg", "image/jpeg", true},
		{"wildcard match", "image/*", "image/png", true},
		{"wildcard no match", "image/*", "text/plain", false},
		{"no match", "image/jpeg", "image/png", false},
		{"empty content type", "image/*", "", false},
		{"invalid content type parse error", "image/*", "image/jpeg; charset=\"", false},
		{"multiple accepts match", "image/jpeg,image/png", "image/png", true},
		{"multiple accepts no match", "image/jpeg,image/png", "image/gif", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loader := New(WithAccept(tt.accept))
			result := loader.validateContentType(tt.contentType)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestParseContentType(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"image/jpeg", "image/jpeg"},
		{"image/jpeg; charset=utf-8", "image/jpeg"},
		{"  image/png  ", "image/png"},
		{"", ""},
		{"invalid", "invalid"},
		{"image/jpeg; charset=\"", "image/jpeg; charset=\""},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := parseContentType(tt.input)
			if result != tt.expected {
				t.Errorf("expected %s, got %s", tt.expected, result)
			}
		})
	}
}

func TestUploadLoader_EdgeCases(t *testing.T) {
	t.Run("multipart upload with non-empty key", func(t *testing.T) {
		loader := New()

		// Create multipart form
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)

		part, err := writer.CreateFormFile("image", "test.jpg")
		if err != nil {
			t.Fatal(err)
		}

		_, err = part.Write([]byte("fake-jpeg-data"))
		if err != nil {
			t.Fatal(err)
		}

		err = writer.Close()
		if err != nil {
			t.Fatal(err)
		}

		req := httptest.NewRequest(http.MethodPost, "/", &buf)
		req.Header.Set("Content-Type", writer.FormDataContentType())

		// Test with non-empty key - should return ErrInvalid even for multipart
		blob, err := loader.Get(req, "non-empty-key")
		if blob != nil {
			t.Error("expected nil blob for non-empty key in multipart upload")
		}
		if err != imagor.ErrInvalid {
			t.Errorf("expected ErrInvalid for non-empty key, got %v", err)
		}
	})

	t.Run("various invalid key formats", func(t *testing.T) {
		loader := New()
		imageData := []byte("fake-jpeg-data")

		invalidKeys := []string{
			"some-key",
			"path/to/image.jpg",
			"https://example.com/image.jpg",
			"123",
			" ", // space
			".",
			"..",
		}

		for _, key := range invalidKeys {
			t.Run("key: "+key, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(imageData))
				req.Header.Set("Content-Type", "image/jpeg")
				req.ContentLength = int64(len(imageData))

				blob, err := loader.Get(req, key)
				if blob != nil {
					t.Errorf("expected nil blob for key '%s'", key)
				}
				if err != imagor.ErrInvalid {
					t.Errorf("expected ErrInvalid for key '%s', got %v", key, err)
				}
			})
		}
	})
}

func TestUploadLoader_MultipartUpload_ParseError(t *testing.T) {
	loader := New()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("not-a-multipart-body"))
	req.Header.Set("Content-Type", "multipart/form-data")

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Fatal("expected nil blob when multipart parsing fails")
	}
	if err == nil || !strings.Contains(err.Error(), "failed to parse multipart form") {
		t.Fatalf("expected multipart parse error, got %v", err)
	}
}

func TestUploadLoader_MultipartUpload_UnsupportedFormat(t *testing.T) {
	loader := New(WithAccept("image/jpeg"))

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="image"; filename="test.txt"`},
		"Content-Type":        {"text/plain"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = part.Write([]byte("not-an-image"))
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Fatal("expected nil blob for unsupported multipart content type")
	}
	if !errors.Is(err, imagor.ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat, got %v", err)
	}
}

func TestUploadLoader_MultipartUpload_SizeExceeded(t *testing.T) {
	loader := New(WithMaxAllowedSize(8))

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreatePart(map[string][]string{
		"Content-Disposition": {`form-data; name="image"; filename="test.jpg"`},
		"Content-Type":        {"image/jpeg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = part.Write([]byte("1234567890"))
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	blob, err := loader.Get(req, "")
	if blob != nil {
		t.Fatal("expected nil blob for oversized multipart upload")
	}
	if !errors.Is(err, imagor.ErrMaxSizeExceeded) {
		t.Fatalf("expected ErrMaxSizeExceeded, got %v", err)
	}
}

type errReader struct{}

func (errReader) Read(p []byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestUploadLoader_CreateBlobFromReader_ErrorPaths(t *testing.T) {
	loader := New(WithMaxAllowedSize(5))

	blob, err := loader.createBlobFromReader(errReader{}, 0, "image/jpeg")
	if blob != nil {
		t.Fatal("expected nil blob when reader returns an error")
	}
	if err == nil || !strings.Contains(err.Error(), "read failed") {
		t.Fatalf("expected read failure error, got %v", err)
	}

	blob, err = loader.createBlobFromReader(strings.NewReader("123456"), -1, "image/jpeg")
	if blob != nil {
		t.Fatal("expected nil blob when body exceeds max size during read")
	}
	if !errors.Is(err, imagor.ErrMaxSizeExceeded) {
		t.Fatalf("expected ErrMaxSizeExceeded, got %v", err)
	}
}
