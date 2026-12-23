package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Some extensions of photos and videos are also used for other files: .ts for
// TypeScript, .mod for Go modules and .raw for disk images. Those files count as
// photos or videos only if their content starts like one.

// contentFitsExtension reports whether path, if its extension is one of those,
// holds a photo or video. It is true for a file that can't be read, so that the
// problem is reported when the file is used, and for a name without a file.
func (ses *session) contentFitsExtension(path string) bool {
	var fits func(head []byte) bool
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ts":
		fits = isTransportStream
	case ".mod":
		fits = func(head []byte) bool { return isProgramStream(head) || isTransportStream(head) }
	case ".raw":
		fits = isTIFFBased
	default:
		return true
	}
	real := ses.realPath(path)
	// Opening a pipe would wait for a writer.
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		return true
	}
	f, err := os.Open(real)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, 4096)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return true
	}
	return fits(head[:n])
}

// isTransportStream looks for the sync byte that starts every MPEG-TS packet. A
// recording can begin partway through a packet. Packets are 188 bytes, or 192
// with a timestamp.
func isTransportStream(head []byte) bool {
	const syncByte, minPackets = 0x47, 4
	for _, size := range []int{188, 192} {
		for start := 0; start < size && start+(minPackets-1)*size < len(head); start++ {
			i := start
			for i < len(head) && head[i] == syncByte {
				i += size
			}
			if i >= len(head) {
				return true
			}
		}
	}
	return false
}

// isProgramStream recognises MPEG-PS, which camcorders save as .mod.
func isProgramStream(head []byte) bool {
	return bytes.HasPrefix(head, []byte{0, 0, 1, 0xBA})
}

// isTIFFBased recognises the byte order mark that TIFF-based raw photos, such
// as Panasonic's and Leica's .raw, start with.
func isTIFFBased(head []byte) bool {
	return bytes.HasPrefix(head, []byte("II")) || bytes.HasPrefix(head, []byte("MM"))
}
