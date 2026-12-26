package imagorpath

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseGenerate(t *testing.T) {
	tests := []struct {
		name   string
		uri    string
		params Params
		signer Signer
	}{
		{
			name: "non url image",
			uri:  "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/img",
			params: Params{
				Path:       "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/img",
				Image:      "img",
				Trim:       true,
				TrimBy:     "top-left",
				CropLeft:   10,
				CropTop:    11,
				CropRight:  12,
				CropBottom: 13,
				Width:      300,
				Height:     200,
				Meta:       true,
				HFlip:      true,
				VFlip:      true,
				HAlign:     "left",
				VAlign:     "top",
				Smart:      true,
				FitIn:      true,
				Filters:    []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "url image",
			uri:  "meta/trim:bottom-right:100/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg",
			params: Params{
				Path:          "meta/trim:bottom-right:100/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg",
				Image:         "s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg",
				Trim:          true,
				TrimBy:        TrimByBottomRight,
				TrimTolerance: 100,
				CropLeft:      10,
				CropTop:       11,
				CropRight:     12,
				CropBottom:    13,
				Width:         300,
				Height:        200,
				Meta:          true,
				HFlip:         true,
				VFlip:         true,
				HAlign:        "left",
				VAlign:        "top",
				Smart:         true,
				FitIn:         true,
				Filters:       []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "non url image base64url encoded",
			uri:  "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/b64:bXkgaW1hZ2UgKHNwZWNpYWwpPy5qcGc",
			params: Params{
				Path:        "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/b64:bXkgaW1hZ2UgKHNwZWNpYWwpPy5qcGc",
				Image:       "my image (special)?.jpg",
				Base64Image: true,
				Trim:        true,
				TrimBy:      "top-left",
				CropLeft:    10,
				CropTop:     11,
				CropRight:   12,
				CropBottom:  13,
				Width:       300,
				Height:      200,
				Meta:        true,
				HFlip:       true,
				VFlip:       true,
				HAlign:      "left",
				VAlign:      "top",
				Smart:       true,
				FitIn:       true,
				Filters:     []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "non url image with b64 prefix, but no base64 encoding",
			uri:  "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/b64:some-file.jpg",
			params: Params{
				Path:        "meta/trim/10x11:12x13/fit-in/-300x-200/left/top/smart/filters:some_filter()/b64:some-file.jpg",
				Image:       "b64:some-file.jpg",
				Base64Image: false,
				Trim:        true,
				TrimBy:      "top-left",
				CropLeft:    10,
				CropTop:     11,
				CropRight:   12,
				CropBottom:  13,
				Width:       300,
				Height:      200,
				Meta:        true,
				HFlip:       true,
				VFlip:       true,
				HAlign:      "left",
				VAlign:      "top",
				Smart:       true,
				FitIn:       true,
				Filters:     []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "url in filter",
			uri:  "filters:watermark(s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0)/img",
			params: Params{
				Path:    "filters:watermark(s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0)/img",
				Image:   "img",
				Filters: []Filter{{Name: "watermark", Args: "s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0"}},
			},
		},
		{
			name: "multiple filters",
			uri:  "filters:watermark(s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0):brightness(-50):grayscale()/img",
			params: Params{
				Path:  "filters:watermark(s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0):brightness(-50):grayscale()/img",
				Image: "img",
				Filters: []Filter{
					{
						Name: "watermark",
						Args: "s.glbimg.com/es/ge/f/original/2011/03/29/orlandosilva_60.jpg,0,0,0",
					},
					{
						Name: "brightness",
						Args: "-50",
					},
					{
						Name: "grayscale",
					},
				},
			},
		},
		{
			name: "nested filters",
			uri:  "filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):brightness(-50):grayscale()/img",
			params: Params{
				Path:  "filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):brightness(-50):grayscale()/img",
				Image: "img",
				Filters: []Filter{
					{
						Name: "watermark",
						Args: "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0",
					},
					{
						Name: "brightness",
						Args: "-50",
					},
					{
						Name: "grayscale",
					},
				},
			},
		},
		{
			name: "filters with unicode",
			uri:  "filters:label(哈哈,1,2,3):brightness(-50):grayscale()/img",
			params: Params{
				Path:  "filters:label(哈哈,1,2,3):brightness(-50):grayscale()/img",
				Image: "img",
				Filters: []Filter{
					{
						Name: "label",
						Args: "哈哈,1,2,3",
					},
					{
						Name: "brightness",
						Args: "-50",
					},
					{
						Name: "grayscale",
					},
				},
			},
		},

		{
			name: "no params",
			uri:  "unsafe/https://foobar/en/latest/_images/man_before_sharpen.png",
			params: Params{
				Path:   "https://foobar/en/latest/_images/man_before_sharpen.png",
				Image:  "https://foobar/en/latest/_images/man_before_sharpen.png",
				Unsafe: true,
			},
		},
		{
			name: "contains query",
			uri:  "unsafe/https:%2F%2Ffoobar%2Fen%2Flatest%2F_images%2Fman_before_sharpen.png%3Ffoo=bar",
			params: Params{
				Path:   "https:%2F%2Ffoobar%2Fen%2Flatest%2F_images%2Fman_before_sharpen.png%3Ffoo=bar",
				Image:  "https://foobar/en/latest/_images/man_before_sharpen.png?foo=bar",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword trim",
			uri:  "unsafe/trim%2Fimg",
			params: Params{
				Path:   "trim%2Fimg",
				Image:  "trim/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword meta",
			uri:  "unsafe/meta%2Fimg",
			params: Params{
				Path:   "meta%2Fimg",
				Image:  "meta/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword center",
			uri:  "unsafe/center%2Fimg",
			params: Params{
				Path:   "center%2Fimg",
				Image:  "center/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword smart",
			uri:  "unsafe/smart%2Fimg",
			params: Params{
				Path:   "smart%2Fimg",
				Image:  "smart/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword fit-in",
			uri:  "unsafe/fit-in%2Fimg",
			params: Params{
				Path:   "fit-in%2Fimg",
				Image:  "fit-in/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword stretch",
			uri:  "unsafe/stretch%2Fimg",
			params: Params{
				Path:   "stretch%2Fimg",
				Image:  "stretch/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword top",
			uri:  "unsafe/top%2Fimg",
			params: Params{
				Path:   "top%2Fimg",
				Image:  "top/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword left",
			uri:  "unsafe/left%2Fimg",
			params: Params{
				Path:   "left%2Fimg",
				Image:  "left/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword right",
			uri:  "unsafe/right%2Fimg",
			params: Params{
				Path:   "right%2Fimg",
				Image:  "right/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains keyword bottom",
			uri:  "unsafe/bottom%2Fimg",
			params: Params{
				Path:   "bottom%2Fimg",
				Image:  "bottom/img",
				Unsafe: true,
			},
		},
		{
			name: "image contains parentheses",
			uri:  "unsafe/photo%281%29.jpg",
			params: Params{
				Path:   "photo%281%29.jpg",
				Image:  "photo(1).jpg",
				Unsafe: true,
			},
		},
		{
			name: "image contains comma",
			uri:  "unsafe/photo%2Cversion2.jpg",
			params: Params{
				Path:   "photo%2Cversion2.jpg",
				Image:  "photo,version2.jpg",
				Unsafe: true,
			},
		},
		{
			name: "image contains parentheses and comma",
			uri:  "unsafe/my%20image%20%28special%2C%20v2%29.jpg",
			params: Params{
				Path:   "my%20image%20%28special%2C%20v2%29.jpg",
				Image:  "my image (special, v2).jpg",
				Unsafe: true,
			},
		},
		{
			name: "image with filters and parentheses in filename",
			uri:  "unsafe/filters:blur(5)/photo%281%29.jpg",
			params: Params{
				Path:    "filters:blur(5)/photo%281%29.jpg",
				Image:   "photo(1).jpg",
				Unsafe:  true,
				Filters: []Filter{{Name: "blur", Args: "5"}},
			},
		},
		{
			name: "padding without dimensions",
			uri:  "unsafe/fit-in/0x0/5x6:7x8/https://foobar/en/latest/_images/man_before_sharpen.png",
			params: Params{
				Path:          "fit-in/0x0/5x6:7x8/https://foobar/en/latest/_images/man_before_sharpen.png",
				Image:         "https://foobar/en/latest/_images/man_before_sharpen.png",
				Unsafe:        true,
				FitIn:         true,
				PaddingLeft:   5,
				PaddingTop:    6,
				PaddingRight:  7,
				PaddingBottom: 8,
			},
		},
		{
			name: "url in filters",
			uri:  "unsafe/stretch/500x350/filters:watermark(http://thumborize.me/static/img/beach.jpg,100,100,50)/http://thumborize.me/static/img/beach.jpg",
			params: Params{
				Path:    "stretch/500x350/filters:watermark(http://thumborize.me/static/img/beach.jpg,100,100,50)/http://thumborize.me/static/img/beach.jpg",
				Image:   "http://thumborize.me/static/img/beach.jpg",
				Width:   500,
				Height:  350,
				Unsafe:  true,
				Stretch: true,
				Filters: []Filter{
					{
						Name: "watermark",
						Args: "http://thumborize.me/static/img/beach.jpg,100,100,50",
					},
				},
			},
		},
		{
			name:   "non url image with hash",
			uri:    "VTAq7YIRbEXgtwAcsTMhAjvBuT8=/meta/10x11:12x13/fit-in/-300x-200/5x6/left/top/smart/filters:some_filter()/img",
			signer: NewDefaultSigner("1234"),
			params: Params{
				Path:          "meta/10x11:12x13/fit-in/-300x-200/5x6/left/top/smart/filters:some_filter()/img",
				Hash:          "VTAq7YIRbEXgtwAcsTMhAjvBuT8=",
				Image:         "img",
				CropLeft:      10,
				CropTop:       11,
				CropRight:     12,
				CropBottom:    13,
				Width:         300,
				Height:        200,
				Meta:          true,
				HFlip:         true,
				VFlip:         true,
				HAlign:        "left",
				VAlign:        "top",
				Smart:         true,
				FitIn:         true,
				PaddingLeft:   5,
				PaddingTop:    6,
				PaddingRight:  5,
				PaddingBottom: 6,
				Filters:       []Filter{{Name: "some_filter"}},
			},
		},
		{
			name:   "non url image with hash and custom signer",
			uri:    "XBCO7esuLsNQuSF2v9ie36pESRGx2rzLjhUxXWnV/meta/10x11:12x13/fit-in/-300x-200/5x6/left/top/smart/filters:some_filter()/img",
			signer: NewHMACSigner(sha256.New, 40, "1234"),
			params: Params{
				Path:          "meta/10x11:12x13/fit-in/-300x-200/5x6/left/top/smart/filters:some_filter()/img",
				Hash:          "XBCO7esuLsNQuSF2v9ie36pESRGx2rzLjhUxXWnV",
				Image:         "img",
				CropLeft:      10,
				CropTop:       11,
				CropRight:     12,
				CropBottom:    13,
				Width:         300,
				Height:        200,
				Meta:          true,
				HFlip:         true,
				VFlip:         true,
				HAlign:        "left",
				VAlign:        "top",
				Smart:         true,
				FitIn:         true,
				PaddingLeft:   5,
				PaddingTop:    6,
				PaddingRight:  5,
				PaddingBottom: 6,
				Filters:       []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "non url image with crop by percentage",
			uri:  "meta/trim/0.2x0.15:0.45x0.67/fit-in/-300x-200/left/top/smart/filters:some_filter()/img",
			params: Params{
				Path:       "meta/trim/0.2x0.15:0.45x0.67/fit-in/-300x-200/left/top/smart/filters:some_filter()/img",
				Image:      "img",
				Trim:       true,
				TrimBy:     "top-left",
				CropLeft:   0.2,
				CropTop:    0.15,
				CropRight:  0.45,
				CropBottom: 0.67,
				Width:      300,
				Height:     200,
				Meta:       true,
				HFlip:      true,
				VFlip:      true,
				HAlign:     "left",
				VAlign:     "top",
				Smart:      true,
				FitIn:      true,
				Filters:    []Filter{{Name: "some_filter"}},
			},
		},
		{
			name: "adaptive fit-in",
			uri:  "adaptive-fit-in/300x200/img",
			params: Params{
				Path:          "adaptive-fit-in/300x200/img",
				Image:         "img",
				FitIn:         true,
				AdaptiveFitIn: true,
				Width:         300,
				Height:        200,
			},
		},
		{
			name: "full fit-in",
			uri:  "full-fit-in/300x200/img",
			params: Params{
				Path:      "full-fit-in/300x200/img",
				Image:     "img",
				FitIn:     true,
				FullFitIn: true,
				Width:     300,
				Height:    200,
			},
		},
		{
			name: "adaptive full fit-in",
			uri:  "adaptive-full-fit-in/300x200/img",
			params: Params{
				Path:          "adaptive-full-fit-in/300x200/img",
				Image:         "img",
				FitIn:         true,
				AdaptiveFitIn: true,
				FullFitIn:     true,
				Width:         300,
				Height:        200,
			},
		},
		{
			name: "adaptive fit-in with filters",
			uri:  "adaptive-fit-in/300x200/filters:blur(5)/img",
			params: Params{
				Path:          "adaptive-fit-in/300x200/filters:blur(5)/img",
				Image:         "img",
				FitIn:         true,
				AdaptiveFitIn: true,
				Width:         300,
				Height:        200,
				Filters:       []Filter{{Name: "blur", Args: "5"}},
			},
		},
		{
			name: "full fit-in with smart crop",
			uri:  "full-fit-in/300x200/smart/img",
			params: Params{
				Path:      "full-fit-in/300x200/smart/img",
				Image:     "img",
				FitIn:     true,
				FullFitIn: true,
				Width:     300,
				Height:    200,
				Smart:     true,
			},
		},
		{
			name: "dimensions 949x1000 (8 chars, should not be treated as hash)",
			uri:  "949x1000/img.jpg",
			params: Params{
				Path:   "949x1000/img.jpg",
				Image:  "img.jpg",
				Width:  949,
				Height: 1000,
			},
		},
		{
			name: "dimensions 1000x1000 (9 chars, should not be treated as hash)",
			uri:  "1000x1000/img.jpg",
			params: Params{
				Path:   "1000x1000/img.jpg",
				Image:  "img.jpg",
				Width:  1000,
				Height: 1000,
			},
		},
		{
			name: "dimensions 1920x1080 (9 chars, should not be treated as hash)",
			uri:  "1920x1080/img.jpg",
			params: Params{
				Path:   "1920x1080/img.jpg",
				Image:  "img.jpg",
				Width:  1920,
				Height: 1080,
			},
		},
		{
			name: "dimensions with flip -1920x-1080 (11 chars, should not be treated as hash)",
			uri:  "-1920x-1080/img.jpg",
			params: Params{
				Path:   "-1920x-1080/img.jpg",
				Image:  "img.jpg",
				Width:  1920,
				Height: 1080,
				HFlip:  true,
				VFlip:  true,
			},
		},
		{
			name: "dimensions in nested path (layer use case)",
			uri:  "unsafe/949x1000/Google Photos/IMG_20180519_191530.jpg",
			params: Params{
				Path:   "949x1000/Google Photos/IMG_20180519_191530.jpg",
				Image:  "Google Photos/IMG_20180519_191530.jpg",
				Width:  949,
				Height: 1000,
				Unsafe: true,
			},
		},
		{
			name: "max valid dimensions 99999x99999 (5 digits each)",
			uri:  "99999x99999/img.jpg",
			params: Params{
				Path:   "99999x99999/img.jpg",
				Image:  "img.jpg",
				Width:  99999,
				Height: 99999,
			},
		},
	}
	for _, test := range tests {
		if test.name == "" {
			test.name = test.uri
		}
		t.Run(strings.TrimPrefix(test.name, "/"), func(t *testing.T) {
			resp := Parse(test.uri)
			respJSON, _ := json.MarshalIndent(resp, "", "  ")
			expectedJSON, _ := json.MarshalIndent(test.params, "", "  ")
			if !reflect.DeepEqual(resp, test.params) {
				t.Errorf(" = %s, want %s", string(respJSON), string(expectedJSON))
			}
			if test.signer != nil && test.signer.Sign(resp.Path) != resp.Hash {
				t.Errorf("signature mismatch = %s, want %s", resp.Hash, test.signer.Sign(resp.Path))
			}
			if test.params.Hash != "" && test.signer != nil {
				if uri := Generate(test.params, test.signer); uri != test.uri {
					t.Errorf(" = %s, want = %s", uri, test.uri)
				}
			} else if test.params.Unsafe {
				if uri := GenerateUnsafe(test.params); uri != test.uri {
					t.Errorf(" = %s, want = %s", uri, test.uri)
				}
			} else {
				if uri := GeneratePath(test.params); uri != test.uri {
					t.Errorf(" = %s, want = %s", uri, test.uri)
				}
			}
		})
	}
}

func TestParamsNegativeDimensionFlip(t *testing.T) {
	assert.Equal(t, "unsafe/-167x-169/foobar", GenerateUnsafe(Params{
		Width:  -167,
		Height: -169,
		Image:  "foobar",
	}))
}

func TestNormalize(t *testing.T) {
	assert.Equal(t,
		"unsafe/fit-in/800x800/filters%3Afill%28white%29%3Awatermark%28raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png%2Crepeat%2Cbottom%2C10%29%3Aformat%28jpeg%29/https%3A/raw.githubusercontent.com/golang-samples/gopher-vector/master/gopher+.png",
		Normalize("/unsafe/fit-in/800x800/filters:fill(white):watermark(raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png,repeat,bottom,10):format(jpeg)/https://raw.githubusercontent.com/golang-samples/gopher-vector/master/gopher .png///", nil),
	)

	assert.Equal(t,
		"unsafe/fit-in/800x800/filters%3Afill%28white%29%3Awatermark%28raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png%2Crepeat%2Cbottom%2C10%29%3Aformat%28jpeg%29/https%3A/raw.githubusercontent.com/golang-samples/gopher-vector/master/gopher .png",
		Normalize("/unsafe/fit-in/800x800/filters:fill(white):watermark(raw.githubusercontent.com/cshum/imagor/master/testdata/gopher.png,repeat,bottom,10):format(jpeg)/https://raw.githubusercontent.com/golang-samples/gopher-vector/master/gopher .png///", NewSafeChars(" ")),
		"should exclude escape space",
	)

	assert.Equal(t, "a+", Normalize("a ", nil))

	assert.Equal(t, "a-%2B", Normalize("a-+", NewSafeChars("-")))
	assert.Equal(t, "a-+", Normalize("a-+", NewNoopSafeChars()))
	assert.Equal(t, "a-+", Normalize("a-+", NewSafeChars("--")))
}

func TestHMACSigner(t *testing.T) {
	signer := NewHMACSigner(sha256.New, 28, "abcd")
	assert.Equal(t, signer.Sign("assfasf"), "zb6uWXQxwJDOe_zOgxkuj96Etrsz")
}

func TestSplitArgs(t *testing.T) {
	tests := []struct {
		name string
		args string
		want []string
	}{
		{
			name: "empty",
			args: "",
			want: nil,
		},
		{
			name: "single arg",
			args: "arg1",
			want: []string{"arg1"},
		},
		{
			name: "simple comma split",
			args: "arg1,arg2,arg3",
			want: []string{"arg1", "arg2", "arg3"},
		},
		{
			name: "nested parentheses",
			args: "path(a,b),x,y",
			want: []string{"path(a,b)", "x", "y"},
		},
		{
			name: "nested imagor path",
			args: "/150x150/filters:image(/50x50/gopher-front.png,center,center)/gopher.png,10,10",
			want: []string{"/150x150/filters:image(/50x50/gopher-front.png,center,center)/gopher.png", "10", "10"},
		},
		{
			name: "double nested",
			args: "/200x200/filters:image(/100x100/filters:image(/50x50/gopher.png,center,center)/demo.jpg,center,center)/base.jpg,center,center",
			want: []string{"/200x200/filters:image(/100x100/filters:image(/50x50/gopher.png,center,center)/demo.jpg,center,center)/base.jpg", "center", "center"},
		},
		{
			name: "watermark style",
			args: "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0",
			want: []string{"s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg", "0", "0", "0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitArgs(tt.args)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseFilters(t *testing.T) {
	filters, img := parseFilters("filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):brightness(-50):grayscale()/some/example/img")
	assert.Equal(t, []Filter{
		{"watermark", "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0"},
		{"brightness", "-50"},
		{"grayscale", ""},
	}, filters)
	assert.Equal(t, "some/example/img", img)

	filters, img = parseFilters("filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):brightness(-50):grayscale()")
	assert.Equal(t, []Filter{
		{"watermark", "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0"},
		{"brightness", "-50"},
		{"grayscale", ""},
	}, filters)
	assert.Empty(t, img)

	filters, img = parseFilters("filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):brightness(-50):grayscale()/")
	assert.Equal(t, []Filter{
		{"watermark", "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0"},
		{"brightness", "-50"},
		{"grayscale", ""},
	}, filters)
	assert.Empty(t, img)

	filters, img = parseFilters("some/example/img")
	assert.Empty(t, filters)
	assert.Equal(t, "some/example/img", img)

	filters, img = parseFilters("filters:watermark(s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0):format()jpg:brightness(-50):grayscale()")
	assert.Equal(t, []Filter{
		{"watermark", "s.glbimg.com/filters:label(abc):watermark(aaa.com/fit-in/filters:aaa(bbb))/aaa.jpg,0,0,0"},
		{"format", ""},
		{"brightness", "-50"},
		{"grayscale", ""},
	}, filters)
	assert.Empty(t, img)
}

func TestHasCrop(t *testing.T) {
	tests := []struct {
		name string
		p    Params
		want bool
	}{
		{"no crop", Params{}, false},
		{"crop left", Params{CropLeft: 10}, true},
		{"crop top", Params{CropTop: 5}, true},
		{"crop right", Params{CropRight: 100}, true},
		{"crop bottom", Params{CropBottom: 200}, true},
		{"all four", Params{CropLeft: 10, CropTop: 20, CropRight: 100, CropBottom: 200}, true},
		{"percentage crop", Params{CropLeft: 0.1, CropTop: 0.2, CropRight: 0.9, CropBottom: 0.8}, true},
		{"zero values", Params{CropLeft: 0, CropTop: 0, CropRight: 0, CropBottom: 0}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, HasCrop(tt.p))
		})
	}
}

func TestHasFilter(t *testing.T) {
	tests := []struct {
		name       string
		p          Params
		filterName string
		want       bool
	}{
		{"empty filters", Params{}, "focal", false},
		{"focal present", Params{Filters: Filters{{"focal", "0.5x0.5"}}}, "focal", true},
		{"focal absent", Params{Filters: Filters{{"format", "webp"}}}, "focal", false},
		{"strip_exif present", Params{Filters: Filters{{"strip_exif", ""}}}, "strip_exif", true},
		{"strip_exif absent", Params{Filters: Filters{{"focal", "0.5x0.5"}}}, "strip_exif", false},
		{"multiple filters, target present", Params{Filters: Filters{{"format", "webp"}, {"focal", "0.3x0.7"}, {"quality", "80"}}}, "focal", true},
		{"multiple filters, target absent", Params{Filters: Filters{{"format", "webp"}, {"quality", "80"}}}, "focal", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, HasFilter(tt.p, tt.filterName))
		})
	}
}

func TestHasCacheBypass(t *testing.T) {
	tests := []struct {
		name string
		p    Params
		want bool
	}{
		// no bypass
		{"no bypass — plain resize", Params{Width: 800, Height: 600}, false},
		{"no bypass — with preview and format", Params{Filters: Filters{{"preview", ""}, {"format", "webp"}}}, false},
		{"no bypass — page 1 explicit", Params{Filters: Filters{{"page", "1"}}}, false},
		{"no bypass — page 0 (default)", Params{Filters: Filters{{"page", "0"}}}, false},
		{"no bypass — dpi 0", Params{Filters: Filters{{"dpi", "0"}}}, false},

		// crop bypass
		{"bypass — crop left", Params{CropLeft: 10}, true},
		{"bypass — crop top", Params{CropTop: 5}, true},
		{"bypass — crop right", Params{CropRight: 100}, true},
		{"bypass — crop bottom", Params{CropBottom: 200}, true},
		{"bypass — percentage crop", Params{CropLeft: 0.1, CropTop: 0.2, CropRight: 0.9, CropBottom: 0.8}, true},

		// focal bypass
		{"bypass — focal filter", Params{Filters: Filters{{"focal", "0.5x0.5"}}}, true},
		{"bypass — focal with other filters", Params{Filters: Filters{{"format", "webp"}, {"focal", "100x200:300x400"}}}, true},

		// page bypass
		{"bypass — page 2", Params{Filters: Filters{{"page", "2"}}}, true},
		{"bypass — page 10", Params{Filters: Filters{{"page", "10"}}}, true},

		// dpi bypass
		{"bypass — dpi 72", Params{Filters: Filters{{"dpi", "72"}}}, true},
		{"bypass — dpi 150", Params{Filters: Filters{{"dpi", "150"}}}, true},

		// combined
		{"bypass — crop + focal", Params{CropLeft: 10, Filters: Filters{{"focal", "0.5x0.5"}}}, true},
		{"bypass — page 3 + format", Params{Filters: Filters{{"page", "3"}, {"format", "webp"}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, HasCacheBypass(tt.p))
		})
	}
}

func TestGeneratePathEscapesAmbiguousImage(t *testing.T) {
	tests := []struct {
		name     string
		params   Params
		wantPath string
	}{
		{
			name:     "dimensions prefix",
			params:   Params{Image: "100x100/photo.jpg"},
			wantPath: "100x100%2Fphoto.jpg",
		},
		{
			name:     "flipped dimensions prefix",
			params:   Params{Image: "-100x0/photo.jpg"},
			wantPath: "-100x0%2Fphoto.jpg",
		},
		{
			name:     "width-only dimensions prefix",
			params:   Params{Image: "100x/photo.jpg"},
			wantPath: "100x%2Fphoto.jpg",
		},
		{
			name:     "height-only dimensions prefix",
			params:   Params{Image: "x100/photo.jpg"},
			wantPath: "x100%2Fphoto.jpg",
		},
		{
			name:     "bare x dimensions prefix",
			params:   Params{Image: "x/photo.jpg"},
			wantPath: "x%2Fphoto.jpg",
		},
		{
			name:     "bare flip dimensions prefix",
			params:   Params{Image: "-x-/photo.jpg"},
			wantPath: "-x-%2Fphoto.jpg",
		},
		{
			name:     "crop prefix",
			params:   Params{Image: "0x0:100x100/photo.jpg"},
			wantPath: "0x0:100x100%2Fphoto.jpg",
		},
		{
			name:     "percentage crop prefix",
			params:   Params{Image: "0.1x0.2:0.8x0.9/photo.jpg"},
			wantPath: "0.1x0.2:0.8x0.9%2Fphoto.jpg",
		},
		{
			name:     "padding-like image after dimensions",
			params:   Params{Width: 100, Height: 100, Image: "10x10/photo.jpg"},
			wantPath: "100x100/10x10%2Fphoto.jpg",
		},
		{
			name:     "four-value padding-like image after dimensions",
			params:   Params{Width: 100, Height: 100, Image: "10x20:30x40/photo.jpg"},
			wantPath: "100x100/10x20:30x40%2Fphoto.jpg",
		},
		{
			name:     "trim bottom-right prefix",
			params:   Params{Image: "trim:bottom-right/photo.jpg"},
			wantPath: "trim:bottom-right%2Fphoto.jpg",
		},
		{
			name:     "trim top-left tolerance prefix",
			params:   Params{Image: "trim:top-left:10/photo.jpg"},
			wantPath: "trim:top-left:10%2Fphoto.jpg",
		},
		{
			name:     "trim tolerance prefix",
			params:   Params{Image: "trim:10/photo.jpg"},
			wantPath: "trim:10%2Fphoto.jpg",
		},
		{
			name:     "full-fit-in prefix",
			params:   Params{Image: "full-fit-in/photo.jpg"},
			wantPath: "full-fit-in%2Fphoto.jpg",
		},
		{
			name:     "adaptive-fit-in prefix",
			params:   Params{Image: "adaptive-fit-in/photo.jpg"},
			wantPath: "adaptive-fit-in%2Fphoto.jpg",
		},
		{
			name:     "adaptive-full-fit-in prefix",
			params:   Params{Image: "adaptive-full-fit-in/photo.jpg"},
			wantPath: "adaptive-full-fit-in%2Fphoto.jpg",
		},
		{
			name:     "middle valign prefix",
			params:   Params{Image: "middle/photo.jpg"},
			wantPath: "middle%2Fphoto.jpg",
		},
		{
			name:     "filters prefix with filter syntax",
			params:   Params{Image: "filters:blur(5)/photo.jpg"},
			wantPath: "filters%3Ablur%285%29%2Fphoto.jpg",
		},
		{
			name:     "filters prefix without parentheses",
			params:   Params{Image: "filters:foo/photo.jpg"},
			wantPath: "filters%3Afoo%2Fphoto.jpg",
		},
		{
			name:     "filters prefix without slash",
			params:   Params{Image: "filters:photo.jpg"},
			wantPath: "filters%3Aphoto.jpg",
		},
		{
			name:     "bare filters prefix",
			params:   Params{Image: "filters:"},
			wantPath: "filters%3A",
		},
		{
			name:     "leading slash",
			params:   Params{Image: "/photo.jpg"},
			wantPath: "%2Fphoto.jpg",
		},
		{
			name:     "double leading slash",
			params:   Params{Image: "//photo.jpg"},
			wantPath: "%2F%2Fphoto.jpg",
		},
		{
			name:     "literal percent-encoded slash",
			params:   Params{Image: "100x100%2Fphoto.jpg"},
			wantPath: "100x100%252Fphoto.jpg",
		},
		{
			name:     "literal percent-encoded filters prefix",
			params:   Params{Image: "filters%3Afoo/photo.jpg"},
			wantPath: "filters%253Afoo%2Fphoto.jpg",
		},
		{
			name:     "literal plus sign",
			params:   Params{Image: "a+b.jpg"},
			wantPath: "a%2Bb.jpg",
		},
		{
			name:     "ambiguous prefix with plus sign",
			params:   Params{Image: "100x100/a+b.jpg"},
			wantPath: "100x100%2Fa%2Bb.jpg",
		},
		{
			name:     "line break in image",
			params:   Params{Image: "foo\nbar.jpg"},
			wantPath: "foo%0Abar.jpg",
		},
		{
			name:     "bare dimensions prefix with empty remainder",
			params:   Params{Image: "100x100/"},
			wantPath: "100x100%2F",
		},
		{
			name:     "bare leading slash",
			params:   Params{Image: "/"},
			wantPath: "%2F",
		},
		{
			name:     "filters prefix with plus sign",
			params:   Params{Image: "filters:a+b/photo.jpg"},
			wantPath: "filters%3Aa%2Bb%2Fphoto.jpg",
		},
		{
			name:     "filters prefix alongside active filters",
			params:   Params{Filters: Filters{{Name: "blur", Args: "5"}}, Image: "filters:foo/photo.jpg"},
			wantPath: "filters:blur(5)/filters%3Afoo%2Fphoto.jpg",
		},
		{
			name:     "non-hex literal percent",
			params:   Params{Image: "100%off.jpg"},
			wantPath: "100%25off.jpg",
		},
		{
			name:     "crlf line break in image",
			params:   Params{Image: "foo\r\nbar.jpg"},
			wantPath: "foo%0D%0Abar.jpg",
		},
		{
			name:     "unicode line separator in image",
			params:   Params{Image: "foo\u2028bar.jpg"},
			wantPath: "foo%E2%80%A8bar.jpg",
		},
		{
			name:     "padding right and bottom without dimensions",
			params:   Params{PaddingRight: 10, PaddingBottom: 20, Image: "photo.jpg"},
			wantPath: "0x0/0x0:10x20/photo.jpg",
		},
		{
			name:     "empty image",
			params:   Params{},
			wantPath: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := GeneratePath(tt.params)
			assert.Equal(t, tt.wantPath, got)

			parsed := Parse("unsafe/" + got)
			expected := tt.params
			expected.Unsafe = true
			expected.Path = got
			assert.Equal(t, expected, parsed)
		})
	}
}

func TestGeneratePathDistinctFromTransformCounterparts(t *testing.T) {
	pairs := []struct {
		name string
		a    Params
		b    Params
	}{
		{
			name: "dimensions in image vs resize",
			a:    Params{Image: "100x100/photo.jpg"},
			b:    Params{Width: 100, Height: 100, Image: "photo.jpg"},
		},
		{
			name: "padding in image vs padding after dimensions",
			a:    Params{Width: 100, Height: 100, Image: "10x10/photo.jpg"},
			b:    Params{Width: 100, Height: 100, PaddingLeft: 10, PaddingTop: 10, PaddingRight: 10, PaddingBottom: 10, Image: "photo.jpg"},
		},
		{
			name: "crop in image vs crop",
			a:    Params{Image: "0x0:100x100/photo.jpg"},
			b:    Params{CropRight: 100, CropBottom: 100, Image: "photo.jpg"},
		},
		{
			name: "padding right/bottom vs crop right/bottom",
			a:    Params{PaddingRight: 10, PaddingBottom: 20, Image: "photo.jpg"},
			b:    Params{CropRight: 10, CropBottom: 20, Image: "photo.jpg"},
		},
		{
			name: "trim bottom-right in image vs trim bottom-right",
			a:    Params{Image: "trim:bottom-right/photo.jpg"},
			b:    Params{Trim: true, TrimBy: TrimByBottomRight, Image: "photo.jpg"},
		},
		{
			name: "full-fit-in in image vs full-fit-in",
			a:    Params{Image: "full-fit-in/photo.jpg"},
			b:    Params{FitIn: true, FullFitIn: true, Image: "photo.jpg"},
		},
		{
			name: "adaptive-fit-in in image vs adaptive-fit-in",
			a:    Params{Image: "adaptive-fit-in/photo.jpg"},
			b:    Params{FitIn: true, AdaptiveFitIn: true, Image: "photo.jpg"},
		},
		{
			name: "adaptive-full-fit-in in image vs adaptive-full-fit-in",
			a:    Params{Image: "adaptive-full-fit-in/photo.jpg"},
			b:    Params{FitIn: true, AdaptiveFitIn: true, FullFitIn: true, Image: "photo.jpg"},
		},
		{
			name: "literal percent2F vs slash",
			a:    Params{Image: "100x100%2Fphoto.jpg"},
			b:    Params{Image: "100x100/photo.jpg"},
		},
		{
			name: "literal plus vs space",
			a:    Params{Image: "a+b.jpg"},
			b:    Params{Image: "a b.jpg"},
		},
		{
			name: "leading slash vs plain",
			a:    Params{Image: "/photo.jpg"},
			b:    Params{Image: "photo.jpg"},
		},
		{
			name: "filters prefix in image vs filter",
			a:    Params{Image: "filters:blur(5)/photo.jpg"},
			b:    Params{Filters: Filters{{Name: "blur", Args: "5"}}, Image: "photo.jpg"},
		},
	}

	for _, tt := range pairs {
		t.Run(tt.name, func(t *testing.T) {
			pathA := GeneratePath(tt.a)
			pathB := GeneratePath(tt.b)
			assert.NotEqual(t, pathA, pathB)
		})
	}
}

func TestGeneratePathNormalImagesUnchanged(t *testing.T) {
	// Normal image paths without ambiguous prefixes or special characters must
	// keep their exact unescaped representation so existing cache keys and
	// signed URLs do not change.
	images := []string{
		"photo.jpg",
		"dir/photo.jpg",
		"dir/100x100/photo.jpg",
		"dir/meta/photo.jpg",
		"dir/filters:foo/photo.jpg",
		"100x100.jpg",
		"meta",
		"xbox/photo.jpg",
		"Google Photos/IMG_20180519_191530.jpg",
		"https://example.com/path/to/photo.jpg",
		"b64:some-file.jpg",
	}
	for _, img := range images {
		assert.Equal(t, img, GeneratePath(Params{Image: img}), "image %q", img)
		assert.Equal(t, "100x100/"+img, GeneratePath(Params{Width: 100, Height: 100, Image: img}), "resized image %q", img)
	}
}
