package filesystem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/google/uuid"
)

// flagFileMaxBytes bounds the flag file a fence read accepts: a larger file
// names no writer.
const flagFileMaxBytes = 65536

// FenceWriter reports whether the maintenance hold is on and, when it is, the
// one API token the flag file names as the writer allowed to write workflow
// and library files. The hold is off exactly when Held says so, and then
// nothing is read. While it is on, the flag file is read live on every call
// (nothing is cached) and a writer is named only when the file is a regular
// file of at most 65536 bytes holding exactly one JSON object whose top level
// holds exactly one key "token_id" (spelled exactly, with no case-folded twin)
// whose value is a JSON string carrying a canonical, lower-case, hyphenated,
// non-nil UUID. Every other file, and every read error, answers
// (true, uuid.Nil): held, with nobody allowed to write.
func (h *FlagFileHold) FenceWriter(ctx context.Context) (bool, uuid.UUID) {
	if !h.Held(ctx) {
		h.resetFenceWarning()
		return false, uuid.Nil
	}
	read := h.readFlag
	if read == nil {
		read = h.boundedRead
	}
	data, err := read()
	if err != nil {
		h.warnFenceOnce(fmt.Errorf("cannot read the flag file: %w", err))
		return true, uuid.Nil
	}
	id, ok := fenceWriterToken(data)
	if !ok {
		h.warnFenceOnce(errors.New("the flag file is malformed or names no valid writer"))
		return true, uuid.Nil
	}
	h.resetFenceWarning()
	return true, id
}

// boundedRead opens the flag file read-only, without following symlinks and
// without blocking, and returns at most flagFileMaxBytes of it. Anything but
// a regular file of at most that size, and any read past the limit, is an
// error; a FIFO, socket, device, directory or symlink is refused without
// being read.
func (h *FlagFileHold) boundedRead() ([]byte, error) {
	f, err := os.OpenFile(h.path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("flag file is not a regular file")
	}
	if fi.Size() > flagFileMaxBytes {
		return nil, fmt.Errorf("flag file is larger than %d bytes", flagFileMaxBytes)
	}
	buf := make([]byte, flagFileMaxBytes+1)
	total := 0
	for total <= flagFileMaxBytes {
		n, err := f.Read(buf[total:])
		total += n
		if total > flagFileMaxBytes {
			return nil, fmt.Errorf("flag file is larger than %d bytes", flagFileMaxBytes)
		}
		if err == io.EOF {
			return buf[:total], nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("flag file is larger than %d bytes", flagFileMaxBytes)
}

// fenceWriterToken walks the flag file's bytes and returns the token id they
// name. ok is true only when the bytes are valid UTF-8 and exactly one JSON
// object followed by nothing but white space, whose top level holds exactly
// one key "token_id" - spelled exactly, with no case-folded twin - whose value
// is a JSON string that uuid.Parse accepts and that equals its parsed,
// canonical form byte for byte, and that is not the nil UUID. The decoder
// walks tokens with UseNumber, so a number in an unread field is taken as
// written and never parsed as a float; a key folded inside a nested object
// does not count.
func fenceWriterToken(data []byte) (uuid.UUID, bool) {
	if !utf8.Valid(data) {
		return uuid.Nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return uuid.Nil, false
	}
	var (
		depth     = 1
		expectKey = true
		matches   int
		writer    string
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return uuid.Nil, false
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 1 {
					expectKey = true
				}
			}
		case string:
			if depth != 1 {
				continue
			}
			if !expectKey {
				expectKey = true
				continue
			}
			if !strings.EqualFold(t, "token_id") {
				expectKey = false
				continue
			}
			if t != "token_id" {
				return uuid.Nil, false
			}
			matches++
			if matches > 1 {
				return uuid.Nil, false
			}
			val, err := dec.Token()
			if err != nil {
				return uuid.Nil, false
			}
			s, isString := val.(string)
			if !isString {
				return uuid.Nil, false
			}
			writer = s
			expectKey = true
		default:
			if depth == 1 {
				expectKey = true
			}
		}
	}
	if matches != 1 {
		return uuid.Nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(writer)
	if err != nil || id == uuid.Nil || id.String() != writer {
		return uuid.Nil, false
	}
	return id, true
}

// resetFenceWarning closes an open fence-read episode after a call that found
// no hold or named a writer, so a later malformed or unreadable read logs
// again.
func (h *FlagFileHold) resetFenceWarning() {
	h.mu.Lock()
	h.fenceWarned = false
	h.mu.Unlock()
}

// warnFenceOnce logs the first failure of a fence-read episode and suppresses
// repeats. The flag file's contents are never logged.
func (h *FlagFileHold) warnFenceOnce(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fenceWarned {
		return
	}
	h.fenceWarned = true
	slog.Warn("maintenance hold: the flag file names no valid writer; workflow and library writes are refused",
		"path", h.path, "error", err)
}
