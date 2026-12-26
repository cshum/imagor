package seekstream

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingReadCloser struct {
	reader     io.Reader
	closeCount atomic.Int32
	closed     chan struct{}
	closeOnce  sync.Once
}

func newCountingReadCloser(reader io.Reader) *countingReadCloser {
	return &countingReadCloser{
		reader: reader,
		closed: make(chan struct{}),
	}
}

func (r *countingReadCloser) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

func (r *countingReadCloser) Close() error {
	r.closeCount.Add(1)
	r.closeOnce.Do(func() { close(r.closed) })
	return nil
}

type scriptedReadCloser struct {
	steps []readStep
	index int
}

type readStep struct {
	data []byte
	err  error
}

func (r *scriptedReadCloser) Read(p []byte) (int, error) {
	if r.index >= len(r.steps) {
		return 0, io.EOF
	}
	step := r.steps[r.index]
	r.index++
	n := copy(p, step.data)
	return n, step.err
}

func (r *scriptedReadCloser) Close() error { return nil }

func doSeekStreamTests(t *testing.T, buffer Buffer) {
	buf := []byte("0123456789")
	source := io.NopCloser(bytes.NewReader(buf))
	rs := New(source, buffer)

	tests := []struct {
		off     int64
		seek    int
		n       int
		len     int
		size    int
		want    string
		wantpos int64
		readerr error
		seekerr string
	}{
		{seek: -1, n: 3, size: 3, want: "012"},
		{seek: -1, n: 2, size: 5, want: "34"},
		{seek: io.SeekCurrent, off: 1, n: 1, size: 7, want: "6"},
		{seek: io.SeekCurrent, off: -1, n: 2, size: 8, want: "67"},
		{seek: io.SeekStart, off: 2, n: 2, len: 4, size: 8, want: "23"},
		{seek: io.SeekEnd, off: -2, n: 20, size: 10, want: "89"},
		{seek: io.SeekStart, off: 20, n: 2, size: 10, readerr: io.EOF},
		{seek: io.SeekStart, off: 0, n: 20, size: 10, want: "0123456789"},
		{seek: io.SeekStart, off: 1, n: 1, len: 8, size: 10, want: "1"},
		{seek: io.SeekCurrent, off: 1, wantpos: 3, n: 2, len: 5, size: 10, want: "34"},
		{seek: io.SeekStart, off: -1, len: 5, size: 10, seekerr: "invalid argument"},
		{seek: io.SeekStart, off: 1 << 33, wantpos: 1 << 33, size: 10, readerr: io.EOF},
		{seek: io.SeekCurrent, off: 1, wantpos: 1<<33 + 1, size: 10, readerr: io.EOF},
		{seek: io.SeekStart, n: 5, len: 5, size: 10, want: "01234"},
		{seek: io.SeekCurrent, n: 5, len: 0, size: 10, want: "56789"},
		{seek: io.SeekEnd, off: -1, n: 1, wantpos: 9, len: 0, size: 10, want: "9"},
	}

	for i, tt := range tests {
		if tt.seek >= 0 {
			pos, err := rs.Seek(tt.off, tt.seek)
			if err == nil && tt.seekerr != "" {
				t.Errorf("%d. want seek error %q", i, tt.seekerr)
				continue
			}
			if err != nil && !strings.Contains(err.Error(), tt.seekerr) {
				t.Errorf("%d. seek error = %q; want contains %q", i, err.Error(), tt.seekerr)
				continue
			}
			if tt.wantpos != 0 && tt.wantpos != pos {
				t.Errorf("%d. pos = %d, want %d", i, pos, tt.wantpos)
			}
		}
		buf := make([]byte, tt.n)
		n, err := rs.Read(buf)
		if err != tt.readerr {
			t.Errorf("%d. read = %v; want %v", i, err, tt.readerr)
			continue
		}
		got := string(buf[:n])
		if got != tt.want {
			t.Errorf("%d. got %q; want %q", i, got, tt.want)
		}
		assert.Equal(t, tt.len, rs.Len())
		assert.Equal(t, tt.size, int(rs.Size()))
	}
	n64, err := rs.Seek(0, io.SeekEnd)
	assert.NoError(t, err)
	assert.Equal(t, int64(10), n64)

	assert.NoError(t, rs.Close())

	n64, err = rs.Seek(0, 0)
	assert.Equal(t, io.ErrClosedPipe, err)
	assert.Empty(t, n64)

	b := make([]byte, 1)
	n, err := rs.Read(b)
	assert.Equal(t, io.ErrClosedPipe, err)
	assert.Empty(t, n)
	assert.Empty(t, b[0])
}

func TestSeekStream_TempFileBuffer(t *testing.T) {
	buffer, err := NewTempFileBuffer("", "imagor-")
	require.NoError(t, err)
	doSeekStreamTests(t, buffer)
}

func TestSeekStream_MemoryBuffer(t *testing.T) {
	doSeekStreamTests(t, NewMemoryBuffer(10))
}

func TestSeekStream_SeekPastBufferedDataAfterRewind(t *testing.T) {
	const data = "0123456789"
	rs := New(io.NopCloser(strings.NewReader(data)), NewMemoryBuffer(int64(len(data))))
	t.Cleanup(func() { assert.NoError(t, rs.Close()) })

	_, err := io.ReadFull(rs, make([]byte, 4))
	require.NoError(t, err)
	_, err = rs.Seek(1, io.SeekStart)
	require.NoError(t, err)
	_, err = rs.Seek(7, io.SeekStart)
	require.NoError(t, err)

	_, err = rs.Seek(0, io.SeekStart)
	require.NoError(t, err)
	got, err := io.ReadAll(rs)
	require.NoError(t, err)
	if string(got) != data {
		t.Errorf("read after rewind and forward seek = %q, want %q", got, data)
	}
}

func TestAsyncReadSeeker(t *testing.T) {
	buf := []byte("0123456789")
	rs := NewAsync(io.NopCloser(bytes.NewReader(buf)), int64(len(buf)))

	tests := []struct {
		off     int64
		seek    int
		n       int
		len     int
		size    int
		want    string
		wantpos int64
		readerr error
		seekerr string
	}{
		{seek: -1, n: 3, len: 7, size: 10, want: "012"},
		{seek: -1, n: 2, len: 5, size: 10, want: "34"},
		{seek: io.SeekCurrent, off: 1, n: 1, len: 3, size: 10, want: "6"},
		{seek: io.SeekCurrent, off: -1, n: 2, len: 2, size: 10, want: "67"},
		{seek: io.SeekStart, off: 2, n: 2, len: 6, size: 10, want: "23"},
		{seek: io.SeekEnd, off: -2, n: 20, size: 10, want: "89"},
		{seek: io.SeekStart, off: 20, n: 2, size: 10, readerr: io.EOF},
		{seek: io.SeekStart, off: -1, size: 10, seekerr: "invalid argument"},
	}

	for i, tt := range tests {
		if tt.seek >= 0 {
			pos, err := rs.Seek(tt.off, tt.seek)
			if tt.seekerr != "" {
				require.Error(t, err, i)
				assert.Contains(t, err.Error(), tt.seekerr, i)
			} else {
				require.NoError(t, err, i)
			}
			if tt.wantpos != 0 {
				assert.Equal(t, tt.wantpos, pos, i)
			}
		}
		readBuf := make([]byte, tt.n)
		n, err := rs.Read(readBuf)
		assert.ErrorIs(t, err, tt.readerr, i)
		assert.Equal(t, tt.want, string(readBuf[:n]), i)
		assert.Equal(t, tt.len, rs.Len(), i)
		assert.Equal(t, tt.size, int(rs.Size()), i)
	}

	assert.NoError(t, rs.Close())
	_, err := rs.Seek(0, io.SeekStart)
	assert.ErrorIs(t, err, io.ErrClosedPipe)
}

func TestAsyncReadSeeker_CloseAfterEOFClosesSourceOnce(t *testing.T) {
	source := newCountingReadCloser(bytes.NewReader([]byte("0123456789")))
	rs := NewAsync(source, 10)

	buf, err := io.ReadAll(rs)
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(buf))

	select {
	case <-source.closed:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for async source close")
	}

	assert.NoError(t, rs.Close())
	assert.Equal(t, int32(1), source.closeCount.Load())
	assert.NoError(t, rs.Close())
	assert.Equal(t, int32(1), source.closeCount.Load())
}

func TestAsyncReadSeeker_PropagatesReadErrorAfterBufferedBytes(t *testing.T) {
	boom := errors.New("boom")
	source := &scriptedReadCloser{steps: []readStep{
		{data: []byte("0123")},
		{data: []byte("45"), err: boom},
	}}
	rs := NewAsync(source, 6)
	t.Cleanup(func() {
		assert.NoError(t, rs.Close())
	})

	buf := make([]byte, 8)
	n, err := rs.Read(buf)
	assert.NoError(t, err)
	assert.Equal(t, "012345", string(buf[:n]))

	n, err = rs.Read(buf)
	assert.Zero(t, n)
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, 0, rs.Len())
	assert.Equal(t, int64(6), rs.Size())
}

func TestAsyncReadSeeker_ShortSourceClampsLenAndSizeAfterEOF(t *testing.T) {
	rs := NewAsync(io.NopCloser(bytes.NewReader([]byte("012345"))), 10)
	t.Cleanup(func() {
		assert.NoError(t, rs.Close())
	})

	buf, err := io.ReadAll(rs)
	require.NoError(t, err)
	assert.Equal(t, "012345", string(buf))
	assert.Equal(t, 0, rs.Len())
	assert.Equal(t, int64(6), rs.Size())

	pos, err := rs.Seek(0, io.SeekEnd)
	require.NoError(t, err)
	assert.Equal(t, int64(6), pos)

	_, err = rs.Seek(0, io.SeekStart)
	require.NoError(t, err)
	buf, err = io.ReadAll(rs)
	require.NoError(t, err)
	assert.Equal(t, "012345", string(buf))
}

func TestAsyncReadSeeker_SeekAfterShortIntermediateReads(t *testing.T) {
	source := &scriptedReadCloser{steps: []readStep{
		{data: []byte("01")},
		{data: []byte("2")},
		{data: []byte("345")},
		{data: []byte("67")},
		{data: []byte("89")},
	}}
	rs := NewAsync(source, 10)
	t.Cleanup(func() {
		assert.NoError(t, rs.Close())
	})

	buf := make([]byte, 6)
	n, err := rs.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "012345", string(buf[:n]))

	_, err = rs.Seek(2, io.SeekStart)
	require.NoError(t, err)

	buf, err = io.ReadAll(rs)
	require.NoError(t, err)
	assert.Equal(t, "23456789", string(buf))

	_, err = rs.Seek(0, io.SeekStart)
	require.NoError(t, err)
	buf, err = io.ReadAll(rs)
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(buf))
}

func TestMemoryBuffer_Seek(t *testing.T) {
	r := NewMemoryBuffer(10)
	n, err := r.Write([]byte("0123456789"))
	assert.Equal(t, 10, n)
	assert.NoError(t, err)
	tests := []struct {
		off     int64
		seek    int
		n       int
		want    string
		wantpos int64
		readerr error
		seekerr string
	}{
		{seek: io.SeekStart, off: 0, n: 20, want: "0123456789"},
		{seek: io.SeekStart, off: 1, n: 1, want: "1"},
		{seek: io.SeekCurrent, off: 1, wantpos: 3, n: 2, want: "34"},
		{seek: io.SeekStart, off: -1, seekerr: "invalid argument"},
		{seek: io.SeekStart, off: 1 << 33, wantpos: 1 << 33, readerr: io.EOF},
		{seek: io.SeekCurrent, off: 1, wantpos: 1<<33 + 1, readerr: io.EOF},
		{seek: io.SeekStart, n: 5, want: "01234"},
		{seek: io.SeekCurrent, n: 5, want: "56789"},
		{seek: io.SeekEnd, off: -1, n: 1, wantpos: 9, want: "9"},
	}

	for i, tt := range tests {
		pos, err := r.Seek(tt.off, tt.seek)
		if err == nil && tt.seekerr != "" {
			t.Errorf("%d. want seek error %q", i, tt.seekerr)
			continue
		}
		if err != nil && err.Error() != tt.seekerr {
			t.Errorf("%d. seek error = %q; want %q", i, err.Error(), tt.seekerr)
			continue
		}
		if tt.wantpos != 0 && tt.wantpos != pos {
			t.Errorf("%d. pos = %d, want %d", i, pos, tt.wantpos)
		}
		buf := make([]byte, tt.n)
		n, err := r.Read(buf)
		if err != tt.readerr {
			t.Errorf("%d. read = %v; want %v", i, err, tt.readerr)
			continue
		}
		got := string(buf[:n])
		if got != tt.want {
			t.Errorf("%d. got %q; want %q", i, got, tt.want)
		}
	}
}

func TestAsyncReadSeeker_CloseWhileFilling(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		chunk := bytes.Repeat([]byte("x"), 1024)
		for {
			if _, err := pw.Write(chunk); err != nil {
				return
			}
		}
	}()
	s := NewAsync(pr, 1<<20)
	buf := make([]byte, 4096)
	_, err := io.ReadFull(s, buf)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	_, err = s.Read(buf)
	assert.ErrorIs(t, err, io.ErrClosedPipe)
}

func TestAsyncReadSeeker_RepeatedCycles(t *testing.T) {
	data := make([]byte, 3*asyncChunkSize+123)
	for i := range data {
		data[i] = byte(i % 251)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				s := NewAsync(io.NopCloser(bytes.NewReader(data)), int64(len(data)))
				head := make([]byte, 100)
				_, err := io.ReadFull(s, head)
				assert.NoError(t, err)
				assert.Equal(t, data[:100], head)
				off := int64(asyncChunkSize - 10)
				_, err = s.Seek(off, io.SeekStart)
				assert.NoError(t, err)
				rest, err := io.ReadAll(s)
				assert.NoError(t, err)
				assert.Equal(t, data[off:], rest)
				assert.NoError(t, s.Close())
			}
		}()
	}
	wg.Wait()
}

func TestAsyncReadSeeker_SeekEndPropagatesReadError(t *testing.T) {
	boom := errors.New("boom")
	rs := NewAsync(&scriptedReadCloser{steps: []readStep{
		{data: []byte("0123")},
		{data: []byte("45"), err: boom},
	}}, 10)
	defer rs.Close()

	pos, err := rs.Seek(0, io.SeekEnd)
	assert.ErrorIs(t, err, boom)
	assert.Zero(t, pos)
	assert.ErrorIs(t, rs.Err(), boom)

	buf, err := io.ReadAll(rs)
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, "012345", string(buf))
}

func TestAsyncReadSeeker_ErrOnlyReportsObservedError(t *testing.T) {
	boom := errors.New("boom")
	rs := NewAsync(&scriptedReadCloser{steps: []readStep{
		{data: []byte("0123456789")},
		{err: boom},
	}}, 20)
	defer rs.Close()

	head := make([]byte, 4)
	_, err := io.ReadFull(rs, head)
	require.NoError(t, err)
	assert.Equal(t, "0123", string(head))
	assert.NoError(t, rs.Err())

	_, err = io.ReadAll(rs)
	assert.ErrorIs(t, err, boom)
	assert.ErrorIs(t, rs.Err(), boom)
}

func TestSeekStream_FailedSeekKeepsPosition(t *testing.T) {
	file, err := NewTempFileBuffer("", "imagor-")
	require.NoError(t, err)
	for name, buffer := range map[string]Buffer{"memory": NewMemoryBuffer(10), "file": file} {
		t.Run(name, func(t *testing.T) {
			rs := New(io.NopCloser(strings.NewReader("0123456789")), buffer)
			defer rs.Close()
			_, err := io.ReadFull(rs, make([]byte, 4))
			require.NoError(t, err)

			_, err = rs.Seek(-1, io.SeekStart)
			assert.Error(t, err)
			_, err = rs.Seek(1, 99)
			assert.Error(t, err)

			pos, err := rs.Seek(0, io.SeekCurrent)
			require.NoError(t, err)
			assert.Equal(t, int64(4), pos)

			_, err = rs.Seek(-11, io.SeekEnd)
			assert.Error(t, err)
			pos, err = rs.Seek(0, io.SeekCurrent)
			require.NoError(t, err)
			assert.Equal(t, int64(10), pos)
		})
	}
}

func TestSeekStream_SeekEndReadErrorKeepsBuffered(t *testing.T) {
	boom := errors.New("boom")
	rs := New(&scriptedReadCloser{steps: []readStep{
		{data: []byte("012")},
		{data: []byte("345")},
		{err: boom},
	}}, NewMemoryBuffer(10))
	defer rs.Close()
	_, err := rs.Read(make([]byte, 3))
	require.NoError(t, err)

	_, err = rs.Seek(0, io.SeekEnd)
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, int64(6), rs.Size())

	_, err = rs.Seek(0, io.SeekStart)
	require.NoError(t, err)
	buf := make([]byte, 6)
	_, err = io.ReadFull(rs, buf)
	require.NoError(t, err)
	assert.Equal(t, "012345", string(buf))
}

func TestMemoryBuffer_SeekInvalidWhence(t *testing.T) {
	r := NewMemoryBuffer(10)
	_, err := r.Seek(3, io.SeekStart)
	require.NoError(t, err)
	_, err = r.Seek(1, 99)
	assert.Error(t, err)
	pos, err := r.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	assert.Equal(t, int64(3), pos)
}

func TestMemoryBuffer_Write(t *testing.T) {
	t.Run("overflow", func(t *testing.T) {
		r := NewMemoryBuffer(4)
		n, err := r.Write([]byte("012345"))
		assert.Equal(t, 4, n)
		assert.ErrorIs(t, err, io.ErrShortWrite)
		n, err = r.Write([]byte("6"))
		assert.Zero(t, n)
		assert.ErrorIs(t, err, io.ErrShortWrite)
	})
	t.Run("past capacity", func(t *testing.T) {
		r := NewMemoryBuffer(4)
		_, err := r.Seek(5, io.SeekStart)
		require.NoError(t, err)
		require.NotPanics(t, func() {
			n, err := r.Write([]byte("0"))
			assert.Zero(t, n)
			assert.ErrorIs(t, err, io.ErrShortWrite)
		})
	})
	t.Run("overwrite keeps size", func(t *testing.T) {
		r := NewMemoryBuffer(10)
		_, err := r.Write([]byte("01234567"))
		require.NoError(t, err)
		_, err = r.Seek(2, io.SeekStart)
		require.NoError(t, err)
		_, err = r.Write([]byte("xyz"))
		require.NoError(t, err)
		size, err := r.Seek(0, io.SeekEnd)
		require.NoError(t, err)
		assert.Equal(t, int64(8), size)
		_, err = r.Seek(0, io.SeekStart)
		require.NoError(t, err)
		buf, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, "01xyz567", string(buf))
	})
}

func TestSeekStream_ForwardSeekRecordsErr(t *testing.T) {
	wantErr := errors.New("upstream reset")
	src := &scriptedReadCloser{steps: []readStep{
		{data: []byte("012345")},
		{err: wantErr},
	}}
	s := New(src, NewMemoryBuffer(64))
	defer s.Close()

	_, err := s.Seek(20, io.SeekStart)
	assert.ErrorIs(t, err, wantErr)
	assert.ErrorIs(t, s.Err(), wantErr)
}

func TestSeekStream_ReadBufferWriteError(t *testing.T) {
	s := New(io.NopCloser(strings.NewReader("0123456789")), NewMemoryBuffer(6))
	defer s.Close()

	// Seed 4 bytes into buffer, then rewind to offset 2 so the next Read serves
	// 2 buffered bytes before reading from source and hitting buffer capacity.
	head := make([]byte, 4)
	n, err := s.Read(head)
	require.NoError(t, err)
	require.Equal(t, 4, n)
	_, err = s.Seek(2, io.SeekStart)
	require.NoError(t, err)

	buf := make([]byte, 8)
	n, err = s.Read(buf)
	assert.ErrorIs(t, err, io.ErrShortWrite)
	assert.ErrorIs(t, s.Err(), io.ErrShortWrite)
	assert.Equal(t, 4, n)
	assert.Equal(t, "2345", string(buf[:n]))
	assert.Equal(t, int64(6), s.Size())
	pos, seekErr := s.Seek(0, io.SeekCurrent)
	require.NoError(t, seekErr)
	assert.Equal(t, int64(6), pos)

	t.Run("prefers source read error over buffer write error in Err", func(t *testing.T) {
		wantErr := errors.New("upstream reset")
		src := &scriptedReadCloser{steps: []readStep{
			{data: []byte("01234567"), err: wantErr},
		}}
		s2 := New(src, NewMemoryBuffer(4))
		defer s2.Close()

		n, err := s2.Read(make([]byte, 8))
		assert.ErrorIs(t, err, io.ErrShortWrite)
		assert.ErrorIs(t, s2.Err(), wantErr)
		assert.Equal(t, 4, n)
	})
}
