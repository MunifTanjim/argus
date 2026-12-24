package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/bmp"

	"github.com/MunifTanjim/argus/internal/api"
)

var (
	testPNG  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	testJPEG = append([]byte("\xff\xd8\xff\xe0"), make([]byte, 32)...)
	testGIF  = append([]byte("GIF89a"), make([]byte, 32)...)
	testWEBP = append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 32)...)
)

// stubClipRun replaces the clipboard runner and OS choice for one test. No
// real clipboard tool runs.
func stubClipRun(t *testing.T, goos string, run func(name string, args ...string) ([]byte, error)) {
	t.Helper()
	oldGOOS, oldRun := clipGOOS, clipRun
	clipGOOS = goos
	clipRun = func(_ context.Context, name string, args ...string) ([]byte, error) {
		return run(name, args...)
	}
	t.Cleanup(func() { clipGOOS, clipRun = oldGOOS, oldRun })
}

// stubLinuxClip fakes wl-paste and xclip. offers maps tool -> type -> content;
// a tool in listErrs fails its list call with that error; a tool in neither
// map is not installed. calls records "tool:list" for list calls and
// "tool:type" for reads.
func stubLinuxClip(t *testing.T, offers map[string]map[string][]byte, listErrs map[string]error) *[]string {
	t.Helper()
	calls := &[]string{}
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		listErr, failing := listErrs[name]
		types, installed := offers[name]
		if !failing && !installed {
			return nil, fmt.Errorf("start %s: %w", name, exec.ErrNotFound)
		}
		if slices.ContainsFunc(linuxClipTools, func(tool clipTool) bool {
			return tool.name == name && slices.Equal(args, tool.list)
		}) {
			*calls = append(*calls, name+":list")
			if failing {
				return nil, listErr
			}
			keys := make([]string, 0, len(types))
			for k := range types {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			return []byte(strings.Join(keys, "\n") + "\n"), nil
		}
		typ := ""
		for i, a := range args {
			if (a == "--type" || a == "-t") && i+1 < len(args) {
				typ = args[i+1]
			}
		}
		*calls = append(*calls, name+":"+typ)
		data, ok := types[typ]
		if !ok {
			return nil, errors.New("exit status 1")
		}
		return data, nil
	})
	return calls
}

// assertNoRead fails if calls holds a read of any of types.
func assertNoRead(t *testing.T, calls []string, types ...string) {
	t.Helper()
	for _, c := range calls {
		for _, typ := range types {
			if strings.HasSuffix(c, ":"+typ) {
				t.Fatalf("read %s: calls = %v", typ, calls)
			}
		}
	}
}

// testBMP is a w×h opaque single-color BMP, as WSLg offers.
func testBMP(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 200, 100, 50, 255
	}
	var buf bytes.Buffer
	if err := bmp.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadClipboardImageLinuxFallsBackToXclip(t *testing.T) {
	calls := stubLinuxClip(t,
		map[string]map[string][]byte{"xclip": {"image/png": testPNG}},
		map[string]error{"wl-paste": errors.New("wl-paste: not found")})

	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if !bytes.Equal(got, testPNG) {
		t.Fatalf("readClipboardImage() bytes differ from xclip output")
	}
	if want := "wl-paste:list,xclip:list,xclip:image/png"; strings.Join(*calls, ",") != want {
		t.Fatalf("calls = %v, want %s", *calls, want)
	}
}

func TestReadClipboardImageLinuxNoToolsInstalled(t *testing.T) {
	stubLinuxClip(t, nil, nil)

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardTool", err)
	}
	if want := "no clipboard tool found: install wl-clipboard or xclip"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestReadClipboardImageLinuxOneToolMissing(t *testing.T) {
	stubLinuxClip(t, nil, map[string]error{"xclip": errors.New("exit status 1")})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
	}
	if errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardImage() reported a missing tool although xclip ran")
	}
}

func TestReadClipboardImageLinuxPrefersPNGOverBMP(t *testing.T) {
	calls := stubLinuxClip(t,
		map[string]map[string][]byte{"wl-paste": {"image/bmp": testBMP(t, 8, 8), "image/png": testPNG}}, nil)

	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if !bytes.Equal(got, testPNG) {
		t.Fatalf("readClipboardImage() bytes differ from the PNG")
	}
	if want := "wl-paste:list,wl-paste:image/png"; strings.Join(*calls, ",") != want {
		t.Fatalf("calls = %v, want %s", *calls, want)
	}
}

func TestReadClipboardImageLinuxNoImageTypeOffered(t *testing.T) {
	calls := stubLinuxClip(t, map[string]map[string][]byte{
		"wl-paste": {"text/html": []byte("<html>")},
		"xclip":    {"UTF8_STRING": []byte("hi")},
	}, nil)

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
	}
	assertNoRead(t, *calls, "text/html", "UTF8_STRING")
}

func TestReadClipTypeParsesListing(t *testing.T) {
	for name, tc := range map[string]struct {
		listing  string
		want     []string
		wantRead string
	}{
		"padded":     {"text/html\r\n  image/bmp \n\n", clipImageTypes, "image/bmp"},
		"mixed case": {"text/html\ntext/plain;charset=UTF-8\n", []string{"text/plain;charset=utf-8"}, "text/plain;charset=UTF-8"},
		"spaces":     {"text/plain; charset=utf-8\r\n", []string{"text/plain; charset=utf-8"}, "text/plain; charset=utf-8"},
	} {
		t.Run(name, func(t *testing.T) {
			wl := linuxClipTools[0]
			stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
				if slices.Equal(args, wl.list) {
					return []byte(tc.listing), nil
				}
				return []byte(args[len(args)-1]), nil
			})

			got, err := readClipType(context.Background(), wl, tc.want)
			if err != nil || string(got) != tc.wantRead {
				t.Fatalf("readClipType() = %q, %v; want a read of %q", got, err, tc.wantRead)
			}
		})
	}
}

func TestReadClipboardImageDarwinNoOsascript(t *testing.T) {
	stubClipRun(t, "darwin", func(name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("start %s: %w", name, exec.ErrNotFound)
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardTool", err)
	}
	if want := "no clipboard tool found: osascript"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestReadClipboardImageLinuxPrefersWlPaste(t *testing.T) {
	calls := stubLinuxClip(t, map[string]map[string][]byte{
		"wl-paste": {"image/png": testPNG},
		"xclip":    {"image/png": testPNG},
	}, nil)

	if _, err := readClipboardImage(context.Background()); err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if want := "wl-paste:list,wl-paste:image/png"; strings.Join(*calls, ",") != want {
		t.Fatalf("calls = %v, want %s", *calls, want)
	}
}

func TestReadClipboardImageRejectsNonImages(t *testing.T) {
	for name, data := range map[string][]byte{
		"text": []byte("hello"),
		"pdf":  []byte("%PDF-1.7 binary"),
	} {
		t.Run(name, func(t *testing.T) {
			stubLinuxClip(t, map[string]map[string][]byte{
				"wl-paste": {"image/png": data},
				"xclip":    {"image/png": data},
			}, nil)

			if _, err := readClipboardImage(context.Background()); !errors.Is(err, errNoClipboardImage) {
				t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
			}
		})
	}
}

func TestReadClipboardImageAcceptsImageTypes(t *testing.T) {
	for typ, data := range map[string][]byte{
		"image/png":  testPNG,
		"image/jpeg": testJPEG,
		"image/gif":  testGIF,
		"image/webp": testWEBP,
	} {
		t.Run(typ, func(t *testing.T) {
			stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {typ: data}}, nil)
			got, err := readClipboardImage(context.Background())
			if err != nil {
				t.Fatalf("readClipboardImage() error = %v", err)
			}
			if !bytes.Equal(got, data) {
				t.Fatalf("readClipboardImage() bytes differ")
			}
		})
	}
}

func TestReadClipboardImageDarwinWritesTempFile(t *testing.T) {
	var tmpPath string
	stubClipRun(t, "darwin", func(name string, args ...string) ([]byte, error) {
		if name != "osascript" {
			t.Fatalf("unexpected tool %q on darwin", name)
		}
		script := strings.Join(args, "\n")
		start := strings.Index(script, `POSIX file "`)
		if start < 0 {
			t.Fatalf("osascript script has no POSIX file path: %q", script)
		}
		rest := script[start+len(`POSIX file "`):]
		end := strings.Index(rest, `"`)
		if end < 0 {
			t.Fatalf("osascript script has no closing quote for path: %q", script)
		}
		tmpPath = rest[:end]
		if err := os.WriteFile(tmpPath, testPNG, 0o600); err != nil {
			t.Fatalf("write fake clipboard file: %v", err)
		}
		return nil, nil
	})

	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if !bytes.Equal(got, testPNG) {
		t.Fatalf("readClipboardImage() bytes differ from temp file")
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temp file %q not removed: stat err = %v", tmpPath, err)
	}
}

func TestReadClipboardImageDarwinNoImage(t *testing.T) {
	stubClipRun(t, "darwin", func(string, ...string) ([]byte, error) {
		return nil, errors.New("osascript: can't make some data into the expected type")
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
	}
}

// noisePNG is a w×h PNG of random pixels, which does not compress.
func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.Uint32())
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFitImageShrinksOversizedImageToJPEG(t *testing.T) {
	data := noisePNG(t, 512, 512)
	limit := len(data) / 8
	got, err := fitImage(data, limit)
	if err != nil {
		t.Fatalf("fitImage() error = %v", err)
	}
	if len(got) > limit || http.DetectContentType(got) != "image/jpeg" {
		t.Fatalf("got %d bytes of %s, want a JPEG of at most %d", len(got), http.DetectContentType(got), limit)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got))
	if err != nil || cfg.Width < minImageEdge {
		t.Fatalf("decoded %+v, %v; want a JPEG at least %dpx wide", cfg, err, minImageEdge)
	}
}

func TestFitImageKeepsImageUnderLimit(t *testing.T) {
	data := noisePNG(t, 64, 64)
	got, err := fitImage(data, len(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("fitImage() = %d bytes, %v; want the image unchanged", len(got), err)
	}
}

func TestFitImageFailsOnUndecodableBlob(t *testing.T) {
	data := append(slices.Clone(testPNG), make([]byte, 1024)...)
	if _, err := fitImage(data, 512); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("fitImage() error = %v, want errImageTooLarge", err)
	}
}

func TestFitImageFailsAtFloor(t *testing.T) {
	data := noisePNG(t, 256, 256)
	if _, err := fitImage(data, 1024); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("fitImage() error = %v, want errImageTooLarge", err)
	}
}

// readClipPNG reads the clipboard image and fails unless it is a PNG.
func readClipPNG(t *testing.T) []byte {
	t.Helper()
	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if ct := http.DetectContentType(got); ct != "image/png" {
		t.Fatalf("content type = %s, want image/png", ct)
	}
	return got
}

func TestReadClipboardImageConvertsBMPToPNG(t *testing.T) {
	stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {"image/bmp": testBMP(t, 64, 32)}}, nil)

	got := readClipPNG(t)
	cfg, err := png.DecodeConfig(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 64 || cfg.Height != 32 {
		t.Fatalf("size = %dx%d, want 64x32", cfg.Width, cfg.Height)
	}
}

func TestReadClipboardImageBrowserCopyPicksBMP(t *testing.T) {
	calls := stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {
		"text/html": []byte(`<img src="data:image/png;base64,AAAA">`),
		"image/bmp": testBMP(t, 8, 8),
	}}, nil)

	readClipPNG(t)
	assertNoRead(t, *calls, "text/html")
}

func TestReadClipboardImageConvertsOversizedBMP(t *testing.T) {
	bmpData := testBMP(t, 2000, 1500)
	if len(bmpData) <= api.MaxUploadSize {
		t.Fatalf("test BMP is %d bytes, want > %d", len(bmpData), api.MaxUploadSize)
	}
	stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {"image/bmp": bmpData}}, nil)

	got := readClipPNG(t)
	fit, err := fitImage(got, api.MaxUploadSize)
	if err != nil {
		t.Fatalf("fitImage() error = %v", err)
	}
	if len(fit) > api.MaxUploadSize {
		t.Fatalf("fitted size = %d, want <= %d", len(fit), api.MaxUploadSize)
	}
}

func TestReadClipboardImageCorruptBMP(t *testing.T) {
	// The whole header, truncated pixels.
	stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {"image/bmp": testBMP(t, 64, 64)[:200]}}, nil)

	if _, err := readClipboardImage(context.Background()); !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("error = %v, want errNoClipboardImage", err)
	}
}

func TestReadClipboardTextIgnoresHTML(t *testing.T) {
	calls := stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {
		"text/html": []byte("<html><body><img src=\"blob:x\"></body></html>"),
		"image/bmp": testBMP(t, 8, 8),
	}}, nil)

	text, err := readClipboardTextExec()
	if err != nil || text != "" {
		t.Fatalf("readClipboardTextExec() = %q, %v; want empty, nil", text, err)
	}
	assertNoRead(t, *calls, "text/html")
}

func TestReadClipboardTextReads(t *testing.T) {
	wlFails := map[string]error{"wl-paste": errors.New("Failed to connect to a Wayland server")}
	for name, tc := range map[string]struct {
		offers   map[string]map[string][]byte
		listErrs map[string]error
		readAll  string // atotto's text; "" means atotto must not run
		want     string
	}{
		"prefers utf-8 plain": {offers: map[string]map[string][]byte{"wl-paste": {
			"text/plain;charset=utf-8": []byte("héllo"),
			"STRING":                   []byte("h?llo"),
		}}, want: "héllo"},
		"falls back to uri-list": {offers: map[string]map[string][]byte{"wl-paste": {
			"text/uri-list": []byte("file:///tmp/a.txt"),
			"text/html":     []byte("<a>"),
		}}, want: "file:///tmp/a.txt"},
		"falls back to xclip": {
			offers:   map[string]map[string][]byte{"xclip": {"UTF8_STRING": []byte("hi")}},
			listErrs: wlFails, want: "hi",
		},
		// xsel or Termux.
		"no tools, atotto reads": {readAll: "from xsel", want: "from xsel"},
		// WSL without WSLg: wl-paste cannot reach a Wayland server, xclip is missing.
		"tools fail, atotto reads": {listErrs: wlFails, readAll: "from powershell", want: "from powershell"},
	} {
		t.Run(name, func(t *testing.T) {
			stubLinuxClip(t, tc.offers, tc.listErrs)
			stubClipReadAll(t, func() (string, error) {
				if tc.readAll == "" {
					t.Fatal("atotto ran")
				}
				return tc.readAll, nil
			})

			text, err := readClipboardTextExec()
			if err != nil || text != tc.want {
				t.Fatalf("readClipboardTextExec() = %q, %v; want %q", text, err, tc.want)
			}
		})
	}
}

// stubClipReadAll replaces clipReadAll for one test, so the real atotto
// reader never runs.
func stubClipReadAll(t *testing.T, fn func() (string, error)) {
	t.Helper()
	old := clipReadAll
	clipReadAll = fn
	t.Cleanup(func() { clipReadAll = old })
}

func TestReadClipboardTextNoToolsInstalled(t *testing.T) {
	stubLinuxClip(t, nil, nil)
	stubClipReadAll(t, func() (string, error) { return "", errors.New("no clipboard utilities") })

	if _, err := readClipboardTextExec(); !errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardTextExec() error = %v, want errNoClipboardTool", err)
	}
}

func TestReadClipboardTextToolsFailReadAllFailsIsError(t *testing.T) {
	// SSH without a display: wl-paste is installed but cannot connect.
	stubLinuxClip(t, nil, map[string]error{"wl-paste": errors.New("Failed to connect to a Wayland server")})
	readAllErr := errors.New("No clipboard utilities available")
	stubClipReadAll(t, func() (string, error) { return "", readAllErr })

	if _, err := readClipboardTextExec(); !errors.Is(err, readAllErr) {
		t.Fatalf("readClipboardTextExec() error = %v, want the atotto error", err)
	}
}

func TestReadClipboardTextEmptyClipboardIsSilent(t *testing.T) {
	for tool, msg := range map[string]string{
		"wl-paste": "Nothing is copied\n",
		"xclip":    "Error: target TARGETS not available\n",
	} {
		t.Run(tool, func(t *testing.T) {
			stubLinuxClip(t, nil, map[string]error{tool: &exec.ExitError{Stderr: []byte(msg)}})
			stubClipReadAll(t, func() (string, error) {
				t.Fatal("atotto read an empty clipboard")
				return "", nil
			})

			text, err := readClipboardTextExec()
			if err != nil || text != "" {
				t.Fatalf("readClipboardTextExec() = %q, %v; want empty, nil", text, err)
			}
		})
	}
}

func TestReadClipboardImageEmptyClipboard(t *testing.T) {
	stubLinuxClip(t, nil, map[string]error{"wl-paste": &exec.ExitError{Stderr: []byte("Nothing is copied\n")}})

	if _, err := readClipboardImage(context.Background()); !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("error = %v, want errNoClipboardImage", err)
	}
}

func TestReadClipboardTextNonLinuxUsesReadAll(t *testing.T) {
	stubClipRun(t, "darwin", func(name string, args ...string) ([]byte, error) {
		t.Fatalf("clipRun called: %s %v", name, args)
		return nil, nil
	})
	stubClipReadAll(t, func() (string, error) { return "mac text", nil })

	text, err := readClipboardTextExec()
	if err != nil || text != "mac text" {
		t.Fatalf("readClipboardTextExec() = %q, %v; want mac text", text, err)
	}
}

// putBMPHeader writes the file header and a 40-byte BITMAPINFOHEADER to b.
func putBMPHeader(b []byte, w, h, bpp, compression, offBits int) {
	le := binary.LittleEndian
	copy(b, "BM")
	le.PutUint32(b[2:], uint32(len(b)))
	le.PutUint32(b[10:], uint32(offBits))
	le.PutUint32(b[14:], 40)
	le.PutUint32(b[18:], uint32(w))
	le.PutUint32(b[22:], uint32(h))
	le.PutUint16(b[26:], 1)
	le.PutUint16(b[28:], uint16(bpp))
	le.PutUint32(b[30:], uint32(compression))
	le.PutUint32(b[34:], uint32(len(b)-offBits))
}

// testBitfieldsBMP is a w×h single-color 32-bit BI_BITFIELDS BMP with the
// default masks and a 40-byte header, as WSLg writes it.
func testBitfieldsBMP(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	const offBits = 66
	size := offBits + w*h*4
	b := make([]byte, size)
	putBMPHeader(b, w, h, 32, 3, offBits)
	le := binary.LittleEndian
	le.PutUint32(b[54:], 0x00ff0000)
	le.PutUint32(b[58:], 0x0000ff00)
	le.PutUint32(b[62:], 0x000000ff)
	for i := offBits; i < size; i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = c.B, c.G, c.R, 0
	}
	return b
}

func TestReadClipboardImageConvertsBitfieldsBMP(t *testing.T) {
	stubLinuxClip(t, map[string]map[string][]byte{"wl-paste": {
		"image/bmp": testBitfieldsBMP(t, 4, 3, color.NRGBA{R: 200, G: 100, B: 50, A: 255}),
	}}, nil)

	got := readClipPNG(t)
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 3 {
		t.Fatalf("size = %dx%d, want 4x3", b.Dx(), b.Dy())
	}
	px := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	if px.R != 200 || px.G != 100 || px.B != 50 || px.A != 255 {
		t.Fatalf("pixel = %v, want R=200 G=100 B=50 A=255", px)
	}
}

func TestNormalizeBitfieldsBMPLeavesOtherMasks(t *testing.T) {
	data := testBitfieldsBMP(t, 4, 3, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	binary.LittleEndian.PutUint32(data[54:], 0x0000f800)
	want := bytes.Clone(data)

	if got := normalizeBitfieldsBMP(data); !bytes.Equal(got, want) {
		t.Fatal("normalizeBitfieldsBMP changed a BMP with non-default masks")
	}
}

func TestNormalizeBitfieldsBMPDoesNotMutateInput(t *testing.T) {
	data := testBitfieldsBMP(t, 4, 3, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	want := bytes.Clone(data)

	normalizeBitfieldsBMP(data)
	if !bytes.Equal(data, want) {
		t.Fatal("normalizeBitfieldsBMP mutated its input")
	}
}

func TestBMPToPNGRejectsOversizedHeader(t *testing.T) {
	data := testBMP(t, 4, 4)
	binary.LittleEndian.PutUint32(data[18:], 40000)
	binary.LittleEndian.PutUint32(data[22:], 40000)

	if _, err := bmpToPNG(data); !errors.Is(err, errImageTooLarge) {
		t.Fatalf("bmpToPNG() error = %v, want errImageTooLarge", err)
	}
}

func TestBMPToPNGAcceptsOneBitBMP(t *testing.T) {
	// 64x64 at 1 bpp: 8 bytes a row, fewer bytes than pixels.
	const w, h, palette = 64, 64, 8
	off := 54 + palette
	b := make([]byte, off+w/8*h)
	putBMPHeader(b, w, h, 1, 0, off)
	binary.LittleEndian.PutUint32(b[46:], 2) // colors used
	b[58], b[59], b[60] = 0xff, 0xff, 0xff

	if _, err := bmpToPNG(b); err != nil {
		t.Fatalf("bmpToPNG() error = %v, want a PNG", err)
	}
}
