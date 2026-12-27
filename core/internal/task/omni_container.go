package task

import (
	"encoding/base64"
	"encoding/binary"
	"io"
	"strings"
)

// Check the MP4 envelope while hashing the decoded bytes. This is deliberately
// a bounded structural check, not a codec or a second copy of the video.
func decodeOmniVideo(dst io.Writer, encoded string) bool {
	if !googleMediaEncoding(encoded) {
		return false
	}
	size := base64.StdEncoding.DecodedLen(len(encoded))
	size -= len(encoded) - len(strings.TrimRight(encoded, "="))
	source := base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(encoded))
	s := mp4Scan{boxesLeft: 4096}
	var ftyp, moov, mdat bool
	ok := s.boxes(io.TeeReader(source, dst), int64(size), func(kind string, body *io.LimitedReader) bool {
		switch kind {
		case "ftyp":
			if ftyp || body.N < 8 || body.N%4 != 0 {
				return false
			}
			ftyp = true
		case "moov":
			if moov || !s.movie(body) {
				return false
			}
			moov = true
		case "mdat":
			mdat = mdat || body.N > 0
		}
		return true
	})
	var tail [1]byte
	n, err := source.Read(tail[:])
	return ok && ftyp && moov && mdat && n == 0 && err == io.EOF
}

type mp4Scan struct {
	boxesLeft    int
	videoHandler bool
}

// Only descend into the known hierarchy moov/trak/mdia. A track must
// advertise its own video handler, not an arbitrary "vide" byte sequence.
func (s *mp4Scan) movie(movie *io.LimitedReader) bool {
	var header bool
	ok := s.boxes(movie, movie.N, func(kind string, body *io.LimitedReader) bool {
		switch kind {
		case "mvhd":
			header = body.N >= 100
		case "trak":
			return s.boxes(body, body.N, s.trackBox)
		}
		return true
	})
	return ok && header && s.videoHandler
}

func (s *mp4Scan) trackBox(kind string, body *io.LimitedReader) bool {
	return kind != "mdia" || s.boxes(body, body.N, s.mediaBox)
}

func (s *mp4Scan) mediaBox(kind string, body *io.LimitedReader) bool {
	if kind != "hdlr" {
		return true
	}
	var h [24]byte // version + flags, pre-defined, handler type, reserved
	if _, err := io.ReadFull(body, h[:]); err != nil {
		return false
	}
	if string(h[8:12]) == "vide" {
		s.videoHandler = true
	}
	return true
}

func (s *mp4Scan) boxes(r io.Reader, remaining int64, visit func(string, *io.LimitedReader) bool) bool {
	var header [8]byte
	for remaining > 0 {
		if remaining < 8 || s.boxesLeft == 0 {
			return false
		}
		s.boxesLeft--
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return false
		}
		size, prefix := int64(binary.BigEndian.Uint32(header[:4])), int64(8)
		kind := string(header[4:])
		switch size {
		case 0:
			size = remaining
		case 1:
			if remaining < 16 {
				return false
			}
			if _, err := io.ReadFull(r, header[:]); err != nil {
				return false
			}
			size, prefix = int64(binary.BigEndian.Uint64(header[:])), 16
		}
		if size < prefix || size > remaining {
			return false
		}
		body := &io.LimitedReader{R: r, N: size - prefix}
		if !visit(kind, body) {
			return false
		}
		if _, err := io.Copy(io.Discard, body); err != nil || body.N != 0 {
			return false
		}
		remaining -= size
	}
	return true
}
