package task

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"testing"
)

// One original, silent black frame. The tests read the committed 840-byte
// fixture so ffmpeg is not a runtime or CI dependency.
// ffmpeg -f lavfi -i color=black:s=16x16:r=1 -frames:v 1 -an -vcodec mpeg4 -movflags +faststart -map_metadata -1 -fflags +bitexact -flags:v +bitexact testdata/omni.mp4
func TestVertexOmniContainer(t *testing.T) {
	clip, err := os.ReadFile("testdata/omni.mp4")
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.StdEncoding.EncodeToString
	for _, extra := range []string{"", "\x00\x00\x00\x08free", "\x00\x00\x00\x00free?", "\x00\x00\x00\x01free\x00\x00\x00\x00\x00\x00\x00\x10"} {
		src := append(clip, extra...)
		var got bytes.Buffer
		if !decodeOmniVideo(&got, encode(src)) || !bytes.Equal(got.Bytes(), src) {
			t.Errorf("rejected valid container or incomplete digest input; tail %q", extra)
		}
	}
	for i := 0; i < len(clip); i++ {
		if decodeOmniVideo(io.Discard, encode(clip[:i])) {
			t.Fatalf("accepted truncated clip at %d", i)
		}
	}
	for _, s := range []string{
		encode(append(clip, bytes.Repeat([]byte("\x00\x00\x00\x08free"), 4096)...)),
		encode(clip) + "====", encode(clip) + "\r\n\r\n", encode(clip) + "YQ==YQ==",
		encode(append(clip, "\x00\x00\x00\x01free"...)),
	} {
		if decodeOmniVideo(io.Discard, s) {
			t.Fatal("accepted malformed or excessive boxes")
		}
	}
}

func FuzzOmniContainer(f *testing.F) {
	clip, err := os.ReadFile("testdata/omni.mp4")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(clip)
	f.Add([]byte("\x00\x00\x00\x01moov"))
	f.Add([]byte("bad"))
	f.Fuzz(func(t *testing.T, original []byte) {
		if len(original) > 128<<10 {
			t.Skip()
		}
		var got bytes.Buffer
		if decodeOmniVideo(&got, base64.StdEncoding.EncodeToString(original)) && !bytes.Equal(got.Bytes(), original) {
			t.Fatal("validated clip differs from digest input")
		}
	})
}
