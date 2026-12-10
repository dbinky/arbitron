package filesystem

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagFileHold_FenceWriter(t *testing.T) {
	ctx := context.Background()

	var (
		tokenA = uuid.MustParse("1f2e3d4c-5b6a-4978-8796-a5b6c7d8e9f0")
		tokenB = uuid.MustParse("0a1b2c3d-4e5f-4607-8a9b-0c1d2e3f4a5b")
	)
	fullFlag := `{"by":"ops@example.com","reason":"promotion","started_at":"2026-07-12T10:00:00Z","build":"1.2.3","token_id":"` + tokenA.String() + `"}`
	validFlagA := `{"token_id":"` + tokenA.String() + `"}`
	validFlagB := `{"token_id":"` + tokenB.String() + `"}`

	t.Run("contents", func(t *testing.T) {
		rows := []struct {
			name    string
			content string
			writer  uuid.UUID
		}{
			// Rows that name the writer.
			{"the full flag", fullFlag, tokenA},
			{"token_id alone", validFlagA, tokenA},
			{"unknown extra fields", `{"extra":"x","token_id":"` + tokenA.String() + `","count":7}`, tokenA},
			{"a trailing newline", fullFlag + "\n", tokenA},
			{"token_id as the first key", `{"token_id":"` + tokenA.String() + `","by":"ops"}`, tokenA},
			{"token_id as the last key", `{"by":"ops","token_id":"` + tokenA.String() + `"}`, tokenA},

			// Rows that give (true, uuid.Nil).
			{"an empty file", "", uuid.Nil},
			{"an empty object", "{}", uuid.Nil},
			{"the four original fields without token_id", `{"by":"o","reason":"r","started_at":"s","build":"b"}`, uuid.Nil},
			{"null as the value", `{"token_id":null}`, uuid.Nil},
			{"a number as the value", `{"token_id":123}`, uuid.Nil},
			{"an empty string as the value", `{"token_id":""}`, uuid.Nil},
			{"an object as the value", `{"token_id":{"a":1}}`, uuid.Nil},
			{"an array as the value", `{"token_id":[1,2]}`, uuid.Nil},
			{"an upper-case UUID", `{"token_id":"1F2E3D4C-5B6A-4978-8796-A5B6C7D8E9F0"}`, uuid.Nil},
			{"a UUID without hyphens", `{"token_id":"1f2e3d4c5b6a49788796a5b6c7d8e9f0"}`, uuid.Nil},
			{"a braced UUID", `{"token_id":"{1f2e3d4c-5b6a-4978-8796-a5b6c7d8e9f0}"}`, uuid.Nil},
			{"a UUID with a leading and trailing space", `{"token_id":" ` + tokenA.String() + ` "}`, uuid.Nil},
			{"the nil UUID", `{"token_id":"00000000-0000-0000-0000-000000000000"}`, uuid.Nil},
			{"a truncated object", `{"token_id":"` + tokenA.String() + `","by":`, uuid.Nil},
			{"two objects", validFlagA + validFlagB, uuid.Nil},
			{"a JSON array", `[` + validFlagA + `]`, uuid.Nil},
			{"a JSON string", `"maintenance hold"`, uuid.Nil},

			// Rows, bytes.
			{"invalid UTF-8 inside the reason string", `{"reason":"bad byte ` + "\xff" + `","token_id":"` + tokenA.String() + `"}`, uuid.Nil},
			{"invalid UTF-8 inside an unknown key", `{"zzz":"` + "\xff" + `","token_id":"` + tokenA.String() + `"}`, uuid.Nil},
			{"a lone continuation byte after the closing brace", validFlagA + "\x80", uuid.Nil},
			{"an out-of-range float in an unread field", `{"token_id":"` + tokenA.String() + `","big":1e999}`, tokenA},
			{"a 40-digit integer in an unread field", `{"token_id":"` + tokenA.String() + `","big":1234567890123456789012345678901234567890}`, tokenA},

			// Rows, keys.
			{"token_id twice, A then B", validFlagA[:len(validFlagA)-1] + `,"token_id":"` + tokenB.String() + `"}`, uuid.Nil},
			{"token_id twice, B then A", validFlagB[:len(validFlagB)-1] + `,"token_id":"` + tokenA.String() + `"}`, uuid.Nil},
			{"token_id twice with the same id", validFlagA[:len(validFlagA)-1] + `,"token_id":"` + tokenA.String() + `"}`, uuid.Nil},
			{"TOKEN_ID alone", `{"TOKEN_ID":"` + tokenA.String() + `"}`, uuid.Nil},
			{"Token_Id alone", `{"Token_Id":"` + tokenA.String() + `"}`, uuid.Nil},
			{"token_id valid beside TOKEN_ID", validFlagA[:len(validFlagA)-1] + `,"TOKEN_ID":"` + tokenB.String() + `"}`, uuid.Nil},
			{"token_id nested inside another field", `{"meta":{"token_id":"` + tokenA.String() + `"}}`, uuid.Nil},
			{"trailing garbage after the closing brace", validFlagA + "x", uuid.Nil},
			{"token_id nested inside an array value", `{"a":[{"token_id":"` + tokenA.String() + `"}]}`, uuid.Nil},
			{"a nested token_id beside a valid top-level one", `{"meta":{"token_id":"` + tokenB.String() + `"},"token_id":"` + tokenA.String() + `"}`, tokenA},
			{"token_id only as another key's value", `{"reason":"token_id"}`, uuid.Nil},
		}
		for _, row := range rows {
			t.Run(row.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "flag")
				require.NoError(t, os.WriteFile(path, []byte(row.content), 0o600))
				hold := NewFlagFileHold(path)
				held, writer := hold.FenceWriter(ctx)
				assert.True(t, held, "the flag exists, so the hold is on")
				assert.Equal(t, row.writer, writer)
			})
		}
	})

	t.Run("size", func(t *testing.T) {
		base := `{"token_id":"` + tokenA.String() + `","by":"ops"}`
		pad := func(n int) []byte {
			b := make([]byte, n)
			copy(b, base)
			for i := len(base); i < n; i++ {
				b[i] = ' '
			}
			return b
		}

		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.WriteFile(path, pad(65536), 0o600))
		held, writer := NewFlagFileHold(path).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, tokenA, writer, "a flag of exactly 65536 bytes names the writer")

		path = filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.WriteFile(path, pad(65537), 0o600))
		held, writer = NewFlagFileHold(path).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer, "a flag over 65536 bytes names no writer")
	})

	t.Run("a directory names no writer", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.Mkdir(path, 0o700))
		held, writer := NewFlagFileHold(path).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("a dangling symlink names no writer", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.Symlink("gone", path))
		held, writer := NewFlagFileHold(path).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("a symlink to a valid flag file names no writer", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		require.NoError(t, os.WriteFile(target, []byte(validFlagA), 0o600))
		path := filepath.Join(dir, "flag")
		require.NoError(t, os.Symlink(target, path))
		held, writer := NewFlagFileHold(path).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("a path whose parent is a regular file names no writer", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "parent")
		require.NoError(t, os.WriteFile(parent, nil, 0o600))
		held, writer := NewFlagFileHold(filepath.Join(parent, "flag")).FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("a FIFO with no writer is refused without blocking", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, syscall.Mkfifo(path, 0o600))
		hold := NewFlagFileHold(path)

		var (
			held   bool
			writer uuid.UUID
			done   = make(chan struct{})
		)
		go func() {
			defer close(done)
			held, writer = hold.FenceWriter(ctx)
		}()
		select {
		case <-done:
			assert.True(t, held)
			assert.Equal(t, uuid.Nil, writer)
		case <-time.After(2 * time.Second):
			t.Fatal("FenceWriter blocked on the FIFO")
		}
	})

	t.Run("an unreadable flag names no writer", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.WriteFile(path, []byte(validFlagA), 0o600))
		hold := NewFlagFileHold(path)
		hold.readFlag = func() ([]byte, error) {
			return nil, fs.ErrPermission
		}
		held, writer := hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("an absent path is clear and reads nothing", func(t *testing.T) {
		hold := NewFlagFileHold(filepath.Join(t.TempDir(), "absent"))
		calls := 0
		hold.readFlag = func() ([]byte, error) {
			calls++
			return nil, nil
		}
		held, writer := hold.FenceWriter(ctx)
		assert.False(t, held)
		assert.Equal(t, uuid.Nil, writer)
		assert.Zero(t, calls, "the read seam is never called when the hold is off")
	})

	t.Run("a flag removed between Held and the read fails closed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "flag")
		require.NoError(t, os.WriteFile(path, []byte(validFlagA), 0o600))
		hold := NewFlagFileHold(path)
		hold.readFlag = func() ([]byte, error) {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			return nil, fs.ErrNotExist
		}
		held, writer := hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)

		held, writer = hold.FenceWriter(ctx)
		assert.False(t, held, "the removed flag is clear on the next call")
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("a replaced flag is read live on every call", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "flag")
		hold := NewFlagFileHold(path)
		replace := func(content string) {
			tmp := filepath.Join(dir, "flag.tmp")
			require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
			require.NoError(t, os.Rename(tmp, path))
		}

		replace(validFlagA)
		held, writer := hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, tokenA, writer)

		replace(validFlagB)
		held, writer = hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, tokenB, writer, "the replacement is visible without a restart")

		replace(`{}`)
		held, writer = hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)

		require.NoError(t, os.Remove(path))
		held, writer = hold.FenceWriter(ctx)
		assert.False(t, held)
		assert.Equal(t, uuid.Nil, writer)
	})

	t.Run("one warning per malformed episode, never the contents", func(t *testing.T) {
		previous := slog.Default()
		var logs bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(previous) })

		path := filepath.Join(t.TempDir(), "flag")
		hold := NewFlagFileHold(path)
		write := func(content string) {
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		}

		malformed := `{"reason":"arb-secret-marker-9f2c","token_id":"not-a-uuid"}`

		write(malformed)
		held, writer := hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, uuid.Nil, writer)

		write(malformed)
		hold.FenceWriter(ctx)
		assert.Equal(t, 1, strings.Count(logs.String(), "level=WARN"),
			"repeated malformed reads in one episode log once")

		write(validFlagA)
		held, writer = hold.FenceWriter(ctx)
		assert.True(t, held)
		assert.Equal(t, tokenA, writer)

		write(malformed)
		hold.FenceWriter(ctx)
		assert.Equal(t, 2, strings.Count(logs.String(), "level=WARN"),
			"a new malformed episode logs again after a read that named a writer")

		assert.NotContains(t, logs.String(), "arb-secret-marker-9f2c",
			"the flag file's contents are never logged")
		assert.NotContains(t, logs.String(), tokenA.String(),
			"the named token id is never logged")
	})

	t.Run("concurrent FenceWriter and Held callers are race-free", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "flag")
		hold := NewFlagFileHold(path)

		var wg sync.WaitGroup
		var failed atomic.Bool
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 100; j++ {
					_, _ = hold.FenceWriter(ctx)
					_ = hold.Held(ctx)
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if err := os.WriteFile(path, []byte(validFlagA), 0o600); err != nil {
					failed.Store(true)
					return
				}
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					failed.Store(true)
					return
				}
			}
		}()
		wg.Wait()
		assert.False(t, failed.Load())
	})
}
