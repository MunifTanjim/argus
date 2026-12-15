package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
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

func TestReadClipboardImageLinuxFallsBackToXclip(t *testing.T) {
	var calls []string
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name)
		if name == "wl-paste" {
			return nil, errors.New("wl-paste: not found")
		}
		return testPNG, nil
	})

	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if !bytes.Equal(got, testPNG) {
		t.Fatalf("readClipboardImage() bytes differ from xclip output")
	}
	if strings.Join(calls, ",") != "wl-paste,xclip" {
		t.Fatalf("tools run = %v, want wl-paste then xclip", calls)
	}
}

func TestReadClipboardImageLinuxNoToolsInstalled(t *testing.T) {
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("start %s: %w", name, exec.ErrNotFound)
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardTool", err)
	}
	if want := "no clipboard tool found: install wl-clipboard or xclip"; err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestReadClipboardImageLinuxOneToolMissing(t *testing.T) {
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		if name == "wl-paste" {
			return nil, fmt.Errorf("start %s: %w", name, exec.ErrNotFound)
		}
		return nil, errors.New("exit status 1")
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
	}
	if errors.Is(err, errNoClipboardTool) {
		t.Fatalf("readClipboardImage() reported a missing tool although xclip ran")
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
	var calls []string
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name)
		return testPNG, nil
	})

	if _, err := readClipboardImage(context.Background()); err != nil {
		t.Fatalf("readClipboardImage() error = %v", err)
	}
	if strings.Join(calls, ",") != "wl-paste" {
		t.Fatalf("tools run = %v, want only wl-paste", calls)
	}
}

func TestReadClipboardImageRejectsText(t *testing.T) {
	stubClipRun(t, "linux", func(name string, args ...string) ([]byte, error) {
		return []byte("hello"), nil
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
	}
}

func TestReadClipboardImageAcceptsImageTypes(t *testing.T) {
	for name, data := range map[string][]byte{
		"png":  testPNG,
		"jpeg": testJPEG,
		"gif":  testGIF,
		"webp": testWEBP,
	} {
		t.Run(name, func(t *testing.T) {
			stubClipRun(t, "linux", func(string, ...string) ([]byte, error) {
				return data, nil
			})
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

func TestReadClipboardImageRejectsNonImageFormats(t *testing.T) {
	stubClipRun(t, "linux", func(string, ...string) ([]byte, error) {
		return []byte("%PDF-1.7 binary"), nil
	})

	_, err := readClipboardImage(context.Background())
	if !errors.Is(err, errNoClipboardImage) {
		t.Fatalf("readClipboardImage() error = %v, want errNoClipboardImage", err)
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
